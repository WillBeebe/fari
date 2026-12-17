package compiler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTier2VotingCompileAndErrors(t *testing.T) {
	base := `fari 2
spawn conductor
spawn choir[6] as singer
when singer receives <say> as msg
    if index == 0
        abstain
    else
        if index < 4
            reply <echo> "yes"
        else
            reply <refer> "no"
        end
    end
end
round = send conductor to choir <say> "vote"
votes = tally round within 5s
total_cast = count of votes
yes_votes = count of votes "yes"
word = "yes"
thresh = 2
solo = send conductor to choir[1] <say> "confirm"
heard = await solo
expect replied round == 6 and members round == 6
expect total_cast == 5 and yes_votes == 3
expect quorum votes 3 and quorum votes thresh
expect quorum votes "yes" 3 and quorum votes word thresh
expect quorum votes <01> 0 and quorum votes true 0
expect quorum votes (count of votes) and quorum votes "yes" (members round minus 3)
expect majority votes "yes" quorum 3 and majority votes word quorum thresh
expect not unanimous votes "yes" quorum 3 and not unanimous votes word quorum (replied round minus 3)
expect veto votes "no" and not veto votes "block"
if veto votes ("no") and count of votes "yes" plus count of votes "no" == 5 and count of votes "yes" > count of votes "no"
    rest
else
    fail "unexpected vote outcome"
end
`
	t.Run("positive_full", func(t *testing.T) {
		files, err := Generate([]byte(base))
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		if !files.Actors {
			t.Fatal("expected Actors=true")
		}
		goSrc := string(files.Go)
		for _, want := range []string{
			"s.TallyGroup(\"round\", time.Duration(5000000000))",
			"Kind: \"which\", Tokens: nil",
			"t_votes.Cast()",
			"t_votes.CountWord(",
			"t_votes.Quorum(",
			"t_votes.QuorumWord(",
			"t_votes.Majority(",
			"t_votes.Unanimous(",
			"t_votes.Veto(",
		} {
			if !strings.Contains(goSrc, want) {
				t.Errorf("generated Go missing %q", want)
			}
		}
		if !strings.Contains(string(files.Rust), "compile_error!") {
			t.Errorf("expected Rust compile_error! placeholder")
		}
	})

	t.Run("positive_branch_scoped_and_no_within", func(t *testing.T) {
		src := `fari 2
spawn conductor
spawn choir[4] as singer
when singer receives <say> as msg
    abstain
end
r1 = send conductor to choir <say> "go"
v1 = tally r1
if quorum v1 0 and not veto v1 "x"
    r2 = send conductor to choir <say> "again"
    v2 = tally r2
    expect count of v2 == 0 and members r1 == 4
else
    r3 = send conductor to choir <say> "again"
    v3 = tally r3
    expect replied r3 == 4
end
`
		if _, err := Generate([]byte(src)); err != nil {
			t.Fatalf("branch-scoped tally compile failed: %v", err)
		}
	})

	errCases := []struct {
		name string
		find string
		repl string
		want string
	}{
		// abstain errors
		{"abstain_with_string_arg", "abstain", `abstain "x"`, "abstain takes no arguments"},
		{"abstain_with_num_arg", "abstain", "abstain 1", "abstain takes no arguments"},
		{"abstain_with_parens", "abstain", "abstain()", "abstain takes no arguments"},
		{"abstain_outside_handler", "expect veto votes \"no\" and not veto votes \"block\"", "abstain", "only valid inside a when handler"},

		// tally errors
		{"tally_missing_bind", "votes = tally round within 5s", "tally round within 5s", "tally must bind a name"},
		{"tally_bad_lhs", "votes = tally round within 5s", "votes = tally", "expected ticket name after tally"},
		{"tally_unknown_ticket", "votes = tally round within 5s", "votes = tally missing", "unknown or consumed ticket"},
		{"tally_after_await", "votes = tally round within 5s", "await round all\nvotes = tally round", "unknown or consumed ticket"},
		{"tally_double_consume", "votes = tally round within 5s", "votes = tally round\nv2 = tally round", "unknown or consumed ticket"},
		{"tally_then_await", "votes = tally round within 5s", "votes = tally round\nawait round all", "unknown or consumed ticket"},
		{"tally_missing_consume", "expect replied round == 6", "r2 = send conductor to choir <say> \"x\"\nexpect replied round == 6", "missing await for r2"},
		{"tally_singleton_ticket", "heard = await solo", "bad = tally solo", "requires a group ticket"},
		{"tally_duplicate_name_ticket", "votes = tally round within 5s", "round = tally round", "duplicate or reserved tally name"},
		{"tally_reserved_name_index", "votes = tally round within 5s", "index = tally round", "duplicate or reserved tally name"},
		{"tally_duplicate_name_bind", "heard = await solo", "heard = await solo\nheard = tally missing", "duplicate or reserved tally name"},
		{"tally_within_zero", "within 5s", "within 0s", "positive"},
		{"tally_within_leading_zero", "within 5s", "within 05s", "duration"},
		{"tally_within_negative", "within 5s", "within -1s", "duration"},
		{"tally_within_bad_unit", "within 5s", "within 5x", "duration"},
		{"tally_within_plain_num", "within 5s", "within 5", "expected duration"},
		{"tally_within_overflow", "within 5s", "within 999999999999d", "overflows"},
		{"tally_trailing_token", "within 5s", "extra", "expected optional 'within DURATION'"},
		{"tally_pass_as_wire_word", `solo = send conductor to choir[1] <say> "confirm"`, `solo = send conductor to choir[1] <say> $votes`, "cannot pass vote tally"},
		{"tally_as_value_expr", "thresh = 2", "thresh = votes", "can only be used with quorum"},
		{"tally_empty_pred", "if veto votes (\"no\")", "if empty votes", "can only be used with quorum"},
		{"tally_branch_leak", "if veto votes (\"no\") and count of votes \"yes\" plus count of votes \"no\" == 5 and count of votes \"yes\" > count of votes \"no\"", "if true == true\n    r2 = send conductor to choir <say> \"x\"\n    v2 = tally r2\nend\nif quorum v2 1", "requires a tally binding"},

		// quorum errors
		{"quorum_missing_thresh", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes", "requires a threshold"},
		{"quorum_non_tally_ticket", "expect quorum votes 3 and quorum votes thresh", "expect quorum round 2", "requires a tally binding"},
		{"quorum_non_tally_word", "expect quorum votes 3 and quorum votes thresh", "expect quorum word 2", "requires a tally binding"},
		{"quorum_non_tally_missing", "expect quorum votes 3 and quorum votes thresh", "expect quorum missing 2", "requires a tally binding"},
		{"quorum_percent_unit", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes 50%", "requires plain number, got percent"},
		{"quorum_duration_unit", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes 5s", "requires plain number, got duration"},
		{"quorum_count_unit", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes 1k", "requires plain number, got count"},
		{"quorum_size_unit", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes 1KiB", "requires plain number, got size"},
		{"quorum_word_percent_unit", "expect quorum votes \"yes\" 3 and quorum votes word thresh", "expect quorum votes \"yes\" 2%", "requires plain number, got percent"},
		{"quorum_bool_thresh", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes true", "requires plain number, got bool"},
		{"quorum_text_thresh", "expect quorum votes 3 and quorum votes thresh", "expect quorum votes \"yes\"", "requires plain number, got text"},
		{"quorum_trailing_tok", "expect quorum votes \"yes\" 3 and quorum votes word thresh", "expect quorum votes \"yes\" 3 4", "unexpected"},
		{"quorum_in_handler", "if index == 0", "if quorum votes 1", "not valid inside a when handler"},

		// majority errors (Criterion 2: without quorum must be compile error)
		{"majority_missing_quorum", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\"", "requires a quorum clause"},
		{"majority_missing_quorum_with_num", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" 3", "requires a quorum clause"},
		{"majority_missing_quorum_before_and", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" and veto votes \"no\"", "requires a quorum clause"},
		{"majority_quorum_zero_lit", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" quorum 0", "at least 1"},
		{"majority_quorum_glyph_zero", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" quorum <00>", "at least 1"},
		{"majority_non_tally", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority round \"yes\" quorum 3", "requires a tally binding"},
		{"majority_quorum_percent", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" quorum 50%", "requires plain number, got percent"},
		{"majority_quorum_duration", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" quorum 2s", "requires plain number, got duration"},
		{"majority_quorum_text", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes \"yes\" quorum \"3\"", "requires plain number, got text"},
		{"majority_non_atom_parens", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes (\"yes\") quorum 3", "must be a literal or name"},
		{"majority_non_atom_expr", "expect majority votes \"yes\" quorum 3 and majority votes word quorum thresh", "expect majority votes replied round quorum 3", "must be a literal or name"},
		{"majority_in_handler", "if index == 0", "if majority votes \"yes\" quorum 1", "not valid inside a when handler"},

		// unanimous errors (Criterion 2: without quorum must be compile error)
		{"unanimous_missing_quorum", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\"", "requires a quorum clause"},
		{"unanimous_missing_quorum_with_num", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\" 3", "requires a quorum clause"},
		{"unanimous_missing_quorum_before_and", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\" and quorum votes 2", "requires a quorum clause"},
		{"unanimous_quorum_zero_lit", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\" quorum 0", "at least 1"},
		{"unanimous_quorum_glyph_zero", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\" quorum <00>", "at least 1"},
		{"unanimous_non_tally", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous heard \"yes\" quorum 2", "requires a tally binding"},
		{"unanimous_quorum_percent", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes \"yes\" quorum 10%", "requires plain number, got percent"},
		{"unanimous_non_atom_parens", "expect not unanimous votes \"yes\" quorum 3 and not unanimous votes word quorum (replied round minus 3)", "expect unanimous votes (\"yes\") quorum 2", "must be a literal or name"},
		{"unanimous_in_handler", "if index == 0", "if unanimous votes \"yes\" quorum 1", "not valid inside a when handler"},

		// veto errors
		{"veto_missing_word", "expect veto votes \"no\" and not veto votes \"block\"", "expect veto votes", "expected value expression"},
		{"veto_non_tally", "expect veto votes \"no\" and not veto votes \"block\"", "expect veto round \"no\"", "requires a tally binding"},
		{"veto_in_handler", "if index == 0", "if veto votes \"no\"", "not valid inside a when handler"},

		// count of tally errors
		{"count_of_ticket", "total_cast = count of votes", "total_cast = count of round", "not ticket"},
		{"count_of_non_tally_extra_arg", "expect total_cast == 5 and yes_votes == 3", "n2 = count of word \"yes\"\nexpect total_cast == 5 and yes_votes == 3", "unexpected"},
		{"count_of_numeric_err", "total_cast = count of votes", "total_cast = count of 5", "cannot inspect"},
		{"count_of_tally_extra_arg", "yes_votes = count of votes \"yes\"", "yes_votes = count of votes \"yes\" \"extra\"", "unexpected"},
		{"bool_ordered_cmp", "expect replied round == 6", "expect true < false", "numeric operands"},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(base, tc.find, tc.repl, 1)
			if src == base && tc.repl != tc.find {
				t.Fatalf("no-op replacement for %q", tc.find)
			}
			if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got err=%v, want substring %q", tc.name, err, tc.want)
			}
		})
	}

	// Reject voting keywords in non-actor Fari 2 programs and in fari 1 programs.
	nonActorAndV1 := []struct {
		name string
		src  string
	}{
		{"f1_tally", "fari 1\nspawn a\nspawn b\nwhen b receives <say> as m\nreply <echo> $m\nend\nr = send a to b <say><01>\nv = tally r\n"},
		{"f1_abstain", "fari 1\nspawn a\nspawn b\nwhen b receives <say> as m\nabstain\nend\nr = send a to b <say><01>\nawait r\n"},
		{"f1_quorum", "fari 1\nx = a <say><01>\nexpect quorum x 1\n"},
		{"f1_majority", "fari 1\nx = a <say><01>\nexpect majority x \"yes\" quorum 1\n"},
		{"f1_unanimous", "fari 1\nx = a <say><01>\nexpect unanimous x \"yes\" quorum 1\n"},
		{"f1_veto", "fari 1\nx = a <say><01>\nexpect veto x \"no\"\n"},
		{"stream_abstain", "fari 2\nabstain\nq = a <say> \"ok\"\n"},
		{"stream_tally", "fari 2\nv = tally q\nq = a <say> \"ok\"\n"},
		{"stream_quorum", "fari 2\nexpect quorum v 1\nq = a <say> \"ok\"\n"},
		{"stream_majority", "fari 2\nexpect majority v \"yes\" quorum 1\nq = a <say> \"ok\"\n"},
		{"stream_unanimous", "fari 2\nexpect unanimous v \"yes\" quorum 1\nq = a <say> \"ok\"\n"},
		{"stream_veto", "fari 2\nexpect veto v \"no\"\nq = a <say> \"ok\"\n"},
	}
	for _, tc := range nonActorAndV1 {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Generate([]byte(tc.src)); err == nil {
				t.Errorf("%s: expected compile error, got nil", tc.name)
			}
		})
	}

	// Paused pool member rejected by tally.
	pausedPool := `fari 2
supervisor s restarts 1
spawn conductor
spawn choir[2] as singer under s
when singer receives <say> as m
    abstain
end
pause choir[0]
r = send conductor to choir <say> "go"
v = tally r
`
	if _, err := Generate([]byte(pausedPool)); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("paused pool tally: got %v", err)
	}
}

func runCompiledActorGo(t *testing.T, goSrc []byte, extraArgs ...string) (string, error) {
	t.Helper()
	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mainPath := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(mainPath, goSrc, 0600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "-mod=readonly", mainPath}, extraArgs...)
	cmd := exec.Command("go", args...)
	cmd.Dir = wireDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func replaceCompiledReceive(t *testing.T, compiled []byte, newReceive string) []byte {
	t.Helper()
	src := string(compiled)
	start := strings.Index(src, "func receive(m actor.Incoming)")
	if start < 0 {
		t.Fatal("missing receive in generated Go")
	}
	relEnd := strings.Index(src[start:], "\n}\n")
	if relEnd < 0 {
		t.Fatal("missing end of receive in generated Go")
	}
	end := start + relEnd + len("\n}\n")
	head := src[:start]
	for _, imp := range []string{"errors", "time"} {
		quoted := "\t" + fmt.Sprintf("%q", imp) + "\n"
		if !strings.Contains(head, quoted) {
			head = strings.Replace(head, "\t\"os\"\n", quoted+"\t\"os\"\n", 1)
		}
	}
	return []byte(head + newReceive + "\n" + src[end:])
}

func TestTier2VotingExampleAndExecution(t *testing.T) {
	// Criterion 4: examples/vote.fari runs with 'faric run -target go' and prints expected outcome.
	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	examplePath, err := filepath.Abs(filepath.Join("..", "..", "examples", "vote.fari"))
	if err != nil {
		t.Fatal(err)
	}
	faricBin := filepath.Join(t.TempDir(), "faric")
	buildCmd := exec.Command("go", "build", "-mod=readonly", "-o", faricBin, "./cmd/faric")
	buildCmd.Dir = wireDir
	buildCmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build faric: %v\n%s", err, out)
	}

	runDefault := exec.Command(faricBin, "run", "-target", "go", examplePath)
	runDefault.Env = append(os.Environ(), "FARI_WIRE="+wireDir, "GOWORK=off")
	outDefault, err := runDefault.CombinedOutput()
	if err != nil {
		t.Fatalf("faric run -target go examples/vote.fari failed: %v\n%s", err, outDefault)
	}
	gotDefault := string(outDefault)
	for _, want := range []string{"<which>", "panel[0]", "panel[1]", "6 actors  6 exchanges  12 verified frames"} {
		if !strings.Contains(gotDefault, want) {
			t.Errorf("examples/vote.fari default output missing %q:\n%s", want, gotDefault)
		}
	}

	runText := exec.Command(faricBin, "run", "-target", "go", examplePath, "-text")
	runText.Env = append(os.Environ(), "FARI_WIRE="+wireDir, "GOWORK=off")
	outText, err := runText.CombinedOutput()
	if err != nil {
		t.Fatalf("faric run -target go examples/vote.fari -text failed: %v\n%s", err, outText)
	}
	if !strings.Contains(string(outText), "passed") || !strings.Contains(string(outText), "yes") {
		t.Errorf("examples/vote.fari -text output unexpected:\n%s", outText)
	}

	// Criterion 3 (compiled script with mixed abstain/late/fail members):
	// Compile real Fari 2 voting script and execute its generated program() with
	// a handler harness simulating index 0 = abstain, index 1 = late (>250ms),
	// index 2 = fail (error), indices 3..5 = substantive replies.
	mixedScript := `fari 2
spawn conductor
spawn panel[6] as voter
when voter receives <say> as prompt
    abstain
end
round = send conductor to panel <say> "decide"
votes = tally round within 250ms
expect replied round == 4 and members round == 6
expect count of votes == 3 and count of votes "yes" == 2 and count of votes "no" == 1
expect quorum votes 3 and not quorum votes 4
expect quorum votes "yes" 2 and not quorum votes "yes" 3
expect majority votes "yes" quorum 3 and not majority votes "no" quorum 1
expect not unanimous votes "yes" quorum 1
expect veto votes "no" and not veto votes "block"
confirm = send conductor to panel[3] <say> "ok"
await confirm
`
	compiled, err := Compile([]byte(mixedScript))
	if err != nil {
		t.Fatalf("compile mixed script: %v", err)
	}
	harness := replaceCompiledReceive(t, compiled, `func receive(m actor.Incoming) (actor.Reply, error) {
	switch m.Index {
	case 0:
		return actor.Reply{Kind: "which", Tokens: nil, Line: 5}, nil
	case 1:
		time.Sleep(600 * time.Millisecond)
		return actor.Reply{Kind: "echo", Tokens: []uint16{7, 9, 6, 5, 7, 3}, Line: 6}, nil
	case 2:
		return actor.Reply{}, errors.New("boom")
	case 3, 4:
		return actor.Reply{Kind: "echo", Tokens: []uint16{7, 9, 6, 5, 7, 3}, Line: 7}, nil
	default:
		return actor.Reply{Kind: "refer", Tokens: []uint16{6, 14, 6, 15}, Line: 8}, nil
	}
}`)
	if out, err := runCompiledActorGo(t, harness); err != nil {
		t.Fatalf("mixed pool generated program failed: %v\n%s", err, out)
	}

	// Same mixed pool (1 abstain, 1 late, 1 fail, 3 vote "ok") -> unanimous passes over V=3.
	unanimousMixed := `fari 2
spawn conductor
spawn panel[6] as voter
when voter receives <say> as prompt
    abstain
end
round = send conductor to panel <say> "decide"
votes = tally round within 250ms
expect replied round == 4 and members round == 6 and count of votes == 3
expect unanimous votes "ok" quorum 3 and majority votes "ok" quorum 3
expect not unanimous votes "ok" quorum 4 and not veto votes "block"
confirm = send conductor to panel[3] <say> "done"
await confirm
`
	compUnan, err := Compile([]byte(unanimousMixed))
	if err != nil {
		t.Fatalf("compile unanimousMixed: %v", err)
	}
	harness2 := replaceCompiledReceive(t, compUnan, `func receive(m actor.Incoming) (actor.Reply, error) {
	switch m.Index {
	case 0:
		return actor.Reply{Kind: "which", Tokens: nil, Line: 5}, nil
	case 1:
		time.Sleep(600 * time.Millisecond)
		return actor.Reply{Kind: "echo", Tokens: []uint16{6, 2, 6, 1, 6, 4}, Line: 6}, nil
	case 2:
		return actor.Reply{}, errors.New("boom")
	default:
		return actor.Reply{Kind: "echo", Tokens: []uint16{6, 15, 6, 11}, Line: 7}, nil
	}
}`)
	if out, err := runCompiledActorGo(t, harness2); err != nil {
		t.Fatalf("unanimous mixed pool generated program failed: %v\n%s", err, out)
	}

	// Runtime fail-closed checks: dynamic quorum 0 and non-uint64 threshold.
	failClosedCases := []struct {
		name string
		src  string
		want string
	}{
		{
			"dynamic_majority_quorum_zero",
			`fari 2
spawn c
spawn p[2] as v
when v receives <say> as m
    reply <echo> "yes"
end
z = 0
r = send c to p <say> "go"
vt = tally r
if majority vt "yes" quorum z
    rest
else
    rest
end
`,
			"majority quorum must be at least 1",
		},
		{
			"dynamic_unanimous_quorum_zero",
			`fari 2
spawn c
spawn p[2] as v
when v receives <say> as m
    reply <echo> "yes"
end
z = 0
r = send c to p <say> "go"
vt = tally r
if unanimous vt "yes" quorum z
    rest
else
    rest
end
`,
			"unanimous quorum must be at least 1",
		},
		{
			"dynamic_quorum_non_uint64",
			`fari 2
spawn c
spawn p[2] as v
when v receives <say> as m
    reply <echo> <00><01>
end
s = send c to p[0] <say> "go"
bad = await s
r = send c to p <say> "go"
vt = tally r
if quorum vt bad
    rest
else
    rest
end
`,
			"canonical unsigned integer",
		},
		{
			"dynamic_majority_non_uint64",
			`fari 2
spawn c
spawn p[2] as v
when v receives <say> as m
    reply <echo> <00><01>
end
s = send c to p[0] <say> "go"
bad = await s
r = send c to p <say> "go"
vt = tally r
if majority vt "yes" quorum bad
    rest
else
    rest
end
`,
			"canonical unsigned integer",
		},
		{
			"all_abstain_fails_majority_and_unanimous",
			`fari 2
spawn c
spawn p[3] as v
when v receives <say> as m
    abstain
end
r = send c to p <say> "go"
vt = tally r
expect replied r == 3 and count of vt == 0
expect quorum vt 0 and not quorum vt 1
expect not majority vt "yes" quorum 1
expect not unanimous vt "yes" quorum 1
expect not veto vt "yes"
`,
			"",
		},
	}
	for _, tc := range failClosedCases {
		t.Run(tc.name, func(t *testing.T) {
			goSrc, err := Compile([]byte(tc.src))
			if err != nil {
				t.Fatalf("compile failed: %v", err)
			}
			out, runErr := runCompiledActorGo(t, goSrc)
			if tc.want == "" {
				if runErr != nil {
					t.Fatalf("expected success, got %v\n%s", runErr, out)
				}
				return
			}
			if runErr == nil {
				t.Fatalf("expected runtime error %q, succeeded:\n%s", tc.want, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("expected runtime error %q, got:\n%s", tc.want, out)
			}
		})
	}
	_ = fmt.Sprintf("")
}
