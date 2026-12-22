package sessions_test

import (
	"context"
	"math"
	"strconv"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Use the public Go API as the boundary. These oracles are independent of the
// generated choices and cover concurrent reasons for rejection.
func TestRecordingDecisions(t *testing.T) {
	for bits := range 32 {
		p := sessions.RecordingPrefs{Enabled: bits&1 != 0, Instructions: bits&2 != 0, PrivateExchanges: bits&4 != 0}
		f := sessions.RecordingFacts{OwnerBound: bits&8 != 0, PrivateTurn: bits&16 != 0}
		want := sessions.CaptureDecision{Facts: f}
		switch {
		case !p.Enabled:
			want.Reason = "recording disabled"
		case !f.OwnerBound:
			want.Reason = "owner not bound"
		case f.PrivateTurn && !p.PrivateExchanges:
			want.Reason = "private exchanges excluded"
		default:
			want.Allowed, want.Reason = true, "granted"
		}
		if got := sessions.DecideRecording(p, f); got != want {
			t.Fatalf("prefs=%+v facts=%+v got %+v, want %+v", p, f, got, want)
		}
	}
}

func TestRecordingTransitions(t *testing.T) {
	span := spec.Span{File: "policy.fari"}
	for bits := range 32 {
		owner := &sessions.OwnerHandle{Scope: "here", Active: bits&1 != 0}
		start := &sessions.StartToken{Scope: "here", Consumed: bits&2 != 0}
		if bits&4 != 0 {
			start.Scope = "elsewhere"
		}
		if bits&8 != 0 {
			start = nil
		}
		grant := sessions.CaptureDecision{Allowed: bits&16 != 0}
		writer, d := sessions.OpenRecording(owner, start, grant, span)
		var want spec.DiagCode
		switch {
		case !grant.Allowed || !owner.Active || start == nil:
			want = spec.ErrAuth
		case bits&2 != 0:
			want = spec.ErrUse
		case bits&4 != 0:
			want = spec.ErrScope
		}
		if want != "" {
			if writer != nil || d == nil || d.Code != want || d.Span != span || (start != nil && start.Consumed != (bits&2 != 0)) {
				t.Fatalf("bits=%05b got writer=%v diag=%v start=%v, want %s without consuming", bits, writer, d, start, want)
			}
		} else if writer == nil || d != nil || !start.Consumed {
			t.Fatalf("bits=%05b failed to consume valid gesture: %v", bits, d)
		}
	}

	for bits := range 8 {
		owner := &sessions.OwnerHandle{Scope: "here", Active: true}
		writer, d := sessions.OpenRecording(owner, &sessions.StartToken{Scope: "here"}, sessions.CaptureDecision{Allowed: true}, span)
		if d != nil {
			t.Fatal(d)
		}
		owner.Active = bits&1 != 0
		verified := bits&2 != 0
		scope := spec.ScopeID("here")
		if bits&4 != 0 {
			scope = "elsewhere"
		}
		ok, count, d := writer.Append(scope, verified, "entry", span)
		switch {
		case !owner.Active:
			if d != nil || !writer.Interrupted || writer.Open {
				t.Fatalf("bits=%03b owner loss should interrupt first: %+v, %v", bits, writer, d)
			}
		case !verified:
			wantDiag(t, d, spec.ErrAuth)
		case scope != owner.Scope:
			wantDiag(t, d, spec.ErrScope)
		case d != nil || !ok || count != 1:
			t.Fatalf("valid event rejected: %+v, %v", writer, d)
		}
		if ok != (bits == 3) || count != len(writer.Events) || (!ok && count != 0) {
			t.Fatalf("bits=%03b unexpected write: ok=%v count=%d events=%v", bits, ok, count, writer.Events)
		}
		sealed, n, d := writer.Finish(span)
		if d != nil || sealed != owner.Active || n != count || writer.Partial == sealed || writer.Sealed != sealed {
			t.Fatalf("bits=%03b invalid final state: %+v, %v", bits, writer, d)
		}
		_, _, d = writer.Finish(span)
		wantDiag(t, d, spec.ErrUse)
	}
}

func TestMemoryAdmissionPriority(t *testing.T) {
	span := spec.Span{File: "policy.fari"}
	word := sessions.TimelineWord{Glyphs: []uint16{0, 15}}
	wrong := &spec.TPermit{Kind: "WritePermit", Scope: "there"}
	for _, tc := range []struct {
		prov   sessions.PayloadProvenance
		conf   uint64
		permit *spec.TPermit
		code   spec.DiagCode
	}{
		{sessions.ProvenanceDecodedWAV, 101, wrong, spec.ErrAuth},
		{sessions.ProvenanceVerifiedLive, 101, wrong, spec.ErrBound},
		{sessions.ProvenanceVerifiedLive, math.MaxUint64, nil, spec.ErrBound},
		{sessions.ProvenanceVerifiedLive, 100, nil, spec.ErrAuth},
		{sessions.ProvenanceVerifiedLive, 100, wrong, spec.ErrScope},
	} {
		lesson, d := sessions.NewLesson("here", word, tc.conf, tc.prov, tc.permit, span)
		if lesson != nil || d == nil || d.Code != tc.code || d.Span != span {
			t.Fatalf("lesson %+v: got %+v, %v", tc, lesson, d)
		}
	}
	lesson, d := sessions.NewLesson("here", word, 100, sessions.ProvenanceVerifiedLive, &spec.TPermit{Kind: "WritePermit", Scope: "here"}, span)
	if d != nil {
		t.Fatal(d)
	}
	prop, d := sessions.Propose(lesson, span)
	if d != nil {
		t.Fatal(d)
	}
	_, d = sessions.Commit(prop, wrong, 4, span)
	wantDiag(t, d, spec.ErrAuth)
	_, d = sessions.Commit(prop, &spec.TPermit{Kind: "CommitPermit", Scope: "there"}, 4, span)
	wantDiag(t, d, spec.ErrScope)
	head, d := sessions.Commit(prop, &spec.TPermit{Kind: "CommitPermit", Scope: "here"}, 4, span)
	if d != nil || head.Revision != 5 || !prop.Committed {
		t.Fatalf("rejected commit consumed proposal: %+v, %v", prop, d)
	}
	_, d = sessions.Commit(prop, nil, 4, span)
	wantDiag(t, d, spec.ErrUse)
}

func TestTallyDecisionMatrix(t *testing.T) {
	span := spec.Span{File: "policy.fari"}
	check := func(tally *sessions.Tally, q uint64) {
		var members, voters, support int
		if tally != nil {
			members, voters, support = tally.Members, tally.Substantive, tally.Matches("yes")
		}
		bad := q == 0 || tally != nil && (members < 0 || q > uint64(members))
		quorum := !bad && tally != nil && uint64(voters) >= q
		checkOne := func(name string, want, got bool, d *spec.Diag) {
			if got != want || (d != nil) != bad || d != nil && (d.Code != spec.ErrBound || d.Span != span) {
				t.Fatalf("%s N=%d V=%d yes=%d q=%d got %v, %v want %v, bound error=%t", name, members, voters, support, q, got, d, want, bad)
			}
		}
		ok, d := tally.Quorum(q, span)
		checkOne("quorum", quorum, ok, d)
		ok, d = tally.Majority("yes", q, span)
		checkOne("majority", quorum && support > voters/2, ok, d)
		ok, d = tally.Unanimity("yes", q, span)
		checkOne("unanimity", quorum && support == voters, ok, d)
		if got := tally.Veto("yes"); got != (support > 0) {
			t.Fatalf("veto with support %d returned %t", support, got)
		}
	}
	for members := range 10 {
		for voters := range members + 1 {
			for support := range voters + 1 {
				tally := &sessions.Tally{Members: members, Substantive: voters, Counts: map[string]int{"yes": support}}
				for q := range members + 2 {
					check(tally, uint64(q))
				}
			}
		}
	}
	for _, q := range []uint64{0, 1, math.MaxInt, math.MaxUint64} {
		check(nil, q)
		check(&sessions.Tally{Members: -1}, q)
		check(&sessions.Tally{Members: math.MaxInt, Substantive: math.MaxInt, Counts: map[string]int{"yes": math.MaxInt/2 + 1}}, q)
		check(&sessions.Tally{Members: 4, Substantive: 3, Counts: map[string]int{"yes": -1}}, q)
	}
}

// Replay the nine-member module fixture through the production adapter. The
// input replies, rather than the counts returned by NewTally, define the oracle.
func TestTallyRoundPolicyReplay(t *testing.T) {
	span := spec.Span{File: "round.fari"}
	votes := make([]sessions.VerifiedReply, 9)
	for i := range votes {
		votes[i] = sessions.VerifiedReply{RoundID: "round", Sender: strconv.Itoa(i), Act: "refer", Payload: "yes"}
	}
	for n := range len(votes) + 1 {
		tally, d := sessions.NewTally("round", len(votes), votes[:n], span)
		if d != nil || tally.Substantive != n || tally.Veto("yes") != (n > 0) {
			t.Fatalf("%d votes: tally=%+v diag=%v", n, tally, d)
		}
		for _, q := range []uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, math.MaxUint64} {
			ok, d := tally.Quorum(q, span)
			invalid := q == 0 || q > uint64(len(votes))
			if ok != (!invalid && uint64(n) >= q) || (d != nil) != invalid || d != nil && (d.Code != spec.ErrBound || d.Span != span) {
				t.Fatalf("%d votes, quorum %d: got %t, %v", n, q, ok, d)
			}
		}
	}
	for _, act := range []string{"which", "refer"} {
		for _, payload := range []string{"", "yes"} {
			reply := sessions.VerifiedReply{Act: act, Payload: payload}
			if reply.IsAbstention() != (act == "which" && payload == "") {
				t.Fatalf("wrong abstention for %+v", reply)
			}
		}
	}
}

func TestRoundAdmissionAndSettlement(t *testing.T) {
	a := sessions.VerifiedReply{Sender: "a", Payload: "yes"}
	b := sessions.VerifiedReply{Sender: "b", Payload: "no"}
	conflict := sessions.VerifiedReply{Sender: "a", Payload: "no", RoundID: "foreign"}
	empty := sessions.VerifiedReply{}
	missing := sessions.AllResult{Missing: true}
	for _, tc := range []struct {
		n       int
		replies []sessions.VerifiedReply
		want    sessions.AllResult
	}{
		{-1, []sessions.VerifiedReply{a}, missing},
		{0, []sessions.VerifiedReply{a}, missing},
		{1, []sessions.VerifiedReply{a, a}, sessions.AllResult{}},
		{2, []sessions.VerifiedReply{a, a}, missing},
		{3, []sessions.VerifiedReply{a, conflict}, sessions.AllResult{}},
		{3, []sessions.VerifiedReply{a, b}, missing},
		{2, []sessions.VerifiedReply{a, b}, sessions.AllResult{}},
		{2, []sessions.VerifiedReply{empty, empty}, sessions.AllResult{Agreed: true}},
		{1, []sessions.VerifiedReply{a}, sessions.AllResult{Agreed: true, Word: "yes"}},
	} {
		if got := sessions.All(tc.replies, tc.n); got != tc.want {
			t.Fatalf("All(%+v, %d) = %+v, want %+v", tc.replies, tc.n, got, tc.want)
		}
	}

	span := spec.Span{File: "policy.fari"}
	if _, d := sessions.NewTally("round", 0, nil, span); d != nil {
		t.Fatal(d)
	}
	_, d := sessions.NewTally("round", 1, []sessions.VerifiedReply{a, conflict}, span)
	wantDiag(t, d, spec.ErrBound)
	_, d = sessions.NewTally("round", 2, []sessions.VerifiedReply{a, conflict}, span)
	wantDiag(t, d, spec.ErrScope)
}

func TestAnyFaultTakesPrecedenceOverVerifiedReply(t *testing.T) {
	fault := context.Canceled
	got := sessions.Any([]sessions.VerifiedReply{{Sender: "one", Act: "refer"}}, fault)
	if got.Present || got.Winner != nil || got.Fault != fault {
		t.Fatalf("fault with concurrent reply yielded %+v", got)
	}
}
