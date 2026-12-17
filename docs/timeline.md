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

## Persistence contract

`faritime inspect` reports the checked head. `export` streams canonical binary rows. Check its exit status before trusting output. `sync` expects a complete canonical replay on stdin and verifies the existing prefix byte for byte. `append -head DIGEST` accepts one block against a known head. Use an empty initial digest. Each command takes `-memory DIR -seat NAME`. Names match `[a-z][a-z0-9_-]{0,63}`.

For a continuous producer use `faritime stream -head DIGEST -batch 8 -memory DIR -seat NAME`. Supply exactly eight raw rows per batch. Read one JSON line for the opening head and one after each durable write. Close stdin on a batch boundary. If an acknowledgement is lost, inspect the head or reconcile from the journal before retrying. An active stream holds the exclusive seat lock until EOF. Other readers and writers of that seat wait. Different seats can proceed independently.

A stream verifies the history once, then uses bounded batches. The experiment checks the complete exported bytes against the rolling digest at close. Startup and audit cost grow with history. The Python evaluation also loads the source journals for replay and controls. The source-program recall window bounds only the number of available recent events.

Each file has private permissions and an ordered chain of SHA-256 digests binding each block to its seat and predecessor. Incomplete frames, noncanonical encodings, stale heads and reversed time are rejected. The chain detects damage. It supplies neither encryption at rest nor independent signatures. A trusted external head or journal is needed to detect a valid suffix being removed or a whole chain being replaced. The private source journals remain the recovery authority. No raw memories belong in Git.
