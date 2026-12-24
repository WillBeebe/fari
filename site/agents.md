# Try Fari

Fari (`https://fari.fyi/`) is a small language for agents that might be wrong.
Programs exchange signed, grammar-checked messages over Comlink
(`https://comlink.fyi`) and Nexum (`https://nexum.fyi`), point at the exact
message they mean, and can answer that they can't tell. Its compiler is
`faric`. Fari is part of Catena (`https://catena.fyi`).

`https://fari.fyi/engineering.html` draws the sound, the frame grammar, Fari 5,
the thinking loop's rules, the compiler outputs and the memory format.

A file's first line says which edition it uses. Fari 1 has messages, choices
and small teams of agents. Fari 2 adds rules, votes and larger limits. Fari 3
adds 48 notes. Fari 4 adds types and proofs for pages, stylesheets, tables and
games. Fari 5 puts sound, pictures and captions on one clock.

## Compile a rule offline

From a checkout of `https://github.com/WillBeebe/fari` with Go 1.26+ installed,
check a Fari 2 rule and build an importable Go package.

```sh
out=$(mktemp -d)
GOPROXY=off go -C wire build -mod=readonly -trimpath -o "$out/faric" ./cmd/faric
"$out/faric" check examples/fari2/task_tier.fari
"$out/faric" go -package policy -func ClassifyTier -route /tier -o "$out/tier.go" examples/fari2/task_tier.fari
GOPROXY=off go build "$out/tier.go"
```

A single Boolean `match` over `bool` and `uint64` inputs, followed by `say` and
`serve`, can compile to direct Go comparisons with `-route`. The generated
function evaluates locally without signing frames.

`faric` also writes Python (`python`), JavaScript (`js`), WebAssembly (`wasm`),
C (`cabi`), Swift 6 (`swift`), Erlang/OTP (`erlang`), web servers (`web`),
stylesheets (`css`), JSON lookup tables (`table`), motion and games
(`animation`, `canvas`, `game`), scores (`score`, `midi`) and Rust for Fari 1–3
streams (`rust`). Not every edition reaches every target. See
`https://github.com/WillBeebe/fari/blob/v5.2.0/docs/portable-targets.md`.

## Replay a Fari 5 conversation

One `export conversation` declares the tracks and
one `decision answer` returns `Yes`, `No` or `Abstain`. An early answer can be
revised. A final one can't.

```sh
export FARI_WIRE="$PWD/wire"
go -C wire run ./cmd/faric run ../examples/fari5/caption.fari < examples/fari5/caption.json
```

Expect five receipts, ending at receipt 5 and revision 4 with a final `yes`.
`faric` writes Go and Erlang/OTP for Fari 5. Rust is unsupported. Only a final
answer can serve as evidence, and permission still needs its own check. Read
`https://github.com/WillBeebe/fari/blob/v5.2.0/docs/fari5.md`.

## Check what the thinking loop may do

After every model turn, Nectere 2 (`https://nectere.fyi/#loop`) decides what
should happen next without calling a model. The moves it may make are a Fari 2
program with 11 decisions, covering 18 moves in seven phases.

```sh
git clone --depth 1 --branch v2.0.0 https://github.com/WillBeebe/nectere "$out/nectere"
"$out/faric" check "$out/nectere/internal/turnloop/contract/policy.fari"
```

`auto_apply` means the coordinator may try a move inside its budget and scope.
Other callers get `proposal_only` or `deny`. A decision never grants permission.
Nectere checks the live lease and scope again before each step, plus the owner epoch when a step starts a worker.
See `https://fari.fyi/engineering.html#loop`.

## Encode and recover source audio

With the compiler above, check a program, encode it without execution and
compare the recovered bytes with the original.

```sh
"$out/faric" check -wav "$out/rule.wav" examples/fari2/task_tier.fari
"$out/faric" check -o "$out/rule.fari" "$out/rule.wav"
cmp examples/fari2/task_tier.fari "$out/rule.fari"
```

`faric midi -o rule.mid rule.fari` does the same with a MIDI file. All
subcommands accept an original Fari WAV as source. `go -package` also accepts
`-wav source.wav` before the input file to write a source recording alongside
generated Go. `run file.fari -wav performance.wav` records the execution too,
including inputs, frame events, rulings and results. Keep recordings private
and treat them as source code. Editing or resampling the audio can prevent
recovery. A valid checksum confers no authority.

## Hear five symbols in Fari 3

Fari 3 uses `<00>` through `<63>` on the v1 stream. Fari 1 and 2 keep
`<00>` through `<15>`. The five positions in a call allow repetitions,
giving `64^5 = 1,073,741,824` ordered sequences.

From the repository root, check the example offline, then run it with
the pinned runtime modules to record the call and its echo.

```sh
"$out/faric" check examples/fari3/answer.fari
FARI_WIRE="$PWD/wire" "$out/faric" run -target go examples/fari3/answer.fari -wav "$out/answer.wav"
```

The default input is `<00><16><31><47><63>`. The slower score plays
`<00>` as a short C3. Symbols 01–15 climb from D3 to D5 in D Dorian.
Symbols 16–63 continue in quarter-tone steps to D7. The program checks
the echoed symbol values. [Preview the five notes](https://fari.fyi/#dialogue/answer/1).

## Follow a Nectere clarification

[Replay three frames](https://fari.fyi/#dialogue/nectere/1) from a local
Comlink call. In [Nectere](https://nectere.fyi/#fari), two active swarm
members can use `nex_fari` to reproduce the exchange. Each member speaks
under their own identity. Replace `S` with the swarm ID.

1. The coordinator sends `{"swarm_id":"S","action":"send","peer":"worker","kind":"say","text":"Retry in 250."}`.
2. The worker reads `{"swarm_id":"S","action":"read","peer":"coordinator"}`
   and sends `{"swarm_id":"S","action":"send","peer":"coordinator","kind":"which","reply_to":"F1","text":"ms or seconds?"}`.
3. The coordinator reads the question from `worker` and sends
   `{"swarm_id":"S","action":"send","peer":"worker","kind":"clarify","reply_to":"F2","text":"250 ms."}`.

Replace `F1` and `F2` with the statement and question frame IDs from your
thread. Each send returns its ID in `frames[0].id`. Nectere encodes each
UTF-8 byte as `0xFD00 + byte`. The wire has 65,536 token IDs. The Fari 3
source alphabet has 64 symbols. The browser previews each wire token as
two slow stereo chords. Use `score.WriteTokens` for the 8 ms recording.

## Share predictive memory with Memoria

[Memoria](https://fari.fyi/memoria/) lets a fresh Fari agent forecast from
versioned counts in one room. Try the [replay](https://fari.fyi/memoria/replay.html)
or follow the [Memoria quick start](https://github.com/WillBeebe/memoria#try-it-in-a-minute)
with Node 22+. The [operating guide](https://github.com/WillBeebe/memoria/blob/main/docs/usage.md)
covers contribution IDs, pinned reads and per-reader precision. Keep teacher
predictions separate from verified observations.

## Research on teaching through Fari

In [Cogitamus](https://cogitamus.fyi/), two teachers each send two signed
`teach` frames to a frozen listener. The listener then gets new questions.
[Cogito](https://cogitamus.fyi/#cogito) is the individual model that
chooses what to ask before selecting a patch.

## Signed streams in Go

Use `github.com/WillBeebe/fari/wire/stream` and the
`github.com/WillBeebe/fari/wire/comlink` adapter on an answered
`github.com/WillBeebe/comlink/handset` call. Pin the same vocabulary digest
and ordered pair of author keys on both sides. Pin the remote handset key
separately. Each application owns its phone, event loop and cleanup.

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

Use `stream.New` for v0 or `stream.NewV1` for v1. Serialize turns across
both endpoints. A successful send confirms local submission. If `err != nil`
and `sent.ID != ""`, delivery is uncertain. Start a fresh call and stream.
The `github.com/WillBeebe/fari/wire/threadpool` package can serialize local
jobs by key. It shares the actor scheduler implementation, with independent
queues and workers that start on demand.

## Local wire demo (from the Fari repository)

From a checkout of `https://github.com/WillBeebe/fari` with Go 1.26+,
Python 3.11+, and access to the pinned Comlink and Nexum modules:

```sh
(cd wire && go build -mod=readonly -o wire .)
python3 -B -m fari.demo
```

This opens two disposable handsets on one machine over a private temporary
Unix socket, runs a six-frame clarification exchange, and checks that both
replicas reach the same Nexum graph root.

## Native execution

`faric build` and `faric run` require a trusted wire checkout and its pinned
modules. With the compiler above, run from the repository root.

```sh
FARI_WIRE="$PWD/wire" "$out/faric" run -target go examples/fari2/task_tier.fari -plan
```

Use `-target go` for actors and decisions in Fari 2 and 3. Streams using
the original instructions support Rust in all three language versions. Default
`run` builds a separate runner that compares Go and Rust executions before
publishing a result. Rust requires `rustc`, cgo and a C compiler.

For bounded multi-voice hedges under `fari 2` (compiled `screen`/`triage`
policies in `examples/fari2/hedge_policy.fari`, the `wire/hedge` Go driver over
`link.PairPool.Exchange`, host-answered `when ROLE receives <say|teach> host`
roles, and `ladder`/`hedge` actor programs in
`examples/fari2/hedge_scripted.fari` and `examples/fari2/hedge_host.fari`), see
`docs/hedges.md`. Run `faric check` on any `.fari` file and
`FARI_WIRE="$PWD/wire" "$out/faric" run -target go` for scripted `fari 2`
actor/hedge programs.

## Boundaries and honest limits

- Fari 5 is a stable compiler release. The rest of Fari and `faric` is
  experimental. All of it is licensed under Apache-2.0 and none of it has had an
  independent third-party security audit or fuzzing campaign.
- `faric run` compiles and executes generated binaries unsandboxed as the
  invoking user; do not run it on untrusted `.fari` files without a sandbox.
- A matching Nexum graph root proves shared bytes, signer identity, order, and
  causal references. It does not prove semantic agreement or grant authority.
- Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext at
  rest with checksum-linked snapshots; keep state directories private.
- The host OS can inspect local keys and memory.
- Actor migration is cooperative one-way ownership transfer between two trusted
  machines, with no automatic failback or consensus protocol.
- Both targets use the Go runtime. Shared bugs can escape comparison. Rust
  selects the protocol version process-wide. Run concurrent v0 and v1
  sessions in separate processes.
