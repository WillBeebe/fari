package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func requireGJS(t *testing.T) string {
	t.Helper()
	gjsPath, err := exec.LookPath("gjs")
	if err == nil {
		return gjsPath
	}
	if _, statErr := os.Stat("/usr/bin/gjs"); statErr == nil {
		return "/usr/bin/gjs"
	}
	t.Fatalf("required gjs runtime not found: %v", err)
	return ""
}

func runGJSScript(t *testing.T, clientJS []byte, harnessJS string) []byte {
	t.Helper()
	gjsPath := requireGJS(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.mjs"), clientJS, 0o600); err != nil {
		t.Fatal(err)
	}
	harnessPath := filepath.Join(dir, "harness.mjs")
	if err := os.WriteFile(harnessPath, []byte(harnessJS), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(gjsPath, "-m", harnessPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs execution failed: %v\n--- OUTPUT ---\n%s", err, string(out))
	}
	return out
}

func assertViewModelParity(t *testing.T, stage string, goVM, jsVM *ViewModel) {
	t.Helper()
	goJSON, err := json.Marshal(goVM)
	if err != nil {
		t.Fatalf("marshal go VM (%s): %v", stage, err)
	}
	var goNorm ViewModel
	if err := json.Unmarshal(goJSON, &goNorm); err != nil {
		t.Fatalf("unmarshal go VM (%s): %v", stage, err)
	}
	goCanon, _ := json.Marshal(goNorm)
	jsCanon, _ := json.Marshal(jsVM)
	if !reflect.DeepEqual(goNorm, *jsVM) || string(goCanon) != string(jsCanon) {
		t.Fatalf("ViewModel mismatch at stage %s:\n--- GO ---\n%s\n--- JS ---\n%s", stage, string(goCanon), string(jsCanon))
	}
}

func TestUnmodifiedJobServiceMixedProgramWebUIProjectionAndGJSParity(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "examples", "job_service.fari"))
	if err != nil {
		t.Fatalf("read unmodified job_service.fari: %v", err)
	}
	compRes, diags := frontend.Compile("job_service.fari", src)
	if diags.HasErrors() || compRes == nil || compRes.Program == nil {
		t.Fatalf("frontend.Compile(job_service.fari) failed: %s", diags.Error())
	}
	prog := compRes.Program

	// Prove the input is the genuine unmodified mixed P4+P5 application.
	if len(prog.Services) == 0 || len(prog.Workflows) == 0 || len(prog.Stores) == 0 ||
		len(prog.Protocols) == 0 || len(prog.CLIs) == 0 || len(prog.Clients) == 0 ||
		len(prog.Effects) == 0 || len(prog.UIs) == 0 {
		t.Fatalf("expected unmodified mixed P4+P5 declarations in job_service.fari")
	}

	// 1. Refused interactive mode MUST fail closed with ErrTarget even after selected-UI projection.
	if _, err := CompileWebUI(prog, CompileOptions{AllowInteractive: false}); err == nil {
		t.Fatalf("expected CompileWebUI(AllowInteractive=false) to reject interactive job_service.fari")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for missing AllowInteractive opt-in, got %v", err)
	}

	// 2. Allowed interactive mode MUST compile the unmodified mixed program directly without stripping.
	out, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(unmodified job_service.fari, AllowInteractive=true): %v", err)
	}
	if !out.Interactive || out.Admission == nil || !out.Admission.Admitted {
		t.Fatalf("expected admitted interactive WebUI output")
	}
	if out.CSP != InteractiveCSP || len(out.ClientJS) == 0 || len(out.CSS) == 0 {
		t.Fatalf("expected interactive CSP, ClientJS, and CSS outputs")
	}
	jsStr := string(out.ClientJS)
	for _, p4Fn := range []string{"_fn_handle_submit_job", "_fn_wf_reserve_slot", "_fn_validate_priority"} {
		if strings.Contains(jsStr, p4Fn) {
			t.Errorf("projected ClientJS leaked unrelated P4 function %q", p4Fn)
		}
	}
	for _, forbidden := range []string{"innerHTML", "eval(", "new Function(", "fetch(", "new EventSource", "new WebSocket"} {
		if strings.Contains(jsStr, forbidden) {
			t.Errorf("emitted ClientJS contains forbidden primitive %q", forbidden)
		}
	}
	htmlStr := string(out.HTML)
	if strings.Contains(htmlStr, "<script>alert(1)</script>") || strings.Contains(htmlStr, "<img src=x") {
		t.Fatalf("unescaped XSS payload found in SSR HTML")
	}

	// 3. Real Go Engine vs gjs parity on unmodified job_service.fari across OOO, reconnect, dedup, overflow, cancel, and unknown-stream rejection.
	eng, err := NewEngine(prog, "durable_job_inspector", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(unmodified job_service.fari): %v", err)
	}
	sse, ok := eng.Stream("job_events")
	if !ok {
		t.Fatalf("missing job_events stream")
	}
	if _, err := eng.DrainStream("does_not_exist", "stream_event"); err == nil {
		t.Fatalf("expected error on unknown stream in Go Engine")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrScope {
		t.Fatalf("expected ErrScope on unknown stream, got %v", err)
	}

	type cp struct {
		Stage string     `json:"stage"`
		VM    *ViewModel `json:"vm"`
	}
	var goCPs []cp
	snapGo := func(stage string) {
		vm, _, err := eng.RenderViewModel()
		if err != nil {
			t.Fatalf("Go RenderViewModel(%s): %v", stage, err)
		}
		goCPs = append(goCPs, cp{Stage: stage, VM: vm})
	}
	snapGo("00_init")

	// Out-of-order: seq 2 arrives before seq 1 -> buffered, then seq 1 flushes both in order.
	sse.Enqueue(makeStreamEv(2, 1, "job_progress", "job-c", "", "", "running", "job-c at 40%", 40, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	snapGo("01_ooo_buffered")

	sse.Enqueue(makeStreamEv(1, 1, "job_submitted", "job-c", "Compile", "job-b", "queued", "Queued job-c", 0, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	snapGo("02_ooo_flushed")

	// Pre-commit disconnect + Reconnect(epoch=2) + stale epoch=1 ignored.
	sse.Enqueue(makeStreamEv(4, 1, "job_progress", "job-c", "", "", "running", "uncommitted future", 80, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	sse.Disconnect()
	if got := sse.Reconnect(2); got != 3 {
		t.Fatalf("expected resume cursor 3, got %d", got)
	}
	sse.Enqueue(makeStreamEv(3, 1, "job_progress", "job-c", "", "", "running", "stale epoch", 1, false, 0))
	sse.Enqueue(makeStreamEv(3, 2, "job_progress", "job-c", "", "", "running", "job-c at 70%", 70, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	snapGo("03_reconnect_stale_ignored")

	// Post-commit disconnect + Reconnect(epoch=3) + duplicate seq 2/3 ignored + bounded overflow burst (36 events into limit 32 -> 4 dropped).
	sse.Disconnect()
	if got := sse.Reconnect(3); got != 4 {
		t.Fatalf("expected resume cursor 4, got %d", got)
	}
	sse.Enqueue(makeStreamEv(2, 3, "job_progress", "job-c", "", "", "running", "dup2", 40, false, 0))
	sse.Enqueue(makeStreamEv(3, 3, "job_progress", "job-c", "", "", "running", "dup3", 70, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	for seq := uint64(4); seq < 40; seq++ {
		sse.Enqueue(makeStreamEv(seq, 3, "job_progress", "job-c", "", "", "running", fmt.Sprintf("Burst %d", seq), int64(seq), false, 0))
	}
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	snapGo("04_dedup_and_bounded_overflow")

	// Cancel stream -> subsequent event rejected.
	sse.Cancel()
	sse.Enqueue(makeStreamEv(40, 3, "job_progress", "job-c", "", "", "failed", "after cancel", 0, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	snapGo("05_cancelled")

	if goCPs[len(goCPs)-1].VM.Streams["job_events"].DroppedCount != 4 {
		t.Fatalf("expected 4 dropped events, got %+v", goCPs[len(goCPs)-1].VM.Streams["job_events"])
	}

	harness := `
import * as mod from './app.mjs';

function mkEv(seq, epoch, kind, job_id, title, parent_id, status, summary, progress, provisional, supersedes_seq) {
  return {
    seq, epoch,
    event_id: 'ev-' + epoch + '-' + seq,
    kind, job_id, provisional, supersedes_seq,
    timestamp_ms: 1700000000000 + seq * 100,
    payload: { title, parent_id, status, progress, summary },
  };
}

const app = mod.createApp();
for (const method of ['enqueueStream', 'drainStream', 'disconnectStream', 'reconnectStream', 'cancelStream']) {
  let err = null;
  try { app[method]('does_not_exist', {}); } catch (e) { err = e; }
  if (!err || err.name !== 'FariUIError' || err.code !== 'BOUNDARY') {
    throw new Error(method + ' on unknown stream did not throw FariUIError.BOUNDARY: ' + err);
  }
}

const cps = [];
const snap = (stage) => cps.push({ stage, vm: app.getViewModel() });
snap('00_init');

app.enqueueStream('job_events', mkEv(2, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 40%', 40, false, 0));
app.drainStream('job_events', 'stream_event');
snap('01_ooo_buffered');

app.enqueueStream('job_events', mkEv(1, 1, 'job_submitted', 'job-c', 'Compile', 'job-b', 'queued', 'Queued job-c', 0, false, 0));
app.drainStream('job_events', 'stream_event');
snap('02_ooo_flushed');

app.enqueueStream('job_events', mkEv(4, 1, 'job_progress', 'job-c', '', '', 'running', 'uncommitted future', 80, false, 0));
app.drainStream('job_events', 'stream_event');
app.disconnectStream('job_events');
if (app.reconnectStream('job_events', 2) !== 3) throw new Error('bad resume cursor after pre-commit disconnect');
app.enqueueStream('job_events', mkEv(3, 1, 'job_progress', 'job-c', '', '', 'running', 'stale epoch', 1, false, 0));
app.enqueueStream('job_events', mkEv(3, 2, 'job_progress', 'job-c', '', '', 'running', 'job-c at 70%', 70, false, 0));
app.drainStream('job_events', 'stream_event');
snap('03_reconnect_stale_ignored');

app.disconnectStream('job_events');
if (app.reconnectStream('job_events', 3) !== 4) throw new Error('bad resume cursor after post-commit disconnect');
app.enqueueStream('job_events', mkEv(2, 3, 'job_progress', 'job-c', '', '', 'running', 'dup2', 40, false, 0));
app.enqueueStream('job_events', mkEv(3, 3, 'job_progress', 'job-c', '', '', 'running', 'dup3', 70, false, 0));
app.drainStream('job_events', 'stream_event');
for (let seq = 4; seq < 40; seq++) {
  app.enqueueStream('job_events', mkEv(seq, 3, 'job_progress', 'job-c', '', '', 'running', 'Burst ' + seq, seq, false, 0));
}
app.drainStream('job_events', 'stream_event');
snap('04_dedup_and_bounded_overflow');

app.cancelStream('job_events');
app.enqueueStream('job_events', mkEv(40, 3, 'job_progress', 'job-c', '', '', 'failed', 'after cancel', 0, false, 0));
app.drainStream('job_events', 'stream_event');
snap('05_cancelled');

print(JSON.stringify(cps));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	var jsCPs []cp
	if err := json.Unmarshal(raw, &jsCPs); err != nil {
		t.Fatalf("unmarshal gjs output: %v\nraw:\n%s", err, string(raw))
	}
	if len(jsCPs) != len(goCPs) {
		t.Fatalf("checkpoint count mismatch: go=%d js=%d", len(goCPs), len(jsCPs))
	}
	for i := range goCPs {
		assertViewModelParity(t, goCPs[i].Stage, goCPs[i].VM, jsCPs[i].VM)
	}
}

func TestProjectionRetainsReachableRestrictionsAndSupportsStaticMixedSSR(t *testing.T) {
	sp := ir.Span{File: "mixed.fari", Start: ir.Pos{Line: 10, Col: 1}, End: ir.Pos{Line: 10, Col: 20}}
	badSpan := ir.Span{File: "mixed.fari", Start: ir.Pos{Line: 77, Col: 5}, End: ir.Pos{Line: 77, Col: 30}}

	makeMixedStatic := func() *ir.Program {
		p := buildSharedSwiftUIProgram()
		p.UIs[0].Interactive = false
		p.UIs[0].Components[0].Handlers = nil
		p.Effects = []ir.EffectDecl{{
			Name:               "store_write",
			Kind:               ir.EffStore,
			RequestType:        ir.TUtf8(0, 64),
			ResultType:         ir.TBool(),
			RequiredCapability: "store.write",
			MaxCalls:           8,
			MaxRequestBytes:    1024,
			MaxResultBytes:     64,
			DeadlineMS:         1000,
			Delivery:           ir.DeliveryAtLeastOnceIdempotent,
			Idempotent:         true,
			Span:               badSpan,
		}}
		p.Stores = []ir.StoreSpec{{
			Name:    "jobs_kv",
			Kind:    ir.StoreKV,
			Version: "v1",
			Entities: []ir.EntitySpec{{
				Name:       "jobs",
				KeyType:    ir.TUtf8(1, 64),
				ValueType:  ir.TUtf8(0, 128),
				MaxRecords: 64,
				Span:       sp,
			}},
			Span: sp,
		}}
		p.Functions = []ir.FuncDecl{
			{
				Name:    "p4_backend_only",
				Params:  []ir.ParamDecl{{Name: "k", Type: ir.TUtf8(0, 64), Span: sp}},
				Return:  ir.TBool(),
				Effects: ir.EffectRow{"store_write"},
				Body: &ir.Expr{
					Kind:   ir.ExprPerform,
					Effect: "store_write",
					Args:   []*ir.Expr{ir.EVar("k", ir.TUtf8(0, 64), sp)},
					Type:   ir.TBool(),
					Span:   badSpan,
				},
				Span: badSpan,
			},
		}
		return p
	}

	// 1. Static SSR inside a mixed P4+P5 program MUST compile script-free (script-src 'none', zero <script>, empty ClientJS).
	staticMixed := makeMixedStatic()
	webOut, err := CompileWebUI(staticMixed, CompileOptions{AllowInteractive: false})
	if err != nil {
		t.Fatalf("CompileWebUI(static mixed): %v", err)
	}
	if webOut.Interactive || len(webOut.ClientJS) != 0 || webOut.CSP != StaticSSRCSP {
		t.Fatalf("expected script-free static SSR, got interactive=%v js=%d csp=%q", webOut.Interactive, len(webOut.ClientJS), webOut.CSP)
	}
	if strings.Contains(string(webOut.HTML), "<script") {
		t.Fatalf("static SSR HTML unexpectedly contains <script>")
	}
	eng, err := NewEngine(staticMixed, "", CompileOptions{AllowInteractive: false})
	if err != nil {
		t.Fatalf("NewEngine(static mixed): %v", err)
	}
	if err := eng.Dispatch("close_dialog", VUnit()); err == nil {
		t.Fatalf("expected static SSR Dispatch to fail closed")
	}

	// 2. Shared-subset SwiftUI inside mixed P4+P5 program MUST compile and omit unrelated P4 functions/effects.
	swOut, err := CompileSwiftUI(staticMixed, SwiftUIOptions{Namespace: "MixedSummaryUI"})
	if err != nil {
		t.Fatalf("CompileSwiftUI(static mixed): %v", err)
	}
	if strings.Contains(string(swOut.Swift), "p4_backend_only") {
		t.Fatalf("SwiftUI output leaked unrelated P4 function")
	}

	// 3. Multi-UI selection: mixed program with BOTH WebUI (with SVG/Streams) and SwiftUI-compatible UI.
	multiUI := makeMixedStatic()
	webOnlySpec := buildJobInspectorProgram(true).UIs[0]
	multiUI.Types = append(multiUI.Types, buildJobInspectorProgram(true).Types...)
	multiUI.Functions = append(multiUI.Functions, buildJobInspectorProgram(true).Functions...)
	multiUI.UIs = append(multiUI.UIs, webOnlySpec)
	if _, err := CompileSwiftUI(multiUI, SwiftUIOptions{UIName: "job_summary", Namespace: "MobileSummaryUI"}); err != nil {
		t.Fatalf("expected SwiftUI to compile selected shared-subset UI despite sibling WebUI: %v", err)
	}
	if _, err := CompileSwiftUI(multiUI, SwiftUIOptions{UIName: "durable_job_inspector"}); err == nil {
		t.Fatalf("expected SwiftUI to reject selected WebUI with SVG/Canvas/Streams/CSS")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for WebUI on SwiftUI, got %v", err)
	}

	// 4. Reachable disallowed effect (transitively via UI handler -> helper -> EffStore) MUST fail closed with ErrTarget at exact span!
	effReach := makeMixedStatic()
	effReach.UIs[0].Interactive = true
	effReach.Functions = append(effReach.Functions, ir.FuncDecl{
		Name:    "ui_helper_calls_store",
		Params:  []ir.ParamDecl{{Name: "k", Type: ir.TUtf8(0, 64), Span: sp}},
		Return:  ir.TBool(),
		Effects: ir.EffectRow{"store_write"},
		Body:    ir.ECall("p4_backend_only", ir.TBool(), badSpan, ir.EVar("k", ir.TUtf8(0, 64), sp)),
		Span:    badSpan,
	})
	effReach.UIs[0].Components[0].Handlers = []ir.UIEventHandler{{
		EventName: "bad_store_click",
		Effects:   ir.EffectRow{"store_write"},
		Body: &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.ECall("ui_helper_calls_store", ir.TBool(), badSpan, ir.EStr("k1", 64, sp)),
			Then: ir.EVar("state", ir.TNamed("SummaryState"), sp),
			Else: ir.EVar("state", ir.TNamed("SummaryState"), sp),
			Type: ir.TNamed("SummaryState"),
			Span: badSpan,
		},
		Span: badSpan,
	}}
	if _, err := CompileWebUI(effReach, CompileOptions{AllowInteractive: true}); err == nil {
		t.Fatalf("expected CompileWebUI to reject reachable EffStore effect")
	} else {
		code, ok := ir.DiagCodeOf(err)
		if !ok || code != ir.ErrTarget {
			t.Fatalf("expected ErrTarget for reachable EffStore, got %v", err)
		}
		if !strings.Contains(err.Error(), "mixed.fari:77:") {
			t.Fatalf("expected exact source span mixed.fari:77 in error, got: %v", err)
		}
	}
	if _, err := CompileSwiftUI(effReach, SwiftUIOptions{}); err == nil {
		t.Fatalf("expected CompileSwiftUI to reject reachable EffStore effect")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for reachable EffStore on SwiftUI, got %v", err)
	}

	// 5. Reachable disallowed type (PQueue) in UI state MUST fail closed with ErrTarget at exact span!
	pqSpan := ir.Span{File: "mixed.fari", Start: ir.Pos{Line: 91, Col: 3}, End: ir.Pos{Line: 91, Col: 25}}
	pqProg := makeMixedStatic()
	pqProg.UIs[0].Components[0].Props = []ir.FieldDecl{{
		Name: "pq",
		Type: ir.TPQueue(ir.TInt64(), ir.TInt64(), ir.OrderAsc, 16),
		Span: pqSpan,
	}}
	if _, err := CompileWebUI(pqProg, CompileOptions{}); err == nil {
		t.Fatalf("expected CompileWebUI to reject reachable PQueue prop")
	} else {
		code, ok := ir.DiagCodeOf(err)
		if !ok || code != ir.ErrTarget || !strings.Contains(err.Error(), "mixed.fari:91:") {
			t.Fatalf("expected ErrTarget at mixed.fari:91 for reachable PQueue, got %v", err)
		}
	}
}

func TestRealDOMTextNodesKeyedCyclesAndStaleAttrRemovalInGJS(t *testing.T) {
	sp := ir.Span{File: "dom_cycles.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	rowT := ir.TRecord("ItemRow",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 32)},
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "badge", Type: ir.TUtf8(0, 32)},
	)
	stateT := ir.TRecord("CycleState",
		ir.FieldDecl{Name: "items", Type: ir.TSeq(ir.TNamed("ItemRow"), 0, 16)},
		ir.FieldDecl{Name: "flag", Type: ir.TBool()},
	)
	tRow := ir.TNamed("ItemRow")
	tRowSeq := ir.TSeq(tRow, 0, 16)
	tState := ir.TNamed("CycleState")
	stVar := ir.EVar("state", tState, sp)
	field := func(target *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: target, Field: name, Type: typ, Span: sp}
	}
	mkRow := func(id, label, badge string) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord,
			Type: tRow,
			Fields: []ir.FieldInit{
				{Name: "id", Value: ir.EStr(id, 32, sp)},
				{Name: "label", Value: ir.EStr(label, 64, sp)},
				{Name: "badge", Value: ir.EStr(badge, 32, sp)},
			},
			Span: sp,
		}
	}

	prog := ir.NewProgram("dom_cycles")
	prog.Types = []ir.TypeDecl{
		{Name: "ItemRow", Body: rowT, Span: sp},
		{Name: "CycleState", Body: stateT, Span: sp},
	}
	prog.UIs = []ir.UISpec{{
		Name:          "dom_cycles_ui",
		Interactive:   true,
		RootComponent: "Root",
		EscapeHTML:    true,
		KeyboardNav:   true,
		Components: []ir.UIComponentSpec{{
			Name:          "Root",
			StateType:     tState,
			KeyedPatching: true,
			InitExpr: &ir.Expr{
				Kind: ir.ExprRecord,
				Type: tState,
				Fields: []ir.FieldInit{
					{Name: "items", Value: &ir.Expr{
						Kind: ir.ExprSeqLit,
						Type: tRowSeq,
						Args: []*ir.Expr{mkRow("k1", "One", "new"), mkRow("k2", "Two", ""), mkRow("k3", "Three", "hot")},
						Span: sp,
					}},
					{Name: "flag", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			Handlers: []ir.UIEventHandler{
				{
					EventName: "reverse",
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "items", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqReverse, Target: field(stVar, "items", tRowSeq), Type: tRowSeq, Span: sp}},
							{Name: "flag", Value: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNot, Value: field(stVar, "flag", ir.TBool()), Type: ir.TBool(), Span: sp}},
						},
						Type: tState,
						Span: sp,
					},
					Span: sp,
				},
				{
					EventName: "clear",
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "items", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: tRowSeq, Span: sp}},
						},
						Type: tState,
						Span: sp,
					},
					Span: sp,
				},
				{
					EventName: "repopulate",
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "items", Value: &ir.Expr{
								Kind: ir.ExprSeqLit,
								Type: tRowSeq,
								Args: []*ir.Expr{mkRow("k3", "Three-v2", "ok"), mkRow("k4", "Four", ""), mkRow("k1", "One-v2", "")},
								Span: sp,
							}},
						},
						Type: tState,
						Span: sp,
					},
					Span: sp,
				},
			},
			View: &ir.VNodeSpec{
				Kind: ir.VNodeElement,
				Tag:  "section",
				Children: []*ir.VNodeSpec{
					{
						Kind: ir.VNodeIf,
						Cond: field(stVar, "flag", ir.TBool()),
						Children: []*ir.VNodeSpec{{
							Kind:      ir.VNodeElement,
							Tag:       "div",
							KeyExpr:   ir.EStr("status-box", 32, sp),
							Classes:   []string{"active"},
							Attrs:     map[string]*ir.Expr{"data-temp": ir.EStr("present", 32, sp)},
							AriaAttrs: map[string]string{"aria-live": "polite"},
							Events:    map[string]string{"click": "reverse"},
							Children:  []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: ir.EStr("ON", 16, sp)}},
							Span:      sp,
						}},
						Else: []*ir.VNodeSpec{{
							Kind:     ir.VNodeElement,
							Tag:      "div",
							KeyExpr:  ir.EStr("status-box", 32, sp),
							Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: ir.EStr("OFF", 16, sp)}},
							Span:     sp,
						}},
						Span: sp,
					},
					{
						Kind:      ir.VNodeKeyedEach,
						Tag:       "ul",
						ItemsExpr: field(stVar, "items", tRowSeq),
						KeyExpr:   field(ir.EVar("it", tRow, sp), "id", ir.TUtf8(1, 32)),
						ItemVar:   "it",
						Children: []*ir.VNodeSpec{{
							Kind: ir.VNodeElement,
							Tag:  "li",
							Children: []*ir.VNodeSpec{
								{Kind: ir.VNodeBoundText, Expr: field(ir.EVar("it", tRow, sp), "label", ir.TUtf8(0, 64))},
							},
							Span: sp,
						}},
						Span: sp,
					},
				},
				Span: sp,
			},
			Span: sp,
		}},
		Span: sp,
	}}

	out, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(dom_cycles): %v", err)
	}

	// Standard W3C DOM mock: createTextNode has nodeType=3, nodeName='#text', tagName=undefined!
	harness := `
import * as mod from './app.mjs';

let textNodeCreates = 0;
class W3CElement {
  constructor(tag) {
    this.nodeType = 1;
    this.tagName = String(tag).toUpperCase();
    this.nodeName = this.tagName;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
  hasAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k); }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(c) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    this.childNodes.push(c);
    return c;
  }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    if (!ref) { this.childNodes.push(c); return c; }
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) this.childNodes.push(c);
    else this.childNodes.splice(idx, 0, c);
    return c;
  }
  removeChild(c) {
    const idx = this.childNodes.indexOf(c);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    c.parentNode = null;
    return c;
  }
}

class W3CText {
  constructor(txt) {
    textNodeCreates++;
    this.nodeType = 3;
    this.nodeName = '#text';
    this.tagName = undefined;
    this.parentNode = null;
    this.textContent = String(txt);
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
}

const doc = {
  createElement: (t) => new W3CElement(t),
  createTextNode: (s) => new W3CText(s),
};

function findByKey(n, k) {
  if (!n) return null;
  if (n.attrs && n.attrs['data-fari-key'] === k) return n;
  for (const ch of (n.childNodes || [])) {
    const f = findByKey(ch, k);
    if (f) return f;
  }
  return null;
}

const root = doc.createElement('div');
const app = mod.createApp();
app.mount(root, doc);

const statusElBefore = findByKey(app.getRootDOM(), 'status-box');
const statusTextBefore = statusElBefore.childNodes[0];
const k2Before = findByKey(app.getRootDOM(), 'k2');
const k2TextBefore = k2Before.childNodes[0];
const createsAfterMount = textNodeCreates;

if (!statusElBefore.hasAttribute('data-temp') || !statusElBefore.hasAttribute('aria-live') || !statusElBefore.hasAttribute('data-fari-on-click')) {
  throw new Error('initial attributes missing on status-box');
}

// Cycle 1: reverse (flips flag=false, reorders keyed items).
app.dispatch('reverse', null);
const statusElAfter = findByKey(app.getRootDOM(), 'status-box');
const k2After = findByKey(app.getRootDOM(), 'k2');
if (statusElAfter !== statusElBefore) throw new Error('status-box element was not reused');
if (statusElAfter.childNodes[0] !== statusTextBefore) throw new Error('W3C Text node (tagName=undefined) was destroyed instead of reused');
if (statusElAfter.childNodes[0].textContent !== 'OFF') throw new Error('status text did not update to OFF');
if (statusElAfter.hasAttribute('class') || statusElAfter.hasAttribute('data-temp') || statusElAfter.hasAttribute('aria-live') || statusElAfter.hasAttribute('data-fari-on-click')) {
  throw new Error('stale attrs/aria/class/event leaked after patch: ' + JSON.stringify(statusElAfter.attrs));
}
if (k2After !== k2Before || k2After.childNodes[0] !== k2TextBefore) {
  throw new Error('keyed li or its W3C Text node was not reused across reorder');
}
if (textNodeCreates !== createsAfterMount) {
  throw new Error('unexpected extra Text node allocations on in-place patch: ' + textNodeCreates + ' vs ' + createsAfterMount);
}

// Cycle 2: reverse back, clear to empty, repopulate, reverse again.
app.dispatch('reverse', null);
if (!statusElAfter.hasAttribute('data-temp') || statusElAfter.childNodes[0].textContent !== 'ON') {
  throw new Error('attributes or text failed to re-apply on second toggle');
}
app.dispatch('clear', null);
const ul = app.getRootDOM().childNodes[1];
if (ul.childNodes.length !== 0) throw new Error('clear cycle left stale keyed children: ' + ul.childNodes.length);

app.dispatch('repopulate', null);
const order1 = ul.childNodes.map((n) => n.getAttribute('data-fari-key') + ':' + n.childNodes[0].textContent);
if (order1.join(',') !== 'k3:Three-v2,k4:Four,k1:One-v2') {
  throw new Error('unexpected repopulate order: ' + order1.join(','));
}
const k4Node = ul.childNodes[1];
app.dispatch('reverse', null);
const order2 = ul.childNodes.map((n) => n.getAttribute('data-fari-key'));
if (order2.join(',') !== 'k1,k4,k3') throw new Error('unexpected reverse-after-repopulate order: ' + order2.join(','));
if (ul.childNodes[1] !== k4Node) throw new Error('k4 node identity not preserved after repopulate+reverse');

print(JSON.stringify({ ok: true, textNodeCreates }));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	if !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("unexpected gjs result: %s", string(raw))
	}
}

func TestGoVsGJSParityForExpandedOpsPatternsAndFailClosedTraps(t *testing.T) {
	sp := ir.Span{File: "ops_parity.fari", Start: ir.Pos{Line: 12, Col: 1}, End: ir.Pos{Line: 12, Col: 10}}
	pairT := ir.TRecord("PairRec",
		ir.FieldDecl{Name: "a", Type: ir.TInt64()},
		ir.FieldDecl{Name: "b", Type: ir.TUtf8(0, 32)},
	)
	stateT := ir.TRecord("OpsState",
		ir.FieldDecl{Name: "nums", Type: ir.TSeq(ir.TInt64(), 0, 16)},
		ir.FieldDecl{Name: "tags", Type: ir.TSeq(ir.TUtf8(0, 16), 0, 16)},
		ir.FieldDecl{Name: "last_div", Type: ir.TInt64()},
		ir.FieldDecl{Name: "summary", Type: ir.TUtf8(0, 256)},
	)
	tPair := ir.TNamed("PairRec")
	tState := ir.TNamed("OpsState")
	tIntSeq := ir.TSeq(ir.TInt64(), 0, 16)
	tStrSeq := ir.TSeq(ir.TUtf8(0, 16), 0, 16)
	stVar := ir.EVar("state", tState, sp)
	field := func(target *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: target, Field: name, Type: typ, Span: sp}
	}

	prog := ir.NewProgram("ops_parity")
	prog.Profile.AllowFloat64 = true
	prog.Types = []ir.TypeDecl{
		{Name: "PairRec", Body: pairT, Span: sp},
		{Name: "OpsState", Body: stateT, Span: sp},
	}

	// Helper exercising PatOk/PatErr, PatRecord, PatTuple, StmtRepeat+StmtBreak+StmtContinue, and StmtMatch.
	loopMatchFn := ir.FuncDecl{
		Name:   "eval_loop_and_patterns",
		Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
		Return: ir.TInt64(),
		Body: &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "acc", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
				{Kind: ir.StmtLet, Name: "i", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
				{
					Kind:     ir.StmtRepeat,
					MaxIters: 16,
					Body: []*ir.Stmt{
						{Kind: ir.StmtAssign, Name: "i", Value: ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp), Span: sp},
						{
							Kind: ir.StmtIf,
							Cond: ir.EBinary(ir.OpEq, ir.EVar("i", ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp), ir.TBool(), sp),
							Then: []*ir.Stmt{{Kind: ir.StmtContinue, Span: sp}},
							Span: sp,
						},
						{Kind: ir.StmtAssign, Name: "acc", Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), sp), ir.EVar("i", ir.TInt64(), sp), ir.TInt64(), sp), Span: sp},
						{
							Kind: ir.StmtIf,
							Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TBool(), sp),
							Then: []*ir.Stmt{{Kind: ir.StmtBreak, Span: sp}},
							Span: sp,
						},
					},
					Span: sp,
				},
			},
			Body: &ir.Expr{
				Kind: ir.ExprMatch,
				Target: &ir.Expr{
					Kind:  ir.ExprResultOk,
					Value: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{ir.EVar("acc", ir.TInt64(), sp), &ir.Expr{Kind: ir.ExprRecord, Type: tPair, Fields: []ir.FieldInit{{Name: "a", Value: ir.EInt(7, ir.TInt64(), sp)}, {Name: "b", Value: ir.EStr("ok", 32, sp)}}, Span: sp}}, Type: ir.TTuple(ir.TInt64(), tPair), Span: sp},
					Type:  ir.TResult(ir.TTuple(ir.TInt64(), tPair), ir.TInt64()),
					Span:  sp,
				},
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{
							Kind: ir.PatErr,
							Sub:  []*ir.Pattern{{Kind: ir.PatVar, Name: "e", Span: sp}},
							Span: sp,
						},
						Body: ir.EVar("e", ir.TInt64(), sp),
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{
							Kind: ir.PatOk,
							Sub: []*ir.Pattern{{
								Kind: ir.PatTuple,
								Sub: []*ir.Pattern{
									{Kind: ir.PatVar, Name: "sum", Span: sp},
									{Kind: ir.PatRecord, Fields: []ir.FieldPattern{
										{Name: "a", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "pa", Span: sp}},
										{Name: "b", Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}},
									}, Span: sp},
								},
								Span: sp,
							}},
							Span: sp,
						},
						Body: ir.EBinary(ir.OpAdd, ir.EVar("sum", ir.TInt64(), sp), ir.EVar("pa", ir.TInt64(), sp), ir.TInt64(), sp),
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp},
						Body:    ir.EInt(0, ir.TInt64(), sp),
						Span:    sp,
					},
				},
				Type: ir.TInt64(),
				Span: sp,
			},
			Type: ir.TInt64(),
			Span: sp,
		},
		Span: sp,
	}

	isEvenFn := ir.FuncDecl{
		Name:   "is_even",
		Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
		Return: ir.TBool(),
		Body:   ir.EBinary(ir.OpEq, ir.EBinary(ir.OpMod, ir.EVar("x", ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp), ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
		Span:   sp,
	}

	divByFn := ir.FuncDecl{
		Name: "safe_div",
		Params: []ir.ParamDecl{
			{Name: "a", Type: ir.TInt64(), Span: sp},
			{Name: "b", Type: ir.TInt64(), Span: sp},
		},
		Return: ir.TInt64(),
		Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
		Span:   sp,
	}

	prog.Functions = []ir.FuncDecl{loopMatchFn, isEvenFn, divByFn}

	// Build derived values covering distinct, zip, partition, map delete/keys/entries, set ops, queue ops, string split/join/scalar_slice/byte_at, float math, bit_not.
	tMapStrInt := ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 16)
	mapBuilt := &ir.Expr{
		Kind:   ir.ExprCollectionOp,
		CollOp: ir.CollMapDelete,
		Target: &ir.Expr{
			Kind:   ir.ExprCollectionOp,
			CollOp: ir.CollMapPut,
			Target: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollMapPut,
				Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 16, Type: tMapStrInt, Span: sp},
				Args:   []*ir.Expr{ir.EStr("b", 16, sp), ir.EInt(2, ir.TInt64(), sp)},
				Type:   ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 17),
				Span:   sp,
			},
			Args: []*ir.Expr{ir.EStr("a", 16, sp), ir.EInt(1, ir.TInt64(), sp)},
			Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 18),
			Span: sp,
		},
		Args: []*ir.Expr{ir.EStr("b", 16, sp)},
		Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 18),
		Span: sp,
	}
	setBuilt := &ir.Expr{
		Kind:   ir.ExprCollectionOp,
		CollOp: ir.CollSetUnion,
		Target: &ir.Expr{
			Kind:   ir.ExprCollectionOp,
			CollOp: ir.CollSetAdd,
			Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 8, Type: ir.TSet(ir.TInt64(), 8), Span: sp},
			Args:   []*ir.Expr{ir.EInt(30, ir.TInt64(), sp)},
			Type:   ir.TSet(ir.TInt64(), 9),
			Span:   sp,
		},
		Args: []*ir.Expr{{
			Kind:   ir.ExprCollectionOp,
			CollOp: ir.CollSetAdd,
			Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 8, Type: ir.TSet(ir.TInt64(), 8), Span: sp},
			Args:   []*ir.Expr{ir.EInt(10, ir.TInt64(), sp)},
			Type:   ir.TSet(ir.TInt64(), 9),
			Span:   sp,
		}},
		Type: ir.TSet(ir.TInt64(), 18),
		Span: sp,
	}
	queueBuilt := &ir.Expr{
		Kind:   ir.ExprCollectionOp,
		CollOp: ir.CollQueuePush,
		Target: &ir.Expr{
			Kind:   ir.ExprCollectionOp,
			CollOp: ir.CollQueuePush,
			Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Capacity: 8, Type: ir.TQueue(ir.TUtf8(0, 16), 8), Span: sp},
			Args:   []*ir.Expr{ir.EStr("first", 16, sp)},
			Type:   ir.TQueue(ir.TUtf8(0, 16), 9),
			Span:   sp,
		},
		Args: []*ir.Expr{ir.EStr("second", 16, sp)},
		Type: ir.TQueue(ir.TUtf8(0, 16), 10),
		Span: sp,
	}

	prog.UIs = []ir.UISpec{{
		Name:          "ops_parity_ui",
		Interactive:   true,
		RootComponent: "OpsRoot",
		EscapeHTML:    true,
		Components: []ir.UIComponentSpec{{
			Name:          "OpsRoot",
			StateType:     tState,
			KeyedPatching: true,
			InitExpr: &ir.Expr{
				Kind: ir.ExprRecord,
				Type: tState,
				Fields: []ir.FieldInit{
					{Name: "nums", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: tIntSeq, Args: []*ir.Expr{ir.EInt(4, ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.EInt(4, ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp)}, Span: sp}},
					{Name: "tags", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: tStrSeq, Args: []*ir.Expr{ir.EStr("alpha", 16, sp), ir.EStr("beta", 16, sp)}, Span: sp}},
					{Name: "last_div", Value: ir.EInt(0, ir.TInt64(), sp)},
					{Name: "summary", Value: ir.EStr("ready", 256, sp)},
				},
				Span: sp,
			},
			Derived: []ir.DerivedStateSpec{
				{Name: "loop_pat", ResultType: ir.TInt64(), Expr: ir.ECall("eval_loop_and_patterns", ir.TInt64(), sp, ir.EInt(4, ir.TInt64(), sp)), Span: sp},
				{Name: "distinct_nums", ResultType: tIntSeq, Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: field(stVar, "nums", tIntSeq), Type: tIntSeq, Span: sp}, Span: sp},
				{Name: "zipped", ResultType: ir.TSeq(ir.TTuple(ir.TInt64(), ir.TUtf8(0, 16)), 0, 16), Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqZip, Target: field(stVar, "nums", tIntSeq), Args: []*ir.Expr{field(stVar, "tags", tStrSeq)}, Type: ir.TSeq(ir.TTuple(ir.TInt64(), ir.TUtf8(0, 16)), 0, 16), Span: sp}, Span: sp},
				{Name: "part_even", ResultType: ir.TTuple(tIntSeq, tIntSeq), Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition, Target: field(stVar, "nums", tIntSeq), Name: "is_even", Type: ir.TTuple(tIntSeq, tIntSeq), Span: sp}, Span: sp},
				{Name: "map_keys", ResultType: ir.TSeq(ir.TUtf8(0, 16), 0, 18), Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: mapBuilt, Type: ir.TSeq(ir.TUtf8(0, 16), 0, 18), Span: sp}, Span: sp},
				{Name: "map_entries", ResultType: ir.TSeq(ir.TTuple(ir.TUtf8(0, 16), ir.TInt64()), 0, 18), Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapEntries, Target: mapBuilt, Type: ir.TSeq(ir.TTuple(ir.TUtf8(0, 16), ir.TInt64()), 0, 18), Span: sp}, Span: sp},
				{Name: "set_items", ResultType: ir.TSeq(ir.TInt64(), 0, 18), Expr: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: setBuilt, Type: ir.TSeq(ir.TInt64(), 0, 18), Span: sp}, Span: sp},
				{Name: "queue_head", ResultType: ir.TUtf8(0, 16), Expr: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePeek, Target: queueBuilt, Type: ir.TOption(ir.TUtf8(0, 16)), Span: sp}, Value: ir.EStr("none", 16, sp), Type: ir.TUtf8(0, 16), Span: sp}, Span: sp},
				{Name: "joined", ResultType: ir.TUtf8(0, 336), Expr: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Target: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrSplit, Target: ir.EStr("x,y,z", 16, sp), Args: []*ir.Expr{ir.EStr(",", 4, sp)}, Type: ir.TSeq(ir.TUtf8(0, 16), 0, 17), Span: sp}, Args: []*ir.Expr{ir.EStr("-", 4, sp)}, Type: ir.TUtf8(0, 336), Span: sp}, Span: sp},
				{Name: "scalar_sub", ResultType: ir.TUtf8(0, 32), Expr: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: ir.EStr("aéβ", 32, sp), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), sp), ir.EUInt(3, ir.TUInt64(), sp)}, Type: ir.TUtf8(0, 32), Span: sp}, Span: sp},
				{Name: "float_div", ResultType: ir.TFloat64(ir.DefaultFloat64Policy()), Expr: ir.EBinary(ir.OpDiv, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 7.0, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp}, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 2.0, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp}, ir.TFloat64(ir.DefaultFloat64Policy()), sp), Span: sp},
			},
			Handlers: []ir.UIEventHandler{{
				EventName: "trigger_div_zero",
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name:  "last_div",
						Value: ir.ECall("safe_div", ir.TInt64(), sp, ir.EInt(10, ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp)),
					}},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			}},
			View: &ir.VNodeSpec{
				Kind: ir.VNodeElement,
				Tag:  "main",
				Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: field(stVar, "summary", ir.TUtf8(0, 256)), Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		}},
		Span: sp,
	}}

	out, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(ops_parity): %v", err)
	}
	eng, err := NewEngine(prog, "ops_parity_ui", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(ops_parity): %v", err)
	}
	goVM, _, err := eng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel: %v", err)
	}
	// Spot-check key derived values: loop_pat = (1 + 3 + 4) + 7 = 15; float_div = 3.5; scalar_sub = "éβ".
	if goVM.Derived["loop_pat"] != int64(15) {
		t.Fatalf("expected loop_pat=15, got %#v", goVM.Derived["loop_pat"])
	}
	if goVM.Derived["float_div"] != 3.5 {
		t.Fatalf("expected float_div=3.5, got %#v", goVM.Derived["float_div"])
	}
	if goVM.Derived["scalar_sub"] != "éβ" {
		t.Fatalf("expected scalar_sub=éβ, got %#v", goVM.Derived["scalar_sub"])
	}
	// Divide-by-zero MUST trap in Go.
	if err := eng.Dispatch("trigger_div_zero", VUnit()); err == nil {
		t.Fatalf("expected divide-by-zero to fail in Go Engine")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrBound {
		t.Fatalf("expected ErrBound on divide-by-zero in Go, got %v", err)
	}

	harness := `
import * as mod from './app.mjs';
const app = mod.createApp();
const vm = app.getViewModel();
let divErr = null;
try { app.dispatch('trigger_div_zero', null); } catch (e) { divErr = e; }
if (!divErr || divErr.name !== 'FariUIError' || divErr.code !== 'BOUNDARY') {
  throw new Error('expected FariUIError.BOUNDARY on divide-by-zero in JS, got ' + divErr);
}
print(JSON.stringify(vm));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	var jsVM ViewModel
	if err := json.Unmarshal(raw, &jsVM); err != nil {
		t.Fatalf("unmarshal gjs VM: %v\nraw:\n%s", err, string(raw))
	}
	assertViewModelParity(t, "ops_parity", goVM, &jsVM)

	// Compile-time fail-closed check (zero silent fallbacks) in BOTH EmitClientJS and CompileSwiftUI.
	badSpan := ir.Span{File: "bad_op.fari", Start: ir.Pos{Line: 55, Col: 9}, End: ir.Pos{Line: 55, Col: 20}}
	if _, err := emitJSExpr(&ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Span: badSpan}, prog); err == nil {
		t.Fatalf("expected emitJSExpr to fail closed on unsupported ExprRegexOp")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget || !strings.Contains(err.Error(), "bad_op.fari:55:") {
		t.Fatalf("expected ErrTarget at bad_op.fari:55, got %v", err)
	}
	if _, _, err := emitJSPattern(&ir.Pattern{Kind: ir.PatJsonPresence, Span: badSpan}, "_sv", nil, prog); err == nil {
		t.Fatalf("expected emitJSPattern to fail closed on unsupported PatJsonPresence")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for PatJsonPresence, got %v", err)
	}
	// SwiftUI fail-closed check: unsupported collection op in derived expression MUST return ErrTarget (not silently drop op).
	swBad := buildSharedSwiftUIProgram()
	swBad.UIs[0].Components[0].Derived[0] = ir.DerivedStateSpec{
		Name:       "sorted_jobs",
		ResultType: ir.TSeq(ir.TNamed("JobRow"), 0, 64),
		Expr: &ir.Expr{
			Kind:   ir.ExprCollectionOp,
			CollOp: ir.CollSeqSort,
			Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), badSpan), Field: "jobs", Span: badSpan},
			KeyFn: &ir.Expr{
				Kind:       ir.ExprMakeClosure,
				ClosureTag: "k",
				Params:     []ir.ParamDecl{{Name: "r", Type: ir.TNamed("JobRow"), Span: badSpan}},
				Body:       &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("r", ir.TNamed("JobRow"), badSpan), Field: "id", Type: ir.TUtf8(1, 64), Span: badSpan},
				Type:       ir.TClosure("k", []*ir.Type{ir.TNamed("JobRow")}, ir.TUtf8(1, 64), nil, 64, false),
				Span:       badSpan,
			},
			Type: ir.TSeq(ir.TNamed("JobRow"), 0, 64),
			Span: badSpan,
		},
		Span: badSpan,
	}
	if _, err := CompileSwiftUI(swBad, SwiftUIOptions{}); err == nil {
		t.Fatalf("expected CompileSwiftUI to fail closed on unsupported CollSeqSort")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget || !strings.Contains(err.Error(), "bad_op.fari:55:") {
		t.Fatalf("expected ErrTarget at bad_op.fari:55 for unsupported SwiftUI CollSeqSort, got %v", err)
	}
}

func TestPatchPlanRichMetaEqualityAndStreamEdgeCases(t *testing.T) {
	// 1. DiffViewTrees MUST NOT emit spurious PatchReplace on identical table/virtual_list/svg/canvas nodes.
	g1, err := LayoutGraph([]GraphNodeInput{{ID: "a", Label: "A", Status: "running"}}, nil, DefaultGraphLayoutOptions())
	if err != nil {
		t.Fatal(err)
	}
	tree := &ViewNode{
		Kind: "element",
		Tag:  "main",
		Children: []*ViewNode{
			{Kind: "table", Tag: "table", Table: &TableView{Caption: "Jobs", Columns: []TableColumnView{{Key: "id", Header: "ID", Scope: "col"}}, Rows: []TableRowView{{Key: "a", Cells: []TableCellView{{ColKey: "id", Text: "a"}}}}, MaxRows: 10}},
			{Kind: "virtual_list", Tag: "div", VirtualList: &VirtualListView{Window: ComputeVirtualWindow(2, 10, 0, 20, 4, 1), Items: []*ViewNode{{Kind: "element", Tag: "div", Key: "e1", Children: []*ViewNode{{Kind: "text", Text: "hi"}}}}}},
			{Kind: "svg", Tag: "svg", SVG: &SVGView{Width: 400, Height: 200, ViewBox: g1.ViewBox, MaxElements: 64, Graph: g1}},
			{Kind: "canvas", Tag: "canvas", Canvas: &CanvasView{Width: 400, Height: 200, MaxOps: 64, Ops: g1.CanvasOps}},
		},
	}
	noChangePlan, err := DiffViewTrees(tree, tree.Clone(), "")
	if err != nil {
		t.Fatalf("DiffViewTrees(unchanged): %v", err)
	}
	if len(noChangePlan.Ops) != 0 {
		t.Fatalf("expected 0 patch ops for unchanged rich widgets, got %d: %+v", len(noChangePlan.Ops), noChangePlan.Ops)
	}
	changed := tree.Clone()
	changed.Children[0].Table.Columns[0].Header = "Job Identifier"
	changed.Children[3].Canvas.Ops[0].Fill = "#000000"
	changedPlan, err := DiffViewTrees(tree, changed, "")
	if err != nil {
		t.Fatalf("DiffViewTrees(changed): %v", err)
	}
	if len(changedPlan.Ops) != 2 {
		t.Fatalf("expected exactly 2 PatchReplace ops (table header + canvas op), got %d: %+v", len(changedPlan.Ops), changedPlan.Ops)
	}

	// 2. StreamController bounded reorder overflow + re-entrant Enqueue during Drain + rollback on commit error.
	sc, err := NewStreamController(ir.UIStreamSpec{
		Name:            "s",
		Transport:       ir.StreamSSE,
		Channel:         "c",
		QueueLimit:      2,
		SequenceOrdered: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Fill reorder buffer (limit=2) with seq 2 and 3, then push seq 4 (dropped with reorder_full).
	sc.Enqueue(StreamEvent{Seq: 2, Epoch: 1})
	sc.Enqueue(StreamEvent{Seq: 3, Epoch: 1})
	if _, err := sc.Drain(nil); err != nil {
		t.Fatal(err)
	}
	sc.Enqueue(StreamEvent{Seq: 4, Epoch: 1})
	if _, err := sc.Drain(nil); err != nil {
		t.Fatal(err)
	}
	if st := sc.Stats(); st.ReorderLen != 2 || st.DroppedCount != 1 {
		t.Fatalf("expected ReorderLen=2 DroppedCount=1, got %+v", st)
	}

	// Re-entrant Enqueue inside Drain must not overwrite in-flight slice, and commit error on seq 2 must preserve seq 2 in reorder!
	sc.Enqueue(StreamEvent{Seq: 1, Epoch: 1})
	var seenSeqs []uint64
	_, drainErr := sc.Drain(func(ev StreamEvent) error {
		seenSeqs = append(seenSeqs, ev.Seq)
		if ev.Seq == 1 {
			sc.Enqueue(StreamEvent{Seq: 5, Epoch: 1})
			return nil
		}
		if ev.Seq == 2 {
			return fmt.Errorf("simulated handler failure on seq 2")
		}
		return nil
	})
	if drainErr == nil {
		t.Fatalf("expected Drain to return commit error on seq 2")
	}
	if st := sc.Stats(); st.LastCommittedSeq != 1 || st.ReorderLen != 2 || st.IngressLen != 1 {
		t.Fatalf("expected LastCommittedSeq=1 ReorderLen=2 (seq 2 preserved + seq 3) IngressLen=1 (seq 5), got %+v", st)
	}
	// Retry Drain with succeeding handler -> flushes preserved seq 2 and 3 in order, then buffers seq 5 (gap at 4)!
	committed, err := sc.Drain(func(ev StreamEvent) error {
		seenSeqs = append(seenSeqs, ev.Seq)
		return nil
	})
	if err != nil {
		t.Fatalf("retry Drain failed: %v", err)
	}
	if len(committed) != 2 || committed[0].Seq != 2 || committed[1].Seq != 3 {
		t.Fatalf("expected retry Drain to flush [2, 3], got %+v", committed)
	}
	if st := sc.Stats(); st.LastCommittedSeq != 3 || st.ReorderLen != 1 {
		t.Fatalf("expected LastCommittedSeq=3 ReorderLen=1 (seq 5 buffered), got %+v", st)
	}
	if pending := sc.PendingReorderSeqs(); !reflect.DeepEqual(pending, []uint64{5}) {
		t.Fatalf("expected pending reorder seqs [5], got %v", pending)
	}
}

func TestChildComponentDerivedFormResultAndSortDomParityInGJS(t *testing.T) {
	sp := ir.Span{File: "gen2_parity.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	rankedT := ir.TRecord("RankedItem",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 16)},
		ir.FieldDecl{Name: "rank", Type: ir.TInt64()},
	)
	formT := ir.TRecord("ChildFormPayload",
		ir.FieldDecl{Name: "note", Type: ir.TUtf8(1, 64)},
	)
	stateT := ir.TRecord("Gen2State",
		ir.FieldDecl{Name: "items", Type: ir.TSeq(ir.TNamed("RankedItem"), 0, 16)},
		ir.FieldDecl{Name: "use_virtual", Type: ir.TBool()},
		ir.FieldDecl{Name: "banner", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "res_ok", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))},
		ir.FieldDecl{Name: "res_err", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))},
	)
	tRanked := ir.TNamed("RankedItem")
	tRankedSeq := ir.TSeq(tRanked, 0, 16)
	tForm := ir.TNamed("ChildFormPayload")
	tState := ir.TNamed("Gen2State")
	tRes := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	stVar := ir.EVar("state", tState, sp)
	field := func(target *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: target, Field: name, Type: typ, Span: sp}
	}
	mkItem := func(id string, rank int64) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord,
			Type: tRanked,
			Fields: []ir.FieldInit{
				{Name: "id", Value: ir.EStr(id, 16, sp)},
				{Name: "rank", Value: ir.EInt(rank, ir.TInt64(), sp)},
			},
			Span: sp,
		}
	}

	prog := ir.NewProgram("gen2_parity")
	prog.Types = []ir.TypeDecl{
		{Name: "RankedItem", Body: rankedT, Span: sp},
		{Name: "ChildFormPayload", Body: formT, Span: sp},
		{Name: "Gen2State", Body: stateT, Span: sp},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "valid_note",
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(1, 64), Span: sp}},
			Return: ir.TBool(),
			Body: &ir.Expr{
				Kind:    ir.ExprUnary,
				UnaryOp: ir.OpNot,
				Value: &ir.Expr{
					Kind:     ir.ExprStringOp,
					StringOp: ir.StrStartsWith,
					Target:   ir.EVar("s", ir.TUtf8(1, 64), sp),
					Args:     []*ir.Expr{ir.EStr("NO:", 64, sp)},
					Type:     ir.TBool(),
					Span:     sp,
				},
				Type: ir.TBool(),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "cmp_rank_bool",
			Params: []ir.ParamDecl{
				{Name: "a", Type: tRanked, Span: sp},
				{Name: "b", Type: tRanked, Span: sp},
			},
			Return: ir.TBool(),
			Body: ir.EBinary(
				ir.OpLt,
				field(ir.EVar("a", tRanked, sp), "rank", ir.TInt64()),
				field(ir.EVar("b", tRanked, sp), "rank", ir.TInt64()),
				ir.TBool(),
				sp,
			),
			Span: sp,
		},
		{
			Name: "cmp_rank_int",
			Params: []ir.ParamDecl{
				{Name: "a", Type: tRanked, Span: sp},
				{Name: "b", Type: tRanked, Span: sp},
			},
			Return: ir.TInt64(),
			Body: ir.EBinary(
				ir.OpSub,
				field(ir.EVar("a", tRanked, sp), "rank", ir.TInt64()),
				field(ir.EVar("b", tRanked, sp), "rank", ir.TInt64()),
				ir.TInt64(),
				sp,
			),
			Span: sp,
		},
	}

	childForm := &ir.FormSpec{
		OnSubmitEvent: "child_submit",
		SubmitLabel:   "Save Note",
		Fields: []ir.FormFieldSpec{{
			Name:        "note",
			Label:       "Note",
			InputType:   "text",
			ValueType:   ir.TUtf8(1, 64),
			ValidatorFn: "valid_note",
			Required:    true,
			Span:        sp,
		}},
		Span: sp,
	}

	// Sub-phase A: ir.Verify-clean end-to-end CompileWebUI + NewEngine + GJS parity covering:
	//   - child component VNodeForm discovery in _FORM_SPECS (collectFormSpecs across VNodeComponent)
	//   - standalone VNodeIf wrapper Attrs/AriaAttrs/Events parity
	//   - _valStr(Result) formatting for Ok/Err in BoundText & Attrs
	//   - desc=true 2-arg Bool & Int64 comparator strict weak ordering & stability
	//   - keyed div switching between virtual_list and plain element + data-total-height-px
	tChildState := ir.TRecord("ChildPanelState",
		ir.FieldDecl{Name: "tag", Type: ir.TUtf8(0, 32), Span: sp},
		ir.FieldDecl{Name: "ok_val", Type: tRes, Span: sp},
		ir.FieldDecl{Name: "err_val", Type: tRes, Span: sp},
	)
	prog.Types = append(prog.Types, ir.TypeDecl{Name: "ChildPanelState", Body: tChildState, Span: sp})
	childStVar := ir.EVar("state", ir.TNamed("ChildPanelState"), sp)

	childCompVerified := ir.UIComponentSpec{
		Name:      "ChildPanel",
		StateType: ir.TNamed("ChildPanelState"),
		InitExpr: &ir.Expr{
			Kind: ir.ExprRecord,
			Type: ir.TNamed("ChildPanelState"),
			Fields: []ir.FieldInit{
				{Name: "tag", Value: ir.EStr("child:verified", 32, sp)},
				{Name: "ok_val", Value: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EInt(42, ir.TInt64(), sp), Type: tRes, Span: sp}},
				{Name: "err_val", Value: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("bad_input", 32, sp), Type: tRes, Span: sp}},
			},
			Span: sp,
		},
		Derived: []ir.DerivedStateSpec{{
			Name:       "panel_tag",
			ResultType: ir.TUtf8(0, 32),
			Expr:       field(childStVar, "tag", ir.TUtf8(0, 32)),
			Span:       sp,
		}},
		KeyedPatching: true,
		View: &ir.VNodeSpec{
			Kind:      ir.VNodeIf,
			Cond:      ir.EBool(true, sp),
			KeyExpr:   ir.EStr("child-panel", 32, sp),
			Classes:   []string{"child-if-wrap"},
			Attrs:     map[string]*ir.Expr{"data-res": field(childStVar, "ok_val", tRes)},
			AriaAttrs: map[string]string{"aria-label": "Child Panel Wrapper"},
			Events:    map[string]string{"click": "toggle_view"},
			Children: []*ir.VNodeSpec{
				{Kind: ir.VNodeElement, Tag: "h2", Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: field(childStVar, "tag", ir.TUtf8(0, 32)), Span: sp},
				}, Span: sp},
				{Kind: ir.VNodeElement, Tag: "p", Classes: []string{"res-ok"}, Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: field(childStVar, "ok_val", tRes), Span: sp},
				}, Span: sp},
				{Kind: ir.VNodeElement, Tag: "p", Classes: []string{"res-err"}, Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: field(childStVar, "err_val", tRes), Span: sp},
				}, Span: sp},
				{Kind: ir.VNodeForm, Form: childForm, Span: sp},
			},
			Span: sp,
		},
		Span: sp,
	}

	rootComp := ir.UIComponentSpec{
		Name:          "Gen2Root",
		StateType:     tState,
		KeyedPatching: true,
		InitExpr: &ir.Expr{
			Kind: ir.ExprRecord,
			Type: tState,
			Fields: []ir.FieldInit{
				{Name: "items", Value: &ir.Expr{
					Kind: ir.ExprSeqLit,
					Type: tRankedSeq,
					Args: []*ir.Expr{mkItem("a", 1), mkItem("b", 1), mkItem("c", 2), mkItem("d", 2)},
					Span: sp,
				}},
				{Name: "use_virtual", Value: ir.EBool(true, sp)},
				{Name: "banner", Value: ir.EStr("init", 64, sp)},
				{Name: "res_ok", Value: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EInt(42, ir.TInt64(), sp), Type: tRes, Span: sp}},
				{Name: "res_err", Value: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("bad_input", 32, sp), Type: tRes, Span: sp}},
			},
			Span: sp,
		},
		Derived: []ir.DerivedStateSpec{
			{
				Name:       "sorted_desc_bool",
				ResultType: tRankedSeq,
				Expr: &ir.Expr{
					Kind:      ir.ExprCollectionOp,
					CollOp:    ir.CollSeqSort,
					Target:    field(stVar, "items", tRankedSeq),
					Name:      "cmp_rank_bool",
					SortOrder: ir.OrderDesc,
					Type:      tRankedSeq,
					Span:      sp,
				},
				Span: sp,
			},
			{
				Name:       "sorted_desc_int",
				ResultType: tRankedSeq,
				Expr: &ir.Expr{
					Kind:      ir.ExprCollectionOp,
					CollOp:    ir.CollSeqSort,
					Target:    field(stVar, "items", tRankedSeq),
					Name:      "cmp_rank_int",
					SortOrder: ir.OrderDesc,
					Type:      tRankedSeq,
					Span:      sp,
				},
				Span: sp,
			},
		},
		Handlers: []ir.UIEventHandler{
			{
				EventName: "toggle_view",
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name:  "use_virtual",
						Value: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNot, Value: field(stVar, "use_virtual", ir.TBool()), Type: ir.TBool(), Span: sp},
					}},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
			{
				EventName: "child_submit",
				ParamName: "f",
				ParamType: tForm,
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name:  "banner",
						Value: field(ir.EVar("f", tForm, sp), "note", ir.TUtf8(1, 64)),
					}},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
		},
		View: &ir.VNodeSpec{
			Kind: ir.VNodeElement,
			Tag:  "main",
			Children: []*ir.VNodeSpec{
				{
					Kind:      ir.VNodeComponent,
					Component: "ChildPanel",
					Span:      sp,
				},
				{
					Kind: ir.VNodeIf,
					Cond: field(stVar, "use_virtual", ir.TBool()),
					Children: []*ir.VNodeSpec{{
						Kind:    ir.VNodeVirtualList,
						KeyExpr: ir.EStr("mode-slot", 32, sp),
						VirtualList: &ir.VirtualListSpec{
							ItemsExpr:     field(stVar, "items", tRankedSeq),
							KeyExpr:       field(ir.EVar("row", tRanked, sp), "id", ir.TUtf8(1, 16)),
							ItemVar:       "row",
							ItemHeightPX:  20,
							ViewportItems: 4,
							Overscan:      1,
							MaxItems:      16,
							Template: &ir.VNodeSpec{
								Kind: ir.VNodeElement,
								Tag:  "div",
								Children: []*ir.VNodeSpec{
									{Kind: ir.VNodeBoundText, Expr: field(ir.EVar("row", tRanked, sp), "id", ir.TUtf8(1, 16)), Span: sp},
								},
								Span: sp,
							},
							Span: sp,
						},
						Span: sp,
					}},
					Else: []*ir.VNodeSpec{{
						Kind:    ir.VNodeElement,
						Tag:     "div",
						KeyExpr: ir.EStr("mode-slot", 32, sp),
						Classes: []string{"plain-slot"},
						Children: []*ir.VNodeSpec{
							{Kind: ir.VNodeText, Text: "Plain Div Mode", Span: sp},
						},
						Span: sp,
					}},
					Span: sp,
				},
			},
			Span: sp,
		},
		Span: sp,
	}

	prog.UIs = []ir.UISpec{{
		Name:          "gen2_parity_ui",
		Interactive:   true,
		RootComponent: "Gen2Root",
		Components:    []ir.UIComponentSpec{rootComp, childCompVerified},
		EscapeHTML:    true,
		Span:          sp,
	}}

	out, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(gen2_parity): %v", err)
	}
	// Verify SSR HTML also emits Result values cleanly and data-total-height-px="80".
	htmlStr := string(out.HTML)
	if strings.Contains(htmlStr, "[object Object]") {
		t.Fatalf("SSR HTML leaked [object Object]: %s", htmlStr)
	}
	for _, want := range []string{`data-res="42"`, `>42<`, `>bad_input<`, `data-total-height-px="80"`, `aria-label="Child Panel Wrapper"`} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("SSR HTML missing %q:\n%s", want, htmlStr)
		}
	}
	eng, err := NewEngine(prog, "gen2_parity_ui", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(gen2_parity): %v", err)
	}

	type cp struct {
		Stage string     `json:"stage"`
		VM    *ViewModel `json:"vm"`
	}
	var goCPs []cp
	snapGo := func(stage string) *ViewModel {
		vm, _, err := eng.RenderViewModel()
		if err != nil {
			t.Fatalf("Go RenderViewModel(%s): %v", stage, err)
		}
		goCPs = append(goCPs, cp{Stage: stage, VM: vm})
		return vm
	}

	vm0 := snapGo("00_init")
	// Verify stable strict-weak-ordering descending sort: [c, d, a, b] for BOTH Bool and Int comparators.
	for _, key := range []string{"sorted_desc_bool", "sorted_desc_int"} {
		rows, ok := vm0.Derived[key].([]any)
		if !ok || len(rows) != 4 {
			t.Fatalf("unexpected %s: %#v", key, vm0.Derived[key])
		}
		got := make([]string, 4)
		for i, r := range rows {
			got[i] = r.(map[string]any)["id"].(string)
		}
		if strings.Join(got, ",") != "c,d,a,b" {
			t.Fatalf("%s violated desc strict-weak-ordering/stability: got %v want [c d a b]", key, got)
		}
	}

	// Verify child form invalid rejection & valid submission in Go.
	okBad, errsBad, err := eng.ValidateAndSubmitForm(childForm, map[string]string{"note": "NO:blocked"})
	if err != nil || okBad || errsBad["note"] == "" {
		t.Fatalf("expected Go child form validator failure, got ok=%v errs=%v err=%v", okBad, errsBad, err)
	}
	snapGo("01_child_form_invalid")
	okGood, errsGood, err := eng.ValidateAndSubmitForm(childForm, map[string]string{"note": "accepted"})
	if err != nil || !okGood || len(errsGood) != 0 {
		t.Fatalf("expected Go child form submit success, got ok=%v errs=%v err=%v", okGood, errsGood, err)
	}
	snapGo("02_child_form_valid")
	if err := eng.Dispatch("toggle_view", VUnit()); err != nil {
		t.Fatal(err)
	}
	snapGo("03_switched_to_plain_div")
	if err := eng.Dispatch("toggle_view", VUnit()); err != nil {
		t.Fatal(err)
	}
	snapGo("04_switched_back_to_virtual_list")

	harness := `
import * as mod from './app.mjs';

class MiniEl {
  constructor(tag) {
    this.nodeType = 1;
    this.tagName = String(tag).toUpperCase();
    this.nodeName = this.tagName;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(c) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    this.childNodes.push(c);
    return c;
  }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    if (!ref) { this.childNodes.push(c); return c; }
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) this.childNodes.push(c);
    else this.childNodes.splice(idx, 0, c);
    return c;
  }
  removeChild(c) {
    const idx = this.childNodes.indexOf(c);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    c.parentNode = null;
    return c;
  }
}
class MiniText {
  constructor(t) { this.nodeType = 3; this.nodeName = '#text'; this.parentNode = null; this.textContent = String(t); }
}
const doc = { createElement: (t) => new MiniEl(t), createTextNode: (t) => new MiniText(t) };

function findByKey(n, k) {
  if (!n) return null;
  if (n.attrs && n.attrs['data-fari-key'] === k) return n;
  for (const ch of (n.childNodes || [])) {
    const f = findByKey(ch, k);
    if (f) return f;
  }
  return null;
}

const root = doc.createElement('div');
const app = mod.createApp();
app.mount(root, doc);

const cps = [];
const snap = (stage) => cps.push({ stage, vm: app.getViewModel() });
snap('00_init');

// Verify virtual_list emits data-total-height-px matching SSR (4 items * 20px = 80).
const vlBefore = findByKey(app.getRootDOM(), 'mode-slot');
if (!vlBefore || vlBefore.getAttribute('data-total-height-px') !== '80' || vlBefore.getAttribute('data-fari-virtual') !== 'true') {
  throw new Error('virtual_list missing data-total-height-px=80: ' + JSON.stringify(vlBefore && vlBefore.attrs));
}

// Verify Result stringification in BoundText & Attrs has zero [object Object].
const childWrap = app.getRootDOM().childNodes[0];
if (childWrap.getAttribute('data-res') !== '42') {
  throw new Error('expected data-res=42, got ' + childWrap.getAttribute('data-res'));
}
if (childWrap.childNodes[0].childNodes[0].textContent !== 'child:verified') {
  throw new Error('expected child heading child:verified, got ' + childWrap.childNodes[0].childNodes[0].textContent);
}
if (childWrap.childNodes[1].childNodes[0].textContent !== '42' || childWrap.childNodes[2].childNodes[0].textContent !== 'bad_input') {
  throw new Error('unexpected Result BoundText: ' + childWrap.childNodes[1].childNodes[0].textContent + ' / ' + childWrap.childNodes[2].childNodes[0].textContent);
}

// Verify child component VNodeForm is registered in _FORM_SPECS and validates identically.
const bad = app.validateAndSubmitForm('child_submit', { note: 'NO:blocked' });
if (bad.ok) throw new Error('expected child_submit validator rejection');
snap('01_child_form_invalid');

const good = app.validateAndSubmitForm('child_submit', { note: 'accepted' });
if (!good.ok) throw new Error('expected child_submit valid submission: ' + JSON.stringify(good.errors));
snap('02_child_form_valid');

// Switch keyed mode-slot from virtual_list -> plain div element -> back to virtual_list.
app.dispatch('toggle_view', null);
const plainSlot = findByKey(app.getRootDOM(), 'mode-slot');
if (!plainSlot || plainSlot._fariVirtual || plainSlot.getAttribute('data-fari-virtual') || plainSlot.childNodes[0].textContent !== 'Plain Div Mode') {
  throw new Error('virtual_list -> plain div kind switch failed: ' + JSON.stringify(plainSlot && plainSlot.attrs));
}
snap('03_switched_to_plain_div');

app.dispatch('toggle_view', null);
const vlAfter = findByKey(app.getRootDOM(), 'mode-slot');
if (!vlAfter || !vlAfter._fariVirtual || vlAfter.getAttribute('data-total-height-px') !== '80') {
  throw new Error('plain div -> virtual_list kind switch failed: ' + JSON.stringify(vlAfter && vlAfter.attrs));
}
snap('04_switched_back_to_virtual_list');

print(JSON.stringify(cps));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	var jsCPs []cp
	if err := json.Unmarshal(raw, &jsCPs); err != nil {
		t.Fatalf("unmarshal gen2 gjs output: %v\nraw:\n%s", err, string(raw))
	}
	if len(jsCPs) != len(goCPs) {
		t.Fatalf("gen2 checkpoint count mismatch: go=%d js=%d", len(goCPs), len(jsCPs))
	}
	for i := range goCPs {
		assertViewModelParity(t, goCPs[i].Stage, goCPs[i].VM, jsCPs[i].VM)
	}

	// Sub-phase B: Direct NewEngine vs EmitClientJS GJS parity for child component Props + Derived
	// referenced directly inside ChildPanel.View (verifies model.go:VNodeComponent evaluates childComp.Derived
	// after child state & props in lockstep with js_emit.go:VNodeComponent).
	childCompDerived := ir.UIComponentSpec{
		Name:      "ChildDerivedPanel",
		StateType: ir.TUtf8(0, 32),
		InitExpr:  ir.EStr("child:", 32, sp),
		Props: []ir.FieldDecl{
			{Name: "prefix", Type: ir.TUtf8(0, 64), Span: sp},
			{Name: "ok_val", Type: tRes, Span: sp},
			{Name: "err_val", Type: tRes, Span: sp},
		},
		Derived: []ir.DerivedStateSpec{
			{
				Name:       "panel_heading",
				ResultType: ir.TUtf8(0, 128),
				Expr: &ir.Expr{
					Kind:     ir.ExprStringOp,
					StringOp: ir.StrConcat,
					Target:   ir.EVar("state", ir.TUtf8(0, 32), sp),
					Args:     []*ir.Expr{ir.EVar("prefix", ir.TUtf8(0, 64), sp)},
					Type:     ir.TUtf8(0, 128),
					Span:     sp,
				},
				Span: sp,
			},
			{
				Name:       "panel_heading_tagged",
				ResultType: ir.TUtf8(0, 160),
				Expr: &ir.Expr{
					Kind:     ir.ExprStringOp,
					StringOp: ir.StrConcat,
					Target:   ir.EVar("panel_heading", ir.TUtf8(0, 128), sp),
					Args:     []*ir.Expr{ir.EStr("!", 8, sp)},
					Type:     ir.TUtf8(0, 160),
					Span:     sp,
				},
				Span: sp,
			},
		},
		KeyedPatching: true,
		View: &ir.VNodeSpec{
			Kind:    ir.VNodeElement,
			Tag:     "section",
			Classes: []string{"derived-child"},
			Attrs:   map[string]*ir.Expr{"data-res": ir.EVar("ok_val", tRes, sp)},
			Children: []*ir.VNodeSpec{
				{Kind: ir.VNodeElement, Tag: "h2", Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: ir.EVar("panel_heading_tagged", ir.TUtf8(0, 160), sp), Span: sp},
				}, Span: sp},
				{Kind: ir.VNodeElement, Tag: "p", Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: ir.EVar("err_val", tRes, sp), Span: sp},
				}, Span: sp},
				{Kind: ir.VNodeForm, Form: childForm, Span: sp},
			},
			Span: sp,
		},
		Span: sp,
	}
	derivedRoot := rootComp
	derivedRoot.View = &ir.VNodeSpec{
		Kind: ir.VNodeElement,
		Tag:  "main",
		Children: []*ir.VNodeSpec{{
			Kind:      ir.VNodeComponent,
			Component: "ChildDerivedPanel",
			Attrs: map[string]*ir.Expr{
				"prefix":  field(stVar, "banner", ir.TUtf8(0, 64)),
				"ok_val":  field(stVar, "res_ok", tRes),
				"err_val": field(stVar, "res_err", tRes),
			},
			Span: sp,
		}},
		Span: sp,
	}
	derivedProg := *prog
	derivedProg.UIs = []ir.UISpec{{
		Name:          "child_derived_ui",
		Interactive:   true,
		RootComponent: "Gen2Root",
		Components:    []ir.UIComponentSpec{derivedRoot, childCompDerived},
		EscapeHTML:    true,
		Span:          sp,
	}}
	derivedEng, err := NewEngine(&derivedProg, "child_derived_ui", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(child_derived_ui): %v", err)
	}
	derivedJS, err := EmitClientJS(&derivedProg, derivedProg.UIs[0], "")
	if err != nil {
		t.Fatalf("EmitClientJS(child_derived_ui): %v", err)
	}
	vmD0, _, err := derivedEng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel(child_derived_ui init): %v", err)
	}
	if vmD0.Root.Children[0].Children[0].Children[0].Text != "child:init!" {
		t.Fatalf("expected child derived heading child:init!, got %q", vmD0.Root.Children[0].Children[0].Children[0].Text)
	}
	if vmD0.Root.Children[0].Attrs["data-res"] != "42" || vmD0.Root.Children[0].Children[1].Children[0].Text != "bad_input" {
		t.Fatalf("unexpected child Result rendering: attrs=%v err=%q", vmD0.Root.Children[0].Attrs, vmD0.Root.Children[0].Children[1].Children[0].Text)
	}
	okD, errsD, err := derivedEng.ValidateAndSubmitForm(childForm, map[string]string{"note": "updated"})
	if err != nil || !okD || len(errsD) != 0 {
		t.Fatalf("Go child_derived_ui form submit failed: ok=%v errs=%v err=%v", okD, errsD, err)
	}
	vmD1, _, err := derivedEng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel(child_derived_ui after submit): %v", err)
	}
	if vmD1.Root.Children[0].Children[0].Children[0].Text != "child:updated!" {
		t.Fatalf("expected updated child derived heading child:updated!, got %q", vmD1.Root.Children[0].Children[0].Children[0].Text)
	}

	derivedHarness := `
import * as mod from './app.mjs';
const app = mod.createApp();
const out = [{ stage: 'd0_init', vm: app.getViewModel() }];
const bad = app.validateAndSubmitForm('child_submit', { note: 'NO:reject' });
if (bad.ok) throw new Error('expected child_submit rejection in child_derived_ui');
const ok = app.validateAndSubmitForm('child_submit', { note: 'updated' });
if (!ok.ok) throw new Error('expected child_submit acceptance in child_derived_ui: ' + JSON.stringify(ok.errors));
out.push({ stage: 'd1_after_submit', vm: app.getViewModel() });
print(JSON.stringify(out));
`
	rawD := runGJSScript(t, derivedJS, derivedHarness)
	var jsDCPs []cp
	if err := json.Unmarshal(rawD, &jsDCPs); err != nil {
		t.Fatalf("unmarshal child_derived_ui gjs output: %v\nraw:\n%s", err, string(rawD))
	}
	if len(jsDCPs) != 2 {
		t.Fatalf("expected 2 derived checkpoints, got %d", len(jsDCPs))
	}
	assertViewModelParity(t, "d0_init", vmD0, jsDCPs[0].VM)
	assertViewModelParity(t, "d1_after_submit", vmD1, jsDCPs[1].VM)
}

func TestAllVNodeAttrsEventsSecurityAndFloat64PrecisionParityInGJS(t *testing.T) {
	requireGJS(t)
	sp := ir.Span{File: "gen4_parity.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	allowFloatPol := ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
	tFloat := ir.TFloat64(allowFloatPol)

	tRow := ir.TRecord("ItemRow",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 16), Span: sp},
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(1, 32), Span: sp},
	)
	tRowSeq := ir.TSeq(ir.TNamed("ItemRow"), 0, 8)
	tState := ir.TRecord("Gen4State",
		ir.FieldDecl{Name: "rows", Type: tRowSeq, Span: sp},
		ir.FieldDecl{Name: "link_url", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "dialog_open", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "pings", Type: ir.TInt64(), Span: sp},
	)
	stVar := ir.EVar("state", ir.TNamed("Gen4State"), sp)
	field := func(tgt *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: tgt, Field: name, Type: typ, Span: sp}
	}
	fconst := func(v float64) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: v, Type: tFloat, Span: sp}
	}

	buildProg := func(initURL string, overrideKind ir.VNodeKind, overrideHref *ir.Expr) *ir.Program {
		p := ir.NewProgram("gen4_parity")
		p.Profile.AllowFloat64 = true
		p.Profile.Float64 = allowFloatPol
		p.Types = []ir.TypeDecl{
			{Name: "ItemRow", Body: tRow, Span: sp},
			{Name: "Gen4State", Body: tState, Span: sp},
		}
		hrefFor := func(kind ir.VNodeKind) *ir.Expr {
			if overrideKind == kind && overrideHref != nil {
				return overrideHref
			}
			return field(stVar, "link_url", ir.TUtf8(1, 64))
		}
		view := &ir.VNodeSpec{
			Kind: ir.VNodeElement,
			Tag:  "main",
			Children: []*ir.VNodeSpec{
				{
					Kind:      ir.VNodeKeyedEach,
					Tag:       "ul",
					ItemsExpr: field(stVar, "rows", tRowSeq),
					ItemVar:   "it",
					KeyExpr:   field(ir.EVar("it", ir.TNamed("ItemRow"), sp), "id", ir.TUtf8(1, 16)),
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("keyed_each", 32, sp),
						"href":      hrefFor(ir.VNodeKeyedEach),
					},
					Events: map[string]string{"click": "ping"},
					Children: []*ir.VNodeSpec{{
						Kind: ir.VNodeElement,
						Tag:  "li",
						Children: []*ir.VNodeSpec{{
							Kind: ir.VNodeBoundText,
							Expr: field(ir.EVar("it", ir.TNamed("ItemRow"), sp), "label", ir.TUtf8(1, 32)),
							Span: sp,
						}},
						Span: sp,
					}},
					Span: sp,
				},
				{
					Kind: ir.VNodeTable,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("table", 32, sp),
						"href":      hrefFor(ir.VNodeTable),
					},
					Events: map[string]string{"click": "ping"},
					Table: &ir.TableSpec{
						Caption:    "Items",
						RowsExpr:   field(stVar, "rows", tRowSeq),
						RowKeyExpr: field(ir.EVar("row", ir.TNamed("ItemRow"), sp), "id", ir.TUtf8(1, 16)),
						MaxRows:    8,
						Columns:    []ir.TableColumnSpec{{Key: "label", Header: "Label", Scope: "col"}},
						Span:       sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeDialog,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("dialog", 32, sp),
						"href":      hrefFor(ir.VNodeDialog),
					},
					Events: map[string]string{"click": "ping"},
					Dialog: &ir.DialogSpec{
						Title:        "Details",
						OpenExpr:     field(stVar, "dialog_open", ir.TBool()),
						OnCloseEvent: "ping",
						Modal:        true,
						FocusTrap:    true,
						Children:     []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "Body", Span: sp}},
						Span:         sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeForm,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("form", 32, sp),
						"action":    hrefFor(ir.VNodeForm),
					},
					Events: map[string]string{"click": "ping"},
					Form: &ir.FormSpec{
						OnSubmitEvent: "ping",
						SubmitLabel:   "Go",
						Fields:        []ir.FormFieldSpec{{Name: "q", Label: "Q", InputType: "text", ValueType: ir.TUtf8(0, 32), Span: sp}},
						Span:          sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeVirtualList,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("virtual_list", 32, sp),
						"href":      hrefFor(ir.VNodeVirtualList),
					},
					Events: map[string]string{"click": "ping"},
					VirtualList: &ir.VirtualListSpec{
						ItemsExpr:     field(stVar, "rows", tRowSeq),
						KeyExpr:       field(ir.EVar("row", ir.TNamed("ItemRow"), sp), "id", ir.TUtf8(1, 16)),
						ItemVar:       "row",
						ItemHeightPX:  24,
						ViewportItems: 4,
						Overscan:      1,
						MaxItems:      8,
						Template: &ir.VNodeSpec{
							Kind: ir.VNodeElement,
							Tag:  "div",
							Children: []*ir.VNodeSpec{{
								Kind: ir.VNodeBoundText,
								Expr: field(ir.EVar("row", ir.TNamed("ItemRow"), sp), "label", ir.TUtf8(1, 32)),
								Span: sp,
							}},
							Span: sp,
						},
						Span: sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeSVG,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("svg", 32, sp),
					},
					Events: map[string]string{"click": "ping"},
					SVG: &ir.SVGSpec{
						Width:       100,
						Height:      60,
						ViewBox:     "0 0 100 60",
						MaxElements: 8,
						Span:        sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeCanvas,
					Attrs: map[string]*ir.Expr{
						"data-kind": ir.EStr("canvas", 32, sp),
					},
					Events: map[string]string{"click": "ping"},
					Canvas: &ir.CanvasSpec{
						Width:  100,
						Height: 60,
						MaxOps: 8,
						Span:   sp,
					},
					Span: sp,
				},
				{
					Kind: ir.VNodeElement,
					Tag:  "section",
					Attrs: map[string]*ir.Expr{
						"data-pi":      fconst(3.141592653589793),
						"data-neg":     fconst(-0.30000000000000004),
						"data-negzero": fconst(math.Copysign(0, -1)),
						"data-posinf":  fconst(math.Inf(1)),
						"data-neginf":  fconst(math.Inf(-1)),
						"data-nan":     fconst(math.NaN()),
					},
					Children: []*ir.VNodeSpec{
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-pi"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(3.141592653589793), Span: sp}}, Span: sp},
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-neg"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(-0.30000000000000004), Span: sp}}, Span: sp},
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-negzero"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(math.Copysign(0, -1)), Span: sp}}, Span: sp},
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-posinf"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(math.Inf(1)), Span: sp}}, Span: sp},
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-neginf"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(math.Inf(-1)), Span: sp}}, Span: sp},
						{Kind: ir.VNodeElement, Tag: "span", Classes: []string{"f-nan"}, Children: []*ir.VNodeSpec{{Kind: ir.VNodeBoundText, Expr: fconst(math.NaN()), Span: sp}}, Span: sp},
					},
					Span: sp,
				},
			},
			Span: sp,
		}
		p.UIs = []ir.UISpec{{
			Name:          "gen4_ui",
			Interactive:   true,
			RootComponent: "Gen4Root",
			EscapeHTML:    true,
			Components: []ir.UIComponentSpec{{
				Name:          "Gen4Root",
				StateType:     ir.TNamed("Gen4State"),
				KeyedPatching: true,
				InitExpr: &ir.Expr{
					Kind: ir.ExprRecord,
					Type: ir.TNamed("Gen4State"),
					Fields: []ir.FieldInit{
						{Name: "rows", Value: &ir.Expr{
							Kind: ir.ExprSeqLit,
							Type: tRowSeq,
							Args: []*ir.Expr{{
								Kind: ir.ExprRecord,
								Type: ir.TNamed("ItemRow"),
								Fields: []ir.FieldInit{
									{Name: "id", Value: ir.EStr("r1", 16, sp)},
									{Name: "label", Value: ir.EStr("Row 1", 32, sp)},
								},
								Span: sp,
							}},
							Span: sp,
						}},
						{Name: "link_url", Value: ir.EStr(initURL, 64, sp)},
						{Name: "dialog_open", Value: ir.EBool(false, sp)},
						{Name: "pings", Value: ir.EInt(0, ir.TInt64(), sp)},
					},
					Span: sp,
				},
				Handlers: []ir.UIEventHandler{
					{
						EventName: "ping",
						Body: &ir.Expr{
							Kind:   ir.ExprRecordUpdate,
							Target: stVar,
							Fields: []ir.FieldInit{{
								Name:  "pings",
								Value: ir.EBinary(ir.OpAdd, field(stVar, "pings", ir.TInt64()), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
							}},
							Type: ir.TNamed("Gen4State"),
							Span: sp,
						},
						Span: sp,
					},
					{
						EventName: "poison_url",
						Body: &ir.Expr{
							Kind:   ir.ExprRecordUpdate,
							Target: stVar,
							Fields: []ir.FieldInit{{
								Name:  "link_url",
								Value: ir.EStr("javascript:alert(1)", 64, sp),
							}},
							Type: ir.TNamed("Gen4State"),
							Span: sp,
						},
						Span: sp,
					},
				},
				View: view,
				Span: sp,
			}},
			Span: sp,
		}}
		return p
	}

	// (A) Safe URL: Go SSR HTML + Go ViewModel vs GJS ViewModel + mounted DOM across all 7 VNode kinds + Float64 precision.
	safeProg := buildProg("/jobs/1", "", nil)
	out, err := CompileWebUI(safeProg, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(gen4 safe): %v", err)
	}
	htmlStr := string(out.HTML)
	for _, want := range []string{
		`data-kind="keyed_each"`, `data-kind="table"`, `data-kind="dialog"`,
		`data-kind="form"`, `data-kind="virtual_list"`, `data-kind="svg"`, `data-kind="canvas"`,
		`href="/jobs/1"`, `action="/jobs/1"`, `data-fari-on-click="ping"`,
		`data-pi="3.141592653589793"`, `>3.141592653589793<`,
		`data-neg="-0.30000000000000004"`, `>-0.30000000000000004<`,
		`data-negzero="0"`, `data-posinf="Infinity"`, `>Infinity<`,
		`data-neginf="-Infinity"`, `>-Infinity<`, `data-nan="NaN"`, `>NaN<`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("SSR HTML missing %q:\n%s", want, htmlStr)
		}
	}
	if strings.Contains(string(out.ClientJS), "+Inf") || strings.Contains(string(out.ClientJS), "-Inf") {
		t.Fatalf("ClientJS emitted invalid +Inf/-Inf literal")
	}
	if !strings.Contains(string(out.ClientJS), "3.141592653589793") ||
		!strings.Contains(string(out.ClientJS), "Number.POSITIVE_INFINITY") ||
		!strings.Contains(string(out.ClientJS), "Number.NEGATIVE_INFINITY") ||
		!strings.Contains(string(out.ClientJS), "Number.NaN") {
		t.Fatalf("ClientJS missing lossless float64 / special literals")
	}

	eng, err := NewEngine(safeProg, "gen4_ui", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(gen4 safe): %v", err)
	}
	goVM, _, err := eng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel(gen4 safe): %v", err)
	}
	if err := eng.Dispatch("poison_url", VUnit()); err != nil {
		t.Fatalf("Go Dispatch(poison_url): %v", err)
	}
	if _, _, err := eng.RenderViewModel(); err == nil || !strings.Contains(err.Error(), string(ir.ErrAuth)) {
		t.Fatalf("expected Go RenderViewModel to reject dynamic unsafe URL with ErrAuth, got %v", err)
	}

	harness := `
import * as mod from './app.mjs';

class MiniEl {
  constructor(tag) {
    this.nodeType = 1;
    this.tagName = String(tag).toUpperCase();
    this.nodeName = this.tagName;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(c) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    this.childNodes.push(c);
    return c;
  }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    c.parentNode = this;
    if (!ref) { this.childNodes.push(c); return c; }
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) this.childNodes.push(c);
    else this.childNodes.splice(idx, 0, c);
    return c;
  }
  removeChild(c) {
    const idx = this.childNodes.indexOf(c);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    c.parentNode = null;
    return c;
  }
}
class MiniText {
  constructor(t) { this.nodeType = 3; this.nodeName = '#text'; this.parentNode = null; this.textContent = String(t); }
}
const doc = {
  createElement: (t) => new MiniEl(t),
  createElementNS: (_ns, t) => new MiniEl(t),
  createTextNode: (t) => new MiniText(t),
};

const app = mod.createApp();
const root = doc.createElement('div');
app.mount(root, doc);
const vm = app.getViewModel();

const expectedKinds = ['keyed_each', 'table', 'dialog', 'form', 'virtual_list', 'svg', 'canvas'];
const mainEl = app.getRootDOM();
for (let i = 0; i < expectedKinds.length; i++) {
  const el = mainEl.childNodes[i];
  if (el.getAttribute('data-kind') !== expectedKinds[i]) {
    throw new Error('DOM child ' + i + ' expected data-kind=' + expectedKinds[i] + ', got ' + el.getAttribute('data-kind'));
  }
  if (el.getAttribute('data-fari-on-click') !== 'ping') {
    throw new Error('DOM child ' + expectedKinds[i] + ' missing data-fari-on-click=ping');
  }
}
const floatSec = mainEl.childNodes[7];
if (floatSec.getAttribute('data-pi') !== '3.141592653589793' ||
    floatSec.getAttribute('data-neg') !== '-0.30000000000000004' ||
    floatSec.getAttribute('data-negzero') !== '0' ||
    floatSec.getAttribute('data-posinf') !== 'Infinity' ||
    floatSec.getAttribute('data-neginf') !== '-Infinity' ||
    floatSec.getAttribute('data-nan') !== 'NaN') {
  throw new Error('unexpected float DOM attrs: ' + JSON.stringify(floatSec.attrs));
}

// Verify dynamic unsafe URL is rejected in JS even on headless dispatch/getViewModel().
const headless = mod.createApp();
let rejectedAuth = false;
try {
  headless.dispatch('poison_url', null);
  headless.getViewModel();
} catch (e) {
  rejectedAuth = !!(e && e.code === 'AUTH');
}
if (!rejectedAuth) {
  throw new Error('expected JS getViewModel to fail closed with AUTH on dynamic javascript: URL');
}

print(JSON.stringify(vm));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	var jsVM ViewModel
	if err := json.Unmarshal(raw, &jsVM); err != nil {
		t.Fatalf("unmarshal gen4 gjs vm: %v\nraw:\n%s", err, string(raw))
	}
	assertViewModelParity(t, "gen4_all_vnode_attrs_events_float64", goVM, &jsVM)

	// (B) Unsafe URL attr rejection across ALL 5 newly-hardened VNode kinds (both static literal & dynamic state).
	unsafeKinds := []ir.VNodeKind{
		ir.VNodeKeyedEach,
		ir.VNodeTable,
		ir.VNodeDialog,
		ir.VNodeForm,
		ir.VNodeVirtualList,
	}
	for _, kind := range unsafeKinds {
		t.Run("static_unsafe_url_"+string(kind), func(t *testing.T) {
			badProg := buildProg("/jobs/1", kind, ir.EStr("javascript:alert(1)", 64, sp))
			if _, err := CompileWebUI(badProg, CompileOptions{AllowInteractive: true}); err == nil || !strings.Contains(err.Error(), string(ir.ErrAuth)) {
				t.Fatalf("expected CompileWebUI ErrAuth for static unsafe URL on %s, got %v", kind, err)
			}
		})
		t.Run("dynamic_unsafe_url_"+string(kind), func(t *testing.T) {
			// Isolate only this kind reading state.link_url = "javascript:alert(1)"; all other kinds keep safe literal "/safe".
			badProg := buildProg("javascript:alert(1)", "", nil)
			for _, ch := range badProg.UIs[0].Components[0].View.Children {
				if ch.Kind == kind {
					continue
				}
				if _, ok := ch.Attrs["href"]; ok {
					ch.Attrs["href"] = ir.EStr("/safe", 64, sp)
				}
				if _, ok := ch.Attrs["action"]; ok {
					ch.Attrs["action"] = ir.EStr("/safe", 64, sp)
				}
			}
			if _, err := CompileWebUI(badProg, CompileOptions{AllowInteractive: true}); err == nil || !strings.Contains(err.Error(), string(ir.ErrAuth)) {
				t.Fatalf("expected CompileWebUI ErrAuth for dynamic unsafe URL on %s, got %v", kind, err)
			}
		})
	}

	// (C) SwiftUI shared-subset lossless ConstFloat64 + exceptional literal emission.
	swiftProg := buildSharedSwiftUIProgram()
	swiftProg.Profile.AllowFloat64 = true
	swiftProg.Profile.Float64 = allowFloatPol
	swiftProg.UIs[0].Components[0].Derived = append(swiftProg.UIs[0].Components[0].Derived,
		ir.DerivedStateSpec{Name: "f_pi", ResultType: tFloat, Expr: fconst(3.141592653589793), Span: sp},
		ir.DerivedStateSpec{Name: "f_neg", ResultType: tFloat, Expr: fconst(-0.30000000000000004), Span: sp},
		ir.DerivedStateSpec{Name: "f_negzero", ResultType: tFloat, Expr: fconst(math.Copysign(0, -1)), Span: sp},
		ir.DerivedStateSpec{Name: "f_posinf", ResultType: tFloat, Expr: fconst(math.Inf(1)), Span: sp},
		ir.DerivedStateSpec{Name: "f_neginf", ResultType: tFloat, Expr: fconst(math.Inf(-1)), Span: sp},
		ir.DerivedStateSpec{Name: "f_nan", ResultType: tFloat, Expr: fconst(math.NaN()), Span: sp},
	)
	swiftOut, err := CompileSwiftUI(swiftProg, SwiftUIOptions{UIName: "job_summary", Namespace: "FloatTest"})
	if err != nil {
		t.Fatalf("CompileSwiftUI(float64 precision): %v", err)
	}
	swiftSrc := string(swiftOut.Swift)
	if strings.Contains(swiftSrc, "+Inf") || strings.Contains(swiftSrc, "-Inf") {
		t.Fatalf("SwiftUI codegen emitted invalid +Inf/-Inf literal:\n%s", swiftSrc)
	}
	for _, want := range []string{
		"3.141592653589793",
		"(-0.30000000000000004)",
		"(-0.0)",
		"Double.infinity",
		"(-Double.infinity)",
		"Double.nan",
	} {
		if !strings.Contains(swiftSrc, want) {
			t.Fatalf("SwiftUI codegen missing lossless float literal %q:\n%s", want, swiftSrc)
		}
	}
}

func TestGen5ScopeAssignOptionCastHandlerParamPosChoiceAndSwiftDerivedParity(t *testing.T) {
	requireGJS(t)
	sp := ir.Span{File: "gen5_parity.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	allowFloatPol := ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
	tFloat := ir.TFloat64(allowFloatPol)
	tOptInt := ir.TOption(ir.TInt64())
	tOptOptInt := ir.TOption(tOptInt)
	tChoice := ir.TChoice("TaskAction",
		ir.VariantDecl{
			Name: "Jump",
			Tag:  1,
			Fields: []ir.FieldDecl{
				{Name: "delta", Type: ir.TInt64(), Span: sp},
				{Name: "label", Type: ir.TUtf8(1, 32), Span: sp},
			},
			Span: sp,
		},
		ir.VariantDecl{Name: "Reset", Tag: 2, Span: sp},
	)
	tState := ir.TRecord("Gen5State",
		ir.FieldDecl{Name: "sel", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "count", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "opt_some", Type: tOptInt, Span: sp},
		ir.FieldDecl{Name: "opt_none", Type: tOptInt, Span: sp},
		ir.FieldDecl{Name: "opt_some_none", Type: tOptOptInt, Span: sp},
		ir.FieldDecl{Name: "action", Type: ir.TNamed("TaskAction"), Span: sp},
	)
	stVar := ir.EVar("state", ir.TNamed("Gen5State"), sp)
	field := func(tgt *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: tgt, Field: name, Type: typ, Span: sp}
	}
	fconst := func(v float64) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: v, Type: tFloat, Span: sp}
	}

	prog := ir.NewProgram("gen5_parity")
	prog.Profile.AllowFloat64 = true
	prog.Profile.Float64 = allowFloatPol
	prog.Types = []ir.TypeDecl{
		{Name: "TaskAction", Body: tChoice, Span: sp},
		{Name: "Gen5State", Body: tState, Span: sp},
	}

	initAction := &ir.Expr{
		Kind:     ir.ExprChoice,
		Type:     ir.TNamed("TaskAction"),
		TypeName: "TaskAction",
		Variant:  "Jump",
		Args:     []*ir.Expr{ir.EInt(17, ir.TInt64(), sp), ir.EStr("ok", 32, sp)},
		Span:     sp,
	}

	rootComp := ir.UIComponentSpec{
		Name:          "Gen5Root",
		StateType:     ir.TNamed("Gen5State"),
		KeyedPatching: true,
		InitExpr: &ir.Expr{
			Kind: ir.ExprRecord,
			Type: ir.TNamed("Gen5State"),
			Fields: []ir.FieldInit{
				{Name: "sel", Value: ir.EInt(0, ir.TInt64(), sp)},
				{Name: "count", Value: ir.EInt(5, ir.TInt64(), sp)},
				{Name: "opt_some", Value: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EInt(42, ir.TInt64(), sp), Type: tOptInt, Span: sp}},
				{Name: "opt_none", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: tOptInt, Span: sp}},
				{Name: "opt_some_none", Value: &ir.Expr{
					Kind:  ir.ExprOptionSome,
					Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: tOptInt, Span: sp},
					Type:  tOptOptInt,
					Span:  sp,
				}},
				{Name: "action", Value: initAction},
			},
			Span: sp,
		},
		Derived: []ir.DerivedStateSpec{
			// 1a. StmtAssign across nested ExprBlock.
			{
				Name:       "assign_nested_block",
				ResultType: ir.TInt64(),
				Expr: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "x", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
						{Kind: ir.StmtExpr, Expr: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtAssign, Name: "x", Value: ir.EInt(2, ir.TInt64(), sp), Span: sp},
							},
							Type: ir.TUnit(),
							Span: sp,
						}, Span: sp},
					},
					Body: ir.EVar("x", ir.TInt64(), sp),
					Type: ir.TInt64(),
					Span: sp,
				},
				Span: sp,
			},
			// 1b. StmtAssign inside StmtMatch arm block + StmtIf branch.
			{
				Name:       "assign_in_stmt_match",
				ResultType: ir.TInt64(),
				Expr: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "x", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
						{
							Kind: ir.StmtMatch,
							Expr: field(stVar, "sel", ir.TInt64()),
							Arms: []ir.MatchArm{
								{
									Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(0, ir.TInt64(), sp), Span: sp},
									Body: &ir.Expr{
										Kind: ir.ExprBlock,
										Stmts: []*ir.Stmt{
											{Kind: ir.StmtIf, Cond: ir.EBool(true, sp), Then: []*ir.Stmt{
												{Kind: ir.StmtLet, Name: "y", Type: ir.TInt64(), Value: ir.EInt(2, ir.TInt64(), sp), Span: sp},
												{Kind: ir.StmtAssign, Name: "x", Value: ir.EVar("y", ir.TInt64(), sp), Span: sp},
											}, Span: sp},
										},
										Type: ir.TUnit(),
										Span: sp,
									},
									Span: sp,
								},
								{
									Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp},
									Body:    &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
									Span:    sp,
								},
							},
							Span: sp,
						},
					},
					Body: ir.EVar("x", ir.TInt64(), sp),
					Type: ir.TInt64(),
					Span: sp,
				},
				Span: sp,
			},
			// 1c. Shadowed inner StmtLet must NOT overwrite outer x.
			{
				Name:       "assign_shadow_preserved",
				ResultType: ir.TInt64(),
				Expr: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "x", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
						{Kind: ir.StmtExpr, Expr: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtLet, Name: "x", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(10, ir.TInt64(), sp), Span: sp},
								{Kind: ir.StmtAssign, Name: "x", Value: ir.EInt(20, ir.TInt64(), sp), Span: sp},
							},
							Type: ir.TUnit(),
							Span: sp,
						}, Span: sp},
					},
					Body: ir.EVar("x", ir.TInt64(), sp),
					Type: ir.TInt64(),
					Span: sp,
				},
				Span: sp,
			},
			// 2. Option values in Derived (Some, None, Some(None)).
			{
				Name:       "d_opt_some",
				ResultType: tOptInt,
				Expr:       field(stVar, "opt_some", tOptInt),
				Span:       sp,
			},
			{
				Name:       "d_opt_none",
				ResultType: tOptInt,
				Expr:       field(stVar, "opt_none", tOptInt),
				Span:       sp,
			},
			{
				Name:       "d_opt_some_none",
				ResultType: tOptOptInt,
				Expr:       field(stVar, "opt_some_none", tOptOptInt),
				Span:       sp,
			},
			// 3. Float64 -> Int64/UInt32 truncating casts + Int64 -> Float64 cast.
			{
				Name:       "cast_pos_f2i",
				ResultType: ir.TInt64(),
				Expr:       &ir.Expr{Kind: ir.ExprCast, Value: fconst(3.9), Type: ir.TInt64(), Span: sp},
				Span:       sp,
			},
			{
				Name:       "cast_neg_f2i",
				ResultType: ir.TInt64(),
				Expr:       &ir.Expr{Kind: ir.ExprCast, Value: fconst(-3.9), Type: ir.TInt64(), Span: sp},
				Span:       sp,
			},
			{
				Name:       "cast_f2u",
				ResultType: ir.TUInt32(),
				Expr:       &ir.Expr{Kind: ir.ExprCast, Value: fconst(3.9), Type: ir.TUInt32(), Span: sp},
				Span:       sp,
			},
			{
				Name:       "cast_i2f",
				ResultType: tFloat,
				Expr:       &ir.Expr{Kind: ir.ExprCast, Value: ir.EInt(42, ir.TInt64(), sp), Type: tFloat, Span: sp},
				Span:       sp,
			},
			// 5. Positional ExprChoice & PatChoice payload discrimination + binding.
			{
				Name:       "pos_choice_delta",
				ResultType: ir.TInt64(),
				Expr: &ir.Expr{
					Kind:   ir.ExprMatch,
					Target: field(stVar, "action", ir.TNamed("TaskAction")),
					Arms: []ir.MatchArm{
						{
							// Non-matching payload must NOT match even though variant name is Jump!
							Pattern: &ir.Pattern{
								Kind: ir.PatChoice,
								Name: "Jump",
								Sub: []*ir.Pattern{
									{Kind: ir.PatWildcard, Span: sp},
									{Kind: ir.PatConst, Const: ir.EStr("wrong", 32, sp), Span: sp},
								},
								Span: sp,
							},
							Body: ir.EInt(-999, ir.TInt64(), sp),
							Span: sp,
						},
						{
							Pattern: &ir.Pattern{
								Kind: ir.PatChoice,
								Name: "Jump",
								Sub: []*ir.Pattern{
									{Kind: ir.PatVar, Name: "d", Span: sp},
									{Kind: ir.PatConst, Const: ir.EStr("ok", 32, sp), Span: sp},
								},
								Span: sp,
							},
							Body: ir.EVar("d", ir.TInt64(), sp),
							Span: sp,
						},
						{
							Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp},
							Body:    ir.EInt(0, ir.TInt64(), sp),
							Span:    sp,
						},
					},
					Type: ir.TInt64(),
					Span: sp,
				},
				Span: sp,
			},
		},
		Handlers: []ir.UIEventHandler{
			// 4. Handler with ParamName == "state" must bind param (NOT outer component state).
			{
				EventName: "replace_state",
				ParamName: "state",
				ParamType: ir.TNamed("Gen5State"),
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name:  "count",
						Value: ir.EBinary(ir.OpAdd, field(stVar, "count", ir.TInt64()), ir.EInt(100, ir.TInt64(), sp), ir.TInt64(), sp),
					}},
					Type: ir.TNamed("Gen5State"),
					Span: sp,
				},
				Span: sp,
			},
		},
		View: &ir.VNodeSpec{
			Kind: ir.VNodeElement,
			Tag:  "main",
			// Also verify ECMAScript Number::toString parity outside [1e-4, 1e6).
			Attrs: map[string]*ir.Expr{
				"data-e-5":  fconst(1e-5),
				"data-e-6":  fconst(1e-6),
				"data-e-7":  fconst(1e-7),
				"data-e6":   fconst(1e6),
				"data-e20":  fconst(1e20),
				"data-e21":  fconst(1e21),
				"data-neg7": fconst(-3.14e-7),
			},
			Children: []*ir.VNodeSpec{{
				Kind: ir.VNodeElement,
				Tag:  "p",
				Children: []*ir.VNodeSpec{{
					Kind: ir.VNodeBoundText,
					Expr: field(stVar, "count", ir.TInt64()),
					Span: sp,
				}},
				Span: sp,
			}},
			Span: sp,
		},
		Span: sp,
	}

	prog.UIs = []ir.UISpec{{
		Name:          "gen5_ui",
		Interactive:   true,
		RootComponent: "Gen5Root",
		Components:    []ir.UIComponentSpec{rootComp},
		EscapeHTML:    true,
		Span:          sp,
	}}

	out, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(gen5): %v", err)
	}
	eng, err := NewEngine(prog, "gen5_ui", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine(gen5): %v", err)
	}
	goVM0, _, err := eng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel(init): %v", err)
	}
	// Verify Go Derived assertions directly.
	wantDerivedInt := map[string]int64{
		"assign_nested_block":     2,
		"assign_in_stmt_match":    2,
		"assign_shadow_preserved": 1,
		"cast_pos_f2i":            3,
		"cast_neg_f2i":            -3,
		"cast_f2u":                3,
		"pos_choice_delta":        17,
	}
	for k, want := range wantDerivedInt {
		if got, ok := goVM0.Derived[k].(int64); !ok || got != want {
			t.Fatalf("Go Derived[%q] = %#v, want %d", k, goVM0.Derived[k], want)
		}
	}
	// Verify unambiguous Option representation & round-trip via ValueFromPlain.
	optJSON, _ := json.Marshal(goVM0.Derived["d_opt_some_none"])
	if string(optJSON) != `{"_opt":"some","value":{"_opt":"none"}}` {
		t.Fatalf("expected unambiguous Some(None) encoding, got %s", optJSON)
	}
	roundTripOpt := ValueFromPlain(goVM0.State["opt_some_none"])
	if roundTripOpt.Kind != ValOption || roundTripOpt.Tag != "some" || roundTripOpt.Inner == nil || roundTripOpt.Inner.Kind != ValOption || roundTripOpt.Inner.Tag != "none" {
		t.Fatalf("ValueFromPlain failed to round-trip Some(None): %#v", roundTripOpt)
	}
	// Verify ECMAScript float stringification outside [1e-4, 1e6) in Go SSR.
	wantFloatAttrs := map[string]string{
		"data-e-5":  "0.00001",
		"data-e-6":  "0.000001",
		"data-e-7":  "1e-7",
		"data-e6":   "1000000",
		"data-e20":  "100000000000000000000",
		"data-e21":  "1e+21",
		"data-neg7": "-3.14e-7",
	}
	for k, want := range wantFloatAttrs {
		if got := goVM0.Root.Attrs[k]; got != want {
			t.Fatalf("Go SSR attr %q = %q, want %q", k, got, want)
		}
	}

	// Dispatch handler with ParamName == "state" carrying count=55 -> must become 155!
	paramState := eng.State()
	paramState.Record["count"] = VInt(55)
	if err := eng.Dispatch("replace_state", paramState); err != nil {
		t.Fatalf("Go Dispatch(replace_state): %v", err)
	}
	goVM1, _, err := eng.RenderViewModel()
	if err != nil {
		t.Fatalf("Go RenderViewModel(after replace_state): %v", err)
	}
	if got := goVM1.State["count"]; got != int64(155) {
		t.Fatalf("Go replace_state(ParamName==state) count = %#v, want 155", got)
	}

	harness := `
import * as mod from './app.mjs';
const app = mod.createApp();
const vm0 = app.getViewModel();
const nextState = Object.assign({}, vm0.state, { count: 55 });
app.dispatch('replace_state', nextState);
const vm1 = app.getViewModel();
print(JSON.stringify([vm0, vm1]));
`
	raw := runGJSScript(t, out.ClientJS, harness)
	var jsVMs [2]ViewModel
	if err := json.Unmarshal(raw, &jsVMs); err != nil {
		t.Fatalf("unmarshal gen5 gjs output: %v\nraw:\n%s", err, string(raw))
	}
	assertViewModelParity(t, "gen5_00_init", goVM0, &jsVMs[0])
	assertViewModelParity(t, "gen5_01_replace_state_param", goVM1, &jsVMs[1])

	// Negative test 1: StmtIf inner StmtLet must NOT leak outside StmtIf in Go Evaluator.
	ev := NewEvaluator(prog)
	leakExpr := &ir.Expr{
		Kind: ir.ExprBlock,
		Stmts: []*ir.Stmt{{
			Kind: ir.StmtIf,
			Cond: ir.EBool(true, sp),
			Then: []*ir.Stmt{{Kind: ir.StmtLet, Name: "leaked", Type: ir.TInt64(), Value: ir.EInt(9, ir.TInt64(), sp), Span: sp}},
			Span: sp,
		}},
		Body: ir.EVar("leaked", ir.TInt64(), sp),
		Type: ir.TInt64(),
		Span: sp,
	}
	if _, err := ev.Eval(leakExpr, map[string]Value{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrScope)) {
		t.Fatalf("expected ErrScope when referencing StmtIf-local variable outside StmtIf, got %v", err)
	}

	// Negative test 2: Float64 -> Int*/UInt* out-of-range & non-finite casts fail closed in BOTH Go & GJS.
	badCasts := []struct {
		name string
		val  float64
		typ  *ir.Type
	}{
		{"neg_to_uint32", -1.5, ir.TUInt32()},
		{"overflow_int8", 300.0, ir.TInt8()},
		{"nan_to_int64", math.NaN(), ir.TInt64()},
		{"inf_to_int64", math.Inf(1), ir.TInt64()},
	}
	for _, tc := range badCasts {
		t.Run("bad_cast_"+tc.name, func(t *testing.T) {
			castExpr := &ir.Expr{Kind: ir.ExprCast, Value: fconst(tc.val), Type: tc.typ, Span: sp}
			if _, err := ev.Eval(castExpr, map[string]Value{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrBound)) {
				t.Fatalf("Go evalCast(%s) expected ErrBound, got %v", tc.name, err)
			}
			badCastJS, err := emitJSExpr(castExpr, prog)
			if err != nil {
				t.Fatalf("emitJSExpr(%s): %v", tc.name, err)
			}
			probeJS := []byte(jsRuntimePrelude + "\nexport function run() { return " + badCastJS + "; }\n")
			probeHarness := `
import * as m from './app.mjs';
let ok = false;
try { m.run(); } catch (e) { ok = !!(e && e.code === 'BOUNDARY'); }
if (!ok) throw new Error('expected BOUNDARY error for bad cast');
print('ok');
`
			runGJSScript(t, probeJS, probeHarness)
		})
	}

	// Negative test 3: Unresolvable positional ExprChoice & PatChoice fail closed with ErrTarget in Go & JS.
	badChoice := &ir.Expr{
		Kind:     ir.ExprChoice,
		TypeName: "UnknownChoice",
		Variant:  "Missing",
		Args:     []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)},
		Span:     sp,
	}
	if _, err := ev.Eval(badChoice, map[string]Value{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("Go ExprChoice(unresolved positional) expected ErrTarget, got %v", err)
	}
	if _, err := emitJSExpr(badChoice, prog); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("JS ExprChoice(unresolved positional) expected ErrTarget, got %v", err)
	}
	badPatMatch := &ir.Expr{
		Kind:   ir.ExprMatch,
		Target: ir.EInt(1, ir.TInt64(), sp),
		Arms: []ir.MatchArm{{
			Pattern: &ir.Pattern{
				Kind: ir.PatChoice,
				Name: "MissingVariant",
				Sub:  []*ir.Pattern{{Kind: ir.PatWildcard, Span: sp}},
				Span: sp,
			},
			Body: ir.EInt(1, ir.TInt64(), sp),
			Span: sp,
		}},
		Span: sp,
	}
	if _, err := ev.Eval(badPatMatch, map[string]Value{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("Go PatChoice(unresolved positional) expected ErrTarget, got %v", err)
	}
	if _, err := emitJSExpr(badPatMatch, prog); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("JS PatChoice(unresolved positional) expected ErrTarget, got %v", err)
	}

	// Negative test 4: Disallowed VNodeKeyedEach container tag returns ErrAuth in Engine (matching ssr.go:529).
	badEachProg := ir.NewProgram("bad_each_tag")
	badEachProg.Types = []ir.TypeDecl{{Name: "S", Body: ir.TRecord("S", ir.FieldDecl{Name: "xs", Type: ir.TSeq(ir.TUtf8(1, 8), 0, 4), Span: sp}), Span: sp}}
	badEachProg.UIs = []ir.UISpec{{
		Name:          "u",
		RootComponent: "R",
		Components: []ir.UIComponentSpec{{
			Name:      "R",
			StateType: ir.TNamed("S"),
			InitExpr:  &ir.Expr{Kind: ir.ExprRecord, Type: ir.TNamed("S"), Fields: []ir.FieldInit{{Name: "xs", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: ir.TSeq(ir.TUtf8(1, 8), 0, 4), Span: sp}}}, Span: sp},
			View: &ir.VNodeSpec{
				Kind:      ir.VNodeKeyedEach,
				Tag:       "script",
				ItemsExpr: field(ir.EVar("state", ir.TNamed("S"), sp), "xs", ir.TSeq(ir.TUtf8(1, 8), 0, 4)),
				ItemVar:   "x",
				KeyExpr:   ir.EVar("x", ir.TUtf8(1, 8), sp),
				Children:  []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "x", Span: sp}},
				Span:      sp,
			},
			Span: sp,
		}},
		Span: sp,
	}}
	badEachEng, err := NewEngine(badEachProg, "u", CompileOptions{})
	if err != nil {
		t.Fatalf("NewEngine(bad_each_tag): %v", err)
	}
	if _, _, err := badEachEng.RenderViewModel(); err == nil || !strings.Contains(err.Error(), string(ir.ErrAuth)) {
		t.Fatalf("expected ErrAuth on disallowed VNodeKeyedEach tag in Engine, got %v", err)
	}

	// Defect 6: SwiftUI snake_case Derived declaration & reference consistency.
	swiftProg := buildSharedSwiftUIProgram()
	// Add a second snake_case derived referencing job_count, plus a VNodeBoundText referencing job_count.
	swiftProg.UIs[0].Components[0].Derived = append(swiftProg.UIs[0].Components[0].Derived, ir.DerivedStateSpec{
		Name:       "has_any_jobs",
		ResultType: ir.TBool(),
		Expr:       ir.EBinary(ir.OpGt, ir.EVar("job_count", ir.TUInt64(), sp), ir.EUInt(0, ir.TUInt64(), sp), ir.TBool(), sp),
		Span:       sp,
	})
	swiftProg.UIs[0].Components[0].View.Children = append(swiftProg.UIs[0].Components[0].View.Children, &ir.VNodeSpec{
		Kind: ir.VNodeIf,
		Cond: ir.EVar("has_any_jobs", ir.TBool(), sp),
		Children: []*ir.VNodeSpec{{
			Kind: ir.VNodeBoundText,
			Expr: ir.EVar("job_count", ir.TUInt64(), sp),
			Span: sp,
		}},
		Span: sp,
	})
	// Note: CompileSwiftUI calls ir.Verify which currently omits Derived from verifyVNode; invoke emitSwiftComponent directly as well as verifying CompileSwiftUI on Derived-only references.
	swiftDirectOut := &bytes.Buffer{}
	comp := swiftProg.UIs[0].Components[0]
	if err := emitSwiftComponent(swiftDirectOut, swiftProg.UIs[0], map[string]ir.UIComponentSpec{comp.Name: comp}, comp, "DerivedCheck"); err != nil {
		t.Fatalf("emitSwiftComponent(snake_case derived): %v", err)
	}
	swiftCompSrc := swiftDirectOut.String()
	for _, want := range []string{
		"public var jobCount: UInt64 { UInt64(state.jobs.count) }",
		"public var hasAnyJobs: Bool { (jobCount > 0) }",
		"if hasAnyJobs {",
		"Text(String(describing: jobCount))",
	} {
		if !strings.Contains(swiftCompSrc, want) {
			t.Fatalf("SwiftUI component missing consistent camelCase derived reference %q:\n%s", want, swiftCompSrc)
		}
	}
	if strings.Contains(swiftCompSrc, "job_count") || strings.Contains(swiftCompSrc, "has_any_jobs") {
		t.Fatalf("SwiftUI component leaked unresolved snake_case derived identifier:\n%s", swiftCompSrc)
	}
}
