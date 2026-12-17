# Release status and boundaries

**Fari is licensed under [Apache-2.0](../LICENSE) as experimental software. Keep real-world obligations and authorization outside the language.**

| Component | Status | Notes |
| :--- | :--- | :--- |
| Wire protocol (`fari/stream/v0`, `v1`) | Usable (experimental) | Nine canonical frame kinds over Comlink and Nexum decision graphs. `fari/stream/v0` stays frozen and byte-compatible alongside domain-separated `v1` ([docs/fari2.md](fari2.md)). |
| `github.com/WillBeebe/nectere/fari` | Available in Nectere | Public Go package implementing signed `fari/stream/v0` and `fari/stream/v1` streams, a Comlink binary-data adapter, and a bounded keyed-FIFO worker pool. |
| [Fari Notation `1.0.0-rc.1`](../tokenizer/README.md) | Preview | Reproducibly built 512-entry BPE tokenizer trained strictly on 4,096 synthetic examples. No model weights. Keep `LiteralNotes` separate from frame parsing. |
| `faric` compiler & dual runner | Private (in review) | Kept in `WillBeebe/faric` while undergoing safety and cryptographic review; planned for open-source release under Apache-2.0 once cleared. |
| Timelines (`.ftm`) & durable mailboxes | Experimental | Plaintext at rest with checksum-linked SHA-256 chains and exclusive locks. Keep state directories private. |

## Check the notation preview archive

The standalone ZIP is 51,078 bytes (`SHA-256`: `14b82d0b72c17045ecc12fa7279e909a7be32e05403ab9568ac023a796a88f1b`). Run from the repository root with a new output path outside the checkout:

```sh
python3 -B tokenizer/package.py --out ../fari-notation-1.0.0-rc.1.zip
python3 -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
```

Rebuilding from the extracted archive offline reproduces identical bytes. The archive excludes model weights, the Comlink bridge, and compiler artifacts.

## Open-source readiness gates for `faric`

1. **Safety and cryptographic review.** Audit compiler checks, the `farirt` C ABI boundary, signing/ledger scoping, and fail-closed dual-runner invariants before publishing compiler source.
2. **Public Comlink endpoint boundary.** The local wire bridge currently imports a pinned internal handset package via the `comlink` module path. Replace it with a public, tagged endpoint adapter (and remove internal legacy root identifiers) so the protocol stays decoupled from internal package layout.
3. **Repeatable install and CI.** Align Python and Go packaging, wire CI across the synthetic test suites, and publish tagged module pins with checksums.
4. **Independent multi-process operation and refusal.** Exercise separate processes and operators with independently pinned identities, mismatched vocabularies, interrupted streams, and lost receipts. Require explicit local authorization and a separately verified Nexum agreement for any consequential action; a clarification, echo, or matching graph root establishes no authority to act.

## Honest limits

- **No third-party audit:** Fari has not received an independent third-party cryptographic audit.
- **Proof scope:** A matching graph root authenticates bytes, signer identity, sequence order, and causal references—not semantic agreement or real-world truth.
- **Plaintext at rest:** Persisted `.ftm` timelines and actor mailboxes store payloads in plaintext.
- **Host visibility:** The host OS can inspect local keys and memory.
- **Migration:** Cooperative one-way transfer between two trusted hosts over Comlink-on-SSH; no automatic failback or consensus protocol.
- **Dual-target parity:** Go and Rust share the `farirt` Go runtime archive; agreement catches code-generation drift, not shared runtime bugs.
