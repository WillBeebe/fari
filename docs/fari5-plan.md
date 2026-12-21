# Fari 5 before Catena 1.0

**Release goal.** A Fari program declares what evidence a conversation needs, how the evidence lines up in time, who may use it and when it can issue a final answer. The compiler checks those rules. The host supplies the actual observations and enforces live permissions.

The experimental [Fari 5 edition](fari5.md) builds on the [V5 architecture milestone](async-language-roadmap.md#v5--give-media-a-clock-and-a-type). The [timing conversation](../examples/fari5/timing.fari) declares the track contract, join and decision in one program. [Go](../wire/cmd/media-eval/trial.go) binds the observations and their live permissions. Source editions 1–4, wire formats, file containers and Go module versions keep independent compatibility rules.

## Release checkpoint · 21 December 2026

Fari `v5.0.0-rc.1` shipped in Nectere `v1.29.0` with Comlink `v1.6.0`. The four-track demo and native platform checks have run. Apple signing and notarization remain deferred for the Mac downloads. Preserve the published RC assets and state the signing status of each new build.

The stable compiler uses the RC1 compiler sources and pins Comlink `v1.6.0` for the wire module. Complete C7 by verifying the published archives and repeating C5 on the exact downstream pin. For C8, qualify the published seven-project set against C6 and record the supported platforms. The earlier checkpoints below describe development history.

## Development checkpoint · 21 December 2026

**The development demo passes.** Run `make -C nectere demo-fari5` from the sibling checkout directory. Two local endpoints answer a call and deliver four tracks to the pinned timing program. The disposable graph records exactly one hold and one verified checkpoint. Keep promotion on hold pending a clean candidate, compatible published Comlink assets and native macOS evidence.

| Work | Local result | Remaining boundary |
| --- | --- | --- |
| L1–L5 | Both [programs](../examples/fari5/) run. [Rejection fixtures](../wire/fari5/testdata/reject.json), [traces](../wire/fari5/testdata/traces.json), [pin and cache tests](../wire/fari4/modules/conversation_test.go) and [bounded workers](../wire/fari5/media_test.go) pass. Sampled checks, explanations and generated Go match the old compiler for editions 1–4. | The initial profile supports closed decisions, disjoint unique joins, PCM16, gray8, bounded UTF-8 and one level attempt per declared singleton. |
| L6 parity | [Go, OTP and the interpreter](../wire/fari5/parity_test.go) agree after each admission across 180 orders plus cancellation, stale and duplicate delivery. [Live worker traces](../wire/fari5/media_test.go) and [two concurrent workers](../wire/fari5/tickets_test.go) cover dispatch, reverse completion, failure, retirement and stale responses. The comparison detects a missed state write and a lost response receipt. | The host executes workers once. Pure replay checks receipts, effects and every outstanding request. Repeat on the candidate. |
| L7, R5–R6 | [Recorded report](fari4/media-eval.md) shows 480/480 correct, 1,920 fault abstentions, all swap, silence and renaming controls passing and 8,200 peak charged bytes. Recording retries bind to the refused delivery. | The report pins clean compiler commit `cc6b3d7`. Repeat at the exact release tag. The controlled timing fixture cannot establish general perception quality. |
| R1–R4 | Linux native checks, a Darwin arm64 cross-build, helper replacement, production tally, repeated wait and drain, OTP restart and cutoff cases pass. | Run the native macOS job including SwiftUI and AppKit. |
| C1–C3 | Comlink, Nexum and Eventum pins align. Draft identity and recognition capacity pass HTTP and client tests. A pinned opt-in Nectere fixture answers a local call with signed PCM and a revisable caption in six delivery orders. | The fixture uses a temporary module overlay for unreleased Fari. It has no graph access. The published Comlink v1.2.0 installer pin and v1.3.0 client fail registration against the current exchange. The v1.5.0 source build passes. |
| C5 live demonstration | Receipts 6, 7 and 11 yield preview no, preview yes and final yes. The first two produce zero edits. Twelve concurrent deliveries of the final produce one hold and one verified checkpoint. Stale task, expired grant, wrong call, changed stream, cancellation, loss and restart tests pass. | The program uses deterministic inputs on an authenticated local call. Repeat with C4 pins before promotion. |
| C6 packaging | A source export reproduced four Comlink binaries and their manifest. Linux amd64 staging, V3 interop, explicit upgrade, rollback and the native managed receiver passed local tests. Both handoffs, five extensions, review recovery, signed receipts, capsule recovery and the 187-lesson audit passed. | The default installer and `--latest` refuse the incompatible releases. Rehearse with published compatible assets, native macOS, installed Eventum and the complete joint release runner. Preserve older stores with their matching binaries. |

Run the [compiler checks](fari5.md#verify-and-pin) and [recorded evaluation](fari4/media-eval.md#reproduce-the-experiment) before the downstream rehearsal. The candidate uses the repository tag `v5.0.0-rc.1`. See the [build instructions](ship.md#fari-5-release).

## Starting point · 21 December 2026

The [starting compiler](https://github.com/WillBeebe/fari/commit/b62ff5cd667c41cdb6f54fe24c91f7d9e23c14b5) added stronger inference, bounds proofs, import checking, diagnostics and [file containers](FARI_FILES.md). At that revision `fari 5` was an unknown header. The table below records the baseline before implementation. The audio worklet encodes acoustic symbols and the timeline stores history. Use [timed media windows](fari4/media.md) for live observations.

Use the [seven flagship projects](https://github.com/WillBeebe/catena/blob/b95e4db/README.md#core-set-7-flagship-repositories--websites) for the Catena 1.0 rehearsal. The versions below identify the starting point, pending release qualification.

| Baseline | Verified locally | Remaining work |
| --- | --- | --- |
| Fari `b62ff5c`, Comlink `v1.5.0`, Nexum `v3.7.0` | With a temporary module file selecting [Nectere’s versions](https://github.com/WillBeebe/nectere/blob/v1.28.0/go.mod), media and OTP race tests passed. The two folds combined gave 480/480 correct, 240/480 per single input and 1,920 fault abstentions. | Fari still pins older revisions. Keep this Fari 4 result as the comparison for L7. R5 must rule out shortcuts using trial metadata. |
| Nectere `v1.28.0` (`d88b955d`), Eventum `v0.1.0` | `make check-fari` and 33 selected tests passed, including the [five local HTTP review scenarios](https://github.com/WillBeebe/nectere/blob/v1.28.0/cmd/dag-runner/eventum_review_e2e_test.go), voice demo, TurnLoop ingestion and BuildBroker. | The Eventum reconciler is on by default. Rehearse it in the installed bundle. Voice still needs draft identity checks, early capacity checks and a live media adapter. |
| Memoria `0849937`, Cogitamus `9076076`, Vestigium `db1cba1` | Nectere’s metrics, policy optimizer, TurnLoop context and reproduction package tests passed. The shared audit verified 184/184 pinned lessons before stopping at the unregistered compiler study. | Complete the study registry and rehearse evidence recovery. Keep metrics and learning separate from release evidence. |

## How to start

1. **Write the examples first (L1).** Specify the traces below and the programs the compiler must reject. In parallel, restore Darwin builds (R1), isolate group-wait accounting (R4), blind the evaluator (R5) and qualify the current pins (C1).
2. **Run the first conversation (L2–L4).** Fix Nectere’s voice boundary (C2) alongside the compiler. Start the live adapter (C3) once L4, C1 and C2 pass. Start packaging (C6) after C1.
3. **Add the visual tracks (L5).** Then check Go and OTP against the interpreter (L6) and score the compiled program against independent labels (L7) in parallel.
4. **Cut the Fari candidate (C4) and run the live demonstration (C5).** Release Fari 5 first (C7). Requalify the installed set with final pins before Catena 1.0 (C8).

The **Needs** column lists merge prerequisites. A dash means work can begin immediately. Keep the change IDs stable across repositories. Each review should leave a runnable test.

## The first two programs

**Audio and a corrected caption (L4).** Ask whether the caption describes a single signed 20 ms block of mono PCM16 at 16 kHz. For this fixture use 320 samples alternating between +256 and −256. The program defines “loud” as a mean absolute amplitude of at least 128. The host supplies the measured value.

| Event | Expected result |
| --- | --- |
| Admit the block | Wait for the caption. |
| Receive partial “quiet” for that interval | Preview **no**. |
| Replace it with complete “loud” | Revoke the old preview and preview **yes**. |
| Advance only the audio watermark | Keep the answer provisional. |
| Advance the caption watermark | Emit **yes** once and retire the permits. |

Fork the trace after the first preview. Cancel in one run and deliver the correction late. Expect no final answer. In another run, omit the correction and advance both watermarks. Expect one abstention.

**Audio, video, a still and text (L5).** An operator asks whether the louder speech block coincides with the video frame selected by a reference image. A partial caption says “apart”. The operator corrects it to “together”. The answer changes while the preview is still open. Only after every required track advances past this window and pending work settles can the program return a final answer. Missing or ambiguous evidence yields an explicit abstention. Cancellation ends the turn.

| Observation | First interval | Second interval |
| --- | --- | --- |
| Presentation time | [0, 20) ms | [20, 40) ms |
| Video | Dark frame | Bright frame matching the still |
| Signed audio | Quiet block | Loud block |

With the still fixed on the bright frame, expect **no** for the provisional “apart” and **yes** for the corrected “together”. Swap just the two audio payloads before signing and expect **no** at finality. Silence must abstain. Renaming the buffers must leave the answers unchanged.

To reproduce the baseline in [the existing driver](../wire/cmd/media-eval/trial.go), use a 1,000 Hz presentation clock, two 64 × 36 gray frames filled with 0 and 255, a zeroed block followed by the L4 block, and the `image` mask alone. This selects the bright still and preserves the “apart” → “together” correction. Keep those labels and timestamps fixed during the audio swap.

For Catena, run the same program over an answered Comlink call. In a disposable Nectere graph, an operator preauthorizes one action for a final yes, such as holding a specific test task. The final answer is evidence for the existing authorization path. It grants no permission itself. The graph must show one authorized edit on success and none from previews, stale results, a missing grant or a replay.

## Language and compiler

| ID | Needs | Change | Evidence required to merge |
| --- | --- | --- | --- |
| L1 | — | Spell both examples in proposed source. Write expected event traces, rejected programs and the boundary between compiler and host. Capture the existing editions’ results before changing dispatch. | A reviewer can derive the preview, correction, final, cancellation and abstention from the fixtures without executing the compiler. Each negative case names the failing rule and source span. |
| L2 | L1 | Add an exact, opt-in `fari 5` parser and formatter alongside the [edition gate](../wire/fari4/syntax/gate.go). Preserve original bytes, comments, spans and parse limits. Keep the parser private until checking works. | Round-trip both examples. Distinguish an invalid edition 5 body from an unknown edition. Retain the [legacy Compile contract](../wire/compiler/compiler_test.go) and compare editions 1–4 with L1. |
| L3 | L2 | Check tracks, measurements, clocks, access, bounds and terminal paths. Lower to one typed plan and independently recheck it. Route `faric check` and `faric explain -json` through the [CLI](../wire/cmd/faric/main.go). | Reject each invalid example at its source span. Explain required host checks. Test `Check`, `Generate` and `Play` dispatch. Unsupported targets must fail before writing output. Run the cache and digest checks below. |
| L4 | L3 | Run the first two-track program. Give the reference interpreter a small explicit transition model. Generate a Go adapter that binds the checked plan to [media.NewWindow](../wire/fari4/media/window.go). | Deliver a signed audio block and revise its caption. Compare every state and reply with L1. Closing only one track cannot finalize. Cancelling revokes the preview and stale work cannot reopen it. |
| L5 | L4, R6 | Add stills, variable-rate video, a unique guaranteed time overlap and bounded perception requests. Express the four-track decision in source. Use the existing [clock](../wire/fari4/media/clock.go), [lineage](../wire/fari4/media/lineage.go) and [worker](../wire/fari4/media/effects.go) primitives. | Changing a source join changes the decision without editing Go. Reject ambiguous alignment, crossed audiences and obsolete worker results. A cancelled or failed worker releases its slot. Retry and gap cases agree with R6. |
| L6 | L5, R3, R4 | Generate Go and Erlang/OTP transitions from the same checked plan. Feed both targets and the interpreter identical admitted events. Keep transport, codecs, clocks and worker execution in the host. | Compare state, replies, revisions, receipts, declared effects and outstanding work **after every event**. Include the 180 existing ordered schedules, delayed replies, duplicates, cancellation and real worker crashes. Deliberately suppressing a state write must fail comparison. Replay never performs an effect. |
| L7 | L5, R5 | Replace the hardcoded four-track setup and pairing in [media-eval](../wire/cmd/media-eval/) with the compiled program. Keep a separate test oracle. Remove the duplicate application rule once the results match. | Replay both recorded folds and the small CI fixture against the independent labels. Run the controls below, report latency and retained payload bytes, and preserve failing traces. |

### Compiler reuse and compatibility for L2–L3

- Keep three identities distinct. The lossless parser retains raw bytes for diagnostics. The [file canonicalizer](../wire/file/fari.go) strips a leading BOM, normalizes line endings and adds a missing final newline. The public interface covers the track contract, effect set and bounds. Test CRLF versus LF, a comment-only edit and a changed clock. Only the last change should invalidate the caller’s interface pin.
- Extend the existing [session checks](../wire/fari4/sessions/protocol.go), [cost model](../wire/fari4/cost/algebra.go), [bounds prover](../wire/fari4/bounds/prover.go) and [explanations](../wire/fari4/explain.go). Recheck proof certificates and diagnose an unproven bound at its declaration. Include the permitted audience, deadline and maximum retained bytes in the explanation.
- Exercise both the [declaration cache](../wire/fari4/core/decls.go) and the [pinned module loader](../wire/fari4/modules/loader.go). They currently use distinct checking paths. Cold and warm builds must agree on valid plans and diagnostics. A changed public effect or budget must invalidate dependents even when the source names stay the same.

### What the compiler can promise

| Reject while compiling | Check when binding or receiving data |
| --- | --- |
| Missing or duplicate tracks, wrong measurement type, incompatible PCM layout | Actual source identity, format, frame size and signed sequence |
| Invalid time units or a cross-clock join with no declared mapping | Observed mapping, uncertainty, presentation intervals and watermarks |
| A declared read without a required capability, a widened audience or a derivative that restores recording rights | Current audience, live permit, epoch, provenance and revocation |
| Unbounded buffering, fan-out or retry, or a path that can spend a terminal action twice | Actual capacity, deadlines, worker failures and outstanding tickets |
| A preview used as final evidence or a perception result used outside its declared scope | Caption revision, cancellation, worker identity, cost and late delivery |

The plan may describe a required capability. Only the trusted host can issue it. Keep buffers outside generated messages. Pass bounded measurements and scoped references. A watermark is the producer’s promise that earlier observations are complete. Finality needs all required watermarks and settled effects. Each window ends once with an answer, abstention or cancellation.

## Repairs that can run in parallel

| ID | Needs | Change | Regression that must pass |
| --- | --- | --- | --- |
| R1 | — | Restore the [macOS build](https://github.com/WillBeebe/fari/actions/runs/50719028284) by isolating platform-specific file times in [the timeline store](../wire/timeline/store.go). Preserve cache invalidation on file replacement. Qualify the Go test runner separately. | From `wire`, `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./timeline` currently fails on `Mtim` and `Ctim`. Pass that check and run native Linux and macOS jobs including Swift. Missing, skipped and failed required tests must fail the job. |
| R2 | — | Protect [module replacement](fari4/modules.md) against generated helper collisions. Replay the production vote adapter as well as its fixture. | Change only the body of a Boolean function named `option` to use `Some(x)`. Rebuild the provider and run the unchanged caller on both inputs. Verify nine votes against quorum nine through the real session path. |
| R3 | — | Give the [OTP supervisor](../wire/fari4/codegen/async_erlang.go) and live calls one consistent generation rule. | Start the worker at epoch 7, advance to 8, crash it and redeliver the old Start and replies. The replacement must reject them without another submission or winning receipt. |
| R4 | — | Separate worker startup from waiting in the [actor test](../wire/actor/mesh_test.go). Check the updated [group completion channel](../wire/actor/mesh.go) and [scheduler](../wire/internal/schedule/schedule.go) through cancellation and drain. Align [coordinator](fari4/coordinator.md) deadlines on verified publication into the bounded inbox. | Show that waiting stays bounded as group size increases. Suspend the owner across a cutoff with a valid reply already queued. Both targets count it. A reply at the cutoff loses. Repeated cancellation leaves no messages. A worker lost before acknowledgement cannot restore the permit. |
| R5 | — | Separate prediction inputs from scoring metadata. Independently shuffle the 16 placements per recording with recorded seeds, use opaque references and calculate single-input ceilings from the features actually available. | Make silence, payload-only reversal, renaming and the four independent swaps permanent checks. A deliberately substituted reference suffix or trial counter must no longer reproduce the result. |
| R6 | — | Bind each refused recording correction to the original track, epoch, sequence, reference, interval and revision. Bound the retained retry state. Require identical redelivery or an explicit gap. | Refuse an oversized caption correction. Reusing its sequence for unrelated content cannot let the old caption reach finality. The gap path revokes the caption and abstains. |

**R4 reproduction.** From `wire`, run `go test -count=20 -run '^TestGroupAwaitBoundedGoroutines$' ./actor`. On the starting revision, 19/20 local runs counted 17 new goroutines against a limit of 16. A temporary probe that delayed the wait counted 16 before `AwaitAll` and one more with its caller in 10/10 runs. The process-wide count includes concurrent startup. Synchronize on worker readiness, count the waiters separately and assert cleanup after cancellation. Keep the bound meaningful across pool sizes.

## Recorded release checks

Use the [pinned dataset and two folds](fari4/media-eval.md). The two scenes, six speakers and 30 recordings produce 480 related trials. These targets apply to that controlled fixture.

**Baseline for R5.** A temporary run on the versions above shuffled each recording’s placements and assigned opaque references. It retained all 480 clean answers. Replacing both blocks with silence produced 480 abstentions. Swapping only the audio payloads reversed all 480 answers. This used one seed pair and an in-memory mux. Make the controls permanent before replacing the Go decision path.

- Require 480 correct clean answers and 240 correct paired reversals for **each** of audio, video, still and text. Each content-only single input scores 240/480 on the balanced fixture.
- Require 480 abstentions each for skew, uncertainty, loss and overload. Test silence separately. Timing measurements may vary. Report preview and final latency separately, with peak charged payload bytes and the exclusions used in the original study.
- Run small synthetic cases on every change. Run both recorded folds against release candidates. Preserve dataset revision, seeds, compiler revision, program and interface digests, dependency versions and aggregate results. Keep recordings and transcripts out of telemetry.
- Before claiming general perception quality, run a separately scored set of naturally synchronized footage, unseen speakers and independent annotations. Keep its results separate from the constructed timing test.

## From a compiler to a release

| ID | Needs | Change | Evidence required to merge or release |
| --- | --- | --- | --- |
| C1 | — | Qualify Comlink `v1.5.0` with Nexum `v3.7.0` and Eventum `v0.1.0` as selected by Nectere. Compare with Comlink’s own `v3.6.0` pin and [Fari’s older pins](../wire/go.mod). Align the [Nectere schedule](https://github.com/WillBeebe/nectere/blob/v1.28.0/docs/dependencies.md) with all four changed dependencies. | Add Eventum, correct Nexum, Memoria and Vestigium, then pass `python3 -B scripts/check-dependencies.test.py` in Nectere. Verify the selected graph without replacements. Test previous clients, the installer default and store migration. Record supported upgrades and explicit refusals before deciding on any new module paths. |
| C2 | — | Fix [Nectere voice continuation](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/server/voice_graph.go). Bind each continuation to the expected stream generation and draft ID. Keep standalone commands explicit. Reserve capacity before transcription. | Preview A, cancel A, open B, then deliver A’s delayed final at the HTTP boundary. B stays open and the graph is unchanged. The ninth concurrent recognition cannot start when eight slots are full. Cancellation still works. |
| C3 | L4, C1, C2 | Build the opt-in adapter in Nectere. The [eight-file runtime snapshot](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/faribuild/cmd/farisync/main.go) omits timed media. Pin the media runtime and generated adapter explicitly. Bind signed PCM from an answered [Comlink circuit](https://github.com/WillBeebe/comlink/tree/v1.5.0/media) and a timestamped caption revision. | Use two local endpoints and deterministic captions. Translate the verified zero-based frame sequence into the window’s one-based sequence. Reordered delivery gives the same answer. Duplicates have no extra effect. Loss yields a gap. A restarted producer needs a fresh identity and epoch. |
| C4 | L6, L7, R1, R2, C1 | Build the **Fari 5 release candidate**. Rebuild the compiler and generated policies in clean checkouts. Pin the candidate in downstream tests. If using [BuildBroker](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/buildbroker/manifest.go), request `fresh_independent` for independent repetitions. | Require native target parity, the recorded report, a clean [self-host rebuild](self-hosting.md), Nectere’s existing `make check-fari` and unchanged legacy Comlink policies. Document supported targets and explicit refusals. |
| C5 | C3, C4 | Extend `make check-fari` to cover the C3 adapter. Run the four-track example in a real Nectere session. Bind all four inputs to one answered call. Verify the grant for the exact task and generation before using [VoiceSession.Deliver](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/voicegraph/session.go) as the single edit path. | Require one authorized edit. Repeat with cancellation, stale grant, changed channel, duplicate final and restart. Denied recording must prevent retention. Apply the TurnLoop boundary below. |
| C6 | C1 | Qualify packaging and recovery across the [Catena core set](https://github.com/WillBeebe/catena/blob/main/ROADMAP.md) while compiler work proceeds. | Complete the downstream checks below. Rehearse a clean install and rollback without local module replacements. |
| C7 | C4, C5 | Release **Fari 5** from the tested candidate. Supply compiler artifacts, checked examples, compatibility notes and a reproducible evidence report. | Verify the published artifacts, rebuild the downstream clients with the final pin and rerun C5. A changed result stops promotion. |
| C8 | C6, C7 | Release **Catena 1.0** with the exact tested versions. Update the [catalog](https://github.com/WillBeebe/catena/blob/b95e4db/collection.json), README and generated site together. The baseline still advertises Nexum `v3.5.0` and the README lists Comlink `v1.4.0`. | Install the published set on clean hosts, repeat the demonstration and recovery checks, and independently verify the task handoff and review settlement. Publish all seven pins, the evidence, limits and rollback procedure. |

**TurnLoop boundary for C5.** After accepting the edit, emit one opaque [`EvidenceRef` and verified `ProgressDelta`](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/turnloop/contract/events.go). A preview, retry or replay contributes zero verified progress. Keep raw media and captions out of the event log. Preserve the separate [Fari 2 context vocabulary](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/turnloop/context/policy.fari) and its peer negotiation. Test that a restart cannot turn an observation into a second command.

### Downstream checks for C6 and C8

1. **Resolve package failures.** Fix [Nexum formatting](https://github.com/WillBeebe/nexum/actions/runs/50718777274), source manifests, [Comlink example pins](https://github.com/WillBeebe/comlink/actions/runs/50694646167) and obsolete packaging commands in Comlink and the [joint release runner](https://github.com/WillBeebe/nexum/tree/v3.7.0/scripts/release). Verify archive checksums, sidecar authorization and the default installer. Reconcile Nectere’s `v1.28.0` tag with [`.runtime_version`](https://github.com/WillBeebe/nectere/blob/v1.28.0/.runtime_version) and [`BinaryVersion`](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/activeconv/env.go), which both say `1.26.0`. Recheck the [five signed extensions](https://github.com/WillBeebe/nectere/blob/v1.28.0/docs/dependencies.md#signed-extension-compatibility) for the selected versions. Preserve published tags.
2. **Verify both handoffs.** Nectere’s [tagged integration test](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/swarm/required_method_integration_test.go) still calls the old API. Keep the independent `TaskHandoffV3Pins` from the [fixture](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/swarm/required_method_test.go) and pass them to `VerifyRequiredMethod`. Run the tagged test below, the race suite and packaged witness tests. Separately call [`VerifyReviewSlotSettlementFreshness`](https://github.com/WillBeebe/nexum/blob/v3.7.0/nex/review_slot_settlement.go) with the current subject digest. A previously valid settlement must fail against a revised subject.
3. **Rehearse Eventum recovery.** Restore [hosted checkout](https://github.com/WillBeebe/eventum/actions/runs/50719027253). Exercise the existing [runner](https://github.com/WillBeebe/nectere/blob/v1.28.0/cmd/dag-runner/eventum_reconciler.go) and [authenticated review endpoint](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/server/review_port_routes.go) from the installed bundle. Repair one slot while preserving a sibling approval. Crash before wake, redeliver the same effect key and require one repair. Late authenticated dissent triggers a hold. Silence never authorizes replacement. Local review still works with Eventum stopped. Keep the live window under a single owner.
4. **Check portable evidence.** A temporary interoperability test passed for an aggregate `.faris` attestation written by Fari and read by Speculum `2d3527f` and Nectere, both embedded and detached. Make this a durable test against published pins. Include the program, interface and report digests in the release receipt. Interrupt [capsule staging](https://github.com/WillBeebe/nectere/blob/v1.28.0/docs/SPECULUM_REPRODUCTION.md), resume it, then use [Vestigium](https://github.com/WillBeebe/vestigium/blob/db1cba1/speculum.go) to recheck only affected claims when the program changes.
5. **Keep evaluation independent.** Register the compiler, async and synthesis studies and run the [shared audit](https://github.com/WillBeebe/nectere/blob/v1.28.0/cogitamus/verify.sh). Pin the policy overlays and set `NECTERE_POLICY_OPT_AUTO_APPLY=0` during evaluation. Keep held-out results out of training. Test [metrics history](https://github.com/WillBeebe/nectere/blob/v1.28.0/docs/metrics-history.md) disabled, enabled locally and opted out. Require aggregate-only records with no duplicate counts after restart. Update the metrics mirror’s [provenance](https://github.com/WillBeebe/nectere/blob/v1.28.0/internal/metricmemory/frame/NOTICE) now that the selected Memoria revision includes it.

### Repeat the integration checks

Run from the directory containing the sibling repositories. The two answered-call checks need a trusted local Fari checkout, cached dependencies and Go race support. `check-fari` includes both. `demo-fari5` runs the four-track case once and prints the result.

```sh
(cd nectere && python3 -B scripts/check-dependencies.test.py)
go -C nectere test -mod=readonly -count=1 -tags=nexum_integration \
  -run '^TestNexumRequiredMethods$' ./internal/swarm
make -C nectere check-fari
make -C nectere demo-fari5
go -C nectere test -mod=readonly -count=1 -tags=fari5_integration \
  -run '^TestAnswered(Caption|Timing)$' -v ./internal/faribuild
go -C nectere test -mod=readonly -count=1 github.com/WillBeebe/comlink/media \
  github.com/WillBeebe/eventum/reviewwatch
go -C nectere test -mod=readonly -count=1 \
  -run 'Test(EventumReviewE2E|ReviewPort|ReviewSlots|NoWatchdogP0|TurnLoopDriverIngestion|VoiceGraphDemoEndToEnd|P2C|VerifyAuthority)' \
  ./cmd/dag-runner ./internal/server ./internal/swarm ./internal/buildbroker
go -C nectere test -mod=readonly -count=1 ./internal/metricmemory/... \
  ./internal/reproduction ./internal/policyopt ./internal/turnloop/context
```

**Rollback rehearsal.** Disable the new consumer, retire outstanding turns and restore the previous application and compiler pins with their compatible stores. Preserve the new stores separately. An old final or a replayed trace must never issue a graph edit during recovery.
