package compiler

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func playSteps(events []PlayEvent) string {
	var steps []string
	for _, e := range events {
		switch {
		case e.Test != nil:
			steps = append(steps, fmt.Sprintf("%d=%t", e.Step, *e.Test))
		case e.Iteration > 0:
			steps = append(steps, fmt.Sprintf("%d#%d", e.Step, e.Iteration))
		case e.Step > 0:
			steps = append(steps, fmt.Sprint(e.Step))
		}
	}
	return strings.Join(steps, " ")
}

func TestPlayStreamControl(t *testing.T) {
	const src = `fari 3
input <63>
request = a <say> $input
check = b <say><63>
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
end`
	events, err := Play([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	want := "2 3 4 5#1 6#1 7=false 10=true 11 12=true 13 5#2 6#1 7=false 10=true 11 12=true 13"
	if got := playSteps(events); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	var echoes int
	for _, e := range events {
		if e.Line == 11 && e.Kind == "echo" && e.From == "b" && slices.Equal(e.Tokens, []uint16{63}) {
			echoes++
		}
	}
	if echoes != 2 {
		t.Fatalf("missing echoes: %+v", events)
	}
	events, err = Play([]byte(strings.Replace(src, "input <63>", "input <01>", 1)), "")
	if err == nil || err.Error() != "line 8: expect request == check failed" || playSteps(events) != "2 3 4 5#1 6#1 7=true 8=false" {
		t.Fatalf("failure: %v, trace %s", err, playSteps(events))
	}
}

func TestPlayStreamExamples(t *testing.T) {
	for _, tc := range []struct{ file, decision, want string }{
		{"server", "", `/ → "Hello, world!\n"`},
		{"fari2/task_tier", "", `/tier → "standard\n"`},
		{"fari2/threshold", "", `/decision → "allow\n"`},
		{"fari2/ladder", "", `ruling: grant value="flash-next" reason="selected first eligible candidate on ladder"
recourse: ["flash-next" "human-review"]`},
		{"fari2/decisions", "normalize_request", `/is_auto → "false\n"
/was_empty → "true\n"`},
		{"fari2/launch_gate", "", `ruling: grant value="canary-west" reason="all release gates passed"
recourse: ["canary-west" "stable-west" "release-captain"]`},
		{"fari3/recognize", "", `ruling: grant value="true" reason="The five notes match."`},
	} {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile("../../examples/" + tc.file + ".fari")
			if err != nil {
				t.Fatal(err)
			}
			events, err := Play(src, tc.decision)
			if err != nil {
				t.Fatalf("%v at %s", err, playSteps(events))
			}
			var out []string
			for _, e := range events {
				if e.Output != "" {
					out = append(out, e.Output)
				}
			}
			if got := strings.Join(out, "\n"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlayRepair(t *testing.T) {
	src, err := os.ReadFile("../../examples/repair.fari")
	if err != nil {
		t.Fatal(err)
	}
	events, err := Play(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := playSteps(events); got != "3 4 5 6 8=true 9 10 11 12 13=true" {
		t.Fatalf("trace %s", got)
	}
	for _, e := range events {
		switch e.Name {
		case "song", "answer", "heard":
			if !slices.Equal(e.Tokens, []uint16{1, 3, 5, 0, 10, 9, 8, 5}) {
				t.Fatalf("wrong multipart result: %+v", e)
			}
		}
	}
}

func TestPlayRecourse(t *testing.T) {
	src := `fari 2
input n 0
fallback = 1 divided by n recourse 2
word = match fallback
    1 -> "solo"
    2 -> fail "pair"
    _ -> "group"
    recourse as err -> err
end
encore 2
    expect n > 0
recourse
    fail word
end
recourse as err
    deny because err
end`
	events, err := Play([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := playSteps(events); got != "2 3 4 5=false 6=true 8 10#1 11=false 10#2 11=false 10#3 11=false 13 16" {
		t.Fatalf("trace %s", got)
	}
	if got := events[len(events)-1].Output; got != `ruling: deny value="" reason="pair"` {
		t.Fatal(got)
	}
}

func TestPlayLimits(t *testing.T) {
	// A player limit must stop execution even inside a recourse block.
	src := "fari 2\nrepeat 200\nword = a <say> \"" + strings.Repeat("x", 1000) + "\"\nend\nrecourse\ndeny\nend"
	events, err := Play([]byte(src), "")
	if err == nil || !strings.Contains(err.Error(), "trace limit") || len(events) == 0 || events[len(events)-1].Output != "" {
		t.Fatalf("got %v after %d events", err, len(events))
	}
	events, err = Play([]byte("fari 1\nx = a <say><01>\nremember $x $x 0.5"), "")
	if err == nil || !strings.Contains(err.Error(), "native Fari") || playSteps(events) != "2 3" {
		t.Fatalf("host operation: %v, trace %s", err, playSteps(events))
	}
}

func TestPlayStreamErrors(t *testing.T) {
	for _, tc := range []struct{ source, want, trace string }{
		{"unknown", "expected", ""},
		{"fail \"\"", "Fari execution failed", "2"},
		{"input msg <03>\nfail msg", "invalid failure message", "2 3"},
		{"input msg <03>\nexpect 0 == 1 because msg", "failed: invalid failure message", "2 3=false"},
		{"input msg \"\"\nx = a <say> $msg", "empty utterance", "2 3"},
	} {
		events, err := Play([]byte("fari 2\n"+tc.source+"\nq = a <say> \"ok\"\n"), "")
		if err == nil || !strings.Contains(err.Error(), tc.want) || playSteps(events) != tc.trace {
			t.Errorf("%s: got %v, trace %q, want %s, trace %q", tc.source, err, playSteps(events), tc.want, tc.trace)
		}
	}
}

func TestPlayGuardEvaluationError(t *testing.T) {
	const start = "fari 2\ninput n 0\ncue = a <say><01>\n"
	for _, tc := range []struct{ guard, trace string }{
		{"expect 1 divided by n > 5", "2 3 4"},
		{"if 1 divided by n > 5\nrest\nend", "2 3 4"},
		{"deny unless 1 divided by n > 5", "2 3 4"},
		{"match n\n1 -> rest\n> 1 divided by n -> rest\n_ -> rest\nend", "2 3 4 5=false 6"},
	} {
		src := start + tc.guard
		events, err := Play([]byte(src), "")
		if err == nil || err.Error() != "division by zero" || playSteps(events) != tc.trace {
			t.Errorf("%s: got %v, trace %q, want division by zero, trace %q", tc.guard, err, playSteps(events), tc.trace)
		}
		events, err = Play([]byte(src+"\nrecourse as err\n    deny because err\nend"), "")
		if err != nil || len(events) == 0 || events[len(events)-1].Output != `ruling: deny value="" reason="division by zero"` {
			t.Errorf("%s: recourse: %v, events %+v", tc.guard, err, events)
		}
	}
}
