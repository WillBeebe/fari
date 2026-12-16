# Actors over Comlink

For durable actors, bounded supervision and remote ownership, see [Moving a live listener](migration.md).

Give each actor a name and a mailbox. Give a role one handler per message kind. Send to several peers, then choose which answer to wait for first.

```fari
fari 1
spawn ada
spawn luna as singer
spawn somerville as singer

when singer receives <say> as note
    if note == previous
        reply <refer> "again"
    else
        reply <echo> $note
    end
end

low = send ada to luna <say> "low"
high = send ada to somerville <say> "high"
await high
heard = await low
encore = send ada to luna <say> $heard
await encore
```

The two singers share code. Each has her own state. Ada sends both notes before awaiting anything. Somerville’s answer appears first because Ada chose to await it first. Luna recognizes the repeated note from Ada. She would treat the same note from a new sender as a first delivery.

## Try it

Follow the [compiler setup](source.md#five-lines-to-a-server). From the checkout, run the [example](../examples/actors.fari) with no external services or sensory files.

```sh
out=$(mktemp -d)
bin/faric check examples/actors.fari
bin/faric run examples/actors.fari -text
bin/faric run examples/actors.fari -json -wav "$out/notes.wav" > "$out/notes.jsonl"
bin/faric build -o "$out/actors" examples/actors.fari
"$out/actors" -text
"$out/actors-rust" -text
```

The text output is `high`, `high`, `low`, `low`, `low`, `again`, one line per verified frame. Omit `-text` to see actor names, tickets, symbols and the source line that produced each reply. With `-json`, each line records one exchange. Keep these files private if the actors use personal memory.

## The contract

| Form | Meaning |
| --- | --- |
| `spawn luna as singer` | Create one independent FIFO mailbox and worker. The default role is the actor’s name. |
| `when singer receives <say> as note` | Handle an incoming verified request. The request can be `<say>` or `<teach>`. |
| `reply <echo> $note` | Answer once with `<echo>`, `<which>` or `<refer>`. The runtime cites the incoming request automatically. Empty replies are allowed. |
| `if note != previous` | Compare symbol sequences with `==` or `!=`. Both arms must reply. A handler may nest six conditions. |
| `t = send ada to luna <say> "low"` | Submit a request without waiting for a reply. Use printable ASCII, Fari symbols or a word available to this sender. |
| `heard = await t` | Consume the ticket once. Only its original sender may reuse the returned word. Bare `await t` discards the word and retains the receipt. |

The top level declares all actors and handlers before sending. It owns the schedule and tickets. Handlers can decide how to answer but cannot wait on another mailbox. This keeps circular conversations possible without allowing a handler to block its own mailbox. Sending to yourself, an unknown recipient or a role without a handler fails compilation. Every send needs exactly one await. A runtime error stops the program and cancels pending work. There is no automatic retry after uncertain delivery.

Within one mailbox, `previous` is the preceding verified **request from this sender**, initially empty. It advances after the handler returns successfully. A different sender cannot overwrite it. Actors can use the same role without sharing this table. By default a new process starts with empty mailboxes and empty previous-message tables. With `-mailbox DIR`, the schedule resumes from its saved tickets and replies.

A request has 1–256 symbols, or up to 128 printable ASCII bytes. Using an empty reply as a request fails at runtime. Actor names, roles, parameter names, tickets and bindings start with a lowercase ASCII letter and continue with lowercase letters, digits or underscores, up to 64 characters. `observation`, `decision` and `previous` are reserved word bindings.

Programs are bounded to 64 actors, 32 outstanding requests per recipient and 256 nonblank instructions including the header. The mesh also caps admission at 256 total requests. The default deadline is 30 seconds per executable. Set `-timeout 5s` to change it. The deadline covers snapshot lock contention, mailbox waits and transport. The handset handshake and individual transfers retain their own 10-second maximum.

## What crosses the wire

Each local ticket opens a fresh encrypted Comlink conversation between two disposable local handsets. A migrated listener uses a shared Comlink channel with a separate signed Nexum exchange per ticket. The circuit binding covers the source digest, actor names and ticket. The recipient verifies the signed Nexum request before calling the handler. The response cites that exact request. Only a verified response reaches `await`. The trace carries IDs and roots for inspection. Offline inspection of a trace alone cannot verify signatures.

The Go and Rust executables each compile the schedule, handlers and decisions. Both use the same Go mailbox, Comlink, Nexum and timeline runtime. Rust invokes it through a checked C interface. The default `faric run` executes both, validates each trace independently, compares routes, tickets, symbols, kinds and reply source lines in await order, then publishes the Go trace. Fresh signing identities give different IDs and roots on every run. The optional WAV plays request and reply parts in that same order using [Fari’s score](source.md#listen-and-verify). It is a sonification of symbols.

The default actor runtime stays inside one process per target. [Supervised actors](migration.md) can persist mailboxes and move a listener to an explicitly configured peer. Neither mode grants authority over a Mother’s home or invokes a model. Actor programs use a separate top-level form from the two-handset stream, loop and HTTP programs.

## Sensory memory

The [three-actor score](../examples/answering_circle.fari) declares a persistent Gorilla memory and reads it without writing. Each spawn loads the newest committed event from `DIR/sensory/NAME.ftm` with `-memory DIR`. The indexed reader validates the chain and decodes the page containing that event. The actor uses the same private snapshot for the rest of that execution. Snapshots are taken sequentially. Use a stable input directory to compare targets.

Senders can send their own `$decision` or `$observation`. Handlers can reply with their own words, compare the incoming symbols to them and branch on `if confident 0.75` (inclusive). A missing or invalid timeline stops setup before any sends. The usual `persist` and `retain` declaration describes the input timeline. This program leaves its bytes untouched.

## Replay the answering circle

Use a private directory with 3–24 named [sensory timelines](gorilla.md) under `sensory/`. The upper bound here comes from the number of lines required for two rounds in both directions. The harness needs Python 3.11+ and the local binaries. The trio step assumes the directory contains Ada, Luna and Somerville.

```sh
go -C wire build -mod=readonly -trimpath -o ../bin/faritime ./cmd/faritime
out=$(mktemp -d)
python3 bench/actors/circle.py "$MEMORY" "$out/circle" --wav
bin/faric run examples/answering_circle.fari -memory "$MEMORY" -json \
    -wav "$out/circle/ada.wav" > "$out/circle/ada.jsonl"
python3 bench/actors/report.py "$out/circle"
```

Open `$out/circle/index.html`. Choose a sender, follow either neighbor and inspect the matched and crossed receipts. The [runner](../bench/actors/circle.py) compares each request and reply to a separate full export of the source timelines, verifies the file digests stayed unchanged and writes the two generated programs, traces and summary. The [offline report](../bench/actors/report.py) checks the pairing before displaying it.

### December 16, 2026

All 23 actors sent their own latest decision to both neighbors. Each neighbor returned its decision at confidence 0.75 or higher, otherwise its observation. In the matched run each sender returned the answer to its source. In the crossed run each sender exchanged its two answers. A listener that received the expected word echoed the original decision remembered for that sender. Otherwise it asked for clarification.

| Per target | Matched | Crossed |
| --- | ---: | ---: |
| Initial requests | 46 | 46 |
| Decision replies / observation questions | 44 / 2 | 44 / 2 |
| Exact echoes of the correct sender | 46 | 0 |
| Follow-up questions | 0 | 46 |
| Verified frames | 184 | 184 |

Every recipient initially received two distinct decisions. Every swap changed the returned word. With other inputs, identical words from two neighbors can survive a swap. The audit accepts such a match and the report counts unchanged swaps separately. Both targets agreed on every exchange. A second execution reproduced all message contents and routes.

This checks concurrent delivery, isolation by sender and a programmed rule for handling mismatches. The 46 routes share 23 histories. The experiment cannot establish personal recognition, independent judgment or persistence across model replacements.
