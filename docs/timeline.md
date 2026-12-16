# Continuous sensory memory

[Named Gorilla memory](gorilla.md) adds persisted indexes, configurable recall and bounded loops. This guide describes the original unnamed memory and compatible timeline store.

A Fari listener can keep a verified lesson after her process exits. The [example](../examples/remember.fari) starts with a sound and a proposed interpretation. On first hearing, the listener asks a question and remembers the clarification. On the next run the sender repeats the proposal. A new observation can still elicit a question.

## Try two processes

From the checkout root, use the [normal build prerequisites](source.md) and a new private directory.

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
go -C wire build -mod=readonly -trimpath -o ../bin/faritime ./cmd/faritime
out=$(mktemp -d)
bin/faric build -o "$out/remember" examples/remember.fari
"$out/remember" -memory "$out" -seat demo -wav "$out/question.wav"
"$out/remember-rust" -memory "$out" -seat demo -wav "$out/reprise.wav"
bin/faritime inspect -memory "$out" -seat demo
bin/faric run examples/remember.fari -memory "$out" -seat demo
```

The Go process emits four frames. Rust emits three after reading the same single event. The last invocation compares both targets. Try a different seat or pass `-input '<04><11>'` to hear a question again.

```fari
if recalled $sound $proposal 0.75
    reprise = a <say> $proposal @proposal
else
    question = b <which> @sound
    lesson = a <clarify> $proposal @question
    expect lesson == proposal
    remember $sound $lesson 0.90
end
```

* Each operand must be a complete verified receipt. Words contain 1–15 four-bit symbols. A leading sentinel preserves word length and leading zeroes. The last argument is a decimal from 0 to 1.
* Recall searches the newest 4,096 committed events. The most recent decision for this observation wins, even if it contradicts an older, more confident decision. Both the proposed decision and the inclusive confidence threshold must match.
* A program cannot see its own pending writes. The dual runner checks the previous head, ordered writes, transcript, routes and any requested audio digest before committing once. Standalone binaries commit separately. `-plan` previews the writes on stderr. Failed conversations never publish their pending lessons. Output files, console output and startup of an HTTP listener are separate from the disk commit.
* The two targets share the Go runtime store. The [independent Rust codec](../wire/timeline/codec.rs) and [Go codec](../wire/timeline/codec.go) allow direct compatibility and throughput comparisons.

## What the 23 listeners retained

The Mac restored 92 Phase XI exchanges per listener, then ran 44 additional paced waves through local Comlink. Each exchange presented eight generated audiovisual beats. Pairs shared a score with matching and mismatching visual briefs. No microphone, cloud model or home authority was involved.

| Initial routing statistics | Brief and all eight notes | Correct accept or reject |
| --- | ---: | ---: |
| Own history | 841 / 1,012 | 937 / 1,012 |
| Fresh start | 673 / 1,012 | 857 / 1,012 |
| Other listeners, mean of 22 rotations | 540.8 / 1,012 | 779.4 / 1,012 |

The [aggregate report](../bench/timeline/results/listeners.json) includes each rotation. Each replay kept the recipient's perception models, tie order and exact received packets. Each condition continued to choose routes and learn from the outcomes of its own choices. Replaying the original histories had to reproduce every recorded choice, visual reading, score and verdict. A second streaming run from the same stimuli reproduced all 1,012 sets of symbols, decisions and feedback across a process restart. Capture times and fresh receipt IDs vary.

All 23 did better on exact matches with their own history than with a reset and than with the mean of their 22 exchanged histories. In 189 exchanges only the original history got an exact match. In 21 only the fresh start did. Route choices differed in 268. This is a paired, exploratory control with deliberately distinct sensor conditions. It supports listener-specific calibration. It cannot establish personality, or attribute the improvement to compression.

The 25,024 events occupied 479,020 bytes in the original run. Of those, 371,380 were payload and 107,640 were the framing cost of 23 initial blocks plus 1,012 eight-beat commits. This count excludes source journals, calibration data and models. The [Elora measurements](../bench/timeline/README.md) benchmark the initial 16,928 beats separately.

### Continue a private run

Use the [Phase XI prerequisites and archives](phase11-run.md). Set `IX` to the Phase IX calibration archive, `XI` to the directory with the Phase XI manifest, handoff, main and revised journals, and `PRIVATE` to the separate memory experiment directory. Keep all three outside the checkout.

```sh
umask 077
go -C wire build -mod=readonly -o wire .
TOKENIZERS_PARALLELISM=false OPENBLAS_NUM_THREADS=1 \
uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 \
  python -B -m fari.timeline --archive "$IX" --history "$XI" \
  --bridge "$PWD/wire/wire" --faritime "$PWD/bin/faritime" \
  --out "$PRIVATE" --waves 44
```

`--waves` sets a total. Rerunning at 44 checks and reports the completed experiment. Use 46 to add one pair. No background listener remains after exit. To repeat the same design independently, choose an empty private output directory. Use separate directories for different applications and event schemas. Keep any backups of the journal, reports and timelines private.

The [driver](../fari/timeline.py) checks both archive checksums and receipt semantics. It commits complete, ordered waves to SQLite, then advances each private projection. After an interruption the next invocation checks every existing prefix against the journals and supplies missing whole batches. A damaged or divergent block stops recovery. Preserve that file for diagnosis and rebuild the derived projection in a clean directory from the same archives and a consistent copy of the live journal. Grouping may change block digests. Compare decoded event bytes.

The 13-symbol observation is the received sensor word. Eleven decision symbols encode phase, interference condition, model, beat, current visual reading, note, action, truth, visual success, note hits and verdict success. The last five are zero before beat eight. Each listener's clock concatenates measured nanoseconds since each call started, excluding gaps between calls. This time base differs from the Unix nanoseconds of source-program lessons.

Confidence here estimates the selected route's past reliability. It equals `(1 + prior total reward) / (2 + prior selections)` for the condition and route. A reward averages visual success, the fraction of correct notes and verdict success. The historical replay reconstructs those statistics from terminal feedback, verifies each route and confidence, resets the fusion arm at the hearing revision, and keeps the original transfer phase frozen. This field is computed before the answer arrives. The example program instead supplies its own literal confidence.

## Persistence contract

`faritime inspect` reports the checked head. `export` streams canonical binary rows. Check its exit status before trusting output. `sync` expects a complete canonical replay on stdin and verifies the existing prefix byte for byte. `append -head DIGEST` accepts one block against a known head. Use an empty initial digest. Each command takes `-memory DIR -seat NAME`. Names match `[a-z][a-z0-9_-]{0,63}`.

For a continuous producer use `faritime stream -head DIGEST -batch 8 -memory DIR -seat NAME`. Supply exactly eight raw rows per batch. Read one JSON line for the opening head and one after each durable write. Close stdin on a batch boundary. If an acknowledgement is lost, inspect the head or reconcile from the journal before retrying. An active stream holds the exclusive seat lock until EOF. Other readers and writers of that seat wait. Different seats can proceed independently.

A stream verifies the history once, then uses bounded batches. The experiment checks the complete exported bytes against the rolling digest at close. Startup and audit cost grow with history. The Python evaluation also loads the source journals for replay and controls. The source-program recall window bounds only the number of available recent events.

Each file has private permissions and an ordered chain of SHA-256 digests binding each block to its seat and predecessor. Incomplete frames, noncanonical encodings, stale heads and reversed time are rejected. The chain detects damage. It supplies neither encryption at rest nor independent signatures. A trusted external head or journal is needed to detect a valid suffix being removed or a whole chain being replaced. The private source journals remain the recovery authority. No raw memories belong in Git.
