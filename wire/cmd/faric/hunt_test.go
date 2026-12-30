package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHuntCommandRejectsBadUse(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	t.Setenv("PATH", t.TempDir()) // no backend tools
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"hunt"}, "FARI_EXPERIMENTAL_APP=1"},
		{[]string{"-experimental-app=false", "hunt"}, "FARI_EXPERIMENTAL_APP=1"},
		{[]string{"hunt", "-experimental-app", "file.fari"}, "usage: faric hunt"},
		{[]string{"hunt", "-experimental-app", "-programs", "0"}, "at least 1"},
		{[]string{"hunt", "-experimental-app", "-time", "-1s"}, "not negative"},
		{[]string{"hunt", "-experimental-app", "-targets", "c"}, "unknown faric hunt target"},
		{[]string{"hunt", "-experimental-app", "-targets", "eval"}, "needs a backend"},
		{[]string{"hunt", "-experimental-app", "-outdir", t.TempDir()}, "already exists"},
		{[]string{"-experimental-app", "hunt", "-targets", "js"}, "js does not work here"},
		{[]string{"-experimental-app", "hunt", "-targets", "wasm"}, "wasm does not work here"},
	} {
		if err := command(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: got %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestHuntCommandWritesItsReport(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not found")
	}
	dir := filepath.Join(t.TempDir(), "out")
	out, err := captureCommandStdout(t, []string{"hunt", "-experimental-app", "-programs", "1", "-targets", "python", "-json", "-outdir", dir})
	if err != nil && !strings.Contains(err.Error(), "disagreements") {
		if strings.Contains(err.Error(), "python does not work here") {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	var rep struct {
		Schema   string           `json:"schema"`
		Programs int              `json:"programs"`
		Compared map[string]int   `json:"compared"`
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Schema != "fari.hunt/1" || rep.Programs != 1 || rep.Compared["python"] == 0 {
		t.Errorf("unexpected report: %+v", rep)
	}
	if (err != nil) != (len(rep.Findings) > 0) {
		t.Errorf("%d findings but error %v", len(rep.Findings), err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "report.json")); err != nil || string(raw) != out {
		t.Errorf("report.json differs from standard output: %v", err)
	}
}
