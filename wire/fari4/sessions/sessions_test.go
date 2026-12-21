package sessions_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
)

func mustStep(t *testing.T, s *sessions.StreamState, req spec.FrameStepReq) sessions.StepResult {
	t.Helper()
	res, diag := s.Step(req)
	if diag != nil {
		t.Fatalf("unexpected diagnostic for step %+v: %v", req, diag)
	}
	return res
}

func wantDiag(t *testing.T, diag *spec.Diag, want spec.DiagCode) {
	t.Helper()
	if diag == nil {
		t.Fatalf("expected diagnostic %s, got nil", want)
	}
	if diag.Code != want {
		t.Fatalf("expected diagnostic %s, got %s (%s)", want, diag.Code, diag.Message)
	}
}

func TestStreamConformance_T05_01_to_T05_18(t *testing.T) {
	sp := spec.Span{File: "test.fari"}
	c1 := spec.ScopeID("circuit-1")
	c2 := spec.ScopeID("circuit-2")

	// T05-01: say length 4096 without reference -> admit
	t.Run("T05-01_say_4096", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		res := mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 4096, MaxLen: 4096, FrameID: "f1", Span: sp,
		})
		if !res.Complete || res.MaxLen != 4096 {
			t.Fatalf("expected complete 4096, got %+v", res)
		}
		if d := s.Finish(sp); d != nil {
			t.Fatalf("unexpected finish error: %v", d)
		}
	})

	// T05-02: say length 0 -> reject F4-SIZE
	t.Run("T05-02_say_empty", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 0, MaxLen: 0, FrameID: "f1", Span: sp,
		})
		wantDiag(t, d, spec.ErrSize)
	})

	// T05-03: echo without reference -> reject F4-PROTOCOL
	t.Run("T05-03_echo_missing_ref", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "echo", MinLen: 1, MaxLen: 1, FrameID: "f1", Span: sp,
		})
		wantDiag(t, d, spec.ErrProtocol)
	})

	// T05-04: echo empty with complete earlier citation -> admit
	t.Run("T05-04_echo_empty", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 4, MaxLen: 4, FrameID: "f1", Span: sp,
		})
		res := mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "echo", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "f2", Span: sp,
		})
		if !res.Complete || res.MaxLen != 0 {
			t.Fatalf("expected complete empty echo, got %+v", res)
		}
	})

	// T05-05: echo distinct tokens from cited payload -> admit (no equality evidence)
	t.Run("T05-05_echo_distinct_tokens", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		res := mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "echo", MinLen: 5, MaxLen: 5, RefID: "f1", FrameID: "f2", Span: sp,
		})
		if !res.Complete || res.MaxLen != 5 {
			t.Fatalf("expected complete echo of length 5, got %+v", res)
		}
	})

	// T05-06: which citing own say -> reject F4-PROTOCOL
	t.Run("T05-06_which_own_frame", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "f2", Span: sp,
		})
		wantDiag(t, d, spec.ErrProtocol)
	})

	// T05-07: which citing peer which -> reject F4-PROTOCOL
	t.Run("T05-07_which_citing_which", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "q1", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "q1", FrameID: "q2", Span: sp,
		})
		wantDiag(t, d, spec.ErrProtocol)
	})

	// T05-08: finish with unanswered question -> admit (affine right may expire)
	t.Run("T05-08_unanswered_which_finish", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		res := mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "q1", Span: sp,
		})
		if res.Answer == nil || res.Answer.Peer != "a" {
			t.Fatalf("expected Answer right for peer a, got %+v", res.Answer)
		}
		if d := s.Finish(sp); d != nil {
			t.Fatalf("expected unanswered which to be allowed at finish, got %v", d)
		}
	})

	// T05-09: clarify twice through aliases of one question -> reject F4-USE
	t.Run("T05-09_double_clarify_via_alias", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "q1", Span: sp,
		})
		if d := s.BindAlias("q_alias", "q1", sp); d != nil {
			t.Fatalf("unexpected alias error: %v", d)
		}
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "clarify", MinLen: 1, MaxLen: 1, RefID: "q1", FrameID: "c1", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "clarify", MinLen: 1, MaxLen: 1, RefID: "q_alias", FrameID: "c2", Span: sp,
		})
		wantDiag(t, d, spec.ErrUse)
		// refer @q remains legal after clarify
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "refer", MinLen: 0, MaxLen: 0, RefID: "q_alias", FrameID: "r1", Span: sp,
		})
	})

	// T05-10: clarify after one preceding arm might have clarified -> reject F4-USE
	t.Run("T05-10_clarify_after_partial_branch_join", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "f1", Span: sp,
		})
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "which", MinLen: 0, MaxLen: 0, RefID: "f1", FrameID: "q1", Span: sp,
		})
		branchA := s.Clone()
		branchB := s.Clone()
		mustStep(t, branchA, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "clarify", MinLen: 1, MaxLen: 1, RefID: "q1", FrameID: "c1", Span: sp,
		})
		// branchB does not clarify
		if d := branchB.Join(branchA, sp); d != nil {
			t.Fatalf("unexpected join error: %v", d)
		}
		// Now clarifying q1 after join must fail with F4-USE.
		_, d := branchB.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "clarify", MinLen: 1, MaxLen: 1, RefID: "q1", FrameID: "c2", Span: sp,
		})
		wantDiag(t, d, spec.ErrUse)
	})

	// T05-11: cite receipt from another circuit with same spelling -> reject F4-SCOPE
	t.Run("T05-11_cross_circuit_ref", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "same_id", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "refer", MinLen: 1, MaxLen: 1,
			RefCircuit: c2, RefID: "same_id", FrameID: "f2", Span: sp,
		})
		wantDiag(t, d, spec.ErrScope)
	})

	// T05-12: copy provisional part as payload -> reject F4-PROTOCOL
	t.Run("T05-12_provisional_part_payload", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, FrameID: "p1", Span: sp,
		})
		_, d := s.StepWithPayloadRef(spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "say", FrameID: "s1", Span: sp,
		}, "p1", c1)
		wantDiag(t, d, spec.ErrProtocol)
	})

	// T05-13: continue after newer tail using earlier tail -> reject F4-USE
	t.Run("T05-13_stale_tail_continuation", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, FrameID: "p1", Span: sp,
		})
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, RefID: "p1", FrameID: "p2", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, RefID: "p1", FrameID: "p3", Span: sp,
		})
		wantDiag(t, d, spec.ErrUse)
	})

	// T05-14: cancel with one glyph -> reject F4-PROTOCOL
	t.Run("T05-14_cancel_nonempty", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, FrameID: "p1", Span: sp,
		})
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "cancel", MinLen: 1, MaxLen: 1, RefID: "p1", FrameID: "x1", Span: sp,
		})
		wantDiag(t, d, spec.ErrProtocol)
	})

	// T05-15: 16 parts of 4096 and empty end -> admit 65536 assembled symbols
	t.Run("T05-15_16x4096_plus_empty_end", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		prev := ""
		for i := 1; i <= 16; i++ {
			id := fmt.Sprintf("p%d", i)
			mustStep(t, s, spec.FrameStepReq{
				Circuit: c1, Sender: "a", Kind: "part", MinLen: 4096, MaxLen: 4096, RefID: prev, FrameID: id, Span: sp,
			})
			prev = id
		}
		res := mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "end", MinLen: 0, MaxLen: 0, RefID: prev, FrameID: "whole", Span: sp,
		})
		if !res.Complete || res.MinLen != 65536 || res.MaxLen != 65536 {
			t.Fatalf("expected 65536 assembled symbols, got %+v", res)
		}
		if d := s.Finish(sp); d != nil {
			t.Fatalf("unexpected finish error: %v", d)
		}
	})

	// T05-16: 16 parts of 4096 and one-symbol end -> reject F4-SIZE (65537 exceeds stream)
	t.Run("T05-16_65537_exceeds_stream", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		prev := ""
		for i := 1; i <= 16; i++ {
			id := fmt.Sprintf("p%d", i)
			mustStep(t, s, spec.FrameStepReq{
				Circuit: c1, Sender: "a", Kind: "part", MinLen: 4096, MaxLen: 4096, RefID: prev, FrameID: id, Span: sp,
			})
			prev = id
		}
		_, d := s.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "end", MinLen: 1, MaxLen: 1, RefID: prev, FrameID: "whole", Span: sp,
		})
		wantDiag(t, d, spec.ErrSize)
	})

	// T05-17: copy assembled 4097-symbol value to one frame -> reject F4-SIZE
	t.Run("T05-17_copy_4097_to_single_frame", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 4096, MaxLen: 4096, FrameID: "p1", Span: sp,
		})
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "end", MinLen: 1, MaxLen: 1, RefID: "p1", FrameID: "whole", Span: sp,
		})
		_, d := s.StepWithPayloadRef(spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "say", FrameID: "s1", Span: sp,
		}, "whole", c1)
		wantDiag(t, d, spec.ErrSize)
	})

	// T05-18: complete path or branch boundary with a live tail -> reject F4-USE
	t.Run("T05-18_open_tail_at_finish_and_join", func(t *testing.T) {
		s := sessions.NewStreamStateV1(c1)
		mustStep(t, s, spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "part", MinLen: 2, MaxLen: 2, FrameID: "p1", Span: sp,
		})
		wantDiag(t, s.CheckBranchBoundary(sp), spec.ErrUse)
		wantDiag(t, s.Finish(sp), spec.ErrUse)
		other := sessions.NewStreamStateV1(c1)
		wantDiag(t, other.Join(s, sp), spec.ErrUse)
	})
}

func TestActorMeshAndHandlers_T05_19_to_T05_23(t *testing.T) {
	chk := sessions.NewChecker()
	prof := spec.DefaultProfile()
	sp := spec.Span{File: "actors.fari"}

	// T05-19: await a settled ticket after timeout -> reject F4-USE
	t.Run("T05-19_settled_ticket_after_timeout", func(t *testing.T) {
		tk := sessions.NewTicketState("mesh1", "t1", "caller", "worker")
		if d := tk.Timeout(sp); d != nil {
			t.Fatalf("unexpected timeout diag: %v", d)
		}
		wantDiag(t, tk.Await(sp), spec.ErrUse)
	})

	// T05-20: read previous through a helper in a threaded role -> reject F4-ROLE
	t.Run("T05-20_previous_in_threaded_role", func(t *testing.T) {
		hSerial := sessions.NewHandlerContext("worker", "serial", "refer")
		if d := hSerial.CheckReadPrevious(sp); d != nil {
			t.Fatalf("serial role should allow previous: %v", d)
		}
		hThreaded := sessions.NewHandlerContext("worker", "threaded", "refer")
		wantDiag(t, hThreaded.CheckReadPrevious(sp), spec.ErrRole)
	})

	// T05-21: send from an actor handler through a callback -> reject F4-ROLE
	t.Run("T05-21_handler_send_via_callback", func(t *testing.T) {
		h := sessions.NewHandlerContext("worker", "serial", "refer")
		wantDiag(t, h.CheckSendOrAwait("send", true, sp), spec.ErrRole)
		wantDiag(t, h.CheckSendOrAwait("await", false, sp), spec.ErrRole)
		if d := h.RecordReply("refer", sp); d != nil {
			t.Fatalf("first reply should succeed: %v", d)
		}
		// Double reply rejected with F4-USE
		wantDiag(t, h.RecordReply("refer", sp), spec.ErrUse)
		if d := h.CheckComplete(sp); d != nil {
			t.Fatalf("complete check should succeed: %v", d)
		}
	})

	// T05-22: 8 serial recipients in one 2-worker pool + 1 unpooled caller -> 9 actors, 3 workers, 8 tickets
	t.Run("T05-22_mesh_admission_exact", func(t *testing.T) {
		req := spec.ActorMeshReq{
			Pools: map[string]uint64{"shared": 2},
			Deployments: []spec.ActorDeploySpec{
				{Name: "workers", Count: 8, Pool: "shared", Threads: 1, Serial: true},
				{Name: "caller", Count: 1, Pool: "", Threads: 1, Serial: true},
			},
			Sends: []spec.ActorSendSpec{
				{Recipients: []string{"w1", "w2", "w3", "w4", "w5", "w6", "w7", "w8"}},
			},
			Span: sp,
		}
		adm, d := chk.CheckActorMesh(req, prof)
		if d != nil {
			t.Fatalf("unexpected admission error: %v", d)
		}
		if adm.Actors != 9 || adm.Workers != 3 || adm.NewTickets != 8 || adm.TotalTickets != 8 || adm.MaxOutstanding != 1 {
			t.Fatalf("unexpected admission totals: %+v", adm)
		}
	})

	// T05-23: one recipient with 512 outstanding then a group send including it -> reject F4-BUDGET
	t.Run("T05-23_mailbox_overflow_group_send", func(t *testing.T) {
		req := spec.ActorMeshReq{
			Pools: map[string]uint64{"shared": 2},
			Deployments: []spec.ActorDeploySpec{
				{Name: "workers", Count: 8, Pool: "shared", Threads: 1, Serial: true},
			},
			PendingPerRecv: map[string]uint64{"w3": 512},
			Sends: []spec.ActorSendSpec{
				{Recipients: []string{"w1", "w2", "w3", "w4"}},
			},
			Span: sp,
		}
		_, d := chk.CheckActorMesh(req, prof)
		wantDiag(t, d, spec.ErrBudget)
	})

	// Per-member threads exceeding shared pool capacity -> F4-BUDGET
	t.Run("member_threads_exceed_pool", func(t *testing.T) {
		req := spec.ActorMeshReq{
			Pools: map[string]uint64{"p": 2},
			Deployments: []spec.ActorDeploySpec{
				{Name: "w", Count: 4, Pool: "p", Threads: 3},
			},
			Span: sp,
		}
		_, d := chk.CheckActorMesh(req, prof)
		wantDiag(t, d, spec.ErrBudget)
	})
}

func TestSettlementAndTally_T05_24_to_T05_29(t *testing.T) {
	chk := sessions.NewChecker()
	sp := spec.Span{File: "tally.fari"}

	// T05-24: any returns a verified empty refer -> Some(empty)
	t.Run("T05-24_any_some_empty", func(t *testing.T) {
		res := sessions.Any([]sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: ""},
		}, nil)
		if !res.Present || res.Winner == nil || res.Winner.Payload != "" || res.Fault != nil {
			t.Fatalf("expected Some(empty), got %+v", res)
		}
	})

	// T05-25: any deadline with no winner and no terminal fault -> None
	t.Run("T05-25_any_none_deadline", func(t *testing.T) {
		res := sessions.Any(nil, nil)
		if res.Present || res.Winner != nil || res.Fault != nil {
			t.Fatalf("expected None, got %+v", res)
		}
		faultRes := sessions.Any(nil, errors.New("transport fault"))
		if faultRes.Fault == nil {
			t.Fatalf("expected fault")
		}
	})

	// T05-26 & T05-27: 5 members, 2 yes, 1 no, 1 empty which, 1 missing -> R=4, V=3, majority(yes,3)=true, majority(yes,4)=false
	t.Run("T05-26_and_T05-27_tally_majority", func(t *testing.T) {
		replies := []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w2", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w3", Act: "refer", Payload: "no"},
			{RoundID: "r1", Sender: "w4", Act: "which", Payload: ""}, // abstention
		}
		tally, d := sessions.NewTally("r1", 5, replies, sp)
		if d != nil {
			t.Fatalf("unexpected tally diag: %v", d)
		}
		if tally.Responses != 4 || tally.Substantive != 3 || tally.Abstentions != 1 {
			t.Fatalf("expected R=4 V=3 Abstentions=1, got %+v", tally)
		}
		ok3, d := tally.Majority("yes", 3, sp)
		if d != nil || !ok3 {
			t.Fatalf("T05-26 expected majority(yes,3)=true, got %v, %v", ok3, d)
		}
		ok4, d := tally.Majority("yes", 4, sp)
		if d != nil || ok4 {
			t.Fatalf("T05-27 expected majority(yes,4)=false, got %v, %v", ok4, d)
		}
		if !tally.Veto("no") || tally.Veto("maybe") {
			t.Fatalf("unexpected veto results")
		}
		if sessions.Count(replies, "yes") != 2 {
			t.Fatalf("expected Count(yes)==2")
		}
		// Empty refer is substantive, NOT an abstention.
		emptyReferTally, d := sessions.NewTally("r2", 1, []sessions.VerifiedReply{
			{RoundID: "r2", Sender: "w1", Act: "refer", Payload: ""},
		}, sp)
		if d != nil || emptyReferTally.Substantive != 1 || emptyReferTally.Abstentions != 0 {
			t.Fatalf("empty refer must be substantive, got %+v (%v)", emptyReferTally, d)
		}
		unam, d := emptyReferTally.Unanimity("", 1, sp)
		if d != nil || !unam {
			t.Fatalf("expected unanimity on empty refer, got %v (%v)", unam, d)
		}
	})

	// T05-28: majority with literal quorum zero -> reject F4-BOUND
	t.Run("T05-28_quorum_zero", func(t *testing.T) {
		q := uint64(0)
		wantDiag(t, chk.CheckTallyQuorum("r1", "", false, &q, sp), spec.ErrBound)
		tally, _ := sessions.NewTally("r1", 1, nil, sp)
		_, d := tally.Majority("yes", 0, sp)
		wantDiag(t, d, spec.ErrBound)
	})

	// T05-29: divide tally count by cast from different round -> reject F4-SCOPE
	t.Run("T05-29_cross_round_tally", func(t *testing.T) {
		wantDiag(t, chk.CheckTallyQuorum("r1", "r2", true, nil, sp), spec.ErrScope)
		t1, _ := sessions.NewTally("r1", 2, nil, sp)
		t2, _ := sessions.NewTally("r2", 2, nil, sp)
		_, _, d := t1.Ratio("yes", t2, sp)
		wantDiag(t, d, spec.ErrScope)
	})

	// All operator
	t.Run("all_operator", func(t *testing.T) {
		res := sessions.All([]sessions.VerifiedReply{
			{Payload: "ok"}, {Payload: "ok"},
		}, 2)
		if !res.Agreed || res.Word != "ok" {
			t.Fatalf("expected agreement on ok, got %+v", res)
		}
		dis := sessions.All([]sessions.VerifiedReply{
			{Payload: "ok"}, {Payload: "no"},
		}, 2)
		if dis.Agreed {
			t.Fatalf("expected disagreement")
		}
	})
}

type fakeCodecRegistry struct {
	descs map[string]spec.CodecDescriptor
}

func (f *fakeCodecRegistry) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	if d, ok := f.descs[t.String()]; ok {
		return d, nil
	}
	return spec.CodecDescriptor{
		Family:   "Packed1",
		TypeName: t.String(),
		Carrier:  carrier,
		MinUnits: 1,
		MaxUnits: 16,
		Digest:   "sha256:" + t.String(),
	}, nil
}

func (f *fakeCodecRegistry) CheckWireFit(t spec.Type, family string, isStream bool, prof spec.Profile, span spec.Span) *spec.Diag {
	return nil
}

func (f *fakeCodecRegistry) ComputeInterfaceDigest(mod *spec.ModuleIR) (string, error) {
	return "", nil
}
func (f *fakeCodecRegistry) ComputeTypeDigests(mod *spec.ModuleIR) (map[string]string, error) {
	return nil, nil
}
func (f *fakeCodecRegistry) SourcePCMBytes(source []byte) (uint64, uint64, uint64, uint64, uint64) {
	return 0, 0, 0, 0, 0
}
func (f *fakeCodecRegistry) PayloadPCMBytes(tokens uint64) (uint64, uint64, uint64, bool) {
	return 0, 0, 0, true
}

func TestProtocolProductDualityAndEndpoint(t *testing.T) {
	chk := sessions.NewChecker()
	prof := spec.DefaultProfile()
	sp := spec.Span{File: "proto.fari"}
	codecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{}}

	consult := spec.ProtocolDefIR{
		ID:    spec.NominalID{Module: "main", Name: "Consult"},
		Roles: []string{"caller", "worker"},
		Transitions: []spec.ProtocolTransitionIR{
			{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Asked", Span: sp},
			{From: "Asked", Sender: "worker", Receiver: "caller", Act: "refer", Payload: &spec.TPrim{Kind: spec.PrimBool}, RefLabel: "@ask", To: "Done", Span: sp},
			{From: "Asked", Deadline: true, To: "Expired", Span: sp},
		},
		Terminals: []string{"Done", "Expired"},
		Span:      sp,
	}

	if diags := chk.CheckProtocol(consult, codecs, prof); len(diags) != 0 {
		t.Fatalf("expected valid Consult protocol, got diagnostics: %v", diags)
	}

	// EndpointState linear flow + timeout generation check
	epCaller, d := sessions.NewEndpoint("c1", consult, "caller", limits.V1, sp)
	if d != nil {
		t.Fatalf("unexpected endpoint error: %v", d)
	}
	epAsked, d := epCaller.Send("say", 1, 1, "", "f1", sp)
	if d != nil {
		t.Fatalf("unexpected send error: %v", d)
	}
	// Consumed endpoint cannot be reused -> F4-USE
	_, d = epCaller.Send("say", 1, 1, "", "f2", sp)
	wantDiag(t, d, spec.ErrUse)

	epExpired, d := epAsked.Timeout(sp)
	if d != nil {
		t.Fatalf("unexpected timeout error: %v", d)
	}
	// Late message from generation 1 rejected
	wantDiag(t, epExpired.CheckGeneration(1, sp), spec.ErrUse)
	if d := epExpired.Finish(sp); d != nil {
		t.Fatalf("expected clean finish at Expired, got %v", d)
	}

	// Multi-chooser state rejected -> F4-PROTOCOL
	badChooser := consult
	badChooser.Transitions = []spec.ProtocolTransitionIR{
		{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
		{From: "Idle", Sender: "worker", Receiver: "caller", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimToken}, To: "Done", Span: sp},
	}
	if diags := chk.CheckProtocol(badChooser, codecs, prof); len(diags) == 0 || diags[0].Code != spec.ErrProtocol {
		t.Fatalf("expected F4-PROTOCOL for multi-chooser state, got %v", diags)
	}

	// Overlapping same-act alternatives with identical erased digest -> F4-PROTOCOL
	sameDigestCodecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{
		"Bool":  {Family: "Packed1", TypeName: "Bool", MinUnits: 1, MaxUnits: 1, Digest: "sha256:identical"},
		"Token": {Family: "Packed1", TypeName: "Token", MinUnits: 1, MaxUnits: 1, Digest: "sha256:identical"},
	}}
	ambiguous := spec.ProtocolDefIR{
		ID:    spec.NominalID{Module: "main", Name: "Ambiguous"},
		Roles: []string{"caller", "worker"},
		Transitions: []spec.ProtocolTransitionIR{
			{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimToken}, To: "Done", Span: sp},
		},
		Terminals: []string{"Done"},
		Span:      sp,
	}
	if diags := chk.CheckProtocol(ambiguous, sameDigestCodecs, prof); len(diags) == 0 || diags[0].Code != spec.ErrProtocol {
		t.Fatalf("expected F4-PROTOCOL for non-disjoint discriminators, got %v", diags)
	}
}

func TestMemoryStandingAndRecording_T08_11(t *testing.T) {
	sp := spec.Span{File: "mem.fari"}
	scope := spec.ScopeID("session-1")

	// TimelineWord Word<16,1,15>
	w, d := sessions.NewTimelineWord([]uint16{0, 1, 15}, sp)
	if d != nil {
		t.Fatalf("unexpected TimelineWord error: %v", d)
	}
	_, d = sessions.NewTimelineWord(nil, sp)
	wantDiag(t, d, spec.ErrSize)
	_, d = sessions.NewTimelineWord([]uint16{16}, sp)
	wantDiag(t, d, spec.ErrBound)

	writePermit := &spec.TPermit{Kind: "WritePermit", Scope: scope}
	commitPermit := &spec.TPermit{Kind: "CommitPermit", Scope: scope}

	// Non-live and zero-value provenance rejected with F4-AUTH (T06-15).
	_, d = sessions.NewLesson(scope, w, 80, sessions.PayloadProvenance(0), writePermit, sp)
	wantDiag(t, d, spec.ErrAuth)
	_, d = sessions.NewLesson(scope, w, 80, sessions.ProvenanceSimulatedPlayer, writePermit, sp)
	wantDiag(t, d, spec.ErrAuth)
	_, d = sessions.NewLesson(scope, w, 80, sessions.ProvenanceDecodedWAV, writePermit, sp)
	wantDiag(t, d, spec.ErrAuth)

	// Directly constructed TimelineWord with out-of-alphabet glyph rejected by NewLesson.
	_, d = sessions.NewLesson(scope, sessions.TimelineWord{Glyphs: []uint16{1, 16}}, 80, sessions.ProvenanceVerifiedLive, writePermit, sp)
	wantDiag(t, d, spec.ErrBound)

	rawGlyphs := []uint16{2, 3}
	rawWord := sessions.TimelineWord{Glyphs: rawGlyphs}
	lesson, d := sessions.NewLesson(scope, rawWord, 80, sessions.ProvenanceVerifiedLive, writePermit, sp)
	if d != nil {
		t.Fatalf("unexpected Lesson error: %v", d)
	}
	rawGlyphs[0] = 15
	if lesson.Word.Glyphs[0] != 2 {
		t.Fatalf("expected NewLesson to copy TimelineWord glyphs, got %v", lesson.Word.Glyphs)
	}
	prop, d := sessions.Propose(lesson, sp)
	if d != nil {
		t.Fatalf("unexpected Propose error: %v", d)
	}
	head, d := sessions.Commit(prop, commitPermit, 0, sp)
	if d != nil || head.Revision != 1 {
		t.Fatalf("unexpected Commit result: %+v (%v)", head, d)
	}
	// Double commit rejected -> F4-USE
	_, d = sessions.Commit(prop, commitPermit, 1, sp)
	wantDiag(t, d, spec.ErrUse)

	// Recording lifecycle + T08-11
	dec := sessions.DecideRecording(
		sessions.RecordingPrefs{Enabled: true, Instructions: true, PrivateExchanges: false},
		sessions.RecordingFacts{OwnerBound: true, PrivateTurn: false},
	)
	if !dec.Allowed {
		t.Fatalf("expected recording policy grant, got %+v", dec)
	}
	owner := &sessions.OwnerHandle{Scope: scope, Active: true}

	// T08-11: policy grants but explicit Start is missing -> F4-AUTH
	_, d = sessions.OpenRecording(owner, nil, dec, sp)
	wantDiag(t, d, spec.ErrAuth)

	start := &sessions.StartToken{Scope: scope}
	writer, d := sessions.OpenRecording(owner, start, dec, sp)
	if d != nil {
		t.Fatalf("expected OpenRecording to succeed: %v", d)
	}
	// Reusing consumed Start -> F4-USE
	_, d = sessions.OpenRecording(owner, start, dec, sp)
	wantDiag(t, d, spec.ErrUse)

	written, count, d := writer.Append(scope, true, "ev1", sp)
	if d != nil || !written || count != 1 {
		t.Fatalf("expected Append to succeed: written=%v count=%d diag=%v", written, count, d)
	}
	sealed, count, d := writer.Finish(sp)
	if d != nil || !sealed || count != 1 {
		t.Fatalf("expected Finish to seal 1 event: sealed=%v count=%d diag=%v", sealed, count, d)
	}
	// Finishing twice -> F4-USE
	_, _, d = writer.Finish(sp)
	wantDiag(t, d, spec.ErrUse)

	// Failed OpenRecording does not consume Start token.
	unusedStart := &sessions.StartToken{Scope: scope}
	_, d = sessions.OpenRecording(&sessions.OwnerHandle{Scope: scope, Active: false}, unusedStart, dec, sp)
	wantDiag(t, d, spec.ErrAuth)
	if unusedStart.Consumed {
		t.Fatalf("failed OpenRecording must not consume Start token")
	}

	// Owner revocation during Append retires writer as Interrupted; Finish yields Partial (not Sealed).
	revOwner := &sessions.OwnerHandle{Scope: scope, Active: true}
	w2, d := sessions.OpenRecording(revOwner, unusedStart, dec, sp)
	if d != nil {
		t.Fatalf("unexpected OpenRecording error: %v", d)
	}
	if ok, cnt, d := w2.Append(scope, true, "before-revoke", sp); d != nil || !ok || cnt != 1 {
		t.Fatalf("expected first append to succeed, got ok=%v cnt=%d diag=%v", ok, cnt, d)
	}
	revOwner.Active = false
	ok, cnt, d := w2.Append(scope, true, "after-revoke", sp)
	if d != nil || ok || cnt != 1 || w2.Open || !w2.Interrupted || w2.Sealed {
		t.Fatalf("expected interrupted transition with count=1, got ok=%v cnt=%d diag=%v state=%+v", ok, cnt, d, w2)
	}
	// Further append after interruption -> F4-USE.
	_, _, d = w2.Append(scope, true, "again", sp)
	wantDiag(t, d, spec.ErrUse)
	sealed2, cnt2, d := w2.Finish(sp)
	if d != nil || sealed2 || cnt2 != 1 || w2.Sealed || !w2.Partial {
		t.Fatalf("expected Partial finish without Sealed, got sealed=%v cnt=%d diag=%v state=%+v", sealed2, cnt2, d, w2)
	}
	// Second finish on partial writer -> F4-USE.
	_, _, d = w2.Finish(sp)
	wantDiag(t, d, spec.ErrUse)
}

func TestProtocolDeadlinesLimitsReachabilityAndDeterminism(t *testing.T) {
	chk := sessions.NewChecker()
	prof := spec.DefaultProfile()
	sp := spec.Span{File: "proto.fari"}
	codecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{}}

	t.Run("nonterminal_deadline_recovery_valid", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "RecoverValid"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Streaming", Span: sp},
				{From: "Streaming", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "Streaming", Deadline: true, To: "Recover", Span: sp},
				{From: "Recover", Sender: "caller", Receiver: "worker", Act: "cancel", To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(p, codecs, prof); len(diags) != 0 {
			t.Fatalf("expected valid deadline recovery closing tail, got %v", diags)
		}
	})

	t.Run("nonterminal_deadline_recovery_invalid_act", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "RecoverBadAct"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Asked", Span: sp},
				{From: "Asked", Sender: "worker", Receiver: "caller", Act: "refer", Payload: &spec.TPrim{Kind: spec.PrimBool}, RefLabel: "@ask", To: "Done", Span: sp},
				{From: "Asked", Deadline: true, To: "Recover", Span: sp},
				// Invalid: caller cites its own say with which.
				{From: "Recover", Sender: "caller", Receiver: "worker", Act: "which", RefLabel: "@ask", To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		diags := chk.CheckProtocol(p, codecs, prof)
		if !spec.DiagList(diags).HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL for invalid deadline recovery transition, got %v", diags)
		}
	})

	t.Run("nonterminal_deadline_recovery_unclosed_tail", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "RecoverOpenTail"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Streaming", Span: sp},
				{From: "Streaming", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "Streaming", Deadline: true, To: "Recover", Span: sp},
				// Invalid: say does not close caller's open part tail before Done.
				{From: "Recover", Sender: "worker", Receiver: "caller", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		diags := chk.CheckProtocol(p, codecs, prof)
		if !spec.DiagList(diags).HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for open tail after deadline recovery, got %v", diags)
		}
	})

	t.Run("diamond_memoized_bfs_and_exploration_cap_F4_LIMIT", func(t *testing.T) {
		// 20-stage binary diamond has 2^20 paths, but only 21 abstract product states
		// under memoized BFS -> admitted cleanly without exponential blowup.
		var trs []spec.ProtocolTransitionIR
		for i := 0; i < 20; i++ {
			from := fmt.Sprintf("S%d", i)
			to := fmt.Sprintf("S%d", i+1)
			if i == 19 {
				to = "Done"
			}
			trs = append(trs,
				spec.ProtocolTransitionIR{From: from, Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: to, Span: sp},
				spec.ProtocolTransitionIR{From: from, Sender: "caller", Receiver: "worker", Act: "teach", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: to, Span: sp},
			)
		}
		p := spec.ProtocolDefIR{
			ID:          spec.NominalID{Module: "main", Name: "Diamond20"},
			Roles:       []string{"caller", "worker"},
			Transitions: trs,
			Terminals:   []string{"Done"},
			Span:        sp,
		}
		if diags := chk.CheckProtocol(p, codecs, prof); len(diags) != 0 {
			t.Fatalf("expected memoized BFS to admit 20-stage diamond cleanly, got %v", diags)
		}

		// Tight MaxExpandedSteps cap still deterministically triggers F4-LIMIT
		// when distinct abstract states exceed the cap.
		tightProf := prof
		tightProf.MaxExpandedSteps = 5
		diags := chk.CheckProtocol(p, codecs, tightProf)
		if !spec.DiagList(diags).HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT when abstract state count exceeds cap, got %v", diags)
		}
	})

	t.Run("unreachable_state_and_deadlocked_cycle", func(t *testing.T) {
		unreach := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "Unreachable"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "Orphan", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(unreach, codecs, prof); !spec.DiagList(diags).HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL for unreachable state, got %v", diags)
		}

		deadlock := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "Deadlock"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "A", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "teach", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "A", Sender: "worker", Receiver: "caller", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "B", Span: sp},
				{From: "B", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "A", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(deadlock, codecs, prof); !spec.DiagList(diags).HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL for deadlocked cycle, got %v", diags)
		}

		// Cycle with deadline escape to terminal state is admitted.
		withEscape := deadlock
		withEscape.ID.Name = "WithEscape"
		withEscape.Transitions = append(append([]spec.ProtocolTransitionIR(nil), deadlock.Transitions...),
			spec.ProtocolTransitionIR{From: "B", Deadline: true, To: "Expired", Span: sp},
		)
		withEscape.Terminals = []string{"Done", "Expired"}
		if diags := chk.CheckProtocol(withEscape, codecs, prof); len(diags) != 0 {
			t.Fatalf("expected cycle with deadline escape to succeed, got %v", diags)
		}
	})

	t.Run("deterministic_diagnostics", func(t *testing.T) {
		poolReq := spec.ActorMeshReq{
			Pools: map[string]uint64{"zpool": 0, "apool": 0, "mpool": 0},
			Span:  sp,
		}
		_, firstPool := chk.CheckActorMesh(poolReq, prof)
		if firstPool == nil {
			t.Fatalf("expected diagnostic for zero-capacity pools")
		}

		pendReq := spec.ActorMeshReq{
			PendingPerRecv: map[string]uint64{"r_z": 600, "r_a": 600, "r_m": 600},
			Span:           sp,
		}
		_, firstPend := chk.CheckActorMesh(pendReq, prof)
		if firstPend == nil {
			t.Fatalf("expected diagnostic for overflowing pending recipients")
		}

		multiProto := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "MultiErr"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Z", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "A", Span: sp},
				{From: "Z", Sender: "worker", Receiver: "caller", Act: "teach", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "A", Span: sp},
				{From: "A", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "A", Sender: "worker", Receiver: "caller", Act: "teach", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		firstProto := spec.DiagList(chk.CheckProtocol(multiProto, codecs, prof)).Error()

		sA := sessions.NewStreamStateV1("c1")
		sB := sessions.NewStreamStateV1("c1")
		mustStep(t, sA, spec.FrameStepReq{Circuit: "c1", Sender: "a", Kind: "say", MinLen: 1, MaxLen: 1, FrameID: "f_z", Span: sp})
		mustStep(t, sA, spec.FrameStepReq{Circuit: "c1", Sender: "a", Kind: "say", MinLen: 1, MaxLen: 1, FrameID: "f_a", Span: sp})
		mustStep(t, sB, spec.FrameStepReq{Circuit: "c1", Sender: "b", Kind: "say", MinLen: 1, MaxLen: 1, FrameID: "f_z", Span: sp})
		mustStep(t, sB, spec.FrameStepReq{Circuit: "c1", Sender: "b", Kind: "say", MinLen: 1, MaxLen: 1, FrameID: "f_a", Span: sp})
		mustStep(t, sB, spec.FrameStepReq{Circuit: "c1", Sender: "b", Kind: "say", MinLen: 1, MaxLen: 1, FrameID: "f_only_b", Span: sp})
		firstJoin := sA.Join(sB, sp)
		if firstJoin == nil || firstJoin.Code != spec.ErrProtocol {
			t.Fatalf("expected F4-PROTOCOL for conflicting Join, got %v", firstJoin)
		}
		if _, leaked := sA.Seen["f_only_b"]; leaked {
			t.Fatalf("failed Join must leave receiver StreamState unchanged")
		}

		for i := 0; i < 50; i++ {
			if _, d := chk.CheckActorMesh(poolReq, prof); d.Error() != firstPool.Error() {
				t.Fatalf("nondeterministic pool diag: %q vs %q", d.Error(), firstPool.Error())
			}
			if _, d := chk.CheckActorMesh(pendReq, prof); d.Error() != firstPend.Error() {
				t.Fatalf("nondeterministic pending diag: %q vs %q", d.Error(), firstPend.Error())
			}
			if got := spec.DiagList(chk.CheckProtocol(multiProto, codecs, prof)).Error(); got != firstProto {
				t.Fatalf("nondeterministic protocol diag: %q vs %q", got, firstProto)
			}
			if d := sA.Join(sB, sp); d.Error() != firstJoin.Error() {
				t.Fatalf("nondeterministic join diag: %q vs %q", d.Error(), firstJoin.Error())
			}
		}
	})
}

func TestPhase1a2SessionsSoundness(t *testing.T) {
	chk := sessions.NewChecker()
	prof := spec.DefaultProfile()
	sp := spec.Span{File: "p1a2_sess.fari"}

	// 1. Packed1 carrier unified to "nibbles" and prefix-free wire shape check rejects overlapping payloads even with distinct digests.
	t.Run("nibbles_carrier_and_prefix_free_wire_shape", func(t *testing.T) {
		var sawCarriers []string
		recCodecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{}}
		_ = recCodecs
		wrapper := &carrierSpyCodecRegistry{inner: &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{
			"Bool":   {Family: "Packed1", TypeName: "Bool", Carrier: "nibbles", MinUnits: 2, MaxUnits: 2, Digest: "sha256:bool-distinct"},
			"Token":  {Family: "Packed1", TypeName: "Token", Carrier: "nibbles", MinUnits: 2, MaxUnits: 2, Digest: "sha256:token-distinct"},
			"TagA":   {Family: "Packed1", TypeName: "TagA", Carrier: "nibbles", MinUnits: 2, MaxUnits: 2, Digest: "sha256:taga", Tags: map[uint32]string{1: "A"}},
			"TagB":   {Family: "Packed1", TypeName: "TagB", Carrier: "nibbles", MinUnits: 2, MaxUnits: 2, Digest: "sha256:tagb", Tags: map[uint32]string{2: "B"}},
		}}, carriers: &sawCarriers}

		// Bool ({0,1}) vs Token ({0..63}) overlap on wire despite distinct digests -> F4-PROTOCOL!
		overlap := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "OverlapDistinctDigest"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimToken}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		diags := chk.CheckProtocol(overlap, wrapper, prof)
		if !spec.DiagList(diags).HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL for overlapping Bool/Token wire shapes with distinct digests, got %v", diags)
		}
		if len(sawCarriers) == 0 {
			t.Fatalf("expected DerivePacked1 to be called")
		}
		for _, c := range sawCarriers {
			if c != "nibbles" {
				t.Fatalf("expected Packed1 carrier \"nibbles\", got %q", c)
			}
		}

		// Disjoint wire tags ({1} vs {2}) are prefix-free -> admitted!
		disjoint := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "DisjointTags"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TNominal{ID: spec.NominalID{Name: "TagA"}}, To: "Done", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TNominal{ID: spec.NominalID{Name: "TagB"}}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(disjoint, wrapper, prof); len(diags) != 0 {
			t.Fatalf("expected disjoint tagged alternatives to be admitted, got %v", diags)
		}
	})

	// 2. Cycle-safe <part> loop check rejects unbounded <part> accumulation cycles -> F4-SIZE.
	t.Run("cycle_safe_unbounded_part_loop_F4_SIZE", func(t *testing.T) {
		codecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{}}
		partLoop := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "UnboundedPartLoop"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Streaming", Span: sp},
				{From: "Streaming", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Streaming", Span: sp},
				{From: "Streaming", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(partLoop, codecs, prof); !spec.DiagList(diags).HasCode(spec.ErrSize) {
			t.Fatalf("expected F4-SIZE on unbounded <part> self-loop, got %v", diags)
		}
	})

	// 3. StreamState.Join intersects Seen and Answers (branch-only frame cannot be cited after Join).
	t.Run("stream_join_intersects_seen", func(t *testing.T) {
		c1 := spec.ScopeID("c1")
		base := sessions.NewStreamStateV1(c1)
		mustStep(t, base, spec.FrameStepReq{Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "shared", Span: sp})

		bA := base.Clone()
		bB := base.Clone()
		mustStep(t, bA, spec.FrameStepReq{Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "only_a", Span: sp})
		mustStep(t, bB, spec.FrameStepReq{Circuit: c1, Sender: "b", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "only_b", Span: sp})

		if d := bA.Join(bB, sp); d != nil {
			t.Fatalf("unexpected join error: %v", d)
		}
		if _, ok := bA.Seen["shared"]; !ok {
			t.Fatalf("expected shared frame to survive Join")
		}
		if _, ok := bA.Seen["only_a"]; ok {
			t.Fatalf("expected branch-A-only frame to be dropped by Join intersection")
		}
		if _, ok := bA.Seen["only_b"]; ok {
			t.Fatalf("expected branch-B-only frame not to be added by Join intersection")
		}
		// Citing branch-only frame after Join must fail F4-PROTOCOL!
		_, d := bA.Step(spec.FrameStepReq{Circuit: c1, Sender: "b", Kind: "refer", MinLen: 0, MaxLen: 0, RefID: "only_a", FrameID: "r1", Span: sp})
		wantDiag(t, d, spec.ErrProtocol)
	})

	// 4. tally.go deduplicates Sender, rejects excess replies in All, and rejects quorum > members.
	t.Run("tally_dedup_excess_and_quorum_bounds", func(t *testing.T) {
		// Duplicate sender in NewTally -> F4-PROTOCOL.
		dupReplies := []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
		}
		if _, d := sessions.NewTally("r1", 3, dupReplies, sp); d == nil || d.Code != spec.ErrProtocol {
			t.Fatalf("expected F4-PROTOCOL for duplicate sender in NewTally, got %v", d)
		}
		// Count deduplicates sender.
		if got := sessions.Count(dupReplies, "yes"); got != 1 {
			t.Fatalf("expected Count to deduplicate sender to 1, got %d", got)
		}
		// All rejects duplicate sender filling expectedN=2.
		if res := sessions.All(dupReplies, 2); res.Agreed || !res.Missing {
			t.Fatalf("expected All with duplicate sender for expectedN=2 to report Missing=true, Agreed=false, got %+v", res)
		}
		// All rejects excess replies (> expectedN).
		excess := []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Payload: "ok"},
			{RoundID: "r1", Sender: "w2", Payload: "ok"},
			{RoundID: "r1", Sender: "w3", Payload: "ok"},
		}
		if res := sessions.All(excess, 2); res.Agreed {
			t.Fatalf("expected All to reject excess replies (3 > 2), got %+v", res)
		}
		// Quorum > members rejected with F4-BOUND.
		tl, d := sessions.NewTally("r1", 2, []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w2", Act: "refer", Payload: "yes"},
		}, sp)
		if d != nil {
			t.Fatalf("unexpected NewTally error: %v", d)
		}
		if _, d := tl.Quorum(3, sp); d == nil || d.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND for quorum 3 > members 2, got %v", d)
		}
		if _, d := tl.Majority("yes", 3, sp); d == nil || d.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND for majority quorum 3 > members 2, got %v", d)
		}
	})
}

func TestPhase3a4SCCPartCycles(t *testing.T) {
	chk := sessions.NewChecker()
	prof := spec.DefaultProfile()
	sp := spec.Span{File: "scc_part.fari"}
	codecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{}}

	t.Run("multi_state_scc_part_cycle_F4_SIZE", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "MultiStatePartCycle"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "S1", Span: sp},
				{From: "S1", Sender: "worker", Receiver: "caller", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "S2", Span: sp},
				{From: "S2", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "S1", Span: sp},
				{From: "S2", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(p, codecs, prof); !spec.DiagList(diags).HasCode(spec.ErrSize) {
			t.Fatalf("expected F4-SIZE on multi-state SCC <part> cycle, got %v", diags)
		}
	})

	t.Run("deadline_scc_part_cycle_F4_SIZE", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "DeadlinePartCycle"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "S1", Span: sp},
				{From: "S1", Deadline: true, To: "S2", Span: sp},
				{From: "S2", Sender: "worker", Receiver: "caller", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Idle", Span: sp},
				{From: "S1", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(p, codecs, prof); !spec.DiagList(diags).HasCode(spec.ErrSize) {
			t.Fatalf("expected F4-SIZE on deadline-assisted SCC <part> cycle, got %v", diags)
		}
	})

	t.Run("closed_part_end_cycle_admitted", func(t *testing.T) {
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "ClosedPartEndCycle"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Streaming", Span: sp},
				{From: "Streaming", Sender: "caller", Receiver: "worker", Act: "end", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Idle", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: &spec.TPrim{Kind: spec.PrimBool}, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(p, codecs, prof); len(diags) != 0 {
			t.Fatalf("expected closed <part>-><end> cycle to be admitted, got %v", diags)
		}
	})

	t.Run("bfs_stale_tail_same_maxacc_F4_USE", func(t *testing.T) {
		// Path 1 (Idle -> Join): single 4-unit part; @idle is the LIVE tail (MaxAcc=4).
		// Path 2 (Idle -> Mid -> Join): two 2-unit parts; @idle is a STALE tail (MaxAcc=4).
		// Join -> Done: caller end @idle. BFS must NOT merge Path 2 into Path 1 and must emit F4-USE.
		tailCodecs := &fakeCodecRegistry{descs: map[string]spec.CodecDescriptor{
			"Part4": {Family: "Packed1", TypeName: "Part4", Carrier: "nibbles", MinUnits: 4, MaxUnits: 4, Digest: "sha256:p4", Tags: map[uint32]string{1: "P4"}},
			"Part2": {Family: "Packed1", TypeName: "Part2", Carrier: "nibbles", MinUnits: 2, MaxUnits: 2, Digest: "sha256:p2", Tags: map[uint32]string{2: "P2"}},
		}}
		part4 := &spec.TNominal{ID: spec.NominalID{Name: "Part4"}}
		part2 := &spec.TNominal{ID: spec.NominalID{Name: "Part2"}}
		p := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "StaleTailDiamond"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: part4, To: "Join", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: part2, To: "Mid", Span: sp},
				{From: "Mid", Sender: "caller", Receiver: "worker", Act: "part", Payload: part2, To: "Join", Span: sp},
				{From: "Join", Sender: "caller", Receiver: "worker", Act: "end", RefLabel: "@Idle", Payload: part2, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(p, tailCodecs, prof); !spec.DiagList(diags).HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for stale tail @idle on equal-MaxAcc diamond path, got %v", diags)
		}

		// Positive control: closing the implicit latest live tail on both diamond paths is admitted.
		pOK := spec.ProtocolDefIR{
			ID:    spec.NominalID{Module: "main", Name: "LiveTailDiamond"},
			Roles: []string{"caller", "worker"},
			Transitions: []spec.ProtocolTransitionIR{
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: part4, To: "Join", Span: sp},
				{From: "Idle", Sender: "caller", Receiver: "worker", Act: "part", Payload: part2, To: "Mid", Span: sp},
				{From: "Mid", Sender: "caller", Receiver: "worker", Act: "part", Payload: part2, To: "Join", Span: sp},
				{From: "Join", Sender: "caller", Receiver: "worker", Act: "end", Payload: part2, To: "Done", Span: sp},
			},
			Terminals: []string{"Done"},
			Span:      sp,
		}
		if diags := chk.CheckProtocol(pOK, tailCodecs, prof); len(diags) != 0 {
			t.Fatalf("expected live-tail diamond protocol to be admitted, got %v", diags)
		}
	})
}

type carrierSpyCodecRegistry struct {
	inner    *fakeCodecRegistry
	carriers *[]string
}

func (s *carrierSpyCodecRegistry) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	*s.carriers = append(*s.carriers, carrier)
	return s.inner.DerivePacked1(t, carrier, span)
}
func (s *carrierSpyCodecRegistry) CheckWireFit(t spec.Type, family string, isStream bool, prof spec.Profile, span spec.Span) *spec.Diag {
	return s.inner.CheckWireFit(t, family, isStream, prof, span)
}
func (s *carrierSpyCodecRegistry) ComputeInterfaceDigest(mod *spec.ModuleIR) (string, error) {
	return s.inner.ComputeInterfaceDigest(mod)
}
func (s *carrierSpyCodecRegistry) ComputeTypeDigests(mod *spec.ModuleIR) (map[string]string, error) {
	return s.inner.ComputeTypeDigests(mod)
}
func (s *carrierSpyCodecRegistry) SourcePCMBytes(source []byte) (uint64, uint64, uint64, uint64, uint64) {
	return s.inner.SourcePCMBytes(source)
}
func (s *carrierSpyCodecRegistry) PayloadPCMBytes(tokens uint64) (uint64, uint64, uint64, bool) {
	return s.inner.PayloadPCMBytes(tokens)
}
