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
  <a href="docs/transport.md">Wire Protocol</a> ·
  <a href="docs/source.md">Language Guide</a> ·
  <a href="docs/actors.md">Actors</a> ·
  <a href="docs/threads.md">Threads</a> ·
  <a href="docs/migration.md">Migration</a> ·
  <a href="docs/gorilla.md">Gorilla Memory</a> ·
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
> **Status:** Experimental · **[Apache-2.0](LICENSE)** · Go 1.26+. Both Fari and the `faric` compiler ([wire/cmd/faric](wire/cmd/faric)) live in this repository. For `fari/stream/v0` and `v1` in Go today, import [`github.com/WillBeebe/nectere/fari`](https://github.com/WillBeebe/nectere/tree/main/fari).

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
- **Opt-in continuity and audio.** Persistent Gorilla-compressed timelines (`.ftm`), supervised actors with durable FIFO mailboxes and cooperative one-way migration, and optional D Dorian stereo WAV rendering (`-wav`, 300 ms beats, `<01>`–`<15>` from D3 to D5; purely a local listening convention that assigns no wire meaning).

## Nine Frame Kinds (`fari/stream/v0`)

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

### In Go (via Nectere)

Import `github.com/WillBeebe/nectere/fari` to open a verified `fari/stream/v0` stream over an answered Comlink call. Keep Nexum decision keys separate from Comlink handset keys:

```go
stream, err := fari.New(callID, bundle, authorA, authorB)
if err != nil {
    return err
}
phone.EnableBinaryDataChannel(callID, true)
endpoint, err := stream.Bind(phone, phoneB, authorB)
if err != nil {
    return err
}
phone.HandleData(fari.Prefix, endpoint.Handler(receive))

sent, err := endpoint.Send(ctx, keyA, "say", []uint16{11, 15, 8}, "")
```

Inside a [Nectere](https://nectere.fyi) swarm, use `nex_fari` for private signed peer clarifications without adding external dependencies.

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

## Compiler: `faric`

`faric` lives in this repository at [wire/cmd/faric](wire/cmd/faric) (experimental, licensed under [Apache-2.0](LICENSE), not yet independently audited). Build it from a checkout (note `wire/go.mod` currently keeps the module path `github.com/WillBeebe/comlink/experiments/fari/wire` until Comlink exports a public handset package) to compile `.fari` source into:

- **Native Go executables** (`faric build -target go`) — requires no Rust toolchain.
- **Native Rust executables** (`faric build -target rust`) — compiles control flow, receipt handling, and drops natively; links the shared `farirt` Go runtime archive via a checked C ABI.
- **Importable stdlib-only Go packages** (`faric go -package name [-func Run] [-route /path]`) — turns stateless rules into plain Go functions with zero external dependencies. Downstream projects (including Nectere) check in the generated `.go` file alongside its `.fari` source so builds work without `faric` installed.

By default, `faric run` executes **both** Go and Rust binaries, normalizes fresh per-run reply IDs to frame numbers, compares order, source line, sender, kind, payload, reply edges, memory heads, proposed writes, HTTP routes, and optional WAV digests, and publishes one result only after both agree. For `fari 2` programs (or hosts without `rustc`), pass `-target go` — `fari 2` actor and decision Rust codegen still emit `compile_error!` stubs, and the V2 Rust templates await verification on a Rust host (see [docs/fari2.md](docs/fari2.md#10-rust-template-c-interface-and-verification-on-a-rust-host)).

```sh
mkdir -p bin && go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
faric check file.fari
faric go [-o file.go] file.fari
faric go -package name [-func Run] [-route /path] [-o file.go] file.fari
faric rust [-o file.rs] file.fari
faric build [-target both|go|rust] [-o executable] file.fari
faric run [-target both|go|rust] file.fari [-plan] [-text] [-json] [-wav out.wav]
```

## Fari 2 (`fari/stream/v1`)

`fari 1` (`fari/stream/v0`) stays frozen and byte-compatible. `fari 2` (`fari/stream/v1`, cryptographically domain-separated so v0 and v1 envelopes can never verify on each other's replicas) adds `match`, `set`/`phrases`, compile-time checked units (`%`, `s`, `h`), rulings (`grant`/`deny`/`defer`/`escalate`), `recourse` ladders, bounded recursive `refrain`, `bool` values, named `decision` blocks, and quorum-required pool voting. Full details live in [docs/fari2.md](docs/fari2.md).

| Bound | `fari 1` (v0) | `fari 2` (v1) | Scale |
| :--- | ---: | ---: | ---: |
| Source size | 1 MiB | 16 MiB | 16× |
| Instructions / expanded loop work | 256 | 4,096 | 16× |
| Symbols per frame | 256 | 4,096 | 16× |
| Symbols per assembled stream | 4,096 | 65,536 | 16× |
| Canonical envelope size | 2 KiB | 32 KiB | 16× |
| Named text input bytes | 128 B | 64 KiB | 512× |
| Actors per program | 64 | 16,384 | 256× |
| Tickets per mesh | 256 | 65,536 | 256× |
| Memory page rows (Gorilla) | 4,096 | 65,536 | 16× |
| Audio score voices | 2 | 16 | 8× |

## Notation Tokenizer

[Fari Notation `1.0.0-rc.1`](tokenizer/README.md) (`fari-notation/1`) is a standalone, reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples with no model weights: IDs `0–15` spell `<00>`–`<15>`, `16–24` spell the nine frame kinds, `25–280` cover the byte alphabet, and `281–511` are 231 learned merges. `LiteralNotes` disables the 25 reserved spellings so arbitrary prose cannot be parsed as frames.

## Ecosystem

- **[Comlink](https://comlink.fyi)** ([repo](https://github.com/WillBeebe/comlink)) — Encrypts frames and connects approved handsets over live calls (X25519 + HKDF-SHA256 + AES-256-GCM) or local private Unix sockets.
- **[Nexum](https://nexum.fyi)** ([repo](https://github.com/WillBeebe/nexum)) — Binds authors, order, references, and bytes into a verifiable decision graph.
- **[Nectere](https://nectere.fyi)** ([repo](https://github.com/WillBeebe/nectere)) — Coordinates multi-agent swarms and embeds `nex_fari`, `nectere/fari`, and compiled Fari decision rules.

## Boundaries & Honest Limits

- **Experimental:** Fari and `faric` have not received an independent third-party cryptographic audit or fuzzing campaign against the Fari 2 parser, emitter, `farirt` C ABI, or storage codecs.
- **Untrusted `.fari` source:** `faric run` compiles and executes generated Go/Rust binaries unsandboxed as the invoking user. Do not compile or run untrusted `.fari` files without an external sandbox.
- **Proof scope:** A verified receipt authenticates bytes, signer identity, sequence order, and causal links. It does not prove semantic agreement, authorize a task, or create a durable obligation.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext with checksum-linked snapshots. Keep state directories private.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way ownership transfer between two trusted machines over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual-target parity:** Go and Rust share the `farirt` Go runtime archive. Agreement catches code-generation drift, not shared runtime bugs. `fari 2` Rust actor/decision lowering emits `compile_error!` stubs, the V2 Rust templates are not yet verified with `rustc`, `wire/stage` still enforces the 256-symbol v0 cap on `FariRunV2` stream runs, and `ACTIVE_VERSION` in `actors.rs` is process-wide (do not mix concurrent v0 and v1 actor sessions in one host process).

## Tests & Website

```sh
(cd wire && go build -mod=readonly -o wire . && go test -race ./... && go vet ./...)
python3 -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
python3 site/build.py --check
```

The static website source for [fari.fyi](https://fari.fyi) lives in [site/](site/) (zero runtime dependencies; ready to deploy on Vercel with root directory `site`).

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).
