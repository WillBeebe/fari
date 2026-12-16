# Fari v0 over Comlink

One Python context opens one encrypted call between two disposable local Comlink handsets. Each side keeps a separate Nexum decision graph. A successful send means the receiver verified the frame and both graphs reached the same root. The receiver still decides what the tokens mean.

## Try a clarification

From the checkout root on macOS or Linux with Go 1.26+ and Python 3.10+, build the bridge and run the following example. Add `GOPROXY=off` to the Go command to require cached dependencies.

```sh
(cd wire && go build -mod=readonly -o wire .)
python3 - <<'PY'
from hashlib import sha256
from fari.transport import circuit

bundle = sha256(b"disposable example vocabulary").hexdigest()
with circuit(bundle, "seat-1", "seat-2") as ch:
    first = ch.send("a", "say", [11, 15, 8])
    question = ch.send("b", "which", [], reply_to=first)
    answer = ch.send("a", "clarify", [11, 15, 8, 4], reply_to=question)
    print(ch.read(answer).tokens, ch.count, ch.root)
PY
```

Supply a digest covering the exact shared vocabulary, decoding rules and any models your application depends on. The example uses arbitrary numbers to exercise delivery. The bridge can run without a model. For a separate Python installation pass `bridge="/absolute/path/to/wire"` to `circuit`.

## Stream a longer utterance

```python
with circuit(bundle, "seat-1", "seat-2") as ch:
    first = ch.send("a", "part", [1, 2])
    other = ch.send("b", "part", [9])
    more = ch.send("a", "part", [3], reply_to=first)
    ch.send("b", "cancel", [], reply_to=other)
    final = ch.send("a", "end", [4], reply_to=more)
    assert ch.read(final).tokens == (1, 2, 3, 4)
```

Call `send` serially. It returns the signed node ID. While the circuit is open, `read(id)` returns an immutable frame with `id`, `sender`, `kind`, `tokens`, `reply_to`, `seq` and `root`. Tokens are unsigned 16-bit integers. Each frame carries up to 256. Every supplied reference must name an earlier signed node in this session.

| Frame | Rule |
| --- | --- |
| `say` | One complete, nonempty utterance. |
| `part` | Start a provisional stream or append to it. Each part is nonempty. One stream per speaker, up to 4,096 tokens including the final chunk. |
| `end` | Cite your most recent open part. An optional final chunk completes the stream. Reading this ID returns the assembled tokens. |
| `cancel` | Cite your most recent open part with an empty payload. The receiver abandons assembly. |
| `which` | Cite a peer utterance to request clarification. Optionally include a hint. |
| `clarify` | Cite an unanswered peer `which` with a nonempty clarification. Only one answer per question. |
| `refer`, `echo` | Cite an earlier frame. A token payload is optional. An echo can express a proposed reading. |
| `teach` | Send a nonempty example. Installing vocabulary or training a model is an explicit application decision. |

Only a continuation, end or cancellation may refer to a part. Each continuation must reference its sender’s most recent open part. A cancellation cannot be cited. A peer cannot ask `which` of another `which`. Parts remain readable as provisional frames for the rest of the session, including after cancellation. Applications should consume the assembled `end` for a complete utterance. Closing drops pending streams and the channel's in-memory frame cache. Any copies the caller retained remain the caller’s responsibility.

## Verification and limits

* Python hashes the ordered seat labels and bundle digest under `fari/pair/v0`. The ledger binds that digest to the fresh call ID, `fari/stream/v0` and the independently pinned public keys of the two temporary decision authors. Handset keys and decision keys are separate.
* Each endpoint checks the frame grammar against its own prior state. The [signed decision](../wire/link/decision.go) binds the sequence number and frame including the sender, kind, tokens, optional reply ID and a fresh 16-byte salt. Edges cite the author's predecessor, the previous turn and any explicit reply target, omitting duplicates.
* Comlink encrypts a `say` packet containing the frame, sequence and signature. The receiver reconstructs the decision from its local graph and pins, checks the canonical envelope and merges the signed node. The harness compares IDs and roots directly. The graph limit is 65,536 nodes per circuit.
* A local grammar rejection raises `ValueError` before signing. An uncertain send ends the circuit. No retry, reconnect or durable recovery occurs. The bridge sets separate 10-second timeouts for connection setup and delivery. Python bounds the receipt wait at 25 seconds.
* The Go command uses the Comlink experimental module namespace so it can import the pinned internal handset API. A stable distribution would need a public handset API or an adapter maintained by Comlink. The current bridge creates local-only Unix sockets under a temporary private directory. Both handsets share one process. The driver sees plaintext, both roles share an operator, and the seat labels do not authenticate real homes.
* A receipt authenticates the bytes and causal history. No frame grants authority, enacts an agreement, writes a journal, proves semantic agreement or demonstrates that a particular model generated the message.

Run the checks from the checkout root.

```sh
(cd wire && go test -race ./... && go vet ./...)
python3 -m unittest discover -s tests -p test_transport.py -v
```
