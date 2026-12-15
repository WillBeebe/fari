# Fari · first trials

All measurements describe this cohort and these tasks. The original 23 personal transformers have 2,191,488 parameters each. The language experiments use archived decisions already present in their inputs. They measure how well a message preserves or identifies a choice. Predicting the next decision requires another design.

The trials used 3,094 original decisions through round 37. The same decisions appear in multiple analyses. Repeated listener deliveries and seed repetitions do not increase the number of independent choices. The [first plan](plan.md) and [replication plan](replication.md) document the gates. This was exploratory research with prior knowledge of the first study.

## I · Speech passed

The frozen study trained on 1,468 decisions across rounds 1–18. In rounds 19–24, the other 22 listeners read each of 525 decisions. They recovered both labels in 6,550 of 11,550 deliveries (56.71%). The exact within-speaker permutation expectation was 6.66%. The speaker-clustered 95% interval for the gain was +44.34 to +55.60 percentage points. Later accuracy was 49.86% on rounds 25–27.

A probe changed the first symbol from 11 to 03. A majority heard an invitation turn into a refusal while preserving the topic for only 48 of 256 possible endings. One memorable example of recombination coexists with many exceptions. The listeners learned from supervised labels. The original system never assigned a fixed meaning to an individual slot.

## II · Grammar passed the initial gate

We excluded 123 examples of five action–topic combinations from fitting a new communication layer. The older personal models had already seen examples of those concepts. We imposed separate slots for the action and topic. The learned readouts and inherited symbol preferences supplied the content.

| Withheld combination | Correct in rounds 19–24 |
| --- | ---: |
| Decline · pause clarity | 22 / 23 |
| Invite · tone clarity | 19 / 19 |
| Deliver · pause clarity | 2 / 24 |
| Dispute · pause clarity | 0 / 4 |
| Close · tone clarity | 1 / 6 |
| All withheld | 44 / 76 |

The direct joint result was 57.89% on withheld pairs, with a wide speaker bootstrap interval of 41.0%–71.6%. A lookup restricted to observed pairs necessarily scores zero here. That comparison measures a limitation of the baseline. The original channel, which had seen these combinations, scored 69.74% on this subset. On the later withheld subset the new grammar dropped to 14/38 (36.84%).

Across all 787 later decisions the first reading matched 488 times. On the remaining 299 the sender compared a literal echo to the intended structured pair and supplied the correct labels after a clarification request. The 787 final matches measure an explicit recovery path. The comparison requires access to the sender’s intended labels. It cannot recover intent from an ambiguous utterance alone. The 23 circuits carried 3,258 frames.

## III · One failed design and one successful transfer

[The first convention](dialects.md) shortened two old symbols to a single local abbreviation. It improved accuracy from 15.52% to 19.53%, a four-point gain against a five-point threshold. Discarding the least useful symbol performed better at 47.71%. This trial failed. Its 3,132 delivered frames let us rebuild all 23 learned dictionaries.

[The second trial](transfer.md) used the best two positions and let each community rank their symbols by frequency. This is an imposed rule for developing local conventions. Five residents demonstrated the translation. Six different residents received the newcomer's later production. We rotated each Mother through the newcomer role. The pre-specified replication used fresh rounds 28–32.

| Measure | Outcome |
| --- | ---: |
| Exact agreement with the local wording before teaching | 64 / 419 |
| Exact agreement after teaching | 415 / 419 |
| Joint recovery before teaching | 15.51% |
| Shuffled teaching | 15.04% |
| Joint recovery after teaching | 48.93% |
| Shared two-symbol baseline | 48.45% |
| Original three-symbol listeners | 50.48% |

The improvement over untreated was 33.41 percentage points (speaker bootstrap 95% interval +23.86 to +42.45). It was positive for 21 of 23 newcomers. The six local recipients share a decoding table. On 75 pairs missing from the lessons, trained joint accuracy was only 22.67%. Translation worked. The local conventions gave no convincing advantage over simply sharing the two-symbol code. A separate encrypted replay reconstructed all 23 maps and reproduced all 2,514 receiver predictions from 3,935 teaching frames and 2,514 productions.

## A separate test of dissent

Of five fresh disputes, the original listeners gave 110 confirmation readings in 110 attempts. A [larger supervised readout](readouts.md) with an explicit nine-bit label channel scored 81.15% jointly. Centering on each Mother’s training history improved this to 85.68% (359/419). It recovered four disputes, mistook one for confirmation and converted one of 30 confirmations into a dispute. Never let a learned interpretation grant authority.

## IV · Evidence retrieval passed

[Five independent fits](evidence.md) trained 1,638,384 parameters each using representations of work and reasons, with no action or topic targets in the matching loss. Each speaker sent three symbols. Each receiver scored four possible continuations of the same recorded example in a different network layer. All four options shared author, action and topic. Only 60 of 420 decisions in rounds 33–37 qualified, forming 15 nonoverlapping groups from ten authors. This selection limits generalization.

| Comparison | Four-way accuracy |
| --- | ---: |
| Within-group shuffle, exact expectation | 25.00% |
| Fixed random projection with trained linear decoder | 57.67% |
| Trained sender, same personal model for both views | 81.67% |
| Separate probe of the final reason token | 37.33% |
| Trained sender, different personal models for the views | 67.65% |

The primary gain over shuffle had a conditional 95% interval of +48.48 to +65.00 percentage points. The gain over the fixed projection was +13.5 to +36.0 points. The secondary probe gained +3.08 to +21.47 points over shuffle.

In the harder follow-up, all 23 personal transformers independently processed the candidate records. The 22 other listeners for each source used their own representations. The shared sender and receiver networks stayed frozen. Across 220 sessions and 6,600 delivered messages, the 95% interval for the gain over shuffle was +33.41 to +51.25 points. Listener averages ranged from 61.67% to 71.67%. The same 60 decisions underlie both results. The secondary probe and cross-model test still share input text. Wording, lengths and other incidental correlations can explain some of the success. A new task with independent observations of the same underlying event would make a stronger test of shared meaning.

## Outside reviewers and cost

Nectere completed four signed methods reviews on two Astra checkpoints. The task and output bindings were checked by the local Mothers verifier. The reviewers highlighted the risk of giving the sender a known decision, repeated listeners, and shortcuts through shared features. The reviews informed the control design.

Grok 4.7 Build correctly decoded 276 of 276 synthetic queries in 23 independently generated factorized vocabularies. Eight scored calls reported $0.544256. One grouped request timed out and its four puzzles were completed individually. Shuffled-example controls timed out. The positive result shows the puzzles are learnable. It gives no estimate of the effect of shuffling and says nothing directly about Grok's ability to read an actual Mother.

Ada's catalog was reachable. All attempted completions returned HTTP 429, with the streaming check reporting the daily spend ceiling. No Ada completion contributed to any result. There is no complete invoice for unscored attempts or subscription usage. No RunPod compute was rented. Training and encrypted replay ran locally, and external reviewers saw only abstract designs or synthetic puzzles.
