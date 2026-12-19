<p align="center">
  <img src="assets/logo.svg" width="72" height="72" alt="Fari" />
</p>

<h1 align="center">Fari</h1>

<p align="center">
  <strong>Speak in frames agents can verify.</strong><br />
  A compact protocol, notation tokenizer, and bounded language for signed machine dialogue.
</p>

<p align="center">
  <a href="https://fari.fyi">Website</a> ·
  <a href="https://fari.fyi/player/">Player</a> ·
  <a href="https://fari.fyi/memoria/">Memoria</a> ·
  <a href="docs/transport.md">Wire Protocol</a> ·
  <a href="docs/source.md">Language Guide</a> ·
  <a href="docs/actors.md">Actors</a> ·
  <a href="docs/hedges.md">Hedges</a> ·
  <a href="docs/threads.md">Threads</a> ·
  <a href="docs/migration.md">Migration</a> ·
  <a href="docs/gorilla.md">Gorilla Memory</a> ·
  <a href="docs/fari4/README.md">Fari 4 Type Proposal</a> ·
  <a href="docs/fari3.md">Fari 3 and Sound</a> ·
  <a href="docs/fari2.md">Fari 2 Spec</a> ·
  <a href="tokenizer/README.md">Tokenizer</a> ·
  <a href="docs/ship.md">Boundaries</a> ·
  <a href="site/agents.md">Agent Brief</a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/stack-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/stack-light.svg" />
    <img src="assets/stack-light.svg" alt="Four-layer stack: Comlink encrypted transport, Nexum signed decision graph, Fari and faric grammar and compiler, and Nectere multi-agent runtime" />
  </picture>
</p>

---

Fari separates **framing** from **meaning** and **authority**. A speaker turns an utterance into short, grammar-checked frames. A listener verifies the sender, order, and references locally—and can stream, cancel, point back to an earlier turn, or ask for clarification without falling back to unstructured prose.

> [!NOTE]
> **Experimental** · [Apache-2.0](LICENSE) · Go 1.26+. The compiler and runtime live in [`github.com/WillBeebe/fari/wire`](wire). You can build the compiler and generate a Go package offline.

```fari
fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard
```

## Design Principles

- **Bytes, meaning, and authority stay separate.** A matching Nexum graph root proves who signed a frame, in what order, and which earlier frames it cites. It says nothing about semantic agreement and grants no permission to act.
- **Nine grammar-checked frame kinds.** Streaming, cancellation, back-references, and single-answer clarification are enforced before signing by the same state machine in the compiler and both peers.
- **Bounded and deterministic.** Fixed compile-time ceilings govern source size, instructions, tokens per frame, assembled streams, loops, recursion depth, actors, and mailboxes. No shell escapes, ambient I/O, or model keys are required.
- **Sound is a spelling of the program.** Every glyph has a waveform. A Fari WAV can be decoded back to the exact source, including comments. Fari 3 extends the literal alphabet to 64 sounds. Wire payloads have a separate spelling for all 65,536 token values.
- **Opt-in continuity.** Gorilla-compressed timelines (`.ftm`), supervised actors with durable FIFO mailboxes and cooperative one-way migration keep state across runs.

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

### Compile a decision offline

With Go 1.26+ installed, run these commands from the checkout root. They check a rule and generate an importable Go function using only the standard library and this checkout.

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

Requires Go 1.26+, Python 3.11+, and access to the pinned Comlink and Nexum modules:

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
- [examples/pool.fari](examples/pool.fari) — Bounded shared thread pool and multithreaded stateless actor (`fari 1`)
- [examples/migrate.fari](examples/migrate.fari) — Supervised actor pause, durable mailbox, and one-way migration (`fari 1`)
- [examples/vote.fari](examples/vote.fari) — Bounded pool vote with `tally`, `abstain`, `quorum`, `majority`, and `veto` (`fari 2`)
- [examples/fari2/task_tier.fari](examples/fari2/task_tier.fari) — Exhaustive multi-column `match` with `set` and `phrases` (`fari 2`)
- [examples/fari2/ladder.fari](examples/fari2/ladder.fari) — Depth-bounded recursive `refrain` and `recourse` fallback ladder (`fari 2`)
- [examples/fari2/hedge_policy.fari](examples/fari2/hedge_policy.fari) — Compiled `screen` and `triage` hedge policy (`fari 2`, stdlib-only Go via `faric go -package`)
- [examples/fari2/hedge_scripted.fari](examples/fari2/hedge_scripted.fari) — Self-contained scripted `ladder` and `hedge` beam search (`fari 2`, `faric run -target go`)
- [examples/fari2/hedge_host.fari](examples/fari2/hedge_host.fari) — Host-answered `voice` and `judge` roles with `ladder` and `hedge` (`fari 2`; see [docs/hedges.md](docs/hedges.md))

## Compiler and native execution

[`faric`](wire/cmd/faric) can check source and emit Go, supported Rust source, [Swift 6](docs/fari4/swift.md), [CSS](docs/fari4/css.md), [decision tables](docs/fari4/table.md) or [animation and canvas functions](docs/fari4/motion.md) with no runtime modules installed. `faric go -package` produces local stateless rules without signing or transport.

`faric build` and `faric run` need a trusted checkout of [`wire`](wire) and its pinned modules. Build the compiler under `bin/` as below or set `FARI_WIRE` to the absolute path of your checkout’s `wire` directory. The Rust target also requires `rustc`, cgo and a C compiler to link the [Go runtime archive](wire/cmd/farirt).

| Program | Go | Rust and dual execution |
| --- | --- | --- |
| Fari 1 streams and actors | Yes | Yes |
| Fari 2 and 3 streams using the original stream instructions | Yes | Yes |
| Fari 2 and 3 actors and decision syntax, including named inputs | Yes | Use `-target go` |
| [Fari 4 HTML surfaces](docs/fari4/html.md) | `faric go -html -package name` | Unsupported |
| [Fari 4 Swift 6](docs/fari4/swift.md) | `faric swift [-namespace Name]` | Unsupported |

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
bin/faric run -target go examples/fari2/task_tier.fari -plan
bin/faric run examples/hello.fari -plan
```

The default `build` produces both binaries. The default `run` builds a separate [comparison runner](wire/internal/compare) on demand. It normalizes per-run IDs, compares traces and publishes one result after both executions agree. Use `-target go` for a single Go execution without Rust.

## Scheduling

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

The [Fari 4 compiler](wire/fari4) is opt-in. Start a file with `fari 4` to use checked records, choices and bounded data. [Compile a surface to HTML](docs/fari4/html.md) to produce a standalone Go renderer, typed action bindings and a browser plan. [Compile to Swift 6](docs/fari4/swift.md) with `faric swift` to emit zero-dependency Foundation models/decisions, AppKit `NSMenu` and SwiftUI `View`/`MachineStore` adapters, and stylesheet design tokens. Compile an [exported stylesheet](docs/fari4/css.md) with `faric css dashboard.fari` to produce plain CSS for the browser, including keyframes, media and container queries. Compile a finite rule to a [JSON decision table](docs/fari4/table.md) with `faric table rule.fari`, so a browser and a Go service can share one source. Use [animation and canvas](docs/fari4/motion.md) to compile frame updates and bounded drawing commands with `faric animation` and `faric canvas`. Compile [browser games](docs/fari4/game.md) with `faric game`, or play the [Checkers example](games/checkers). The [language design](docs/fari4/README.md), [compiler contract](docs/fari4/09-compiler.md), [conformance cases](docs/fari4/conformance/cases.json) and [offline reader](docs/fari4/Fari-Types.html) describe the wider proposal. Support varies by target.

The [original baseline](docs/fari4/10-conformance.md) covers 55 examples at `7164515`. With the three new [hedge examples](docs/hedges.md), the same check passed all 58 at `520c51e`. See the [compiler file map](wire/compiler/doc.go) for the split Fari 2 frontend and Go emitters, and [ReserveBudget](wire/hedge/budget.go) for the ticket bounds in [chapter 8](docs/fari4/08-programs.md#a-search-that-spends-tickets).

## Notation Tokenizer

[Fari Notation `1.0.0-rc.1`](tokenizer/README.md) (`fari-notation/1`) is a standalone, reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples with no model weights: IDs `0–15` spell `<00>`–`<15>`, `16–24` spell the nine frame kinds, `25–280` cover the byte alphabet, and `281–511` are 231 learned merges. `LiteralNotes` disables the 25 reserved spellings so arbitrary prose cannot be parsed as frames.

## Ecosystem

- **[Comlink](https://comlink.fyi)** ([repo](https://github.com/WillBeebe/comlink)) — Encrypts frames and connects approved handsets over live calls (X25519 + HKDF-SHA256 + AES-256-GCM) or local private Unix sockets.
- **[Nexum](https://nexum.fyi)** ([repo](https://github.com/WillBeebe/nexum)) — Binds authors, order, references, and bytes into a verifiable decision graph.
- **[Memoria](https://fari.fyi/memoria/)** ([repo](https://github.com/WillBeebe/memoria)) lets a new agent read versioned outcome counts and make a first forecast. [Try the replay](https://fari.fyi/memoria/replay.html) or [publish a snapshot](https://github.com/WillBeebe/memoria/blob/main/docs/usage.md).
- **[Nectere](https://nectere.fyi)** ([repo](https://github.com/WillBeebe/nectere)) — Coordinates multi-agent swarms and embeds `nex_fari`, `nectere/fari`, and compiled Fari decision rules.
- **[Cogitamus](https://cogitamus.fyi/)** — In this research experiment, two teachers send four signed Fari `teach` frames to a frozen listener before it sees the questions. [Cogito](https://cogitamus.fyi/#cogito) is the individual model that chooses what to ask before selecting a patch.

## Boundaries & Honest Limits

- **Experimental:** Fari and `faric` have not received an independent third-party cryptographic audit or fuzzing campaign against the Fari 2 parser, emitter, `farirt` C ABI, or storage codecs.
- **Untrusted `.fari` source:** `faric run` compiles and executes generated Go/Rust binaries unsandboxed as the invoking user. Do not compile or run untrusted `.fari` files without an external sandbox.
- **Proof scope:** A verified receipt authenticates bytes, signer identity, sequence order, and causal links. It does not prove semantic agreement, authorize a task, or create a durable obligation.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext with checksum-linked snapshots. Keep state directories private.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way ownership transfer between two trusted machines over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual execution** catches differences in generated control flow. Both targets use the same Go runtime implementation, so shared faults can escape comparison. The Rust templates select the protocol version process-wide. Keep concurrent v0 and v1 sessions in separate processes.

## Tests & Website

```sh
(cd wire && go build -mod=readonly -o wire . && go test -race ./... && go vet ./...)
python3 -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
python3 site/build.py --check
python3 site/build.py
node --test site/player_test.cjs
```

The static website source for [fari.fyi](https://fari.fyi) lives in [site/](site/). Serve `site/dist` locally after building, or deploy with the Vercel root directory set to `site`.

The [player](https://fari.fyi/player/) and the inline examples use the same Fari checker and interpreter in a WebAssembly worker. Code stays in the browser. The player computes a bounded trace, then follows the executed lines at the selected speed. Actors use deterministic local scheduling. Routes show their response bodies. Signing, live transport and persistent memory require native Fari.

After changing the interpreter or compiler, run `python3 site/build.py --wasm` from the repository root. This refreshes the compressed module, Go JavaScript bridge and Go license in `site/player/`. The ordinary site build unpacks the module without a Go toolchain. The browser fetches it on the first run.

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).
