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

export pure fn run_workflow_step(req: JobReq) -> JobReply
    JobReply { ok: true, count: 1 }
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
    step exec fn run_workflow_step compensator undo_job retry max_attempts 2 backoff fixed initial_backoff 50 ms max_backoff 200 ms idempotent_only true timeout 5000 ms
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
	for _, args := range [][]string{
		{"app", "-caps-json"},
		{"app", "-profile", "go", healthPath},
	} {
		if _, err := captureCommandStdout(t, args); err == nil || !strings.Contains(err.Error(), "FARI_EXPERIMENTAL_APP=1") {
			t.Fatalf("%v expected feature gate error, got: %v", args, err)
		}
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

	// Enabled via FARI_EXPERIMENTAL_APP=1 with -o matrix.json + overwrite refusal.
	t.Setenv("FARI_EXPERIMENTAL_APP", "1")
	matPath := filepath.Join(t.TempDir(), "caps.json")
	if err := command([]string{"app", "-caps-json", "-o", matPath}); err != nil {
		t.Fatalf("FARI_EXPERIMENTAL_APP=1 failed: %v", err)
	}
	if err := command([]string{"app", "-caps-json", "-o", matPath}); err == nil {
		t.Fatal("expected refuse-to-overwrite error on existing matrix file")
	}
}

func TestFaricApplicationCheckExplainFmtInterfaceAndDisjointness(t *testing.T) {
	dir := t.TempDir()
	healthPath := "../../fari5app/examples/health_fold.fari"
	healthSrc, err := os.ReadFile(healthPath)
	if err != nil {
		t.Fatal(err)
	}

	// check
	outChk, err := captureCommandStdout(t, []string{"check", healthPath})
	if err != nil || !strings.Contains(outChk, "OK") {
		t.Fatalf("faric check app failed: err=%v out=%q", err, outChk)
	}

	// fmt on unformatted application source
	unfmtPath := filepath.Join(dir, "unfmt.fari")
	if err := os.WriteFile(unfmtPath, []byte("fari 5\nexport application demo_fmt\nexport pure fn inc(x: Int64) -> Int64\nx+1\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fmtOut, err := captureCommandStdout(t, []string{"fmt", unfmtPath})
	if err != nil || !strings.Contains(fmtOut, "    x + 1") {
		t.Fatalf("faric fmt app failed: err=%v out=%q", err, fmtOut)
	}

	// explain + explain -json
	expText, err := captureCommandStdout(t, []string{"explain", healthPath})
	if err != nil || !strings.Contains(expText, "abi: fari.application/1") {
		t.Fatalf("faric explain text failed: err=%v out=%q", err, expText)
	}
	expJSON, err := captureCommandStdout(t, []string{"explain", "-json", healthPath})
	if err != nil {
		t.Fatalf("faric explain -json failed: %v", err)
	}
	var rep ir.ExplainReport
	if err := json.Unmarshal([]byte(expJSON), &rep); err != nil || rep.ABI != ir.ABI || rep.PlanDigest == "" || rep.InterfaceDigest == "" {
		t.Fatalf("invalid ExplainReport JSON: err=%v rep=%+v", err, rep)
	}

	// interface + verified LoadApplication + faric check -interfaces-only -modules
	depDir := filepath.Join(dir, "deps")
	modID := "example.org/apps/health_fold"
	depFari := filepath.Join(depDir, modID+".fari")
	depJSON := filepath.Join(depDir, modID+".json")
	if err := os.MkdirAll(filepath.Dir(depFari), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(depFari, healthSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"interface", "-module", modID, "-o", depJSON, depFari}); err != nil {
		t.Fatalf("faric interface app failed: %v", err)
	}
	rawIface, err := os.ReadFile(depJSON)
	if err != nil {
		t.Fatal(err)
	}
	var appIface modules.ApplicationInterface
	if err := json.Unmarshal(rawIface, &appIface); err != nil || appIface.ABI != modules.ApplicationABI || appIface.Pin.Digest != rep.InterfaceDigest {
		t.Fatalf("unexpected ApplicationInterface: err=%v iface=%+v", err, appIface)
	}

	consumerPath := filepath.Join(dir, "consumer.fari")
	consumerSrc := "fari 5\nexport application app_consumer\nimport \"" + modID + "\" interface \"sha256:" + appIface.Pin.Digest + "\"\nexport pure fn id_ok(x: Int64) -> Int64\nx\nend\n"
	if err := os.WriteFile(consumerPath, []byte(consumerSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err != nil {
		t.Fatalf("faric check with app module pin failed: %v", err)
	}
	// Interface-only check after removing provider source must still succeed.
	if err := os.Remove(depFari); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-interfaces-only", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err != nil {
		t.Fatalf("faric check -interfaces-only failed: %v", err)
	}
	// Wrong pin digest must fail.
	badConsumer := strings.Replace(consumerSrc, appIface.Pin.Digest, strings.Repeat("0", 64), 1)
	if err := os.WriteFile(consumerPath, []byte(badConsumer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", "-interfaces-only", "-module", "example.org/apps/consumer", "-modules", depDir, consumerPath}); err == nil {
		t.Fatal("expected pin mismatch failure")
	}

	// Unsupported legacy commands reject export application cleanly.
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

	// P4 profiles: service, workflow, store, protocol, cli, client.
	for _, prof := range []string{"service", "workflow", "store", "protocol", "cli", "client"} {
		outDir := filepath.Join(dir, "prof_"+prof)
		if err := command([]string{"app", "-experimental-app", "-profile", prof, "-package", "jobhub", "-outdir", outDir, p4Path}); err != nil {
			t.Fatalf("profile %s failed: %v", prof, err)
		}
		entries, err := os.ReadDir(outDir)
		if err != nil || len(entries) == 0 {
			t.Fatalf("profile %s wrote empty outdir: err=%v", prof, err)
		}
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
	dir := t.TempDir()

	// P7 faric test: passing suite + runner bundle generation + failing property non-zero exit.
	passFile := filepath.Join(dir, "p7_pass.fari")
	failFile := filepath.Join(dir, "p7_fail.fari")
	if err := os.WriteFile(passFile, []byte(testP7AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failFile, []byte(testFailingP7AppSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	runnersDir := filepath.Join(dir, "runners")
	testOut, err := captureCommandStdout(t, []string{"test", "-seed", "42", "-targets", "eval", "-runners-dir", runnersDir, "-json", passFile})
	if err != nil {
		t.Fatalf("faric test pass failed: %v\n%s", err, testOut)
	}
	var tr testReport
	if err := json.Unmarshal([]byte(testOut), &tr); err != nil || !tr.Passed || len(tr.Properties) != 1 || len(tr.Scenarios) != 1 {
		t.Fatalf("unexpected faric test report: err=%v rep=%+v", err, tr)
	}
	if _, err := os.Stat(filepath.Join(runnersDir, "harness_test.py")); err != nil {
		t.Fatalf("missing generated python test runner: %v", err)
	}

	failOut, failErr := captureCommandStdout(t, []string{"test", "-seed", "7", "-json", failFile})
	if failErr == nil {
		t.Fatalf("expected faric test failure on falsified property, got pass:\n%s", failOut)
	}
	var failRep testReport
	if err := json.Unmarshal([]byte(failOut), &failRep); err != nil || failRep.Passed {
		t.Fatalf("expected Passed=false JSON report on failing test: err=%v rep=%+v", err, failRep)
	}

	// faric assess: read-only multi-language JSON and Markdown assessment on a temp repo.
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
