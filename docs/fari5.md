# Fari 5 conversations

Fari 5 is the source edition shipped with `faric v5.0.0`. A conversation declares the inputs, clock relationships, permitted audience, measurements and settlement rule for one bounded window. The compiler checks one pure decision against the declared measurements. The host supplies verified observations.

For `export application`, see the separate [experimental application profile](applications.md). It is not part of the v5.0.0 conversation ABI.

## Try a corrected caption

Run from the Fari checkout with Go installed and the dependencies in [wire/go.mod](../wire/go.mod) available.

```sh
export FARI_WIRE="$PWD/wire"
go -C wire run ./cmd/faric check ../examples/fari5/caption.fari
go -C wire run ./cmd/faric explain -json ../examples/fari5/caption.fari
go -C wire run ./cmd/faric run ../examples/fari5/caption.fari < examples/fari5/caption.json
```

The [caption program](../examples/fari5/caption.fari) compares a measured amplitude of 256 with a threshold of 128. Its [offline input](../examples/fari5/caption.json) contains simulated measurements. The [signed delivery test](../wire/fari5/session_test.go) builds the actual 320-sample block, sends it through Comlink and verifies it before measurement.

| Event | Status | Verdict | Revision | Receipt |
| --- | --- | --- | ---: | ---: |
| Speech arrives | waiting | | 1 | 1 |
| Partial “quiet” | preview | no | 2 | 2 |
| Corrected “loud” | preview | yes | 3 | 3 |
| Audio watermark | waiting | | 3 | 4 |
| Caption watermark | final | yes | 4 | 5 |

A new revision revokes the previous preview. A waiting reply at the same revision leaves that preview in place. An incomplete caption at settlement causes an abstention. Cancellation closes the window. Only a final answer can become evidence for a separate authorization check.

`Receipt` counts admissions within the current window and epoch. The audio watermark advances that count even though the caption and its revision stay the same. A rejected event leaves the count unchanged. Compare receipts only within the same binding. The number conveys no identity or authority.

## Write a conversation

Use the exact first instruction `fari 5`, followed by one exported conversation and one `decision answer`. Blank lines, leading comments and a leading UTF-8 BOM are accepted. Run `faric fmt file.fari` to format declarations on stdout. Use `check` to validate the entire program.

```fari
fari 5

# One signed 20 ms block and a revisable description of it.
export conversation caption_check
    window pts audience reader events 2 bytes 1024 deadline 2000 ms
    track speech PCM<16000,1,320> count 1 from comlink clock pcm read reader
    track caption Utf8<0,16> count 1 from prompt clock pts read reader
    map pcm to pts error 0 ms
    join speech to caption unique
    measure level = amplitude speech 0
    measure cue = text caption 0
    preview answer
    final answer after all
end

decision answer
    let loud = level >= 128
    return match cue
        "loud"  -> if loud then Yes else No
        "quiet" -> if loud then No else Yes
        _       -> Abstain
    end
end
```

| Declaration | Meaning |
| --- | --- |
| `window` | Name a presentation clock and one audience. Limit retained observations to 1–4,096, charged payload to 1–2³² bytes and lifetime to 1–86,400,000 ms. |
| `track` | Give each required input its own name and source. The count is the required number of retained observations after corrections. The compiler checks the total count and layout charge against the window. |
| `map` | Declare a maximum error in milliseconds for each foreign clock. The host supplies rational ticks, origin offsets and actual uncertainty. |
| `join left to right unique` | Assign exactly one guaranteed left overlap to each right observation, with no competing possible overlap. Both counts must agree and be at most 64. Pairs must be disjoint. |
| `measure` | Project a named value at a zero-based index in presentation order. A joined left track follows its right partner’s order. |
| `record reader` | Optional. Require recording rights for this audience on every source. The host still owns the recording sink. |
| `preview answer` and `final answer after all` | Enable revocable previews. Settle once after all producer watermarks and outstanding work. Gaps, ambiguous evidence and incomplete coverage force abstention. |

`PCM<rate,channels,frames>` describes signed PCM16 mono or stereo. `amplitude` projects the host's mean absolute sample value. `Image<width,height,gray8>` and `Video<width,height,gray8>` use host-supplied sums of gray levels. `brightness` projects a sum and `distance frames 0 still` calculates the absolute difference between sums. `Utf8<0,bytes>` bounds the original caption to at most 4,096 bytes. `text` projects its current spelling. The decision sees only named values and returns `Yes`, `No` or `Abstain`.

A declaration such as `measure score = level still 0 model brightness-v1 budget 2` permits one bounded perception attempt on a singleton image or video track. The host explicitly calls `Perceive` with the measurement name, epoch, sequence and worker. A level worker receives the integer mean intensity of the admitted region. The [worker tests](../wire/fari5/media_test.go) cover a supervised OTP worker, wrong model, excess cost, cancellation and stale completion. A worker must honor its context. A failed attempt can return both an error and a terminal abstention.

## Bind a host

```sh
go -C wire run ./cmd/faric go -package timing ../examples/fari5/timing.fari
go -C wire run ./cmd/faric erlang ../examples/fari5/timing.fari
go -C wire run ./cmd/faric interface -module example.org/media/timing ../examples/fari5/timing.fari
```

The [four-track program](../examples/fari5/timing.fari) is the source for the [recorded timing experiment](fari4/media-eval.md). Its generated Go library exposes `Contract()` and `Open(runtime.Binding)`. The [runtime](../wire/fari5/runtime/session.go) uses the existing [timed window](fari4/media.md). The compiler itself still builds offline with an empty module cache.

1. Authenticate the call, speaker, formats, signed sequence and current audience rights. Build a binding with scope, fresh nonzero epoch, presentation interval and a source grant for each declared source. A tighter host byte quota can force backpressure or loss.
2. Deliver one-based observations through `Observe`. Give a caption correction the same interval, a new sequence and a higher revision. Send `Gap` for a known loss. Recording retries must match the refused delivery exactly.
3. Call `Advance` in each track’s original ticks once the producer can promise completeness. Use `Cancel` on revocation and listen for `Done()` even while idle. `Terminal()` returns the existing outcome. Re-reading it never grants another action.
4. Handle the final reply in a separate authorization path. Revalidate the exact action, task and generation there. Keep media, grant handles and raw transcripts out of telemetry.

`faric run` and `build` default to the Go replay executable for this edition. Input is a single UTF-8 JSON object up to 4 MiB with a binding and at most 16,384 events. Operations are `observe`, `gap`, `advance` and `cancel`. Optional `ElapsedMS` is nondecreasing from zero. Reaching the deadline cancels the window. A replay must end in a terminal state and never calls workers or edits a graph.

## Worker receipts and replay

Each declared `level` measurement has a one-based slot in declaration order. Calling `Perceive` first reserves a media operation and admits a `dispatch` transition. The worker runs only after the host has checked the actor's request receipt against that reservation. Watermarks and cancellation can proceed during the call.

| Actor effect | What to check |
| --- | --- |
| `dispatch` | The slot's `Request` is the admission receipt. `Response` is zero. |
| `complete` or `fail` | The completion echoes the request. The new receipt becomes `Response`. A failed job forces abstention. |
| `cancel` | Open jobs become retired. No response is invented. |
| `none` | No worker action. Stale inputs leave the entire state unchanged. |

`Session.Workers()` returns a detached snapshot of these tickets. `Reply.Pending` counts live requests. The last completion may settle the window after every track has closed. An old response cannot settle a different slot or a replacement actor. The [two-worker test](../wire/fari5/tickets_test.go) checks reverse completion, mismatched requests and missing dispatch receipts.

The Erlang target exports the checked transition as an OTP actor for admitted snapshots. Transport, clock projection, worker execution and capability checks stay in the host. The Go reference path uses `Program.Reference(epoch)` and `runtime.Bind`. Generated Go exposes `Admit`, `NextTurn` and `OutcomeOf` for pure replay. The [parity test](../wire/fari5/parity_test.go) compares state, replies, receipts, effects and tickets after every event. The [OTP harness](../wire/fari5/testdata/parity.erl) also kills a supervised actor after dispatch and redelivers the prior trace to its replacement. Rust, legacy `Play` without observations, tracing and Fari 4 module imports are unsupported in this profile.

## Verify and pin

```sh
FARI_REQUIRE_OTP=1 go -C wire test -count=1 ./fari5/... ./fari4/modules ./cmd/media-eval
go -C wire run ./internal/selfhost
```

The source digest identifies exact bytes. The canonical digest normalizes the leading BOM, line endings and missing final newline. The interface digest covers the public conversation contract, including recording, projection order, worker model, budget and deadline. A comment or decision-body edit keeps that interface pin. Use the source digest too when reproducing a specific judgment.

For a pinned provider, store the interface JSON and source under the module path with `.json` and `.fari` extensions. [LoadConversation](../wire/fari4/modules/conversation.go) verifies the caller’s module and digest, checks the descriptor against the current source and rechecks the actor even with a warm declaration cache. Conversation descriptors have a distinct ABI. See the [release plan](fari5-plan.md) for downstream qualification and outstanding checks.
