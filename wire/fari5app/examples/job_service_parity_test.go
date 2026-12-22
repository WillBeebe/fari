package examples

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/profiles"
	"github.com/WillBeebe/fari/wire/fari5app/ui"
)

//go:embed job_service.fari
var jobServiceSource []byte

func loadJobServiceProgram(t *testing.T) (*ir.Program, []byte) {
	t.Helper()
	cr, diags := frontend.Compile("job_service.fari", jobServiceSource)
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(job_service.fari) failed:\n%s", diags.Error())
	}
	return cr.Program, jobServiceSource
}

// projectWebUIProgram projects the UI-admitted slice (types, pure functions, UIs)
// from the single-source *ir.Program while preserving the exact same AST nodes
// and type declarations compiled from job_service.fari.
func projectWebUIProgram(prog *ir.Program, interactive bool) *ir.Program {
	cp := *prog
	cp.Services = nil
	cp.Workflows = nil
	cp.Stores = nil
	cp.Protocols = nil
	cp.CLIs = nil
	cp.Clients = nil
	var webEffects []ir.EffectDecl
	for _, ef := range prog.Effects {
		if ef.Kind == ir.EffPure || ef.Kind == ir.EffFail || ef.Kind == ir.EffPresent || ef.Kind == ir.EffStream || ef.Kind == ir.EffClock {
			webEffects = append(webEffects, ef)
		}
	}
	cp.Effects = webEffects

	uis := make([]ir.UISpec, len(prog.UIs))
	for i, u := range prog.UIs {
		uc := u
		uc.Interactive = interactive
		if !interactive {
			uc.Streams = nil
			comps := make([]ir.UIComponentSpec, len(u.Components))
			for ci, c := range u.Components {
				cc := c
				cc.Handlers = nil
				comps[ci] = cc
			}
			uc.Components = comps
		}
		uis[i] = uc
	}
	cp.UIs = uis
	return &cp
}

func TestJobServiceFormatAdmitAndProfilesDualHostParity(t *testing.T) {
	prog, src := loadJobServiceProgram(t)

	// 1. Canonical formatter idempotency on job_service.fari.
	formatted, fmtDiags := frontend.Format(src)
	if fmtDiags.HasErrors() {
		t.Fatalf("frontend.Format(job_service.fari): %v", fmtDiags)
	}
	reformatted, fmtDiags2 := frontend.Format(formatted)
	if fmtDiags2.HasErrors() {
		t.Fatalf("frontend.Format(formatted): %v", fmtDiags2)
	}
	if string(formatted) != string(reformatted) {
		t.Fatalf("frontend.Format(job_service.fari) not idempotent")
	}

	// 2. Full single-source admission on TargetGoApp (all P4 profiles + P5 UI).
	adm, capDiags := caps.Admit(prog, caps.TargetGoApp)
	if !adm.Admitted || capDiags.HasErrors() {
		t.Fatalf("caps.Admit(TargetGoApp) failed: %+v (%v)", adm, capDiags)
	}

	// 3. Compile all 6 P4 profiles into an isolated Go module (zero Nexum / non-stdlib deps).
	bundle, diags := profiles.Generate(prog, profiles.Options{PackageName: "jobsvc", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("profiles.Generate failed: %v", diags)
	}
	modDir := t.TempDir()
	goMod := "module example.com/jobsvcexample\n\ngo 1.24.0\n"
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bundle.WriteToDir(modDir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}

	// Verify zero non-stdlib / zero Nexum dependencies.
	depsCmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}\t{{.Standard}}", ".")
	depsCmd.Dir = modDir
	depsCmd.Env = append(os.Environ(), "GOPROXY=off")
	depsOut, err := depsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, depsOut)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(depsOut)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		dep := parts[0]
		isStd := len(parts) == 2 && parts[1] == "true"
		if dep == "example.com/jobsvcexample" {
			continue
		}
		if strings.Contains(strings.ToLower(dep), "nexum") {
			t.Fatalf("generated module transitively depends on Nexum package %q", dep)
		}
		if !isStd {
			t.Fatalf("generated module depends on non-stdlib package %q", dep)
		}
	}

	// Write complete dual-host E2E test directly inside the generated standalone Go module.
	driverPath := filepath.Join(modDir, "jobsvc_dualhost_test.go")
	if err := os.WriteFile(driverPath, []byte(jobServiceGeneratedDualHostDriver), 0o600); err != nil {
		t.Fatal(err)
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = modDir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off")
	if vetOut, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated module go vet failed: %v\n%s", err, vetOut)
	}

	testCmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	testCmd.Dir = modDir
	testCmd.Env = append(os.Environ(), "GOPROXY=off")
	testOut, err := testCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated module go test -race failed: %v\n%s", err, testOut)
	}
	t.Logf("generated P4 dual-host module go vet + go test -race output:\n%s", string(testOut))

	// Also syntax-verify generated JS ESM client bindings via gjs.
	if gjsPath, ok := findGJSRuntime(); ok {
		jsCheckPath := filepath.Join(modDir, "check_client.mjs")
		jsCheck := "import * as c from './client.mjs'; if (!c.PROGRAM_PINS || c.PROGRAM_PINS.module !== 'job_service') throw new Error('missing pins'); print('client_mjs_ok:' + c.PROGRAM_PINS.module);\n"
		if err := os.WriteFile(jsCheckPath, []byte(jsCheck), 0o600); err != nil {
			t.Fatal(err)
		}
		gjsCmd := exec.Command(gjsPath, "-m", jsCheckPath)
		gjsCmd.Dir = modDir
		gjsOut, err := gjsCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("gjs -m client.mjs check failed: %v\n%s", err, gjsOut)
		}
		if !strings.Contains(string(gjsOut), "client_mjs_ok:job_service") {
			t.Fatalf("unexpected gjs output: %s", gjsOut)
		}
	}
}

func TestJobServiceInspectorStaticSSRAndGoVsGJSLiveParity(t *testing.T) {
	prog, _ := loadJobServiceProgram(t)

	// 1. Static SSR projection compiles with script-src 'none', 0 <script>, 0 ClientJS, and full XSS escaping.
	staticWebProg := projectWebUIProgram(prog, false)
	if adm, diags := caps.Admit(staticWebProg, caps.TargetWebUI); !adm.Admitted || diags.HasErrors() {
		t.Fatalf("caps.Admit(TargetWebUI, static) failed: %v", diags)
	}
	staticOut, err := ui.CompileWebUI(staticWebProg, ui.CompileOptions{})
	if err != nil {
		t.Fatalf("CompileWebUI(static): %v", err)
	}
	if staticOut.Interactive || len(staticOut.ClientJS) != 0 {
		t.Fatalf("static SSR must have Interactive=false and empty ClientJS")
	}
	if !strings.Contains(staticOut.CSP, "script-src 'none'") {
		t.Fatalf("static SSR CSP missing script-src 'none': %q", staticOut.CSP)
	}
	htmlStr := string(staticOut.HTML)
	if strings.Contains(htmlStr, "<script") || strings.Contains(htmlStr, "<img") {
		t.Fatalf("static SSR HTML contains unescaped <script> or <img>:\n%s", htmlStr)
	}
	for _, want := range []string{
		`script-src &#39;none&#39;`,
		`<caption>Durable Job Execution Table</caption>`,
		`<th scope="col">Job ID</th>`,
		`Ingest &lt;/script&gt;&lt;script&gt;alert(1)&lt;/script&gt;`,
		`Verify &#34;&gt;&lt;img src=x onerror=alert(1)&gt;`,
		`<svg width="720" height="320"`,
		`<canvas width="720" height="320"`,
		`data-fari-virtual="true"`,
		`<dialog id="dialog_Job_Replay_Details" role="dialog"`,
		`<form`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("static SSR HTML missing %q", want)
		}
	}

	// 2. Interactive UI fails closed without AllowInteractive=true.
	interWebProg := projectWebUIProgram(prog, true)
	if _, err := ui.CompileWebUI(interWebProg, ui.CompileOptions{AllowInteractive: false}); err == nil {
		t.Fatalf("expected CompileWebUI to reject interactive UI when AllowInteractive=false")
	}

	// 3. Interactive opt-in emits clean JS (0 forbidden primitives) and extended scoped CSS.
	compiled, err := ui.CompileWebUI(interWebProg, ui.CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(interactive): %v", err)
	}
	if !compiled.Interactive || len(compiled.ClientJS) == 0 {
		t.Fatalf("expected interactive ClientJS")
	}
	if !strings.Contains(compiled.CSP, "script-src 'self'") || strings.Contains(compiled.CSP, "unsafe-eval") {
		t.Fatalf("unexpected interactive CSP: %q", compiled.CSP)
	}
	for _, wantCSS := range []string{
		"fari-job-inspector",
		"--bg",
		"grid-template-columns",
		"writing-mode",
		"scroll-snap-type",
		"prefers-reduced-motion",
	} {
		if !strings.Contains(string(compiled.CSS), wantCSS) {
			t.Fatalf("compiled CSS missing extended rule/token %q:\n%s", wantCSS, string(compiled.CSS))
		}
	}
	for _, forbidden := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write",
		"eval(", "new Function(", "fetch(", "XMLHttpRequest", "new EventSource", "new WebSocket",
	} {
		if strings.Contains(string(compiled.ClientJS), forbidden) {
			t.Fatalf("interactive ClientJS contains forbidden primitive %q", forbidden)
		}
	}

	// 4. Execute identical 9-stage Graph & Replay Inspector scenario in Go ui.NewEngine vs gjs.
	gjsPath, ok := findGJSRuntime()
	if !ok {
		t.Fatalf("required gjs runtime not found in PATH")
	}

	eng, err := ui.NewEngine(prog, "durable_job_inspector", ui.CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("ui.NewEngine: %v", err)
	}
	sseStream, ok := eng.Stream("job_events")
	if !ok {
		t.Fatalf("missing job_events SSE stream")
	}
	wsStream, ok := eng.Stream("graph_sync")
	if !ok {
		t.Fatalf("missing graph_sync WS stream")
	}

	type uiStage struct {
		Stage string        `json:"stage"`
		VM    *ui.ViewModel `json:"vm"`
	}
	var goStages []uiStage
	captureGo := func(stage string) {
		vm, _, err := eng.RenderViewModel()
		if err != nil {
			t.Fatalf("Go RenderViewModel(%s): %v", stage, err)
		}
		goStages = append(goStages, uiStage{Stage: stage, VM: vm})
	}
	mkEv := func(seq, epoch uint64, kind, jobID, title, parentID, status, summary string, progress int64, provisional bool, supersedes uint64) ui.StreamEvent {
		return ui.StreamEvent{
			Seq:           seq,
			Epoch:         epoch,
			EventID:       "ev-" + jobID + "-" + kind,
			Kind:          kind,
			JobID:         jobID,
			Provisional:   provisional,
			SupersedesSeq: supersedes,
			TimestampMS:   int64(1700000000000 + seq*100),
			Payload: ui.VRecord(map[string]ui.Value{
				"title":     ui.VStr(title),
				"parent_id": ui.VStr(parentID),
				"status":    ui.VStr(status),
				"progress":  ui.VInt(progress),
				"summary":   ui.VStr(summary),
			}),
		}
	}

	// Stage 0: Initial seeded DAG
	captureGo("00_initial")

	// Stage 1: Normal SSE events seq 1..3
	sseStream.Enqueue(mkEv(1, 1, "job_submitted", "job-c", "Compile Stage", "job-b", "queued", "Queued job-c", 0, false, 0))
	sseStream.Enqueue(mkEv(2, 1, "job_started", "job-c", "Compile Stage", "job-b", "running", "Started job-c", 25, false, 0))
	sseStream.Enqueue(mkEv(3, 1, "job_progress", "job-b", "", "", "running", "job-b at 60%", 60, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("01_sse_events")

	// Stage 2: WebSocket graph sync tick
	wsEv := mkEv(1, 1, "job_progress", "job-b", "", "", "running", "WS graph tick", 65, false, 0)
	wsEv.EventID = "ws-1-1"
	wsStream.Enqueue(wsEv)
	if _, err := eng.DrainStream("graph_sync", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("02_ws_sync")

	// Stage 3: Out-of-order seq 5 buffered then seq 4 flushes both in order
	sseStream.Enqueue(mkEv(5, 1, "job_progress", "job-c", "", "", "running", "job-c at 75%", 75, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("03a_ooo_buffered")
	sseStream.Enqueue(mkEv(4, 1, "job_progress", "job-c", "", "", "running", "job-c at 50%", 50, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("03b_ooo_flushed")

	// Stage 4: Disconnect + Reconnect(epoch=2) + stale epoch rejected + duplicate seq 5 ignored
	sseStream.Disconnect()
	resume := sseStream.Reconnect(2)
	if resume != 6 {
		t.Fatalf("expected resume cursor 6, got %d", resume)
	}
	sseStream.Enqueue(mkEv(5, 1, "job_progress", "job-c", "", "", "running", "stale-epoch", 1, false, 0))
	sseStream.Enqueue(mkEv(5, 2, "job_progress", "job-c", "", "", "running", "dup-seq5", 75, false, 0))
	sseStream.Enqueue(mkEv(6, 2, "job_preview", "job-c", "", "", "provisional", "Preview 85%", 85, true, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("04_reconnect_and_provisional")

	// Stage 5: Authoritative completion supersedes provisional preview; cancelled job suppresses late preview
	sseStream.Enqueue(mkEv(7, 2, "job_completed", "job-c", "", "", "completed", "Done 100%", 100, false, 6))
	sseStream.Enqueue(mkEv(8, 2, "job_cancelled", "job-b", "", "", "cancelled", "Cancelled job-b", 65, false, 0))
	sseStream.Enqueue(mkEv(9, 2, "job_preview", "job-b", "", "", "provisional", "Late zombie preview", 99, true, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("05_superseded_and_cancelled")

	// Stage 6: Keyboard nav + modal dialog focus trap + Escape restore
	jobKeys := []string{"job-a", "job-b", "job-c"}
	dlgKeys := []string{"dlg-close"}
	if err := eng.HandleKeyboard("ArrowDown", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	if err := eng.HandleKeyboard("Enter", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	captureGo("06a_dialog_open")
	if err := eng.HandleKeyboard("Escape", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	captureGo("06b_dialog_escape")

	// Stage 7: Shared client/server form validation + XSS safe submit
	var formSpec *ir.FormSpec
	for _, comp := range prog.UIs[0].Components {
		if comp.Name == "JobInspector" && comp.View != nil {
			for _, ch := range comp.View.Children {
				if ch.Form != nil {
					formSpec = ch.Form
				}
			}
		}
	}
	if ok1, errs1, err := eng.ValidateAndSubmitForm(formSpec, map[string]string{"title": "", "priority": "10", "notes": "n"}); err != nil || ok1 || errs1["title"] == "" {
		t.Fatalf("expected empty title rejection, got ok=%v errs=%v err=%v", ok1, errs1, err)
	}
	if ok2, errs2, err := eng.ValidateAndSubmitForm(formSpec, map[string]string{"title": `Safe <script>alert(1)</script>`, "priority": "high", "notes": "<b>esc</b>"}); err != nil || !ok2 || len(errs2) != 0 {
		t.Fatalf("expected valid XSS-escaped form submit, got ok=%v errs=%v err=%v", ok2, errs2, err)
	}
	captureGo("07_form_submit_xss")

	// Stage 8: Reduced motion toggle + SSE overflow burst (40 > QueueLimit 32 => 8 dropped) + bounded replay log
	eng.SetReducedMotion(true)
	for j := 0; j < 40; j++ {
		sseStream.Enqueue(mkEv(uint64(10+j), 2, "job_progress", "job-a", "", "", "completed", "burst", 100, false, 0))
	}
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("08_reduced_motion_and_bounded_overflow")

	finalVM := goStages[len(goStages)-1].VM
	if finalVM.Streams["job_events"].DroppedCount != 8 {
		t.Fatalf("expected 8 dropped burst events on QueueLimit=32, got %d", finalVM.Streams["job_events"].DroppedCount)
	}
	if finalVM.Memory.RetainedLogEvents > 128 {
		t.Fatalf("retained replay_log exceeded cap 128: got %d", finalVM.Memory.RetainedLogEvents)
	}
	if !finalVM.ReducedMotion {
		t.Fatalf("expected ReducedMotion=true")
	}
	finalHTML, err := ui.RenderHTMLDocument(finalVM, ui.HTMLDocumentOptions{Title: "Inspector", JSPath: compiled.ClientJSPath, CSP: compiled.CSP})
	if err != nil {
		t.Fatalf("RenderHTMLDocument(final): %v", err)
	}
	if strings.Contains(string(finalHTML), "<script>alert") || strings.Contains(string(finalHTML), "<b>esc</b>") {
		t.Fatalf("unescaped form XSS found in rendered HTML")
	}
	if !strings.Contains(string(finalHTML), `data-reduced-motion="true"`) {
		t.Fatalf("rendered HTML missing data-reduced-motion=true")
	}

	// Run exact same stages in gjs against compiled.ClientJS and compare canonical ViewModel JSON!
	jsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsDir, "app.mjs"), compiled.ClientJS, 0o600); err != nil {
		t.Fatal(err)
	}
	harnessPath := filepath.Join(jsDir, "run_inspector.mjs")
	if err := os.WriteFile(harnessPath, []byte(inspectorGJSHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	gjsCmd := exec.Command(gjsPath, "-m", harnessPath)
	gjsCmd.Dir = jsDir
	gjsOut, err := gjsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs inspector harness failed: %v\n%s", err, gjsOut)
	}

	var jsStages []uiStage
	if err := json.Unmarshal(gjsOut, &jsStages); err != nil {
		t.Fatalf("decode gjs ViewModels failed: %v\nraw:\n%s", err, gjsOut)
	}
	if len(jsStages) != len(goStages) {
		t.Fatalf("stage count mismatch: Go=%d JS=%d", len(goStages), len(jsStages))
	}

	for i := range goStages {
		gs, js := goStages[i], jsStages[i]
		if gs.Stage != js.Stage {
			t.Fatalf("stage[%d] name mismatch: Go=%q JS=%q", i, gs.Stage, js.Stage)
		}
		goState, _ := json.Marshal(gs.VM.State)
		jsState, _ := json.Marshal(js.VM.State)
		if string(goState) != string(jsState) {
			t.Fatalf("stage %s State divergence:\n  Go: %s\n  JS: %s", gs.Stage, goState, jsState)
		}
		goDerived, _ := json.Marshal(gs.VM.Derived)
		jsDerived, _ := json.Marshal(js.VM.Derived)
		if string(goDerived) != string(jsDerived) {
			t.Fatalf("stage %s Derived divergence:\n  Go: %s\n  JS: %s", gs.Stage, goDerived, jsDerived)
		}
		goFocus, _ := json.Marshal(gs.VM.Focus)
		jsFocus, _ := json.Marshal(js.VM.Focus)
		if string(goFocus) != string(jsFocus) {
			t.Fatalf("stage %s Focus divergence:\n  Go: %s\n  JS: %s", gs.Stage, goFocus, jsFocus)
		}
		goStreams, _ := json.Marshal(gs.VM.Streams)
		jsStreams, _ := json.Marshal(js.VM.Streams)
		if string(goStreams) != string(jsStreams) {
			t.Fatalf("stage %s Streams divergence:\n  Go: %s\n  JS: %s", gs.Stage, goStreams, jsStreams)
		}
		goMemory, _ := json.Marshal(gs.VM.Memory)
		jsMemory, _ := json.Marshal(js.VM.Memory)
		if string(goMemory) != string(jsMemory) {
			t.Fatalf("stage %s Memory divergence:\n  Go: %s\n  JS: %s", gs.Stage, goMemory, jsMemory)
		}
	}
	t.Logf("JobInspector UI Go SSR Engine vs live gjs MATCHED cleanly across all %d stages", len(goStages))
}

func findGJSRuntime() (string, bool) {
	if p, err := exec.LookPath("gjs"); err == nil {
		return p, true
	}
	if _, err := os.Stat("/usr/bin/gjs"); err == nil {
		return "/usr/bin/gjs", true
	}
	return "", false
}

const inspectorGJSHarness = `
import * as mod from './app.mjs';

const HTML_NS = 'http://www.w3.org/1999/xhtml';
const SVG_NS = 'http://www.w3.org/2000/svg';
class MiniNode {
  constructor(tag, text, ns) {
    this.tagName = tag;
    this.namespaceURI = ns || null;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
    this._text = text || '';
  }
  get textContent() { return this._text; }
  set textContent(v) { this._text = String(v); }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(c) { if (c.parentNode) c.parentNode.removeChild(c); c.parentNode = this; this.childNodes.push(c); return c; }
  insertBefore(c, r) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    const i = r ? this.childNodes.indexOf(r) : -1;
    if (i < 0) this.childNodes.push(c); else this.childNodes.splice(i, 0, c);
    return c;
  }
  removeChild(c) { const i = this.childNodes.indexOf(c); if (i >= 0) this.childNodes.splice(i, 1); c.parentNode = null; return c; }
  focus() { doc.activeElement = this; }
}
const doc = {
  activeElement: null,
  createElement: (t) => new MiniNode(String(t).toUpperCase(), '', HTML_NS),
  createElementNS: (ns, t) => new MiniNode(ns === SVG_NS ? String(t) : String(t).toUpperCase(), '', ns),
  createTextNode: (t) => new MiniNode('#TEXT', String(t), null),
};
function findFirstByTag(n, tagLower) {
  if (!n) return null;
  if (n.tagName && n.tagName.toLowerCase() === tagLower) return n;
  for (const ch of (n.childNodes || [])) {
    const f = findFirstByTag(ch, tagLower);
    if (f) return f;
  }
  return null;
}

const app = mod.createApp();
const stages = [];
function snap(stage) { stages.push({ stage, vm: app.getViewModel() }); }
function mkEv(seq, epoch, kind, job_id, title, parent_id, status, summary, progress, provisional, supersedes_seq) {
  return {
    seq, epoch, event_id: 'ev-' + job_id + '-' + kind, kind, job_id, provisional, supersedes_seq,
    timestamp_ms: 1700000000000 + seq * 100,
    payload: { title, parent_id, status, progress, summary },
  };
}

app.mount(doc.createElement('div'), doc);
const svg = findFirstByTag(app.getRootDOM(), 'svg');
if (!svg || svg.namespaceURI !== SVG_NS) throw new Error('missing SVG namespace root');
snap('00_initial');

app.enqueueStream('job_events', mkEv(1, 1, 'job_submitted', 'job-c', 'Compile Stage', 'job-b', 'queued', 'Queued job-c', 0, false, 0));
app.enqueueStream('job_events', mkEv(2, 1, 'job_started', 'job-c', 'Compile Stage', 'job-b', 'running', 'Started job-c', 25, false, 0));
app.enqueueStream('job_events', mkEv(3, 1, 'job_progress', 'job-b', '', '', 'running', 'job-b at 60%', 60, false, 0));
app.drainStream('job_events', 'stream_event');
snap('01_sse_events');

const wsEv = mkEv(1, 1, 'job_progress', 'job-b', '', '', 'running', 'WS graph tick', 65, false, 0);
wsEv.event_id = 'ws-1-1';
app.enqueueStream('graph_sync', wsEv);
app.drainStream('graph_sync', 'stream_event');
snap('02_ws_sync');

app.enqueueStream('job_events', mkEv(5, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 75%', 75, false, 0));
app.drainStream('job_events', 'stream_event');
snap('03a_ooo_buffered');
app.enqueueStream('job_events', mkEv(4, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 50%', 50, false, 0));
app.drainStream('job_events', 'stream_event');
snap('03b_ooo_flushed');

app.disconnectStream('job_events');
if (app.reconnectStream('job_events', 2) !== 6) throw new Error('resume mismatch');
app.enqueueStream('job_events', mkEv(5, 1, 'job_progress', 'job-c', '', '', 'running', 'stale-epoch', 1, false, 0));
app.enqueueStream('job_events', mkEv(5, 2, 'job_progress', 'job-c', '', '', 'running', 'dup-seq5', 75, false, 0));
app.enqueueStream('job_events', mkEv(6, 2, 'job_preview', 'job-c', '', '', 'provisional', 'Preview 85%', 85, true, 0));
app.drainStream('job_events', 'stream_event');
snap('04_reconnect_and_provisional');

app.enqueueStream('job_events', mkEv(7, 2, 'job_completed', 'job-c', '', '', 'completed', 'Done 100%', 100, false, 6));
app.enqueueStream('job_events', mkEv(8, 2, 'job_cancelled', 'job-b', '', '', 'cancelled', 'Cancelled job-b', 65, false, 0));
app.enqueueStream('job_events', mkEv(9, 2, 'job_preview', 'job-b', '', '', 'provisional', 'Late zombie preview', 99, true, 0));
app.drainStream('job_events', 'stream_event');
snap('05_superseded_and_cancelled');

const jobKeys = ['job-a', 'job-b', 'job-c'];
const dlgKeys = ['dlg-close'];
app.handleKeyboard('ArrowDown', false, jobKeys, dlgKeys);
app.handleKeyboard('Enter', false, jobKeys, dlgKeys);
snap('06a_dialog_open');
app.handleKeyboard('Escape', false, jobKeys, dlgKeys);
snap('06b_dialog_escape');

const r1 = app.validateAndSubmitForm('submit_job', { title: '', priority: '10', notes: 'n' });
if (r1.ok) throw new Error('expected invalid form');
const r2 = app.validateAndSubmitForm('submit_job', { title: 'Safe <script>alert(1)</script>', priority: 'high', notes: '<b>esc</b>' });
if (!r2.ok) throw new Error('expected valid form');
snap('07_form_submit_xss');

app.setReducedMotion(true);
for (let j = 0; j < 40; j++) {
  app.enqueueStream('job_events', mkEv(10 + j, 2, 'job_progress', 'job-a', '', '', 'completed', 'burst', 100, false, 0));
}
app.drainStream('job_events', 'stream_event');
snap('08_reduced_motion_and_bounded_overflow');

print(JSON.stringify(stages));
`

const jobServiceGeneratedDualHostDriver = `package jobsvc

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

type staticAuth struct {
	tokens map[string]AuthPrincipal
}

func (a *staticAuth) Authenticate(_ context.Context, req AuthRequest) (AuthPrincipal, error) {
	p, ok := a.tokens[req.Credential]
	if !ok {
		return AuthPrincipal{}, NewAppError(ErrCodeUnauthorized, 401, false, "invalid credential")
	}
	return p, nil
}

type staticCreds struct{ token string }

func (c *staticCreds) Credential(_ context.Context, _ string) (string, error) { return c.token, nil }

type migApprover struct {
	approved bool
	approver string
}

func (g migApprover) ApproveMigration(_ context.Context, req MigrationApprovalRequest) (MigrationApproval, error) {
	return MigrationApproval{
		Approved:    g.approved,
		MigrationID: req.Migration.ID,
		FromVersion: req.Migration.FromVersion,
		ToVersion:   req.Migration.ToVersion,
		Approver:    g.approver,
		Reason:      "host-policy",
	}, nil
}

type memBackend struct {
	mu                   sync.Mutex
	snap                 *StoreSnapshot
	wf                   map[string][]byte
	failNextBeforeCommit bool
}

func (b *memBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snap == nil {
		return nil, nil
	}
	return cloneStoreSnapshot(b.snap)
}

func (b *memBackend) CommitAtomic(_ context.Context, expected uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failNextBeforeCommit {
		b.failNextBeforeCommit = false
		return NewAppError(ErrCodeUnavailable, 503, true, "pre-commit crash")
	}
	var rev uint64
	if b.snap != nil {
		rev = b.snap.Revision
	}
	if rev != expected {
		return NewAppError(ErrCodeConflict, 409, false, "rev mismatch")
	}
	cp, err := cloneStoreSnapshot(next)
	if err != nil {
		return err
	}
	b.snap = cp
	return nil
}

func (b *memBackend) SaveWorkflowCheckpoint(_ context.Context, id string, raw []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wf[id] = append([]byte(nil), raw...)
	return nil
}

func (b *memBackend) LoadWorkflowCheckpoint(_ context.Context, id string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, ok := b.wf[id]
	if !ok {
		return nil, NewAppError(ErrCodeNotFound, 404, false, "not found")
	}
	return append([]byte(nil), raw...), nil
}

type fileBackend struct {
	mu                   sync.Mutex
	dir                  string
	failNextBeforeCommit bool
}

func (b *fileBackend) snapPath() string { return filepath.Join(b.dir, "store.json") }

func (b *fileBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := os.ReadFile(b.snapPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s StoreSnapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	ensureSnapshotMaps(&s)
	return &s, nil
}

func (b *fileBackend) CommitAtomic(_ context.Context, expected uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var rev uint64
	if raw, err := os.ReadFile(b.snapPath()); err == nil {
		var cur StoreSnapshot
		if json.Unmarshal(raw, &cur) == nil {
			rev = cur.Revision
		}
	}
	if rev != expected {
		return NewAppError(ErrCodeConflict, 409, false, "rev mismatch")
	}
	enc, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if b.failNextBeforeCommit {
		b.failNextBeforeCommit = false
		return NewAppError(ErrCodeUnavailable, 503, true, "pre-commit crash")
	}
	tmp := b.snapPath() + ".tmp"
	if err := os.WriteFile(tmp, enc, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, b.snapPath())
}

func (b *fileBackend) SaveWorkflowCheckpoint(_ context.Context, id string, raw []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	dst := filepath.Join(b.dir, "wf_"+id+".json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (b *fileBackend) LoadWorkflowCheckpoint(_ context.Context, id string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(b.dir, "wf_"+id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, NewAppError(ErrCodeNotFound, 404, false, "not found")
	}
	return raw, err
}

type faultTransport struct {
	mu               sync.Mutex
	inner            ClientTransport
	dropNextResponse bool
	onDropped        func()
}

func (ft *faultTransport) Do(ctx context.Context, req TransportRequest) (TransportResponse, error) {
	ft.mu.Lock()
	in := ft.inner
	drop := ft.dropNextResponse
	hook := ft.onDropped
	if drop {
		ft.dropNextResponse = false
		ft.onDropped = nil
	}
	ft.mu.Unlock()
	resp, err := in.Do(ctx, req)
	if err != nil {
		return resp, err
	}
	if drop {
		if hook != nil {
			hook()
		}
		return TransportResponse{}, NewAppError(ErrCodeTransportLostResponse, 503, true, "dropped after commit")
	}
	return resp, nil
}

type handlers struct{ store *JobStore }

func (h *handlers) SubmitJob(ctx context.Context, _ AuthPrincipal, input SubmitJobRequest) (SubmitJobResponse, error) {
	if !FnValidatePriority(input.Priority) {
		return SubmitJobResponse{}, NewAppError(ErrCodeValidation, 400, false, "priority > 100")
	}
	sv, _, err := h.store.Status(ctx)
	if err != nil {
		return SubmitJobResponse{}, err
	}
	rec := FnHandleSubmitJob(input).Job
	rec.SchemaTag = sv
	saved, dedup, rev, outSchema, err := h.store.CreateJobs(ctx, input.JobID, rec, input.IdempotencyKey, CanonicalDigest(input))
	if err != nil {
		return SubmitJobResponse{}, err
	}
	return SubmitJobResponse{Job: saved, Deduplicated: dedup, StoreRevision: rev, SchemaVersion: outSchema}, nil
}

func (h *handlers) GetJob(ctx context.Context, _ AuthPrincipal, input GetJobRequest) (GetJobResponse, error) {
	rec, rev, sv, err := h.store.GetJobs(ctx, input.JobID)
	if err != nil {
		return GetJobResponse{}, err
	}
	return GetJobResponse{Job: rec, StoreRevision: rev, SchemaVersion: sv}, nil
}

func (h *handlers) UpdateJob(ctx context.Context, _ AuthPrincipal, input UpdateJobRequest) (UpdateJobResponse, error) {
	saved, dedup, rev, sv, err := h.store.UpdateJobs(ctx, input.JobID, input.ExpectedVersion, func(cur JobRecord, curSchema string) (JobRecord, error) {
		cur.Status = input.NextStatus
		cur.Version = cur.Version + 1
		if input.Result != "" {
			cur.Result = input.Result
		}
		if input.LastError != "" {
			cur.LastError = input.LastError
		}
		cur.Attempts++
		cur.SchemaTag = curSchema
		return cur, nil
	}, input.IdempotencyKey, CanonicalDigest(input))
	if err != nil {
		return UpdateJobResponse{}, err
	}
	return UpdateJobResponse{Job: saved, Deduplicated: dedup, StoreRevision: rev, SchemaVersion: sv}, nil
}

func (h *handlers) ListJobs(ctx context.Context, _ AuthPrincipal, input ListJobsRequest) (ListJobsResponse, error) {
	var filter func(JobRecord) bool
	if input.StatusFilter != "" {
		filter = func(r JobRecord) bool { return r.Status == input.StatusFilter }
	}
	rows, total, rev, sv, err := h.store.ListJobs(ctx, filter, input.Limit)
	if err != nil {
		return ListJobsResponse{}, err
	}
	return ListJobsResponse{Jobs: rows, Total: total, StoreRevision: rev, SchemaVersion: sv}, nil
}

type harness struct {
	name       string
	persistent bool
	dir        string
	mem        *memBackend
	file       *fileBackend
	store      *JobStore
	svc        *JobService
	server     *httptest.Server
	ft         *faultTransport
	creds      *staticCreds
	client     *JobClient
	cli        *JobctlCLI
	tracer     *TraceRecorder
	auth       *staticAuth
}

func newHarness(t *testing.T, name string, persistent bool) *harness {
	t.Helper()
	h := &harness{
		name:       name,
		persistent: persistent,
		tracer:     NewTraceRecorder(),
		creds:      &staticCreds{token: "Bearer writer-token"},
		ft:         &faultTransport{},
		auth: &staticAuth{tokens: map[string]AuthPrincipal{
			"Bearer writer-token": {Subject: "w", Scopes: []string{"jobs:read", "jobs:write"}, Authenticated: true},
			"Bearer reader-token": {Subject: "r", Scopes: []string{"jobs:read"}, Authenticated: true},
		}},
	}
	if persistent {
		h.dir = t.TempDir()
		h.file = &fileBackend{dir: h.dir}
	} else {
		h.mem = &memBackend{wf: make(map[string][]byte)}
	}
	h.boot(t)
	return h
}

func (h *harness) backend() HostCommitBackend {
	if h.persistent {
		return h.file
	}
	return h.mem
}

func (h *harness) wfStore() WorkflowCheckpointStore {
	if h.persistent {
		return h.file
	}
	return h.mem
}

func (h *harness) setFailNext(v bool) {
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

func (h *harness) boot(t *testing.T) {
	t.Helper()
	if h.server != nil {
		h.server.Close()
	}
	if h.persistent {
		h.file = &fileBackend{dir: h.dir}
	}
	var err error
	h.store, err = NewJobStore(h.backend(), h.tracer)
	if err != nil {
		t.Fatal(err)
	}
	h.svc, err = NewJobService(&handlers{store: h.store}, h.auth, h.tracer)
	if err != nil {
		t.Fatal(err)
	}
	h.server = httptest.NewServer(h.svc.HTTPHandler())
	h.ft.mu.Lock()
	h.ft.inner = NewHTTPClientTransport(h.server.URL, h.server.Client())
	h.ft.mu.Unlock()
	if h.client == nil {
		h.client, err = NewJobClient(h.ft, h.creds, h.tracer, nil)
		if err != nil {
			t.Fatal(err)
		}
		h.cli = NewJobctlCLI(NewJobctlCLIJobClientAdapter(h.client), h.tracer)
	}
}

func (h *harness) close() {
	if h.server != nil {
		h.server.Close()
	}
}

func runDualHostScenario(t *testing.T, h *harness) []byte {
	t.Helper()
	ctx := context.Background()

	// Auth + compiled FnValidatePriority validation.
	h.creds.token = "Bearer reader-token"
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "j0", IdempotencyKey: "k0", Payload: "p", Priority: 1}); AppErrorCode(err) != ErrCodeForbidden {
		t.Fatalf("expected FORBIDDEN, got %v", err)
	}
	h.creds.token = "Bearer writer-token"
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "j0", IdempotencyKey: "k0", Payload: "p", Priority: 101}); AppErrorCode(err) != ErrCodeValidation {
		t.Fatalf("expected VALIDATION_ERROR for priority 101, got %v", err)
	}

	// Pre-commit crash leaves zero committed state.
	h.setFailNext(true)
	rawBody, _ := CanonicalJSON(SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build", Priority: 20})
	pre := h.svc.Dispatch(ctx, DispatchRequest{Method: "POST", Path: "/v1/jobs", Credential: "Bearer writer-token", Body: rawBody})
	if pre.Status != 503 {
		t.Fatalf("expected 503 pre-commit failure, got %+v", pre)
	}
	if _, err := h.client.GetJob(ctx, GetJobRequest{JobID: "job-1"}); AppErrorCode(err) != ErrCodeNotFound {
		t.Fatalf("expected NOT_FOUND after pre-commit failure, got %v", err)
	}

	// CLI submit + idempotent dedup + conflict check.
	var out, errBuf bytes.Buffer
	if code := h.cli.Run(ctx, []string{"submit", "job-1", "-k", "idem-1", "-p", "build", "-r", "20"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("cli submit failed (%d): %s", code, errBuf.String())
	}
	dup, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build", Priority: 20})
	if err != nil || !dup.Deduplicated {
		t.Fatalf("expected deduplicated replay, got %+v err=%v", dup, err)
	}
	if _, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "tampered", Priority: 20}); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT on payload mismatch, got %v", err)
	}

	// Lost response AFTER commit + host restart + automatic client retry recovery.
	h.ft.mu.Lock()
	h.ft.dropNextResponse = true
	h.ft.onDropped = func() { h.boot(t) }
	h.ft.mu.Unlock()
	sub2, err := h.client.SubmitJob(ctx, SubmitJobRequest{JobID: "job-2", IdempotencyKey: "idem-2", Payload: "deploy", Priority: 5})
	if err != nil || !sub2.Deduplicated || sub2.Job.JobID != "job-2" {
		t.Fatalf("expected automatic lost-response dedup recovery, got %+v err=%v", sub2, err)
	}

	// Protocol lifecycle + CLI update + CAS conflict.
	proto := NewJobLifecycleProtocolMachine("job-1", h.tracer)
	if _, err := proto.SendSubmitJob(SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build", Priority: 20}, 9999); AppErrorCode(err) != ErrCodeProtocolDeadline {
		t.Fatalf("expected PROTOCOL_DEADLINE, got %v", err)
	}
	if _, err := proto.SendSubmitJob(SubmitJobRequest{JobID: "job-1", IdempotencyKey: "idem-1", Payload: "build", Priority: 20}, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := proto.SendStartJob(UpdateJobRequest{JobID: "job-1", IdempotencyKey: "upd-1", ExpectedVersion: 1, NextStatus: "running"}, 100); err != nil {
		t.Fatal(err)
	}
	if code := h.cli.Run(ctx, []string{"update", "job-1", "-k", "upd-1", "-v", "1", "-s", "running"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("cli update failed: %s", errBuf.String())
	}
	if _, err := h.client.UpdateJob(ctx, UpdateJobRequest{JobID: "job-1", IdempotencyKey: "stale", ExpectedVersion: 1, NextStatus: "completed"}); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CAS conflict, got %v", err)
	}

	// Host-approved schema migration v1 -> v2 & checkpoint rollback.
	evolve := func(s *StoreSnapshot) error {
		for k, raw := range s.Entities["jobs"] {
			var r JobRecord
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			r.SchemaTag = "v2"
			b, _ := CanonicalJSON(r)
			s.Entities["jobs"][k] = b
		}
		return nil
	}
	if _, err := h.store.ApplyMigration(ctx, "mig_v1_to_v2", migApprover{approved: false, approver: "ops"}, evolve); AppErrorCode(err) != ErrCodeMigrationUnapproved {
		t.Fatalf("expected MIGRATION_UNAPPROVED, got %v", err)
	}
	if _, err := h.store.ApplyMigration(ctx, "mig_v1_to_v2", migApprover{approved: true, approver: "ops"}, evolve); err != nil {
		t.Fatal(err)
	}
	cp, err := h.store.CreateCheckpoint(ctx, "cp-v2", []string{"v2"})
	if err != nil {
		t.Fatal(err)
	}
	badCP, _ := cloneCheckpoint(cp)
	badCP.Pins.PlanDigest = "wrong"
	badCP.Checksum = computeCheckpointChecksum(*badCP)
	if _, err := h.store.RollbackToCheckpoint(ctx, badCP, CurrentVersionPins("v2")); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("expected INCOMPATIBLE_CHECKPOINT, got %v", err)
	}

	// Workflow resume & reverse-sequential compensation.
	compH := DefaultJobExecutionWorkflowHandlers()
	compH.StepFinalizeJob = func(_ context.Context, st WorkflowJobState) (WorkflowJobState, error) {
		return st, NewAppError(ErrCodeConflict, 409, false, "finalize rejected")
	}
	compRunner := NewJobExecutionWorkflowRunner(compH, h.wfStore(), h.tracer, nil)
	compCP, _ := compRunner.Start(ctx, "wf-comp", WorkflowJobState{JobID: "job-1", Stage: "init"}, "v2")
	if compCP == nil || compCP.Status != WorkflowCompensated || strings.Join(compCP.CompensatedSteps, ",") != "execute_job,reserve_slot" {
		t.Fatalf("expected reverse-sequential compensation [execute_job,reserve_slot], got %+v", compCP)
	}
	tr, err := h.tracer.CanonicalTraceJSON()
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestGeneratedDualHostIdentical(t *testing.T) {
	mem := newHarness(t, "mem", false)
	defer mem.close()
	memTrace := runDualHostScenario(t, mem)

	file := newHarness(t, "file", true)
	defer file.close()
	fileTrace := runDualHostScenario(t, file)

	if !bytes.Equal(memTrace, fileTrace) {
		t.Fatalf("dual-host traces diverged!\nmem=%s\nfile=%s", string(memTrace), string(fileTrace))
	}
	fmt.Printf("dual_host_parity_ok events=%d digest=%s\n", len(mem.tracer.Events()), mem.tracer.Digest())
}
`
