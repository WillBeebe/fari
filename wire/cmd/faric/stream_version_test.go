package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/stage"
)

func TestUnsupportedRustTargetStopsBeforeBuild(t *testing.T) {
	t.Setenv("FARI_WIRE", t.TempDir())
	for _, name := range []string{"vote.fari", "fari2/task_tier.fari"} {
		source := filepath.Join("..", "..", "..", "examples", name)
		for _, args := range [][]string{
			{"rust", source},
			{"build", "-target", "rust", source},
			{"run", source},
		} {
			if err := command(args); err == nil || !strings.Contains(err.Error(), "-target go") {
				t.Errorf("%v: expected Go target guidance before toolchain lookup, got %v", args, err)
			}
		}
	}
}

func TestGoOnlyDecisionRun(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a native executable")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(t.TempDir(), "policy.fari")
	const source = `fari 2
input message "hi"
score = 1 divided by 0 recourse 7
expect score == 7
response = a <say> $message
serve /result $response
`
	if err := os.WriteFile(src, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"run", "-target", "go", src, "-set", "message=" + strings.Repeat("A", 129), "-plan", "-text"}); err != nil {
		t.Fatal(err)
	}
}

func TestDualNativeV1(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Go and Rust programs")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("rustc unavailable")
	}
	if out, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(out)) != "1" {
		t.Skip("needs cgo")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()
	src := filepath.Join(dir, "stream.fari")
	const source = `fari 2
input <04><01>
opening = a <part> $input
result = a <end> "B" @opening
serve / $result
`
	if err := os.WriteFile(src, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	var trace, plan bytes.Buffer
	cmd := exec.Command(standaloneCompiler(t), "run", "stream.fari", "-plan", "-json", "-input", strings.Repeat("<04><01>", 2048))
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &trace, &plan
	if err := cmd.Run(); err != nil {
		t.Fatalf("dual stream: %v\n%s", err, &plan)
	}
	dec := json.NewDecoder(&trace)
	for _, n := range []int{4096, 4098} {
		var frame struct {
			StreamVersion stage.StreamVersion
			Tokens        []uint16
		}
		if err := dec.Decode(&frame); err != nil || frame.StreamVersion != stage.StreamV1 || len(frame.Tokens) != n {
			t.Fatalf("expected %d v1 symbols, got %d, error %v", n, len(frame.Tokens), err)
		}
	}
	var routes stage.Routes
	if err := json.Unmarshal(plan.Bytes(), &routes); err != nil || routes["/"] != strings.Repeat("A", 2048)+"B\n" {
		t.Fatalf("expected v1 assembled HTTP response, length %d, error %v", len(routes["/"]), err)
	}
}
