# Phase XI · Eight beats

A Mother can use her own previous results to choose how to listen. On the first 506 scored performances, personal routing recovered **274 complete scores and visual briefs**. The strongest fixed instrument recovered 160. The environment was designed to reward local adaptation. This measures a learned choice among small perception models, with no claim that a particular personality survives a model change.

We used all 23 verified Phase IX learners. Each met every other learner in three paced rotations. The last 598 exchanges tested anonymous music from the material workshop. Across **2,116 exchanges** the bridge delivered **27,508 signed Fari frames** over disposable, encrypted Comlink connections. All source images and waveforms were generated locally. No live sensors, identity keys, external action dispatch or production timers were involved.

## How a decision happens

A light gives one of three commissions. Eight tones or rests must meet its rule. All scores must include C, E and G. Hush needs three rests and ends in C. Echo needs two rests and repeats its first four beats. Climb needs one rest, a contiguous CEG and a final G.

The bench pairs each melody with two different lights. One instruction fits, the other fails. The audio is byte-identical within each pair. The sender relays the bench performance. The workshop authors remain anonymous.

1. The speaker teaches its ordering of the 16 intensity signs, derived from its learned Phase IX dictionary. This is an engineered, reversible scale. The tokenizer stays unchanged.
2. Every 125 ms the sender measures one 36 × 24 RGB frame and 2,000 mono samples at 16 kHz. A Fari `part` contains the light level, three spatial intensities, three colors and six spectral amplitudes, all in the taught alphabet. Raw media stays local.
3. On the first received packet, the listener picks a model from its history in the observed light. It updates the visual estimate and appends a pitch or rest on every verified packet. Partial results are provisional.
4. Only a matching signed `end` can release an `echo` containing the selected model, estimated commission and eight perceived notes. The action is a `refer` confirming or disputing that interpretation under the fixed rules. A final `refer` returns the grader’s evidence. No English, answer or sample ID enters the decision path.
5. The local journal accepts a complete wave once. The chosen model earns the mean of correct visual identification, fraction of notes correct and correct verdict. A separate replay settles material costs.

Each listener has three fitted ridge models trained on 288 independent practice beats, with hidden features from its archived dictionary. The models use position and fundamental, color and octave, or both. Each learner tries each model in each light and then uses an upper confidence bound. In the first scored rotation, 21 used all three and two used two. These are numerical model choices made by the research learners. No conversational model was asked to report a preference.

## First test

The first 506 performances establish experience. The next 506 use fresh scores within each listener. Experience continues to accumulate after each decision. Each member of an audio pair is a separate opportunity, and each learner may change routes between them.

| Selection rule | Exact light and entire score | Correct verdict |
| --- | ---: | ---: |
| Own experience | **274** | **392** |
| Position and fundamental | 142 | 324 |
| Color and octave | 160 | 333 |
| Fusion | 68 | 284 |
| No history at each choice | 126 | 316 |
| Another listener’s history | 131 | 323 |
| Pooled history | 149 | 326 |
| Vision alone | — | 263 |
| Sound alone | — | 253 |
| Ambient light alone | — | 253 |

The gain over color and octave was **22.5 percentage points** for exact recovery. The paired 95% interval was 18.6 to 26.1 points from 10,000 listener-cluster resamples. Intervals are descriptive and unadjusted for selecting a baseline. The personal route got 497 visual briefs and 275 complete melodies right. It confirmed 4 invalid deliveries and disputed 110 valid ones.

The fixed and history controls replay the very same received signs. Pooled history includes the listener. Peer substitution uses the closest prior exposure count in that light, matching exactly in 488 of 506 trials and within two in the rest. Both substitute recorded histories at choice time. The single-channel verdict controls use first-pass majority tables over the corresponding fusion estimates or light. The audio and light-level controls face exactly opposing labels. No claim about an optimal single-sense classifier follows.

A random assignment gives each listener three kinds of interference across visible lamp settings. The learner sees the brightness and sensory evidence. It has no access to the assignment. The advantage could come entirely from learning this local environment.

## The hearing revision

In the dropout setting the original listeners mistook 311 notes for silence. This accounted for 75 mistaken disputes. We saved the original results and [specified a follow-up](phase11-harmonics-plan.md). We changed only the fusion model’s hearing head, added practice with either octave missing and gave it the maximum amplitude per pitch. We cleared only this arm’s history to give the replacement a fresh audition.

| Another 506 performances | Exact | Correct verdict | Wrong confirmation | Wrong dispute |
| --- | ---: | ---: | ---: | ---: |
| Revised hearing over Comlink | **348** | **426** | 0 | 80 |
| Original hearing, uninterrupted history | 273 | 394 | 0 | 112 |
| Original hearing, same selective reset | 215 | 363 | 1 | 142 |

The old models ran offline on the new packets, each with its own evolving counterfactual history. Relative to uninterrupted history, 77 verdicts improved and 45 regressed. The net gain was 6.3 points with a paired 95% interval of 4.0 to 8.7. The new model recovered all 156 dropout performances exactly. The remaining failures occurred under competing signals. Of 253 valid deliveries, **80 were still disputed**. A consequential deployment would need a way to ask again before imposing a cost.

## Joint experiment with the material workshop

The workshop operator supplied a frozen four-round comparison covering 318 decisions and all 23 names. We applied the workshop tests to the first scored rotation in an isolated ledger starting at zero. Every open commission is accepted. An invalid delivery creates a repair obligation for its helper. A false confirmation costs the owner the next personal turn. Rest comes first, then the oldest outstanding repair. A repair uses a deterministic nearest-valid editor and costs a full turn. Helping peers remains possible.

Of 506 personal slots, 345 became commissions, 159 went to mechanical repairs and two were lost. There were 168 invalid deliveries, nine repairs left open and one pending lost turn. Three false confirmations occurred on open commissions. The fourth sensory error happened outside a commission. These shadow balances never entered the workshop. The editor’s successes do not measure learning.

For the separate transfer probe the operator supplied the seven-round export. The four-round baseline had no passing example. One editor-assisted entry and twelve repairs selected from menus of passing scores yielded eleven distinct compositions. With learning frozen, every listener received every item under the matching and mismatching instructions.

| Workshop source | Accepted valid | Disputed invalid | Exact reconstruction across both |
| --- | ---: | ---: | ---: |
| Single assisted entry | 19 / 23 | 23 / 23 | 38 / 46 |
| Twelve repairs with repeats | 238 / 276 | 275 / 276 | 462 / 552 |

Both verdicts were correct for **257 of 299 pairs**. In 19 pairs the listener had previously encountered the same score in the generated schedule. This is transfer through simulated sensors, with repeated compositions and a selected set of passing works. It does not establish independent authorship or general music comprehension.

## Timing and integrity

The timer starts after setup and alphabet teaching. Across all exchanges, the median from the start of capture to receipt of the verdict was 1,011 ms. From the last complete sensor block it was **7.8 ms** with a 95th percentile of **17.3 ms**. All 16,928 provisional updates finished before the next beat boundary. These times exclude feedback, persistence, settlement and any production work.

The bridge verifies signatures, delivery and replica agreement live. The retained receipts support semantic replay. They do not contain the entire signed envelopes for independent offline signature verification. Replay reconstructed every sensor word, prefix, chosen model and reward from frozen inputs. Tests cover cancellation at each beat, matching prefixes with different futures, malformed endings and duplicate events across a reopened journal. The harness has no automatic recovery for uncertain sends.

Nectere returned four source modules and two design reviews through verified handoffs. Only synthetic specifications went into those builds. The transport and tokenizer APIs required no changes. Keep the deployment boundary at private playback and scoring.

[Original plan](phase11-plan.md) · [Reproduce the experiments](phase11-run.md)
