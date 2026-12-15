# What can ship from Fari?

**Ship the notation candidate to researchers and pilot a read-only local viewer. Keep real obligations outside the language.** The assessment covers [Phase V](phase5.md), [Phase VI](phase6.md) and the pinned transport dependencies. No production deployment has been performed.

| Scope | Decision | Evidence or missing requirement |
| --- | --- | --- |
| [Fari Notation 1.0.0-rc.1](../tokenizer/README.md) | Ready for internal distribution. Choose redistribution terms before a public preview. | Rebuilt identically from 4,096 synthetic examples. All 4,096 three-symbol payloads round-trip. No private weights or history. |
| Trace tools | Pilot canonical rendering and literal notes offline, with consenting operators on their own data. | Separate notes from controls. Do not collect plaintext logs or infer actions from them. |
| Two-teacher lessons | Keep in the lab. | The structured learner recovers many new combinations. The same symbols can refer to different observations by position and speaker. Full physical recovery peaks at 66.5% in the two primary runs. |
| Persisted lessons | Research only. | In Phase VI a restarted final student reproduced 98.51% of the first student's mistakes. Preserve lineage when assessing independence. |
| Personal models, original vocabulary, active agents | Keep private. Block automatic decisions. | The 2,048-entry model tokenizer was learned from private data. The synthetic notation vocabulary has no compatible embeddings. |

## Check the research candidate

The standalone ZIP is 51,078 bytes. Its SHA-256 digest is `14b82d0b72c17045ecc12fa7279e909a7be32e05403ab9568ac023a796a88f1b`. From the root of this repository use a new path outside the checkout.

```sh
python3 -B tokenizer/package.py --out ../fari-notation-1.0.0-rc.1.zip
```

The seven [candidate tests](../tests/test_tokenizer_preview.py) passed after extracting the ZIP offline. Rebuilding from the extracted package yielded identical bytes. The archive excludes model weights, personal tokenizers, recordings, the Comlink bridge and the rest of the study. It carries no redistribution license.

## Which repositories changed?

| Repository | Attributable work |
| --- | --- |
| **Fari** | `861dbd7` recorded the plan. `0003e33` added signed streaming, repair and early trials. `2ecd985` preserved the failed abbreviation test and set replication criteria. `8ce5a9f` added the training port, transfer and retrieval experiments, replay checks, synthetic demo and results. Phase V adds two-view teaching and scoring, a changed-rule control, a runnable lesson, a signed review panel and the standalone notation candidate. |
| **Comlink** | Fari consumes the existing handset at `aaae7c71d99c`. Both disposable handsets run inside one Go process and exchange encrypted `say` packets over local Unix sockets. No Fari change to Comlink or its exchange was identified. |
| **Nexum** | Fari consumes the existing decision graph at `6b6d1d734615`. Each replica reconstructs signed records and verifies authors, causal links and history. Vocabulary, frame kinds and clarification rules live in Fari. No kernel or delegation change was identified. |
| **Nectere** | The original `experiments/decision-stream/` prototype is locally excluded from version control. Fari now contains its own training scripts. Fari's [panel](../fari/panel.py) uses the existing `dag-ctl` interface for methods reviews. The optional Mothers verifier checks signed handoffs. No tracked Fari runtime change was identified in Nectere. |

## Release evidence

A reviewer with the pinned dependencies can build the [bridge](../wire/go.mod), run the synthetic correction demo and exercise the tests without a home or provider account. The [training smoke test](../training/README.md) uses generated inputs. Reproducing the [reported measurements](results.md) requires authorized private data and the original study configuration. The reported trials reused frozen models. The port received a smoke test. [Phase V](phase5.md) adds 8,096 verified frames, including learner replies. Its clean demonstration is available from the [checkout](../README.md#try-a-lesson).

Delivery and interpretation need separate acceptance tests. Encrypted replay reproduced all 2,514 recorded transfer predictions, including errors. Across five fresh disputes, the original listeners returned confirmation in all 110 readings. Those were five underlying decisions. A matching graph root cannot settle a disagreement about meaning.

## Before deploying a live interpreter

1. **Publish a supported endpoint boundary.** The [bridge](transport.md) borrows Comlink’s experimental module namespace to import an internal handset package. Evaluate the public handset MCP interface or a Comlink-maintained adapter. Keep the protocol independent of either implementation.
2. **Make installation repeatable.** The [Python package](../pyproject.toml) leaves the Go executable to a separate build. Align Python requirements, document bridge discovery and test a clean install. The audited tree lacks a license and CI workflow. Establish redistribution terms, test the synthetic path in CI and tag a reviewed source revision.
3. **Prove independent operation.** Exercise separate processes and operators with independently pinned identities, mismatched vocabularies, interrupted streams and lost receipts. Define recovery before reconnecting. The current harness compares both in-memory replicas directly and stops on uncertain delivery.
4. **Preserve refusal.** Require explicit local authorization and a separately verified agreement for consequential work. A clarification, echo or successful delivery establishes no authority to act.
