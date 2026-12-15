# Phase III · Can a newcomer learn a local abbreviation?

This simulation holds the authors, three-symbol model outputs and 23 individual listener networks fixed. It asks whether a newcomer can learn to **produce** shorter messages that other residents understand. No new foundation model, live home or signing key is involved.

## Design fixed before scoring

Each original utterance has three symbols from a 16-symbol alphabet. The experiment gives each group the same compression rule. Replace the first two symbols with one abbreviation and copy the last symbol exactly. Rank pairs by use, breaking ties by numeric order. The first 15 ranks get IDs 0–14. In first position, ID 15 is an explicit abstention. The budget and ranking rule are imposed. Which pairs win a place, how speakers differ, and whether a newcomer learns a useful convention are measured outcomes. A dictionary is local to a participant. There is no assigned community cipher.

A seeded seating order rotates each of the 23 anonymous participants through the newcomer role. The next 11 seats form the destination circle. The 11 remaining seats form a comparison circle. Rotations reset the new dictionaries. Every participant serves as newcomer once, teacher five times and test partner six times. The original supervised listeners predate this experiment. A new partner here means a resident who did not teach this abbreviation to this newcomer.

1. **Conventions, rounds 1–18.** Each resident presents each of her original training codes once in archive order, rotating addressees within her circle. She tries her current abbreviation. A missing or conflicting expansion gets the full form during learning. The receiving model must recover the intended action and topic together. When it succeeds, every witness in the circle counts the original symbol pair once. Both participants add one more count for direct experience, and another if the short form already expanded exactly. Recompute rankings from these evolving counts. A failed full reading contributes nothing. The newcomer sits out. The successful short exchanges and total successful receptions are reported against all contacts over all rotations.
2. **Teaching, rounds 19–24.** Five residents offer paired examples of a full expression and their own abbreviation, using their archived spoken codes. They skip unknown prefixes. Each archived decision is used once per eligible rotation, never once per listener copy. The student chooses the most demonstrated abbreviation for each prefix, preferring the lowest ID on a tie. Prefixes absent from demonstrations keep their untreated rank. No action or topic labels enter this update.
3. **Production, rounds 25–27.** Save and reload the conventions before evaluation. Each newcomer compresses only her own later spoken forms. The six residents who did not teach her each expand the abbreviation with their own final dictionary and pass the reconstructed three symbols to their own frozen listener. The original truth is used only for scoring. No full-form retries, feedback or test-time updates are allowed. An unknown abbreviation counts as wrong.

## Comparisons

The primary unit is a joint action-and-topic match for a decision and listener. Each of 262 later decisions receives six readings. These 1,572 readings share speakers and underlying decisions. They are dependent. The headline gate uses the pooled fraction of correct readings, not a vote across listeners. It passes only when the taught arm improves by at least five percentage points over **both** matched arms.

| Arm | What changes |
| --- | --- |
| Untreated | The newcomer starts with a shared ranking by prefix frequency across all early original messages. Residents still use their local dictionaries. |
| Taught | The newcomer updates her ranking from paired examples. |
| Shuffled | The same update permutes the abbreviation IDs within each teacher, preserving teacher frequency, example membership and suffix. |
| Ordinary | The partner receives the original, unrestricted three-symbol form. |
| Best drop | A separate shared two-symbol strategy removes one position. On early data it selects the removal with highest training joint accuracy among three candidates. It predicts the most common joint label for each retained pair, falling back to the overall mode. Ties prefer the lowest index. |

The last two arms describe alternative protocols. Passing the gate alone does not establish an advantage over either one. A shared dictionary may be more efficient than developing local conventions. Gains can also reflect memorizing a small table.

The report identifies decisions with a previously undemonstrated three-symbol form, undemonstrated joint meaning, both, or an undemonstrated prefix. Novelty is relative to that learner’s actual examples. A new prefix necessarily falls back to the shared map, so it cannot benefit from this rule. The matched gains and denominators for these overlapping subsets are separate from the headline gate. An empty subset has a null rate.

Dialect divergence compares the ID assigned to each prefix present in both participants’ dictionaries. Count disagreements among all such shared entries across all unordered resident pairs and rotations. Report within-circle and between-circle disagreement separately. Similar rates would give little support to community-specific conventions. Different source frequencies and the imposed ranking rule can also cause differences.

## Private reproduction

After the grammar gate passes, use an existing frozen study and a fresh private output directory outside the study and Git. This command neither changes the source study nor starts any calls.

```sh
umask 077
python -m fari.dialects --study "$STUDY" --out "$DIALECT_OUT"
```

The loader reuses Phase I verification. The directory must stay private. It holds `conventions.npz` for the frozen dictionaries and demonstrations, `test.npz` for later productions and scores, and `dialects.json` for sample counts, artifact digests, role-level measurements and the boolean `passed`. The console omits the individual profiles. Array outputs retain ordinal roles and label indices. No names or prose are needed.

For optional transport replay, iterate `fari.dialects.replay(out)`. It yields dictionaries with `stage`, `learner`, `event`, `sender`, `receiver`, `kind` and `tokens`. Event indices are local to the teaching or test partition. Each `teach` frame pairs three original symbols with two abbreviated symbols. Each later `say` frame contains only the two symbols produced by the taught student. Keep identifiers local. Replay checks delivery of the learned outputs separately from the simulation.

The test suite uses synthetic fixtures only.

```sh
python -m unittest discover -s tests -p test_dialects.py
```
