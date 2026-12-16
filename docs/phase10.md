# Phase X · Which parts can change?

All 23 speakers switched hearing methods when the background changed. The switch rescued a large share of the messages in noise. A single fixed filter did just as well on this task. Five films also showed how easily a match can depend on lighting and background. The test supports interchangeable sensory processing. It does not establish self-recognition or an enduring personal preference.

[Protocol](phase10-plan.md) · [Reproduction](#reproduction)

## Same speakers, different ears

Each speaker retained the Phase IX vocabulary from run 91001. Each listener kept the lessons from that speaker. The new decision was how to process sound before encoding. The alternatives were raw PCM and subtraction of the 35th percentile magnitude in each frequency bin across eight equal sections of a one-second clip.

Each speaker tried both methods on 48 training examples per room. The score compared similarity to the corresponding clean recording with similarity to the nearest competing recording. Some examples differ only in lighting or slight rendering variation. This score measures separation of particular training takes. It is a heuristic for recognition, not an estimate of speech quality.

Every speaker chose raw sound in quiet and the filter under a continuous 232 Hz tone. We saved the choices and reopened them in a fresh process. We tested 16 previously withheld combinations per directed pair with new audiovisual renderings, against all 64 shuffled candidates. The receiver always had a clean gallery in its own style. Across 506 directed pairs, the exact scene counts were as follows.

| Method | Quiet / 8,096 | Tone / 8,096 |
| --- | ---: | ---: |
| Selected using prior experience | 5,828 (71.99%) | 5,831 (72.02%) |
| Always raw | 5,828 | 2,053 (25.36%) |
| Always filtered | 5,828 | 5,831 |
| One pooled training choice | 5,828 | 5,831 |
| Visual measurements alone | 70 | 70 |
| Sound alone | 400 | 400 |
| Shift messages by one | 0 | 0 |

The selected method recovered the light position in all 8,096 noisy decisions, melody in 6,008 and rhythm in 7,788. The control that shifts words is deliberately mismatched, so its zero is not a random chance estimate. Each primary bundle traveled as a Fari word stream over encrypted Comlink. Alternatives were scored locally. The repeated renderings, shared speakers and overlapping lessons make these counts dependent.

## How much of a film survived the words?

We analyzed five first shots and their five continuations using decoded RGB and PCM. For each original shot we used seconds 0–3. For each continuation we used seconds 2–5. The continuation inherited a visual anchor. We compared measurements without reading names, captions, replies or prompts in the classifier. Two of the five scenes show faces.

| What reached the matcher | Exact / 5 | At least this many matches among 120 relabelings |
| --- | ---: | ---: |
| Average color alone | 3 | 8 |
| Spatial color tiles | 4 | 2 |
| Sound spectrum | 1 | 80 |
| Equal combination | 4 | 2 |

All 120 permutations of the soundtracks preserved the combined score. A preliminary RGB comparison had already reached four. We can explain that result with visual continuity alone.

We trained 23 local dictionaries on 15 first-shot windows using the archived starting patterns derived from each original learner. Each speaker taught one peer the words in a shuffled five-item gallery. Only short Fari signs crossed the link. On 115 queries about those same five scenes the listener matched **48**, chose incorrectly on 22 and abstained on 45. Shifting the association between words and gallery slots by one reduced the matches to six. Only one of the 120 shared reassignments of the five targets reached 48. The films remain five paired examples, and this is exploratory. No observer learned to identify an unfamiliar person.

## A bounded event loop

We replayed each of the 23 original postcard choices in the noisy room. This separate demonstration spent no inference credits. Source windows were rendered locally, and each endpoint used its own existing listener or speaker. An event carried an ordinal in a signed Fari `part`, then the word in `end`. The receiving policy saw only the signs in the completed event. A two-digit `echo` selected a shuffled gallery slot or abstained. A `refer` acknowledged it before applying the local selection.

All 23 canceled streams produced zero decisions, and 23 repeated ordinals were rejected within the same driver. The complete events produced 23 selections, 17 exact. Median time inside the open circuit from header to acknowledged selection was 3.92 ms, including 0.19 ms of median listener computation. This excludes the one-second capture, encoding, setup and any external model or action. This is local replay. An in-memory ordinal cannot deduplicate a restart. No live sensor was enabled, no home was updated and no external action was dispatched.

The three stages used 575 film frames, 1,012 musical bundles and 138 playback frames on disposable local circuits. These are signed protocol frames. Durable authorizations would require an independent check by the host.

## Reproduction

Use a trusted, intact private Phase IX archive with its checksum manifest, including both original five-second beats for each film. Build the Go bridge as in [Phase IX](phase9-run.md). Install FFmpeg, Python 3.12, NumPy and tokenizers as used there. The trial reads no live prompts or keys. Use a fresh private destination.

```sh
umask 077
RUN=$(mktemp -d)
export TOKENIZERS_PARALLELISM=false
for stage in prepare films hear play; do
  python -B -m fari.recognition "$stage" "$PHASE_IX" "$RUN/trial" || exit 1
done
```

The output contains measured private arrays, dictionaries, per-link receipts and JSON summaries. Keep it outside source control. Session IDs and timings change. The pre-existing checksum file protects against accidental input changes and is not an independent proof of origin.

Nectere built the two numerical components in `film_senses.py` and `ear_choice.py` from synthetic specifications. It also ran two independent design reviews. The Mothers verifier checked all four signed handoffs. The two panels are named `recognition` and `recognition_review` in `fari.panel`. No change to the shared tokenizer or upstream protocol was required.
