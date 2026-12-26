# Release status and boundaries

**Fari is licensed under [Apache-2.0](../LICENSE) as experimental software. Keep real-world obligations and authorization outside the language.**

| Component | Status | Notes |
| :--- | :--- | :--- |
| Wire protocol (`fari/stream/v0`, `v1`) | Usable (experimental) | Nine canonical frame kinds over Comlink and Nexum decision graphs. `fari/stream/v0` stays frozen and byte-compatible alongside domain-separated `v1` ([docs/fari2.md](fari2.md)). |
| [`github.com/WillBeebe/fari/wire`](../wire) | Experimental | [Signed streams](../wire/stream), a [Comlink adapter](../wire/comlink) for the public `github.com/WillBeebe/comlink/handset` package, and a [bounded Go worker pool](../wire/threadpool). |
| [Fari Notation `1.0.0-rc.1`](../tokenizer/README.md) | Preview | Reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples. No model weights. Keep `LiteralNotes` separate from frame parsing. |
| [`faric` compiler](../wire/cmd/faric) | Experimental | Build, check and emit source offline with Go 1.26+. Standalone pure Go policy libraries use only the standard library. |
| [Fari 5 conversations](fari5.md) | Stable compiler release | Generated Go adapters require the pinned media runtime. OTP actors consume admitted snapshots. Replay is simulated. See the [release gates](fari5-plan.md). |
| [Native execution](source.md#the-two-targets) | Experimental | Requires a trusted wire checkout and its pinned modules. The separate [comparison runner](../wire/internal/compare) covers Fari 1 and compatible Fari 2 and 3 streams. Fari 2 and 3 actors and decisions require `-target go`. |
| [Fari 3 and sound](fari3.md) | Experimental | Six-bit raw glyphs, reversible PCM source spelling across all source versions and 16-bit wire payload audio. Protect source and performance recordings like plaintext code and data. |
| Timelines (`.ftm`) & durable mailboxes | Experimental | Plaintext at rest with checksum-linked SHA-256 chains and exclusive locks. Keep state directories private. |

## Fari 5 release

`v5.0.0` (and subsequent `v5.x` root tags) identifies the compiler and source edition. It leaves the Go module path (`github.com/WillBeebe/fari/wire`, targeting `wire/v0.x.y` tags), stream protocol, notation preview and source editions 1–4 in place — see [docs/versioning.md](versioning.md) for the exact product-to-Go-module tag mapping and Fari 5 edition policy. The compiler checks PCM16 audio, gray8 stills and video, bounded UTF-8 captions, unique temporal joins, deadlines and declared perception requests. The [guide](fari5.md) describes the host boundary and [two examples](../examples/fari5).

To rebuild the compiler from a clean checkout of the release tag, run the following commands from the repository root with Go 1.27.4. The module targets Go 1.26 or newer. The compiler builds offline without external Go packages. A live host or a replay also needs the matching `wire` sources and their pinned modules.

```sh
export GOWORK=off FARI_WIRE="$PWD/wire"
test -z "$(git status --porcelain)"
mkdir -p bin
CGO_ENABLED=0 go -C wire build -mod=readonly -trimpath -buildvcs=true \
  -ldflags '-s -w -X main.version=v5.0.0' -o ../bin/faric ./cmd/faric
bin/faric version
bin/faric check examples/fari5/timing.fari
bin/faric run examples/fari5/caption.fari < examples/fari5/caption.json
```

The replay should end at receipt 5 with revision 4 and a final yes. Release packages cover Linux and macOS on amd64 and arm64. Compare the archive with the release checksum manifest before extraction. The Darwin binaries are unsigned by an Apple Developer ID and have no notarization. Use a trusted build environment and follow the local platform policy.

Fari 5 emits a Go host adapter and an Erlang/OTP actor. Rust, Swift, dual execution, tracing and Fari 4 imports are unavailable for this edition. The generated actor consumes only admitted events. Its receipts belong to a single window and epoch. Keep grant checks and consequential actions in the host. See the [controlled timing evaluation](fari4/media-eval.md) for the dataset, reproduction steps and limits of the evidence.

## Check the notation preview archive

The standalone ZIP is 51,078 bytes (`SHA-256`: `14b82d0b72c17045ecc12fa7279e909a7be32e05403ab9568ac023a796a88f1b`). Run from the repository root with a new output path outside the checkout:

```sh
python3 -B tokenizer/package.py --out ../fari-notation-1.0.0-rc.1.zip
python3 -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
```

Rebuilding from the extracted archive offline reproduces identical bytes. The archive excludes model weights, the Comlink bridge, and compiler artifacts.

## Hardening gates for `faric`

`faric` source is shipped directly in `WillBeebe/fari` as experimental software. The four gates below track readiness beyond experimental status:

1. **Independent security audit & fuzzing.** Audit and fuzz the Fari 1/2 parser and emitter, the `farirt` C ABI boundary, Go-to-Rust string escaping, signing/ledger scoping, storage codecs, and fail-closed dual-runner invariants.
2. **Distribution.** Test the public stream and handset adapter together from a downstream module. Publish tagged module versions with checksums and verify clean installs against those pins.
3. **Rust coverage.** Keep the [v1 stream and V2 ABI tests](fari2.md#10-rust-template-c-interface-and-verification-on-a-rust-host) running with Rust and cgo. Add Fari 2 and 3 Rust actor and decision generation and compare those traces before advertising dual execution for them.
4. **Independent multi-process operation and refusal.** Exercise separate processes and operators with independently pinned identities, mismatched vocabularies, interrupted streams, and lost receipts. Require explicit local authorization and a separately verified Nexum agreement for any consequential action; a clarification, echo, or matching graph root establishes no authority to act.

## Honest limits

- **No third-party audit:** Fari and `faric` have not received an independent third-party cryptographic audit or fuzzing campaign.
- **Untrusted `.fari` source:** `faric run` compiles and executes generated binaries unsandboxed as the invoking user; sandbox untrusted `.fari` inputs externally.
- **Proof scope:** A matching graph root authenticates bytes, signer identity, sequence order, and causal references—not semantic agreement or real-world truth.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way transfer between two trusted hosts over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual execution** detects differences in generated code. The same Go runtime serves both targets, so shared defects can escape comparison. The Rust templates select the protocol version process-wide. Separate concurrent v0 and v1 sessions into different processes.
