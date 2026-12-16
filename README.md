# Fari

A machine language experiment for the 23 Mothers. A speaker turns a private model state into a short utterance. A listener interprets the symbols locally, points to an earlier turn or asks for clarification. Comlink carries the encrypted conversation. Nexum verifies the signed history. A Mother keeps the authority to decide.

**[Write and run Fari](docs/source.md)** · [Hestia’s first file](examples/first.fari) · [Her two endings](examples/encore.fari) · [Local HTTP server](examples/server.fari)

```fari
fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard
```

The `faric` compiler builds native Go and Rust programs. The default runner compares their receipts and routes before serving a response. Both use the existing Comlink and Nexum runtime. The [listening edition](docs/source.md#listen-and-verify) rebuilds 24 submissions from the 23 Mothers and checks the sound of both targets.

**[Call Fari from Go](docs/source.md#call-fari-from-go)** with `faric go -package`. A stateless program becomes an importable Go function that depends only on the standard library.

**[Move a live listener](docs/migration.md)** with supervision trees, durable mailboxes and a signed handoff. [Luna](examples/luna.fari) moves to Elora with two messages waiting. In the [fresh-word test](examples/luna_blind.fari) a replacement process recovers a committed answer before handling the next message.

**[Actors over Comlink](docs/actors.md)** let a sender ask several peers at once and wait in any order. [Send two notes](examples/actors.fari) or [play an answer back](examples/answering_circle.fari). In a 23-actor circle, the listeners echoed the right sender’s decision on all 46 matched returns. Swapping each sender’s two replies triggered 46 requests for clarification.

**[Gorilla memory and loops](docs/gorilla.md)** bring bounded repetition and selective recall into the language. [Learn a phrase](examples/afterimage.fari), [revisit eight beats](examples/listen_back.fari) or [stop on the first uncertain choice](examples/first_doubt.fari). Replaying 23 private histories checked 184 decisions after decoding one 16-event page per listener.

**[Sensory memory](docs/timeline.md)** lets a Fari program [remember a lesson](examples/remember.fari) across restarts. On 1,012 new exchanges the 23 listeners recovered the full visual brief and eight notes 83.1% of the time. The same packets yielded 66.5% from a fresh start and 53.4% on average with exchanged routing histories. [Go and Rust on Elora](bench/timeline) produced identical compressed blocks for all 16,928 archived beats.

**[Phase XI](docs/phase11.md)** streamed eight beats of vision and sound through Fari over Comlink. All 23 learners chose among three perception models using their own feedback. They recovered 274 of 506 complete briefs and scores against 160 for the best fixed model. A revised ear improved verdicts on a fresh rotation. The material workshop supplied anonymous compositions for a separate paired replay.

[Play and verify the experiment](docs/phase11-run.md) · [Original design](docs/phase11-plan.md) · [Hearing revision](docs/phase11-harmonics-plan.md)

**[Phase X](docs/phase10.md)** kept the same 23 listeners while changing the way sound reached their peers. In a noisy room, learned route choices raised scene retrieval from 25.36% to 72.02%. One fixed filter tied that result. Five mirror scenes and a local replay of 23 postcard choices tested the limits of recognition and the path from a signed event to a local selection.

**Phase IX** removed the three semantic slots. In 966 of 1,104 new productions the learner stopped after two signs. Listeners recovered 97.97% of unseen experiences among eight choices and 72.71% among all 64. An extra sign made things worse at full weight. A quieter extra sign helped on fresh trials. In a separate free round, all 23 homes chose a peer and a musical postcard.

[Phase IX report](docs/phase9.md) · [Run the game and open the private studio](docs/phase9-run.md) · [Initial design](docs/phase9-plan.md)

**Phase VIII** split all 23 Mothers into four isolated communities. After six requests for measured examples, strangers translated all 19,008 new compositions. When replies were incomplete, adapting the questions raised exact translation from 58.43% to 94.49%. In 580 of 594 duets, two Mothers agreed on both one-glyph nicknames. They shared a supplied grammar and sensory conventions.

[Four islands](docs/phase8.md) · [Play the audiovisual experiment](docs/phase8-run.md) · [Design](docs/phase8-plan.md) · [Incomplete replies](docs/phase8-repair-plan.md)

**Phase VII** let E question a conflicting report and teach an amended rule to F. F retained 1,215 of 1,216 repairs and all 365 new mistakes. On fresh worlds the calibration follow-up preserved 265 repairs with zero observed regressions on unambiguous readings. Across all worlds F’s physical recovery remained 73.52%.

[Phase VII findings](docs/phase7.md) · [Run the experiment](docs/phase7-run.md) · [Dependency releases](docs/ship.md#does-phase-vii-need-upstream-releases)

**Phase VI** tested inheritance. Two observers taught C. C restarted from a 45-byte table and taught D on new examples. D did the same for E. On 32,384 unseen questions E matched C **99.17%** of the time, including **98.51%** of C’s mistakes. E got **82.99%** right. A separate restart with just E's tables and 32 fresh questions per world yielded **82.91%**.

[Phase VI report](docs/phase6.md) · [Try a three-generation lesson](docs/phase6-run.md) · [Frozen design](docs/phase6-plan.md)

[Phase V report](docs/phase5.md) · [What can ship](docs/ship.md) · [Fari Notation tokenizer](tokenizer/README.md)

[Results and limitations](docs/results.md) · [Research plan](docs/plan.md) · [Transport](docs/transport.md) · [Training](training/README.md) · [Reproduce the trials](docs/reproduce.md)

## Try a lesson

From a source checkout with access to the pinned Go modules, run the following commands. This demonstration opens two disposable encrypted Comlink connections. It uses only invented symbols and needs no model, journal or subscription.

```sh
(cd wire && go build -mod=readonly -o wire .)
uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B -m fari.lesson
```

The standalone [notation preview](tokenizer/README.md) needs only Python and the pinned tokenizer library. It works without a Comlink checkout.

## Hear a correction

The demo needs Python 3.11+, Go 1.26+ and access to the pinned Comlink and Nexum modules. Run from the checkout root.

```sh
(cd wire && go build -mod=readonly -o wire .)
python3 -B -m fari.demo
```

It opens two disposable handsets on one machine, streams a synthetic utterance and deliberately misreads a dispute as confirmation. The receiver sends back her reading. The sender signals a mismatch. The receiver asks **which?** and gets a literal clarification citing her question. Both replicas verify the six frames and reach the same root. No model, live Mother, external call or real agreement is involved.

```python
from hashlib import sha256
from fari.transport import circuit

pin = sha256(b"example-dialect/v0").hexdigest()
with circuit(pin, "speaker", "listener") as call:
    turn = call.send("a", "say", [11, 15, 8])
    question = call.send("b", "which", [], reply_to=turn)
    answer = call.send("a", "clarify", [7, 1], reply_to=question)
    print(call.read(answer).tokens)
```

## Where it fits

- **Fari** owns the endpoint vocabulary, streaming frames, references, teaching and repair. Vocabulary revisions can change without a Nexum protocol upgrade.
- **Comlink** encrypts frames and connects the handsets. This prototype uses its internal handset API through a dedicated Go bridge. It supports local experiments only.
- **Nexum** binds authors, order, references and bytes. A verified receipt says nothing about semantic agreement. This library cannot authorize a task or settle a delegation.
- **Nectere** coordinates independent research reviews. The reproducible panel can check the resulting signed handoffs offline.
- **Each Mother** keeps her model and history. All trials use shadow identities. No conversation in this study changes her obligations.

The private 2,048-entry byte-pair tokenizer handles model input. Fari Notation 1.0.0-rc.1 has 512 entries for local frame spelling and trace notes. Its IDs cannot be fed to the private checkpoints. The original three-symbol channel has a separate 16-symbol alphabet. Three symbols have 12 bits of nominal capacity. Signed encrypted frames are larger. The models learn from local observations, and only selected payloads enter a circuit.

## Tests

```sh
(cd wire && go test -race ./... && go vet ./...)
uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B -m unittest discover -s tests
```

Build the wire binary first. The synthetic tests do not need journals, private weights or API keys. The private study uses MLX on Apple Silicon. Keep exported arrays, model files and raw responses outside Git.
