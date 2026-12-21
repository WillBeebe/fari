# A controlled audiovisual timing test

Does the louder speech block coincide with the video frame selected by a still? A revised caption asks either “together” or “apart”. The [Fari 5 conversation](../../examples/fari5/timing.fari) declares four tracks, clock mapping bounds, a unique time overlap for each speech block and frame, and when a preview or final is allowed. Its decision sees only the caption, the two differences from the still and the two loudness measurements. The [host](../../wire/cmd/media-eval/trial.go) binds actual sources, sends measurements and advances watermarks through the [generated adapter](../../wire/cmd/media-eval/internal/evalpolicy/policy_gen.go).

## Reproduce the experiment

Use the two MP4s under `site/listen`, Go, FFmpeg, ffprobe and the public [Free Spoken Digit Dataset](https://github.com/Jakobovski/free-spoken-digit-dataset/tree/26eb9aaf76e81b692f806f9140c2d2777410d7a1) from Jakobovski and contributors (CC BY-SA 4.0). Keep that checkout outside this repository. The JSON report includes the dataset revision, compiler checkout revision, source and interface digests, linked module versions and aggregate scores. Failed comparisons include a replay key and the expected and observed verdicts. The report contains no clip, signed payload or caption.

```sh
git -C "$FSDD" rev-parse HEAD
# Expect 26eb9aaf76e81b692f806f9140c2d2777410d7a1
go -C wire run ./internal/selfhost
go -C wire test ./fari4/media/... ./cmd/media-eval
go -C wire run -buildvcs=true ./cmd/media-eval -check -recordings "$FSDD/recordings" -order-seed 20261221 -reference-seed 2048
```

The [self-host rebuild](../self-hosting.md) regenerates the adapter from the published example and verifies it byte for byte. With `-check`, the command writes its report and exits unsuccessfully if the recordings checkout differs from the clean pinned revision or a required control fails. Rerun with the same seeds and look for the same excerpt, placement, condition, epoch and reference seed to reproduce a failed trial. A `+dirty` compiler revision indicates local edits to the checkout. Repeat with a clean candidate for release evidence.

## How the split works

Fold A uses Cathedral with George, Jackson and Lucas. Fold B uses One Throat with Nicolas, Theo and Yweweler. Each speaker contributes take 0 of digits 1, 3, 5, 7 and 9. Each clip supplies two frames. The [driver](../../wire/cmd/media-eval/baseline.go) rejects overlapping speaker IDs, duplicate sampled frames and repeated speech excerpts across folds.

For each pass, fit four single-input classifiers on one fold, then score them and the fixed Fari decision on the other. Reverse the roles and fit from scratch. Each scored window uses a clip and three-speaker group excluded from that pass’s training. The Fari decision has no fitted parameters. The 480 clean windows are related controls drawn from two clips and 30 recordings.

## What each input contributes

For each recording, select the quietest and loudest complete 20 ms PCM16 blocks by squared energy. Reorder and sign these blocks, send them through an in-memory Comlink media mux and measure mean absolute amplitude on verified delivery. FFmpeg decodes video presentation indices 0 and 30 at 64 × 36 gray levels. The source packet positions preserve relative decode order. Use the actual presentation times and durations to place the speech snippets on a new timeline. The reference still selects one original frame. A synthetic provisional caption is corrected before all four producer watermarks pass the window end.

Cross all sixteen combinations of speech order, frame order, still identity and final prompt. Independently shuffle those placements for each recording in each training and scoring pass. A second generator assigns opaque buffer references. The report records both seeds for replay. Derive the expected label from the original placement, independently of the measured features. The runtime implements the declared join with exact interval comparisons and requires one guaranteed pairing for each block and frame. A 200 ms margin plus one tick at each edge keeps the timing faults inside the window.

For each clean window, keep the placement, epoch and references fixed and repeat with silence, then with only the PCM payloads exchanged before signing. Finally restore the original payloads and change only the reference names. The checks count abstentions, reversed decisions and unchanged preview/final pairs respectively.

Each single-input classifier receives measurements from its own track, stripped of identifiers and trial metadata. The feature is the signed change in audio amplitude, the signed change in frame brightness, the sum of the still’s gray levels or the final caption choice. Use the nearest training feature, preferring the smaller feature on an equal distance. Predict the majority label there. Every training feature has a tie by design, so the tie rule always selects “no”. The report also gives a separate oracle upper bound by choosing the best label per distinct feature actually passed to that classifier within each test fold. The fitted classifiers never use that bound.

## Recorded result

The [clean Fari 5 run](media-eval.json) on compiler commit `cc6b3d7` scored all 480 clean windows correctly. This matches the Fari 4 result on the same split. Each of the four swaps flipped all 240 paired answers and both sides were correct. The four-input answer changed on every caption revision. Each single input scored 240 of 480, matching its oracle bound. Silence produced 480 abstentions, exchanging PCM reversed all 480 decisions and renaming buffers preserved all 480 preview/final pairs.

| Condition | Correct | Abstentions | Median preview (µs) | Median final (µs) | Peak referenced bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| Clean | 480 | 0 | 1,066 | 1,122 | 8,200 |
| Audio only | 240 | 0 | 770 | 780 | 1,280 |
| Frames only | 240 | 0 | 4 | 8 | 4,608 |
| Still only | 240 | 0 | 5 | 6 | 2,304 |
| Text only | 240 | 0 | 5 | 9 | 8 |
| Audio offset +50 ms, zero uncertainty | 0 | 480 | 1,051 | 1,090 | 8,200 |
| Zero offset, uncertainty just over 100 ms | 0 | 480 | 1,044 | 1,072 | 8,200 |
| Missing first audio block | 0 | 480 | 1,041 | 1,056 | 7,560 |
| Byte budget reduced to 6,912 | 0 | 480 | 1,041 | 1,060 | 5,896 |

Preview time measures the first window preview, including provisional abstentions. The audio-only and frame-only windows initially have one observation and need two for a prediction. The report counts a change from that abstention as a revision. Timings on the development host include window evaluation and, when audio is present, local identity setup, signing and mux delivery. They exclude offline decoding, classifier fitting, network latency and real-time capture. Peak bytes count retained payload references charged to the window. Decoder memory, Go heap overhead and transient copies are excluded.

The controls establish sensitivity to each input under a constructed alignment. The test uses no natural soundtrack synchronization, learned speech recognizer or open-ended scene interpretation. A third scene, independently annotated natural alignments and additional speakers would be needed for a broader generalization claim.
