# An asynchronous language for Catena

Give Fari ownership of the rules of a conversation. A program should be able to ask *did the flash coincide with the tone?*, receive evidence from four producers, revise a preview and release one final answer. It should survive a producer restart without using a frame from the previous call. A Go application and an Elixir application should be able to run the same rule and explain the same result.

V3, V4 and V5 below are **architecture milestones**. The [Fari 3 source edition](fari3.md), [Fari 4 type system](fari4/README.md), HTML surface profiles and wire versions have their own compatibility contracts. This plan requires no new source header.

The experimental [Fari 5 source edition](fari5.md) builds on these milestones. Its [implementation plan](fari5-plan.md) tracks the compiler, the live Comlink and Nectere demonstration and the release checks for Catena 1.0.

## Executable scope

| Milestone | Implemented profile | Remaining boundary |
| --- | --- | --- |
| V3 | [Pinned library interfaces](fari4/modules.md), two downstream builds, provider replacement and protocol, effect and PCM refusal | A pure Go library ABI with reusable closed values. Unsupported exported representations fail explicitly. |
| V4 | [Two-peer coordinator](fari4/coordinator.md), [OTP and Elixir](fari4/async.md), and a checked voice turn in Nectere | Go and OTP run live two-peer calls and replay the same transitions. The host authenticates receipts and supplies fresh authority. |
| V5 | [Timed media](fari4/media.md) and [paired evaluation](fari4/media-eval.md) on two clips and six voices | The timing task uses constructed pairs and revised prompts. The fit and evaluation sets separate speakers and scenes. Broader perception quality remains open. |

Run `go -C wire run ./internal/selfhost` and `./scripts/check-differential.sh` to check the generated libraries and all three profiles. The cross-repository voice demo is exercised with `go test -race ./internal/voicegraph/... ./internal/server -run 'Voice|Draft'` from the Nectere checkout.

## Run the first experiment

From the Fari root run

```sh
go -C wire run ./cmd/observation-demo
go -C wire test -race ./internal/observation/... ./actor ./fari4/sessions
go -C wire run ./internal/selfhost
```

| Text cue | Reference brightness | Two video frames | Two audio blocks | Verdict |
| --- | ---: | --- | --- | --- |
| together | 128 | 32 then 224 | silence then tone | match |
| together | 128 | 224 then 32 | silence then tone | mismatch |

The [producer example](../wire/cmd/observation-demo/main.go) delivers a UTF-8 cue, a still image, two ordered frames and two 20 ms audio blocks concurrently. The [typed actor target](fari4/async.md) compiles the same state transition to a Go mailbox owner and an OTP server. [Fari](../wire/internal/observation/internal/mediapolicy/actor.fari) declares the PCM layout, admits events, checks completeness and decides the answer. An end event seals the window. Cancel retires it. Missing evidence yields an incomplete report. Ambiguous evidence yields an unclear verdict.

[Tests](../wire/internal/observation/observation_test.go) cover all 180 interleavings that preserve order within each lane and put the end last. They vary each input independently, inject duplicates and gaps, and cancel a blocked owner. The signals are synthetic and already aligned. The host measures mean brightness and amplitude. The cue vocabulary has two words. This tests timing, delivery and decision semantics. General scene and speech recognition remain open.

## V3 · Make a module a reliable unit of replacement

Keep one [checked intermediate representation](fari4/09-compiler.md) and generate a library that callers can depend on. Start with the [round policy](../wire/internal/roundpolicy/policy.fari). Today the [Go actor runtime](../wire/actor/voting.go) and [Fari 4 session model](../wire/fari4/sessions/tally.go) share abstention, vote and winner decisions. The adapters preserve the difference between a failed legacy vote and a checked quorum diagnostic.

1. Publish a machine-readable interface for each module. Include public types, protocol states, permitted effects, ownership, bounds, target profile, ABI version and pinned imports. Track exact source identity separately from the public interface. A comment changes the source digest without invalidating a dependent type check.
2. Compile callers against that interface. Link resource and effect summaries before selecting a target. Reject incompatible imports and unsupported representations at their source spans. Give the editor the same diagnostics and explanations as the build. Keep the [two-stage rebuild](self-hosting.md) and independent behavior tests.
3. Move one complete decision at a time. Replay old inputs against both implementations offline, including refusals and invalid data. Keep a single live executor of effects. Switch the caller and remove the second rule once replay agrees.

**Exit test.** Two downstream modules build against pinned interfaces in clean checkouts. Old callers survive an implementation-only change. A changed protocol, effect or PCM layout fails before dispatch. A clean rebuild reproduces the generated libraries and their recorded decisions.

## V4 · Compile conversations to Go and OTP

The [conversation design](fari4/05-conversation.md) and [resource checker](../wire/fari4/uses/effects.go) describe more than the [Go executable target](../wire/fari4/codegen/exec.go) can run. The [local actor target](fari4/async.md) now runs pure typed turns on Go and OTP. Both agree with the interpreter across the 180 ordered interleavings in the media example. The next feature is a typed coordinator with an explicit deadline and ownership of each outstanding ticket.

Lower the coordinator to a bounded state machine. Each step consumes one event and the current state, then returns a new state and permitted effects. Suspend with a continuation identifier and live typed values. The host runs the effects and submits their results as events. Keep handlers single-reply and let coordinators own fan-out and joins. Start with the request and answer types in [requests.fari](../examples/fari4/requests.fari). Reject unsupported operations explicitly.

| Event | Rule the compiled program must enforce |
| --- | --- |
| Submission accepted | Bind one ticket to this peer, channel, invocation and attempt. |
| Refused before sending | Restore the unspent permit. |
| Delivery uncertain | Retire the attempt. Require fresh authority to retry. |
| Reply, timeout, cancellation or fault | Settle a live ticket once. Cancellation cannot undo an external effect. |
| First verified group reply | Preserve the sender and both receipts. An empty reply is present. Cancel and drain the remaining work. |
| Restart or delayed message | Require the current epoch and sequence. A reused display name cannot revive an old ticket. |

The live [Go result API](../wire/actor/script.go) already distinguishes an empty winner from no winner. A round deadline and failure of all group members still both produce no winner. Capture the cause separately before promising richer diagnostics.

Use the existing Go scheduler for local work, bounded queues, native I/O and cancellation. Use Erlang processes, monitors and OTP supervisors for isolation, restart and distribution. Give Elixir callers generated message types and an ordinary OTP interface. Bound mailbox admission, outstanding tickets, retries and elapsed time across the entire child tree. Preserve per-sender order and record the observed winner when two replies race. Replay consumes that event order. Independent live races may legitimately choose different winners.

Reuse [Nexum’s snapshot and suffix checks](https://github.com/WillBeebe/nexum/blob/main/obligation/store.go) when durable state must advance from a known head. Bind live attempts to the exact answered call as in [Comlink](https://github.com/WillBeebe/comlink/blob/main/handset/binary_call.go). Keep restartable in-memory conversations separate from [Eventum’s durable work](https://github.com/WillBeebe/eventum). A replay of recorded evidence must never resend speech or rerun a commit.

**Exit test.** Run the same admitted traces through the reference evaluator, Go and OTP. Compare decisions, ticket consumption, receipts and declared effects under reordered replies, duplicate delivery, exhausted capacity, cancellation, channel replacement and restart. Require bounded queues and zero leaked tickets. Put the first production caller behind [Nectere’s voice draft, cancel and final event tests](https://github.com/WillBeebe/nectere/blob/main/internal/server/voice_graph_test.go).

## V5 · Give media a clock and a type

A video is a stream of timed observations. Make a source, a measurement about it and permission to read it three distinct things. Carry a scoped immutable reference, source identity, track, epoch, sequence, rational time base, half-open interval, audience and transform lineage. Keep large buffers with the host. Pass bounded values or references in messages.

| Modality | Preserve in the contract |
| --- | --- |
| Text | Original UTF-8 bytes, spans, normalization and grapheme boundaries. Partial captions carry a revision and the interval they describe. |
| Image | Size, orientation, color space and crop coordinates in the original frame. |
| Audio | Rate, layout, frame count and sample origin. The [Go PCM ABI](fari4/06-spelling.md) already carries small, fixed PCM16 chunks by value. |
| Video | Track identity, presentation times and durations for variable-rate frames. Keep decode order separate from presentation order. |

Require an explicit mapping with an error bound before comparing different clocks. Each producer reports how far its observations are final. A window may publish a revocable preview, then commit once every required track has passed its end. Define late, missing, dropped and superseded evidence. A preview may coalesce stale frames. A recording must apply backpressure or expose a gap.

Treat OCR, speech recognition, tracking and learned perception as cancellable effects. A result names its source region or interval, model revision, uncertainty and cost. Fari can join evidence, abstain or ask for another observation. Go owns decoding and accelerator buffers. OTP supervises the workers. Preserve audience and recording rules across crops, captions and summaries. Keep raw media and transcripts out of [relay health observations](https://github.com/WillBeebe/comlink/blob/main/docs/MEMORIA_ROUTING.md).

**Exit test.** Move from generated inputs to [Comlink audio](https://github.com/WillBeebe/comlink/tree/main/media), timestamped footage and revised captions. Withhold entire scenes and speakers. Swap audio, frames, images and text independently, then inject skew, loss and overload. Compare with each single modality, report abstentions, time to first preview, time to final answer and peak retained bytes. [Phase X](https://github.com/WillBeebe/catena-docs/blob/main/fari/phase10.md) kept its film score through all 120 soundtrack permutations. Require a task whose answer actually depends on the sound, as in the paired controls in [Eight Beats](https://github.com/WillBeebe/catena-docs/blob/main/fari/phase11.md).

## Where Cogito earns a role

The Cogitamus experiment in `lab/compiler` restored four missing precedence rows with 11 measured parser answers. A fixed comparison tied all three training runs. Keep the simpler rule in the compiler. In `lab/async`, Cogito and a fixed boundary heuristic both identified the decimal-pattern disagreement on trial seven.

Fari now runs that differential equivalence loop permanently via [`wire/cmd/faridiff`](../wire/cmd/faridiff), [`scripts/check-differential.sh`](../scripts/check-differential.sh), and [`.github/workflows/differential.yml`](../.github/workflows/differential.yml), using the Cogito synthesis model reproducibly verified by `cogitamus/lab/synthesis/verify.sh` while keeping native results strictly outside Cogito's advisory state. Using only the learned example vocabulary, `faridiff` caught two Fari 4 compiler discrepancies: (1) a `Utf8` vs printable ASCII string literal comparison asymmetry in [`wire/fari4/core/ops.go`](../wire/fari4/core/ops.go), and (2) unescaped Go identifier collisions (`err` and Go/emitter-reserved names) in [`wire/fari4/codegen/library_expr.go`](../wire/fari4/codegen/library_expr.go) and [`wire/fari4/codegen/library.go`](../wire/fari4/codegen/library.go). After fixing both with minimized regressions and zero selfhost drift, a 32-seed equivalence sweep (`budget 64` each) passed all **2,048 generated actors and 24,576 turns** identically across the reference interpreter, Go, and OTP 27.

The next experiment should withhold whole protocols and charge for every replay, including minimization. Give it the same execution budget as deterministic coverage. Score distinct reproducible disagreements on unseen protocols. Save only verified training observations in [Memoria](https://github.com/WillBeebe/memoria/blob/main/docs/advisory-boundary.md) and keep [advisory predictions](https://github.com/WillBeebe/cogitamus/blob/main/docs/memoria-handoff.md) separate. A candidate needs a minimized test, a specification-backed expected result, independent replay and a clean rebuild.

## What counts as a majority

Inventory deterministic production decisions by repository and caller before migration. Count one observable decision once regardless of generated targets, helper count or number of rows. Record its source, evidence, owner and all live call sites. Count it as Fari-owned only when the live paths use the checked Fari definition and the duplicate host rule is gone. Track shadow, fallback and unreviewed paths separately. Keep I/O, codecs, numerical kernels, scheduling and supervision outside the denominator while including their deterministic admission and routing policies.

Start with compiler and actor rules, Nectere voice transitions and Comlink relay selection. Publish per-repository counts and the combined fraction. Claim a Catena majority only after the inventory covers the collection and more than half of those decisions qualify. Today's bootstrap count measures reproducibility.
