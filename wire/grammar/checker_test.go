package grammar_test

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
)

func hexID(n int) string {
	return fmt.Sprintf("%064x", n)
}

func TestStreamPolicyGeneratedUpToDate(t *testing.T) {
	src, err := os.ReadFile("stream_policy.fari")
	if err != nil {
		t.Fatalf("read stream_policy.fari: %v", err)
	}
	want, err := compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: "grammar"})
	if err != nil {
		t.Fatalf("CompileGoLibrary(stream_policy.fari): %v", err)
	}
	got, err := os.ReadFile("stream_policy_gen.go")
	if err != nil {
		t.Fatalf("read stream_policy_gen.go: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("stream_policy_gen.go differs from compiler.CompileGoLibrary(stream_policy.fari)")
	}
}

func TestStreamPolicyGenStdlibOnly(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "stream_policy_gen.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse stream_policy_gen.go: %v", err)
	}
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(path, ".") {
			t.Fatalf("stream_policy_gen.go imports non-stdlib package %q", path)
		}
	}
}

func TestGeneratedPolicyBoundaryValidation(t *testing.T) {
	if grammar.Sender(0).IsValid() || grammar.Sender(99).IsValid() {
		t.Fatal("invalid Sender tag reported valid")
	}
	if grammar.FrameKind(0).IsValid() || grammar.FrameKind(99).IsValid() {
		t.Fatal("invalid FrameKind tag reported valid")
	}
	if grammar.RefStatus(0).IsValid() || grammar.RefStatus(99).IsValid() {
		t.Fatal("invalid RefStatus tag reported valid")
	}
	if _, err := grammar.NewCheckInput(0, grammar.FrameKindSay, true, 1, 256, true, grammar.RefStatusRefNone, grammar.FrameKindUnknownKind, false, false, false, false); err == nil {
		t.Fatal("expected error for zero Sender")
	}
	if _, err := grammar.CheckFrame(grammar.CheckInput{}); err == nil {
		t.Fatal("expected error for zero CheckInput")
	}
	if _, err := grammar.AdvanceEffect(0); err == nil {
		t.Fatal("expected error for zero FrameKind in AdvanceEffect")
	}
	if _, err := grammar.IsValidSender(0); err == nil {
		t.Fatal("expected error for zero Sender in IsValidSender")
	}
	if _, err := grammar.IsMultipartKind(0); err == nil {
		t.Fatal("expected error for zero FrameKind in IsMultipartKind")
	}
	if _, err := grammar.IsUncitableRefKind(0); err == nil {
		t.Fatal("expected error for zero FrameKind in IsUncitableRefKind")
	}

	if ok, err := grammar.IsMultipartKind(grammar.FrameKindPart); err != nil || !ok {
		t.Fatalf("IsMultipartKind(Part) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := grammar.IsMultipartKind(grammar.FrameKindSay); err != nil || ok {
		t.Fatalf("IsMultipartKind(Say) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := grammar.IsUncitableRefKind(grammar.FrameKindCancel); err != nil || !ok {
		t.Fatalf("IsUncitableRefKind(Cancel) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := grammar.IsUncitableRefKind(grammar.FrameKindEnd); err != nil || ok {
		t.Fatalf("IsUncitableRefKind(End) = (%v, %v), want (false, nil)", ok, err)
	}
	if eff, err := grammar.AdvanceEffect(grammar.FrameKindClarify); err != nil || eff != grammar.TransitionEffectMarkRefAnswered {
		t.Fatalf("AdvanceEffect(Clarify) = (%v, %v), want MarkRefAnswered", eff, err)
	}
	if fin, err := grammar.CheckFinish(true); err != nil || fin != grammar.FinishOutcomeFinishUnfinishedStream {
		t.Fatalf("CheckFinish(true) = (%v, %v), want FinishUnfinishedStream", fin, err)
	}
	if pre, err := grammar.CheckJoinPreconditions(false, false, true); err != nil || pre != grammar.JoinPrecheckJoinAllow {
		t.Fatalf("CheckJoinPreconditions(false,false,true) = (%v, %v), want JoinAllow", pre, err)
	}
	if act, err := grammar.JoinEntryPolicy(true, true, false, true); err != nil || act != grammar.JoinEntryActionJoinMarkAnswered {
		t.Fatalf("JoinEntryPolicy = (%v, %v), want JoinMarkAnswered", act, err)
	}
}

type refRecord struct {
	sender, kind string
	answered     bool
}

type refFragment struct {
	tail string
	size int
}

// referenceChecker mirrors the original pure Go grammar.Checker implementation
// as a differential oracle for all exported methods and error messages.
type referenceChecker struct {
	seen    map[string]refRecord
	pending map[string]refFragment
	lim     *limits.Limits
}

func (c *referenceChecker) bounds() *limits.Limits {
	if c.lim == nil {
		return &limits.V0
	}
	return c.lim
}

func (c *referenceChecker) clone() referenceChecker {
	var seen map[string]refRecord
	if len(c.seen) > 0 {
		seen = maps.Clone(c.seen)
	}
	var pending map[string]refFragment
	if len(c.pending) > 0 {
		pending = maps.Clone(c.pending)
	}
	return referenceChecker{seen: seen, pending: pending, lim: c.lim}
}

func (c *referenceChecker) retain(keep map[string]bool) {
	for id := range c.seen {
		if !keep[id] {
			delete(c.seen, id)
		}
	}
}

func (c *referenceChecker) join(other referenceChecker) error {
	if len(c.pending) != 0 || len(other.pending) != 0 {
		return errors.New("cannot join checkers with unfinished streams")
	}
	bc, bo := c.bounds(), other.bounds()
	if bc != bo && *bc != *bo {
		return errors.New("cannot join checkers with mismatched limits")
	}
	if len(other.seen) == 0 {
		return nil
	}
	if len(c.seen) == 0 {
		c.seen = maps.Clone(other.seen)
		return nil
	}
	type undoEntry struct {
		id    string
		added bool
	}
	var undo []undoEntry
	for id, ref := range other.seen {
		if cur, ok := c.seen[id]; ok {
			if cur.sender != ref.sender || cur.kind != ref.kind {
				for _, u := range undo {
					if u.added {
						delete(c.seen, u.id)
					} else {
						prev := c.seen[u.id]
						prev.answered = false
						c.seen[u.id] = prev
					}
				}
				return errors.New("cannot join checkers with conflicting frame history")
			}
			if !cur.answered && ref.answered {
				cur.answered = true
				c.seen[id] = cur
				undo = append(undo, undoEntry{id: id})
			}
		} else {
			c.seen[id] = ref
			undo = append(undo, undoEntry{id: id, added: true})
		}
	}
	return nil
}

func refIsHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c-'0' > 9 && (c|0x20)-'a' > 5 {
			return false
		}
	}
	return true
}

func (c *referenceChecker) check(from, kind string, n int, replyTo string) error {
	lim := c.bounds()
	if (from != "a" && from != "b") || n < 0 || n > lim.FrameSymbols {
		return errors.New("invalid frame")
	}
	var ref refRecord
	var found bool
	if replyTo != "" {
		if !refIsHex64(replyTo) {
			return errors.New("invalid frame")
		}
		ref, found = c.seen[replyTo]
		if !found {
			return errors.New("unknown reference in this circuit")
		}
	}
	var p refFragment
	var open bool
	if len(c.pending) > 0 {
		p, open = c.pending[from]
	}

	if kind == "part" || kind == "end" || kind == "cancel" {
		if !open && kind != "part" {
			return errors.New("no pending stream for this sender")
		}
		if open && replyTo != p.tail {
			return errors.New("expected the latest part from this sender")
		}
		if p.size+n > lim.StreamSymbols {
			return fmt.Errorf("stream exceeds %d tokens", lim.StreamSymbols)
		}
		if kind == "cancel" && n > 0 {
			return errors.New("cancel carries no tokens")
		}
		if kind == "part" && n == 0 {
			return errors.New("empty part")
		}
		if open {
			return nil
		}
	}
	if ref.kind == "part" || ref.kind == "cancel" {
		return errors.New("cannot cite unfinished or cancelled speech")
	}
	switch kind {
	case "say", "teach", "part":
		if n == 0 {
			return errors.New("empty utterance")
		}
	case "refer", "echo":
		if !found {
			return errors.New("missing reference")
		}
	case "which":
		if !found || ref.sender == from || ref.kind == "which" {
			return errors.New("which must cite a peer utterance")
		}
	case "clarify":
		if ref.kind != "which" || ref.sender == from || ref.answered || n == 0 {
			return errors.New("clarify must answer a pending peer question with tokens")
		}
	default:
		return errors.New("unknown Fari frame kind")
	}
	return nil
}

func (c *referenceChecker) accept(from, kind string, count int, replyTo, id string) error {
	if !refIsHex64(id) {
		return errors.New("invalid frame ID")
	}
	if _, ok := c.seen[id]; ok {
		return errors.New("duplicate frame ID")
	}
	if err := c.check(from, kind, count, replyTo); err != nil {
		return err
	}
	if c.seen == nil {
		c.seen = make(map[string]refRecord)
	}
	c.seen[id] = refRecord{sender: from, kind: kind}
	switch kind {
	case "part":
		if c.pending == nil {
			c.pending = make(map[string]refFragment)
		}
		c.pending[from] = refFragment{id, c.pending[from].size + count}
	case "end", "cancel":
		delete(c.pending, from)
	case "clarify":
		q := c.seen[replyTo]
		q.answered = true
		c.seen[replyTo] = q
	}
	return nil
}

func (c *referenceChecker) finish() error {
	if len(c.pending) != 0 {
		return errors.New("unfinished stream requires end or cancel")
	}
	return nil
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestCheckerCheckExhaustivePrecedenceParity(t *testing.T) {
	c := grammar.NewCheckerV1()
	refC := referenceChecker{lim: &limits.V1}

	idSayA := hexID(1)
	idSayB := hexID(2)
	idWhichB := hexID(3)
	idWhichAnswered := hexID(4)
	idClarify := hexID(5)
	idCancelB := hexID(6)
	idPartB := hexID(7)
	idPartA := hexID(8)

	steps := []struct {
		from, kind string
		n          int
		reply, id  string
	}{
		{"a", "say", 2, "", idSayA},
		{"b", "say", 2, "", idSayB},
		{"b", "which", 0, idSayA, idWhichB},
		{"a", "which", 0, idSayB, idWhichAnswered},
		{"b", "clarify", 1, idWhichAnswered, idClarify},
		{"b", "part", 3, "", hexID(100)},
		{"b", "cancel", 0, hexID(100), idCancelB},
		{"b", "part", 3, "", idPartB},
		{"a", "part", 4, "", idPartA},
	}
	for _, st := range steps {
		if err := c.Accept(st.from, st.kind, st.n, st.reply, st.id); err != nil {
			t.Fatalf("setup c.Accept(%+v): %v", st, err)
		}
		if err := refC.accept(st.from, st.kind, st.n, st.reply, st.id); err != nil {
			t.Fatalf("setup refC.accept(%+v): %v", st, err)
		}
	}

	senders := []string{"a", "b", "c", ""}
	kinds := []string{"say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel", "bogus", ""}
	counts := []int{-1, 0, 1, limits.FrameV1, limits.FrameV1 + 1}
	refs := []string{"", "not-hex", hexID(9999), idSayA, idSayB, idWhichB, idWhichAnswered, idClarify, idCancelB, idPartB, idPartA}

	for _, from := range senders {
		for _, kind := range kinds {
			for _, n := range counts {
				for _, ref := range refs {
					got := c.Check(from, kind, n, ref)
					want := refC.check(from, kind, n, ref)
					if errText(got) != errText(want) {
						t.Fatalf("Check(%q, %q, %d, %q) = %q, want %q", from, kind, n, ref, errText(got), errText(want))
					}
				}
			}
		}
	}
}

func TestCheckerRandomizedParityV0AndV1(t *testing.T) {
	acts := []string{"say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel", "unknown"}
	senders := []string{"a", "b", "x"}

	for _, v1 := range []bool{false, true} {
		name := "v0"
		lim := limits.V0
		if v1 {
			name = "v1"
			lim = limits.V1
		}
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(100 + int64(lim.FrameSymbols)))
			for seq := 0; seq < 100; seq++ {
				var c grammar.Checker
				var refC referenceChecker
				if v1 {
					c = grammar.NewCheckerV1()
					refC = referenceChecker{lim: &limits.V1}
				}
				var admitted []string
				nextID := 1
				for step := 0; step < 40; step++ {
					if step > 0 && step%12 == 0 {
						cClone := c.Clone()
						rClone := refC.clone()
						gotJ := c.Join(cClone)
						wantJ := refC.join(rClone)
						if errText(gotJ) != errText(wantJ) {
							t.Fatalf("seq %d step %d Join mismatch: got=%q want=%q", seq, step, errText(gotJ), errText(wantJ))
						}
					}

					from := senders[rng.Intn(len(senders))]
					kind := acts[rng.Intn(len(acts))]
					var n int
					switch rng.Intn(7) {
					case 0:
						n = -1
					case 1:
						n = 0
					case 2:
						n = 1
					case 3:
						n = lim.FrameSymbols
					case 4:
						n = lim.FrameSymbols + 1
					case 5:
						if p, ok := refC.pending[from]; ok {
							rem := lim.StreamSymbols - p.size
							if rem >= 0 && rem <= lim.FrameSymbols {
								n = rem + rng.Intn(2)
							} else {
								n = lim.FrameSymbols
							}
						} else {
							n = 1 + rng.Intn(8)
						}
					default:
						n = 1 + rng.Intn(16)
					}
					var ref string
					switch rng.Intn(5) {
					case 0:
						ref = ""
					case 1:
						ref = "bad"
					case 2:
						ref = hexID(888888)
					case 3:
						if p, ok := refC.pending[from]; ok {
							ref = p.tail
						} else if len(admitted) > 0 {
							ref = admitted[rng.Intn(len(admitted))]
						}
					case 4:
						if len(admitted) > 0 {
							ref = admitted[rng.Intn(len(admitted))]
						}
					}

					wantChk := refC.check(from, kind, n, ref)
					gotChk := c.Check(from, kind, n, ref)
					if errText(gotChk) != errText(wantChk) {
						t.Fatalf("seq %d step %d Check(%q, %q, %d, %q) = %q, want %q",
							seq, step, from, kind, n, ref, errText(gotChk), errText(wantChk))
					}

					id := hexID(nextID)
					nextID++
					gotAcc := c.Accept(from, kind, n, ref, id)
					wantAcc := refC.accept(from, kind, n, ref, id)
					if errText(gotAcc) != errText(wantAcc) {
						t.Fatalf("seq %d step %d Accept(%q, %q, %d, %q) = %q, want %q",
							seq, step, from, kind, n, ref, errText(gotAcc), errText(wantAcc))
					}
					if gotAcc == nil {
						admitted = append(admitted, id)
					}
				}
				if errText(c.Finish()) != errText(refC.finish()) {
					t.Fatalf("seq %d Finish mismatch: got=%q want=%q", seq, errText(c.Finish()), errText(refC.finish()))
				}
			}
		})
	}
}

func TestCheckerLifecycleCloneRetainJoinAndVerify(t *testing.T) {
	var v0 grammar.Checker
	if v0.Limits() != limits.V0 {
		t.Fatalf("zero Checker Limits() = %+v, want V0", v0.Limits())
	}
	v1 := grammar.NewCheckerV1()
	if v1.Limits() != limits.V1 {
		t.Fatalf("NewCheckerV1().Limits() = %+v, want V1", v1.Limits())
	}

	// AcceptVerified checks id, duplicates, and verify callback before advancing.
	if err := v1.Accept("a", "say", 1, "", "short"); err == nil || !strings.Contains(err.Error(), "invalid frame ID") {
		t.Fatalf("expected invalid frame ID, got %v", err)
	}
	called := false
	if err := v1.AcceptVerified("a", "say", 0, "", hexID(1), func() error {
		called = true
		return nil
	}); err == nil || called {
		t.Fatalf("verify callback ran or succeeded on empty say: called=%v err=%v", called, err)
	}
	if err := v1.AcceptVerified("a", "say", 1, "", hexID(1), func() error {
		return errors.New("sig failed")
	}); err == nil {
		t.Fatal("failed verify succeeded")
	}
	// Failed verify must not have recorded hexID(1).
	if err := v1.Accept("a", "say", 1, "", hexID(1)); err != nil {
		t.Fatalf("Accept after failed verify failed: %v", err)
	}
	if err := v1.Accept("b", "say", 1, "", hexID(1)); err == nil || !strings.Contains(err.Error(), "duplicate frame ID") {
		t.Fatalf("expected duplicate frame ID, got %v", err)
	}

	// Unfinished stream blocks Finish and Join; Clone keeps independent state.
	left := v1.Clone()
	right := v1.Clone()
	if err := left.Accept("b", "which", 0, hexID(1), hexID(2)); err != nil {
		t.Fatal(err)
	}
	if err := right.Accept("b", "which", 0, hexID(1), hexID(2)); err != nil {
		t.Fatal(err)
	}
	if err := right.Accept("a", "clarify", 1, hexID(2), hexID(3)); err != nil {
		t.Fatal(err)
	}

	// Conflict on shared ID rolls back earlier answered update and added entries.
	conflict := v1.Clone()
	if err := conflict.Accept("b", "which", 0, hexID(1), hexID(2)); err != nil {
		t.Fatal(err)
	}
	if err := conflict.Accept("a", "clarify", 1, hexID(2), hexID(3)); err != nil {
		t.Fatal(err)
	}
	// Introduce conflicting ID hexID(4) with different sender across left & conflict.
	if err := left.Accept("a", "say", 1, "", hexID(4)); err != nil {
		t.Fatal(err)
	}
	if err := conflict.Accept("b", "say", 1, "", hexID(4)); err != nil {
		t.Fatal(err)
	}
	if err := left.Join(conflict); err == nil || !strings.Contains(err.Error(), "conflicting frame history") {
		t.Fatalf("expected conflict error, got %v", err)
	}
	// Rollback preserved unanswered status of hexID(2) and did not add hexID(3).
	if err := left.Accept("a", "clarify", 1, hexID(2), hexID(5)); err != nil {
		t.Fatalf("expected hexID(2) to remain unanswered after rolled-back Join, got %v", err)
	}
	if err := left.Check("b", "echo", 0, hexID(3)); err == nil || !strings.Contains(err.Error(), "unknown reference") {
		t.Fatalf("expected hexID(3) not added on rolled-back Join, got %v", err)
	}

	// Clean Join OR-merges answered state and disjoint entries.
	leftClean := v1.Clone()
	if err := leftClean.Accept("b", "which", 0, hexID(1), hexID(2)); err != nil {
		t.Fatal(err)
	}
	if err := leftClean.Join(right); err != nil {
		t.Fatalf("Join(right): %v", err)
	}
	if err := leftClean.Accept("a", "clarify", 1, hexID(2), hexID(6)); err == nil {
		t.Fatal("expected hexID(2) to be marked answered after clean Join")
	}
	if err := leftClean.Check("b", "echo", 0, hexID(3)); err != nil {
		t.Fatalf("expected hexID(3) present after clean Join, got %v", err)
	}

	// Unfinished stream & mismatched limits rejections.
	if err := leftClean.Join(v0); err == nil || !strings.Contains(err.Error(), "mismatched limits") {
		t.Fatalf("expected mismatched limits error, got %v", err)
	}
	if err := leftClean.Accept("a", "part", 1, "", hexID(7)); err != nil {
		t.Fatal(err)
	}
	if err := leftClean.Finish(); err == nil || !strings.Contains(err.Error(), "unfinished stream") {
		t.Fatalf("expected Finish error on open part, got %v", err)
	}
	if err := v1.Join(leftClean); err == nil || !strings.Contains(err.Error(), "unfinished streams") {
		t.Fatalf("expected unfinished streams Join error, got %v", err)
	}

	// Retain keeps only specified IDs.
	leftClean.Retain(map[string]bool{hexID(1): true})
	if err := leftClean.Check("b", "echo", 0, hexID(1)); err != nil {
		t.Fatalf("retained hexID(1) missing: %v", err)
	}
	if err := leftClean.Check("b", "echo", 0, hexID(3)); err == nil || !strings.Contains(err.Error(), "unknown reference") {
		t.Fatalf("unretained hexID(3) still present: %v", err)
	}
}
