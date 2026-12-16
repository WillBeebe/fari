package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/compiler"
)

func TestGoLibraryOutput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir) // Source emission must not need a wire checkout.
	src := filepath.Join(dir, "policy.fari")
	source := []byte("fari 1\ninput <04><01>\nsnapshot = a <say> $input\nserve /snapshot $snapshot\n")
	if err := os.WriteFile(src, source, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags []string
		want  compiler.GoLibraryOptions
	}{
		{"default", nil, compiler.GoLibraryOptions{Package: "policy", Function: "Run"}},
		{"route", []string{"-func", "Decide", "-route", "/snapshot"}, compiler.GoLibraryOptions{Package: "policy", Function: "Decide", Route: "/snapshot"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(dir, tc.name+".go")
			args := append([]string{"go", "-package", "policy"}, tc.flags...)
			args = append(args, "-o", out, src)
			if err := command(args); err != nil {
				t.Fatal(err)
			}
			if err := command(args); !os.IsExist(err) {
				t.Fatalf("expected existing file error, got %v", err)
			}
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			want, err := compiler.CompileGoLibrary(source, tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(data, want) {
				t.Errorf("faric go did not emit the requested library for %+v", tc.want)
			}
		})
	}
	if err := command([]string{"go", "-package", "policy", "-o", filepath.Join(dir, "bad.rs"), src}); err == nil {
		t.Fatal("accepted non-Go output path")
	}
}

func TestGoLibraryFlags(t *testing.T) {
	for _, flag := range []string{"-package=", "-func=Run", "-route=/snapshot", "-route="} {
		if err := command([]string{"go", flag, "policy.fari"}); err == nil || !strings.Contains(err.Error(), "-package") {
			t.Errorf("%s without a package: %v", flag, err)
		}
	}
	for _, op := range []string{"check", "rust", "build", "run"} {
		if err := command([]string{op, "-package", "policy", "policy.fari"}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("%s accepted Go library flags: %v", op, err)
		}
	}
}

func TestFari2ExamplesCLI(t *testing.T) {
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()
	for _, name := range []string{"member_pin.fari", "task_tier.fari"} {
		src := filepath.Join(module, "..", "examples", "fari2", name)
		if err := command([]string{"check", src}); err != nil {
			t.Fatalf("faric check %s: %v", name, err)
		}
		libOut := filepath.Join(dir, strings.TrimSuffix(name, ".fari")+"_lib.go")
		if err := command([]string{"go", "-package", "policy", "-func", "Decide", "-o", libOut, src}); err != nil {
			t.Fatalf("faric go -package %s: %v", name, err)
		}
		data, err := os.ReadFile(libOut)
		if err != nil || !bytes.Contains(data, []byte("Fari source 2")) || !bytes.Contains(data, []byte("type DecideInput struct")) || !bytes.Contains(data, []byte("type DecideResult struct")) {
			t.Fatalf("unexpected generated library for %s: %v", name, err)
		}
		if !testing.Short() {
			exe := filepath.Join(dir, strings.TrimSuffix(name, ".fari"))
			if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
				t.Fatalf("faric build -target go %s: %v", name, err)
			}
			out, err := exec.Command(exe, "-plan").CombinedOutput()
			if err != nil {
				t.Fatalf("run %s -plan: %v\n%s", name, err, out)
			}
		}
	}
	if !testing.Short() {
		exe := filepath.Join(dir, "member_pin")
		out, err := exec.Command(exe, "-plan", "-set", "strict=<01>", "-set", "explicit=<01>").CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("strict")) {
			t.Fatalf("member_pin -set: %v\n%s", err, out)
		}
		if _, err := exec.Command(exe, "-plan", "-set", "strict=<01>", "-set", "spill=<01>").CombinedOutput(); err == nil {
			t.Fatal("member_pin conflict should have failed")
		}
	}
}
