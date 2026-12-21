# A two-peer request coordinator

The [checked Fari transition](../../wire/fari4/coordinator/internal/coordpolicy/actor.fari) runs on the reference interpreter, a generated Go owner and an OTP server. [Go](../../wire/fari4/coordinator/run.go) and [OTP](../../wire/fari4/coordinator/otp/fari_coordinator.erl) can both submit requests, cancel and drain work through a supplied transport. [Replay](../../wire/fari4/coordinator/coordinator.go) reconstructs decisions and effects from recorded events without a clock or transport.

From the Fari root, run the following with Go 1.26+ and OTP 27+.

```sh
FARI_REQUIRE_OTP=1 go -C wire test -race -count=1 -v ./fari4/coordinator/...
go -C wire run ./internal/selfhost
out=$(mktemp -d)
go -C wire run ./cmd/faric erlang -async -o "$out/coord.erl" fari4/coordinator/internal/coordpolicy/actor.fari
erlc -Werror -o "$out" "$out/coord.erl" wire/fari4/coordinator/otp/fari_coordinator.erl
```

[The parity test](../../wire/fari4/coordinator/parity_test.go) checks expected decisions and effects, rebuilds the committed Go library, compares every reply and snapshot with the interpreter and runs the same traces against the native OTP server. A snapshot includes the continuation, both bindings, phases, next sequences, permit flags, answers and both receipt IDs per ticket. The test covers a recorded live race, both race winners, duplicate and reordered callbacks, exhausted capacity, retries after refusal and uncertain delivery, agreement, disagreement, timeout, channel replacement, cancellation, restart and hard retirement.

## Contract

This profile specializes the two request cases in [requests.fari](../../examples/fari4/requests.fari). A task ID occupies 16 bytes, passed as two big-endian UInts. The message contract uses closed choices and records supported by [the local actor target](async.md). Fari checks the relationship between operation and answer at the transition.

| Operation | Allowed verified payloads |
| --- | --- |
| StatusOf | Ready, Done, Blocked with a printable reason of 1–192 bytes, Empty |
| IsReady | Yes, No, Empty |

Only Blocked accepts a reason. Empty is an explicit payload. An absent payload on a response fails validation. Unsupported operations fail generated admission. The coordinator accepts exactly two distinct peer identities. It can select the first verified response or require both peers to agree on the entire answer. A FirstVerified result identifies the winning slot even when its answer is Empty. A failed pair yields NoWinner. A round deadline yields Deadline.

The transport must authenticate peer, channel, invocation, attempt and receipts before asserting verification. Receipt IDs are nonzero references to immutable request and response evidence owned by that transport and scoped to the exact exchange. The Fari rule checks the complete call and binding, current sequence, verified bit, request citation and response shape. The host allocates fresh epochs and grants and retains the actual evidence. A recorded ID alone confers no authority.

## Transitions and bounds

A Start at sequence zero reserves both slots atomically and emits two Submit effects. The call supplies work and drain cutoffs in milliseconds from the original start. Both children and every retry share the same budget with `0 < work_by < drain_by <= 60000`. Changing any call field breaks correlation.

| Input | State change and declared effect |
| --- | --- |
| Accepted, sequence 1 | Bind the nonzero request receipt and hold one live ticket at sequence 2. |
| Refused, sequence 1 | Restore the unspent permit. A retry may reuse it with a greater attempt number. |
| Uncertain, sequence 1 | Retire the attempt. A retry requires a greater permit number and a greater attempt number on the same peer and channel. |
| Retry or GiveUp, sequence 2 | Admit at most one retry per slot or close the retry opportunity. A fresh attempt begins at sequence 1. |
| Response, sequence 2 | Consume a live ticket only after verification. Preserve the sender, both receipts and the answer. |
| Fault or Timeout | Settle an outstanding submission or ticket. Duplicate callbacks cannot settle it again. |
| Cancel, Restart or Replaced | Close the group and cancel outstanding work. A replacement must name the affected binding. |
| Drained | Acknowledge stopped work using its outstanding sequence. Keep the slot reserved until acknowledgement or hard retirement. |
| Tick | Drive expiration during idle periods. At the work cutoff cancel pending work. At the drain cutoff retire remaining local tickets. |

The continuation is Idle, Collect, Drain or Finished. Control events Tick, Cancel and Restart use sequence zero. A subsequent Start on the same owner requires Finished and a strictly greater epoch. A host that creates a new owner must allocate a fresh epoch itself. Replacing a channel ends this invocation.

Submission can finish while cancellation is in progress. The coordinator still accepts an exact sequence-one acknowledgement for a pending submission. Refused restores the permit once, Uncertain retires it, and Accepted keeps the request receipt and requires a sequence-two drain acknowledgement. This applies at the work cutoff too. Acknowledgements cannot reopen a decided group or trigger a new retry during drain. From the hard drain cutoff onward, a late refusal can no longer restore authority.

Both runners admit at most four attempts per group. Two workers can each report admission, delivery and stop. A retry starts only after the owner consumes its predecessor's stop. The two cutoffs and one parent cancellation bring the maximum to nine queued publications. Go timestamps each publication under the queue lock. On OTP a private inbox process timestamps and forwards publications to the owner in order. The first verified reply published before the work cutoff wins a race even when the owner resumes after that cutoff. A reply published exactly at the cutoff loses.

A worker that stops before reporting admission leaves the submission uncertain. Only an explicit refusal can restore its permit. A stopped worker with a live ticket instead produces a fault.

The transport must stop when cancelled. A missed drain deadline returns `ErrDrainTimeout` and closes local tickets. The host must quarantine unacknowledged external work. Cancellation cannot undo a completed effect or forcibly stop a Go callback that ignores its context.

## Go host

```go
start := coordinator.Event{
    Signal: coordinator.Start,
    Call: coordinator.Call{
        Epoch: 7, Invocation: 21, Operation: coordinator.StatusOf,
        TaskID: [16]byte{15: 42}, Join: coordinator.FirstVerified,
        WorkBy: 1000, DrainBy: 1250,
    },
    Binding: coordinator.Binding{Peer: 11, Channel: 41, Attempt: 1, Permit: 8},
    Other:   coordinator.Binding{Peer: 22, Channel: 42, Attempt: 1, Permit: 9},
}
trace, err := coordinator.Run(ctx, start, transport)
if err != nil {
    return err
}
winner, present := trace.Winner()
```

The [live tests](../../wire/fari4/coordinator/coordinator_test.go) show how to implement the transport and replay its observed order. In `Delivery.Call` and `Delivery.Binding`, return the authenticated identity from the delivery. Each worker checks that identity against its assigned attempt before forwarding a result to Fari. A misdirected response cannot settle the sibling's ticket, even when peers use identical receipt IDs. A missing admission receipt counts as uncertain delivery.

Replay accepts up to 64 recorded events per call, including incomplete prefixes. It never invokes a submitter.

## OTP host

Pass the same Start event map accepted by the generated `coord` server and a transport function to `fari_coordinator:run(Start, Submit)`. For example, a test transport can answer a StatusOf request with an explicit empty result.

```erlang
Submit = fun(Call, Binding, _RemainingMs) ->
    RequestId = maps:get(peer, Binding),
    {accepted, RequestId, fun(_WaitMs) ->
        {response, Call, Binding, RequestId, RequestId + 100, true,
         #{value => 'Empty', reason => <<>>}}
    end}
end,
{ok, Turns} = fari_coordinator:run(Start, Submit).
```

Real transports must authenticate both identities and both receipt references. The submitter can also return `{refused, Retry}` or `{uncertain, Retry}`, with a proposed successor binding or `none`. The waiter may report `{'Fault', Call, Binding}`, `{'Timeout', Call, Binding}` or `{'Replaced', Call, Binding}`. Use the remaining budget for every operation, including [remote requests](async.md). A remote timeout can leave delivery uncertain. Local cancellation cannot withdraw a request already delivered to another node.

Call `fari_coordinator:run(Start, Submit, Ref)` with a fresh reference to enable `fari_coordinator:cancel(CallerPid, Ref)` from another process. The host forwards one cancellation and consumes duplicate requests for that reference during the call. Caller death also triggers cancellation. A private supervisor owns the generated actor and at most two temporary submitters. A blocked worker receives shutdown at cancellation and is killed at the hard cutoff. Hard retirement returns `{error, drain_timeout, Turns}`. Worker failure never restarts a submitted effect. A new invocation needs a fresh epoch.

When hosting the generated actor directly with `coord:start_supervisor/2`, the coordinator's pure `actor_epoch(State) -> UInt` export reports the current call epoch. The worker records each advance with its supervisor before returning the turn. If an actor starts at 7, finishes that call and starts 8, a crash now gives its replacement epoch 9. Redeliveries from 7 and 8 cannot start a new submission or win a receipt. Exhausting the unsigned 64-bit range stops restart. A new supervisor still needs a fresh range.

The [live OTP tests](../../wire/fari4/coordinator/otp/fari_coordinator_test.erl) replay each recorded `{Event, Reply}` in order with `coord:request/3` on a fresh actor. Only the live runner invokes the submitter. These tests use controlled local transports and check that workers and tickets are gone when the run returns. The profile provides in-memory coordination, with no durable recovery or network delivery guarantees.
