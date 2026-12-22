package profiles

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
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
