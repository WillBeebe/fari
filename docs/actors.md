# Actors over Comlink

For durable actors, bounded supervision and remote ownership, see [Moving a live listener](migration.md). For bounded worker pools and multithreaded stateless actors, see [Threads and thread pools](threads.md). For Fari 2 host-answered roles (`when ... host`), escalation ladders, and bounded `hedge` trees, see [Fari 2 hedges](hedges.md).

Give each actor a name and a mailbox. Give a role one handler per message kind. Send to several peers, then choose which answer to wait for first.

```fari
fari 1
spawn caller
spawn worker_a as singer
spawn worker_b as singer

when singer receives <say> as note
    if note == previous
        reply <refer> "again"
    else
        reply <echo> $note
    end
end

low = send caller to worker_a <say> "low"
high = send caller to worker_b <say> "high"
await high
heard = await low
encore = send caller to worker_a <say> $heard
await encore
```

The two singers share code. Each has its own state. `caller` sends both notes before awaiting anything. `worker_b`’s answer appears first because `caller` chose to await it first. `worker_a` recognizes the repeated note from `caller`, and treats the same note from a different sender as a first delivery.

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
| `pool stage threads 2` | Set a shared limit of 1–64 concurrent handlers (1–16,384 in `fari 2`) before spawning actors. |
| `spawn worker_a as singer [threads N] [in stage]` | Create one bounded FIFO mailbox. Handlers run serially by default. `in stage` shares a pool and `threads N` allows concurrent stateless handlers. |
| `when singer receives <say> as note` | Handle an incoming verified request. The request can be `<say>` or `<teach>`. |
| `reply <echo> $note` | Answer once with `<echo>`, `<which>` or `<refer>`. The runtime cites the incoming request automatically. Empty replies are allowed. |
| `if note != previous` | Compare symbol sequences with `==` or `!=`. Both arms must reply. A handler may nest six conditions. |
| `t = send caller to worker_a <say> "low"` | Submit a request without waiting for a reply. Use printable ASCII, Fari symbols or a word available to this sender. |
| `heard = await t` | Consume the ticket once. Only its original sender may reuse the returned word. Bare `await t` discards the word and retains the receipt. |

The top level declares all actors and handlers before sending. It owns the schedule and tickets. Handlers can decide how to answer but cannot wait on another mailbox. This keeps circular conversations possible without allowing a handler to block its own mailbox. Sending to yourself, an unknown recipient or a role without a handler fails compilation. Every send needs exactly one await. A runtime error stops the program and cancels pending work. There is no automatic retry after uncertain delivery.

Within one mailbox, `previous` is the preceding verified **request from this sender**, initially empty. It advances after the handler returns successfully. A different sender cannot overwrite it. Actors can use the same role without sharing this table. By default a new process starts with empty mailboxes and empty previous-message tables. With `-mailbox DIR`, the schedule resumes from its saved tickets and replies.

Fari 1 accepts 1–256 request symbols (up to 128 printable ASCII bytes). Fari 2 and 3 accept 1–4,096 (up to 2,048 printable ASCII bytes). Using an empty reply as a request fails at runtime. Actor names, roles, parameter names, tickets and bindings start with a lowercase ASCII letter and continue with lowercase letters, digits or underscores, up to 64 characters. `observation`, `decision` and `previous` are reserved word bindings.

Fari 1 programs are bounded to 64 actors, 64 total worker threads (across named pools and unpooled actors), 32 outstanding requests per recipient and 256 nonblank instructions including the header. The mesh also caps admission at 256 total requests. [Fari 2](fari2.md#2-limits) and [Fari 3](fari3.md) allow 16,384 actors, 16,384 worker slots, 512 outstanding requests per recipient, 4,096 instructions and 65,536 tickets per mesh. The default deadline is 30 seconds per executable. Set `-timeout 5s` to change it. The deadline covers snapshot lock contention, mailbox waits and transport. The handset handshake and individual transfers retain their own 10-second maximum.

## What crosses the wire

Fari 1 opens a fresh encrypted Comlink conversation between two disposable local handsets per local ticket. Fari 2 and 3 [reuse local handset sessions](../wire/link/pool.go) while keeping the signed exchanges separate. A migrated listener uses a shared Comlink channel with a separate signed Nexum exchange per ticket. The circuit binding covers the source digest, actor names and ticket. The recipient verifies the signed Nexum request before calling the handler. The response cites that exact request. Only a verified response reaches `await`. The trace carries IDs and roots for inspection. Offline inspection of a trace alone cannot verify signatures.

For Fari 1, the Go and Rust executables each compile the schedule, handlers and decisions. Both use the same Go mailbox, Comlink, Nexum and timeline runtime. Rust invokes it through a checked C interface. The default `faric run` executes both, validates each trace independently, compares routes, tickets, symbols, kinds and reply source lines in await order, then publishes the Go trace. Fresh signing identities give different IDs and roots on every run. The optional WAV plays request and reply parts in that same order using [Fari’s score](source.md#listen-and-verify). The recording begins with the full program and individual exchanges. The sustained mix groups replies into chords of up to 16 distinct words.

Run Fari 2 and 3 actor programs with `-target go`. The default actor runtime stays inside one process per target. [Supervised actors](migration.md) can persist mailboxes and move a listener to an explicitly configured peer. Neither mode grants standing authority over external state or invokes a model. Actor programs use a separate top-level form from the two-handset stream, loop and HTTP programs.

## Sensory memory

The [three-actor score](../examples/answering_circle.fari) declares a persistent Gorilla memory and reads it without writing. Each spawn loads the newest committed event from `DIR/sensory/NAME.ftm` with `-memory DIR`. The indexed reader validates the chain and decodes the page containing that event. The actor uses the same private snapshot for the rest of that execution. Snapshots are taken sequentially. Use a stable input directory to compare targets.

Senders can send their own `$decision` or `$observation`. Handlers can reply with their own words, compare the incoming symbols to them and branch on `if confident 0.75` (inclusive). A missing or invalid timeline stops setup before any sends. The usual `persist` and `retain` declaration describes the input timeline. This program leaves its bytes untouched.

## Replay with memory

Populate a private directory with named [Gorilla timelines](gorilla.md) under `sensory/` for `caller`, `worker_a`, and `worker_b`, then run [examples/answering_circle.fari](../examples/answering_circle.fari) against it:

```sh
go -C wire build -mod=readonly -trimpath -o ../bin/faritime ./cmd/faritime
out=$(mktemp -d)
bin/faric run examples/answering_circle.fari -memory "$MEMORY" -json \
    -wav "$out/circle.wav" > "$out/circle.jsonl"
```

Each listener returns its stored decision when confidence is `0.75` or higher, or requests clarification (`<which>`) with its observation otherwise. On the second round, `caller` sends each reply back as `<teach>`; when the payload matches the listener’s expected word, it echoes the caller’s saved `$previous` word. Both targets read the same immutable snapshot and leave the `.ftm` files untouched.

See [examples/fari2/hedge_scripted.fari](../examples/fari2/hedge_scripted.fari) and [examples/fari2/hedge_host.fari](../examples/fari2/hedge_host.fari) (with [Fari 2 hedges](hedges.md)) for `fari 2` pool actors using `when ... host` (`actor.ExecuteV1WithHosts`), `ladder`, and `hedge` over `-target go`.
