package codegen

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	goHTMLContractRe = regexp.MustCompile(`FariContractSHA256\s*=\s*"([0-9a-f]{64})"`)
	swiftContractRe  = regexp.MustCompile(`fariContractSHA256[^=]*=\s*"([0-9a-f]{64})"`)
)

func TestPythonSurfaceContractParityAndPyCompile(t *testing.T) {
	fixtures := []string{
		filepath.Join("..", "..", "cmd", "faric", "testdata", "notice.fari"),
		filepath.Join("..", "..", "cmd", "faric", "testdata", "mark.fari"),
		filepath.Join("..", "..", "cmd", "faric", "testdata", "toggle.fari"),
		filepath.Join("..", "surface", "testdata", "selection.fari"),
		filepath.Join("..", "surface", "testdata", "task_steps.fari"),
	}

	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			// Emit Python twice to confirm strict determinism.
			out1, d1 := EmitPythonSurface(src, PythonOptions{Package: "ui.surf", Stubs: true, Async: true})
			if d1 != nil {
				t.Fatalf("EmitPythonSurface(1): %v", d1)
			}
			out2, d2 := EmitPythonSurface(src, PythonOptions{Package: "ui.surf", Stubs: true, Async: true})
			if d2 != nil {
				t.Fatalf("EmitPythonSurface(2): %v", d2)
			}
			if !bytes.Equal(out1.Code, out2.Code) {
				t.Fatalf("EmitPythonSurface is non-deterministic")
			}
			if !bytes.Equal(out1.Stubs, out2.Stubs) {
				t.Fatalf("EmitPythonSurface stubs are non-deterministic")
			}

			// Compare FARI_CONTRACT_SHA256 byte-for-byte with EmitGoHTML and EmitSwiftSurface.
			goSrc, err := EmitGoHTML(src, "surf")
			if err != nil {
				t.Fatalf("EmitGoHTML: %v", err)
			}
			goMatch := goHTMLContractRe.FindSubmatch(goSrc)
			if goMatch == nil {
				t.Fatalf("FariContractSHA256 not found in EmitGoHTML output")
			}
			goDigest := string(goMatch[1])

			swiftSrc, err := EmitSwiftSurface(src, "")
			if err != nil {
				t.Fatalf("EmitSwiftSurface: %v", err)
			}
			swiftMatch := swiftContractRe.FindSubmatch(swiftSrc)
			if swiftMatch == nil {
				t.Fatalf("fariContractSHA256 not found in EmitSwiftSurface output")
			}
			swiftDigest := string(swiftMatch[1])

			if out1.FARIContractSHA256 != goDigest {
				t.Fatalf("FARI_CONTRACT_SHA256 mismatch vs EmitGoHTML: py=%s go=%s", out1.FARIContractSHA256, goDigest)
			}
			if out1.FARIContractSHA256 != swiftDigest {
				t.Fatalf("FARI_CONTRACT_SHA256 mismatch vs EmitSwiftSurface: py=%s swift=%s", out1.FARIContractSHA256, swiftDigest)
			}

			// Real python3 -m py_compile + metadata & strict JSON boundary checks.
			pyTestCompileAndRun(t, out1.Code, out1.Stubs, fmt.Sprintf(`
import fari_mod as m

assert m.FARI_TARGET == "python"
assert m.FARI_CONTRACT_SHA256 == %q
assert m.FARI_PACKAGE == "ui.surf"
assert len(m.SOURCE_SHA256) == 64

# Strict boundary rejections on decode_model
for bad in (
    b'{"a":1,"a":2}',
    b'{"a":NaN}',
    b'{"a":Infinity}',
    b'{"a":"\\ud800"}',
    b'{"a":"bad\\u0000nul"}',
    b'{"a":"bad\\rcr"}',
):
    try:
        m.decode_model(bad)
        raise AssertionError(f"expected error for {bad!r}")
    except m.FariError:
        pass
print("SURF_PARITY_OK")
`, goDigest))
		})
	}
}

func TestPythonSurfaceRenderAndStoresConcurrency(t *testing.T) {
	// Test selection.fari (machine + render + disabled/each/bindings)
	selPath := filepath.Join("..", "surface", "testdata", "selection.fari")
	selSrc, err := os.ReadFile(selPath)
	if err != nil {
		t.Fatalf("read selection.fari: %v", err)
	}
	out, d := EmitPythonSurface(selSrc, PythonOptions{Stubs: true, Async: true})
	if d != nil {
		t.Fatalf("EmitPythonSurface(selection): %v", d)
	}

	// Also test toggle.fari (state machine with toggle transitions)
	togPath := filepath.Join("..", "..", "cmd", "faric", "testdata", "toggle.fari")
	togSrc, err := os.ReadFile(togPath)
	if err != nil {
		t.Fatalf("read toggle.fari: %v", err)
	}
	togOut, td := EmitPythonSurface(togSrc, PythonOptions{Stubs: true, Async: true})
	if td != nil {
		t.Fatalf("EmitPythonSurface(toggle): %v", td)
	}

	// Verify selection.fari render + MachineStore + AsyncMachineStore
	resSel := pyTestCompileAndRun(t, out.Code, out.Stubs, `
import asyncio
import json
import threading
import fari_mod as m

plan = json.loads(m.PLAN_JSON)
assert plan["abi"] in ("fari.html/1", "fari.html/2")

if hasattr(m, "MachineStore"):
    store = m.MachineStore()
    st0 = store.state
    raw_st = m.encode_state(st0)
    assert m.decode_state(raw_st) == st0

    # Verify failed dispatch leaves state intact and records last_error
    empty_frame = m.Frame()
    try:
        store.dispatch(999, empty_frame)
        raise AssertionError("expected FariRuntimeError")
    except m.FariRuntimeError:
        pass
    assert store.state == st0
    assert store.last_error is not None

    # Reset clears last_error
    store.reset()
    assert store.last_error is None

    # AsyncMachineStore checks
    async def test_async() -> None:
        astore = m.AsyncMachineStore()
        assert astore.state == st0
        try:
            await astore.dispatch(999, empty_frame)
            raise AssertionError("expected FariRuntimeError")
        except m.FariRuntimeError:
            pass
        assert astore.state == st0
        assert astore.last_error is not None
        await astore.reset()
        assert astore.last_error is None
        snap_st, snap_err = await astore.snapshot()
        assert snap_st == st0 and snap_err is None

    asyncio.run(test_async())
print("SELECTION_OK")
`)
	if !strings.Contains(resSel, "SELECTION_OK") {
		t.Fatalf("unexpected selection output: %s", resSel)
	}

	// Verify toggle.fari full render, binding dispatch, multithreaded MachineStore, and concurrent AsyncMachineStore!
	resTog := pyTestCompileAndRun(t, togOut.Code, togOut.Stubs, `
import asyncio
import threading
import fari_mod as m

assert hasattr(m, "MachineStore") and hasattr(m, "AsyncMachineStore")

# Inspect initial state and render
st0 = m.initial_state()
raw = m.encode_state(st0)
assert m.decode_state(raw) == st0

# Build a valid model for toggle.fari and render
model = m.decode_model('{"label":"Notifications"}')
frame = m.render(model)
assert len(frame.nodes) > 0
assert len(frame.bindings) == 1
b0 = frame.binding(0)
assert b0 is not None
assert m.decode_intent(m.encode_intent(b0.intent)) == b0.intent

# Blank label rejected at render time
try:
    m.render(m.Control(label="   "))
    raise AssertionError("expected FariRuntimeError for blank accessible label")
except m.FariRuntimeError:
    pass

# Thread-safe MachineStore under concurrent threads (even number of toggles -> returns to initial state!)
store = m.MachineStore()
errors: list[Exception] = []
def worker() -> None:
    try:
        for _ in range(25):
            store.dispatch(0, frame)
    except Exception as exc:
        errors.append(exc)

threads = [threading.Thread(target=worker) for _ in range(4)]
for t in threads:
    t.start()
for t in threads:
    t.join()
assert not errors, f"thread errors: {errors}"
# 4 * 25 = 100 toggles (even) -> deterministic state consistency
assert store.state == st0
assert store.last_error is None

# AsyncMachineStore concurrent coroutines (even number of toggles)
async def run_async() -> None:
    astore = m.AsyncMachineStore()
    async def coro() -> None:
        for _ in range(25):
            await astore.dispatch(0, frame)
    await asyncio.gather(*(coro() for _ in range(4)))
    assert astore.state == st0
    assert astore.last_error is None

asyncio.run(run_async())
print("TOGGLE_OK")
`)
	if !strings.Contains(resTog, "TOGGLE_OK") {
		t.Fatalf("unexpected toggle output: %s", resTog)
	}
}

func TestPythonSurfaceV3ParityAndRuntime(t *testing.T) {
	src := []byte(testSurfaceV3Fixture)

	out1, d1 := EmitPythonSurface(src, PythonOptions{Package: "ui.v3", Stubs: true, Async: true})
	if d1 != nil {
		t.Fatalf("EmitPythonSurface(v3): %v", d1)
	}
	out2, d2 := EmitPythonSurface(src, PythonOptions{Package: "ui.v3", Stubs: true, Async: true})
	if d2 != nil {
		t.Fatalf("EmitPythonSurface(v3 repeat): %v", d2)
	}
	if !bytes.Equal(out1.Code, out2.Code) || !bytes.Equal(out1.Stubs, out2.Stubs) {
		t.Fatal("Python v3 output non-deterministic")
	}

	goSrc, err := EmitGoHTML(src, "surf")
	if err != nil {
		t.Fatalf("EmitGoHTML(v3): %v", err)
	}
	goMatch := goHTMLContractRe.FindSubmatch(goSrc)
	if goMatch == nil || out1.FARIContractSHA256 != string(goMatch[1]) {
		t.Fatalf("Python v3 FARI_CONTRACT_SHA256 mismatch vs Go HTML")
	}

	res := pyTestCompileAndRun(t, out1.Code, out1.Stubs, `
import json
import fari_mod as m

assert m.FARI_ABI == "fari.html/3"
assert m.FARI_PROFILE == "surface-v3"

model = m.decode_model(json.dumps({
    "query": "hello",
    "brightness": 120,
    "from_date": "2026-01-01",
    "machine": "m1",
    "machines": [{"value": "m1", "label": "Machine 1", "disabled": False}],
    "status": "Active",
    "include_children": True,
    "goal_open": True,
    "modal_open": True,
    "is_current": True,
    "disabled_input": False,
    "long_prompt": "A" * 4096,
    "code_snip": "code()",
    "status_msg": "Ready",
    "sort_dir": "Ascending",
    "route_params": {"swarm": "sw-1"},
    "rows": [{"id": "shared", "title": "Row 1"}],
    "pills": [{"id": "shared", "label": "Pill 1"}],
    "svg_d": "M0 0 L10 10",
}))
raw_bytes = m.encode_model(model)
assert m.decode_model(raw_bytes) == model

frame = m.render(model)
kinds = set()
def walk(ns):
    for n in ns:
        kinds.add(str(n.kind))
        walk(n.children)
walk(frame.nodes)
for k in (
    "landmark", "heading", "status", "form", "label", "input", "select",
    "checkbox", "disclosure", "pre", "code", "button", "slot", "table",
    "thead", "tbody", "tr", "th", "td", "link", "svg", "svg_g",
    "svg_rect", "svg_circle", "svg_line", "svg_path", "svg_text", "dialog",
):
    assert k in kinds, f"missing kind {k}"

b_keys = [b.key for b in frame.bindings]
assert "0:shared" in b_keys and "1:shared" in b_keys, f"missing loop keys: {b_keys}"

search_b = next(b for b in frame.bindings if b.event == "input" and b.intent.tag == "SearchInput")
assert search_b.value_field == "q"
resolved_q = m.resolve_binding(search_b, "new query")
assert resolved_q.q == "new query"
assert m.resolve_binding(search_b) == search_b.intent
try:
    m.resolve_binding(search_b, None)
    raise AssertionError("expected FariError when explicit None passed to resolve_binding")
except m.FariError:
    pass

# Nullary enum literal intent args and select(value=EnumLit) must render and resolve cleanly.
fixed_sel_b = next(b for b in frame.bindings if b.event == "change" and b.value_field == "st" and b.intent.st is m.StatusEnum.All)
btn_all_b = next(b for b in frame.bindings if b.event == "activate" and b.intent.tag == "PickStatus" and b.intent.st is m.StatusEnum.All)
assert btn_all_b.intent == m.Intent_PickStatus(st=m.StatusEnum.All)
assert m.resolve_binding(fixed_sel_b) == fixed_sel_b.intent
assert m.resolve_binding(fixed_sel_b, m.StatusEnum.Active).st is m.StatusEnum.Active
assert m.resolve_binding(fixed_sel_b, "Completed").st is m.StatusEnum.Completed
for bad_st in ("Bogus", None):
    try:
        m.resolve_binding(fixed_sel_b, bad_st)
        raise AssertionError(f"expected FariError for status {bad_st!r}")
    except m.FariError:
        pass

# Sanitized keyword field name ('from' -> 'from_') must keep JSON valueField and work in resolve_binding.
date_b = next(b for b in frame.bindings if b.event == "change" and b.value_field == "from")
assert date_b.to_json_obj()["valueField"] == "from"
assert m.resolve_binding(date_b, "2026-03-01").from_ == "2026-03-01"
try:
    m.resolve_binding(date_b, None)
    raise AssertionError("expected FariError for date None")
except m.FariError:
    pass

# Node.to_json_obj() and Frame.to_json_obj() must preserve all v3 fields and serialize to JSON.
frame_json_obj = frame.to_json_obj()
frame_json_roundtrip = json.loads(json.dumps(frame_json_obj))
flat_nodes = []
def collect_json_nodes(ns):
    for nj in ns:
        flat_nodes.append(nj)
        collect_json_nodes(nj["children"])
collect_json_nodes(frame_json_roundtrip["nodes"])

search_nj = next(n for n in flat_nodes if n["kind"] == "input" and n["input_kind"] == "search")
assert "input" in search_nj["event_slots"] and "submit" in search_nj["event_slots"]
fixed_sel_nj = next(n for n in flat_nodes if n["kind"] == "select" and n["label"] == "Fixed")
assert fixed_sel_nj["value"] == "All"
assert [o["value"] for o in fixed_sel_nj["options"]] == ["All", "Active", "Completed"]
link_nj = next(n for n in flat_nodes if n["kind"] == "link" and n["route"] == "archive")
assert link_nj["params"] == {"swarm": "sw-1"}
assert link_nj["current"] is True and link_nj["external"] is False
dlg_nj = next(n for n in flat_nodes if n["kind"] == "dialog")
assert dlg_nj["open"] is True and dlg_nj["modal"] is True
main_nj = next(n for n in flat_nodes if n["kind"] == "landmark")
assert main_nj["role"] == "main"
h1_nj = next(n for n in flat_nodes if n["kind"] == "heading")
assert h1_nj["level"] == 1
slot_nj = next(n for n in flat_nodes if n["kind"] == "slot" and n["slot_name"] == "model_badge")
assert slot_nj["slot_param"] == "argon"
svg_nj = next(n for n in flat_nodes if n["kind"] == "svg")
assert svg_nj["view_box"] == "0 0 120 40" and svg_nj["hidden"] is True
path_nj = next(n for n in flat_nodes if n["kind"] == "svg_path")
assert path_nj["d"] == "M0 0 L10 10"
exp_btn_nj = next(n for n in flat_nodes if n["kind"] == "button" and n["label"] == "Expand")
assert exp_btn_nj["expanded"] is True
disc_nj = next(n for n in flat_nodes if n["kind"] == "disclosure")
assert disc_nj["summary"] == "GoalSpec" and disc_nj["open"] is True
chk_nj = next(n for n in flat_nodes if n["kind"] == "checkbox")
assert chk_nj["checked"] is True
lbl_nj = next(n for n in flat_nodes if n["kind"] == "label")
assert lbl_nj["for_key"] == "q"
th_nj = next(n for n in flat_nodes if n["kind"] == "th" and n["sort"] is not None)
assert th_nj["scope"] == "col" and th_nj["sort"] == "ascending"

range_b = next(b for b in frame.bindings if b.event == "input" and b.intent.tag == "PickBrightness")
assert m.resolve_binding(range_b, 150).val == 150

for bad_val in (999, True):
    try:
        m.resolve_binding(range_b, bad_val)
        raise AssertionError(f"expected validation error for {bad_val!r}")
    except m.FariError:
        pass

store = m.MachineStore()
sub_b = next(b for b in frame.bindings if b.event == "submit")
store.send(m.resolve_binding(sub_b))
assert store.state.tag == "Open"
dis_b = next(b for b in frame.bindings if b.event == "dismiss")
store.send(m.resolve_binding(dis_b))
assert store.state.tag == "Closed"

print("PY_V3_OK")
`)
	if !strings.Contains(res, "PY_V3_OK") {
		t.Fatalf("unexpected Python v3 test output: %s", res)
	}
}
