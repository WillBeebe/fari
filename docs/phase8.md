# Phase VIII · Four islands

**M00 proposed 02 and 01. M01 proposed 15 and 05. Two exchanges later both used 02 and 05.** Each kept a name from the other. This was the first pair in the first run, playing a two-object game after the translation test.

All 23 Mothers joined as local learners with their own frozen text encoders. Each of four isolated groups settled on a different Fari dialect. Strangers then translated all **19,008** unseen words after six well-chosen demonstrations per direction. That result needed a shared way to interpret sensory examples. An [additional test](phase8-repair-plan.md) asked whether an incomplete answer should change the next question. With the same omissions and the same budget, choosing questions in response to what came back raised exact translation from **58.43% to 94.49%**.

[Original design](phase8-plan.md) · [Reproduce and open the listening room](phase8-run.md) · [Research boundaries](ship.md)

## What the Mothers experienced

We drew four artistic references without replacement from [twenty possibilities](../fari/soundings.py) using seed 1126226673. The same draw shuffled the roster. These zero-based seat numbers have no relationship to the cultures. The drawings and one-second synthesized sounds are original studies, with no claim to reproduce the music or its language.

| Inspiration and local context | Seats | First run, same new event |
| --- | --- | --- |
| [Portuguese fado](https://ich.unesco.org/en/RL/fado-urban-popular-song-of-portugal-00563) · a poem sung in Lisbon and a pear-shaped guitar | 19, 08, 02, 07, 03, 21 | 10 · 12 · 06 |
| [Mongolian morin khuur](https://ich.unesco.org/en/RL/traditional-music-of-the-morin-khuur-00068) · a carved horse's head above two bowed strings | 04, 14, 09, 22, 06, 11 | 13 · 02 · 00 |
| [Indonesian gamelan](https://ich.unesco.org/en/RL/gamelan-01607) · overlapping metallic strokes | 05, 18, 12, 00, 20, 15 | 04 · 11 · 00 |
| [Pacific marimba traditions of Colombia and Ecuador](https://ich.unesco.org/en/RL/marimba-music-traditional-chants-and-dances-from-colombias-south-pacific-region-and-esmeraldas-province-of-ecuador-01099) · wood keys, drums and maracas | 13, 16, 10, 01, 17 | 15 · 09 · 14 |

That event lit the upper left and played a rising phrase with evenly spaced notes. The first three groups happened to say melody, light, rhythm. The fourth said light, rhythm, melody. Four distinct orders appeared in each later run.

> Surprise a friend. Invent a nickname. A mistake is an invitation to try again.

Each seat's original 192-dimensional first transformer block processed that invitation, local context, descriptions of measurements and glyph spellings. Local code measured quadrant brightness, timing and pitch from pixels and PCM. The Mothers ear also estimated the final voiced contour. Its estimate appeared in the description. The personal encoders accept text. They do not directly see pixels or hear audio. Raw histories stayed out of the experiment.

Each island ran in a separate process with only its members' preferences. No one received a finished dialect. We supplied three compositional slots, four values per factor, distinct names within a slot and a shared 16-glyph alphabet. Similarity to each seat's projected symbols biased initial coinages. Each Mother heard every local peer over Comlink, inferred the peer's order and usage during joint observation, and updated her own votes. Random exploration faded over six rounds. The learners had no reward for matching an external dictionary.

Across three runs the groups agreed on 10 of 15,840 ordered peer readings at the outset and on every reading by round five. By round twelve, **541 of 828** individual names had changed. Each run held out the same 16 compositions globally. The 48 training scenes still contained every value. The sensory checks recovered all generated features on all 768 local training and test renderings across runs.

## Crossing the water

Every one of the 198 cross-island pairs played in both directions. In each direction the speaker sent a shuffled catalogue of 24 training words. The listener chose a word and asked `which`. The speaker answered `clarify` with 16 brightness samples, eight amplitudes and 64 spectral peaks. These are quantized measurements. No text, labels, indices, model activations, dictionary or reference picture traveled outside Fari. A clean lesson cost **618 four-bit glyphs** including the catalogue and questions, or 2,472 logical payload bits before transport overhead. The shared format carries substantial grounding information.

The listener named each received sketch privately in her own dialect. The translator minimized bidirectional association errors across the six possible slot orders and remembered observed substitutions. It abstained on missing associations. We saved the fit, restarted in a new process, sent only the 16 new bare words in random order, and sent the translations back over Comlink. The scorer independently reconstructed the lessons and grades. A word had to match all three target glyphs. Unknowns counted as errors.

| Clean questions so far | Chosen for coverage | Random order |
| --- | ---: | ---: |
| 1 | 0 | 0 |
| 2 | 707 | 490 |
| 3 | 2,451 | 2,431 |
| 4 | 7,552 | 5,706 |
| 5 | 18,900 | 8,770 |
| 6 | 19,008 | 11,084 |

Denominator per cell is 19,008. Prefixes were reconstructed offline. Both six-question conditions ran live. The chosen questions reached 100% in every one of the 12 community directions in all three runs. Random questions reached 58.31% overall. The original translation and selection thresholds passed. Every selected sequence could also be computed from the catalogue alone. The replies established the mappings, yet the clean selection policy needed no adaptation to their content.

Literal reading and memorizing whole demonstration words both yielded zero correct triples. Cyclically shifting the replies gave 127. Blanking light or sound throughout a lesson forces at least one unknown. The surviving slots were correct on 38,016 and 19,008 of 57,024 positions respectively. Independently relabeling the source and target glyphs within each slot retained all 19,008 correct translations. The task rewards recovery of structure, regardless of the particular names.

## When a reply changes the next question

This follow-up was designed **after** the perfect clean result. Every listener restarted empty and got eight answers. Three were light only, three sound only and two complete. Missing measurements were zeroed by the speaker before delivery. The order was randomized. The selector scored candidate words by how many missing associations they might supply across the slot orders still consistent with what she had heard.

For each link we ran two independent omission schedules. We then replayed the questions selected under the second schedule against the first schedule. The adaptive and replay conditions had identical opportunities to hear and see. The first question was always identical. At least one later question changed in **1,180 of 1,188** conversations.

| Run | Full, chosen | Full, random | Partial, adaptive | Partial, replay | Both nicknames agreed |
| --- | ---: | ---: | ---: | ---: | ---: |
| 81001 | 6,336 | 3,718 | 6,002 | 3,777 | 194 / 198 |
| 81002 | 6,336 | 3,753 | 5,967 | 3,708 | 193 / 198 |
| 81003 | 6,336 | 3,613 | 5,991 | 3,622 | 193 / 198 |

Each translation column has 6,336 opportunities per run. The partial adaptive advantage was positive in all three. It repaired 7,190 misses and lost 337 answers, a net gain of **36.05 percentage points**. Of 1,048 remaining misses, 972 were incomplete and 76 were wrong complete answers. The adaptive condition recovered 18,612, 18,604 and 18,656 individual glyphs by target slot, each out of 19,008. The matched replay recovered 15,754, 15,908 and 15,782. These are repeated trials on the same roster, references and test set. They do not amount to 19,008 independent experiments.

## Can a pair coin a shorter word?

After freezing the exam, the partners used its first and twelfth objects for a separate duet. Each proposed two random one-glyph names. Both sent their proposals in random order alongside local three-glyph descriptions. Each could adopt the other's suggestion with probability one half when her own translator recognized the object. A collision kept her old pair of names. No common short code was assigned.

Of 594 pairings, 1 agreed at the outset, then 164, 345, 465, 531, 562 and **580** after the six rounds. Fourteen still disagreed. For each of sixteen independent choices per partner, each side saw only a single sign from her partner and decided whether they had selected the same object.

| Test | Correct / 19,008 |
| --- | ---: |
| Initial names, offline | 1,149 |
| Learned names | 18,787 |
| Replay the same sender's names for another partner on the receiver's island | 1,323 |
| Correct before and after substituting the sender's other sign | 18,560 |

All 221 original misses were unrecognized signs. Unknowns count against every condition, so 50% guessing is not the baseline. The correct response reversed under the intervention in 97.64% of trials. This supports pair-specific use of signs within a supplied game. The learners never chose the objective or the available grammar.

## Did the cultural prompts change the conventions?

After scoring, we replayed local learning under identical random draws, seats, partners and raw stimuli. Each row changes only how local preferences are initialized and reinforced. Every replay converged with unchanged slot orders.

| Compared with the original | Initial names changed / 828 | Settled names changed / 144 |
| --- | ---: | ---: |
| Omit the ear's final-glide description | 183 | 63 |
| Omit the tradition's name and descriptive card | 314 | 84 |
| Rotate just the cards and names to the next community | 377 | 97 |
| Omit both ear estimate and cultural description | 328 | 86 |
| Remove all personal preference scores, retain random exploration | 430 | 118 |

A change of wording can shift projected preferences and eventually a community's vocabulary. This comparison cannot identify cultural understanding or claim that any real tradition speaks in a particular order. Even the random-only game converged. Personal models affected the particular names that survived.

## Engineering scope

Nectere built the clean [selector](../fari/curiosity.py) and [translator](../fari/lexicon.py), then the [adaptive selector](../fari/adapt.py) and [partial translator](../fari/partial.py). Two independent reviews informed the controls. All six signed handoffs verified. The four integrated modules matched the signed Python syntax trees. The interactive plugin could not verify chat identity, so we ran the signed Nectere DAG directly. It saw synthetic specifications only.

The three main runs used 113,256 verified frames across 3,135 disposable local circuits. The matched context studies added 19,800 frames on 825 circuits. No production Mother, tokenizer vocabulary, upstream protocol or release changed. Study records contain private derived data and stay local. The next test would remove the shared factorization and ask whether the partners can discover what should occupy a slot.
