package stage_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/stage"
)

func TestSourceSteps(t *testing.T) {
	if os.Getenv("FARI_TEST_STEPS") == "1" {
		actor.TraceStep(11)
		if !actor.TraceTest(12, true) {
			t.Fatal("actor changed comparison")
		}
		stage.TraceStep(3)
		stage.TraceLoop(4, 2)
		if stage.TraceTest(5, false) {
			t.Fatal("stream changed comparison")
		}
		return
	}

	const events = `{"step":11}
{"step":12,"test":true}
{"step":3}
{"step":4,"iteration":2}
{"step":5,"test":false}
`
	for _, tc := range []struct {
		name, step, ack string
		exit            int
	}{
		{"no pacing", "0", "", 0},
		{"only stream steps consume input", "1", "...", 0},
		{"stop on disconnect", "1", "..", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSourceSteps$")
			cmd.Env = append(os.Environ(), "FARI_TEST_STEPS=1", "FARI_STEP="+tc.step)
			cmd.Stdin = strings.NewReader(tc.ack)
			var trace bytes.Buffer
			cmd.Stderr = &trace
			if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit || trace.String() != events {
				t.Fatalf("exit %v, error %v, trace %q", cmd.ProcessState, err, trace.String())
			}
		})
	}
}
