package compiler

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func playActorExample(t *testing.T, name string) []PlayEvent {
	t.Helper()
	src, err := os.ReadFile("../../examples/" + name + ".fari")
	if err != nil {
		t.Fatal(err)
	}
	events, err := Play(src, "")
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return events
}

func TestPlayActorMigration(t *testing.T) {
	events := playActorExample(t, "migrate")
	var replies []string
	for i, e := range events {
		if e.Step == 33 {
			if i+1 >= len(events) || !strings.Contains(events[i+1].Output, "locally") {
				t.Fatal("missing migration simulation notice")
			}
			replies = append(replies, "migrate")
		}
		if e.From == "b" {
			body, err := playText(e.Tokens)
			if err != nil {
				t.Fatal(err)
			}
			if e.Line == 14 && e.Name != "relay" {
				t.Fatalf("wrong speaker at reply line: %+v", e)
			}
			replies = append(replies, body)
		}
	}
	want := []string{"kept", "kept", "still here", "migrate", "amber", "indigo", "dawn", "dusk"}
	if !slices.Equal(replies, want) {
		t.Fatalf("got %q, want %q", replies, want)
	}
}

func TestPlayActorSampleBranches(t *testing.T) {
	for _, tc := range []struct {
		name string
		line int
		want []bool
	}{
		{"actors", 8, []bool{false, false, true}},
		{"vote", 15, []bool{true, true, true, false}},
		{"choir", 19, []bool{true}},
		{"fari3/choir", 25, []bool{true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []bool
			for _, e := range playActorExample(t, tc.name) {
				if e.Step == tc.line && e.Test != nil {
					got = append(got, *e.Test)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("line %d tests: got %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

func TestPlayActorGroup(t *testing.T) {
	const start = `fari 2
spawn caller
spawn band[2] as singer
when singer receives <say> as note
    reply <echo> $index
end
round = send caller to band <say> "go"
`
	for _, tc := range []struct{ tail, wantErr string }{
		{`lead = await round any
if lead == 1
    if lead != 2
        fail "untaken"
    end
else
    expect lead == 0
end`, ""},
		{"await round all", "member 1 disagreed"},
		{"votes = tally round\nexpect majority votes 0 quorum 0", "quorum must be at least 1"},
		{"votes = tally round\nexpect veto votes 1\nexpect unanimous votes 0 quorum 1 because \"tie\"", "failed: tie"},
		{"", "missing await"},
	} {
		events, err := Play([]byte(start+tc.tail+"\n"), "")
		if tc.wantErr == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.tail, err)
			}
			for _, e := range events {
				if e.Step == 10 || e.Step == 11 {
					t.Fatalf("traced the skipped branch: %+v", e)
				}
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: got %v, want %q", tc.tail, err, tc.wantErr)
		}
	}
}

func TestPlayActorBounds(t *testing.T) {
	events, err := Play([]byte(`fari 2
spawn caller
spawn band[16000] as singer
when singer receives <say> as note
    reply <echo> $note
end
round = send caller to band <say> "go"
await round all
`), "")
	if err == nil || !strings.Contains(err.Error(), "trace limit") || len(events) > 10_000 {
		t.Fatalf("played %d events, err=%v", len(events), err)
	}
	src, err := os.ReadFile("../../examples/answering_circle.fari")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Play(src, ""); err == nil || !strings.Contains(err.Error(), "actor memory") {
		t.Fatalf("expected explicit memory error, got %v", err)
	}
}

func TestPlayActorFailedMember(t *testing.T) {
	const src = `fari 2
spawn caller
spawn band[2] as singer
when singer receives <say> as note
    if 2 divided by index > 0
        reply <echo> $index
    else
        abstain
    end
end
round = send caller to band <say> "go"
`
	for _, tail := range []string{
		"votes = tally round\nexpect unanimous votes 1 quorum 1",
		"lead = await round any\nexpect lead == 1",
		"matches = await round count 1\nexpect matches == 1",
	} {
		if _, err := Play([]byte(src+tail+"\nexpect replied round == 1 and members round == 2\n"), ""); err != nil {
			t.Fatalf("%s: %v", tail, err)
		}
	}
	if _, err := Play([]byte(src+"await round all\n"), ""); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("all must fail if a member failed: %v", err)
	}
}
