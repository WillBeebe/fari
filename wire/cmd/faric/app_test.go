package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari5app/assess"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

const testP4AppSrc = `fari 5
export application job_hub

record JobReq
    id: Utf8<1, 32>
end

record JobState
    count: Int64
    last_id: Utf8<0, 32>
end

record JobReply
    ok: Bool
    count: Int64
end

effect run_job
    kind external
    request JobReq
    result JobReply
    capability "jobs.run"
    max_calls 16
    max_request_bytes 4096
    max_result_bytes 4096
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
    compensator undo_job
end

effect undo_job
    kind compensate
    request JobReq
    result Unit
    capability "jobs.undo"
    max_calls 16
    max_request_bytes 4096
    max_result_bytes 64
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
end

export pure fn handle_route(req: JobReq) -> JobReply
    JobReply { ok: true, count: 1 }
end

export pure fn run_workflow_step(st: JobState) -> JobState
    JobState { count: st.count + 1, last_id: st.last_id }
end

export pure fn undo_workflow_step(st: JobState) -> JobState
    JobState { count: st.count, last_id: st.last_id }
end

export pure fn init_sm(req: JobReq) -> JobState
    JobState { count: 0, last_id: req.id }
end

store JobsDB
    kind relational
    version "2"
    entity jobs key Utf8<1, 32> value JobState max_records 1000 index last_id unique last_id
    transaction create_job reads jobs writes jobs max_ops 4
    migration m1_2 from "1" to "2" host_approval true reversible true step "add index"
end

service JobsService
    version "1.0.0"
    store JobsDB
    limits max_calls 64 max_wall_time 5000 ms
    route submit POST "/jobs" input JobReq output JobReply handler handle_route auth "bearer" idempotency_key "input.id"
end

workflow JobPipeline
    input JobReq
    state JobState
    output JobReply
    checkpoint state JobState pending_tickets 4 require_exact_pins true
    compensation_order reverse_sequential
    step exec fn run_workflow_step compensator undo_workflow_step retry max_attempts 2 backoff fixed initial_backoff 50 ms max_backoff 200 ms idempotent_only true timeout 5000 ms
end

protocol JobProto
    roles client, server
    initial Idle
    terminals Done
    transition Idle -> Done client to server Submit: JobReq deadline 3000 ms
end

cli jobs_cli
    summary "Manage durable jobs"
    command run description "Submit a job" handler handle_route route submit arg id: Utf8<1, 32> required flag verbose: Bool short "v" default "false"
end

client JobsClient
    service JobsService
    auth "bearer"
    endpoint submit route submit input JobReq output JobReply retry max_attempts 2 backoff linear initial_backoff 100 ms max_backoff 500 ms idempotent_only true timeout 3000 ms
end
`

const testWebUISrc = `fari 5
export application web_dash

record UIState
    open: Bool
    count: Int64
end

choice UIEvent
    Toggle
end

ui JobsUI
    interactive true
    root Dashboard
    escape_html true
    keyboard_nav true
    reduced_motion true
    route "/" component Dashboard title "Jobs"
    style base_css scope "panel" reduced_motion true
        token "gap" "8px"
        rule ".panel" { "display": "grid", "gap": "8px" }
    end
    component Dashboard
        state UIState
        init UIState { open: false, count: 0 }
        event UIEvent
        keyed_patching true
        on Toggle(ev: UIEvent)
            UIState { open: !state.open, count: state.count + 1 }
        end
        view
            element "main" class "panel" on click -> Toggle do
                text "Jobs Dashboard"
                svg width 320 height 180 max_elements 64 view_box "0 0 320 180"
                canvas width 320 height 180 max_ops 128
            end
    end
end
`

const testSwiftUISrc = `fari 5
export application swift_dash

record UIState
    expanded: Bool
end

choice UIEvent
    Toggle
end

ui MobileUI
    interactive true
    root HomeView
    escape_html true
    component HomeView
        state UIState
        init UIState { expanded: false }
        event UIEvent
        on Toggle(ev: UIEvent)
            UIState { expanded: !state.expanded }
        end
        view
            element "vstack" class "panel" do
                text "Mobile Dashboard"
            end
    end
end
`

const testP7AppSrc = `fari 5
export application p7_prop_app

export pure fn abs_inc(x: Int64) -> Int64
    if x >= 0 then x + 1 else (0 - x) + 1 end
end

export pure fn always_pos(x: Int64) -> Bool
    abs_inc(x) > 0
end

export pure fn bad_prop_check(x: Int64) -> Bool
    x < 5
end

generator gen_small
    kind int_range
    output Int64
    min_int -20
    max_int 20
end

property prop_always_pos
    forall n: Int64 from gen_small
    invariant always_pos(n)
    max_cases 25
    shrink_max_steps 16
    virtual_clock true
    differential false
end

scenario scen_eval_call
    entry always_pos
    seed 42
    event at 100 ms call 5
    assert ok_check always_pos(5) "positive invariant"
end
`

const testFailingP7AppSrc = `fari 5
export application p7_fail_app

export pure fn below_five(x: Int64) -> Bool
    x < 5
end

generator gen_zero_ten
    kind int_range
    output Int64
    min_int 0
    max_int 10
end

property prop_fails
    forall n: Int64 from gen_zero_ten
    invariant below_five(n)
    max_cases 30
    shrink_max_steps 16
end
`

func TestFaricAppFeatureGateAndCapsJSON(t *testing.T) {
	healthPath := "../../fari5app/examples/health_fold.fari"
	t.Setenv("FARI_EXPERIMENTAL_APP", "")

	// Must fail closed without -experimental-app or FARI_EXPERIMENTAL_APP=1.
	for _, envVal := range []string{"", "0", "false"} {
		t.Setenv("FARI_EXPERIMENTAL_APP", envVal)
		for _, args := range [][]string{
			{"app", "-caps-json"},
			{"app", "-profile", "go", healthPath},
		} {
			if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "FARI_EXPERIMENTAL_APP=1") {
				t.Fatalf("%v (env=%q) expected feature gate error, got: %v", args, envVal, err)
			}
		}
	}
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	if err := command([]string{"-experimental-app", "go", healthPath}); err == nil {
		t.Fatal("expected -experimental-app go prefix rejection")
	}

	// Enabled via -experimental-app (and alternate prefix syntax `-experimental-app app`).
	for _, args := range [][]string{
		{"app", "-experimental-app", "-caps-json"},
		{"-experimental-app", "app", "-caps-json"},
	} {
		out, err := captureCommandStdout(t, args)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var mat caps.CapabilityMatrix
		if err := json.Unmarshal([]byte(out), &mat); err != nil {
			t.Fatalf("invalid capability matrix JSON: %v\n%s", err, out)
		}
		if len(mat.Targets) < 8 || mat.FeatureMatrix["erlang_otp"][string(caps.FeatSupervision)] != true {
			t.Fatalf("unexpected capability matrix: targets=%d", len(mat.Targets))
		}
	}

	// -caps-json rejects incompatible flags and positional arguments.
	for _, args := range [][]string{
		{"app", "-experimental-app", "-caps-json", healthPath},
		{"app", "-experimental-app", "-caps-json", "-profile", "go"},
		{"app", "-experimental-app", "-caps-json", "-package", "foo"},
		{"app", "-experimental-app", "-caps-json", "-importer", "example.org/apps/x"},
		{"app", "-experimental-app", "-caps-json", "-outdir", t.TempDir()},
		{"app", "-experimental-app", "-caps-json", "-o", filepath.Join(t.TempDir(), "bad.txt")},
	} {
		if err := command(args); err == nil {
			t.Fatalf("%v should fail", args)
		}
	}

	// Enabled via FARI_EXPERIMENTAL_APP=1 with -o matrix.json + overwrite refusal.
	t.Setenv("FARI_EXPERIMENTAL_APP", "1")
	matPath := filepath.Join(t.TempDir(), "caps.json")
	if err := command([]string{"app", "-caps-json", "-o", matPath}); err != nil {
		t.Fatalf("FARI_EXPERIMENTAL_APP=1 failed: %v", err)
	}
	if err := command([]string{"app", "-caps-json", "-o", matPath}); err == nil {
		t.Fatal("expected refuse-to-overwrite error on existing matrix file")
	}

	// Explicit -experimental-app=false MUST override FARI_EXPERIMENTAL_APP=1 across all gated commands.
	for _, args := range [][]string{
		{"app", "-experimental-app=false", "-caps-json"},
		{"-experimental-app=false", "app", "-caps-json"},
		{"--experimental-app=false", "app", "-caps-json"},
		{"-experimental-app", "app", "-experimental-app=false", "-caps-json"},
		{"test", "-experimental-app=false", healthPath},
		{"-experimental-app=false", "test", healthPath},
		{"check", "-experimental-app=false", healthPath},
		{"-experimental-app=false", "check", healthPath},
		{"fmt", "-experimental-app=false", healthPath},
		{"-experimental-app=false", "fmt", healthPath},
		{"explain", "-experimental-app=false", healthPath},
		{"-experimental-app=false", "explain", healthPath},
		{"interface", "-experimental-app=false", "-module", "example.org/apps/health_fold", healthPath},
		{"-experimental-app=false", "interface", "-module", "example.org/apps/health_fold", healthPath},
	} {
		if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "FARI_EXPERIMENTAL_APP=1") {
			t.Fatalf("%v with FARI_EXPERIMENTAL_APP=1 expected opt-in gate error, got: %v", args, err)
		}
	}
	if _, err := captureCommandStdout(t, []string{"-experimental-app=bogus", "app", "-caps-json"}); err == nil {
		t.Fatal("expected error for invalid boolean prefix -experimental-app=bogus")
	}
	if _, err := captureCommandStdout(t, []string{"-experimental-app=false", "app", "-experimental-app=true", "-caps-json"}); err != nil {
		t.Fatalf("last-flag-wins -experimental-app=true failed: %v", err)
	}

	// Non-app conversation and Fari 4 commands stay usable without opt-in.
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	if _, err := captureCommandStdout(t, []string{"check", "../../../examples/fari5/caption.fari"}); err != nil {
		t.Fatalf("non-app check failed without opt-in: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"fmt", "../../../examples/fari5/caption.fari"}); err != nil {
		t.Fatalf("non-app fmt failed without opt-in: %v", err)
	}
}

func TestFaricApplicationCheckExplainFmtInterfaceAndDisjointness(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	dir := t.TempDir()
	healthPath := "../../fari5app/examples/health_fold.fari"
	healthSrc, err := os.ReadFile(healthPath)
	if err != nil {
		t.Fatal(err)
	}
	unfmtPath := filepath.Join(dir, "unfmt.fari")
	if err := os.WriteFile(unfmtPath, []byte("fari 5\nexport application demo_fmt\nexport pure fn inc(x: Int64) -> Int64\nx+1\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// check, fmt, explain, interface on export application MUST fail without opt-in.
	for _, args := range [][]string{
		{"check", healthPath},
		{"fmt", unfmtPath},
		{"explain", healthPath},
		{"explain", "-json", healthPath},
		{"interface", "-module", "example.org/apps/health_fold", healthPath},
	} {
		if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "FARI_EXPERIMENTAL_APP=1") {
			t.Fatalf("%v expected opt-in gate error without flag/env, got: %v", args, err)
		}
	}

	// check (both flag placements + env opt-in)
	for _, args := range [][]string{
		{"check", "-experimental-app", healthPath},
		{"-experimental-app", "check", healthPath},
	} {
		outChk, err := captureCommandStdout(t, args)
		if err != nil || !strings.Contains(outChk, "OK") {
			t.Fatalf("%v failed: err=%v out=%q", args, err, outChk)
		}
	}

	// fmt on unformatted application source
	fmtOut, err := captureCommandStdout(t, []string{"fmt", "-experimental-app", unfmtPath})
	if err != nil || !strings.Contains(fmtOut, "    x + 1") {
		t.Fatalf("faric fmt -experimental-app failed: err=%v out=%q", err, fmtOut)
	}
	if outPref, err := captureCommandStdout(t, []string{"-experimental-app", "fmt", unfmtPath}); err != nil || outPref != fmtOut {
		t.Fatalf("-experimental-app fmt failed: err=%v", err)
	}

	// explain + explain -json
	expText, err := captureCommandStdout(t, []string{"explain", "-experimental-app", healthPath})
	if err != nil || !strings.Contains(expText, "abi: fari.application/1") {
		t.Fatalf("faric explain text failed: err=%v out=%q", err, expText)
	}
	expJSON, err := captureCommandStdout(t, []string{"-experimental-app", "explain", "-json", healthPath})
	if err != nil {
		t.Fatalf("faric explain -json failed: %v", err)
	}
	var rep ir.ExplainReport
	if err := json.Unmarshal([]byte(expJSON), &rep); err != nil || rep.ABI != ir.ABI || rep.PlanDigest == "" || rep.InterfaceDigest == "" {
		t.Fatalf("invalid ExplainReport JSON: err=%v rep=%+v", err, rep)
	}

	// interface + verified LoadApplication + faric check -interfaces-only -modules
	depDir := filepath.Join(dir, "deps")
	leafID := "example.org/apps/leaf_app"
	leafSrc := []byte("fari 5\nexport application leaf_app\nexport pure fn leaf_fn(x: Int64) -> Int64\n  x + 1\nend\n")
	leafFari := filepath.Join(depDir, leafID+".fari")
	leafJSON := filepath.Join(depDir, leafID+".json")
	if err := os.MkdirAll(filepath.Dir(leafFari), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafFari, leafSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"interface", "-experimental-app", "-module", leafID, "-o", leafJSON, leafFari}); err != nil {
		t.Fatalf("faric interface leaf failed: %v", err)
	}
	var leafIface modules.ApplicationInterface
	rawLeaf, _ := os.ReadFile(leafJSON)
	if err := json.Unmarshal(rawLeaf, &leafIface); err != nil {
		t.Fatal(err)
	}

	modID := "example.org/apps/health_fold"
	depFari := filepath.Join(depDir, modID+".fari")
	depJSON := filepath.Join(depDir, modID+".json")
	midSrc := append([]byte(nil), healthSrc...)
	midSrc = bytes.Replace(midSrc, []byte("export application health_fold\n"), []byte("export application health_fold\nimport \""+leafID+"\" interface \"sha256:"+leafIface.Pin.Digest+"\"\n"), 1)
	if err := os.WriteFile(depFari, midSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"-experimental-app", "interface", "-module", modID, "-modules", depDir, "-o", depJSON, depFari}); err != nil {
		t.Fatalf("faric interface app failed: %v", err)
	}
	rawIface, err := os.ReadFile(depJSON)
	if err != nil {
		t.Fatal(err)
	}
	var appIface modules.ApplicationInterface
	if err := json.Unmarshal(rawIface, &appIface); err != nil || appIface.ABI != modules.ApplicationABI || appIface.Pin.Digest == "" {
		t.Fatalf("unexpected ApplicationInterface: err=%v iface=%+v", err, appIface)
	}

	consumerPath := filepath.Join(dir, "consumer.fari")
	consumerSrc := "fari 5\nexport application app_consumer\nimport \"" + modID + "\" interface \"sha256:" + appIface.Pin.Digest + "\"\nexport pure fn id_ok(x: Int64) -> Int64\nx\nend\n"
	if err := os.WriteFile(consumerPath, []byte(consumerSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	// Missing -modules when imports exist MUST fail.
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", consumerPath}); err == nil {
		t.Fatal("expected missing -modules error when application imports modules")
	}
	// -interfaces-only without -modules MUST fail.
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-interfaces-only", "-module", "example.org/apps/consumer", consumerPath}); err == nil {
		t.Fatal("expected -interfaces-only without -modules to fail")
	}
	// Supported with -modules (both with and without -module).
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err != nil {
		t.Fatalf("faric check with app module pin failed: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-modules", depDir, consumerPath}); err != nil {
		t.Fatalf("faric check -modules without -module failed: %v", err)
	}
	// FARI_EXPERIMENTAL_APP=1 also enables check/fmt/explain/interface.
	t.Run("env_opt_in", func(t *testing.T) {
		t.Setenv("FARI_EXPERIMENTAL_APP", "1")
		if _, err := captureCommandStdout(t, []string{"check", "-modules", depDir, consumerPath}); err != nil {
			t.Fatalf("FARI_EXPERIMENTAL_APP=1 check failed: %v", err)
		}
	})
	// Interface-only check after removing provider sources must still succeed if descriptors exist.
	if err := os.Remove(depFari); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-interfaces-only", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err != nil {
		t.Fatalf("faric check -interfaces-only failed: %v", err)
	}
	// Missing transitive descriptor MUST fail closed even in -interfaces-only mode.
	leafBackup, _ := os.ReadFile(leafJSON)
	if err := os.Remove(leafJSON); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-interfaces-only", "-modules", depDir, consumerPath}); err == nil {
		t.Fatal("expected failure when transitive dependency descriptor is missing")
	}
	_ = os.WriteFile(leafJSON, leafBackup, 0o600)

	// Wrong pin digest must fail.
	badConsumer := strings.Replace(consumerSrc, appIface.Pin.Digest, strings.Repeat("0", 64), 1)
	if err := os.WriteFile(consumerPath, []byte(badConsumer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-interfaces-only", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err == nil {
		t.Fatal("expected pin mismatch failure")
	}

	// Unsupported flags/options on check/fmt/explain/interface and legacy commands must reject cleanly.
	for _, args := range [][]string{
		{"interface", "-experimental-app", healthPath},
		{"fmt", "-experimental-app", "-json", unfmtPath},
		{"check", "-experimental-app", "-json", healthPath},
		{"explain", "-experimental-app", "-o", filepath.Join(dir, "exp.json"), healthPath},
		{"rust", "-o", filepath.Join(dir, "bad.rs"), healthPath},
		{"go", "-o", filepath.Join(dir, "bad.go"), healthPath},
		{"build", "-target", "go", "-o", filepath.Join(dir, "bad"), healthPath},
	} {
		if _, err := captureCommandStdout(t, args); err == nil {
			t.Fatalf("%v expected rejection", args)
		}
	}
	for _, args := range [][]string{
		{"rust", "-o", filepath.Join(dir, "bad.rs"), healthPath},
		{"go", "-o", filepath.Join(dir, "bad.go"), healthPath},
		{"build", "-target", "go", "-o", filepath.Join(dir, "bad"), healthPath},
	} {
		if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
			t.Fatalf("%v expected F5-TARGET rejection, got %v", args, err)
		}
	}
}

func TestFaricAppAllProfilesAndAdmissions(t *testing.T) {
	dir := t.TempDir()
	healthPath := "../../fari5app/examples/health_fold.fari"
	otpPath := "../../fari5app/examples/quorum_orch.fari"
	p4Path := filepath.Join(dir, "p4_app.fari")
	webPath := filepath.Join(dir, "web_ui.fari")
	swiftPath := filepath.Join(dir, "swift_ui.fari")

	if err := os.WriteFile(p4Path, []byte(testP4AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(webPath, []byte(testWebUISrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(swiftPath, []byte(testSwiftUISrc), 0o600); err != nil {
		t.Fatal(err)
	}

	// P1 multi-target codegen: go, js (+dts), python (+stubs), otp (+elixir & -outdir).
	goOut := filepath.Join(dir, "health.go")
	if err := command([]string{"app", "-experimental-app", "-profile", "go", "-package", "healthfold", "-o", goOut, healthPath}); err != nil {
		t.Fatalf("profile go failed: %v", err)
	}
	if b, err := os.ReadFile(goOut); err != nil || !bytes.Contains(b, []byte("package healthfold")) {
		t.Fatalf("unexpected go output: %v", err)
	}

	jsOut := filepath.Join(dir, "health.mjs")
	if err := command([]string{"app", "-experimental-app", "-profile", "js", "-dts", "-o", jsOut, healthPath}); err != nil {
		t.Fatalf("profile js failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "health.d.ts")); err != nil {
		t.Fatalf("missing sibling .d.ts: %v", err)
	}

	pyOut := filepath.Join(dir, "health.py")
	if err := command([]string{"app", "-experimental-app", "-profile", "python", "-stubs", "-o", pyOut, healthPath}); err != nil {
		t.Fatalf("profile python failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "health.pyi")); err != nil {
		t.Fatalf("missing sibling .pyi: %v", err)
	}

	otpDir := filepath.Join(dir, "otp_bundle")
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-module", "quorum_orch", "-outdir", otpDir, otpPath}); err != nil {
		t.Fatalf("profile otp -outdir failed: %v", err)
	}
	for _, want := range []string{"quorum_orch.erl", "quorum_orch_sup.erl", "quorum_orch_client.ex"} {
		if _, err := os.Stat(filepath.Join(otpDir, want)); err != nil {
			t.Fatalf("missing OTP bundle file %s: %v", want, err)
		}
	}
	if supRaw, err := os.ReadFile(filepath.Join(otpDir, "quorum_orch_sup.erl")); err != nil {
		t.Fatal(err)
	} else {
		for _, child := range []string{"-module('quorum_orch_sup').", "w1", "w2", "w3"} {
			if !bytes.Contains(supRaw, []byte(child)) {
				t.Fatalf("otp -outdir quorum_orch_sup.erl missing %q", child)
			}
		}
	}

	// Supervised OTP -o writes sibling <mod>_sup.erl preserving declared children (with and without -elixir).
	otpSingleDir := filepath.Join(dir, "otp_single")
	if err := os.MkdirAll(otpSingleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otpSingleOut := filepath.Join(otpSingleDir, "quorum_orch.erl")
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-o", otpSingleOut, otpPath}); err != nil {
		t.Fatalf("profile otp -o supervised failed: %v", err)
	}
	if _, err := os.Stat(otpSingleOut); err != nil {
		t.Fatalf("missing primary supervised OTP file: %v", err)
	}
	supSinglePath := filepath.Join(otpSingleDir, "quorum_orch_sup.erl")
	if supRaw, err := os.ReadFile(supSinglePath); err != nil {
		t.Fatalf("missing sibling supervised OTP file %s: %v", supSinglePath, err)
	} else {
		for _, child := range []string{"-module('quorum_orch_sup').", "w1", "w2", "w3"} {
			if !bytes.Contains(supRaw, []byte(child)) {
				t.Fatalf("otp -o quorum_orch_sup.erl missing %q", child)
			}
		}
	}

	otpExDir := filepath.Join(dir, "otp_with_ex")
	if err := os.MkdirAll(otpExDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otpExOut := filepath.Join(otpExDir, "quorum_ex.erl")
	otpExClient := filepath.Join(otpExDir, "quorum_ex.ex")
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-o", otpExOut, "-elixir", otpExClient, otpPath}); err != nil {
		t.Fatalf("profile otp -o -elixir supervised failed: %v", err)
	}
	for _, want := range []string{otpExOut, filepath.Join(otpExDir, "quorum_ex_sup.erl"), otpExClient} {
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("missing supervised OTP+Elixir sibling %s: %v", want, err)
		}
	}
	if supRaw, err := os.ReadFile(filepath.Join(otpExDir, "quorum_ex_sup.erl")); err != nil ||
		!bytes.Contains(supRaw, []byte("w1")) || !bytes.Contains(supRaw, []byte("w2")) || !bytes.Contains(supRaw, []byte("w3")) {
		t.Fatalf("supervised OTP+Elixir supervisor missing children: err=%v", err)
	}

	// Supervised OTP to stdout MUST fail (and never emit -elixir side-file).
	noStdoutEx := filepath.Join(dir, "no_stdout_sup.ex")
	for _, badArgs := range [][]string{
		{"app", "-experimental-app", "-profile", "otp", otpPath},
		{"app", "-experimental-app", "-profile", "otp", "-o", "-", otpPath},
		{"app", "-experimental-app", "-profile", "otp", "-elixir", noStdoutEx, otpPath},
	} {
		if _, err := captureCommandStdout(t, badArgs); err == nil {
			t.Fatalf("%v must fail for supervised OTP stdout", badArgs)
		}
	}
	if _, err := os.Stat(noStdoutEx); err == nil {
		t.Fatal("failed supervised OTP stdout left behind -elixir file")
	}

	// Non-supervised OTP still supports stdout (>64 KiB pipe drain regression) and single -o without creating a _sup.erl file.
	outOTP, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", "otp", healthPath})
	if err != nil || !strings.Contains(outOTP, "-module('health_fold').") {
		t.Fatalf("non-supervised OTP stdout failed: err=%v", err)
	}
	if len(outOTP) <= 64*1024 {
		t.Fatalf("expected >64 KiB OTP stdout for large-pipe drain regression, got %d bytes", len(outOTP))
	}
	if outGo, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", "go", "-o", "-", otpPath}); err != nil || !strings.Contains(outGo, "package ") || len(outGo) <= 64*1024 {
		t.Fatalf("large Go -o - stdout regression failed: err=%v len=%d", err, len(outGo))
	}
	unsupOut := filepath.Join(dir, "health_unsup.erl")
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-o", unsupOut, healthPath}); err != nil {
		t.Fatalf("non-supervised OTP -o failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "health_unsup_sup.erl")); err == nil {
		t.Fatal("non-supervised OTP unexpectedly created _sup.erl")
	}

	// P4 profiles: service, workflow, store, protocol, cli, client, and unified bundle.
	for _, prof := range []string{"service", "workflow", "store", "protocol", "cli", "client"} {
		outDir := filepath.Join(dir, "prof_"+prof)
		if err := command([]string{"app", "-experimental-app", "-profile", prof, "-package", "jobhub", "-outdir", outDir, p4Path}); err != nil {
			t.Fatalf("profile %s failed: %v", prof, err)
		}
		entries, err := os.ReadDir(outDir)
		if err != nil || len(entries) < 3 {
			t.Fatalf("profile %s wrote incomplete outdir: len=%d err=%v", prof, len(entries), err)
		}
		// Reject -o *.go / -o - / omitted output for multi-file P4 profiles.
		badGo := filepath.Join(dir, prof+"_single.go")
		for _, badArgs := range [][]string{
			{"app", "-experimental-app", "-profile", prof, "-o", badGo, p4Path},
			{"app", "-experimental-app", "-profile", prof, "-o", "-", p4Path},
			{"app", "-experimental-app", "-profile", prof, p4Path},
		} {
			if err := command(badArgs); err == nil {
				t.Fatalf("%v should reject incomplete P4 output", badArgs)
			}
		}
		if _, err := os.Stat(badGo); err == nil {
			t.Fatalf("unexpected file written for rejected single-go P4 output %s", badGo)
		}
	}
	svcManifest := filepath.Join(dir, "service_manifest.json")
	if err := command([]string{"app", "-experimental-app", "-profile", "service", "-package", "jobhub", "-o", svcManifest, p4Path}); err != nil {
		t.Fatalf("profile service -o manifest.json failed: %v", err)
	}

	// -profile bundle emits all declared P4 profiles via profiles.Generate.
	bundleDir := filepath.Join(dir, "prof_bundle")
	if err := command([]string{"app", "-experimental-app", "-profile", "bundle", "-package", "jobhub", "-outdir", bundleDir, p4Path}); err != nil {
		t.Fatalf("profile bundle -outdir failed: %v", err)
	}
	for _, want := range []string{"types.go", "service.go", "workflow.go", "store.go", "protocol.go", "cli.go", "client.go", "client.mjs", "client.d.ts", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(bundleDir, want)); err != nil {
			t.Fatalf("missing bundle file %s: %v", want, err)
		}
	}
	bundleManifest := filepath.Join(dir, "bundle_manifest.json")
	if err := command([]string{"app", "-experimental-app", "-profile", "bundle", "-package", "jobhub", "-o", bundleManifest, p4Path}); err != nil {
		t.Fatalf("profile bundle -o manifest.json failed: %v", err)
	}
	rawMan, err := os.ReadFile(bundleManifest)
	if err != nil {
		t.Fatal(err)
	}
	var manMap map[string]any
	if err := json.Unmarshal(rawMan, &manMap); err != nil || manMap["schema_version"] != "fari5app.profiles/1" {
		t.Fatalf("unexpected bundle manifest JSON: err=%v raw=%s", err, rawMan)
	}
	if profs, _ := manMap["profiles"].([]any); len(profs) != 6 {
		t.Fatalf("expected 6 declared profiles in bundle manifest, got %v", manMap["profiles"])
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "bundle", "-o", filepath.Join(dir, "bundle.go"), p4Path}); err == nil {
		t.Fatal("profile bundle must reject -o bundle.go")
	}

	// Reject unsupported/ignored flags and conflicting outputs.
	for _, badArgs := range [][]string{
		{"app", "-experimental-app", "-profile", "js", "-package", "ignored", "-o", filepath.Join(dir, "x.mjs"), healthPath},
		{"app", "-experimental-app", "-profile", "python", "-package", "ignored", "-o", filepath.Join(dir, "x.py"), healthPath},
		{"app", "-experimental-app", "-profile", "go", "-dts", "-o", filepath.Join(dir, "x.go"), healthPath},
		{"app", "-experimental-app", "-profile", "otp", "-dts", "-o", filepath.Join(dir, "x.erl"), healthPath},
		{"app", "-experimental-app", "-profile", "otp", "-elixir", filepath.Join(dir, "c.ex"), "-outdir", filepath.Join(dir, "od"), otpPath},
		{"app", "-experimental-app", "-profile", "ui", "-namespace", "Ignored", "-outdir", filepath.Join(dir, "uid"), webPath},
		{"app", "-experimental-app", "-profile", "swift", "-interactive", "-o", filepath.Join(dir, "x.swift"), swiftPath},
		{"app", "-experimental-app", "-profile", "bundle", "-dts", "-outdir", filepath.Join(dir, "bd"), p4Path},
		{"app", "-experimental-app", "-profile", "service", "-target", "bogus", "-outdir", filepath.Join(dir, "sd"), p4Path},
		{"app", "-experimental-app", "-profile", "go", "-o", filepath.Join(dir, "a.go"), "-outdir", filepath.Join(dir, "gd"), healthPath},
		{"app", "-experimental-app", "-profile", "ui", "-interactive", "-o", filepath.Join(dir, "multi.html"), webPath},
	} {
		if err := command(badArgs); err == nil {
			t.Fatalf("%v should have rejected unsupported/conflicting flags", badArgs)
		}
	}

	// No clobber and no partial sibling outputs on collision/error.
	colJS := filepath.Join(dir, "col.mjs")
	colDTS := filepath.Join(dir, "col.d.ts")
	if err := os.WriteFile(colDTS, []byte("// keep-dts\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "js", "-dts", "-o", colJS, healthPath}); err == nil {
		t.Fatal("expected js -dts collision error")
	}
	if _, err := os.Stat(colJS); err == nil {
		t.Fatal("js -dts collision left partial col.mjs sibling")
	}
	if got, _ := os.ReadFile(colDTS); string(got) != "// keep-dts\n" {
		t.Fatalf("clobbered existing col.d.ts: %q", got)
	}

	colPy := filepath.Join(dir, "col.py")
	colPyi := filepath.Join(dir, "col.pyi")
	if err := os.WriteFile(colPyi, []byte("# keep-pyi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "python", "-stubs", "-o", colPy, healthPath}); err == nil {
		t.Fatal("expected python -stubs collision error")
	}
	if _, err := os.Stat(colPy); err == nil {
		t.Fatal("python -stubs collision left partial col.py sibling")
	}
	if got, _ := os.ReadFile(colPyi); string(got) != "# keep-pyi\n" {
		t.Fatalf("clobbered existing col.pyi: %q", got)
	}

	colErl := filepath.Join(dir, "col.erl")
	colSup := filepath.Join(dir, "col_sup.erl")
	colEx := filepath.Join(dir, "col.ex")
	if err := os.WriteFile(colErl, []byte("%% keep-erl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-elixir", colEx, "-o", colErl, otpPath}); err == nil {
		t.Fatal("expected otp -elixir collision error")
	}
	if _, err := os.Stat(colEx); err == nil {
		t.Fatal("otp collision left partial col.ex sibling")
	}
	if _, err := os.Stat(colSup); err == nil {
		t.Fatal("otp collision left partial col_sup.erl sibling")
	}
	colErl2 := filepath.Join(dir, "col2.erl")
	colSup2 := filepath.Join(dir, "col2_sup.erl")
	colEx2 := filepath.Join(dir, "col2.ex")
	if err := os.WriteFile(colEx2, []byte("# keep-ex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-elixir", colEx2, "-o", colErl2, otpPath}); err == nil {
		t.Fatal("expected otp -elixir existing .ex collision error")
	}
	if _, err := os.Stat(colErl2); err == nil {
		t.Fatal("otp -elixir collision left partial col2.erl sibling")
	}
	if _, err := os.Stat(colSup2); err == nil {
		t.Fatal("otp -elixir collision left partial col2_sup.erl sibling")
	}

	// Pre-existing _sup.erl collision: neither primary .erl nor -elixir .ex may be left behind.
	colErl3 := filepath.Join(dir, "col3.erl")
	colSup3 := filepath.Join(dir, "col3_sup.erl")
	if err := os.WriteFile(colSup3, []byte("%% keep-sup3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-o", colErl3, otpPath}); err == nil {
		t.Fatal("expected otp existing _sup.erl collision error")
	}
	if _, err := os.Stat(colErl3); err == nil {
		t.Fatal("otp _sup.erl collision left partial col3.erl sibling")
	}
	if got, _ := os.ReadFile(colSup3); string(got) != "%% keep-sup3\n" {
		t.Fatalf("clobbered existing col3_sup.erl: %q", got)
	}

	colErl4 := filepath.Join(dir, "col4.erl")
	colSup4 := filepath.Join(dir, "col4_sup.erl")
	colEx4 := filepath.Join(dir, "col4.ex")
	if err := os.WriteFile(colSup4, []byte("%% keep-sup4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-o", colErl4, "-elixir", colEx4, otpPath}); err == nil {
		t.Fatal("expected otp _sup.erl collision error with -elixir")
	}
	if _, err := os.Stat(colErl4); err == nil {
		t.Fatal("otp _sup.erl + -elixir collision left partial col4.erl sibling")
	}
	if _, err := os.Stat(colEx4); err == nil {
		t.Fatal("otp _sup.erl + -elixir collision left partial col4.ex sibling")
	}
	if got, _ := os.ReadFile(colSup4); string(got) != "%% keep-sup4\n" {
		t.Fatalf("clobbered existing col4_sup.erl: %q", got)
	}

	colBundle := filepath.Join(dir, "col_bundle")
	if err := os.MkdirAll(colBundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colBundle, "manifest.json"), []byte("keep-manifest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "bundle", "-outdir", colBundle, p4Path}); err == nil {
		t.Fatal("expected bundle outdir collision error")
	}
	if got, _ := os.ReadFile(filepath.Join(colBundle, "manifest.json")); string(got) != "keep-manifest" {
		t.Fatalf("clobbered existing manifest.json: %q", got)
	}
	if _, err := os.Stat(filepath.Join(colBundle, "types.go")); err == nil {
		t.Fatal("bundle collision left partial types.go sibling")
	}

	// P5 UI (requires -interactive for interactive UI) and SwiftUI.
	if err := command([]string{"app", "-experimental-app", "-profile", "ui", "-o", filepath.Join(dir, "bad.html"), webPath}); err == nil {
		t.Fatal("interactive UI must fail without -interactive")
	}
	uiDir := filepath.Join(dir, "web_out")
	if err := command([]string{"app", "-experimental-app", "-profile", "ui", "-interactive", "-outdir", uiDir, webPath}); err != nil {
		t.Fatalf("profile ui -interactive failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(uiDir, "index.html")); err != nil {
		t.Fatalf("missing web_out/index.html: %v", err)
	}

	swiftOut := filepath.Join(dir, "HomeView.swift")
	if err := command([]string{"app", "-experimental-app", "-profile", "swift", "-namespace", "HubUI", "-o", swiftOut, swiftPath}); err != nil {
		t.Fatalf("profile swift failed: %v", err)
	}
	if b, err := os.ReadFile(swiftOut); err != nil || !bytes.Contains(b, []byte("HubUI")) {
		t.Fatalf("unexpected swift output: %v", err)
	}
	// Shared SwiftUI subset must reject web-only SVG/Canvas/CSS nodes fail-closed.
	if err := command([]string{"app", "-experimental-app", "-profile", "swift", "-o", filepath.Join(dir, "Bad.swift"), webPath}); err == nil {
		t.Fatal("expected swift profile to fail closed on SVG/Canvas web UI")
	}

	// Conversation or Fari 4 source passed to faric app must fail closed.
	if err := command([]string{"app", "-experimental-app", "-profile", "go", "../../../examples/fari5/caption.fari"}); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
		t.Fatalf("faric app must reject export conversation, got: %v", err)
	}
}

func TestFaricTestAndAssessCommands(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	dir := t.TempDir()

	// P7 faric test: passing suite + runner bundle generation + failing property non-zero exit.
	passFile := filepath.Join(dir, "p7_pass.fari")
	failFile := filepath.Join(dir, "p7_fail.fari")
	noTestFile := filepath.Join(dir, "p7_empty.fari")
	if err := os.WriteFile(passFile, []byte(testP7AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failFile, []byte(testFailingP7AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noTestFile, []byte("fari 5\nexport application empty_suite\nexport pure fn add1(x: Int64) -> Int64\n  x + 1\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Gate enforcement on faric test without opt-in.
	if err := command([]string{"test", passFile}); err == nil || !strings.Contains(err.Error(), "FARI_EXPERIMENTAL_APP=1") {
		t.Fatalf("faric test without opt-in should fail with gate error, got: %v", err)
	}

	runnersDir := filepath.Join(dir, "runners")
	testOut, err := captureCommandStdout(t, []string{"test", "-experimental-app", "-seed", "42", "-targets", "eval", "-runners-dir", runnersDir, "-json", passFile})
	if err != nil {
		t.Fatalf("faric test pass failed: %v\n%s", err, testOut)
	}
	var tr testReport
	if err := json.Unmarshal([]byte(testOut), &tr); err != nil || !tr.Passed || len(tr.Properties) != 1 || len(tr.Scenarios) != 1 {
		t.Fatalf("unexpected faric test report: err=%v rep=%+v", err, tr)
	}
	for _, want := range []string{"fari_mod.py", "harness_test.py", "mod.mjs", "harness_test.mjs", "p7_prop_app_harness.erl"} {
		if _, err := os.Stat(filepath.Join(runnersDir, want)); err != nil {
			t.Fatalf("missing generated runner %s: %v", want, err)
		}
	}

	// Prefix syntax `-experimental-app test` and FARI_EXPERIMENTAL_APP=1 also work.
	failOut, failErr := captureCommandStdout(t, []string{"-experimental-app", "test", "-seed", "7", "-json", failFile})
	if failErr == nil {
		t.Fatalf("expected faric test failure on falsified property, got pass:\n%s", failOut)
	}
	var failRep testReport
	if err := json.Unmarshal([]byte(failOut), &failRep); err != nil || failRep.Passed {
		t.Fatalf("expected Passed=false JSON report on failing test: err=%v rep=%+v", err, failRep)
	}

	// No-test suite MUST fail explicitly, NEVER false PASS.
	noTestTxt, noTestErr := captureCommandStdout(t, []string{"test", "-experimental-app", noTestFile})
	if noTestErr == nil || strings.Contains(noTestTxt, "PASS") || !strings.Contains(noTestTxt, "NO TESTS") {
		t.Fatalf("no-test suite must fail explicitly without PASS: err=%v out=%q", noTestErr, noTestTxt)
	}
	noTestRunners := filepath.Join(dir, "no_test_runners")
	noTestJSON, noTestJSONErr := captureCommandStdout(t, []string{"test", "-experimental-app", "-runners-dir", noTestRunners, "-json", noTestFile})
	if noTestJSONErr == nil {
		t.Fatalf("no-test suite JSON should fail non-zero, got: %s", noTestJSON)
	}
	var noTestRep testReport
	if err := json.Unmarshal([]byte(noTestJSON), &noTestRep); err != nil || noTestRep.Passed || noTestRep.Status != "no_tests" {
		t.Fatalf("unexpected no-test JSON report: err=%v rep=%+v", err, noTestRep)
	}
	if _, err := os.Stat(noTestRunners); err == nil {
		t.Fatal("no-test failure must not write -runners-dir")
	}

	// Unsupported flags/targets and atomic -o + -runners-dir rollback.
	for _, badArgs := range [][]string{
		{"test", "-experimental-app", "-targets", "bogus", passFile},
		{"test", "-experimental-app", "-targets", "eval,", passFile},
		{"test", "-experimental-app", "-shrink-max", "-1", passFile},
		{"test", "-experimental-app", "-o", filepath.Join(dir, "bad.txt"), passFile},
	} {
		if err := command(badArgs); err == nil {
			t.Fatalf("%v should have failed", badArgs)
		}
	}

	existingRep := filepath.Join(dir, "existing_rep.json")
	if err := os.WriteFile(existingRep, []byte("keep-rep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rDirNoRep := filepath.Join(dir, "rdir_on_existing_rep")
	if err := command([]string{"test", "-experimental-app", "-runners-dir", rDirNoRep, "-o", existingRep, passFile}); err == nil {
		t.Fatal("expected collision on existing -o report")
	}
	if got, _ := os.ReadFile(existingRep); string(got) != "keep-rep" {
		t.Fatalf("clobbered existing report: %q", got)
	}
	if _, err := os.Stat(rDirNoRep); err == nil {
		t.Fatal("existing -o collision created -runners-dir")
	}

	colRDir := filepath.Join(dir, "col_rdir")
	if err := os.MkdirAll(colRDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colRDir, "harness_test.py"), []byte("# keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rolledRep := filepath.Join(dir, "rolled_rep.json")
	if err := command([]string{"test", "-experimental-app", "-runners-dir", colRDir, "-o", rolledRep, passFile}); err == nil {
		t.Fatal("expected collision in -runners-dir")
	}
	if _, err := os.Stat(rolledRep); err == nil {
		t.Fatal("collision in -runners-dir left orphaned -o report.json")
	}

	// Module pins in faric app & faric test.
	modDir := filepath.Join(dir, "app_mods")
	modID := "example.org/apps/helper_mod"
	modSrc := []byte("fari 5\nexport application helper_mod\nexport pure fn h(x: Int64) -> Int64\n  x + 1\nend\n")
	modFari := filepath.Join(modDir, modID+".fari")
	modJSON := filepath.Join(modDir, modID+".json")
	if err := os.MkdirAll(filepath.Dir(modFari), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modFari, modSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"interface", "-experimental-app", "-module", modID, "-o", modJSON, modFari}); err != nil {
		t.Fatalf("interface helper_mod failed: %v", err)
	}
	var helperIface modules.ApplicationInterface
	rawHelper, _ := os.ReadFile(modJSON)
	_ = json.Unmarshal(rawHelper, &helperIface)
	pinnedGoApp := filepath.Join(dir, "pinned_go.fari")
	pinnedGoSrc := "fari 5\nexport application pinned_go_app\nimport \"" + modID + "\" interface \"sha256:" + helperIface.Pin.Digest + "\"\nexport pure fn call_ok(x: Int64) -> Int64\n  x + 1\nend\n"
	if err := os.WriteFile(pinnedGoApp, []byte(pinnedGoSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	pinnedApp := filepath.Join(dir, "pinned_suite.fari")
	pinnedSrc := strings.Replace(testP7AppSrc, "export application p7_prop_app\n", "export application p7_prop_app\nimport \""+modID+"\" interface \"sha256:"+helperIface.Pin.Digest+"\"\n", 1)
	if pinnedSrc == testP7AppSrc {
		t.Fatal("failed to inject import into pinned_suite.fari")
	}
	if err := os.WriteFile(pinnedApp, []byte(pinnedSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "go", "-o", filepath.Join(dir, "pinned_fail.go"), pinnedGoApp}); err == nil {
		t.Fatal("faric app with imports must fail without -modules")
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "go", "-modules", modDir, "-o", filepath.Join(dir, "pinned_ok.go"), pinnedGoApp}); err != nil {
		t.Fatalf("faric app with -modules failed: %v", err)
	}
	if err := command([]string{"test", "-experimental-app", pinnedApp}); err == nil {
		t.Fatal("faric test with imports must fail without -modules")
	}
	if _, err := captureCommandStdout(t, []string{"test", "-experimental-app", "-modules", modDir, "-seed", "42", "-json", pinnedApp}); err != nil {
		t.Fatalf("faric test with -modules failed: %v", err)
	}

	// faric assess: read-only multi-language JSON and Markdown assessment works WITHOUT -experimental-app.
	repoDir := filepath.Join(dir, "sample_repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "worker.go"), []byte("package sample\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "logic.fari"), []byte("fari 5\nexport application sample\nexport pure fn add(a: Int64, b: Int64) -> Int64\na + b\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	assessJSON, err := captureCommandStdout(t, []string{"assess", "-target", "app", "-json", repoDir})
	if err != nil {
		t.Fatalf("faric assess -json failed: %v", err)
	}
	var manifest assess.Manifest
	if err := json.Unmarshal([]byte(assessJSON), &manifest); err != nil || manifest.SchemaVersion != assess.SchemaVersion || manifest.ManifestSHA256 == "" {
		t.Fatalf("unexpected assess manifest: err=%v m=%+v", err, manifest)
	}

	assessMD, err := captureCommandStdout(t, []string{"assess", "-root", repoDir})
	if err != nil || !strings.Contains(assessMD, "Codebase Eligibility Report") {
		t.Fatalf("faric assess markdown failed: err=%v md=%q", err, assessMD)
	}
	if _, err := captureCommandStdout(t, []string{"assess", "-target", "bogus", repoDir}); err == nil {
		t.Fatal("expected error for invalid faric assess -target")
	}
}

func TestFaricAppInternalImporterAuthority(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	dir := t.TempDir()
	modDir := filepath.Join(dir, "mods")

	publishInternal := func(modID, appName string) modules.ApplicationInterface {
		t.Helper()
		fariPath := filepath.Join(modDir, modID+".fari")
		jsonPath := filepath.Join(modDir, modID+".json")
		if err := os.MkdirAll(filepath.Dir(fariPath), 0o755); err != nil {
			t.Fatal(err)
		}
		src := []byte("fari 5\nexport application " + appName + "\nexport pure fn inc(x: Int64) -> Int64\n  x + 1\nend\n")
		if err := os.WriteFile(fariPath, src, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := command([]string{"interface", "-experimental-app", "-module", modID, "-o", jsonPath, fariPath}); err != nil {
			t.Fatalf("publish %s failed: %v", modID, err)
		}
		raw, err := os.ReadFile(jsonPath)
		if err != nil {
			t.Fatal(err)
		}
		var iface modules.ApplicationInterface
		if err := json.Unmarshal(raw, &iface); err != nil {
			t.Fatal(err)
		}
		return iface
	}

	// Publish both a real internal package under acme.org/team/internal and a decoy
	// under example.org/app/internal to prove omitted importer never grants synthetic authority.
	teamHelperID := "acme.org/team/internal/helper"
	teamHelper := publishInternal(teamHelperID, "team_helper")
	synthSecretID := "example.org/app/internal/secret"
	synthSecret := publishInternal(synthSecretID, "synth_secret")

	makeConsumer := func(fileName, appName, depID, digest string) string {
		t.Helper()
		p := filepath.Join(dir, fileName)
		src := "fari 5\nexport application " + appName + "\n" +
			"import \"" + depID + "\" interface \"sha256:" + digest + "\"\n" +
			"export pure fn f(x: Int64) -> Int64\n  x + 1\nend\n"
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	synthConsumer := makeConsumer("synth_consumer.fari", "synth_consumer", synthSecretID, synthSecret.Pin.Digest)
	teamConsumer := makeConsumer("team_consumer.fari", "team_consumer", teamHelperID, teamHelper.Pin.Digest)

	// 1. Omitted importer/module MUST fail for BOTH example.org/app/internal/... AND acme.org/team/internal/...
	for _, consumer := range []string{synthConsumer, teamConsumer} {
		for _, tc := range []struct {
			args     []string
			wantFlag string
		}{
			{[]string{"check", "-experimental-app", "-modules", modDir, consumer}, "-module"},
			{[]string{"check", "-experimental-app", "-interfaces-only", "-modules", modDir, consumer}, "-module"},
			{[]string{"explain", "-experimental-app", "-modules", modDir, consumer}, "-module"},
			{[]string{"app", "-experimental-app", "-profile", "go", "-modules", modDir, "-o", filepath.Join(dir, "nope.go"), consumer}, "-importer"},
			{[]string{"test", "-experimental-app", "-modules", modDir, consumer}, "-importer"},
		} {
			if _, err := captureCommandStdout(t, tc.args); err == nil || !strings.Contains(err.Error(), "requires an explicit "+tc.wantFlag) {
				t.Fatalf("%v must reject internal/ import without explicit %s, got: %v", tc.args, tc.wantFlag, err)
			}
		}
	}

	// 2. Unauthorized explicit importer MUST fail across check, explain, interface, app, and test.
	const badImporter = "other.org/team/svc"
	for _, args := range [][]string{
		{"check", "-experimental-app", "-module", badImporter, "-modules", modDir, teamConsumer},
		{"explain", "-experimental-app", "-module", badImporter, "-modules", modDir, teamConsumer},
		{"interface", "-experimental-app", "-module", badImporter, "-modules", modDir, "-o", filepath.Join(dir, "bad_iface.json"), teamConsumer},
		{"app", "-experimental-app", "-profile", "go", "-importer", badImporter, "-modules", modDir, "-o", filepath.Join(dir, "unauth.go"), teamConsumer},
		{"test", "-experimental-app", "-importer", badImporter, "-modules", modDir, teamConsumer},
	} {
		if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "cannot import Go internal package") {
			t.Fatalf("%v must reject unauthorized importer for internal/ package, got: %v", args, err)
		}
	}

	// 3. Authorized real importer MUST succeed across check, explain, interface, app (Go + OTP with -module), and test.
	const goodImporter = "acme.org/team/svc"
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-module", goodImporter, "-modules", modDir, teamConsumer}); err != nil {
		t.Fatalf("check with authorized -module failed: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-experimental-app", "-interfaces-only", "-module", goodImporter, "-modules", modDir, teamConsumer}); err != nil {
		t.Fatalf("check -interfaces-only with authorized -module failed: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"explain", "-experimental-app", "-module", goodImporter, "-modules", modDir, teamConsumer}); err != nil {
		t.Fatalf("explain with authorized -module failed: %v", err)
	}
	if err := command([]string{"interface", "-experimental-app", "-module", goodImporter, "-modules", modDir, "-o", filepath.Join(dir, "good_iface.json"), teamConsumer}); err != nil {
		t.Fatalf("interface with authorized -module failed: %v", err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "go", "-importer", goodImporter, "-modules", modDir, "-o", filepath.Join(dir, "auth.go"), teamConsumer}); err != nil {
		t.Fatalf("app -profile go with authorized -importer failed: %v", err)
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "otp", "-module", "custom_otp_mod", "-importer", goodImporter, "-modules", modDir, "-o", filepath.Join(dir, "auth_otp.erl"), teamConsumer}); err != nil {
		t.Fatalf("app -profile otp with -module and authorized -importer failed: %v", err)
	}
	// Full passing P7 app importing acme.org/team/internal/helper exercises faric test with -importer.
	p7Internal := filepath.Join(dir, "p7_internal.fari")
	p7InternalSrc := strings.Replace(testP7AppSrc, "export application p7_prop_app\n", "export application p7_prop_app\nimport \""+teamHelperID+"\" interface \"sha256:"+teamHelper.Pin.Digest+"\"\n", 1)
	if err := os.WriteFile(p7Internal, []byte(p7InternalSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"test", "-experimental-app", "-modules", modDir, "-seed", "42", "-json", p7Internal}); err == nil || !strings.Contains(err.Error(), "requires an explicit -importer") {
		t.Fatalf("faric test must reject internal/ import without -importer, got: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"test", "-experimental-app", "-importer", badImporter, "-modules", modDir, "-seed", "42", "-json", p7Internal}); err == nil || !strings.Contains(err.Error(), "cannot import Go internal package") {
		t.Fatalf("faric test must reject unauthorized -importer, got: %v", err)
	}
	if _, err := captureCommandStdout(t, []string{"test", "-experimental-app", "-importer", goodImporter, "-modules", modDir, "-seed", "42", "-json", p7Internal}); err != nil {
		t.Fatalf("faric test with authorized -importer failed: %v", err)
	}

	// 4. Invalid or empty -importer MUST fail even when the app has no imports.
	plainApp := filepath.Join(dir, "plain.fari")
	if err := os.WriteFile(plainApp, []byte(testP7AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"app", "-experimental-app", "-profile", "go", "-importer", "", "-o", filepath.Join(dir, "e1.go"), plainApp},
		{"app", "-experimental-app", "-profile", "go", "-importer", "not_a_path", "-o", filepath.Join(dir, "e2.go"), plainApp},
		{"test", "-experimental-app", "-importer", "", plainApp},
		{"test", "-experimental-app", "-importer", "not_a_path", plainApp},
	} {
		if _, err := captureCommandStdout(t, args); err == nil {
			t.Fatalf("%v must reject invalid/empty -importer", args)
		}
	}
}

func TestFaricAppMaterGraphDeclarationsAndReducers(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	declPath := "../../fari5app/examples/mater_graph_declarations.fari"
	redPath := "../../fari5app/examples/mater_reducers.fari"
	badLoopPath := "../../fari5app/examples/testdata/mater_invalid_loop_bound.fari"

	// Reproducible go_lib output across two clean directories using default -profile go and -target go_lib.
	dirA := t.TempDir()
	dirB := t.TempDir()
	declA := filepath.Join(dirA, "mater_graph_declarations.go")
	declB := filepath.Join(dirB, "mater_graph_declarations.go")
	redA := filepath.Join(dirA, "mater_reducers.go")
	redB := filepath.Join(dirB, "mater_reducers.go")

	for _, args := range [][]string{
		{"app", "-experimental-app", "-target", "go_lib", "-package", "matergraph", "-o", declA, declPath},
		{"app", "-experimental-app", "-profile", "go", "-target", "go_lib", "-package", "matergraph", "-o", declB, declPath},
		{"app", "-experimental-app", "-target", "go_lib", "-package", "materreducers", "-o", redA, redPath},
		{"app", "-experimental-app", "-profile", "go", "-target", "go_lib", "-package", "materreducers", "-o", redB, redPath},
	} {
		if err := command(args); err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
	}
	bDeclA, err := os.ReadFile(declA)
	if err != nil {
		t.Fatal(err)
	}
	bDeclB, err := os.ReadFile(declB)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bDeclA, bDeclB) || !bytes.Contains(bDeclA, []byte(`FariTarget          = "go_lib"`)) {
		t.Fatalf("declarations go_lib output mismatch or missing FariTarget=go_lib")
	}
	bRedA, err := os.ReadFile(redA)
	if err != nil {
		t.Fatal(err)
	}
	bRedB, err := os.ReadFile(redB)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bRedA, bRedB) || !bytes.Contains(bRedA, []byte(`FariTarget          = "go_lib"`)) {
		t.Fatalf("reducers go_lib output mismatch or missing FariTarget=go_lib")
	}

	// Compile-time excessive loop bound MUST fail closed with F5-BOUND and write no output file.
	badOut := filepath.Join(dirA, "bad_loop.go")
	if _, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-target", "go_lib", "-o", badOut, badLoopPath}); err == nil || !strings.Contains(err.Error(), string(ir.ErrBound)) {
		t.Fatalf("expected F5-BOUND compile error for %s, got %v", badLoopPath, err)
	}
	if _, err := os.Stat(badOut); !os.IsNotExist(err) {
		t.Fatalf("failed compilation wrote unexpected output %s", badOut)
	}
}
