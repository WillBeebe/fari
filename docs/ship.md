# Release status and boundaries

**Fari is licensed under [Apache-2.0](../LICENSE) as experimental software. Keep real-world obligations and authorization outside the language.**

| Component | Status | Notes |
| :--- | :--- | :--- |
| Wire protocol (`fari/stream/v0`, `v1`) | Usable (experimental) | Nine canonical frame kinds over Comlink and Nexum decision graphs. `fari/stream/v0` stays frozen and byte-compatible alongside domain-separated `v1` ([docs/fari2.md](fari2.md)). |
| [`github.com/WillBeebe/fari/wire`](../wire) | Experimental | [Signed streams](../wire/stream), a [Comlink adapter](../wire/comlink) for the public `github.com/WillBeebe/comlink/handset` package, and a [bounded Go worker pool](../wire/threadpool). |
| [Fari Notation `1.0.0-rc.1`](../tokenizer/README.md) | Preview | Reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples. No model weights. Keep `LiteralNotes` separate from frame parsing. |
| [`faric` compiler](../wire/cmd/faric) | Experimental | Build, check and emit source offline with Go 1.26+. Generated Go packages require only the standard library. |
| [Native execution](source.md#the-two-targets) | Experimental | Requires a trusted wire checkout and its pinned modules. The separate [comparison runner](../wire/internal/compare) covers Fari 1 and compatible Fari 2 and 3 streams. Fari 2 and 3 actors and decisions require `-target go`. |
| [Fari 3 and sound](fari3.md) | Experimental | Six-bit raw glyphs, reversible PCM source spelling across all source versions and 16-bit wire payload audio. Protect source and performance recordings like plaintext code and data. |
| Timelines (`.ftm`) & durable mailboxes | Experimental | Plaintext at rest with checksum-linked SHA-256 chains and exclusive locks. Keep state directories private. |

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
