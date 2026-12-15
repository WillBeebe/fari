# Phase IIIb · Teaching a local code

Can five teachers show a newcomer enough examples to speak to six different residents? Phase IIIa discarded information when it compressed a whole prefix into a single symbol. This follow-up keeps both positions selected on early data. It changes the teaching method and moves the test to new rounds. The [earlier experiment](dialects.md) and its failed gate stand.

## Run locally

Use a validated study directory, a private archive of frozen speaker outputs, and a new private directory outside the study and Git.

```sh
python -m fari.transfer --study "$STUDY" --fresh "$FRESH" --out "$OUT"
```

The fresh archive has parallel integer arrays `codes` (three spoken symbols after echo), `labels` (action and topic), `owners` (zero-based speaker index) and `rounds` (one-based). Optional `hidden` is ignored. Only rounds 28 through 32 enter scoring. Every round must contribute decisions and all 23 speakers must appear over the five rounds. The archive supplier is responsible for ensuring event identity and chronology. The harness cannot verify them independently from these four arrays.

The script saves and reloads `conventions.npz` before opening the test archive. It then writes `test.npz` and `transfer.json`. Keep all three private. The report includes counts, rates, paired intervals, per-speaker scores, method digest and file hashes. The command prints the report without the per-speaker section. Nothing is sent over a network or put into operation.

## Method fixed before scoring

1. **Rounds 1–18**. Try removing each of the three symbol positions. Learn a pooled reader for every retained pair by counting joint action and topic labels. An unseen pair gets the most common joint label overall. Ties favor the lowest label ID. Keep the removal with the highest in-sample joint accuracy, preferring the first tied removal. The resulting two symbols form the canonical short word.
2. **Circles**. Keep the same 23 rotations as IIIa. Each speaker takes one turn as newcomer. The other seats put five teachers and six test partners into the local circle and eleven speakers in the comparison circle. In each circle, separately rank the 16 symbols at each retained position by decreasing frequency in that circle’s early outputs. Ties favor the smaller symbol. A local word consists of the two ranks, each from 0 to 15. All 256 possible pairs remain distinct. Both circles fit their ranks without the newcomer. The shared reader and pooled ranks use all speakers’ early data.
3. **Rounds 19–27**. Each teacher demonstrates the canonical short word and its local equivalent. For each slot the newcomer counts symbol-to-rank votes, greedily assigns unused ranks to unused symbols in descending vote order, and breaks ties by symbol then rank. Remaining symbols in pooled frequency order take remaining ranks in ascending order. A control learner sees the same inputs with the local words permuted within each teacher, keeping both ranks together. One fixed shuffle per rotation uses seed 38131 plus the zero-based learner index. Teaching never uses the decision labels.
4. **Rounds 28–32**. Freeze all assignments. Each newcomer speaks each of her own fresh decisions to the six partners who gave her no demonstrations. A short-code reader inverts local ranks and applies the frozen pooled pair reader. Score a hit only when action **and** topic match. No feedback enters production.

## Comparisons and decision rule

| Arm | Newcomer sends | Recipient reads |
| --- | --- | --- |
| `untreated` | Pooled ranks without lessons | Local inverse and pair reader |
| `taught` | Ranks learned from paired examples | Local inverse and pair reader |
| `shuffled` | Ranks learned from shuffled examples | Local inverse and pair reader |
| `best_drop` | Canonical pair | Shared pair reader directly |
| `ordinary` | Original three symbols | Each partner’s own frozen reader |

The primary endpoint pools deliveries. Each underlying decision contributes six deliveries. The four two-symbol arms share one reader across those six partners, so their six scores coincide. The three-symbol arm retains individual variation. The paired bootstrap resamples **23 speakers** with replacement 10,000 times using seed 38130, retaining all decisions and deliveries together within a sampled speaker. The interval uses the 2.5th and 97.5th percentiles of pooled accuracy differences. Overlapping circles, common training data, and only one shuffle limit inference.

`passed` requires all three conditions.

- Taught joint accuracy gains at least five percentage points over each of untreated and shuffled.
- Both paired intervals have lower endpoints strictly above zero.
- Taught joint accuracy is at most five percentage points below `best_drop`, or higher.

A pass supports translation into a specified local convention. The untreated control exposes a mismatch between pooled and local vocabularies. The best-drop arm measures what two symbols achieve when the parties already agree. A pass alone establishes neither an advantage over that shared code nor spontaneous language emergence. A correctly translated word can still have the wrong underlying meaning.

## How to read the diagnostics

- `convention_matches` counts exact local words before and after teaching, once per decision. `production_changes` counts changes from untreated to taught. `divergence` compares the local and comparison circles’ words on identical fresh inputs. Zero means their observed productions agree everywhere in this test.
- `novel` measures novelty relative to the five teachers’ examples for that learner. It separates unseen pairs with familiar components, pairs with any unseen component, unseen joint meanings, their overlap with unseen pairs, and unseen original three-symbol words. A new pair can still be familiar to the early shared reader. Teaching labels enter only this retrospective grouping. Subsets overlap.
- `by_action` and `by_round` show joint performance and sample sizes. `bias` separately counts disputes read as confirmations and declines read as acceptances, regardless of topic. Empty subsets have null rates.
- `estimated_payload_bits` estimates potential compression of the two retained positions. Fit one Huffman length table per position from early counts plus one per symbol. Assign shortest lengths to most frequent ranks. Sum lengths on fresh words for fluent local ranks, taught ranks under the local table, and pooled ranks under the pooled table. Lower means fewer estimated bits. A local table may perform worse than the pooled table. These estimates exclude dictionaries, teaching and packet overhead. The actual short word still occupies two four-bit symbols. Frequency ranking alone saves no bits.

## Replay format

`fari.transfer.replay(out)` verifies the two saved array file hashes and yields anonymous teaching records followed by taught productions. Each record has `stage`, `learner`, `event`, `sender`, `receiver`, `kind` and `tokens`. Event indices are local to each stage. A `teach` record contains the two retained canonical symbols followed by the two local ranks. A `say` record contains just the two taught ranks. All 16 values in each position are valid. The iterator itself performs no transport.

Run the synthetic checks without any study data.

```sh
python -B -m unittest discover -s tests -p test_transfer.py -v
```
