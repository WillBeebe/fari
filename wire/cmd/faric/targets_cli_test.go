package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/compiler"
)

func runWasmWithGJSOrNode(t *testing.T, dir, wasmFile, driverJS string) string {
	t.Helper()
	pLit, _ := json.Marshal(wasmFile)
	if gjs, err := exec.LookPath("gjs"); err == nil {
		script := `const GLib = imports.gi.GLib;
const [ok, bytes] = GLib.file_get_contents(` + string(pLit) + `);
if (!ok) throw new Error('failed to read wasm');
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		drv := filepath.Join(dir, "driver.mjs")
		if err := os.WriteFile(drv, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(checkedProcess(t, dir, gjs, "-m", drv)))
	}
	if node, err := exec.LookPath("node"); err == nil {
		script := `import fs from 'node:fs';
const print = (...a) => console.log(...a);
const bytes = fs.readFileSync(` + string(pLit) + `);
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		drv := filepath.Join(dir, "driver.mjs")
		if err := os.WriteFile(drv, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(checkedProcess(t, dir, node, drv)))
	}
	t.Skip("requires gjs or node")
	return ""
}

func TestCLIC99CompileAndRun(t *testing.T) {
	dir := t.TempDir()
	src := "../../../examples/fari4/signal.fari"

	cPath := filepath.Join(dir, "signal.c")
	hPath := filepath.Join(dir, "signal.h")
	if err := command([]string{"c", "-prefix", "sig_", "-h", hPath, "-o", cPath, src}); err != nil {
		t.Fatalf("faric c failed: %v", err)
	}
	if _, err := os.Stat(cPath); err != nil {
		t.Fatalf("missing signal.c: %v", err)
	}
	if _, err := os.Stat(hPath); err != nil {
		t.Fatalf("missing signal.h: %v", err)
	}

	// Without -h, only the standalone .c file is emitted.
	standaloneC := filepath.Join(dir, "standalone.c")
	if err := command([]string{"c", "-o", standaloneC, src}); err != nil {
		t.Fatalf("faric c standalone failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "standalone.h")); !os.IsNotExist(err) {
		t.Fatalf("expected no sibling .h without -h, got err=%v", err)
	}

	// Flag validation rejections.
	if err := command([]string{"c", "-h", filepath.Join(dir, "bad.txt"), src}); err == nil {
		t.Fatal("expected error for non-.h -h path")
	}
	if err := command([]string{"c", "-o", filepath.Join(dir, "bad.txt"), src}); err == nil {
		t.Fatal("expected error for non-.c -o path")
	}
	if err := command([]string{"c", "-prefix", "", src}); err == nil {
		t.Fatal("expected error for empty -prefix")
	}

	gcc := requireTool(t, "gcc")
	hostC := filepath.Join(dir, "host.c")
	hostSrc := `#include "signal.h"
#include <stdio.h>
int main(void) {
    sig_Signal out = sig_Signal_INVALID;
    if (sig_advance(sig_Signal_Quiet, true, &out) != SIG_OK || out != sig_Signal_Heard) return 2;
    if (sig_advance(sig_Signal_Heard, false, &out) != SIG_OK || out != sig_Signal_Heard) return 3;
    if (sig_advance(sig_Signal_Heard, true, &out) != SIG_OK || out != sig_Signal_Answered) return 4;
    if (sig_advance(sig_Signal_INVALID, false, &out) != SIG_ERR_INVALID_ARG) return 5;
    printf("ok\n");
    return 0;
}
`
	if err := os.WriteFile(hostC, []byte(hostSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "host")
	checkedProcess(t, dir, gcc, "-std=c99", "-Wall", "-Wextra", "-Werror", "-pedantic", "-O2", hostC, cPath, "-o", bin)
	if got := strings.TrimSpace(string(checkedProcess(t, dir, bin))); got != "ok" {
		t.Fatalf("unexpected C99 output: %q", got)
	}
}

func TestCLIWasmWithWIT(t *testing.T) {
	dir := t.TempDir()
	src := "../../../examples/fari4/signal.fari"

	wasmPath := filepath.Join(dir, "signal.wasm")
	if err := command([]string{"wasm", "-wit", "-o", wasmPath, src}); err != nil {
		t.Fatalf("faric wasm -wit failed: %v", err)
	}
	witBytes, err := os.ReadFile(filepath.Join(dir, "signal.wit"))
	if err != nil || !bytes.Contains(witBytes, []byte("advance")) {
		t.Fatalf("unexpected sibling signal.wit: err=%v body=%q", err, witBytes)
	}

	customWasm := filepath.Join(dir, "custom.wasm")
	customWit := filepath.Join(dir, "iface.wit")
	if err := command([]string{"wasm", "-wit", customWit, "-o", customWasm, src}); err != nil {
		t.Fatalf("faric wasm -wit custom.wit failed: %v", err)
	}
	gotCustomWit, err := os.ReadFile(customWit)
	if err != nil || !bytes.Equal(gotCustomWit, witBytes) {
		t.Fatalf("custom.wit mismatch: err=%v", err)
	}

	orderWasm := filepath.Join(dir, "order.wasm")
	if err := command([]string{"wasm", "-o", orderWasm, "-wit", src}); err != nil {
		t.Fatalf("faric wasm -o -wit failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "order.wit")); err != nil {
		t.Fatalf("missing order.wit: %v", err)
	}

	if err := command([]string{"wasm", "-wit", src}); err == nil {
		t.Fatal("expected error for faric wasm -wit without -o or explicit path")
	}

	got := runWasmWithGJSOrNode(t, dir, wasmPath, `
if (WebAssembly.Module.imports(mod).length !== 0) throw new Error('unexpected imports');
const f = E.fari_advance;
print([f(0,0), f(0,1), f(1,0), f(1,1), f(2,0), f(2,1), f(-1,0), f(0,2)].join(','));
`)
	if got != "0,1,1,2,2,2,-1,-1" {
		t.Fatalf("wasm output = %q", got)
	}
}

func TestCLIAppProfileCAndWasm(t *testing.T) {
	dir := t.TempDir()
	appPath := filepath.Join(dir, "math_demo.fari")
	appSrc := `fari 5
export application math_demo

export decision add_two(a: Int64, b: Int64) -> Int64
    a + b
end
`
	if err := os.WriteFile(appPath, []byte(appSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	// Profile flag gating.
	if err := command([]string{"app", "-experimental-app", "-profile", "c", "-wit", appPath}); err == nil {
		t.Fatal("expected -profile c -wit to be rejected")
	}
	if err := command([]string{"app", "-experimental-app", "-profile", "wasm", "-prefix", "x", appPath}); err == nil {
		t.Fatal("expected -profile wasm -prefix to be rejected")
	}

	// -profile c -o (writes sibling .h) and -outdir.
	cPath := filepath.Join(dir, "math.c")
	hPath := filepath.Join(dir, "math.h")
	if err := command([]string{"app", "-experimental-app", "-profile", "c", "-prefix", "md_", "-o", cPath, appPath}); err != nil {
		t.Fatalf("faric app -profile c failed: %v", err)
	}
	if _, err := os.Stat(hPath); err != nil {
		t.Fatalf("missing sibling math.h: %v", err)
	}
	cDir := filepath.Join(dir, "cdir")
	if err := command([]string{"app", "-experimental-app", "-profile", "c", "-outdir", cDir, appPath}); err != nil {
		t.Fatalf("faric app -profile c -outdir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cDir, "math_demo.c")); err != nil {
		t.Fatalf("missing cdir/math_demo.c: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cDir, "math_demo.h")); err != nil {
		t.Fatalf("missing cdir/math_demo.h: %v", err)
	}

	gcc := requireTool(t, "gcc")
	hostC := filepath.Join(dir, "app_host.c")
	hostSrc := `#include "math.h"
#include <stdint.h>
#include <stdio.h>
int main(void) {
    int64_t out = 0;
    if (md_add_two(INT64_C(19), INT64_C(23), &out) != MD_OK || out != 42) return 2;
    printf("%lld\n", (long long)out);
    return 0;
}
`
	if err := os.WriteFile(hostC, []byte(hostSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "app_host")
	checkedProcess(t, dir, gcc, "-std=c99", "-Wall", "-Wextra", "-Werror", "-pedantic", "-O2", hostC, cPath, "-o", bin)
	if got := strings.TrimSpace(string(checkedProcess(t, dir, bin))); got != "42" {
		t.Fatalf("unexpected app C99 output: %q", got)
	}

	// -profile wasm -wit -o and -outdir.
	wasmPath := filepath.Join(dir, "math.wasm")
	if err := command([]string{"app", "-experimental-app", "-profile", "wasm", "-wit", "-o", wasmPath, appPath}); err != nil {
		t.Fatalf("faric app -profile wasm -wit failed: %v", err)
	}
	if wit, err := os.ReadFile(filepath.Join(dir, "math.wit")); err != nil || !bytes.Contains(wit, []byte("add-two")) && !bytes.Contains(wit, []byte("add_two")) {
		t.Fatalf("unexpected math.wit: err=%v body=%q", err, wit)
	}
	wDir := filepath.Join(dir, "wdir")
	if err := command([]string{"app", "-experimental-app", "-profile", "wasm", "-outdir", wDir, appPath}); err != nil {
		t.Fatalf("faric app -profile wasm -outdir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wDir, "math_demo.wasm")); err != nil {
		t.Fatalf("missing wdir/math_demo.wasm: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wDir, "math_demo.wit")); err != nil {
		t.Fatalf("missing wdir/math_demo.wit: %v", err)
	}

	gotWasm := runWasmWithGJSOrNode(t, dir, wasmPath, `
if (E.add_two(19n, 23n) !== 42n) throw new Error('bad add_two: ' + E.add_two(19n, 23n));
if (E.fari_last_error.value !== 0) throw new Error('last_error=' + E.fari_last_error.value);
print('42');
`)
	if gotWasm != "42" {
		t.Fatalf("unexpected app wasm output: %q", gotWasm)
	}
}

func TestScopedModuleCacheKeyGOOSGOARCH(t *testing.T) {
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOS", "")
	t.Setenv("GOARCH", "")
	kDefault, err := scopedModuleCacheKey(module, "test-tag", []string{"limits"}, false)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOOS", runtime.GOOS)
	t.Setenv("GOARCH", runtime.GOARCH)
	kExplicit, err := scopedModuleCacheKey(module, "test-tag", []string{"limits"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if kExplicit != kDefault {
		t.Fatalf("explicit host GOOS/GOARCH key %s != default %s", kExplicit, kDefault)
	}

	otherOS := "plan9"
	if runtime.GOOS == otherOS {
		otherOS = "freebsd"
	}
	t.Setenv("GOOS", otherOS)
	t.Setenv("GOARCH", "")
	kOtherOS, err := scopedModuleCacheKey(module, "test-tag", []string{"limits"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if kOtherOS == kDefault {
		t.Fatalf("GOOS=%s did not change cache key", otherOS)
	}

	otherArch := "riscv64"
	if runtime.GOARCH == otherArch {
		otherArch = "arm64"
	}
	t.Setenv("GOOS", "")
	t.Setenv("GOARCH", otherArch)
	kOtherArch, err := scopedModuleCacheKey(module, "test-tag", []string{"limits"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if kOtherArch == kDefault {
		t.Fatalf("GOARCH=%s did not change cache key", otherArch)
	}
}

func TestUnformattedBuildPathAndCanonicalGo(t *testing.T) {
	dir := t.TempDir()
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)

	for _, rel := range []string{"../../../examples/fari4/signal.fari", "../../../examples/fari5/timing.fari"} {
		src, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		fmtOut, err := compiler.GenerateWithOptions(src, compiler.EmitOptions{Go: true, Format: true})
		if err != nil {
			t.Fatalf("%s Format:true: %v", rel, err)
		}
		unfmtOut, err := compiler.GenerateWithOptions(src, compiler.EmitOptions{Go: true, Format: false})
		if err != nil {
			t.Fatalf("%s Format:false: %v", rel, err)
		}
		reFmt, err := format.Source(unfmtOut.Go)
		if err != nil {
			t.Fatalf("%s format.Source(unformatted): %v", rel, err)
		}
		if !bytes.Equal(reFmt, fmtOut.Go) {
			t.Fatalf("%s format.Source(unformatted) != Format:true", rel)
		}

		goOut := filepath.Join(dir, filepath.Base(rel)+".go")
		if err := command([]string{"go", "-o", goOut, rel}); err != nil {
			t.Fatalf("faric go %s: %v", rel, err)
		}
		gotGo, err := os.ReadFile(goOut)
		if err != nil {
			t.Fatal(err)
		}
		canonGo, err := format.Source(gotGo)
		if err != nil || !bytes.Equal(canonGo, gotGo) {
			t.Fatalf("faric go %s is not gofmt-canonical: %v", rel, err)
		}
	}

	if !testing.Short() {
		bin := filepath.Join(dir, "signal-bin")
		if err := command([]string{"build", "-target", "go", "-o", bin, "../../../examples/fari4/signal.fari"}); err != nil {
			t.Fatalf("faric build -target go failed: %v", err)
		}
		if st, err := os.Stat(bin); err != nil || st.Size() == 0 {
			t.Fatalf("missing built binary: err=%v", err)
		}
	}
}

func TestOptInForceWriteIfChangedAtomic(t *testing.T) {
	dir := t.TempDir()
	f4Src := "../../../examples/fari4/signal.fari"
	cssFile := filepath.Join(dir, "style.fari")
	if err := os.WriteFile(cssFile, []byte(cssSource), 0o600); err != nil {
		t.Fatal(err)
	}
	appFile := filepath.Join(dir, "app.fari")
	if err := os.WriteFile(appFile, []byte("fari 5\nexport application force_demo\n\nexport decision id(x: Int64) -> Int64\n    x\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	checkForce := func(name, outPath string, baseArgs []string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			if err := command(baseArgs); err != nil {
				t.Fatalf("initial run failed: %v", err)
			}
			// Default O_EXCL still refuses overwrite.
			if err := command(baseArgs); !errors.Is(err, os.ErrExist) {
				t.Fatalf("expected os.ErrExist without -force, got %v", err)
			}
			origBytes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatal(err)
			}
			past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
			if err := os.Chtimes(outPath, past, past); err != nil {
				t.Fatal(err)
			}
			stBefore, err := os.Stat(outPath)
			if err != nil {
				t.Fatal(err)
			}

			forceArgs := append([]string{baseArgs[0], "-force"}, baseArgs[1:]...)
			// Unchanged content must skip rewrite (same file identity and mtime).
			if err := command(forceArgs); err != nil {
				t.Fatalf("-force unchanged failed: %v", err)
			}
			stAfterSame, err := os.Stat(outPath)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(stBefore, stAfterSame) || !stAfterSame.ModTime().Equal(past) {
				t.Fatalf("-force rewrote unchanged file %s (mtime %v -> %v)", outPath, past, stAfterSame.ModTime())
			}

			// Changed content must atomically replace with fresh bytes.
			if err := os.WriteFile(outPath, []byte("stale-content"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := command(forceArgs); err != nil {
				t.Fatalf("-force overwrite failed: %v", err)
			}
			gotBytes, err := os.ReadFile(outPath)
			if err != nil || !bytes.Equal(gotBytes, origBytes) {
				t.Fatalf("-force did not restore bytes: err=%v", err)
			}
			if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(outPath), ".faric-tmp-*")); len(matches) != 0 {
				t.Fatalf("leftover temp files after -force: %v", matches)
			}
		})
	}

	cOut := filepath.Join(dir, "f.c")
	checkForce("c", cOut, []string{"c", "-h", filepath.Join(dir, "f.h"), "-o", cOut, f4Src})
	wasmOut := filepath.Join(dir, "f.wasm")
	checkForce("wasm", wasmOut, []string{"wasm", "-wit", "-o", wasmOut, f4Src})
	goOut := filepath.Join(dir, "f.go")
	checkForce("go", goOut, []string{"go", "-o", goOut, f4Src})
	cssOut := filepath.Join(dir, "f.css")
	checkForce("css", cssOut, []string{"css", "-o", cssOut, cssFile})
	appOut := filepath.Join(dir, "f_app.go")
	checkForce("app_go", appOut, []string{"app", "-experimental-app", "-profile", "go", "-o", appOut, appFile})
	appDir := filepath.Join(dir, "app_dir")
	checkForce("app_outdir", filepath.Join(appDir, "force_demo.c"), []string{"app", "-experimental-app", "-profile", "c", "-outdir", appDir, appFile})

	// Refuse replacing a symlink or directory even with -force.
	targetFile := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(targetFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkOut := filepath.Join(dir, "link.css")
	if err := os.Symlink(targetFile, linkOut); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"css", "-force", "-o", linkOut, cssFile}); err == nil {
		t.Fatal("expected -force to refuse overwriting symlink")
	}
	if got, _ := os.ReadFile(targetFile); string(got) != "keep" {
		t.Fatalf("symlink target modified: %q", got)
	}
	dirOut := filepath.Join(dir, "adir.css")
	if err := os.Mkdir(dirOut, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"css", "-force", "-o", dirOut, cssFile}); err == nil {
		t.Fatal("expected -force to refuse overwriting directory")
	}
}
