# Phase VI · What survives a handoff?

**The final learner E matched C on 32,114 of 32,384 unseen events (99.17%).** E retained nearly all of C’s correct answers and reproduced 5,293 of her 5,373 mistakes. The chain preserved a learned mapping remarkably well. Fidelity came with very little error correction.

[Design and acceptance criteria](phase6-plan.md) · [Reproduction](phase6-run.md) · [Previous trial](phase5.md)

## The experiment

```text
A and B observe 48 events  →  C learns and exits
C reopens her table        →  D learns from 48 fresh demonstrations and exits
D reopens her table        →  E learns from 48 more demonstrations and exits
All three reopen           →  each answers 64 previously unseen questions
E reopens separately       →  32 additional questions from an unused reserve
```

The study used all 23 personal model sensor caches and 506 five-Mother rotations. Each Mother served 22 times in each role. Every ordered pair occurs once for any two fixed roles. This covers a balanced sample of five-member groups. No live Mother was contacted and no obligation was created.

Eight binary controls yield 256 possible joint inputs. A sees four, B sees four. Three binary lamps each depend on a hidden combination of three controls with at least one from each panel. The wiring and polarities change in every world. A reports lamps one and three and B reports lamp two. Their local readings use the frozen first-layer projections from [Phase V](phase5.md) with randomized weather distractors. They have no later role in that chain.

A scheduler excludes every original physical input and every observed eight-symbol tuple, including misreadings. It draws the successive disjoint blocks before looking at outcomes. Teachers receive new, unlabeled Fari exercises. C and D supply their own predictions as the next learner's only supervision. All inter-Mother examples travel in Fari using `teach` over encrypted Comlink. Separate `say` circuits carry questions and answers after all three memories have been frozen. Learners get only received glyphs, a common format, an agreed exercise schedule and a private glyph preference order. They receive no physical labels, wiring, teacher parameters, IDs, signatures, timestamps or prior examples from earlier generations.

### What is persisted

The [learner](../fari/heritage_fit.py) searches one-, two- and three-input subsets independently for each lamp. It minimizes mistakes plus the number of positions used. It has no parity operator. Each fitted state occupies **45 bytes**. Each of the three 15-byte records stores three input positions, three reference glyphs, eight lookup values and a fallback value. This excludes the runtime, tokenizer, local calibration, receipts, schedule and transport overhead.

The coordinator persists the fitted bytes after the worker exits. It starts a new interpreter with two Python source files, the local states and fresh queries. The worker checks a diagnostic fingerprint. The offline auditor also reconstructs all six sets of memories from their own received lessons, checks every handoff against a clean restart, and reproduces every exam prediction. There is no update to the personal transformers.

Each process batches 506 independent tables. The harness retains a separate private audit copy of signals and an offline oracle. These are software data-flow boundaries on one trusted host. The study does not claim isolation from an operator. Deterministic configuration hashes bind code, sensor snapshot, roster order, stage and condition to the local state. Identical reruns share that configuration. A trusted archived receipt is needed to check an existing table. Hashes alone confer no authority.

## Prespecified results

| Student | Correct three-symbol answers | Exact word | Unambiguous physical reading |
| --- | ---: | ---: | ---: |
| C | 27,011 / 32,384 | 83.41% | 70.51% |
| D | 26,921 / 32,384 | 83.13% | 70.24% |
| E | 26,877 / 32,384 | 82.99% | 70.15% |

C and E agreed on all 64 questions in **479 of 506 worlds**. E preserved 26,821 of C’s 27,011 correct answers (99.30%) and repaired only 56 of C’s 5,373 errors (1.04%). In the remaining 24 wrong-to-wrong changes, E gave a different wrong answer.

Some observers associated both physical readings with the same glyph. The benchmark resolves these cases with the two distinct cluster codes when building canonical words. In 132 worlds at least one output calibration pair collapsed. The stricter score requires unique interpretation using the original anchors and counts ambiguity as an error. Later exercises use canonical input codes. They introduce no additional sensor noise.

### Did the original feedback cause E's behavior?

We independently transmitted a second condition with the same participants, queries and wiring. Only the founding feedback changed. The two glyphs for one randomly selected lamp traded places in every demonstration. On **32,243 of 32,384** exam questions (99.56%), E changed exactly that lamp and preserved the other two. Against the unchanged underlying word, this second E was correct only 4.35% of the time.

Both arms together completed 19,228 verified frames across 1,794 local Comlink sessions. There were no missing worlds. The [offline controls](../fari/heritage_score.py) use the original exercises and never contribute frames to those counts.

| Comparison | Final word accuracy |
| --- | ---: |
| Original teaching | 82.99% |
| Shuffle whole answers during C to D | 12.25% |
| Shuffle whole answers during D to E | 12.40% |
| Replace C’s feedback with a different rule | 12.70% |
| No teaching, given the output alphabets | 12.56% |
| Clean sensors from the start | 99.05% |

All prespecified gates passed. The weakest simultaneous 95% lower bound for E’s advantage over the three primary controls was +67.69 percentage points. E lost 0.41 points relative to C, with a simultaneous interval of −0.72 to −0.15 points. The analysis uses 10,000 paired world resamples with Bonferroni adjustment over four comparisons. These intervals condition on the fixed roster, task family and learner. Removing any one Mother from all roles yielded 81.97% to 84.74% E accuracy.

### How much personalization mattered

A and B's personal sensor readings influence the data. C, D and E use their frozen model's glyph order to resolve ties. A fixed numeric order produced **identical answers on all 32,384 E questions**. The observed inheritance is compatible with ordinary symbolic distillation. This design supplies the schedule, the vocabulary format, a common learner family and the types of exercises. It leaves open whether agents could invent, negotiate or independently maintain those conventions.

## Additional checks after the primary study

**Opening E alone.** From a fresh checkout, the answer program received a directory containing E’s fitted bytes, verification metadata and 32 additional opaque questions per world. It took no sensors, earlier tables, lesson archive or answer key. E answered 13,425 of 16,192 new questions correctly (82.91%). Unambiguous physical recovery was 70.17%. The new questions and returns added 1,518 verified frames and 46 local sessions. Scrambling the bins in offline copies gave 12.96%. Guessing with the same two-symbol output alphabets gave 13.02%. This is an immediate restart on fresh events. Durability over months and portability across hosts are untested.

**Why mistakes recur.** An [exploratory offline comparison](../fari/heritage_errors.py) replaced C’s instruction of D with new A/B observations on D’s exercises. D taught E as before. We removed 141 exam rows whose glyphs collided with these newly sensed inputs from all three comparison groups. The matched subset had 32,243 rows and 5,351 C errors.

| Source of D’s lesson | E correct | E reproduced C’s exact mistake when C was wrong |
| --- | ---: | ---: |
| C’s answers | 82.99% | 98.50% |
| Fresh observations with the same sensors | 82.31% | 54.96% |
| Direct clean observations | 99.44% | 0.24% |

Agreement alone overstates the independent evidence. Shared sensors produce many of the same errors. The contrast with the inherited chain also shows that transmission carries additional mistakes. The inherited and freshly observed branches agreed on 84.66% of the subset. Accuracy was 88.66% when they agreed and 51.71% when they disagreed. Disagreement flagged only 43.56% of the inherited branch’s errors.

## Consequences for Fari

The useful new capability is a small, restartable local lesson that a recipient can teach onward. Fari gained this behavior without changes to its tokenizer, Comlink, Nexum or Nectere. Comlink carries the messages and Nexum verifies signed history. A receipt can establish delivery, but agreement down a lineage does not constitute independent corroboration.

The next experiment should teach a receiver to identify shared ancestry, request a fresh observation on disagreement, and measure whether correction survives the next handoff. Keep inherited beliefs advisory until there is evidence for reliable correction and separate authorization. Nothing in this study enables automated decisions or changes production behavior.

Nectere's signed DAG built the learner and paired statistics modules. Two additional panels reviewed design and interpretation. The local verifier checked all six accepted handoffs. Tests covered the synthetic chain, damaged and swapped state, split overlap, one-column intervention and replay. Private receipts, arrays, checkpoints and the example viewer remain outside source control.
