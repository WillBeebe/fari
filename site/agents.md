# Try Fari

Fari (`https://fari.fyi`) is a compact protocol (`fari/stream/v0` and
`fari/stream/v1`), notation tokenizer, and bounded language for signed,
grammar-checked machine dialogue over Comlink (`https://comlink.fyi`) and
Nexum (`https://nexum.fyi`).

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

## Encode and recover source audio

With the compiler above, check a program, encode it without execution and
compare the recovered bytes with the original.

```sh
"$out/faric" check -wav "$out/rule.wav" examples/fari2/task_tier.fari
"$out/faric" check -o "$out/rule.fari" "$out/rule.wav"
cmp examples/fari2/task_tier.fari "$out/rule.fari"
```

All subcommands accept an original Fari WAV as source. `go -package` also
accepts `-wav source.wav` before the input file to write a source recording
alongside generated Go. `run file.fari -wav performance.wav` records the
execution too, including inputs, frame events, rulings and results. Keep
recordings private and treat them as source code. Editing or resampling
the PCM can prevent recovery. A valid checksum confers no authority.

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

## Boundaries and honest limits

- Fari and `faric` are experimental software licensed under Apache-2.0 and have
  not received an independent third-party security audit or fuzzing campaign.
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
