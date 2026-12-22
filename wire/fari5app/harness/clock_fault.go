package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// GoldenTraceFromReplay converts an eval.ReplayTrace into a deterministic GoldenTrace.
func GoldenTraceFromReplay(scenario string, rt *eval.ReplayTrace, spans []ir.Span) *GoldenTrace {
	if rt == nil {
		return nil
	}
	steps := make([]GoldenStep, len(rt.Entries))
	for i, e := range rt.Entries {
		var sp ir.Span
		if i < len(spans) {
			sp = spans[i]
		}
		var rejCode eval.ErrCode
		var rejReason string
		if e.Transition.Rejection != nil {
			rejCode = e.Transition.Rejection.Code
			rejReason = string(e.Transition.Rejection.Reason)
		}
		steps[i] = GoldenStep{
			StepIndex:       e.Index,
			EventSeq:        e.Transition.EventSeq,
			EventKind:       e.Transition.EventKind,
			ClockMS:         e.Transition.ClockMS,
			Epoch:           e.Transition.Epoch,
			Accepted:        e.Transition.Accepted,
			StateDigest:     e.Transition.StateDigest,
			ReplySummary:    fmt.Sprintf("%s:%s:%s", e.Transition.Reply.Kind, e.Transition.Reply.Reason, e.Transition.Reply.Value.Digest()),
			RejectionCode:   rejCode,
			RejectionReason: rejReason,
			PendingCount:    len(e.PendingTickets),
			CheckpointHash:  e.CheckpointHash,
			Span:            sp,
		}
	}
	gt := &GoldenTrace{
		Schema:                GoldenSchemaVersion,
		Module:                rt.Module,
		Scenario:              scenario,
		VersionPins:           rt.VersionPins,
		InitialCheckpointHash: rt.InitialCheckpointHash,
		FinalCheckpointHash:   rt.FinalCheckpoint.CheckpointDigest,
		TraceDigest:           rt.TraceDigest,
		Steps:                 steps,
	}
	gt.Digest = computeGoldenDigest(gt)
	return gt
}

func computeGoldenDigest(gt *GoldenTrace) string {
	cp := *gt
	cp.Digest = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// CompareGoldenTraces finds the exact first divergence (step, seq, field, want, got, span)
// between want and got GoldenTraces, or nil if identical.
func CompareGoldenTraces(want, got *GoldenTrace) *eval.ReplayMismatch {
	if want == nil && got == nil {
		return nil
	}
	if want == nil || got == nil {
		return &eval.ReplayMismatch{StepIndex: -1, Field: "golden_trace", Want: fmt.Sprint(want != nil), Got: fmt.Sprint(got != nil)}
	}
	if want.VersionPins != got.VersionPins {
		return &eval.ReplayMismatch{StepIndex: -1, Field: "version_pins", Want: want.VersionPins.InterfaceDigest, Got: got.VersionPins.InterfaceDigest}
	}
	if want.InitialCheckpointHash != got.InitialCheckpointHash {
		return &eval.ReplayMismatch{StepIndex: -1, Field: "initial_checkpoint_hash", Want: want.InitialCheckpointHash, Got: got.InitialCheckpointHash}
	}
	lim := len(want.Steps)
	if len(got.Steps) < lim {
		lim = len(got.Steps)
	}
	for i := 0; i < lim; i++ {
		w := want.Steps[i]
		g := got.Steps[i]
		if w.EventSeq != g.EventSeq {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "event_seq", Want: fmt.Sprint(w.EventSeq), Got: fmt.Sprint(g.EventSeq)}
		}
		if w.Accepted != g.Accepted {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "accepted", Want: fmt.Sprint(w.Accepted), Got: fmt.Sprint(g.Accepted)}
		}
		if w.Epoch != g.Epoch {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "epoch", Want: fmt.Sprint(w.Epoch), Got: fmt.Sprint(g.Epoch)}
		}
		if w.ClockMS != g.ClockMS {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "clock_ms", Want: fmt.Sprint(w.ClockMS), Got: fmt.Sprint(g.ClockMS)}
		}
		if w.StateDigest != g.StateDigest {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "state_digest", Want: w.StateDigest, Got: g.StateDigest}
		}
		if w.ReplySummary != g.ReplySummary {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "reply", Want: w.ReplySummary, Got: g.ReplySummary}
		}
		if w.PendingCount != g.PendingCount {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "pending_count", Want: fmt.Sprint(w.PendingCount), Got: fmt.Sprint(g.PendingCount)}
		}
		if w.CheckpointHash != g.CheckpointHash {
			return &eval.ReplayMismatch{StepIndex: i, EventSeq: g.EventSeq, Field: "checkpoint_hash", Want: w.CheckpointHash, Got: g.CheckpointHash}
		}
	}
	if len(want.Steps) != len(got.Steps) {
		return &eval.ReplayMismatch{StepIndex: lim, Field: "steps.length", Want: fmt.Sprint(len(want.Steps)), Got: fmt.Sprint(len(got.Steps))}
	}
	if want.FinalCheckpointHash != got.FinalCheckpointHash {
		return &eval.ReplayMismatch{StepIndex: len(want.Steps), Field: "final_checkpoint_hash", Want: want.FinalCheckpointHash, Got: got.FinalCheckpointHash}
	}
	return nil
}

// plannedEvent carries one fault-scheduled step along with its source span.
type plannedEvent struct {
	Event       eval.AdmittedEvent
	Span        ir.Span
	Corrupt     bool
	BudgetTight bool
	CrashAfter  bool
}

// BuildFaultedSchedule converts a ScenarioSpec's events and faults into a deterministic
// planned event stream under clk, recording every AppliedFault.
func BuildFaultedSchedule(
	rawEvents []eval.AdmittedEvent,
	rawSpans []ir.Span,
	faults []ir.FaultInjectionSpec,
	clk *VirtualClock,
) ([]plannedEvent, []AppliedFault) {
	items := make([]plannedEvent, len(rawEvents))
	for i, ev := range rawEvents {
		var sp ir.Span
		if i < len(rawSpans) {
			sp = rawSpans[i]
		}
		items[i] = plannedEvent{Event: ev.Clone(), Span: sp}
	}

	var applied []AppliedFault
	faultsByStep := make(map[int][]ir.FaultInjectionSpec)
	for _, f := range faults {
		faultsByStep[f.AtStep] = append(faultsByStep[f.AtStep], f)
	}

	out := make([]plannedEvent, 0, len(items)+len(faults))
	delayAccum := int64(0)

	for i := 0; i < len(items); i++ {
		cur := items[i]
		cur.Event.TimestampMS += delayAccum
		if clk != nil {
			clk.AdvanceTo(cur.Event.TimestampMS)
		}
		fs := faultsByStep[i]
		dropped := false
		reorderNext := false
		duplicate := false

		for _, f := range fs {
			if f.TargetTicket != "" && cur.Event.TicketID != "" && cur.Event.TicketID != f.TargetTicket {
				continue
			}
			rec := AppliedFault{
				AtStep:    i,
				FaultKind: f.Kind,
				TicketID:  f.TargetTicket,
				DelayMS:   f.DelayMS,
				VirtualMS: cur.Event.TimestampMS,
				Span:      f.Span,
			}
			switch f.Kind {
			case ir.FaultDrop:
				dropped = true
				rec.EffectDesc = fmt.Sprintf("dropped event seq=%d kind=%s", cur.Event.Seq, cur.Event.Kind)
			case ir.FaultDuplicate:
				duplicate = true
				rec.EffectDesc = fmt.Sprintf("duplicated event seq=%d kind=%s", cur.Event.Seq, cur.Event.Kind)
			case ir.FaultReorder:
				reorderNext = true
				rec.EffectDesc = fmt.Sprintf("reordered step %d with next event", i)
			case ir.FaultDelay:
				d := int64(f.DelayMS)
				if d <= 0 {
					d = 100
				}
				delayAccum += d
				cur.Event.TimestampMS += d
				if clk != nil {
					clk.AdvanceTo(cur.Event.TimestampMS)
					rec.VirtualMS = clk.NowMS()
				}
				rec.EffectDesc = fmt.Sprintf("delayed event by +%dms to %dms", d, cur.Event.TimestampMS)
			case ir.FaultTimeout:
				d := int64(f.DelayMS)
				if d <= 0 {
					d = 60000
				}
				delayAccum += d
				cur.Event.TimestampMS += d
				if clk != nil {
					clk.AdvanceTo(cur.Event.TimestampMS)
					rec.VirtualMS = clk.NowMS()
				}
				if f.TargetTicket != "" || cur.Event.TicketID != "" {
					cur.Event.Kind = eval.EventCancelTicket
					cur.Event.Reason = "timeout"
				}
				rec.EffectDesc = fmt.Sprintf("injected timeout cancel after +%dms", d)
			case ir.FaultCrashRestart:
				cur.CrashAfter = true
				rec.EffectDesc = fmt.Sprintf("injected checkpoint/restore crash-restart epoch bump after step %d", i)
			case ir.FaultCorruptPayload:
				cur.Corrupt = true
				rec.EffectDesc = fmt.Sprintf("corrupted payload/checkpoint digest at step %d", i)
			case ir.FaultExhaustBudget:
				cur.BudgetTight = true
				rec.EffectDesc = fmt.Sprintf("tightened execution budget to MaxSteps=1 at step %d", i)
			}
			applied = append(applied, rec)
		}

		if reorderNext && i+1 < len(items) {
			next := items[i+1]
			next.Event.TimestampMS += delayAccum
			items[i+1] = cur
			cur = next
		}
		if dropped {
			continue
		}
		out = append(out, cur)
		if duplicate {
			dup := cur
			dup.Event = cur.Event.Clone()
			dup.CrashAfter = false
			out = append(out, dup)
		}
	}

	var seqCounter uint64
	var lastTS int64
	for i := range out {
		seqCounter++
		out[i].Event.Seq = seqCounter
		if i == 0 || out[i].Event.TimestampMS > lastTS {
			lastTS = out[i].Event.TimestampMS
		} else {
			out[i].Event.TimestampMS = lastTS
		}
	}

	return out, applied
}
