# Typed local actors on Go and Erlang/OTP

The `-async` target compiles one Fari 4 transition into a Go mailbox owner or an OTP `gen_server`. The host chooses when to deliver an event. Fari owns the state, the decision and the reply.

## Replay a flash and a tone

From the Fari root, with Bash, Go 1.26+ and OTP 27+ installed, run

```sh
out=$(mktemp -d)
go -C wire run ./cmd/faricheck observation "$out"
go -C wire run ./cmd/observation-demo -trace | "$out/clean"
```

Four concurrent [producers](../../wire/cmd/observation-demo/main.go) send a text cue, a reference image measurement, two ordered video measurements and two PCM16 measurements. The demo captures their actual mailbox order and adds a seal after the producers finish. Each output line contains a `go` and an `otp` array. Both should end with `complete/match` on the first line and `complete/mismatch` on the second. Only the order of the two brightness values changes.

To see just the Go actor's summary, run `go -C wire run ./cmd/observation-demo`. To compare all 180 legal interleavings with the Fari reference interpreter as well, run `go -C wire test -count=1 -v ./cmd/observation-replay`. The integration tests skip when the native tools are unavailable.

## Compile a conversation

The [source](../../wire/internal/observation/internal/mediapolicy/actor.fari) is an ordinary checked Fari 4 module. To inspect each target separately, use a fresh directory.

```sh
gen=$(mktemp -d)
src=wire/internal/observation/internal/mediapolicy/actor.fari
go -C wire build -o "$gen/faric" ./cmd/faric
"$gen/faric" go -async -package mediapolicy -o "$gen/actor.go" "$src"
"$gen/faric" erlang -async -elixir "$gen/media_actor.ex" -o "$gen/media_actor.erl" "$src"
erlc -Werror -o "$gen" "$gen/media_actor.erl"
```

Both compilers check and recheck the module before lowering it. The initial `fari.async/1` contract uses four named records and two exported functions.

| Declaration | Purpose |
| --- | --- |
| `State` | Private state held by one serial owner per invocation |
| `Event` | One validated input |
| `Reply` | One output for the input |
| `Step` | Exactly two fields, `state: State` and `reply: Reply` |
| `initial(epoch: UInt) -> State ! {}` | Construct the starting state |
| `next_turn(s: State, e: Event) -> Step ! {}` | Compute the next state and reply together |

Use closed records, nullary choices, booleans, bounded unsigned quantities and bounded ASCII or UTF-8 text. Helpers must be pure, monomorphic and nonrecursive. Keep effects, device access and process management in the host. The example's PCM alias describes the Go producer's input. Raw buffers stay outside the mailbox. Target-specific unsupported expressions produce `F4-TARGET`. The OTP emitter currently supports record construction and access, local bindings, direct calls, conditionals, simple matches, comparisons, boolean operators, integer division and byte length on text. Use the ordinary `faric erlang` command for legacy Fari 1 actor scripts.

**Go.** Call the generated `OpenActor(ctx, epoch, project)` with a nonblocking function of `(Reply, error)` returning your preferred result type. Send typed events on the returned input channel and drain replies concurrently. Two buffered events fit. Close the input after the last submission. Cancelling the context stops a blocked actor and can discard pending replies. A malformed event returns `ErrInvalidEvent` and leaves the state unchanged. The [Go adapter](../../wire/internal/observation/observation.go) shows the full boundary.

**Erlang.** Call `media_actor:start_link(Epoch)` and submit maps with `media_actor:send_request(Pid, Event)`. Use the original field atoms, binaries for strings and quoted variant atoms such as `'Video'`. An admitted request returns a ticket. Check for `{error, overloaded}` or `{error, noproc}` before waiting. Collect with `gen_server:wait_response(Ticket, Timeout)` and stop the actor with `media_actor:stop(Pid)`. The response is `{reply,{ok,ReplyMap}}` or `{reply,{error,invalid_event}}`. A wait timeout alone does not cancel submitted work. The [replay caller](../../wire/cmd/observation-replay/observation_runner.erl) limits itself to two in flight. The default capacity is eight outstanding turns. Use `start_link(Epoch, Capacity)` for a capacity from 1 to 512. An actor-owned ETS table enforces admission before the local send. Completion frees the slot. The actor reclaims slots left by dead clients, and its table dies with it. Limits apply to the generated API among cooperating callers. Direct calls are refused. Raw BEAM sends and transport queues are outside this bound.

**Supervision and Elixir.** The generated Elixir file exposes `Fari.Actor_media_actor`, including message types, a child specification, `send_request/2` and `await/2`. The generated Erlang supervisor caps restarts at three in five seconds. Each replacement gets a new epoch. The parent supplies a fresh epoch range when starting a new tree. It must retire suspended tickets from the previous tree. Supervisor death does not automatically allocate a new range.

```elixir
alias Fari.Actor_media_actor, as: Client
{:ok, tree} = Client.start_link(epoch: 7, capacity: 2)
{:ok, worker, epoch} = Client.worker(tree)
event = %{epoch: epoch, seq: 0, level: 0, lane: :Stop, valid: true, cue: ""}
case Client.send_request(worker, event) do
  {:error, reason} -> {:refused, reason}
  ticket -> Client.await(ticket, 1_000)
end
Supervisor.stop(tree)
```

For remote workers use `media_actor:request(Pid, Event, TimeoutMs)`. It reserves on the worker node using a bounded `erpc` wait. A timeout or transport failure leaves delivery uncertain. The [coordinator](coordinator.md) models that distinction. Set `FARI_OTP_DISTRIBUTION=1` to run the [two-node loopback test](../../wire/fari4/codegen/async_distribution_test.go) for timeout, overload and disconnection. It uses its own temporary node registry. Durable restart and multi-host network conditions remain outside that test.

## Reproduce one delivery order

```sh
printf '%s\n' '{"epoch":7,"events":[{"lane":"Stop","epoch":7},{"lane":"Seal","epoch":7}]}' | "$out/clean"
```

Use the `out` directory from the first example. Expect `cancelled` and then `late` from each actor. The NDJSON adapter accepts up to 64 events per line. The lane is one of `Cue`, `Still`, `Video`, `Audio`, `Seal`, `Stop`. Event fields are `epoch`, `seq`, `level`, `lane`, `cue` and `invalid`. Omitted fields take their zero values. The adapter checks the embedded source digests before replay. Each line gets fresh actors. A host failure or missing reply fails the run.

The comparison fixes delivery order across runtimes. It tests decision semantics across schedules. It makes no claim about identical wall-clock timing, independent scheduler choices, supervision, network delivery or sensor accuracy. A seal and a stop are explicit application events. Closing the transport supplies neither.

## Leading-zero numeric patterns

In the companion Cogitamus experiment (`lab/async/verify.sh`), a compiler review suggested spelling an audio threshold as a decimal pattern with a leading zero. The Go emitter had forwarded the literal directly, so `01000` matched 512. A trained Cogito selected a failing delivery order and the harness reduced it to seven events. The emitter now normalizes numeric patterns before generating Go. Both actors classify the recording with two loud slots as `unclear`. The lab keeps the original replies, the corrected replay and an independent mutated-comparator control.

## Permanent differential testing

Run the differential suite from Fari. Version 2 adds non-ASCII inputs, colliding binder spellings, guarded divisions and choices whose declared order differs from atom ordering. An independent evaluator computes the expected replies from the expression tree. Fixed regressions cover all byte values at the ASCII boundary, already-published and pending group replies, module replacement, coordinator traces and timed media windows. The reducer preserves the failing backend and mismatch class. Set `FARI_DIFF_GENERATOR=v1` to replay the original generator. Set `FARI_REQUIRE_ELIXIR=1` to require the Elixir supervisor test as in CI.

```sh
FARI_DIFF_SEED=1 FARI_DIFF_BUDGET=16 go -C wire run ./cmd/faricheck differential
```

- [`wire/cmd/faridiff`](../../wire/cmd/faridiff) embeds the Cogito synthesis model (`cogito.model`, reproducibly verified against its pinned Memoria observation by `cogitamus/lab/synthesis/verify.sh`). It synthesizes bounded `fari.async/1` actors and canonical controls, checks both through `fari4.Check`, `core.Recheck`, and `fari4/interp`, compares native Go (`CompileAsyncGo`) and Erlang/OTP 27 (`CompileAsyncErlang`) replies turn-for-turn, updates its advisory posteriors strictly from reference-interpreter outcomes, and writes minimized witness bundles on failure.
- [`faricheck differential`](../../wire/cmd/faricheck/differential.go) requires OTP 27+, sets `FARI_REQUIRE_OTP=1`, runs the fixed regressions, and then runs `faridiff` with the selected generator, seed and budget. Set `FARI_DIFF_OUT` to a new directory for the log and any failure witness. When using `go -C wire`, relative paths start in `wire`. The [differential](../../scripts/check-differential.sh) and [observation](../../scripts/build-observation.sh) shell launchers preserve paths relative to their caller.
- [The workflow](../../.github/workflows/differential.yml) runs the Go checker on pushes to `main` and pull requests (budget `16`), weekly (`17 4 * * 1`, seed `github.run_id`, budget `128`), and on manual dispatch. It uploads any failure witness and `run.log` as an artifact.

Running unmodified `faridiff` with the learned example vocabulary caught two Fari 4 compiler discrepancies without hand-written test cases:

1. **`Utf8` string literal comparison asymmetry ([`wire/fari4/core/ops.go`](../../wire/fari4/core/ops.go)):** `match` elaborated printable ASCII literals against a `Utf8` scrutinee as `Utf8`, while `checkCompareOp` (`==`/`!=`) synthesized them as `Ascii` and rejected `event.text == "widen"` and `""` with `F4-TYPE`. Fixed symmetrically for both operand orders while keeping non-literal `Ascii`/`Utf8`, raw `Bytes`, and invalid UTF-8 rejected, with check, recheck, interpreter, Go, and OTP parity tests in [`wire/fari4/text_pattern_test.go`](../../wire/fari4/text_pattern_test.go).
2. **Go identifier collision on `err` and reserved names ([`wire/fari4/codegen/library_expr.go`](../../wire/fari4/codegen/library_expr.go), [`wire/fari4/codegen/library.go`](../../wire/fari4/codegen/library.go)):** After fixing (1), a follow-up sweep across seeds `1..16` hit `compile` failures on 5 seeds when Cogito sampled valid Fari identifier `err` in `let` bindings and `next_turn` parameters, colliding with the Go emitter's generated `err` while the interpreter and OTP 27 compiled cleanly. Fixed by disambiguating emitter-reserved, imported-package, and Go predeclared identifiers across locals, parameters, private refrains, and record/choice constructor parameters (with 0 diff across all 11 self-hosted policies) and adding native Go + OTP 27 regression tests in [`wire/fari4/codegen/async_test.go`](../../wire/fari4/codegen/async_test.go).

After both fixes, a 32-seed equivalence sweep (`seeds 1..32`, budget `64` each) passed all **2,048 generated actors and 24,576 turns** identically across the interpreter, Go, and OTP 27 with zero divergences.

## Run the native release checks

The full Go suite builds the Rust audio runner and Swift surfaces as well as the async actors. Use Go 1.26+, Rust with a C compiler, Swift 6, Erlang/OTP 27+ and Elixir. The distribution test needs loopback listeners. From the Fari checkout run

```sh
FARI_REQUIRE_OTP=1 FARI_REQUIRE_ELIXIR=1 FARI_OTP_DISTRIBUTION=1 \
  go -C wire test -mod=readonly -race -count=1 ./...
```

The [native runner](../../wire/cmd/faricheck/native.go) reads Go test events, checks individual required passes and fails on any selected skip. Run `go -C wire run ./cmd/faricheck native linux` for Go/Rust audio, model guides, JavaScript surfaces with GJS and Node.js, and the two 10,000-actor checks. The scale tests run separately from the race suite. Run `go -C wire run ./cmd/faricheck native macos` on macOS for Swift libraries, surfaces, the CLI and stylesheets using AppKit, SwiftUI and Combine.
