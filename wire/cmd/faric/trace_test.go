package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTraceTarget(t *testing.T) {
	src := "../../../examples/first.fari"
	for _, args := range [][]string{
		{"build", "-trace", "-target", "rust", src},
		{"run", "-trace", src},
		{"go", "-trace", "-package", "policy", src},
	} {
		if err := command(args); err == nil || !strings.Contains(err.Error(), "standalone Go") {
			t.Errorf("%v: got %v", args, err)
		}
	}
	for _, trace := range []string{"true", "false"} {
		dst := filepath.Join(t.TempDir(), "main.go")
		if err := command([]string{"go", "-trace=" + trace, "-o", dst, src}); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(dst); err != nil || bytes.Contains(data, []byte("stage.TraceStep(")) != (trace == "true") {
			t.Fatalf("trace=%s: %v\n%s", trace, err, data)
		}
	}
}

func TestTraceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs native executables")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	t.Setenv("FARI_STEP", "0")
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "loops.fari"), filepath.Join(dir, "loops")
	if err := os.WriteFile(src, []byte(`fari 1
input <04>
request = a <say> $input
check = b <say><04>
repeat 2
    repeat 3
        if request != check
            expect request == check
        else
            if request == check
                echo = b <echo> $request @request
                expect echo == request
                break
            end
        end
    end
end
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"build", "-trace", "-target", "go", "-o", bin, src}); err != nil {
		t.Fatal(err)
	}
	const start = `{"step":2}
{"step":3}
{"step":4}
{"step":5,"iteration":1}
{"step":6,"iteration":1}
`
	const body = `{"step":7,"test":false}
{"step":10,"test":true}
{"step":11}
{"step":12,"test":true}
{"step":13}
`
	const success = start + body + `{"step":5,"iteration":2}
{"step":6,"iteration":1}
` + body
	const failure = start + `{"step":7,"test":true}
{"step":8,"test":false}
fari: line 8: expect request == check failed
`
	var diag bytes.Buffer
	cmd := exec.Command(bin, "-json")
	cmd.Stderr = &diag
	if out, err := cmd.Output(); err != nil || diag.String() != success || bytes.Count(out, []byte(`"Line":11`)) != 2 {
		t.Fatalf("loop: %v, trace %s, receipts %s", err, &diag, out)
	}
	diag.Reset()
	cmd = exec.Command(bin, "-input", "<03>")
	cmd.Stderr = &diag
	if err := cmd.Run(); err == nil || diag.String() != failure {
		t.Fatalf("failed expectation: %v, trace %s", err, &diag)
	}

	src = filepath.Join(dir, "decision.fari")
	if err := os.WriteFile(src, []byte(`fari 2
decision classify
    input n 2
    word = match n
        1 -> "solo"
        2 -> "pair"
        _ -> "group"
    end
    expect n > 1
    grant word because "counted"
end
`), 0600); err != nil {
		t.Fatal(err)
	}
	const decision = `{"step":2}
{"step":3}
{"step":4}
{"step":5,"test":false}
{"step":6,"test":true}
{"step":9,"test":true}
{"step":10}
`
	faric := standaloneCompiler(t)
	for _, want := range []string{"", decision} {
		args := []string{"run", "-target", "go"}
		if want != "" {
			args = append(args, "-trace")
		}
		diag.Reset()
		cmd = exec.Command(faric, append(args, src, "-json")...)
		cmd.Stderr = &diag
		if out, err := cmd.Output(); err != nil || diag.String() != want || !bytes.Contains(out, []byte(`ruling: grant value="pair"`)) {
			t.Fatalf("%v: %v, trace %s, ruling %s", args, err, &diag, out)
		}
	}
}
