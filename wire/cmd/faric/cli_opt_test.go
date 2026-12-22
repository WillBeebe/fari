package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
)

func TestCompilerVersion(t *testing.T) {
	for _, op := range []string{"version", "--version"} {
		if got, err := captureCommandStdout(t, []string{op}); err != nil || got != "faric "+version+"\n" {
			t.Fatalf("%s: %q, %v", op, got, err)
		}
		if err := command([]string{op, "extra"}); err == nil {
			t.Fatal("accepted extra version argument")
		}
	}
}

func TestPublishLinkFallbackAndRollback(t *testing.T) {
	dir := t.TempDir()
	srcGo := filepath.Join(dir, "program")
	srcRust := filepath.Join(dir, "program-rust")
	if err := os.WriteFile(srcGo, []byte("go-bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcRust, []byte("rust-bin"), 0700); err != nil {
		t.Fatal(err)
	}

	outSameFS := filepath.Join(dir, "out")
	if err := publish(srcGo, srcRust, outSameFS); err != nil {
		t.Fatalf("publish dual failed: %v", err)
	}
	stSrc, err := os.Stat(srcGo)
	if err != nil {
		t.Fatal(err)
	}
	stOut, err := os.Stat(outSameFS)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(stSrc, stOut) {
		t.Fatalf("expected hard link via os.Link for same filesystem publish")
	}
	if stOut.Mode().Perm()&0077 != 0 {
		t.Fatalf("published executable is not private: %v", stOut.Mode())
	}
	gotRust, err := os.ReadFile(outSameFS + "-rust")
	if err != nil || string(gotRust) != "rust-bin" {
		t.Fatalf("twin mismatch: data=%q err=%v", gotRust, err)
	}

	// Preserve EEXIST on single and twin publish.
	if err := publish(srcGo, "", outSameFS); !os.IsExist(err) {
		t.Fatalf("expected os.IsExist on existing output, got %v", err)
	}

	// If twin publish fails (existing output-rust or missing twin), rollback output.
	partial := filepath.Join(dir, "partial")
	if err := os.WriteFile(partial+"-rust", []byte("keep-existing"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := publish(srcGo, srcRust, partial); !os.IsExist(err) {
		t.Fatalf("expected os.IsExist on twin collision, got %v", err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatalf("output %s was not rolled back after twin failure: %v", partial, err)
	}
	if data, err := os.ReadFile(partial + "-rust"); err != nil || string(data) != "keep-existing" {
		t.Fatalf("existing twin clobbered: data=%q err=%v", data, err)
	}

	// Verify copyNew fallback (used on syscall.EXDEV) preserves bytes, mode, and EEXIST.
	copied := filepath.Join(dir, "copied")
	if _, err := copyNew(srcGo, copied, 0700); err != nil {
		t.Fatalf("copyNew failed: %v", err)
	}
	if _, err := copyNew(srcGo, copied, 0700); !os.IsExist(err) {
		t.Fatalf("copyNew overwrote existing file: %v", err)
	}
	if data, err := os.ReadFile(copied); err != nil || string(data) != "go-bin" {
		t.Fatalf("copyNew content mismatch: %q %v", data, err)
	}
	if errors.Is(syscall.EXDEV, os.ErrExist) {
		t.Fatal("sanity check failed")
	}
}

func TestCheckParityOnBadActorAndDecision(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "bad_actor_missing_await",
			src: `fari 1
spawn a
spawn b
when b receives <say> as m
    reply <echo> $m
end
t = send a to b <say><01>
`,
			want: "missing await",
		},
		{
			name: "bad_actor_pool_bounds",
			src: `fari 2
spawn a
spawn w[2] as worker
when worker receives <say> as m
    reply <echo> $m
end
r = send a to w[2] <say> "hi"
await r
`,
			want: "out of range",
		},
		{
			name: "bad_decision_empty",
			src: `fari 2
decision d
end
`,
			want: "empty decision",
		},
		{
			name: "bad_decision_duplicate",
			src: `fari 2
decision d
    x = a <say> "ok"
    serve /x $x
end
decision d
    y = a <say> "ok"
    serve /y $y
end
`,
			want: "collides with",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".fari")
			if err := os.WriteFile(path, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			_, genErr := compiler.Generate([]byte(tc.src))
			if genErr == nil || !strings.Contains(genErr.Error(), tc.want) {
				t.Fatalf("Generate got %v, want %q", genErr, tc.want)
			}
			chkErr := command([]string{"check", path})
			if chkErr == nil || !strings.Contains(chkErr.Error(), tc.want) {
				t.Fatalf("faric check got %v, want %q", chkErr, tc.want)
			}
		})
	}
}

func TestCompileGoAndCompileRustParity(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "fari1_stream",
			src:  "fari 1\ninput <01><02>\nmsg = a <say> $input\nserve /msg $msg\n",
		},
		{
			name: "fari2_ruling",
			src: `fari 2
input score 10
if score >= 5
    out = a <say> "ok"
    serve /grant $out
else
    out = a <say> "no"
    serve /deny $out
end
`,
		},
		{
			name: "fari2_decision",
			src: `fari 2
decision check_gate
    input flag true
    if flag == true
        res = a <say> "yes"
        serve /allow $res
    else
        res = a <say> "no"
        serve /deny $res
    end
end
`,
		},
		{
			name: "fari1_actor",
			src: `fari 1
spawn a
spawn b
when b receives <say> as m
    reply <echo> $m
end
t = send a to b <say><01>
await t
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fariPath := filepath.Join(dir, tc.name+".fari")
			goPath := filepath.Join(dir, tc.name+".go")
			rsPath := filepath.Join(dir, tc.name+".rs")
			if err := os.WriteFile(fariPath, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			want, err := compiler.Generate([]byte(tc.src))
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if err := command([]string{"go", "-o", goPath, fariPath}); err != nil {
				t.Fatalf("faric go: %v", err)
			}
			gotGo, err := os.ReadFile(goPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotGo, want.Go) {
				t.Fatalf("faric go != Generate.Go for %s", tc.name)
			}
			gotRsAPI, err := compiler.CompileRust([]byte(tc.src))
			if err != nil {
				t.Fatalf("CompileRust: %v", err)
			}
			if !bytes.Equal(gotRsAPI, want.Rust) {
				t.Fatalf("CompileRust != Generate.Rust for %s", tc.name)
			}
			err = command([]string{"rust", "-o", rsPath, fariPath})
			if want.RustUnsupported != "" {
				if err == nil || !strings.Contains(err.Error(), want.RustUnsupported) {
					t.Fatalf("faric rust = %v, want %q for %s", err, want.RustUnsupported, tc.name)
				}
				return
			}
			if err != nil {
				t.Fatalf("faric rust: %v", err)
			}
			gotRs, err := os.ReadFile(rsPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotRs, want.Rust) {
				t.Fatalf("faric rust != Generate.Rust for %s", tc.name)
			}
		})
	}
}

func TestLibfarirtCacheKey(t *testing.T) {
	mod := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		p := filepath.Join(mod, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.com/testwire\n\ngo 1.26.0\n")
	mustWrite("go.sum", "example.com/dep v0.1.0 h1:abc=\n")
	mustWrite("cmd/farirt/main.go", "package main\nfunc main() {}\n")
	mustWrite("cmd/farirt/rt.c", "void f(void) {}\n")
	mustWrite("cmd/farirt/rt.h", "void f(void);\n")

	t.Setenv("CC", "cc")
	t.Setenv("CGO_CFLAGS", "-O2")

	baseKey, err := libfarirtCacheKey(mod)
	if err != nil || len(baseKey) != 64 {
		t.Fatalf("libfarirtCacheKey: key=%q err=%v", baseKey, err)
	}
	againKey, err := libfarirtCacheKey(mod)
	if err != nil || againKey != baseKey {
		t.Fatalf("libfarirtCacheKey non-deterministic: %q vs %q (%v)", againKey, baseKey, err)
	}

	// Test-only *_test.go must not invalidate libfarirt cache key.
	mustWrite("cmd/farirt/main_test.go", "package main\n")
	testOnlyKey, err := libfarirtCacheKey(mod)
	if err != nil || testOnlyKey != baseKey {
		t.Fatalf("*_test.go unexpectedly changed cache key: %q vs %q", testOnlyKey, baseKey)
	}

	t.Run("CGO_CFLAGS", func(t *testing.T) {
		t.Setenv("CGO_CFLAGS", "-O3")
		k, err := libfarirtCacheKey(mod)
		if err != nil || k == baseKey {
			t.Fatalf("CGO_CFLAGS change did not alter key: %q", k)
		}
	})
	t.Run("CC", func(t *testing.T) {
		t.Setenv("CC", "clang")
		k, err := libfarirtCacheKey(mod)
		if err != nil || k == baseKey {
			t.Fatalf("CC change did not alter key: %q", k)
		}
	})
	for _, tc := range []struct {
		rel  string
		body string
	}{
		{"go.mod", "module example.com/testwire\n\ngo 1.26.1\n"},
		{"go.sum", "example.com/dep v0.2.0 h1:xyz=\n"},
		{"cmd/farirt/main.go", "package main\nfunc main() { _ = 1 }\n"},
		{"cmd/farirt/rt.c", "void f(void) { return; }\n"},
		{"cmd/farirt/rt.h", "int f(void);\n"},
	} {
		orig, _ := os.ReadFile(filepath.Join(mod, tc.rel))
		mustWrite(tc.rel, tc.body)
		k, err := libfarirtCacheKey(mod)
		if err != nil || k == baseKey {
			t.Fatalf("%s change did not alter cache key: %q", tc.rel, k)
		}
		mustWrite(tc.rel, string(orig))
	}
}

func TestBuildCleansSameDirTempAndCacheHit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds native binary")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	outDir := t.TempDir()
	exe := filepath.Join(outDir, "first")
	src := filepath.Join(module, "..", "examples", "first.fari")
	if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
		t.Fatalf("faric build -target go: %v", err)
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "first" {
		t.Fatalf("unexpected staging leftovers in %s: %+v", outDir, entries)
	}

	if b, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(b)) != "1" {
		return
	}

	// Keep Go's build and module caches outside the isolated HOME. Downloaded
	// modules have read-only directories that testing.TempDir cannot remove.
	for _, key := range []string{"GOCACHE", "GOMODCACHE"} {
		out, err := exec.Command("go", "env", key).Output()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, strings.TrimSpace(string(out)))
	}
	// Test ensureLibfarirt cache write + cache hit + unwritable cache fallback.
	// UserCacheDir uses HOME on macOS and XDG_CACHE_HOME on Linux.
	isolateCache := func() string {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CACHE_HOME", home)
		t.Setenv("LocalAppData", home)
		cache, err := os.UserCacheDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cache, 0700); err != nil {
			t.Fatal(err)
		}
		return cache
	}
	isolateCache()
	tmp1 := t.TempDir()
	var diag bytes.Buffer
	dir1, err := ensureLibfarirt(tmp1, module, &diag)
	if err != nil {
		t.Fatalf("ensureLibfarirt cold: %v (%s)", err, diag.String())
	}
	archive1 := filepath.Join(dir1, "libfarirt.a")
	st1, err := os.Stat(archive1)
	if err != nil || st1.Size() == 0 {
		t.Fatalf("missing cached archive %s: %v", archive1, err)
	}
	tmp2 := t.TempDir()
	dir2, err := ensureLibfarirt(tmp2, module, &diag)
	if err != nil || dir2 != dir1 {
		t.Fatalf("expected cache hit %s, got %s (%v)", dir1, dir2, err)
	}
	st2, err := os.Stat(filepath.Join(dir2, "libfarirt.a"))
	if err != nil || !st2.ModTime().Equal(st1.ModTime()) {
		t.Fatalf("cache hit rewrote archive: %v vs %v", st2.ModTime(), st1.ModTime())
	}

	// A file blocking the platform cache subdirectory forces a fallback to tmp.
	blockedHome := isolateCache()
	if err := os.WriteFile(filepath.Join(blockedHome, "faric"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	tmp3 := t.TempDir()
	dir3, err := ensureLibfarirt(tmp3, module, &diag)
	if err != nil || dir3 != tmp3 {
		t.Fatalf("expected tmp fallback %s, got %s (%v)", tmp3, dir3, err)
	}
	if _, err := os.Stat(filepath.Join(tmp3, "libfarirt.a")); err != nil {
		t.Fatalf("missing fallback libfarirt.a: %v", err)
	}
}
