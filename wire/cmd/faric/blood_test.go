package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBloodCommandWritesPackage(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "p.fari")
	if err := os.WriteFile(src, []byte("fari 1\nx = a <say><01>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "pkg")
	if err := command([]string{"blood", "-o", out, src}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"package.blood", "program.blood", "host.c"} {
		if info, err := os.Stat(filepath.Join(out, name)); err != nil || info.Size() == 0 {
			t.Errorf("%s was not written: %v", name, err)
		}
	}
	if err := command([]string{"blood", "-o", out, src}); err == nil {
		t.Error("overwrote an existing directory")
	}
}
