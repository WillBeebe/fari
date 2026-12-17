package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/score"
)

func buildScoreProgram(t *testing.T, source string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a native executable")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()
	file, exe := filepath.Join(dir, "program.fari"), filepath.Join(dir, "program")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"build", "-target", "go", "-o", exe, file}); err != nil {
		t.Fatal(err)
	}
	// The executable must carry the exact bytes independently of its checkout.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	return exe
}

func runScoreProgram(t *testing.T, exe, source string, flags ...string) []byte {
	t.Helper()
	wav := filepath.Join(t.TempDir(), "performance.wav")
	if out, err := exec.Command(exe, append([]string{"-plan", "-wav", wav}, flags...)...).CombinedOutput(); err != nil {
		t.Fatalf("run %q: %v: %s", flags, err, out)
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := score.ReadSource(bytes.NewReader(data))
	if err != nil || string(recovered) != source {
		t.Fatalf("source recovery: %v, got %q", err, recovered)
	}
	return data
}

func TestNativeDecisionPerformance(t *testing.T) {
	const body = `    input ready true
    input extra false
    expect ready == true because "not ready"
    recourse "review", "wait"
    grant true because "ready"
end
`
	source := strings.ReplaceAll("# byte-for-byte Δ\nfari 2\ndecision gate\n"+body+"decision other\n"+body, "\n", "\r\n")
	exe := buildScoreProgram(t, source)
	if out, err := exec.Command(exe, "-decision", "gate").CombinedOutput(); err != nil || !bytes.HasSuffix(out, []byte("0 verified frames\n")) {
		t.Fatalf("expected zero frames without an empty root: %v, %s", err, out)
	}
	regular := runScoreProgram(t, exe, source, "-decision", "gate")
	explicit := runScoreProgram(t, exe, source, "-set", "extra=false", "-decision=gate", "-set", "ready=true")
	if !bytes.Equal(regular, explicit) {
		t.Fatal("explicit defaults or argument order changed performance")
	}
	want := score.NewPerformance(source)
	want.Event("decision", "gate")
	want.Event("input", "ready", "<01>")
	want.Event("input", "extra", "<00>")
	want.Ruling("grant", true, "ready", []string{"review", "wait"})
	var rendered bytes.Buffer
	if err := want.Render(&rendered, nil); err != nil || !bytes.Equal(rendered.Bytes(), regular) {
		t.Fatalf("decision without speech omitted input, ruling or recourse: %v", err)
	}
	changed := runScoreProgram(t, exe, source, "-decision", "gate", "-set", "extra=true")
	other := runScoreProgram(t, exe, source, "-decision", "other")
	if bytes.Equal(regular, changed) || bytes.Equal(regular, other) {
		t.Fatal("same ruling masked a change of input or selected decision")
	}
	wav := filepath.Join(t.TempDir(), "failed.wav")
	if out, err := exec.Command(exe, "-decision", "gate", "-wav", wav, "-set", "ready=false").CombinedOutput(); err == nil || !bytes.Contains(out, []byte("not ready")) {
		t.Fatalf("expected failed expectation, got %v, %s", err, out)
	}
	if _, err := os.Stat(wav); !os.IsNotExist(err) {
		t.Fatal("failed decision left audio behind", err)
	}
}

func TestNativeCancelledPerformance(t *testing.T) {
	const source = "fari 2\nopening = a <part><00><01>\nclosed = a <cancel> @opening\n"
	exe := buildScoreProgram(t, source)
	first := runScoreProgram(t, exe, source)
	second := runScoreProgram(t, exe, source, "-json")
	if !bytes.Equal(first, second) {
		t.Fatal("random receipt identities or output flags affected audio")
	}
	want := score.NewPerformance(source)
	want.Event("part", "1", "a", "2", "opening", "<00><01>", "0")
	want.Event("cancel", "2", "a", "3", "closed", "", "1")
	var rendered bytes.Buffer
	if err := want.Render(&rendered, nil); err != nil || !bytes.Equal(rendered.Bytes(), first) {
		t.Fatalf("cancel-only audio should preserve events with no completed utterance: %v", err)
	}
}
