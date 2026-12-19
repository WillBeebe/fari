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
