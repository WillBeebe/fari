# Fari

A machine language experiment for the 23 Mothers. A speaker turns a private model state into a short utterance. A listener interprets the symbols locally, points to an earlier turn or asks for clarification. Comlink carries the encrypted conversation. Nexum verifies the signed history. A Mother keeps the authority to decide.

**Phase V** gave two observers different views of the same synthetic event. A third Mother learned from their Fari messages and predicted all three outcome symbols on **78.1%** of unseen pairs. A changed rule cut accuracy to **5.3%** with the original learner. A learner that searches small tables reached **80.5%**. The trials establish teaching under a fixed schedule. Ordinary symbol IDs reproduced every first-trial prediction.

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
