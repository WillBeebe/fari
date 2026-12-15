# Phase VII · Does a correction survive?

**Yes, in this structured task.** Starting with the actual [Phase VI](phase6.md) memories, E challenged conflicting reports, checked their origins and amended selected parts of her local model. On inputs never seen in either phase, F preserved **1,215 of E’s 1,216 repairs**. F also retained all 365 new mistakes. A second experiment investigated why.

[Primary design](phase7-plan.md) · [Follow-up design](phase7-calibration-plan.md) · [Run and replay](phase7-run.md) · [Release assessment](ship.md)

## What the Mothers did

We rotated the 23 personal model caches through 506 worlds. Each Mother served 22 times in each role. The first five positions preserve the original group A, B, C, D and E. F is a new student. G reports an observation. H and I are additional witnesses. Each ordered pair occurs once in any two positions. The follow-up also rotates J, K and L as reserve witnesses.

1. **Question.** G sends two input blocks and her three-lamp readings in `say` frames. E compares 48 readings against predictions from her inherited 45-byte state. If a single symbol differs, E sends `which`, citing G’s report. Each 01 in the question marks a disputed cell. An all-zero comparison ends the inquiry.
2. **Check sources.** G replies with `clarify`. In separate sessions E sends the exercises to D, H and I, receives an `echo` and cites it in a `which` question. Each answer includes a two-symbol source declaration and all 48 readings. The question controls which columns E may change. It does not cause a new measurement of each disputed cell.
3. **Revise.** D gives her own prediction using the saved ancestral model. E excludes her teacher's lineage and repeated sources. With at least three distinct remaining origins, E fits small tables to the majority readings. Each challenged lamp must have a strict majority on all examples and at least three fewer errors against that majority. With three binary reports a majority always exists. Its accuracy depends on the witnesses.
4. **Teach.** E persists her state and reopens it in a fresh process. She supplies F with 48 other input and prediction pairs through `teach`. E's worker and circuits close. F receives no checkpoint, question history or earlier examples. A fresh worker fits F from the received pairs and her local glyph order. Another process reopens F for the exam. Questions and replies also cross Comlink.

The first 48 exercises and the next 48 were previously unlabeled exam or cold-start prompts, never supervised lessons. We removed all physical inputs and perceived tuples used in Phase VI, including those exam prompts, before selecting the **7,645 final test inputs**. Every world had 4 to 16 remaining. Padding stays off the wire and outside the scores.

## Original memories · four matched runs

| Condition | Worlds questioned | Worlds edited | E before | E after | F after restart | F without correction |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Natural errors | 392 | 258 | 82.89% | 94.13% | 93.94% | 82.66% |
| One founding output inverted | 506 | 506 | 4.46% | 93.90% | 93.71% | 4.51% |
| Same inversion, one source repeated | 506 | 0 | 4.46% | 4.46% | 4.51% | 4.51% |
| Natural errors, one inaccurate scout column | 506 | 285 | 82.89% | 90.10% | 89.92% | 82.66% |

These are mean exact-word accuracies, with each world weighted equally. F without correction was fitted offline on the same teaching inputs with E’s original labels. In the natural run, following G alone yielded 83.43%, shuffling the lesson labels gave 12.73%, and always fitting the three-witness majority gave 93.20%. The selective policy had a small advantage over unrestricted refitting. Most of the improvement was available from the new evidence alone.

The paired 95% simultaneous intervals for the natural run were +8.03 to +14.40 percentage points for E versus the inherited model and +8.10 to +14.43 for F versus unchanged instruction. On inverted inheritance the corresponding lower bounds were +86.93 and +86.72 points. F preserved 6,853 of 6,870 repairs on that arm. The original symbolic gates passed. These are world-level resamples conditional on the fixed cohort and task, with 10,000 draws and a Bonferroni adjustment over four contrasts per arm.

**Echoes.** In the repeated-source run G sent the same observations to H and I through Fari. They identified G as the source when replying. E saw exactly the same challenge inputs, scout readings and disagreements as in the inverted run. No table changed and F matched the unchanged baseline on every test. In a separate offline check, holding the original responses fixed but treating the origins as shared blocked all edits.

**Where the apparent improvement failed.** The benchmark distinguishes matching the prescribed word from identifying the actual lamp state through the founders’ calibration anchors. Six original sensor caches mapped both middle-lamp states to the same glyph. Canonical exercises can still be spelled with two different cluster codes in those cases. A physically ambiguous answer always counts as a miss.

| Natural arm | Exam questions | E repaired | E broke |
| --- | ---: | ---: | ---: |
| 374 worlds with unique output anchors | 5,661 | 279 | 317 |
| 132 worlds with ambiguous output anchors | 1,984 | 937 | 48 |

The net gain in correct words came from the ambiguous group. Across the full exam, physically verified answers fell from 5,366 before correction to 5,328 after correction and 5,319 at F. A misleading scout also had costs. E broke 649 correct words in that arm.

## Fresh-seed follow-up · can a witness tell the difference?

We froze [a second design](phase7-calibration-plan.md) after seeing that failure. The same 23 sensor caches were used to generate 506 new worlds, inherit new memories and reserve **7,690 untouched questions**. This exercise also ran on a separate Comlink v1.3.0 build.

When E questioned a report, G through L each supplied three calibration flags in `clarify`. A flag says whether the witness’s two local anchors for that lamp are distinct. It contains no lamp value. For each disputed column E used the first five eligible witnesses, or the first three when fewer than five qualified. With fewer than three she kept the old table. Ten challenged columns lacked a qualified panel. No exam label informed the update.

| On the 374 unambiguous worlds | Before | After | Paired gain in percentage points |
| --- | ---: | ---: | ---: |
| E inherited versus revised | 95.26% | 99.92% | +4.66 [3.24, 6.26] |
| F unchanged versus revised instruction | 94.95% | 99.61% | +4.66 [3.24, 6.26] |
| F three witnesses versus calibrated panel | 93.81% | 99.61% | +5.80 [3.85, 7.97] |
| F same panel ignoring flags versus using flags | 98.16% | 99.61% | +1.45 [0.51, 2.56] |

The three-witness and calibrated lessons were transmitted. Ignoring flags was an offline replay with the same six reports and the same voter-selection rule. A further exploratory replay randomly reassigned flags within each panel and column, preserving coverage but losing the association with the observer. It gave 5,300 correct words out of 5,676. This control had no effect on any release gate.

E repaired **265** of 270 previously wrong words on the unambiguous subset, with **zero observed regressions**. F kept all 265 repairs. F still missed 22 answers overall on that subset, including errors outside those repairs. The simultaneous intervals use the same paired bootstrap design over the four follow-up contrasts.

**Do not extrapolate the subset score.** Across all 7,690 questions F matched 7,665 canonical words (99.67%) and uniquely identified 5,654 physical states (73.52%). The original ambiguous anchors disqualify all answers in 132 worlds. The additional witnesses improve teaching without recovering an ambiguity in the original dictionary.

## Scope and verification

The primary experiment completed 51,698 frames in 3,473 sessions. The matched follow-up added 24,532 frames in 1,357 sessions, excluding the separate construction of its inherited models. All exchanges used the existing Fari notation, ephemeral local Comlink handsets and signed Nexum records on one trusted host. Replay checks the local evidence, memories, count summaries and returned predictions. Archived root digests cannot independently recreate the original live signatures.

Nectere’s signed DAG produced four Python components for correction, statistics, voting and paired comparisons. Two panels reviewed the design and interpretation. All eight handoffs were verified. The Nectere interactive plugin could not verify the coordinator identity, so these were DAG runs.

These tests demonstrate conditional revision and transfer under a **supplied** question policy, learner, schedule and glossary. A source declaration is a claim by an authenticated session. It does not establish who actually observed the event. The sensor caches share a renderer and may make correlated errors. There is no evidence here of spontaneous epistemic reasoning, cross-host safety or authority to act on a lesson. No personal transformer weights changed.
