package profiles

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGenerateAllSixProfilesDeterministic(t *testing.T) {
	prog := DurableJobServiceProgram()

	if res, diags := ir.Verify(prog); diags.HasErrors() || !res.Valid {
		t.Fatalf("DurableJobServiceProgram failed ir.Verify: %v", diags)
	}
	if rep, diags := caps.Admit(prog, caps.TargetGoApp); diags.HasErrors() || !rep.Admitted {
		t.Fatalf("DurableJobServiceProgram failed caps.Admit(TargetGoApp): %v", diags)
	}

	b1, diags := Generate(prog, Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate(1) failed: %v", diags)
	}
	b2, diags := Generate(prog, Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate(2) failed: %v", diags)
	}

	// Verify all 6 P4 profiles are emitted.
	if len(b1.Manifest.Profiles) != 6 {
		t.Fatalf("expected 6 profiles, got %v", b1.Manifest.Profiles)
	}
	wantFiles := []string{
		"cli.go",
		"client.d.ts",
		"client.go",
		"client.mjs",
		"manifest.json",
		"protocol.go",
		"service.go",
		"store.go",
		"types.go",
		"workflow.go",
	}
	if len(b1.Files) != len(wantFiles) {
		t.Fatalf("expected %d files, got %d", len(wantFiles), len(b1.Files))
	}
	for i, wf := range wantFiles {
		if b1.Files[i].Path != wf {
			t.Fatalf("file[%d] = %q, want %q", i, b1.Files[i].Path, wf)
		}
		if b1.Files[i].SHA256 != b2.Files[i].SHA256 || !bytes.Equal(b1.Files[i].Content, b2.Files[i].Content) {
			t.Fatalf("non-deterministic output for %s", wf)
		}
	}
	if !b1.Manifest.ZeroNexumDeps {
		t.Fatalf("expected ZeroNexumDeps=true in manifest")
	}
	hb := b1.Manifest.HostBoundaries
	if !hb.OwnsListeners || !hb.OwnsDatabaseDrivers || !hb.OwnsCredentialsAuth || !hb.OwnsDurableCommits || !hb.OwnsFilesystemProcess || !hb.ExplicitMigrationGate {
		t.Fatalf("incomplete host boundary specification: %+v", hb)
	}
}

func TestGenerateSingleProfilesStandalone(t *testing.T) {
	prog := DurableJobServiceProgram()
	for _, prof := range AllProfiles() {
		t.Run(string(prof), func(t *testing.T) {
			bundle, diags := GenerateProfile(prog, prof, Options{PackageName: "singleprof"})
			if diags.HasErrors() {
				t.Fatalf("GenerateProfile(%s) failed: %v", prof, diags)
			}
			if len(bundle.Manifest.Profiles) != 1 || bundle.Manifest.Profiles[0] != prof {
				t.Fatalf("got profiles %v, want [%s]", bundle.Manifest.Profiles, prof)
			}
			if _, ok := bundle.ByPath["types.go"]; !ok {
				t.Fatalf("expected shared types.go in single-profile bundle")
			}
			if _, ok := bundle.ByPath[string(prof)+".go"]; !ok {
				t.Fatalf("expected %s.go in bundle", prof)
			}
		})
	}
}

func TestZeroNexumDependencyAndHostBoundaryAudit(t *testing.T) {
	// 1. Verify no Go source file in wire/fari5app/profiles itself imports nexum.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, ent.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(strings.ToLower(p), "nexum") {
				t.Fatalf("profiles package source %s illegally imports %q", ent.Name(), p)
			}
		}
	}

	// 2. Verify every generated Go and JS/TS file has zero Nexum imports, zero non-stdlib
	//    imports, and never grabs host-owned primitives (listeners, DB drivers, os.Exit, files, exec).
	bundle, diags := Generate(DurableJobServiceProgram(), Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate failed: %v", diags)
	}

	forbiddenHostCalls := []string{
		"net.Listen(",
		"http.ListenAndServe(",
		"http.ListenAndServeTLS(",
		"os.Exit(",
		"os.WriteFile(",
		"os.OpenFile(",
		"exec.Command(",
		"database/sql",
		"nexum/v3",
		"WillBeebe/nexum",
	}

	for _, gf := range bundle.Files {
		src := string(gf.Content)
		for _, forbidden := range forbiddenHostCalls {
			if strings.Contains(src, forbidden) {
				t.Fatalf("generated %s violates host/Nexum boundary with %q", gf.Path, forbidden)
			}
		}
		if gf.Language == "go" {
			pf, err := parser.ParseFile(fset, gf.Path, gf.Content, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("generated Go file %s failed AST parse: %v", gf.Path, err)
			}
			for _, imp := range pf.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if strings.Contains(p, ".") {
					t.Fatalf("generated Go file %s must use only Go stdlib, found non-stdlib import %q", gf.Path, p)
				}
			}
		}
	}
}

func TestGeneratedJSAndTSClientBindings(t *testing.T) {
	bundle, diags := Generate(DurableJobServiceProgram(), Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate failed: %v", diags)
	}

	mjs, ok := bundle.ByPath["client.mjs"]
	if !ok {
		t.Fatalf("missing client.mjs")
	}
	dts, ok := bundle.ByPath["client.d.ts"]
	if !ok {
		t.Fatalf("missing client.d.ts")
	}

	jsSrc := string(mjs.Content)
	tsSrc := string(dts.Content)

	// Balanced braces/parens/brackets check on emitted JS & TS.
	assertBalancedDelimiters(t, "client.mjs", jsSrc)
	assertBalancedDelimiters(t, "client.d.ts", tsSrc)

	// No unsafe escape hatches in JS client.
	for _, banned := range []string{"eval(", "new Function(", "innerHTML", "nexum"} {
		if strings.Contains(strings.ToLower(jsSrc), strings.ToLower(banned)) {
			t.Fatalf("client.mjs contains forbidden construct %q", banned)
		}
	}

	// Verify exports, methods, validators, retry config, and digest pins.
	for _, want := range []string{
		"export const PROGRAM_PINS",
		"export class FariClientError",
		"export class JobClient",
		"async submitJob(input)",
		"async getJob(input)",
		"async updateJob(input)",
		"async listJobs(input)",
		"export function validateSubmitJobRequest(",
		"export function validateJobRecord(",
		`TRANSPORT_LOST_RESPONSE`,
		bundle.Manifest.PlanDigest,
	} {
		if !strings.Contains(jsSrc, want) {
			t.Fatalf("client.mjs missing expected snippet %q", want)
		}
	}

	// Verify TypeScript declarations match 64-bit bigint|number semantics & all methods.
	for _, want := range []string{
		"export interface JobRecord",
		"version: bigint | number;",
		"export type JobStatus =",
		"export declare class JobClient",
		"submitJob(input: SubmitJobRequest): Promise<SubmitJobResponse>;",
		"getJob(input: GetJobRequest): Promise<GetJobResponse>;",
		"updateJob(input: UpdateJobRequest): Promise<UpdateJobResponse>;",
		"listJobs(input: ListJobsRequest): Promise<ListJobsResponse>;",
	} {
		if !strings.Contains(tsSrc, want) {
			t.Fatalf("client.d.ts missing expected declaration %q", want)
		}
	}
}

func TestNegativeValidationFailClosed(t *testing.T) {
	t.Run("migration_without_host_approval", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Stores[0].Migrations[0].RequiresHostApproval = false
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrAuth) {
			t.Fatalf("expected F5-AUTH for unapproved migration, got: %v", diags)
		}
	})

	t.Run("migration_version_cycle", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Stores[0].Migrations = append(prog.Stores[0].Migrations, ir.MigrationSpec{
			ID:                   "mig_v2_to_v1_cycle",
			FromVersion:          "v2",
			ToVersion:            "v1",
			RequiresHostApproval: true,
			Reversible:           true,
			Steps:                []string{"revert"},
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrProtocol) {
			t.Fatalf("expected F5-PROTOCOL for migration cycle, got: %v", diags)
		}
	})

	t.Run("client_retries_non_idempotent_post", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Services[0].Routes[0].IdempotencyKeyExpr = ""
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrRetry) {
			t.Fatalf("expected F5-RETRY for retrying POST without idempotency key, got: %v", diags)
		}
	})

	t.Run("client_route_type_mismatch", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Clients[0].Endpoints[0].InputType = ir.TNamed("GetJobRequest")
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for client/route input mismatch, got: %v", diags)
		}
	})

	t.Run("cli_missing_route_ref", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.CLIs[0].Commands[0].RouteRef = "nonexistent_route"
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrScope) {
			t.Fatalf("expected F5-SCOPE for missing CLI route_ref, got: %v", diags)
		}
	})

	t.Run("protocol_terminal_outgoing_transition", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Protocols[0].Transitions = append(prog.Protocols[0].Transitions, ir.ProtocolTransition{
			From: "completed", Sender: "worker", Receiver: "service",
			MessageName: "reopen_job", PayloadType: ir.TNamed("UpdateJobRequest"), To: "running",
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrProtocol) {
			t.Fatalf("expected F5-PROTOCOL for outgoing transition from terminal state, got: %v", diags)
		}
	})

	t.Run("incompatible_target_go_lib", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		_, diags := Generate(prog, Options{Target: caps.TargetGoLib})
		if !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET when targeting pure go_lib with P4 app, got: %v", diags)
		}
	})

	t.Run("nexum_import_rejected", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Imports = append(prog.Imports, ir.ImportPin{
			Module:          "github.com/WillBeebe/nexum/v3/nex",
			InterfaceDigest: "abc",
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrEffect) {
			t.Fatalf("expected F5-EFFECT for forbidden Nexum import, got: %v", diags)
		}
	})

	t.Run("write_to_dir_rejects_traversal", func(t *testing.T) {
		b := &Bundle{
			Files: []GeneratedFile{{Path: "../escape.go", Content: []byte("package bad")}},
		}
		if err := b.WriteToDir(filepath.Join(t.TempDir(), "out")); err == nil {
			t.Fatalf("expected path traversal rejection")
		}
	})

	t.Run("cross_profile_go_symbol_collision", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Services[0].Name = "job_store"
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected Go symbol collision error when store and service normalize to same identifier")
		}
	})

	t.Run("runtime_symbol_reservation_collision", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Types = append(prog.Types, ir.TypeDecl{
			Name: "StoreSnapshot",
			Body: ir.TRecord("", ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 32)}),
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected collision error for type StoreSnapshot colliding with store runtime symbol")
		}
	})

	t.Run("store_zero_max_records_and_bad_index", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Stores[0].Entities[0].MaxRecords = 0
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error for store entity with zero max_records")
		}
		prog = DurableJobServiceProgram()
		prog.Stores[0].Entities[0].Indexes = append(prog.Stores[0].Entities[0].Indexes, "missing_col")
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error for store index referencing non-existent field")
		}
	})

	t.Run("service_duplicate_normalized_route_and_bad_param", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Services[0].Routes = append(prog.Services[0].Routes, ir.RouteSpec{
			Name:       "get_job_dup",
			Method:     "GET",
			Path:       "/v1/jobs/{alt_id}",
			InputType:  ir.TNamed("GetJobRequest"),
			OutputType: ir.TNamed("GetJobResponse"),
			HandlerFn:  "handle_get_job",
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error for duplicate normalized route pattern and unbound {alt_id}")
		}
	})

	t.Run("protocol_dead_end_and_initial_terminal", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Protocols[0].Transitions = append(prog.Protocols[0].Transitions, ir.ProtocolTransition{
			From: "running", Sender: "worker", Receiver: "service",
			MessageName: "stall", PayloadType: ir.TNamed("UpdateJobRequest"), To: "stalled_nonterminal",
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrProtocol) {
			t.Fatalf("expected F5-PROTOCOL for non-terminal dead-end state, got: %v", diags)
		}

		prog = DurableJobServiceProgram()
		prog.Protocols[0].Terminals = append(prog.Protocols[0].Terminals, prog.Protocols[0].InitialState)
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrProtocol) {
			t.Fatalf("expected F5-PROTOCOL when initial state is also terminal, got: %v", diags)
		}
	})

	t.Run("cli_reserved_flag_and_bad_default", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.CLIs[0].Commands[0].Flags = append(prog.CLIs[0].Commands[0].Flags, ir.CLIFlagSpec{
			Name: "help", Short: "H", Type: ir.TBool(),
		})
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error for reserved --help flag")
		}

		prog = DurableJobServiceProgram()
		prog.CLIs[0].Commands[0].Flags[2].Default = "not-a-uint32"
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error for non-uint32 CLI flag default")
		}
	})

	t.Run("workflow_invalid_retry_bounds_and_missing_compensator", func(t *testing.T) {
		prog := DurableJobServiceProgram()
		prog.Workflows[0].Steps[0].Retry.InitialBackoffMS = 500
		prog.Workflows[0].Steps[0].Retry.MaxBackoffMS = 100
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error when initial backoff > max backoff")
		}

		prog = DurableJobServiceProgram()
		prog.Workflows[0].Steps[0].Compensator = "missing_comp_fn"
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasErrors() {
			t.Fatalf("expected error when compensator fn does not exist")
		}
	})

	t.Run("workflow_effect_and_unbindable_signature_compensators", func(t *testing.T) {
		// Effect name as workflow compensator must fail at generation (cannot be bound).
		prog := DurableJobServiceProgram()
		prog.Workflows[0].Steps[0].Compensator = "job_worker_cancel"
		_, diags := Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE when workflow compensator references effect, got: %v", diags)
		}

		// Wrong function signature compensator must fail at generation.
		prog = DurableJobServiceProgram()
		prog.Workflows[0].Steps[0].Compensator = "validate_priority"
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for wrong-signature workflow compensator, got: %v", diags)
		}

		// Wrong function signature step Fn must fail at generation.
		prog = DurableJobServiceProgram()
		prog.Workflows[0].Steps[0].Fn = "validate_priority"
		_, diags = Generate(prog, Options{RequireAll: true})
		if !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for wrong-signature workflow step Fn, got: %v", diags)
		}
	})

	t.Run("service_get_delete_non_scalar_fields_rejected", func(t *testing.T) {
		badFields := []struct {
			name string
			typ  *ir.Type
		}{
			{"choice", ir.TNamed("JobStatus")},
			{"seq", ir.TSeq(ir.TUtf8(1, 16), 0, 4)},
			{"bytes", ir.TBytes(0, 16)},
			{"record", ir.TNamed("JobRecord")},
		}
		for _, bf := range badFields {
			prog := DurableJobServiceProgram()
			prog.Types = append(prog.Types, ir.TypeDecl{
				Name: "BadGetReq",
				Body: ir.TRecord("", ir.FieldDecl{Name: "bad", Type: bf.typ}),
			})
			prog.Services[0].Routes = append(prog.Services[0].Routes, ir.RouteSpec{
				Name:       "bad_get_" + bf.name,
				Method:     "GET",
				Path:       "/v1/bad_" + bf.name,
				InputType:  ir.TNamed("BadGetReq"),
				OutputType: ir.TNamed("ListJobsResponse"),
				HandlerFn:  "handle_list_jobs",
			})
			_, diags := Generate(prog, Options{Profiles: []ProfileKind{ProfileService}})
			if !diags.HasCode(ir.ErrType) {
				t.Fatalf("expected F5-TYPE for GET route with %s field, got: %v", bf.name, diags)
			}
		}

		// DELETE with Record field must also be rejected.
		prog := DurableJobServiceProgram()
		prog.Types = append(prog.Types, ir.TypeDecl{
			Name: "BadDelReq",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64)},
				ir.FieldDecl{Name: "extra", Type: ir.TNamed("JobRecord")},
			),
		})
		prog.Services[0].Routes = append(prog.Services[0].Routes, ir.RouteSpec{
			Name:       "bad_del",
			Method:     "DELETE",
			Path:       "/v1/bad_del/{job_id}",
			InputType:  ir.TNamed("BadDelReq"),
			OutputType: ir.TNamed("ListJobsResponse"),
			HandlerFn:  "handle_list_jobs",
		})
		_, diags := Generate(prog, Options{Profiles: []ProfileKind{ProfileService}})
		if !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for DELETE route with record field, got: %v", diags)
		}
	})
}

func TestGeneratedJSClientBigIntExactSerialization(t *testing.T) {
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("gjs not installed; skipping live client.mjs BigInt execution check")
	}

	prog := DurableJobServiceProgram()
	bundle, diags := Generate(prog, Options{PackageName: "jobsvc", Profiles: []ProfileKind{ProfileClient}})
	if diags.HasErrors() {
		t.Fatalf("Generate failed: %v", diags)
	}
	dir := t.TempDir()
	if err := bundle.WriteToDir(dir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}

	script := `import { JobClient, canonicalSerialize, validateUpdateJobRequest } from './client.mjs';

// 1. canonicalSerialize must preserve exact 64-bit BigInt beyond 2^53 (9007199254740993n, NOT 9007199254740992).
const exact = canonicalSerialize({ expected_version: 9007199254740993n, job_id: "j1" });
if (!exact.includes('"expected_version":9007199254740993')) {
  throw new Error('BigInt precision lost in canonicalSerialize: ' + exact);
}

// 2. Live client method invocation sends exact BigInt in JSON body without Number() truncation.
let sentBody = '';
let sentUrl = '';
const cl = new JobClient({
  baseUrl: 'http://example.test',
  fetchImpl: async (url, init) => {
    sentUrl = url;
    sentBody = init.body || '';
    return {
      ok: true,
      status: 200,
      text: async () => JSON.stringify({
        job: {
          job_id: 'j1', idempotency_key: 'k1', payload: '{}', priority: 1,
          status: 'running', version: 2, attempts: 1, schema_tag: 'v1', result: '', last_error: ''
        },
        deduplicated: false,
        store_revision: 1,
        schema_version: 'v1'
      })
    };
  }
});

await cl.updateJob({
  job_id: 'j1',
  idempotency_key: 'k1',
  expected_version: 9007199254740993n,
  next_status: 'running',
  result: '',
  last_error: ''
});
if (!sentBody.includes('"expected_version":9007199254740993')) {
  throw new Error('JobClient.updateJob truncated BigInt: ' + sentBody);
}
if (sentUrl !== 'http://example.test/v1/jobs/j1') {
  throw new Error('unexpected URL: ' + sentUrl);
}

// 3. Unsafe JS number (> 2^53-1) must be rejected by validator so callers use BigInt.
let rejectedUnsafe = false;
try {
  validateUpdateJobRequest({
    job_id: 'j1',
    idempotency_key: 'k1',
    expected_version: 9007199254740992,
    next_status: 'running',
    result: '',
    last_error: ''
  });
} catch (e) {
  rejectedUnsafe = true;
}
if (!rejectedUnsafe) {
  throw new Error('expected unsafe JS number 2^53 to be rejected for UInt64');
}
print('JS_BIGINT_PARITY_OK');
`
	checkFile := filepath.Join(dir, "check_bigint.mjs")
	if err := os.WriteFile(checkFile, []byte(script), 0o600); err != nil {
		t.Fatalf("write check_bigint.mjs: %v", err)
	}
	cmd := exec.Command(gjsPath, "-m", checkFile)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs -m check_bigint.mjs failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "JS_BIGINT_PARITY_OK") {
		t.Fatalf("unexpected gjs output: %s", string(out))
	}
}

func TestProfileSubsetsStandalone(t *testing.T) {
	prog := DurableJobServiceProgram()
	subsets := []struct {
		name      string
		profiles  []ProfileKind
		wantFiles []string
	}{
		{
			name:      "cli_plus_client",
			profiles:  []ProfileKind{ProfileCLI, ProfileClient},
			wantFiles: []string{"cli.go", "client.go", "client.mjs", "client.d.ts", "types.go", "manifest.json"},
		},
		{
			name:      "service_plus_store",
			profiles:  []ProfileKind{ProfileService, ProfileStore},
			wantFiles: []string{"service.go", "store.go", "types.go", "manifest.json"},
		},
		{
			name:      "service_plus_client",
			profiles:  []ProfileKind{ProfileService, ProfileClient},
			wantFiles: []string{"service.go", "client.go", "client.mjs", "client.d.ts", "types.go", "manifest.json"},
		},
	}
	for _, tc := range subsets {
		t.Run(tc.name, func(t *testing.T) {
			b, diags := Generate(prog, Options{PackageName: "subpkg", Profiles: tc.profiles})
			if diags.HasErrors() {
				t.Fatalf("Generate(%v) failed: %v", tc.profiles, diags)
			}
			for _, wf := range tc.wantFiles {
				if _, ok := b.ByPath[wf]; !ok {
					t.Fatalf("missing expected file %s for profiles %v", wf, tc.profiles)
				}
			}
		})
	}
}

func TestBundleWriteNonClobberingAndRollback(t *testing.T) {
	t.Run("collision_preserves_existing_and_prevents_partial_publish", func(t *testing.T) {
		dir := t.TempDir()
		existingPath := filepath.Join(dir, "existing.go")
		origContent := []byte("package keep\n// do not overwrite\n")
		if err := os.WriteFile(existingPath, origContent, 0o600); err != nil {
			t.Fatalf("seed existing: %v", err)
		}

		b := &Bundle{
			Files: []GeneratedFile{
				{Path: "a_first.go", Content: []byte("package test\n")},
				{Path: "sub/b_second.go", Content: []byte("package test\n")},
				{Path: "existing.go", Content: []byte("package overwritten\n")},
			},
		}
		err := b.WriteToDir(dir)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected os.ErrExist collision error, got: %v", err)
		}
		got, err := os.ReadFile(existingPath)
		if err != nil || !bytes.Equal(got, origContent) {
			t.Fatalf("existing file mutated or lost: err=%v got=%q", err, string(got))
		}
		if _, err := os.Stat(filepath.Join(dir, "a_first.go")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no partial file a_first.go after pre-flight collision, stat err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "sub")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no partial directory sub/ after pre-flight collision, stat err=%v", err)
		}
	})

	t.Run("mid_write_failure_rolls_back_all_created_files_and_dirs", func(t *testing.T) {
		dir := t.TempDir()
		unrelated := filepath.Join(dir, "keep_unrelated.txt")
		if err := os.WriteFile(unrelated, []byte("keep-me"), 0o644); err != nil {
			t.Fatalf("seed unrelated: %v", err)
		}
		b := &Bundle{
			Files: []GeneratedFile{
				{Path: "nested/sub/a.go", Content: []byte("package p\n")},
				{Path: "nested/sub/b.go", Content: []byte("package p\n")},
				{Path: "top.go", Content: []byte("package p\n")},
			},
		}
		boom := errors.New("simulated disk full mid-bundle")
		err := b.writeToDirWithHook(dir, func(rel string) error {
			if rel == "top.go" {
				return boom
			}
			return nil
		})
		if !errors.Is(err, boom) {
			t.Fatalf("expected simulated hook error, got: %v", err)
		}
		// Previously created files & directories must all be removed.
		for _, p := range []string{"nested/sub/a.go", "nested/sub/b.go", "nested/sub", "nested", "top.go"} {
			if _, statErr := os.Lstat(filepath.Join(dir, p)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("expected rollback of %q, lstat err=%v", p, statErr)
			}
		}
		// Unrelated pre-existing file must remain untouched.
		got, err := os.ReadFile(unrelated)
		if err != nil || string(got) != "keep-me" {
			t.Fatalf("unrelated pre-existing file affected by rollback: err=%v got=%q", err, string(got))
		}
	})

	t.Run("duplicate_backslash_and_symlink_rejections", func(t *testing.T) {
		dir := t.TempDir()
		bDup := &Bundle{
			Files: []GeneratedFile{
				{Path: "a.go", Content: []byte("package p")},
				{Path: "./a.go", Content: []byte("package p")},
			},
		}
		if err := bDup.WriteToDir(dir); err == nil {
			t.Fatalf("expected duplicate relative path rejection")
		}
		bSlash := &Bundle{
			Files: []GeneratedFile{{Path: `sub\bad.go`, Content: []byte("package p")}},
		}
		if err := bSlash.WriteToDir(dir); err == nil {
			t.Fatalf("expected backslash path rejection")
		}

		// Symlink intermediate path must be rejected inside OpenRoot pre-flight.
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, "sym")); err == nil {
			bSym := &Bundle{
				Files: []GeneratedFile{{Path: "sym/pwn.go", Content: []byte("package p")}},
			}
			if err := bSym.WriteToDir(dir); err == nil {
				t.Fatalf("expected symlink intermediate directory rejection")
			}
			if _, statErr := os.Stat(filepath.Join(outside, "pwn.go")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("write escaped through symlink!")
			}
		}
	})

	t.Run("write_files_exclusive_shared_helper", func(t *testing.T) {
		dir := t.TempDir()
		files := map[string][]byte{
			"one.go":     []byte("package p\n"),
			"sub/two.go": []byte("package p\n"),
		}
		if err := WriteFilesExclusive(dir, files, 0o644); err != nil {
			t.Fatalf("WriteFilesExclusive clean dir failed: %v", err)
		}
		if err := WriteFilesExclusive(dir, files, 0o644); !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected os.ErrExist on second WriteFilesExclusive, got: %v", err)
		}
	})
}

func TestParseProfile(t *testing.T) {
	for _, p := range AllProfiles() {
		got, err := ParseProfile(string(p))
		if err != nil || got != p {
			t.Fatalf("ParseProfile(%q) = (%q, %v)", p, got, err)
		}
	}
	if _, err := ParseProfile("unknown"); err == nil {
		t.Fatalf("expected error for unknown profile")
	}
}

func assertBalancedDelimiters(t *testing.T, name, src string) {
	t.Helper()
	var stack []rune
	inSingle, inDouble, inTick, inLineComment, escaped := false, false, false, false, false
	for i, r := range src {
		if inLineComment {
			if r == '\n' {
				inLineComment = false
			}
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if inSingle || inDouble || inTick {
			if r == '\\' {
				escaped = true
				continue
			}
			if inSingle && r == '\'' {
				inSingle = false
			} else if inDouble && r == '"' {
				inDouble = false
			} else if inTick && r == '`' {
				inTick = false
			}
			continue
		}
		if r == '/' && i+1 < len(src) && src[i+1] == '/' {
			inLineComment = true
			continue
		}
		switch r {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inTick = true
		case '{', '(', '[':
			stack = append(stack, r)
		case '}', ')', ']':
			if len(stack) == 0 {
				t.Fatalf("%s: unmatched closing %q at offset %d", name, r, i)
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if (r == '}' && top != '{') || (r == ')' && top != '(') || (r == ']' && top != '[') {
				t.Fatalf("%s: mismatched %q vs %q at offset %d", name, top, r, i)
			}
		}
	}
	if len(stack) != 0 {
		t.Fatalf("%s: unclosed delimiters %q", name, string(stack))
	}
}
