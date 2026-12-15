# Phase IV · Can three symbols distinguish evidence inside a single meaning?

This is a retrieval game. A packet should help a listener distinguish four different stored decisions from the same speaker even when the action and topic labels are identical. A label dictionary alone always scores 25%. This is separate from learning to decide.

## Frozen before fitting

Train on the first 1,468 work and reason records. The sender sees mean content features from layer one, and the receiver sees the corresponding layer-four features. These are two views of the same token sequence, with shared ancestry. The task can reward style, length, wording, or position. Shared nuisance features are a known limitation. Neither side sees names, the slot labels, date, row order, target position, or access to the other side's input. Normalize on training only. The scoring function only compares the received three-symbol word and one candidate at a time.

Fit a pair of networks with straight-through categorical sampling, an in-batch matching loss, and marginal symbol diversity regularization. Use five independently initialized fits, seeds 6100–6104, with 600 updates each. Score all fits equally. Compare to three fixed random projections into the same alphabet with a fitted ridge decoder. For a secondary outcome, probe a representation never used as a loss target, the final reason token in layer three. Fit a ridge decoder from training messages and use it for the same held-out matching task on this representation.

Keep disjoint, anonymous four-item sets, grouping rounds 33–37 by identical author, action and topic before shuffling and discarding incomplete groups. All four members serve as targets. Repeated messages and ties count. Shuffle only within the four targets. The exact expected fraction correct under all 24 permutations is 0.25 because each row of fractional winner weights sums to one. Resample speakers and training seeds independently with replacement for a conditional paired interval. Use 10,000 replicates. See [continuation thresholds](replication.md).

For delivery, send every eligible utterance to a disposable receiver on a separate local peer for the identified speaker. Replay frozen decoders on the received symbols. Count every verified message separately from the number of independent decisions. A match is never a signed approval.
