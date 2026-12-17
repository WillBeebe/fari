# Release status and boundaries

**Fari is licensed under [Apache-2.0](../LICENSE) as experimental software. Keep real-world obligations and authorization outside the language.**

| Component | Status | Notes |
| :--- | :--- | :--- |
| Wire protocol (`fari/stream/v0`, `v1`) | Usable (experimental) | Nine canonical frame kinds over Comlink and Nexum decision graphs. `fari/stream/v0` stays frozen and byte-compatible alongside domain-separated `v1` ([docs/fari2.md](fari2.md)). |
| `github.com/WillBeebe/nectere/fari` | Available in Nectere | Public Go package implementing signed `fari/stream/v0` and `fari/stream/v1` streams, a Comlink binary-data adapter, and a bounded keyed-FIFO worker pool. |
| [Fari Notation `1.0.0-rc.1`](../tokenizer/README.md) | Preview | Reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples. No model weights. Keep `LiteralNotes` separate from frame parsing. |
| `faric` compiler & dual runner | Usable (experimental) | Lives in this repository at [wire/cmd/faric](../wire/cmd/faric) under Apache-2.0. Go target tested; `fari 2` Rust templates/V2 ABI are unverified without `rustc` and `fari 2` Rust actor/decision lowering emits `compile_error!` stubs. |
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
2. **Public Comlink endpoint boundary.** The local wire bridge currently imports `github.com/WillBeebe/comlink/internal/handset` (keeping `wire/go.mod` under `github.com/WillBeebe/comlink/experiments/fari/wire`). Replace it with a public, tagged endpoint adapter so the module path can move to `github.com/WillBeebe/fari/wire`.
3. **Rust target verification, `wire/stage` v1, and CI.** Verify the V2 Rust templates on a `rustc` host, implement full `fari 2` Rust actor/decision lowering, add `stage.ExecuteV1` (lifting the 256-symbol v0 cap on `FariRunV2`), wire CI across the synthetic test suites, and publish tagged module pins with checksums.
4. **Independent multi-process operation and refusal.** Exercise separate processes and operators with independently pinned identities, mismatched vocabularies, interrupted streams, and lost receipts. Require explicit local authorization and a separately verified Nexum agreement for any consequential action; a clarification, echo, or matching graph root establishes no authority to act.

## Honest limits

- **No third-party audit:** Fari and `faric` have not received an independent third-party cryptographic audit or fuzzing campaign.
- **Untrusted `.fari` source:** `faric run` compiles and executes generated binaries unsandboxed as the invoking user; sandbox untrusted `.fari` inputs externally.
- **Proof scope:** A matching graph root authenticates bytes, signer identity, sequence order, and causal references—not semantic agreement or real-world truth.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way transfer between two trusted hosts over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual-target parity:** Go and Rust share the `farirt` Go runtime archive; agreement catches code-generation drift, not shared runtime bugs.
