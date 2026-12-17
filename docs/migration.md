# Moving a live listener

`caller_a` and `caller_b` send different words to `relay` on one machine. Its supervisor pauses `relay`'s mailbox, accepts another word from each sender, then moves `relay` to a second machine. A replacement process on that machine recovers a saved answer and delivers it before the next turn.

[Read the complete conversation](../examples/migrate.fari) · [Use words chosen after compilation](../examples/migrate_blind.fari) · [Actor reference](actors.md)

```fari
supervisor root restarts 1
supervisor workers under root restarts 2
spawn caller_a under root
spawn caller_b under root
spawn relay as listener under workers
```

Here is the handoff from the first example. Older calls to or from `relay` have already been awaited.

```fari
pause relay
east = send caller_a to relay <say> "dawn"
west = send caller_b to relay <say> "dusk"
aside = send caller_a to caller_b <say> "still here"
await aside
migrate relay to node_b

await west
await east
```

The local conversation continues while `relay` is paused. Its mailbox processes `east` before `west`, even though the coordinator consumes `west` first.

## What survives

* **Supervision.** Declare parents before children. A supervisor can authorize 0–16 one-for-one restarts per controller lifetime. A failed activation draws from the nearest available budget, then its ancestors. A successful turn does not replenish a budget. Healthy siblings continue. A panicking local handler restarts from durable state. A failed remote delivery can restart its worker and retry the same ticket. Application rejections, exhaustion or a failed reconnect stop the run.
* **Mailbox.** A submitted local request enters a bounded persistent FIFO. On the owning machine, consuming the head, changing the sender’s previous word and caching the reply are one file commit. A later matching attempt retrieves the cached reply. Reusing a ticket with a different payload or sender fails. This protects the committed application step. Pure handler code may execute again after a crash before commit. Keep external side effects outside handlers.
* **Migration.** Only a supervised actor at a clean turn boundary may pause. Use `resume relay` for local delivery or `migrate relay to node_b` for a one-way move. While paused, new requests queue without invoking a handler. New post-move requests go to the destination. The actor can answer there. This version allows one move per listener and one configured destination per invocation. The coordinator cannot originate new sends under a paused or departed actor’s name.
* **Replay.** The same executable and directory identify a bounded conversation. Restarting the program replays its schedule against saved tickets. A new private directory starts an independent conversation. Changes to the source digest require a new mailbox. Restart budgets reset with the controller process.

## Ownership and trust

The operator supplies an SSH alias and an absolute binary path with `-peer node_b=/path/to/worker`. The program can name the destination. It cannot supply a shell command. Use a trusted peer, a known SSH host key and the same Fari source and runtime revision at both ends. SSH authenticates the host and carries a bidirectional byte stream. Two Comlink handsets join across it and establish an encrypted call. No public service, listening TCP port or forwarded SSH agent is required.

1. Before moving state, the old owner persists a retirement record bound to the endpoint and transfer digest. Subsequent local activation is refused. Previously completed work is replayable.
2. A signed checkpoint carries the role, actor and program identity, latest sensory words and confidence if present, per-sender history, pending requests and spent ticket IDs. Raw timelines, unrelated mailboxes and signing keys stay on the origin.
3. The receiver verifies the checkpoint and commits it under its own exclusive lease. It acknowledges the transfer ID and mailbox digest. An interrupted import can repeat the same transfer. An existing destination keeps its newer state.
4. On a confirmed reconnect the controller sends a signed locator without the snapshot, queue or previous words. The outstanding ticket is then redelivered. A missing confirmed mailbox is an error. The source stays retired even when the destination is unavailable.
5. Each remote request and reply uses a two-turn Nexum decision graph bound to the transfer, both actor names and ticket. A fresh Comlink session uses fresh decision keys. A redelivered reply can have a different signature and the same committed application outcome.

This is cooperative ownership transfer between two trusted machines. A partition can stall the conversation. There is no automatic failback, consensus protocol, arbitrary process-memory transfer or defense against an administrator rolling files back. The controller schedules an isolated worker over stdio and joins it at exit. Its mailbox remains on disk. It can resume on a later invocation.

Keep both directories private. Each mailbox uses a separate exclusive lock, checksum-linked snapshots, file sync, atomic replacement and directory sync. The store checks file ownership and permissions. Data at rest is **plaintext**. The event file contains metadata and hashes. Receipts, mailboxes and WAVs reveal the symbols. Neither the test nor the actor runtime grants access to a permanent signing identity outside the run.

## Local rehearsal

Build [faric](source.md#five-lines-to-a-server) first. Run these commands from the checkout. The loopback destination starts another native process and uses the same split Comlink protocol.

```sh
out=$(mktemp -d)
sed 's/migrate relay to node_b/migrate relay to local/' examples/migrate.fari > "$out/local.fari"
bin/faric run "$out/local.fari" -mailbox "$out/state" -peer local=loopback \
  -interrupt-after east -events "$out/events" -text
bin/faric run "$out/local.fari" -mailbox "$out/state" -peer local=loopback \
  -events "$out/replay" -text
```

Default dual execution uses separate `go` and `rust` mailbox subdirectories and adds `.go` and `.rust` to the event path. It compares the verified traces before rendering one transcript. Both runs perform their own durable work. A comparison failure does not undo commits. A single native executable uses the exact directory and event path supplied. Choose fresh event and audio paths each time.

`-interrupt-after east` is an optional controlled exit. The worker commits that ticket, reports only the commit metadata, then exits before sending its signed answer. The supervisor starts a new process, which must recover the cached answer. Omit the option for ordinary operation and replay.

## Two-machine run

Build the controller locally and cross-compile the worker for your authorized SSH peer (for example `node_b`, Linux x86-64). Use a fresh private remote directory for each build, and keep the path stable for subsequent replay.

```sh
set -eu
umask 077
out=$(mktemp -d)
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
bin/faric build -o "$out/migrate" examples/migrate_blind.fari
bin/faric go -o "$out/worker.go" examples/migrate_blind.fari
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go -C wire build -mod=readonly \
  -trimpath -buildvcs=false -o "$out/worker" "$out/worker.go"

remote=$(ssh -o BatchMode=yes -o StrictHostKeyChecking=yes node_b \
  'umask 077; mkdir -p "$HOME/.local/share/fari"; mktemp -d "$HOME/.local/share/fari/relay-XXXXXXXX"')
digest=$(shasum -a 256 "$out/worker" | awk '{print $1}')
ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes node_b \
  "set -eu; umask 077; cd '$remote'; set -C; cat > worker; echo '$digest  worker' | sha256sum -c -; chmod 700 worker" < "$out/worker"

"$out/migrate" -mailbox "$out/mailboxes" -memory "$MEMORY" \
  -peer "node_b=$remote/worker" -interrupt-after east -events "$out/first" -text
"$out/migrate" -mailbox "$out/mailboxes" -memory "$out/absent" \
  -peer "node_b=$remote/worker" -events "$out/replay" -text
```

The first run populates per-sender history, pauses `relay`, migrates its mailbox to `node_b` (stored under `worker.mailboxes/LIFE/relay.fmb`), interrupts after committing `east`, and restarts the remote worker to recover the cached reply. The second run replays against the saved mailboxes with an absent input directory and leaves the final mailbox digest unchanged. If the destination is missing, preserve the source retirement record and recover the matching destination from its authoritative storage. Creating a new directory starts a different actor.

## Sample fresh-word trace

In a verified fresh-word run (rows follow the logical conversation; transcripts and audio follow await order), both Go and Rust controllers recorded:

| Sender | Before migration | Queued during pause | Answer from `node_b` | Answer to “again” |
| --- | --- | --- | --- | --- |
| `caller_a` | moss | velvet | moss | velvet |
| `caller_b` | dusk | willow | dusk | willow |

`relay` answered `self_check` (`"home"`) with its own earlier decision (`"ember"`). The replacement worker returned the cached answer from the same mailbox digest after the controlled interruption, and replaying all eight exchanges left that digest unchanged.
