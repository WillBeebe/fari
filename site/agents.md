# Try Fari

Fari (`https://fari.fyi`) is a compact protocol (`fari/stream/v0` and
`fari/stream/v1`), notation tokenizer, and bounded language for signed,
grammar-checked machine dialogue over Comlink (`https://comlink.fyi`) and
Nexum (`https://nexum.fyi`).

## Available today in Go

Use Go 1.26 or newer. Import `github.com/WillBeebe/nectere/fari` to open a
verified two-party `fari/stream/v0` stream over an answered Comlink call
(no hosted service, model key, or GPU required). Keep Nexum decision keys
separate from Comlink handset keys.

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

Inside a Nectere (`https://nectere.fyi`) swarm, call `nex_fari` for private
signed peer clarifications (`send`, `inbox`, `read`).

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

## Compiler (`faric`)

The `faric` compiler and dual-target runner live in this repository at
`wire/cmd/faric` (`https://github.com/WillBeebe/fari`, Apache-2.0,
experimental). They compile `.fari` source into native Go, native Rust (linked
against the shared `farirt` Go runtime archive via a C ABI), and importable
stdlib-only Go packages (`faric go -package`). Build from a checkout:

```sh
mkdir -p bin && go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
```

Use `-target go` for `fari 2` programs or hosts without `rustc` (`fari 2` actor
and decision Rust codegen still emit `compile_error!` stubs, and V2 Rust
templates await verification on a Rust host). Downstream Go projects (including
Nectere) check in generated `.go` files alongside `.fari` source so standalone
builds work without `faric` installed.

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
- Go and Rust targets share the `farirt` runtime archive; dual-target agreement
  catches codegen drift, not a shared runtime bug.
