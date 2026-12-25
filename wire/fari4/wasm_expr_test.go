package fari4_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func runWasmJS(t *testing.T, wasmBytes []byte, driverJS string) string {
	t.Helper()
	gjsPath, gjsErr := exec.LookPath("/usr/bin/gjs")
	if gjsErr != nil {
		gjsPath, gjsErr = exec.LookPath("gjs")
	}
	nodePath, nodeErr := exec.LookPath("node")
	if gjsErr != nil && nodeErr != nil {
		t.Skip("neither gjs nor node found on host")
	}
	dir := t.TempDir()
	wasmPath := filepath.Join(dir, "mod.wasm")
	if err := os.WriteFile(wasmPath, wasmBytes, 0o644); err != nil {
		t.Fatalf("write mod.wasm: %v", err)
	}
	pLit := jsonStringLiteral(wasmPath)
	var cmd *exec.Cmd
	var script string
	if gjsErr == nil {
		drvPath := filepath.Join(dir, "driver.mjs")
		script = `const GLib = imports.gi.GLib;
const [ok, bytes] = GLib.file_get_contents(` + pLit + `);
if (!ok) throw new Error("failed to read wasm file");
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		if err := os.WriteFile(drvPath, []byte(script), 0o644); err != nil {
			t.Fatalf("write driver.mjs: %v", err)
		}
		cmd = exec.Command(gjsPath, "-m", drvPath)
	} else {
		drvPath := filepath.Join(dir, "driver.mjs")
		script = `import fs from 'node:fs';
const print = (...a) => console.log(...a);
const bytes = fs.readFileSync(` + pLit + `);
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		if err := os.WriteFile(drvPath, []byte(script), 0o644); err != nil {
			t.Fatalf("write driver.mjs: %v", err)
		}
		cmd = exec.Command(nodePath, drvPath)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wasm runner failed (%v):\n%s\n--- driver ---\n%s", err, string(out), script)
	}
	return strings.TrimSpace(string(out))
}

func jsonStringLiteral(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func refLegacyTableWasm(name string, arities []int, ordinals []int32) []byte {
	uvar := func(b []byte, n int) []byte { return binary.AppendUvarint(b, uint64(n)) }
	sec := func(b []byte, id byte, payload []byte) []byte {
		b = append(b, id)
		b = uvar(b, len(payload))
		return append(b, payload...)
	}
	iconst := func(b []byte, n int) []byte {
		b = append(b, 0x41)
		for n >= 64 {
			b = append(b, byte(n&127)|128)
			n >>= 7
		}
		return append(b, byte(n))
	}
	types := uvar(nil, 1)
	types = append(types, 0x60, byte(len(arities)))
	for range arities {
		types = append(types, 0x7f)
	}
	types = append(types, 1, 0x7f)
	functions := uvar(uvar(nil, 1), 0)
	expName := "fari_" + name
	exports := uvar(nil, 1)
	exports = uvar(exports, len(expName))
	exports = append(exports, expName...)
	exports = append(exports, 0, 0)
	body := []byte{0}
	for j, sz := range arities {
		body = append(body, 0x20, byte(j))
		body = iconst(body, sz)
		body = append(body, 0x4f, 0x04, 0x40, 0x41, 0x7f, 0x0f, 0x0b)
	}
	body = iconst(body, 0)
	for j, sz := range arities {
		body = iconst(body, sz)
		body = append(body, 0x6c, 0x20, byte(j), 0x6a)
	}
	body = iconst(body, 4)
	body = append(body, 0x6c, 0x28, 2, 0, 0x0b)
	code := uvar(nil, 1)
	code = uvar(code, len(body))
	code = append(code, body...)
	var rows []byte
	for _, o := range ordinals {
		rows = binary.LittleEndian.AppendUint32(rows, uint32(o))
	}
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = sec(out, 1, types)
	out = sec(out, 3, functions)
	pages := (len(rows) + 65535) / 65536
	mem := uvar(uvar([]byte{1, 1}, pages), pages)
	out = sec(out, 5, mem)
	out = sec(out, 7, exports)
	out = sec(out, 10, code)
	data := uvar([]byte{1, 0, 0x41, 0, 0x0b}, len(rows))
	data = append(data, rows...)
	return sec(out, 11, data)
}

func TestCompileWasmSignalByteIdenticalAndGJS(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari4", "signal.fari"))
	if err != nil {
		t.Fatalf("read signal.fari: %v", err)
	}
	got, err := fari4.CompileWasm(src)
	if err != nil {
		t.Fatalf("CompileWasm(signal.fari) failed: %v", err)
	}
	// Quiet=0, Heard=1, Answered=2; row-major (s, reply):
	// (0,false)->0, (0,true)->1, (1,false)->1, (1,true)->2, (2,false)->2, (2,true)->2
	wantExact := refLegacyTableWasm("advance", []int{3, 2}, []int32{0, 1, 1, 2, 2, 2})
	if !bytes.Equal(got, wantExact) {
		t.Fatalf("signal.fari Wasm bytes drifted:\n got=%x\nwant=%x", got, wantExact)
	}
	again, err := fari4.CompileWasm(src)
	if err != nil || !bytes.Equal(got, again) {
		t.Fatalf("CompileWasm(signal.fari) not deterministic")
	}

	// Differentially verify against fari4.PlayWithArgs + out-of-domain sentinels.
	prof := spec.DefaultProfile()
	sigID := spec.NominalID{Name: "Signal"}
	sigNames := []string{"Quiet", "Heard", "Answered"}
	var jsLines []string
	for s := 0; s < 3; s++ {
		for r := 0; r < 2; r++ {
			res, err := fari4.PlayWithArgs(src, "advance", []interp.Value{
				interp.CtorVal(sigID, sigNames[s], uint32(s)),
				interp.BoolVal(r == 1),
			}, prof)
			if err != nil {
				t.Fatalf("PlayWithArgs(advance, %d, %d): %v", s, r, err)
			}
			jsLines = append(jsLines, fmt.Sprintf(
				`if (E.fari_advance(%d, %d) !== %d) throw new Error("advance(%d,%d) mismatch");`,
				s, r, res.Value.Tag, s, r,
			))
		}
	}
	jsLines = append(jsLines, `
if (E.fari_advance(-1, 0) !== -1) throw new Error("oob -1");
if (E.fari_advance(3, 0) !== -1) throw new Error("oob 3");
if (E.fari_advance(0, 2) !== -1) throw new Error("oob reply 2");
print("ok");
`)
	if out := runWasmJS(t, got, strings.Join(jsLines, "\n")); out != "ok" {
		t.Fatalf("signal.fari runner = %q, want ok", out)
	}

	wit, err := fari4.CompileWIT(src)
	if err != nil {
		t.Fatalf("CompileWIT(signal.fari) failed: %v", err)
	}
	witStr := string(wit)
	for _, want := range []string{"enum signal {", "quiet,", "heard,", "answered,", "advance: func(s: signal, reply: bool) -> signal;"} {
		if !strings.Contains(witStr, want) {
			t.Fatalf("signal.fari WIT missing %q:\n%s", want, witStr)
		}
	}
}

func TestCompileWasmLargeRangeAndExprDifferentialWithGJS(t *testing.T) {
	const src = `fari 4
choice Band
    Low
    Mid
    High
end

record Pair
    x : Range<0, 1000000>
    y : Range<0, 2000000>
end

refrain clamp_delta(x: Range<0, 1000000>, y: Range<0, 1000000>) -> Range<0, 1000000> ! {}
    if x >= y
        return x - y
    else
        return y - x
    end
end

export decision classify(n: Range<0, 1000000>) -> Band ! {}
    return match n
        0..99       -> Low
        100..99999  -> Mid
        _           -> High
    end
end

export decision weighted_score(a: Range<0, 1000000>, b: Range<0, 1000000>, flag: Bool) -> UInt ! {}
    d = clamp_delta(a, b)
    p = Pair { x: d, y: a + b }
    if flag and d > 0
        return p.x * 2 + p.y
    else
        return p.y / 2 + p.x mod 5
    end
end

export decision fin_step(i: Fin<16>) -> Range<0, 16> ! {}
    return i + 1
end

export decision opt_or(o: Option<Range<0, 1000000>>, fallback: Range<0, 1000000>) -> UInt ! {}
    return match o
        None    -> fallback
        Some(v) -> v + 1
    end
end

export decision use_opt(flag: Bool, v: Range<0, 1000000>) -> UInt ! {}
    if flag
        return opt_or(Some(v), 99)
    else
        return opt_or(None, 99)
    end
end
`
	srcBytes := []byte(src)
	wasmBytes, err := fari4.CompileWasm(srcBytes)
	if err != nil {
		t.Fatalf("CompileWasm(expr) failed: %v", err)
	}
	again, err := fari4.CompileWasm(srcBytes)
	if err != nil || !bytes.Equal(wasmBytes, again) {
		t.Fatalf("CompileWasm(expr) not deterministic")
	}

	prof := spec.DefaultProfile()
	var jsLines []string
	for _, tc := range []struct {
		a, b uint64
		flag bool
	}{
		{10, 4, true},
		{4, 10, true},
		{7, 7, true},
		{15, 3, false},
		{0, 0, false},
		{1000000, 500000, true},
	} {
		res, err := fari4.PlayWithArgs(srcBytes, "weighted_score", []interp.Value{
			interp.UintVal(tc.a), interp.UintVal(tc.b), interp.BoolVal(tc.flag),
		}, prof)
		if err != nil {
			t.Fatalf("PlayWithArgs(weighted_score): %v", err)
		}
		f := 0
		if tc.flag {
			f = 1
		}
		jsLines = append(jsLines,
			fmt.Sprintf(`if (E.weighted_score(%dn, %dn, %d) !== %dn) throw new Error("weighted_score mismatch");`, tc.a, tc.b, f, res.Value.Uint),
			fmt.Sprintf(`if (E.fari_weighted_score(%dn, %dn, %d) !== %dn) throw new Error("alias mismatch");`, tc.a, tc.b, f, res.Value.Uint),
		)
	}

	for _, n := range []uint64{0, 99, 100, 50000, 99999, 100000, 1000000} {
		res, err := fari4.PlayWithArgs(srcBytes, "classify", []interp.Value{interp.UintVal(n)}, prof)
		if err != nil {
			t.Fatalf("PlayWithArgs(classify, %d): %v", n, err)
		}
		jsLines = append(jsLines,
			fmt.Sprintf(`if (E.classify(%dn) !== %d) throw new Error("classify(%d) mismatch");`, n, res.Value.Tag, n),
		)
	}

	for _, i := range []uint64{0, 7, 15} {
		res, err := fari4.PlayWithArgs(srcBytes, "fin_step", []interp.Value{interp.UintVal(i)}, prof)
		if err != nil {
			t.Fatalf("PlayWithArgs(fin_step, %d): %v", i, err)
		}
		jsLines = append(jsLines,
			fmt.Sprintf(`if (E.fin_step(%dn) !== %dn) throw new Error("fin_step(%d) mismatch");`, i, res.Value.Uint, i),
		)
	}

	jsLines = append(jsLines, `
if (E.use_opt(1, 41n) !== 42n) throw new Error("use_opt true failed");
if (E.use_opt(0, 41n) !== 99n) throw new Error("use_opt false failed");
// Unchecked host call bypassing static Range<0,1000000> must still trap on uint64 overflow!
let ovf = false;
try { E.fin_step(18446744073709551615n); } catch (e) { ovf = true; }
if (!ovf) throw new Error("expected uint64 overflow trap");
print("ok");
`)
	if got := runWasmJS(t, wasmBytes, strings.Join(jsLines, "\n")); got != "ok" {
		t.Fatalf("gjs expr verification = %q, want ok", got)
	}

	wit, err := fari4.CompileWIT(srcBytes)
	if err != nil {
		t.Fatalf("CompileWIT(expr) failed: %v", err)
	}
	witStr := string(wit)
	for _, want := range []string{
		"enum band {",
		"record pair {",
		"classify: func(n: u64) -> band;",
		"weighted-score: func(a: u64, b: u64, flag: bool) -> u64;",
		"fin-step: func(i: u64) -> u64;",
		"opt-or: func(o: option<u64>, fallback: u64) -> u64;",
	} {
		if !strings.Contains(witStr, want) {
			t.Fatalf("WIT missing %q:\n%s", want, witStr)
		}
	}
}

func TestCompileWasmAndWITFailClosed(t *testing.T) {
	if _, err := fari4.CompileWasm([]byte("not fari 4")); err == nil {
		t.Fatal("expected CompileWasm error on non-fari4 source")
	}
	if _, err := fari4.CompileWIT([]byte("not fari 4")); err == nil {
		t.Fatal("expected CompileWIT error on non-fari4 source")
	}
	noExports := `fari 4
refrain helper(x: Range<0, 10>) -> UInt ! {}
    return x + 1
end
`
	if _, err := fari4.CompileWasm([]byte(noExports)); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
		t.Fatalf("expected F4-TARGET when no exports exist, got %v", err)
	}
	if _, err := fari4.CompileWIT([]byte(noExports)); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
		t.Fatalf("expected F4-TARGET from CompileWIT when no exports exist, got %v", err)
	}
}
