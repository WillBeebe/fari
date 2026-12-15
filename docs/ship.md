# What can ship from Fari?

**Ship the notation candidate to researchers and pilot a read-only local viewer. Keep real obligations outside the language.** The assessment covers [Phase V](phase5.md), [Phase VI](phase6.md), [Phase VII](phase7.md), [Phase VIII](phase8.md), [Phase IX](phase9.md) and the pinned transport dependencies. No production deployment has been performed.

| Scope | Decision | Evidence or missing requirement |
| --- | --- | --- |
| [Fari Notation 1.0.0-rc.1](../tokenizer/README.md) | Ready for internal distribution. Choose redistribution terms before a public preview. | Rebuilt identically from 4,096 synthetic examples. All 4,096 three-symbol payloads round-trip. No private weights or history. |
| Trace tools | Pilot canonical rendering and literal notes offline, with consenting operators on their own data. | Separate notes from controls. Do not collect plaintext logs or infer actions from them. |
| Two-teacher lessons | Keep in the lab. | The structured learner recovers many new combinations. The same symbols can refer to different observations by position and speaker. Full physical recovery peaks at 66.5% in the two primary runs. |
| Persisted lessons | Research only. | In Phase VI a restarted final student reproduced 98.51% of the first student's mistakes. Preserve lineage when assessing independence. |
| Personal models, original vocabulary, active agents | Keep private. Block automatic decisions. | The 2,048-entry model tokenizer was learned from private data. The synthetic notation vocabulary has no compatible embeddings. |

## Does Phase IX need upstream releases?

The open-word game and the private postcard exercise run on the current Fari notation and the same pinned Comlink and Nexum versions. The Mothers staircase changes support optional private films, independent of wire compatibility. No new release is needed to run the experiments. An extra sign can reverse a correct decision, even after rehearsal. Keep this protocol out of consequential decisions.

## Does Phase VIII need upstream releases?

No. The existing Fari notation, pinned Comlink and pinned Nexum revisions carried every exchange. Nectere produced application-side learners, with no change to Nectere itself. The 88-glyph measurement format and nickname conventions are experimental and local to this game. They do not define new universal tokenizer meanings. Keep derived preferences and pair transcripts private. The Phase VII guidance for an independent distribution still applies.

## Does Phase VII need upstream releases?

**No.** Fari implemented the question policy, declared origins, calibrated votes, persistence, audit and scoring through existing frame kinds. The 16-symbol channel and Fari Notation candidate remain unchanged. This work did not release, deploy or upgrade a dependency.

| Component | Decision as of 15 December 2026 |
| --- | --- |
| Fari | Keep Phase VII a private research revision. A future research tag can package the experiments independently of the tokenizer. |
| Nexum | The pinned revision `6b6d1d734615` includes the decision package added at [26c1217](https://github.com/WillBeebe/nexum/commit/26c1217aab15). The newest Go tag [v3.4.0](https://github.com/WillBeebe/nexum/tree/v3.4.0) lacks it. For a fully tagged dependency chain, prepare a Nexum release containing that additive API, such as v3.5.0, after the [consumer checks](https://github.com/WillBeebe/nexum/blob/cf07754404ad037aaf8b020081972c5676169afb/scripts/release/README.md). This phase did not perform the full upstream release preflight. |
| Comlink | [v1.3.0](https://github.com/WillBeebe/comlink/releases/tag/v1.3.0) passed the bridge race tests, vet and the fresh cohort experiment with Fari’s existing Nexum pin. Main retains the original Comlink pin. The bridge still relies on an internal package. A supported endpoint adapter remains a separate integration project. |
| Nectere | Used the local signed DAG runner. [v1.11.1](https://github.com/WillBeebe/nectere/releases/tag/v1.11.1) exists. No new worker or runtime capability was required. |
| Mothers | Used the existing local handoff verifier and frozen model caches. No runtime or weight change. |

[Comlink v1.3.0](https://github.com/WillBeebe/comlink/blob/v1.3.0/go.mod) and [Nectere v1.11.1](https://github.com/WillBeebe/nectere/blob/v1.11.1/go.mod) already reference post-tag Nexum revisions. To publish an entirely tagged chain, update their module pins after Nexum ships and test the consumers before releasing them. That is distribution work, separate from the correction experiment.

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
