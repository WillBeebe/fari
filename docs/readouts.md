# Can a speaker preserve an objection?

This diagnostic follows the grammar study. A dispute can be present in a speaker's hidden state and lost in her utterance. The new experiment asks how well a small sender-side network can transmit an **already authored** decision under an explicit shared code. It grants no authority and changes no home.

## Protocol before opening the new test

Use the 23 frozen personal transformers and their original tokenizer. Fit only on the 1,468 authored choices from rounds 1–18. The action is already an input token. The topic representation already contains the field. Never feed the numeric targets to a model at inference. Retain all actions, including the 26 training disputes. Keep the original 31 topic labels and the residual class. This is a new task with all training combinations eligible. It cannot revise a prior grammar result.

1. Recover the action from the first layer at the action token. Recover the topic from the first and second layers at the final topic token, concatenated. Omit the work and reason. Fit all normalizers on training states alone.
2. Fit a pooled ridge classifier per target on the same features as the neural networks. Use centered one-hot responses, the training prior as intercept and penalty 55 on standardized features.
3. The primary model is a pooled MLX network per target, averaged in logit space over seeds 4101, 4102 and 4103. Two GELU layers have widths 384 and 192, with 15% dropout after each layer. Fit with AdamW for 400 updates, batch size 128 sampled with replacement, learning rate 0.002 and weight decay 0.01. Cross entropy uses inverse square root class weights for actions and inverse fourth root for topics. Normalize the average training weight to one.
4. For an adaptation control, use the same architecture, samples and seeds, subtracting each home’s deviation from the global training mean before standardization. Shrink that shift by multiplying by its sample count divided by that count plus 64. No home identifier is transmitted.
5. Freeze the code and all fitted parameters before loading the test. Score only rounds **28–32**. No tuning, stopping decision or model selection uses this set. The code selects this range before transforming any data from the new archive. Rounds 33–37 stay reserved.

Send each predicted pair with a fixed nine-bit index for 11 × 32 possibilities. Decode once and score before any repair. The direct label encoding controls for channel loss. It is a different receiver contract from the original learned language. The comparison combines classifier changes with this protocol change. A label already available in structured form can be encoded directly without a neural model.

Use the original spoken forms after echo conventions as the reference, scored by the other 22 frozen listeners. Average their correctness per source. Every other method yields one reading per source. Compare paired joint accuracy differences with 10,000 speaker-cluster bootstrap draws, seed 4104. Separately show intended disputes recovered, disputes mistaken for confirmation, and confirmations mistaken for disputes. If no disputes occur, report that absence. Neither the test nor the confidence interval establishes safety for future decisions.

The diagnostic is independent of the research gates. Only aggregate counts and rates should be shared. The fitted weights and training statistics remain private.

## Results on rounds 28–32

The primary neural readout recovered both labels for **340 of 419 decisions**. It agreed with the original action exactly as often as the linear readout, 374 times. Its gain came from recovering the topic more often. The home-centered network recovered another 19 complete pairs. It is the adaptation comparison specified above, chosen before scoring.

| Method | Action | Topic | Both | Dispute recovered | Dispute read as confirm | Confirm read as dispute |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Original listener votes | 85.66% | 59.86% | 4,651/9,218 (50.46%) | 0/110 | 110/110 | 46/660 |
| Ridge | 89.26% | 68.74% | 259/419 (61.81%) | 0/5 | 5/5 | 0/30 |
| Pooled neural | 89.26% | 90.45% | 340/419 (81.15%) | 2/5 | 2/5 | 2/30 |
| Home-centered neural | 91.41% | 94.03% | 359/419 (85.68%) | 4/5 | 1/5 | 1/30 |

The 110 original votes represent **five disputes**, each heard by 22 peers. All 22 peers agreed on the wrong action in each case. The pooled network returned a third action on one dispute. Even the home-centered network turned one objection into confirmation. Preserve the author's exact signed choice for commitments. A readout cannot safely substitute for it.

| Paired comparison on both labels | Gain in percentage points | 95% speaker-cluster interval |
| --- | ---: | ---: |
| Pooled neural versus original | +30.69 | +24.88 to +36.56 |
| Pooled neural versus ridge | +19.33 | +11.63 to +27.62 |
| Home-centered versus pooled neural | +4.53 | +0.88 to +8.43 |

The neural comparison against ridge also changes class weighting and averages multiple fits. These results cannot isolate model size as the cause. Each pair of neural heads contains 378,091 learned parameters per seed, or 1,134,273 in one three-seed ensemble. These counts exclude the frozen personal transformers and normalization statistics.

## Local reproduction

Use the Python MLX environment on the enrolled Mac, with the original verified study and the offline numeric projection produced by `fari.project`. Choose a new output directory outside the checkout and the source study.

```sh
python -B -m fari.readouts --study "$STUDY" --fresh "$RUNS/fresh.npz" --out "$RUNS/readouts"
```

This script runs inference and the fixed index round trip in process. There are no live calls, signing operations or repairs. It writes normalization and ridge coefficients, MLX weight files and `freeze.json` before selecting the test rows, then writes `readouts.json` with aggregate results. The original freeze records the SHA-256 of this document up to the blank line preceding the results heading, including the final newline of the protocol. It records the local code and checkpoint hashes for reproducibility. It does not provide an external timestamp.
