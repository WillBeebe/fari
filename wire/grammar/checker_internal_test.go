package grammar

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
)

func TestJoinRollbackOnJoinEntryPolicyError(t *testing.T) {
	hex := func(n int) string { return fmt.Sprintf("%064x", n) }

	base := NewCheckerV1()
	idSayA, idSayB := hex(1), hex(2)
	idQ1, idQ2 := hex(3), hex(4)
	idClarify1, idClarify2 := hex(5), hex(6)
	idExtra1, idExtra2 := hex(7), hex(8)

	for _, step := range []struct {
		from, kind string
		n          int
		reply, id  string
	}{
		{"a", "say", 1, "", idSayA},
		{"b", "say", 1, "", idSayB},
		{"b", "which", 0, idSayA, idQ1},
		{"a", "which", 0, idSayB, idQ2},
	} {
		if err := base.Accept(step.from, step.kind, step.n, step.reply, step.id); err != nil {
			t.Fatalf("setup base.Accept: %v", err)
		}
	}

	left := base.Clone()
	right := base.Clone()
	for _, step := range []struct {
		from, kind string
		n          int
		reply, id  string
	}{
		{"a", "clarify", 1, idQ1, idClarify1},
		{"b", "clarify", 1, idQ2, idClarify2},
		{"a", "say", 1, "", idExtra1},
		{"b", "say", 1, "", idExtra2},
	} {
		if err := right.Accept(step.from, step.kind, step.n, step.reply, step.id); err != nil {
			t.Fatalf("setup right.Accept: %v", err)
		}
	}

	policyErr := errors.New("injected join entry policy error")
	prev := joinEntryPolicy
	t.Cleanup(func() { joinEntryPolicy = prev })

	var sawMark, sawAdd bool
	joinEntryPolicy = func(inSelf, sameSenderAndKind, selfAnswered, otherAnswered bool) (JoinEntryAction, error) {
		if sawMark && sawAdd {
			return 0, policyErr
		}
		act, err := prev(inSelf, sameSenderAndKind, selfAnswered, otherAnswered)
		if err != nil {
			return 0, err
		}
		switch act {
		case JoinEntryActionJoinMarkAnswered:
			sawMark = true
		case JoinEntryActionJoinAddEntry:
			sawAdd = true
		}
		return act, nil
	}

	err := left.Join(right)
	if !errors.Is(err, policyErr) {
		t.Fatalf("Join error = %v, want %v", err, policyErr)
	}
	if !sawMark || !sawAdd {
		t.Fatalf("expected both mark and add mutations before injected error (sawMark=%v sawAdd=%v)", sawMark, sawAdd)
	}
	if !maps.Equal(left.seen, base.seen) {
		t.Fatalf("left.seen not rolled back: got %+v, want %+v", left.seen, base.seen)
	}
	if err := left.Accept("a", "clarify", 1, idQ1, hex(101)); err != nil {
		t.Fatalf("expected %s to remain unanswered after rollback: %v", idQ1, err)
	}
	if err := left.Accept("b", "clarify", 1, idQ2, hex(102)); err != nil {
		t.Fatalf("expected %s to remain unanswered after rollback: %v", idQ2, err)
	}
	for _, missing := range []string{idExtra1, idExtra2} {
		if err := left.Check("b", "echo", 0, missing); err == nil || !strings.Contains(err.Error(), "unknown reference") {
			t.Fatalf("expected %s not added after rollback, got %v", missing, err)
		}
	}
}
