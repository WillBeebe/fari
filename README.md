<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/stack-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/stack-light.svg" />
    <img src="assets/stack-light.svg" width="840" alt="Fari. Five notes drawn as sound waves across a sunset." />
  </picture>
</h1>

<p align="center">
  <em>fā·rī</em> (Lat. “to speak”) — <strong>“That one.” — Conversations that abstain on doubt.</strong><br />
  A small language for conversations between agents. You can read it, run it and hear it.
</p>

<p align="center">
  <a href="https://fari.fyi">Website</a> ·
  <a href="https://fari.fyi/engineering.html">Engineering</a> ·
  <a href="#fari-5">Fari 5</a> ·
  <a href="#the-thinking-loops-rules">The Thinking Loop</a> ·
  <a href="https://fari.fyi/player/">Player (WASM)</a> ·
  <a href="https://fari.fyi/listen/">Listen</a> ·
  <a href="https://fari.fyi/memoria/">Memoria</a> ·
  <a href="docs/transport.md">Wire Protocol</a> ·
  <a href="docs/source.md">Language Guide</a> ·
  <a href="docs/gorilla.md">Gorilla Memory</a> ·
  <a href="docs/fari4/README.md">Fari 4</a> ·
  <a href="tokenizer/README.md">Tokenizer</a> ·
  <a href="docs/ship.md">Boundaries</a> ·
  <a href="https://catena.fyi">Catena</a> ·
  <a href="https://catena.fyi/atlas.html">Atlas</a> ·
  <a href="https://github.com/WillBeebe/catena/blob/main/ROADMAP.md">Roadmap</a> ·
  <a href="site/agents.md">Agent Brief</a>
</p>

> A hand moves between two photographs. A voice says two words. The caption catches up.
>
> Which photograph did she mean?
>
> Fari 5 brings stills, video, sound, and revisable captions onto a shared timeline. Move the voice just far enough that either gesture could fit, and the answer changes: I can't tell.

---

Fari separates **framing** from **meaning** and **authority**. A speaker turns an utterance into short, grammar-checked frames (`say`, `part`, `end`, `cancel`, `which`, `clarify`, `echo`, `refer`, `teach`). A listener verifies the sender, order, and references locally, and can stream, cancel, point back to an earlier turn, or ask for clarification without falling back to unstructured prose. The compiler and runtime live directly in [`github.com/WillBeebe/fari/wire`](wire) (`wire/cmd/faric`; no separate `faric` repository).

> [!NOTE]
> **Fari [`5.2.0`](https://github.com/WillBeebe/fari/tree/v5.2.0) · Fari 1–5** · newest ready-made download [`5.1.0`](https://github.com/WillBeebe/fari/releases/tag/v5.1.0) · **[Apache-2.0](LICENSE)** · Go `1.26+` (+ `rustc`/cgo only for dual Go/Rust comparison). Fari’s Gorilla XOR `.ftm`/`FGI1` timeline engine lives exclusively in this repository, not in Nectere, Nexum, or Comlink. You can build `faric` and generate standalone Go packages offline. Fari 5 conversations are a stable compiler release. The rest of Fari is experimental.

```fari
fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard
```

## Fari 5

Sound, pictures and words never arrive at the same moment. A Fari 5 program can answer early, take it back when something new turns up, and tell you when the answer is final. Only a final answer can be used as evidence, and the host still checks permission.

One program can read audio, images, video and revised captions on one clock. The [timing example](examples/fari5/timing.fari) matches two speech blocks to video frames and uses a still picture to choose between them. See the [Fari 5 guide](docs/fari5.md) for the whole language, and the [release notes](docs/ship.md#fari-5-release) for what was checked.

> [!NOTE]
> **Million8 media carrier vs. Fari source-language availability:** [`wire/million/README.md`](wire/million/README.md) documents `fari/million8/v1`, the 20-byte / 40-wire-token observation carrier (eight ordered IDs in `0–999,999`) used by [`wire/spectral`](wire/spectral) and [`wire/picture`](wire/picture) over `fari/stream/v1`, plus the offline `faric media` (`profile`, `pack`, `unpack`, `pin`) CLI commands. That carrier support is strictly separate from Fari source-language availability: existing Fari 1–5 `.fari` grammars, notation BPE tokens (`0–511`), 64 acoustic pitches, and stream protocols keep their current definitions, and `.fari` source-language/target support is governed by `faric` compiler profiles (`faric check`, `faric app -experimental-app -caps-json`) rather than wire carrier packing.

Replay the corrected caption from the repository root:

```sh
export FARI_WIRE="$PWD/wire"
go -C wire run ./cmd/faric run ../examples/fari5/caption.fari < examples/fari5/caption.json
```

The caption first says “quiet”, then changes to “loud”. The last answer is a final yes at receipt 5, revision 4. `faric` writes Go and Erlang/OTP for Fari 5. [Play all five steps](https://fari.fyi/#fari-5) in the browser, or see [all four tracks at once](https://fari.fyi/engineering.html#fari-5).

## The thinking loop’s rules

After every model turn, [Nectere](https://nectere.fyi/#loop) decides what the team does next. The rules for that decision are a [short Fari program](https://github.com/WillBeebe/nectere/blob/v2.5.2/internal/turnloop/contract/policy.fari): 18 actions, 38 reasons, and who may do what. Fari holds the rules. It never makes the move itself.

[Try a few moves](https://fari.fyi/#loop) or read [the whole score](https://fari.fyi/engineering.html#loop).

## Design Principles

- **Bytes, meaning, and authority stay separate.** A matching Nexum graph root proves who signed a frame, in what order, and which earlier frames it cites. It says nothing about semantic agreement and grants no permission to act.
- **Nine grammar-checked frame kinds.** Streaming, cancellation, back-references, and single-answer clarification are enforced before signing by the same state machine in the compiler and both peers.
- **Bounded and deterministic.** Fixed compile-time ceilings govern source size, instructions, tokens per frame, assembled streams, loops, recursion depth, actors, and mailboxes. No shell escapes, ambient I/O, or model keys are required.
- **Sound is a spelling of the program.** Every glyph has a waveform (`32 kHz`, `128` samples / `4 ms` / `512 B` per symbol). A Fari WAV can be decoded back to the exact source, including comments. Fari 3 extends the literal alphabet to 64 sounds (`C3` + D Dorian `D3–D5` + quarter-tones to `D7`). Wire payloads have a separate spelling for all 65,536 token values.
- **Opt-in continuity.** Gorilla-compressed timelines (`.ftm` / `FGI1`), supervised actors with durable FIFO mailboxes, and cooperative one-way migration keep state across runs.

## Engineering

[fari.fyi](https://fari.fyi) explains Fari in plain words. [fari.fyi/engineering.html](https://fari.fyi/engineering.html) is the deep version: all 64 pitches, the nine frames as a score, Fari 5’s four tracks, the compiler’s outputs and the memory format byte by byte.

| Subsystem | Verified Status & Facts | Reference |
| :--- | :--- | :--- |
| **`faric` CLI Targets** | `wire/cmd/faric` subcommands: `check`, `explain`, `css`, `swift`, `web`, `table`, `game`, `canvas`, `animation`, `go`, `rust`, `build`, `run`, `app`, `test`, `media`. `faric web` emits stdlib HTTP servers enforcing `script-src 'none'` (`4,096` row / `16 KiB` POST caps); `rust` covers Fari 1–3 streams only. | [`wire/cmd/faric`](wire/cmd/faric) · [`docs/fari4/web.md`](docs/fari4/web.md) |
| **Million8 Media Carrier (`fari/million8/v1`)** | Wire/carrier profile only (`8` ordered IDs in `0–999,999` packed into `20 B` / `40` wire tokens) for [`wire/spectral`](wire/spectral) and [`wire/picture`](wire/picture) over `fari/stream/v1`, with offline `faric media` (`profile`, `pack`, `unpack`, `pin`). Distinct from Fari 1–5 `.fari` source syntax and compiler targets. | [`wire/million/README.md`](wire/million/README.md) |
| **Decision Table JSON (`faric table`)** | Compiles finite Fari decision rules to standalone JSON lookup tables so external runtimes, browsers, and services can evaluate shared rule definitions without linking a Fari runtime. | [`docs/fari4/table.md`](docs/fari4/table.md) |
| **Gorilla Memory (`.ftm` / `FGI1`)** | Binary timeline compression: **`2.25×`** on Phase XI v2 (`541,696 -> 241,248 B`, `14.25 B/ev`), **`1.13×–48.30×`** across benchmark series, **`3.51×`** Mixed v2 (`268,435,456 -> 76,419,754 B`, Go `50.53 M/s`, Rust `66.96 M/s`), `FGI1` selective seek **`169.8 µs`** vs `43,280.9 µs` (`255×` on `1,048,576` synthetic events). | [`docs/gorilla.md`](docs/gorilla.md) · [`bench/timeline/README.md`](bench/timeline/README.md) |
| **Acoustic & 16-Voice Choir** | `32 kHz` 16-bit stereo PCM (`128` samples / `4 ms` / `512 B` per symbol), `64` pitches, up to `16` choir voices (`choirMaxLog2Singers = 14`), plus WASM browser player (`fari.wasm.gz`, `3,773,234 B`) & `/listen/`. | [`wire/notation/sound.go`](wire/notation/sound.go) · [`wire/score/acoustic.go`](wire/score/acoustic.go) |
| **512-Entry Notation Tokenizer** | Deterministic BPE trained on `4,096` synthetic examples with zero model weights (`0–15` registers, `16–24` frame kinds, `25–280` byte alphabet, `281–511` merges); `LiteralNotes` disables reserved spellings. | [`tokenizer/README.md`](tokenizer/README.md) |

## Nine Frame Kinds (`fari/stream/v0` and `v1`)

| Kind | Category | Rule enforced before signing |
| :--- | :--- | :--- |
| `say` | Utterance | One complete, nonempty utterance (up to 256 tokens in v0; 4,096 in v1). |
| `part` | Streaming | Start or append to the sender's single open provisional stream. Nonempty. |
| `end` | Streaming | Cite your latest open `part` (optional final chunk); reading returns the assembled stream. |
| `cancel` | Streaming | Cite your latest open `part` with an empty payload; abandons assembly and cannot be cited later. |
| `which` | Repair | Cite a peer utterance (never another `which`) to ask for clarification. Optional hint. |
| `clarify` | Repair | Cite an unanswered peer `which` with a nonempty answer. At most one answer per question. |
| `echo`, `refer` | Reference | Cite an earlier frame with optional tokens (for example, a proposed reading or contested turn). |
| `teach` | Example | Send a nonempty example. Applying or training from it remains an explicit application decision. |

See [docs/transport.md](docs/transport.md) for the canonical JSON envelope, causal edges, and domain-separation rules.

## Try It Today

### Build a Fari 5 application (experimental)

The opt-in [application profile](docs/applications.md) adds bounded computation, state machines, actors, service bundles and UI rendering alongside the existing [conversation profile](docs/fari5.md). Start with `faric app -experimental-app -caps-json` for target support. `faric test` runs executable specifications; `faric hunt` compares the backends on random programs; `faric assess` estimates migration candidates without converting source.

### Compile a decision offline

With Go 1.27+ installed, run these commands from the checkout root. They check a rule and generate an importable Go function using only the standard library and this checkout:

```sh
out=$(mktemp -d)
GOPROXY=off go -C wire build -mod=readonly -trimpath -o "$out/faric" ./cmd/faric
"$out/faric" check examples/fari2/task_tier.fari
"$out/faric" go -package policy -func ClassifyTier -route /tier -o "$out/tier.go" examples/fari2/task_tier.fari
GOPROXY=off go build "$out/tier.go"
```

The generated file can travel with your Go project. [Call Fari from Go](docs/source.md#call-fari-from-go) covers inputs, results and the [direct Boolean route](docs/source.md#boolean-routes-in-fari-2) optimization.

### Hear and read the same program

```sh
"$out/faric" check -wav "$out/source.wav" examples/fari3/answer.fari
"$out/faric" check -o "$out/back.fari" "$out/source.wav"
cmp examples/fari3/answer.fari "$out/back.fari"
FARI_WIRE="$PWD/wire" "$out/faric" run -target go "$out/source.wav" -plan -wav "$out/echo.wav"
```

The first three commands work offline. The last one needs the native runtime. Change one symbol of the [five-note phrase](examples/fari3/answer.fari) and the samples change. Five positions give **1,073,741,824** distinct ordered patterns. See [Fari 3 and sound](docs/fari3.md) for the [64-note scale](examples/fari3/alphabet.fari), [a decision with no sends](examples/fari3/recognize.fari) and [eight actors on two workers](examples/fari3/choir.fari).

Keep WAVs and generated executables private. They contain recoverable source. Run recordings may also contain inputs, memory and results. Inspect unfamiliar recordings with `check -o` before execution.

### Signed streams in Go

Use [`github.com/WillBeebe/fari/wire/stream`](wire/stream) for signed frames and [`github.com/WillBeebe/fari/wire/comlink`](wire/comlink) to carry them over an answered [Comlink](https://github.com/WillBeebe/comlink) call. Your application owns the `github.com/WillBeebe/comlink/handset` phone and event loop. Pin the vocabulary digest and ordered author keys on both peers. Pin the remote handset key separately.

```go
s, err := stream.NewV1(callID, bundle, authorA, authorB)
if err != nil {
    return err
}
phone.EnableBinaryDataChannel(callID, true)
endpoint, err := comlink.Bind(s, phone, phoneB, authorB)
if err != nil {
    return err
}
phone.HandleData(s.Prefix(), endpoint.Handler(receive))

// After both peers have installed their handlers, send from A.
sent, err := endpoint.Send(ctx, keyA, "say", []uint16{11, 15, 8}, "")
```

Use `stream.New` for v0. Serialize turns across the pair. A successful send records local submission. If `err != nil` and `sent.ID != ""`, start a fresh call and stream because delivery is uncertain. See the [two-phone test](wire/comlink/comlink_test.go) for setup and cleanup.

### Local Clarification Demo (From Source)

Requires Go 1.27+, Python 3.11+, and access to the pinned Comlink and Nexum modules:

```sh
(cd wire && go build -mod=readonly -o wire .)
python3 -B -m fari.demo
```

This opens two disposable handsets on one machine over a private temporary Unix socket, streams a synthetic utterance, deliberately returns a mismatched reading, flags it, asks `which?`, clarifies it, and checks that both replicas verify all six frames and reach the same root.

```python
from hashlib import sha256
from fari.transport import circuit

pin = sha256(b"example-dialect/v0").hexdigest()
with circuit(pin, "speaker", "listener") as call:
    turn = call.send("a", "say", [11, 15, 8])
    question = call.send("b", "which", [], reply_to=turn)
    answer = call.send("a", "clarify", [7, 1], reply_to=question)
    print(call.read(answer).tokens)
```

### Selected Examples

- [examples/server.fari](examples/server.fari) — Five-line verified greeting and loopback HTTP server (`fari 1`)
- [examples/hello.fari](examples/hello.fari) — Two-frame streaming utterance using `<part>` and `<end>`
- [examples/repair.fari](examples/repair.fari) — Mismatch detection, `<refer>`, `<which>`, and `<clarify>`
- [examples/remember.fari](examples/remember.fari) — Persisting and recalling an observation/proposal pair
- [examples/actors.fari](examples/actors.fari) — Concurrent actors sharing a role with per-sender state (`fari 1`)
- [examples/pool.fari](examples/pool.fari) — Shared constrained thread pool and multithreaded stateless actor (`fari 1`)
- [examples/migrate.fari](examples/migrate.fari) — Supervised actor pause, durable mailbox, and one-way migration (`fari 1`)
- [examples/vote.fari](examples/vote.fari) — Constrained pool vote with `tally`, `abstain`, `quorum`, `majority`, and `veto` (`fari 2`)
- [examples/fari2/task_tier.fari](examples/fari2/task_tier.fari) — Exhaustive multi-column `match` with `set` and `phrases` (`fari 2`)
- [examples/fari2/ladder.fari](examples/fari2/ladder.fari) — Depth-bounded recursive `refrain` and `recourse` fallback ladder (`fari 2`)
- [examples/fari2/hedge_policy.fari](examples/fari2/hedge_policy.fari) — Compiled `screen` and `triage` hedge policy (`fari 2`, stdlib-only Go via `faric go -package`)
- [examples/fari2/hedge_scripted.fari](examples/fari2/hedge_scripted.fari) — Self-contained scripted `ladder` and `hedge` beam search (`fari 2`, `faric run -target go`)
- [examples/fari2/hedge_host.fari](examples/fari2/hedge_host.fari) — Host-answered `voice` and `judge` roles with `ladder` and `hedge` (`fari 2`; see [docs/hedges.md](docs/hedges.md))

## Compiler and native execution

[`faric`](wire/cmd/faric) can check source and emit Go, supported Rust source, [Swift 6](docs/fari4/swift.md), [CSS](docs/fari4/css.md), [decision tables](docs/fari4/table.md) or [animation and canvas functions](docs/fari4/motion.md) with no runtime modules installed. `faric go -package` produces local stateless rules without signing or transport.

The compiler uses that same Go target to [compile its own decision rules](docs/self-hosting.md), including operator precedence, type inference, target effects and work costs. Run `go -C wire run ./internal/selfhost` to rebuild the compiler and verify that it reproduces those rules byte for byte.

Use `faric js` or `faric python` for supported JavaScript and Python modules. The [portable targets guide](docs/portable-targets.md) covers Erlang/OTP actors, interactive SVG conversation scores, reversible MIDI, direct WebAssembly and the C ABI.

`faric build` and `faric run` need a trusted checkout of [`wire`](wire) and its pinned modules. Build the compiler under `bin/` as below or set `FARI_WIRE` to the absolute path of your checkout’s `wire` directory. The Rust target also requires `rustc`, cgo and a C compiler to link the [Go runtime archive](wire/cmd/farirt).

| Program | Go | Rust and dual execution |
| :--- | :--- | :--- |
| Fari 1 streams and actors | Yes | Yes |
| Fari 2 and 3 streams using the original stream instructions | Yes | Yes |
| Fari 2 and 3 actors and decision syntax, including named inputs | Yes | Use `-target go` |
| [Fari 4 HTML surfaces](docs/fari4/html.md) | `faric go -html -package name` | Unsupported |
| [Fari 4 web servers](docs/fari4/web.md) | `faric web` | Unsupported |
| [Fari 4 Swift 6](docs/fari4/swift.md) | `faric swift [-namespace Name]` | Unsupported |
| [Fari 5 conversations](docs/fari5.md) | `faric go -package name` or `faric run` with a replay | Unsupported |

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
bin/faric run -target go examples/fari2/task_tier.fari -plan
bin/faric run examples/hello.fari -plan
```

For dual-target programs the default `build` produces both binaries. The default `run` builds a separate [comparison runner](wire/internal/compare) on demand. It normalizes per-run IDs, compares traces and publishes one result after both executions agree. Use `-target go` for a single Go execution without Rust.

## Scheduling

Run `go -C wire run ./cmd/observation-demo` to see four concurrent producers ask whether a flash coincides with a tone. Use [typed local actors](docs/fari4/async.md) to compile the same Fari 4 conversation to Go and Erlang/OTP and replay each delivery order. The [asynchronous language roadmap](docs/async-language-roadmap.md) explains how the demo, the actor runtime and Fari 4 fit together.

Permanent Go/OTP/interpreter differential testing runs via [`wire/cmd/faridiff`](wire/cmd/faridiff), [`faricheck differential`](wire/cmd/faricheck/differential.go), and [`.github/workflows/differential.yml`](.github/workflows/differential.yml) using the Cogito synthesis model verified by `cogitamus/lab/synthesis/verify.sh`. Using only the learned example vocabulary, `faridiff` caught two Fari 4 compiler discrepancies—a `Utf8` literal comparison asymmetry in [`wire/fari4/core/ops.go`](wire/fari4/core/ops.go) and Go reserved-identifier collisions (`err`, imports, builtins) in [`wire/fari4/codegen/library_expr.go`](wire/fari4/codegen/library_expr.go) and [`wire/fari4/codegen/library.go`](wire/fari4/codegen/library.go)—and passed 32 seeds (`2,048` generated actors, `24,576` turns) cleanly across the interpreter, Go, and OTP 27 after both fixes.

Actors process their mailboxes serially by default. `pool stage threads 2` shares two handler slots across actors placed `in stage`. `threads N` on a spawn permits up to `N` stateless handlers for that recipient. The actor runtime and the public [Go worker pool](wire/threadpool) use the same [lazy scheduler](wire/internal/schedule) with separate queues and concurrency budgets. See [Threads and thread pools](docs/threads.md).

## Fari 2 (`fari/stream/v1`)

`fari 1` (`fari/stream/v0`) stays frozen and byte-compatible. `fari 2` (`fari/stream/v1`, cryptographically domain-separated so v0 and v1 envelopes can never verify on each other's replicas) adds `match`, `set`/`phrases`, compile-time checked units (`%`, `s`, `h`), rulings (`grant`/`deny`/`defer`/`escalate`), `recourse` ladders, bounded recursive `refrain`, `bool` values, named `decision` blocks, quorum-required pool voting, host-answered actor roles (`when ... host`), and bounded `ladder` + `hedge` beam trees (with the Go driver in [wire/hedge](wire/hedge)). Full details live in [docs/fari2.md](docs/fari2.md) and [docs/hedges.md](docs/hedges.md).

| Bound | `fari 1` (v0) | `fari 2` (v1) | Scale |
| :--- | ---: | ---: | ---: |
| Source size | 1 MiB | 16 MiB | 16× |
| Instructions / expanded loop work | 256 | 4,096 | 16× |
| Symbols per frame | 256 | 4,096 | 16× |
| Symbols per assembled stream | 4,096 | 65,536 | 16× |
| Canonical envelope size | 2 KiB | 32 KiB | 16× |
| ASCII bytes per literal | 128 | 2,048 | 16× |
| Named text input bytes | — | 64 KiB | — |
| Actors per program | 64 | 16,384 | 256× |
| Tickets per mesh | 256 | 65,536 | 256× |
| Memory page rows (Gorilla) | 4,096 | 65,536 | 16× |
| Audio score voices | 2 | 16 | 8× |

## Fari 4 types and HTML surfaces

The [Fari 4 compiler](wire/fari4) is opt-in. Start a file with `fari 4` to use checked records, choices and bounded data. [Compile a surface to HTML](docs/fari4/html.md) to produce a standalone Go renderer, typed action bindings and a browser plan. [Compile a web app](docs/fari4/web.md) with `faric web` to generate a standalone Go HTTP server enforcing `script-src 'none'`. [Compile to Swift 6](docs/fari4/swift.md) with `faric swift` to emit zero-dependency Foundation models/decisions, AppKit `NSMenu` and SwiftUI `View`/`MachineStore` adapters, and stylesheet design tokens. Compile an [exported stylesheet](docs/fari4/css.md) with `faric css dashboard.fari` to produce plain CSS for the browser, including keyframes, media and container queries. Compile a finite rule to a [JSON decision table](docs/fari4/table.md) with `faric table rule.fari`, so a browser and a Go service can share one source. Use [animation and canvas](docs/fari4/motion.md) to compile frame updates and bounded drawing commands with `faric animation` and `faric canvas`. Compile [browser games](docs/fari4/game.md) with `faric game`, or play the [Checkers example](games/checkers). The [language design](docs/fari4/README.md), [compiler contract](docs/fari4/09-compiler.md), [conformance cases](docs/fari4/conformance/cases.json) and [offline reader](docs/fari4/Fari-Types.html) describe the wider proposal. Support varies by target.

The [original baseline](docs/fari4/10-conformance.md) covers 55 examples at `7164515`. With the three new [hedge examples](docs/hedges.md), the same check passed all 58 at `520c51e`. See the [compiler file map](wire/compiler/doc.go) for the split Fari 2 frontend and Go emitters, and [ReserveBudget](wire/hedge/budget.go) for the ticket bounds in [chapter 8](docs/fari4/08-programs.md#a-search-that-spends-tickets).

## Notation Tokenizer

[Fari Notation `1.0.0-rc.1`](tokenizer/README.md) (`fari-notation/1`) is a standalone, reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples with no model weights: IDs `0–15` spell `<00>`–`<15>`, `16–24` spell the nine frame kinds, `25–280` cover the byte alphabet, and `281–511` are 231 learned merges. `LiteralNotes` disables the 25 reserved spellings so arbitrary prose cannot be parsed as frames.

## Boundaries & Honest Limits

- **Experimental:** Fari and `faric` have not received an independent third-party cryptographic audit or fuzzing campaign against the Fari 2 parser, emitter, `farirt` C ABI, or storage codecs.
- **Untrusted `.fari` source:** `faric run` compiles and executes generated Go/Rust binaries unsandboxed as the invoking user. Do not compile or run untrusted `.fari` files without an external sandbox.
- **Proof scope:** A verified receipt authenticates bytes, signer identity, sequence order, and causal links. It does not prove semantic agreement, authorize a task, or create a durable obligation.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext with checksum-linked snapshots. Keep state directories private.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way ownership transfer between two trusted machines over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual execution:** Catches differences in generated control flow. Both targets use the same Go runtime implementation, so shared faults can escape comparison. The Rust templates select the protocol version process-wide. Keep concurrent v0 and v1 sessions in separate processes.

## Tests & Website

The [native checks](wire/cmd/faricheck) fail if a required test is missing or a selected test skips. Run `go -C wire run -mod=readonly ./cmd/faricheck media` for the explicit local Go media gate (`./cmd/faric` required media and offline-decision tests, `-race` checks for `./million`, `./spectral`, and `./picture`, and `go vet`), which CI reuses directly in [`.github/workflows/differential.yml`](.github/workflows/differential.yml) and `faricheck differential`. Run `go -C wire run ./cmd/faricheck native linux` with Rust, GJS and Node.js for audio, model guides, JavaScript rendering and the two 10,000-actor tests. The timed round runs separately from the race suite and must finish within 30 seconds. Run `go -C wire run ./cmd/faricheck native macos` with Swift 6 and the macOS SDK for the library, surface, stylesheet and CLI checks. The [compiler workflow](.github/workflows/differential.yml) runs these gates.

```sh
(cd wire && go build -mod=readonly -o wire . && go test -race ./... && go vet ./...)
go -C wire run -mod=readonly ./internal/selfhost
go -C wire run ./cmd/faricheck differential
python3 -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
go -C wire run -mod=readonly ./cmd/farisite build
go -C wire run -mod=readonly ./cmd/farisite check
node --test site/player_test.cjs site/verify_test.cjs
```

The static website source for [fari.fyi](https://fari.fyi), [fari.fyi/engineering.html](https://fari.fyi/engineering.html), [/player/](https://fari.fyi/player/), [/listen/](https://fari.fyi/listen/), and [/memoria/](https://fari.fyi/memoria/) lives in [site/](site/). Serve `site/dist` locally after building, or deploy with the Vercel root directory set to `site`.

The [player](https://fari.fyi/player/) and the inline examples use the same Fari checker and interpreter in a WebAssembly worker. Code stays in the browser. The player computes a bounded trace, then follows the executed lines at the selected speed. Actors use deterministic local scheduling. Routes show their response bodies. Signing, live transport and persistent memory require native Fari.

After changing the interpreter or compiler, run `go -C wire run -mod=readonly ./cmd/farisite wasm-refresh` from the repository root. This refreshes the compressed module, Go JavaScript bridge and Go license in `site/player/`. The ordinary site build unpacks the module without a Go toolchain. The browser fetches it on the first run.

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).

---

## Part of the Catena family

[Catena](https://catena.fyi) · [Nectere](https://nectere.fyi) · [Cogitamus](https://cogitamus.fyi) · **[Fari](https://fari.fyi)** · [Comlink](https://comlink.fyi) · [Nexum](https://nexum.fyi) · [Memoria](https://fari.fyi/memoria/) · [Eventum](https://eventum.fyi)

- **[Catena](https://catena.fyi)** ([repo](https://github.com/WillBeebe/catena) · [roadmap](https://github.com/WillBeebe/catena/blob/main/ROADMAP.md)) — The family’s roadmap, its collection of 13 projects, and the checks that seven of them pass together. Catena 1.0.1 pins Fari 5.0.0.
- **[Comlink](https://comlink.fyi)** ([repo](https://github.com/WillBeebe/comlink)) — Encrypts frames and connects approved handsets over live calls (`X25519` + `HKDF-SHA256` + `AES-256-GCM`) or local private Unix sockets.
- **[Nexum](https://nexum.fyi)** ([repo](https://github.com/WillBeebe/nexum)) — Binds authors, order, references, and bytes into a verifiable decision graph.
- **[Memoria](https://fari.fyi/memoria/)** ([repo](https://github.com/WillBeebe/memoria)) — Lets a new agent read versioned outcome counts and make a first forecast. [Try the replay](https://fari.fyi/memoria/replay.html) or [publish a snapshot](https://github.com/WillBeebe/memoria/blob/main/docs/usage.md).
- **[Nectere](https://nectere.fyi)** ([repo](https://github.com/WillBeebe/nectere)) — Coordinates multi-agent swarms and embeds `nex_fari`, `nectere/fari`, and compiled Fari decision rules. Nectere 2 runs a four-track Fari 5 call.
- **[Cogitamus](https://cogitamus.fyi/)** — In this research experiment, two teachers send four signed Fari `teach` frames to a frozen listener before it sees the questions. [Cogito](https://cogitamus.fyi/#cogito) is the individual model that chooses what to ask before selecting a patch.
- **[Eventum](https://eventum.fyi)** ([repo](https://github.com/WillBeebe/eventum)) — Keeps track of what still needs doing when several changes arrive at once.
