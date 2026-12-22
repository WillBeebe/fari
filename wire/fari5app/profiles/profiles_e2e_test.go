package profiles

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSingleProfilesCompileStandalone proves each of the 6 P4 profiles can be
// generated and compiled individually as a standalone pure-stdlib Go module.
func TestSingleProfilesCompileStandalone(t *testing.T) {
	prog := DurableJobServiceProgram()
	for _, prof := range AllProfiles() {
		t.Run(string(prof), func(t *testing.T) {
			bundle, diags := GenerateProfile(prog, prof, Options{PackageName: "solo"})
			if diags.HasErrors() {
				t.Fatalf("GenerateProfile(%s): %v", prof, diags)
			}
			dir := t.TempDir()
			writeStandaloneGoMod(t, dir, "example.com/solo_"+string(prof))
			if err := bundle.WriteToDir(dir); err != nil {
				t.Fatalf("WriteToDir: %v", err)
			}
			out, err := runOfflineGo(dir, "build", "./...")
			if err != nil {
				t.Fatalf("standalone go build for profile %s failed: %v\n%s", prof, err, out)
			}
		})
	}
}

// TestDurableJobServiceEndToEndDualHost compiles ONE unified Durable Job Service
// *ir.Program into all 6 P4 profiles (service, workflow, store, protocol, cli, client)
// in a disposable standalone Go module (zero external / zero Nexum deps) and executes
// the full lifecycle identically on BOTH an in-memory host AND a disposable persistent
// file-backed host (with real restarts), proving:
//   - Zero non-stdlib / zero Nexum transitive dependencies (`go list -deps`)
//   - Host auth & boundary validation enforcement (including compiled IR functions)
//   - Pre-commit interruption (before CommitAtomic visibility) & clean recovery
//   - Duplicate submission idempotency via generated CLI & Client
//   - Conflict rejections (idempotency payload mismatch, duplicate key, CAS version mismatch)
//   - Post-commit lost-response interruption (after CommitAtomic visibility) + restart + automatic recovery
//   - Multi-party protocol transitions, deadline/role/terminal enforcement & snapshot/restore
//   - Versioned schema evolution (v1 -> v2) gated by explicit HostMigrationApprover
//   - Compatible checkpoint creation, incompatible checkpoint rejections, and compatible rollback
//   - Durable workflow execution, pin-checked crash/resume, and reverse-sequential compensation
//   - Byte-for-byte identical deterministic application traces across both hosts.
func TestDurableJobServiceEndToEndDualHost(t *testing.T) {
	prog := DurableJobServiceProgram()
	bundle, diags := Generate(prog, Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate failed: %v", diags)
	}

	modDir := t.TempDir()
	writeStandaloneGoMod(t, modDir, "example.com/durablejobsvc")
	if err := bundle.WriteToDir(modDir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}

	// 1. Verify transitive dependency graph has ZERO Nexum and ZERO non-stdlib packages.
	depsOut, err := runOfflineGo(modDir, "list", "-deps", "-f", "{{.ImportPath}}\t{{.Standard}}", ".")
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, depsOut)
	}
	for _, line := range strings.Split(strings.TrimSpace(depsOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		dep := parts[0]
		isStd := len(parts) == 2 && parts[1] == "true"
		if dep == "example.com/durablejobsvc" {
			continue
		}
		if strings.Contains(strings.ToLower(dep), "nexum") {
			t.Fatalf("generated module transitively depends on Nexum package %q", dep)
		}
		if !isStd {
			t.Fatalf("generated module must depend only on Go stdlib, found non-stdlib package %q", dep)
		}
	}

	// 2. Write the dual-host end-to-end test driver directly into the generated module.
	driverPath := filepath.Join(modDir, "e2e_dual_host_test.go")
	if err := os.WriteFile(driverPath, []byte(generatedDualHostDriverTest), 0o644); err != nil {
		t.Fatalf("write e2e driver: %v", err)
	}

	// 3. Run go vet + go test -v -race -count=1 on the ACTUAL GENERATED standalone module!
	vetOut, err := runOfflineGo(modDir, "vet", "./...")
	if err != nil {
		t.Fatalf("generated module go vet failed: %v\n%s", err, vetOut)
	}
	testOut, err := runOfflineGo(modDir, "test", "-v", "-race", "-count=1", "./...")
	if err != nil {
		t.Fatalf("generated module dual-host E2E test failed: %v\n%s", err, testOut)
	}
	t.Logf("Generated standalone module E2E output:\n%s", testOut)
}

func writeStandaloneGoMod(t *testing.T, dir, modPath string) {
	t.Helper()
	goMod := "module " + modPath + "\n\ngo 1.26.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
}

func offlineGoEnv(base []string) []string {
	env := make([]string, 0, len(base)+4)
	for _, kv := range base {
		switch {
		case strings.HasPrefix(kv, "GOWORK="),
			strings.HasPrefix(kv, "GOPROXY="),
			strings.HasPrefix(kv, "GOTOOLCHAIN="),
			strings.HasPrefix(kv, "GOFLAGS="):
			continue
		default:
			env = append(env, kv)
		}
	}
	return append(env,
		"GOWORK=off",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
		"GOFLAGS=",
	)
}

func runOfflineGo(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = offlineGoEnv(os.Environ())
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func TestStandaloneGoEnvIsolatesOuterGoWork(t *testing.T) {
	t.Parallel()

	env := offlineGoEnv([]string{
		"PATH=/usr/bin",
		"GOWORK=/tmp/outer/go.work",
		"GOPROXY=https://proxy.example.invalid",
		"GOTOOLCHAIN=auto",
		"GOFLAGS=-mod=vendor",
	})
	seen := make(map[string]int, 5)
	vals := make(map[string]string, 5)
	for _, kv := range env {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			seen[parts[0]]++
			vals[parts[0]] = parts[1]
		}
	}
	for k, want := range map[string]string{
		"GOWORK":      "off",
		"GOPROXY":     "off",
		"GOTOOLCHAIN": "local",
		"GOFLAGS":     "",
	} {
		if seen[k] != 1 || vals[k] != want {
			t.Fatalf("offlineGoEnv %s: count=%d val=%q, want count=1 val=%q", k, seen[k], vals[k], want)
		}
	}
	if vals["PATH"] != "/usr/bin" {
		t.Fatalf("offlineGoEnv altered PATH: %q", vals["PATH"])
	}

	// Simulate an outer two-module workspace via explicit child env and verify a
	// temporary standalone stdlib module isolates itself with GOWORK=off GOPROXY=off.
	outerDir := t.TempDir()
	outerMod := filepath.Join(outerDir, "modA")
	if err := os.MkdirAll(outerMod, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStandaloneGoMod(t, outerMod, "example.com/outer_mod_a")
	outerWork := filepath.Join(outerDir, "go.work")
	if err := os.WriteFile(outerWork, []byte("go 1.26.0\n\nuse ./modA\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	soloDir := t.TempDir()
	writeStandaloneGoMod(t, soloDir, "example.com/isolated_solo")
	if err := os.WriteFile(filepath.Join(soloDir, "solo.go"), []byte("package solo\nfunc OK() int { return 42 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	modBytes, err := os.ReadFile(filepath.Join(soloDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(modBytes), "replace ") {
		t.Fatalf("standalone go.mod must not contain replace directives:\n%s", string(modBytes))
	}

	// Unisolated `go build ./...` inheriting outerWork MUST fail to confirm test premise.
	unisolated := exec.Command("go", "build", "./...")
	unisolated.Dir = soloDir
	unisolated.Env = append(offlineGoEnv(os.Environ()), "GOWORK="+outerWork)
	if out, uErr := unisolated.CombinedOutput(); uErr == nil {
		t.Fatalf("expected unisolated go build with outer GOWORK=%s to fail, output:\n%s", outerWork, string(out))
	}

	// Isolated `runOfflineGo` (or filtered child env) succeeds with GOWORK=off & GOPROXY=off.
	envCmd := exec.Command("go", "env", "GOWORK", "GOPROXY")
	envCmd.Dir = soloDir
	envCmd.Env = offlineGoEnv(append(os.Environ(), "GOWORK="+outerWork, "GOPROXY=https://proxy.example.invalid"))
	if out, eErr := envCmd.CombinedOutput(); eErr != nil || strings.TrimSpace(string(out)) != "off\noff" {
		t.Fatalf("isolated go env GOWORK GOPROXY = %q (err=%v), want off/off", string(out), eErr)
	}
	if out, bErr := runOfflineGo(soloDir, "build", "./..."); bErr != nil {
		t.Fatalf("runOfflineGo standalone build failed: %v\n%s", bErr, out)
	}
}

// generatedDualHostDriverTest is executed directly inside the generated standalone Go package `jobsvc`.
const generatedDualHostDriverTest = `package jobsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// --- Host-Owned Authenticator (credentials live strictly in the native host) ---

type staticHostAuth struct {
	tokens map[string]AuthPrincipal
}

func newStaticHostAuth() *staticHostAuth {
	return &staticHostAuth{
		tokens: map[string]AuthPrincipal{
			"Bearer writer-token": {Subject: "svc-writer", Scopes: []string{"jobs:read", "jobs:write"}, Authenticated: true},
			"Bearer reader-token": {Subject: "svc-reader", Scopes: []string{"jobs:read"}, Authenticated: true},
		},
	}
}

func (a *staticHostAuth) Authenticate(_ context.Context, req AuthRequest) (AuthPrincipal, error) {
	p, ok := a.tokens[req.Credential]
	if !ok {
		return AuthPrincipal{}, NewAppError(ErrCodeUnauthorized, 401, false, "invalid credential")
	}
	return p, nil
}

type staticCreds struct {
	token string
}

func (c *staticCreds) Credential(_ context.Context, _ string) (string, error) {
	return c.token, nil
}

// --- Host-Owned Migration Approver ---

type hostMigrationGate struct {
	approved bool
	approver string
	reason   string
}

func (g hostMigrationGate) ApproveMigration(_ context.Context, req MigrationApprovalRequest) (MigrationApproval, error) {
	return MigrationApproval{
		Approved:    g.approved,
		MigrationID: req.Migration.ID,
		FromVersion: req.Migration.FromVersion,
		ToVersion:   req.Migration.ToVersion,
		Approver:    g.approver,
		Reason:      g.reason,
	}, nil
}

// --- Host A: In-Memory Durable Commit Backend & Workflow Checkpoint Store ---

type inMemoryBackend struct {
	mu                   sync.Mutex
	snap                 *StoreSnapshot
	wfCheckpoints        map[string][]byte
	failNextBeforeCommit bool
}

func newInMemoryBackend() *inMemoryBackend {
	return &inMemoryBackend{wfCheckpoints: make(map[string][]byte)}
}

func (b *inMemoryBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snap == nil {
		return nil, nil
	}
	return cloneStoreSnapshot(b.snap)
}

func (b *inMemoryBackend) CommitAtomic(_ context.Context, expectedRevision uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Model Guide Side 1: interrupt BEFORE state becomes visible!
	if b.failNextBeforeCommit {
		b.failNextBeforeCommit = false
		return NewAppError(ErrCodeUnavailable, 503, true, "simulated pre-commit crash before state visibility")
	}
	var curRev uint64
	if b.snap != nil {
		curRev = b.snap.Revision
	}
	if curRev != expectedRevision {
		return NewAppError(ErrCodeConflict, 409, false, "commit revision mismatch: expected %d, actual %d", expectedRevision, curRev)
	}
	cp, err := cloneStoreSnapshot(next)
	if err != nil {
		return err
	}
	b.snap = cp
	return nil
}

func (b *inMemoryBackend) SaveWorkflowCheckpoint(_ context.Context, workflowID string, raw []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wfCheckpoints[workflowID] = append([]byte(nil), raw...)
	return nil
}

func (b *inMemoryBackend) LoadWorkflowCheckpoint(_ context.Context, workflowID string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, ok := b.wfCheckpoints[workflowID]
	if !ok {
		return nil, NewAppError(ErrCodeNotFound, 404, false, "workflow checkpoint %q not found", workflowID)
	}
	return append([]byte(nil), raw...), nil
}

// --- Host B: Disposable Persistent File-Backed Host (atomic temp + fsync + rename + WAL) ---

type fileBackedBackend struct {
	mu                   sync.Mutex
	dir                  string
	failNextBeforeCommit bool
}

func newFileBackedBackend(dir string) *fileBackedBackend {
	return &fileBackedBackend{dir: dir}
}

func (b *fileBackedBackend) snapshotPath() string {
	return filepath.Join(b.dir, "store.snapshot.json")
}

func (b *fileBackedBackend) walPath() string {
	return filepath.Join(b.dir, "store.wal.jsonl")
}

func (b *fileBackedBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := os.ReadFile(b.snapshotPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap StoreSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	ensureSnapshotMaps(&snap)
	return &snap, nil
}

func (b *fileBackedBackend) CommitAtomic(_ context.Context, expectedRevision uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var curRev uint64
	if raw, err := os.ReadFile(b.snapshotPath()); err == nil {
		var cur StoreSnapshot
		if err := json.Unmarshal(raw, &cur); err == nil {
			curRev = cur.Revision
		}
	}
	if curRev != expectedRevision {
		return NewAppError(ErrCodeConflict, 409, false, "commit revision mismatch: expected %d, actual %d", expectedRevision, curRev)
	}
	encoded, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := b.snapshotPath() + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	// Model Guide Side 1: interrupt BEFORE atomic rename makes state visible on disk!
	if b.failNextBeforeCommit {
		b.failNextBeforeCommit = false
		_ = os.Remove(tmpPath)
		return NewAppError(ErrCodeUnavailable, 503, true, "simulated pre-commit crash before atomic rename")
	}
	// Single state-visibility linearization point on disk:
	if err := os.Rename(tmpPath, b.snapshotPath()); err != nil {
		return err
	}
	// Append audit entry to disposable WAL.
	walLine := fmt.Sprintf("{\"rev\":%d,\"schema\":%q}\n", next.Revision, next.SchemaVersion)
	wf, err := os.OpenFile(b.walPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		_, _ = wf.WriteString(walLine)
		_ = wf.Sync()
		_ = wf.Close()
	}
	return nil
}

func (b *fileBackedBackend) SaveWorkflowCheckpoint(_ context.Context, workflowID string, raw []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := filepath.Join(b.dir, "wf_"+workflowID+".json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (b *fileBackedBackend) LoadWorkflowCheckpoint(_ context.Context, workflowID string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := filepath.Join(b.dir, "wf_"+workflowID+".json")
	raw, err := os.ReadFile(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil, NewAppError(ErrCodeNotFound, 404, false, "workflow checkpoint %q not found", workflowID)
	}
	return raw, err
}

// --- Fault-Injecting Client Transport (for Model Guide Side 2: Lost Response AFTER Commit) ---

type faultInjectingTransport struct {
	mu                  sync.Mutex
	inner               ClientTransport
	dropNextResponse    bool
	onDroppedAfterReply func()
}

func (t *faultInjectingTransport) setInner(inner ClientTransport) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inner = inner
}

func (t *faultInjectingTransport) Do(ctx context.Context, req TransportRequest) (TransportResponse, error) {
	t.mu.Lock()
	inner := t.inner
	drop := t.dropNextResponse
	hook := t.onDroppedAfterReply
	if drop {
		t.dropNextResponse = false
		t.onDroppedAfterReply = nil
	}
	t.mu.Unlock()

	resp, err := inner.Do(ctx, req)
	if err != nil {
		return resp, err
	}
	if drop {
		// Server ALREADY committed durably; drop reply in flight (and optionally restart host!).
		if hook != nil {
			hook()
		}
		return TransportResponse{}, NewAppError(ErrCodeTransportLostResponse, 503, true, "simulated lost HTTP response after durable server commit")
	}
	return resp, nil
}

// --- Store-Backed Service Handlers using Generated Store & Compiled IR Functions ---

type durableJobHandlers struct {
	store *JobStore
}

func (h *durableJobHandlers) SubmitJob(ctx context.Context, _ AuthPrincipal, input SubmitJobRequest) (SubmitJobResponse, error) {
	// Invoke compiled IR decision function FnValidatePriority.
	if !FnValidatePriority(input.Priority) {
		return SubmitJobResponse{}, NewAppError(ErrCodeValidation, 400, false, "priority %d exceeds max 100", input.Priority)
	}
	schemaVer, _, err := h.store.Status(ctx)
	if err != nil {
		return SubmitJobResponse{}, err
	}
	rec := JobRecord{
		JobID:          input.JobID,
		IdempotencyKey: input.IdempotencyKey,
		Payload:        input.Payload,
		Priority:       input.Priority,
		Status:         "queued",
		Version:        1,
		Attempts:       0,
		SchemaTag:      schemaVer,
	}
	saved, dedup, rev, outSchema, err := h.store.CreateJobs(ctx, input.JobID, rec, input.IdempotencyKey, CanonicalDigest(input))
	if err != nil {
		return SubmitJobResponse{}, err
	}
	return SubmitJobResponse{
		Job:           saved,
		Deduplicated:  dedup,
		StoreRevision: rev,
		SchemaVersion: outSchema,
	}, nil
}

func (h *durableJobHandlers) GetJob(ctx context.Context, _ AuthPrincipal, input GetJobRequest) (GetJobResponse, error) {
	rec, rev, schemaVer, err := h.store.GetJobs(ctx, input.JobID)
	if err != nil {
		return GetJobResponse{}, err
	}
	return GetJobResponse{
		Job:           rec,
		StoreRevision: rev,
		SchemaVersion: schemaVer,
	}, nil
}

func (h *durableJobHandlers) UpdateJob(ctx context.Context, _ AuthPrincipal, input UpdateJobRequest) (UpdateJobResponse, error) {
	updated, dedup, rev, schemaVer, err := h.store.UpdateJobs(
		ctx,
		input.JobID,
		input.ExpectedVersion,
		func(cur JobRecord, curSchema string) (JobRecord, error) {
			cur.Status = input.NextStatus
			cur.Version = cur.Version + 1
			cur.Attempts = cur.Attempts + 1
			cur.Result = input.Result
			cur.LastError = input.LastError
			cur.SchemaTag = curSchema
			return cur, nil
		},
		input.IdempotencyKey,
		CanonicalDigest(input),
	)
	if err != nil {
		return UpdateJobResponse{}, err
	}
	return UpdateJobResponse{
		Job:           updated,
		Deduplicated:  dedup,
		StoreRevision: rev,
		SchemaVersion: schemaVer,
	}, nil
}

func (h *durableJobHandlers) ListJobs(ctx context.Context, _ AuthPrincipal, input ListJobsRequest) (ListJobsResponse, error) {
	var filter func(JobRecord) bool
	if input.StatusFilter != "" {
		filter = func(r JobRecord) bool { return r.Status == input.StatusFilter }
	}
	jobs, total, rev, schemaVer, err := h.store.ListJobs(ctx, filter, input.Limit)
	if err != nil {
		return ListJobsResponse{}, err
	}
	return ListJobsResponse{
		Jobs:          jobs,
		Total:         total,
		StoreRevision: rev,
		SchemaVersion: schemaVer,
	}, nil
}

// --- Unified Dual-Host Harness ---

type hostHarness struct {
	name       string
	persistent bool
	dir        string
	mem        *inMemoryBackend
	file       *fileBackedBackend
	tracer     *TraceRecorder
	auth       *staticHostAuth
	creds      *staticCreds
	store      *JobStore
	svc        *JobService
	server     *httptest.Server
	transport  *faultInjectingTransport
	client     *JobClient
	cli        *JobctlCLI
	backoffs   []string
}

func newHostHarness(t *testing.T, name string, persistent bool) *hostHarness {
	t.Helper()
	h := &hostHarness{
		name:       name,
		persistent: persistent,
		tracer:     NewTraceRecorder(),
		auth:       newStaticHostAuth(),
		creds:      &staticCreds{token: "Bearer writer-token"},
		transport:  &faultInjectingTransport{},
	}
	if persistent {
		h.dir = t.TempDir()
		h.file = newFileBackedBackend(h.dir)
	} else {
		h.mem = newInMemoryBackend()
	}
	h.boot(t)
	return h
}

func (h *hostHarness) backend() HostCommitBackend {
	if h.persistent {
		return h.file
	}
	return h.mem
}

func (h *hostHarness) wfStore() WorkflowCheckpointStore {
	if h.persistent {
		return h.file
	}
	return h.mem
}

func (h *hostHarness) setFailNextBeforeCommit(v bool) {
	if h.persistent {
		h.file.mu.Lock()
		h.file.failNextBeforeCommit = v
		h.file.mu.Unlock()
	} else {
		h.mem.mu.Lock()
		h.mem.failNextBeforeCommit = v
		h.mem.mu.Unlock()
	}
}

// boot starts (or cold-restarts from disk for persistent host) all generated runtime layers.
func (h *hostHarness) boot(t *testing.T) {
	t.Helper()
	if h.server != nil {
		h.server.Close()
	}
	if h.persistent {
		// Create a fresh fileBackedBackend reading ONLY from disk dir!
		h.file = newFileBackedBackend(h.dir)
	}
	var err error
	h.store, err = NewJobStore(h.backend(), h.tracer)
	if err != nil {
		t.Fatalf("[%s] NewJobStore: %v", h.name, err)
	}
	h.svc, err = NewJobService(&durableJobHandlers{store: h.store}, h.auth, h.tracer)
	if err != nil {
		t.Fatalf("[%s] NewJobService: %v", h.name, err)
	}
	// Host owns HTTP listener via httptest.NewServer bound to generated HTTPHandler().
	h.server = httptest.NewServer(h.svc.HTTPHandler())
	h.transport.setInner(NewHTTPClientTransport(h.server.URL, h.server.Client()))
	if h.client == nil {
		h.client, err = NewJobClient(h.transport, h.creds, h.tracer, func(ep string, attempt, delay uint64) {
			h.backoffs = append(h.backoffs, fmt.Sprintf("%s#%d:%dms", ep, attempt, delay))
		})
		if err != nil {
			t.Fatalf("[%s] NewJobClient: %v", h.name, err)
		}
		h.cli = NewJobctlCLI(NewJobctlCLIJobClientAdapter(h.client), h.tracer)
	}
}

func (h *hostHarness) close() {
	if h.server != nil {
		h.server.Close()
	}
}

func runCompleteDurableJobScenario(t *testing.T, h *hostHarness) []byte {
	t.Helper()
	ctx := context.Background()

	// === Phase 1: Auth & Boundary Validation Enforcement ===
	h.creds.token = ""
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "unauth", IdempotencyKey: "k-unauth", Payload: "x", Priority: 1}); AppErrorCode(err) != ErrCodeUnauthorized {
		t.Fatalf("[%s] expected UNAUTHORIZED without token, got %v", h.name, err)
	}
	h.creds.token = "Bearer reader-token"
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "forbid", IdempotencyKey: "k-forbid", Payload: "x", Priority: 1}); AppErrorCode(err) != ErrCodeForbidden {
		t.Fatalf("[%s] expected FORBIDDEN with read-only token, got %v", h.name, err)
	}
	h.creds.token = "Bearer writer-token"
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "bad-prio", IdempotencyKey: "k-prio", Payload: "x", Priority: 999}); AppErrorCode(err) != ErrCodeValidation {
		t.Fatalf("[%s] expected VALIDATION_ERROR from compiled FnValidatePriority, got %v", h.name, err)
	}
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "", IdempotencyKey: "k-empty", Payload: "x", Priority: 1}); AppErrorCode(err) != ErrCodeValidation {
		t.Fatalf("[%s] expected VALIDATION_ERROR for empty job_id, got %v", h.name, err)
	}

	// === Phase 2: Interruption BEFORE State Visibility (Pre-Commit Failure) ===
	// Use a direct single-shot HTTP client to observe the exact pre-commit failure state before retrying.
	singleShotClient, err := NewJobClient(NewHTTPClientTransport(h.server.URL, h.server.Client()), h.creds, nil, nil)
	if err != nil {
		t.Fatalf("[%s] singleShotClient: %v", h.name, err)
	}
	h.setFailNextBeforeCommit(true)
	// First dispatch directly through Service.Dispatch so we don't auto-retry yet and can assert pre-visibility cleanliness.
	preFailResp := h.svc.Dispatch(ctx, DispatchRequest{
		Method:     "POST",
		Path:       "/v1/jobs",
		Credential: "Bearer writer-token",
		Body:       mustJSON(t, SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build-release", Priority: 20}),
	})
	if preFailResp.Status != 503 || preFailResp.Error == nil || preFailResp.Error.Code != ErrCodeUnavailable {
		t.Fatalf("[%s] expected 503 UNAVAILABLE on pre-commit crash, got %+v", h.name, preFailResp)
	}
	// Verify state is completely untouched (nothing became visible before CommitAtomic!).
	if _, err := singleShotClient.GetJob(ctx, GetJobRequest{JobID: "job-1"}); AppErrorCode(err) != ErrCodeNotFound {
		t.Fatalf("[%s] expected NOT_FOUND after pre-commit failure, got %v", h.name, err)
	}
	if _, rev, err := h.store.Status(ctx); err != nil || rev != 0 {
		t.Fatalf("[%s] expected revision 0 after pre-commit failure, got rev=%d err=%v", h.name, rev, err)
	}
	// Retry after pre-commit failure -> succeeds cleanly at revision 1.
	sub1, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build-release", Priority: 20})
	if err != nil {
		t.Fatalf("[%s] SubmitJob(job-1) retry failed: %v", h.name, err)
	}
	if sub1.Deduplicated || sub1.StoreRevision != 1 || sub1.SchemaVersion != "v1" || sub1.Job.Version != 1 {
		t.Fatalf("[%s] unexpected sub1: %+v", h.name, sub1)
	}

	// === Phase 3: Duplicate Submission Idempotency via CLI + Conflict Rejections ===
	var cliOut, cliErr bytes.Buffer
	code := h.cli.Run(ctx, []string{"submit", "job-1", "-k", "idem-1", "-p", "build-release", "-r", "20"}, nil, &cliOut, &cliErr)
	if code != 0 {
		t.Fatalf("[%s] CLI duplicate submit failed (exit %d): %s", h.name, code, cliErr.String())
	}
	var dupResp SubmitJobResponse
	if err := json.Unmarshal(cliOut.Bytes(), &dupResp); err != nil {
		t.Fatalf("[%s] decode CLI duplicate response: %v", h.name, err)
	}
	if !dupResp.Deduplicated || dupResp.StoreRevision != 1 || dupResp.Job.JobID != "job-1" {
		t.Fatalf("[%s] expected deduplicated replay at rev 1, got %+v", h.name, dupResp)
	}

	// Same idempotency key with DIFFERENT payload -> CONFLICT (409).
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-1-evil", IdempotencyKey: "idem-1", Payload: "tampered", Priority: 5}); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("[%s] expected CONFLICT on idempotency payload mismatch, got %v", h.name, err)
	}
	// Duplicate primary key with different idempotency key -> CONFLICT (409).
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-other", Payload: "dup", Priority: 5}); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("[%s] expected CONFLICT on duplicate job_id, got %v", h.name, err)
	}

	// === Phase 4: Interruption AFTER State Visibility (Lost Response + Host Restart Recovery) ===
	h.transport.mu.Lock()
	h.transport.dropNextResponse = true
	h.transport.onDroppedAfterReply = func() {
		// Cold-restart host right after the server durably committed & response dropped!
		h.boot(t)
	}
	h.transport.mu.Unlock()

	sub2, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-2", IdempotencyKey: "idem-2", Payload: "run-tests", Priority: 50})
	if err != nil {
		t.Fatalf("[%s] SubmitJob(job-2) lost-response recovery failed: %v", h.name, err)
	}
	if !sub2.Deduplicated || sub2.StoreRevision != 2 || sub2.Job.JobID != "job-2" {
		t.Fatalf("[%s] expected automatic lost-response recovery (deduplicated=true, rev=2), got %+v", h.name, sub2)
	}
	if len(h.backoffs) != 1 {
		t.Fatalf("[%s] expected exactly 1 retry backoff on lost response, got %v", h.name, h.backoffs)
	}

	// === Phase 5: Protocol Lifecycle + Optimistic CAS Conflict Rejection ===
	proto := NewJobLifecycleProtocolMachine("job-1", h.tracer)
	// Reject illegal jump from init -> complete_job.
	if _, err := proto.Step(JobLifecycleProtocolRoleWorker, JobLifecycleProtocolRoleService, "complete_job", UpdateJobRequest{JobID: "job-1", IdempotencyKey: "p0", ExpectedVersion: 1, NextStatus: "completed"}, 100); AppErrorCode(err) != ErrCodeProtocolViolation {
		t.Fatalf("[%s] expected PROTOCOL_VIOLATION on illegal jump, got %v", h.name, err)
	}
	// Reject deadline exceeded on submit_job (deadline = 5000ms).
	if _, err := proto.SendSubmitJob(SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build-release", Priority: 20}, 9999); AppErrorCode(err) != ErrCodeProtocolDeadline {
		t.Fatalf("[%s] expected PROTOCOL_DEADLINE when elapsed > 5000ms, got %v", h.name, err)
	}
	if st, err := proto.SendSubmitJob(SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build-release", Priority: 20}, 100); err != nil || st != JobLifecycleProtocolStateQueued {
		t.Fatalf("[%s] SendSubmitJob: st=%q err=%v", h.name, st, err)
	}
	if st, err := proto.SendStartJob(UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-1", ExpectedVersion: 1, NextStatus: "running"}, 250); err != nil || st != JobLifecycleProtocolStateRunning {
		t.Fatalf("[%s] SendStartJob: st=%q err=%v", h.name, st, err)
	}
	snapRaw, err := proto.Snapshot("v1")
	if err != nil {
		t.Fatalf("[%s] proto.Snapshot: %v", h.name, err)
	}
	if _, err := h.store.SaveProtocolState(ctx, "job-1", snapRaw); err != nil {
		t.Fatalf("[%s] SaveProtocolState: %v", h.name, err)
	}

	// Advance job-1 via generated CLI "jobctl update".
	cliOut.Reset()
	cliErr.Reset()
	code = h.cli.Run(ctx, []string{"update", "job-1", "-k", "upd-1", "-v", "1", "-s", "running"}, nil, &cliOut, &cliErr)
	if code != 0 {
		t.Fatalf("[%s] CLI update failed (exit %d): %s", h.name, code, cliErr.String())
	}
	// Stale CAS expected_version=1 must fail with CONFLICT (409).
	if _, err := h.client.UpdateJob(ctx, UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-stale", ExpectedVersion: 1, NextStatus: "completed"}); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("[%s] expected CONFLICT on stale CAS expected_version=1, got %v", h.name, err)
	}
	// Valid CAS expected_version=2 succeeds -> version 3.
	upd2, err := h.client.UpdateJob(ctx, UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-2", ExpectedVersion: 2, NextStatus: "completed", Result: "artifact-ok"})
	if err != nil || upd2.Job.Version != 3 || upd2.Job.Status != "completed" {
		t.Fatalf("[%s] UpdateJob(v2->v3) failed: resp=%+v err=%v", h.name, upd2, err)
	}
	// Restore protocol snapshot, advance to terminal "completed", and verify terminal immutability.
	proto2 := NewJobLifecycleProtocolMachine("job-1", h.tracer)
	loadedProtoRaw, err := h.store.LoadProtocolState(ctx, "job-1")
	if err != nil {
		t.Fatalf("[%s] LoadProtocolState: %v", h.name, err)
	}
	if err := proto2.Restore(loadedProtoRaw); err != nil {
		t.Fatalf("[%s] proto2.Restore: %v", h.name, err)
	}
	if st, err := proto2.SendCompleteJob(UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-2", ExpectedVersion: 2, NextStatus: "completed", Result: "artifact-ok"}, 500); err != nil || st != JobLifecycleProtocolStateCompleted || !proto2.IsTerminal() {
		t.Fatalf("[%s] SendCompleteJob: st=%q term=%t err=%v", h.name, st, proto2.IsTerminal(), err)
	}
	if _, err := proto2.SendCancelJobFromRunning(UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-late", ExpectedVersion: 3, NextStatus: "cancelled"}, 100); AppErrorCode(err) != ErrCodeProtocolViolation {
		t.Fatalf("[%s] expected PROTOCOL_VIOLATION from terminal state, got %v", h.name, err)
	}

	// === Phase 6: Schema Evolution (v1 -> v2) Requiring Explicit Host Approval ===
	evolveV1ToV2 := func(snap *StoreSnapshot) error {
		bucket := snap.Entities["jobs"]
		for k, raw := range bucket {
			var rec JobRecord
			if err := json.Unmarshal(raw, &rec); err != nil {
				return err
			}
			rec.SchemaTag = "v2"
			if rec.Priority < 10 {
				rec.Priority = 10
			}
			encoded, err := CanonicalJSON(rec)
			if err != nil {
				return err
			}
			bucket[k] = encoded
		}
		return nil
	}
	// 6a. Nil approver rejected.
	if _, err := h.store.ApplyMigration(ctx, "mig_v1_to_v2", nil, evolveV1ToV2); AppErrorCode(err) != ErrCodeMigrationUnapproved {
		t.Fatalf("[%s] expected MIGRATION_UNAPPROVED with nil approver, got %v", h.name, err)
	}
	// 6b. Host explicit denial rejected.
	if _, err := h.store.ApplyMigration(ctx, "mig_v1_to_v2", hostMigrationGate{approved: false, approver: "ops-lead", reason: "maintenance window closed"}, evolveV1ToV2); AppErrorCode(err) != ErrCodeMigrationUnapproved {
		t.Fatalf("[%s] expected MIGRATION_UNAPPROVED when host denies, got %v", h.name, err)
	}
	// 6c. Host explicit approval succeeds atomically.
	migRec, err := h.store.ApplyMigration(ctx, "mig_v1_to_v2", hostMigrationGate{approved: true, approver: "ops-lead", reason: "approved change CR-1042"}, evolveV1ToV2)
	if err != nil || migRec.ToVersion != "v2" {
		t.Fatalf("[%s] approved migration v1->v2 failed: rec=%+v err=%v", h.name, migRec, err)
	}
	// Restart host from durable storage and verify v2 schema + migrated records persisted!
	h.boot(t)
	if sv, _, err := h.store.Status(ctx); err != nil || sv != "v2" {
		t.Fatalf("[%s] expected schema v2 after restart, got %q err=%v", h.name, sv, err)
	}
	g1, err := h.client.GetJob(ctx, GetJobRequest{JobID: "job-1"})
	if err != nil || g1.Job.SchemaTag != "v2" || g1.SchemaVersion != "v2" {
		t.Fatalf("[%s] expected job-1 evolved to v2, got %+v err=%v", h.name, g1, err)
	}

	// === Phase 7: Compatible Checkpoint Creation, Incompatible Rejections & Rollback ===
	cp, err := h.store.CreateCheckpoint(ctx, "cp-v2-clean", []string{"v2"})
	if err != nil {
		t.Fatalf("[%s] CreateCheckpoint: %v", h.name, err)
	}
	// Mutate post-checkpoint via CLI "jobctl submit job-3".
	cliOut.Reset()
	cliErr.Reset()
	code = h.cli.Run(ctx, []string{"submit", "job-3", "-k", "idem-3", "-p", "post-checkpoint-job", "-r", "30"}, nil, &cliOut, &cliErr)
	if code != 0 {
		t.Fatalf("[%s] CLI submit job-3 failed: %s", h.name, cliErr.String())
	}
	listedBefore, err := h.client.ListJobs(ctx, ListJobsRequest{Limit: 50})
	if err != nil || listedBefore.Total != 3 {
		t.Fatalf("[%s] expected 3 jobs before rollback, got %+v err=%v", h.name, listedBefore, err)
	}

	// 7a. Incompatible checkpoint (wrong PlanDigest) MUST be rejected.
	badPinCP, _ := cloneCheckpoint(cp)
	badPinCP.Pins.PlanDigest = "deadbeef0000"
	badPinCP.Checksum = computeCheckpointChecksum(*badPinCP)
	if _, err := h.store.RollbackToCheckpoint(ctx, badPinCP, CurrentVersionPins("v2")); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("[%s] expected INCOMPATIBLE_CHECKPOINT on mismatched PlanDigest, got %v", h.name, err)
	}
	// 7b. Incompatible future schema checkpoint (v3 under v2 reader) MUST be rejected.
	futureCP, _ := cloneCheckpoint(cp)
	futureCP.SchemaVersion = "v3"
	futureCP.Pins.SchemaVersion = "v3"
	futureCP.Checksum = computeCheckpointChecksum(*futureCP)
	if _, err := h.store.RollbackToCheckpoint(ctx, futureCP, CurrentVersionPins("v2")); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("[%s] expected INCOMPATIBLE_CHECKPOINT on unknown future schema v3, got %v", h.name, err)
	}
	// 7c. Roll back to compatible checkpoint cp-v2-clean -> reverts job-3 atomically!
	if _, err := h.store.RollbackToCheckpoint(ctx, cp, CurrentVersionPins("v2")); err != nil {
		t.Fatalf("[%s] compatible checkpoint rollback failed: %v", h.name, err)
	}
	h.boot(t)
	if _, err := h.client.GetJob(ctx, GetJobRequest{JobID: "job-3"}); AppErrorCode(err) != ErrCodeNotFound {
		t.Fatalf("[%s] expected job-3 gone after rollback + restart, got %v", h.name, err)
	}
	listedAfter, err := h.client.ListJobs(ctx, ListJobsRequest{Limit: 50})
	if err != nil || listedAfter.Total != 2 || listedAfter.SchemaVersion != "v2" {
		t.Fatalf("[%s] expected exactly 2 jobs at v2 after rollback, got %+v err=%v", h.name, listedAfter, err)
	}

	// === Phase 8: Durable Workflow Execution, Pin-Checked Crash/Resume & Reverse Compensation ===
	// 8a. Happy-path workflow execution using compiled IR step functions.
	wfRunner := NewJobExecutionWorkflowRunner(DefaultJobExecutionWorkflowHandlers(), h.wfStore(), h.tracer, nil)
	wfDone, err := wfRunner.Start(ctx, "wf-happy-1", WorkflowJobState{JobID: "job-1", Stage: "init"}, "v2")
	if err != nil || wfDone.Status != WorkflowCompleted || !wfDone.State.Completed || len(wfDone.CompletedSteps) != 3 {
		t.Fatalf("[%s] happy workflow failed: cp=%+v err=%v", h.name, wfDone, err)
	}

	// 8b. Crash-after-step-1 + host restart + pin-checked resume (never re-executes step 1!).
	resumeHandlers := DefaultJobExecutionWorkflowHandlers()
	reserveCalls := 0
	resumeHandlers.StepReserveSlot = func(ctx context.Context, st WorkflowJobState) (WorkflowJobState, error) {
		reserveCalls++
		return FnWfReserveSlot(st), nil
	}
	// Construct a persisted checkpoint paused cleanly after step 1.
	partialCP := &JobExecutionWorkflowCheckpoint{
		WorkflowID:       "wf-resume-1",
		WorkflowName:     "job_execution_workflow",
		Status:           WorkflowRunning,
		CurrentStepIndex: 1,
		State:            FnWfReserveSlot(WorkflowJobState{JobID: "job-2", Stage: "init"}),
		CompletedSteps:   []WorkflowStepReceipt{{StepName: "reserve_slot", Attempts: 1, OutputDigest: "step1"}},
		Epoch:            1,
		Pins:             CurrentVersionPins("v2"),
	}
	partialCP.seal()
	rawPartial, _ := CanonicalJSON(partialCP)
	if err := h.wfStore().SaveWorkflowCheckpoint(ctx, partialCP.WorkflowID, rawPartial); err != nil {
		t.Fatalf("[%s] SaveWorkflowCheckpoint: %v", h.name, err)
	}
	h.boot(t)
	resumeRunner := NewJobExecutionWorkflowRunner(resumeHandlers, h.wfStore(), h.tracer, nil)
	loadedWFCP, err := resumeRunner.LoadCheckpoint(ctx, "wf-resume-1")
	if err != nil {
		t.Fatalf("[%s] LoadCheckpoint: %v", h.name, err)
	}
	// Reject mismatched PlanDigest on resume.
	badPins := CurrentVersionPins("v2")
	badPins.PlanDigest = "mismatched-plan"
	if _, err := resumeRunner.Resume(ctx, loadedWFCP, badPins); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("[%s] expected INCOMPATIBLE_CHECKPOINT on mismatched workflow resume pins, got %v", h.name, err)
	}
	// Resume with exact matching pins -> completes steps 2 & 3 without re-running step 1!
	resumedWF, err := resumeRunner.Resume(ctx, loadedWFCP, CurrentVersionPins("v2"))
	if err != nil || resumedWF.Status != WorkflowCompleted || reserveCalls != 0 {
		t.Fatalf("[%s] workflow resume failed: status=%q reserveCalls=%d err=%v", h.name, resumedWF.Status, reserveCalls, err)
	}

	// 8c. Terminal failure on step 3 triggers reverse-sequential compensation (execute_job -> reserve_slot).
	compHandlers := DefaultJobExecutionWorkflowHandlers()
	compHandlers.StepFinalizeJob = func(_ context.Context, st WorkflowJobState) (WorkflowJobState, error) {
		return st, NewAppError(ErrCodeConflict, 409, false, "non-retryable finalize rejection")
	}
	compRunner := NewJobExecutionWorkflowRunner(compHandlers, h.wfStore(), h.tracer, nil)
	compCP, err := compRunner.Start(ctx, "wf-comp-1", WorkflowJobState{JobID: "job-2", Stage: "init"}, "v2")
	if err == nil || compCP.Status != WorkflowCompensated || !compCP.State.Compensated {
		t.Fatalf("[%s] expected compensated workflow, got cp=%+v err=%v", h.name, compCP, err)
	}
	if strings.Join(compCP.CompensatedSteps, ",") != "execute_job,reserve_slot" {
		t.Fatalf("[%s] expected reverse-sequential compensation [execute_job, reserve_slot], got %v", h.name, compCP.CompensatedSteps)
	}

	traceBytes, err := h.tracer.CanonicalTraceJSON()
	if err != nil {
		t.Fatalf("[%s] CanonicalTraceJSON: %v", h.name, err)
	}
	return traceBytes
}

func TestDualHostIdenticalTraces(t *testing.T) {
	memHost := newHostHarness(t, "in-memory-host", false)
	defer memHost.close()
	memTrace := runCompleteDurableJobScenario(t, memHost)

	fileHost := newHostHarness(t, "persistent-file-host", true)
	defer fileHost.close()
	fileTrace := runCompleteDurableJobScenario(t, fileHost)

	if !bytes.Equal(memTrace, fileTrace) {
		t.Fatalf("APPLICATION TRACE DIVERGENCE between in-memory and persistent hosts!\n--- IN-MEMORY (%s) ---\n%s\n--- PERSISTENT (%s) ---\n%s",
			memHost.tracer.Digest(), string(memTrace), fileHost.tracer.Digest(), string(fileTrace))
	}
	events := memHost.tracer.Events()
	if len(events) < 25 {
		t.Fatalf("expected rich multi-profile trace (>=25 events), got %d", len(events))
	}
	// Verify all 6 profiles appear in the identical deterministic trace.
	seenProfiles := make(map[string]int)
	for _, ev := range events {
		seenProfiles[ev.Profile]++
	}
	for _, want := range []string{"store", "service", "workflow", "protocol", "cli", "client"} {
		if seenProfiles[want] == 0 {
			t.Fatalf("expected trace events from profile %q, got counts %v", want, seenProfiles)
		}
	}
	t.Logf("Dual-host trace MATCHED byte-for-byte (%d events, sha256=%s, profile_counts=%v)",
		len(events), memHost.tracer.Digest(), seenProfiles)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := CanonicalJSON(v)
	if err != nil {
		t.Fatalf("CanonicalJSON: %v", err)
	}
	return raw
}
`
