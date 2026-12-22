package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ReplayOptions configures strictly offline deterministic P2 replay.
// Notice: ReplayOptions intentionally has NO executor or EffectStub hook—
// offline replay NEVER invokes an external executor.
type ReplayOptions struct {
	Limits       *Limits
	Capabilities map[string]bool
	Authority    AuthorityChecker
	Migration    *CheckpointMigration
	// ExpectedTrace, if non-nil, is compared step-by-step during replay and returns
	// the exact first *ReplayMismatch on divergence.
	ExpectedTrace *ReplayTrace
}

// TraceEntry captures the exact observable state, requests, reply, rejection, and
// pending-ticket snapshot after one replayed event.
type TraceEntry struct {
	Index           int             `json:"index"`
	Event           AdmittedEvent   `json:"event"`
	Transition      Transition      `json:"transition"`
	PendingTickets  []PendingTicket `json:"pending_tickets,omitempty"`
	CheckpointHash  string          `json:"checkpoint_hash"`
}

// ReplayTrace is the complete deterministic offline trace emitted by Replay.
type ReplayTrace struct {
	Module                string          `json:"module"`
	VersionPins           ir.VersionPins  `json:"version_pins"`
	InitialCheckpointHash string          `json:"initial_checkpoint_hash"`
	FinalCheckpoint       Checkpoint      `json:"final_checkpoint"`
	Entries               []TraceEntry    `json:"entries"`
	TotalUsage            Usage           `json:"total_usage"`
	TraceDigest           string          `json:"trace_digest"`
}

// ReplayMismatch identifies the exact first divergent event and field between two replay traces.
type ReplayMismatch struct {
	StepIndex int    `json:"step_index"`
	EventSeq  uint64 `json:"event_seq"`
	Field     string `json:"field"`
	Want      string `json:"want"`
	Got       string `json:"got"`
}

// Error implements the error interface.
func (m *ReplayMismatch) Error() string {
	if m == nil {
		return ""
	}
	return fmt.Sprintf("%s: replay mismatch at step %d (event seq %d) field %s: want %s, got %s",
		ErrReplayMismatch, m.StepIndex, m.EventSeq, m.Field, m.Want, m.Got)
}

// Replay deterministically replays recordedEvents from cp against pinned prog strictly offline
// with ZERO external executor calls. It enforces VersionPins on Restore, exact budgets,
// and all 5 P2 failure windows, returning the full ReplayTrace (and optional first *ReplayMismatch).
func Replay(prog *ir.Program, cp Checkpoint, recordedEvents []AdmittedEvent, opts *ReplayOptions) (*ReplayTrace, *ReplayMismatch, error) {
	mOpts := &MachineOptions{
		ReplayMode: true,
	}
	if opts != nil {
		mOpts.Limits = opts.Limits
		mOpts.Capabilities = opts.Capabilities
		mOpts.Authority = opts.Authority
		mOpts.Migration = opts.Migration
	}

	mach, err := Restore(prog, cp, mOpts)
	if err != nil {
		return nil, nil, err
	}
	initCP, err := mach.Checkpoint()
	if err != nil {
		return nil, nil, err
	}

	trace := &ReplayTrace{
		Module:                prog.Module,
		VersionPins:           mach.VersionPins(),
		InitialCheckpointHash: initCP.CheckpointDigest,
		Entries:               make([]TraceEntry, 0, len(recordedEvents)),
	}

	var stepBudget *Limits
	if opts != nil && opts.Limits != nil {
		stepBudget = opts.Limits
	}

	for i, ev := range recordedEvents {
		tr, err := mach.Step(ev, stepBudget)
		if err != nil {
			return nil, nil, err
		}
		curCP, err := mach.Checkpoint()
		if err != nil {
			return nil, nil, err
		}
		entry := TraceEntry{
			Index:          i,
			Event:          ev.Clone(),
			Transition:     tr,
			PendingTickets: mach.PendingTickets(),
			CheckpointHash: curCP.CheckpointDigest,
		}
		trace.Entries = append(trace.Entries, entry)
		trace.TotalUsage.Add(tr.BudgetUsed)

		if opts != nil && opts.ExpectedTrace != nil {
			if i >= len(opts.ExpectedTrace.Entries) {
				mm := &ReplayMismatch{
					StepIndex: i,
					EventSeq:  ev.Seq,
					Field:     "length",
					Want:      fmt.Sprintf("%d", len(opts.ExpectedTrace.Entries)),
					Got:       fmt.Sprintf("%d", i+1),
				}
				return trace, mm, nil
			}
			if mm := compareTraceEntry(i, opts.ExpectedTrace.Entries[i], entry); mm != nil {
				return trace, mm, nil
			}
		}
	}

	finalCP, err := mach.Checkpoint()
	if err != nil {
		return nil, nil, err
	}
	trace.FinalCheckpoint = finalCP
	trace.TraceDigest = computeReplayTraceDigest(trace)

	if opts != nil && opts.ExpectedTrace != nil {
		if mm := CompareReplayTraces(opts.ExpectedTrace, trace); mm != nil {
			return trace, mm, nil
		}
	}
	return trace, nil, nil
}

// CompareReplayTraces returns the first field-level divergence between want and got, or nil if identical.
func CompareReplayTraces(want, got *ReplayTrace) *ReplayMismatch {
	if want == nil && got == nil {
		return nil
	}
	if want == nil || got == nil {
		return &ReplayMismatch{StepIndex: -1, Field: "trace", Want: fmt.Sprintf("%v", want != nil), Got: fmt.Sprintf("%v", got != nil)}
	}
	if want.VersionPins != got.VersionPins {
		return &ReplayMismatch{StepIndex: -1, Field: "version_pins", Want: fmt.Sprintf("%+v", want.VersionPins), Got: fmt.Sprintf("%+v", got.VersionPins)}
	}
	if want.InitialCheckpointHash != got.InitialCheckpointHash {
		return &ReplayMismatch{StepIndex: -1, Field: "initial_checkpoint_hash", Want: want.InitialCheckpointHash, Got: got.InitialCheckpointHash}
	}
	limit := len(want.Entries)
	if len(got.Entries) < limit {
		limit = len(got.Entries)
	}
	for i := 0; i < limit; i++ {
		if mm := compareTraceEntry(i, want.Entries[i], got.Entries[i]); mm != nil {
			return mm
		}
	}
	if len(want.Entries) != len(got.Entries) {
		return &ReplayMismatch{
			StepIndex: limit,
			Field:     "entries.length",
			Want:      fmt.Sprintf("%d", len(want.Entries)),
			Got:       fmt.Sprintf("%d", len(got.Entries)),
		}
	}
	if want.FinalCheckpoint.CheckpointDigest != got.FinalCheckpoint.CheckpointDigest {
		return &ReplayMismatch{
			StepIndex: len(want.Entries),
			Field:     "final_checkpoint_digest",
			Want:      want.FinalCheckpoint.CheckpointDigest,
			Got:       got.FinalCheckpoint.CheckpointDigest,
		}
	}
	return nil
}

func compareTraceEntry(idx int, w, g TraceEntry) *ReplayMismatch {
	wt, gt := w.Transition, g.Transition
	seq := gt.EventSeq
	if wt.EventSeq != gt.EventSeq {
		return &ReplayMismatch{idx, seq, "event_seq", fmt.Sprint(wt.EventSeq), fmt.Sprint(gt.EventSeq)}
	}
	if wt.Accepted != gt.Accepted {
		return &ReplayMismatch{idx, seq, "accepted", fmt.Sprint(wt.Accepted), fmt.Sprint(gt.Accepted)}
	}
	if wt.Epoch != gt.Epoch {
		return &ReplayMismatch{idx, seq, "epoch", fmt.Sprint(wt.Epoch), fmt.Sprint(gt.Epoch)}
	}
	if wt.ClockMS != gt.ClockMS {
		return &ReplayMismatch{idx, seq, "clock_ms", fmt.Sprint(wt.ClockMS), fmt.Sprint(gt.ClockMS)}
	}
	if wt.StateDigest != gt.StateDigest {
		return &ReplayMismatch{idx, seq, "state_digest", wt.StateDigest, gt.StateDigest}
	}
	if wt.Reply.Kind != gt.Reply.Kind || wt.Reply.Reason != gt.Reply.Reason || wt.Reply.Value.Digest() != gt.Reply.Value.Digest() {
		return &ReplayMismatch{idx, seq, "reply", fmt.Sprintf("%s/%s/%s", wt.Reply.Kind, wt.Reply.Reason, wt.Reply.Value.String()), fmt.Sprintf("%s/%s/%s", gt.Reply.Kind, gt.Reply.Reason, gt.Reply.Value.String())}
	}
	wRej, gRej := "", ""
	if wt.Rejection != nil {
		wRej = fmt.Sprintf("%s:%s:rel=%v:held=%v", wt.Rejection.Code, wt.Rejection.Reason, wt.Rejection.ReservationReleased, wt.Rejection.HeldForReconciliation)
	}
	if gt.Rejection != nil {
		gRej = fmt.Sprintf("%s:%s:rel=%v:held=%v", gt.Rejection.Code, gt.Rejection.Reason, gt.Rejection.ReservationReleased, gt.Rejection.HeldForReconciliation)
	}
	if wRej != gRej {
		return &ReplayMismatch{idx, seq, "rejection", wRej, gRej}
	}
	wReqs, _ := json.Marshal(wt.Requests)
	gReqs, _ := json.Marshal(gt.Requests)
	if string(wReqs) != string(gReqs) {
		return &ReplayMismatch{idx, seq, "requests", string(wReqs), string(gReqs)}
	}
	wTkts, _ := json.Marshal(w.PendingTickets)
	gTkts, _ := json.Marshal(g.PendingTickets)
	if string(wTkts) != string(gTkts) {
		return &ReplayMismatch{idx, seq, "pending_tickets", string(wTkts), string(gTkts)}
	}
	if w.CheckpointHash != g.CheckpointHash {
		return &ReplayMismatch{idx, seq, "checkpoint_hash", w.CheckpointHash, g.CheckpointHash}
	}
	return nil
}

func computeReplayTraceDigest(t *ReplayTrace) string {
	cp := *t
	cp.TraceDigest = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
