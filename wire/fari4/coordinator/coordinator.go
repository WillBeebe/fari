// Package coordinator runs the bounded StatusOf / IsReady group protocol.
// Fari owns the transition and declares every effect. Only Run invokes a
// transport. Replay uses the same checked code without an effect executor.
package coordinator

import (
	"encoding/binary"
	"errors"
	"fmt"

	p "github.com/WillBeebe/fari/wire/fari4/coordinator/internal/coordpolicy"
)

// Expose the checked vocabulary without maintaining a second set of tag numbers.
type (
	Operation    = p.Operation
	Payload      = p.Payload
	Join         = p.Join
	Signal       = p.Signal
	Phase        = p.Phase
	Continuation = p.Continuation
	Outcome      = p.Outcome
	Effect       = p.Effect
	Decision     = p.Decision
	Ticket       = p.Ticket
	Reply        = p.Reply
	State        = p.State
)

const (
	SourceSHA256   = p.SourceSHA256
	StatusOf       = p.OperationStatusOf
	IsReady        = p.OperationIsReady
	Empty          = p.PayloadEmpty
	Ready          = p.PayloadReady
	Blocked        = p.PayloadBlocked
	Done           = p.PayloadDone
	Yes            = p.PayloadYes
	No             = p.PayloadNo
	FirstVerified  = p.JoinFirstVerified
	AllAgree       = p.JoinAllAgree
	Start          = p.SignalStart
	Accepted       = p.SignalAccepted
	Refused        = p.SignalRefused
	Uncertain      = p.SignalUncertain
	Retry          = p.SignalRetry
	GiveUp         = p.SignalGiveUp
	Response       = p.SignalResponse
	Fault          = p.SignalFault
	Timeout        = p.SignalTimeout
	Cancel         = p.SignalCancel
	Replaced       = p.SignalReplaced
	Restart        = p.SignalRestart
	Tick           = p.SignalTick
	Drained        = p.SignalDrained
	Offered        = p.PhaseOffered
	Live           = p.PhaseLive
	Restored       = p.PhaseRestored
	Retired        = p.PhaseRetired
	Answered       = p.PhaseAnswered
	Failed         = p.PhaseFailed
	Draining       = p.PhaseDraining
	Settled        = p.PhaseSettled
	Idle           = p.ContinuationIdle
	Collect        = p.ContinuationCollect
	Drain          = p.ContinuationDrain
	Finished       = p.ContinuationFinished
	Pending        = p.OutcomePending
	LeftWon        = p.OutcomeLeftWon
	RightWon       = p.OutcomeRightWon
	Agreement      = p.OutcomeAgreement
	Disagreement   = p.OutcomeDisagreement
	NoWinner       = p.OutcomeNoWinner
	Deadline       = p.OutcomeDeadline
	Cancelled      = p.OutcomeCancelled
	Restarted      = p.OutcomeRestarted
	ChannelChanged = p.OutcomeChannelChanged
	NoEffect       = p.EffectNoEffect
	Submit         = p.EffectSubmit
	RestorePermit  = p.EffectRestorePermit
	RetireAttempt  = p.EffectRetireAttempt
	CancelAndDrain = p.EffectCancelAndDrain
	ForceRetire    = p.EffectForceRetire
	Applied        = p.DecisionApplied
	Capacity       = p.DecisionCapacity
	Stale          = p.DecisionStale
	BadSequence    = p.DecisionBadSequence
	Invalid        = p.DecisionInvalid
	NoAuthority    = p.DecisionNoAuthority
	RetryLimit     = p.DecisionRetryLimit
	Unverified     = p.DecisionUnverified
	WrongAnswer    = p.DecisionWrongAnswer
	Closed         = p.DecisionClosed
	Expired        = p.DecisionExpired
)

// Call is immutable for the entire group. Times are milliseconds from the
// original start. WorkBy is the exclusive reply cutoff. DrainBy includes
// cleanup for both members and all retries.
type Call struct {
	Epoch, Invocation uint64
	Operation         Operation
	TaskID            [16]byte
	Join              Join
	WorkBy, DrainBy   uint64
}

// Binding identifies a single attempt. IDs are assigned by the trusted host.
// Permit numbers increase within a peer and channel for each new grant.
type Binding struct{ Peer, Channel, Attempt, Permit uint64 }

// Event represents one observed delivery. Other supplies the second member
// for Start and a proposed successor binding for Retry. Receipt IDs refer to
// immutable verified evidence held by the host for this exact exchange.
type Event struct {
	Signal                          Signal
	Call                            Call
	At                              uint64
	Binding, Other                  Binding
	Seq                             uint64
	RequestReceipt, ResponseReceipt uint64
	Verified                        bool
	Value                           Payload
	Reason                          string
}

func (b Binding) lower() (p.Binding, error) {
	return p.NewBinding(b.Peer, b.Channel, b.Attempt, b.Permit)
}

func (e Event) lower() (p.Event, error) {
	c := e.Call
	call, err := p.NewCall(c.Epoch, c.Invocation, c.Operation, binary.BigEndian.Uint64(c.TaskID[:8]), binary.BigEndian.Uint64(c.TaskID[8:]), c.Join, c.WorkBy, c.DrainBy)
	if err != nil {
		return p.Event{}, err
	}
	binding, err := e.Binding.lower()
	if err != nil {
		return p.Event{}, err
	}
	other, err := e.Other.lower()
	if err != nil {
		return p.Event{}, err
	}
	// A missing payload is never an explicitly verified empty response.
	if e.Signal != Response && e.Value == 0 {
		e.Value = Empty
	}
	answer, err := p.NewAnswer(e.Value, e.Reason)
	if err != nil {
		return p.Event{}, err
	}
	return p.NewEvent(e.Signal, call, e.At, binding, other, e.Seq, e.RequestReceipt, e.ResponseReceipt, e.Verified, answer)
}

// Trace records the actual order at the serial owner. Each pair of entries
// shares an index. Snapshots and receipt IDs are evidence, never authority.
type Trace struct {
	Epoch   uint64
	Events  []Event
	Replies []Reply
}

// Winner returns the recorded first verified reply including sender, attempt,
// request receipt, response receipt and payload. Empty is present.
func (t Trace) Winner() (Ticket, bool) {
	if len(t.Replies) > 0 {
		last := t.Replies[len(t.Replies)-1].Snapshot()
		switch last.Outcome() {
		case LeftWon:
			return last.Left(), true
		case RightWon:
			return last.Right(), true
		}
	}
	return Ticket{}, false
}

// A live call has at most four attempts and two drain acknowledgements.
// A larger trace limit permits duplicates and multi-epoch replay controls.
const maxEvents = 64

func (t *Trace) advance(e Event) (Reply, error) {
	if len(t.Events) >= maxEvents {
		return Reply{}, errors.New("coordinator trace capacity exceeded")
	}
	event, err := e.lower()
	if err != nil {
		return Reply{}, err
	}
	var state State
	if n := len(t.Replies); n > 0 {
		state = t.Replies[n-1].Snapshot()
	} else {
		state, err = p.Initial(t.Epoch)
		if err != nil {
			return Reply{}, err
		}
	}
	step, err := p.NextTurn(state, event)
	if err != nil {
		return Reply{}, err
	}
	t.Events = append(t.Events, e)
	t.Replies = append(t.Replies, step.Reply())
	return step.Reply(), nil
}

// Replay reconstructs replies and declared effects in the recorded order.
// It has no executor, clock or side effects. A prefix can end suspended.
func Replay(epoch uint64, events []Event) (Trace, error) {
	t := Trace{Epoch: epoch}
	for i, e := range events {
		if _, err := t.advance(e); err != nil {
			return Trace{}, fmt.Errorf("event %d: %w", i, err)
		}
	}
	return t, nil
}
