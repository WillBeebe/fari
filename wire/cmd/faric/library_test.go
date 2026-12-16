package main

import (
	"bytes"
	"os"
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
