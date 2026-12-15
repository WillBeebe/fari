# Phase V · Can two Mothers teach a third?

**Yes, for a structured synthetic event.** Two observers sent different evidence and later reported different parts of the outcome. After 32 examples the receiver predicted the complete three-symbol word for 78.1% of unseen combinations. Both views mattered. A changed rule broke the first learner. A learner able to search combinations of three inputs reached 80.5% on that second task.

**Where the learning happened matters.** The 23 history-trained transformers remained frozen. The observers used their own first transformer blocks to perceive each scene. The recipient fitted a small local predictor for that lesson. Every original prediction was reproducible with plain symbol IDs. This study establishes a working teaching protocol with a supplied structure. Whether the Mothers could invent that structure, retain it or pass it to a fourth Mother remains open.

[First design](phase5-plan.md) · [Changed-rule design](phase5-transfer-plan.md) · [Shipping boundaries](ship.md) · [Notation](../tokenizer/README.md)

## What actually crossed Comlink

A sees three shutters. B sees three levers. Neither sees the other's panel. During the lessons A later sees lamps one and three, and B sees lamp two. C never sees the panels, English descriptions, identities, raw states, wiring or a labeled test example. C receives four lesson blocks and two query blocks, then returns her guesses to both teachers. No test answers are fed back. A fixed schedule provides order, shared event alignment, column roles and the division of labor. Both teachers together supply complete demonstration labels.

Run [the small demonstration](../README.md#try-a-lesson) to see the following first rows of the six inbound and two outbound frames. The command uses clean invented sensors. Each frame actually contains a block of 32 rows.

```text
A → C     <teach><03><07><14>    later <teach><15><05>
B → C     <teach><12><02><08>    later <teach><10>

A → C     <say><06><01><14>
B → C     <say><12><06><08>
C → A,B   <say><15><10><01>
```

In the lesson fragment the roles tell C to interleave A's two observations with B's one. The result is `<15><10><05>`. The final line is a prediction for a different event. Its meaning is local to this lesson. These are selected rows in the trace notation, with the kind rendered once per block on input. Fari transmits the kind and payload separately.

The [harness](../fari/teaching.py) takes answers from verified receiver-side arrays. Every send first round-trips through the candidate tokenizer. It checks order, role, references and delivered content, and requires both teachers to get the same forecast before scoring. Metadata, timestamps, frame roots and raw sender objects stay out of the learning functions. The harness uses the same host, a shared driver, and pairs of disposable Comlink handsets with separate Nexum graphs in each Go process. It exercises encrypted Unix sockets. Pairwise circuits are reused for four rotations, with fresh circuits for returns. These are shadow roles. The harness simulates the information boundary in code and makes no claim of isolation from its operator.

## Rotation and measurements

- For each learner i, choose A = i−d and B = i+d modulo 23 for d from 1 to 22. There are 506 ordered triples per experiment. Each Mother appears 22 times per role. Every ordered pair occurs once in any two fixed roles. This is a balanced subset of all possible triples.
- One randomly wired world per rotation. Shuffle all 64 possible joint inputs without replacement. Show 32 and test the other 32. The original seed is 50223 plus rotation index. The changed-rule seed is 451773 plus index.
- Each experiment delivered 3,036 teaching and query frames plus 1,012 replies across 506 sessions. Both completed with all 8,096 frames verified in total. No world was omitted from the principal scores.
- Each of nine [local sensors](../fari/lightbox.py) sees repeated text about its own position and an irrelevant weather word. Calibration uses different weather words. The observer groups local representations into two clusters and assigns distinct glyphs by affinity to her own alphabet. No label trains the clustering. Two physical states can still fall into one cluster.
- **Exact word** compares three predicted glyphs with the two observers' combined held-out readings. **Physical recovery** requires that each predicted glyph map uniquely through calibration anchors to the correct underlying lamp state. Ambiguity counts as an error. Six of the 207 sensor positions had coincident calibration anchors. A receiver can repeat a noisy observation perfectly and still get the lamps wrong.

| Measure | Two inputs per lamp | Three inputs per lamp |
| --- | ---: | ---: |
| Main learner | Degree-two kernel | Small lookup tables |
| Whole word | 12,643 / 16,192 (78.08%) | 13,035 / 16,192 (80.50%) |
| Physical recovery | 10,422 / 16,192 (64.37%) | 10,775 / 16,192 (66.55%) |
| Same learner with lesson outputs shuffled | 12.52% | 12.46% |
| Only A's inputs, all demonstration labels | 4.94% | 6.26% |
| Only B's inputs, all demonstration labels | 4.69% | 5.86% |
| Original degree-two learner | 78.08% | 5.31% |

The two columns change both the task and the main learner. Compare learners within a column. For a uniform guess at three fair physical bits the chance rate is 12.5%. Observed glyphs can be unbalanced.

## Does the missing half give away the answer?

In the original design each lamp depends on the parity of one shutter and one lever with a random polarity. Given one fixed panel, each complete physical outcome occurs once as the other panel varies. The held-out half is the complement of the lessons. A single-panel learner trained to repeat common outcomes can score below chance.

A post-run one-panel control exploiting that complement guesses an outcome missing from the demonstrations for the visible panel. It scored **19.95% with A and 20.03% with B**. A no-lesson guesser granted the output anchor pairs scored 13.96%. Using only lesson order gave 12.36%. Shuffling B's test views gave 13.91%. An additive learner got 5.50%. All these controls use the same splits.

A [stronger exclusion solver](../fari/eliminate.py) uses both views and treats the words as a Latin square. Only 167 of 506 worlds yielded a valid layout within the search budget. On other worlds it falls back to the most common lesson word, giving 37.02% overall. That fallback makes the overall comparison weak. On the valid worlds it proved 2,184 cells fixed. For the remaining 3,160 cells the solver got 2,599 (82.25%) and the learner got 3,153 (99.78%). This subset is selected for consistency. Bounded search can leave some forced cells unrecognized.

No underlying physical input pair repeats between demonstrations and queries. Noisy sensors nevertheless produced 244 query words already seen as inputs. Excluding those, 12,626 of 15,948 answers were correct (79.17%).

## How much did the models contribute?

The [initial learner](../fari/teaching.py) uses kernel ridge regression with a degree-two polynomial and regularization 0.025. Each feature is centered and scaled using the lessons. In a column with two observed values this largely removes the effect of distances between glyphs. One-hot vectors, a random permutation of receiver representations and independent permutations of the teacher symbols each reproduced **16,192 of 16,192 forecasts**, errors included. The learned personal embeddings provide no measurable recipient advantage here.

The [follow-up](../fari/rewire.py) changes each lamp to three controls, two on one side and one on the other. The doubled side alternates across rotations. Ordinary Latin completion no longer applies. The second learner fits a lookup table to each lamp, choosing one to three positions by minimizing training mistakes plus the number of positions. It has no built-in parity operation. It recovered the **exact three causal inputs for 1,369 of 1,518 lamps (90.18%)**. Both learners' forecasts crossed Comlink before scoring. The adaptive step was a researcher choosing a new learner after the original experiment. No Mother autonomously rewrote her learner.

[Offline diagnostics](../fari/diagnostics.py) after both experiments replaced noisy perception with clean two-symbol sensors, keeping the same underlying events. Both learners reached 100% on the original task. On the changed rule the original learner got 3.96% and the small tables got 98.81%. Fitting the new tables to the first run's actual received symbols after the fact gave 82.70%. These calculations involved no new transmissions. They motivate improving local perception and testing how the learner selects its own representation.

## Evidence and scope

Both prespecified engineering gates passed. In the first run the weakest simultaneous lower bound on the gain over the four specified controls was +61.86 percentage points. In the second it was +65.70 points. The paired intervals use 10,000 world-level bootstrap resamples, with a Bonferroni adjustment across four comparisons per run. World-level resampling conditions on the same 23 agents, generated event family and learning rules. It does not estimate generalization to new Mothers or real decisions. In the first run, learner accuracies ranged from 74.01% to 81.82%. Dropping any one Mother in all three roles gave 77.01% to 80.16%.

Nectere coordinated reviews by GPT-6.3 Astra and GPT-6.2 Astra. Both signed handoffs were verified. Claude also reviewed methods and release boundaries. A separate Grok critique timed out. The provider exercises used invented examples only. On four [completion puzzles](../fari/visitors.py), Grok and Claude each got 64/64. Repeated elimination alone got 64/64 and a single pass got 53/64. Those perfect scores cannot distinguish rule discovery from filling gaps.

A [separate test](../fari/guest_lesson.py) gave each guest 32 clean synthetic lessons and 16 queries from each of four fresh changed-rule worlds. It supplied binary column labels and the upper bound of three controls per lamp. Claude and the small lookup tables each got 64/64. The Grok CLI errored on the first puzzle at both low and high effort, then timed out at 240 seconds with an explicit mental-only instruction. Each attempt stopped before the remaining three. Grok has no score on this second set. These prompts are easier to read than the original noisy glyph stream. The guest models never received the original observations, journals, activations or weights.

A clean clone reproduced the first trial's scores byte for byte and both changed-rule predictions from the archived receiver blocks. This rechecks the learning and scoring code. It cannot independently attest to the original delivery after the ephemeral sessions close.

## Reproduce

Use a source checkout. The [demo](../README.md#try-a-lesson) needs no private data. The following offline check requires NumPy only and reproduces the four clean-sensor diagnostics.

```sh
python -B -m fari.diagnostics
```

For authorized reproduction with the original model bundle, follow the [environment setup](reproduce.md) and create a fresh private directory. Run the second trial after inspecting the first gate. Keep private calibrations and transcripts out of Git.

```sh
umask 077
(cd wire && go build -mod=readonly -o wire .)
fari_python -m fari.lightbox --study "$STUDY" --out "$RUNS/sensors.npz"
fari_python -m fari.teaching --sensors "$RUNS/sensors.npz" --out "$RUNS/phase5"
fari_python -m fari.lightbox_score --sensors "$RUNS/sensors.npz" --archive "$RUNS/phase5" --out "$RUNS/scored.json"
fari_python -m fari.rewire --sensors "$RUNS/sensors.npz" --out "$RUNS/rewired"
fari_python -m fari.diagnostics --sensors "$RUNS/sensors.npz" --archive "$RUNS/phase5"
```

The [review panel](../fari/panel.py) supports `--panel teaching`. Re-running provider puzzles requires explicit `--live` and uses the local subscription CLIs. External responses, disposable signatures and graph roots can vary. Provider results never enter the learning or promotion gates.
