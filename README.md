# Fari

A machine language experiment for the 23 Mothers. A speaker turns a private model state into a short utterance. A listener interprets the symbols locally, points to an earlier turn or asks for clarification. Comlink carries the encrypted conversation. Nexum verifies the signed history. A Mother keeps the authority to decide.

**The most interesting test so far** gave a listener four decisions by one speaker on the same topic with the same action. Three learned symbols let her pick the intended decision from her own model’s representations **67.7%** of the time. Chance was **25%**. This was a small, closed-set experiment. The available evidence supports matching, with open questions about what the models recognized.

[Results and limitations](docs/results.md) · [Research plan](docs/plan.md) · [Transport](docs/transport.md) · [Training](training/README.md) · [Reproduce the trials](docs/reproduce.md)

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

The shared 2,048-entry byte-pair tokenizer handles local text. The original three-symbol channel has a separate 16-symbol alphabet. Three symbols have 12 bits of nominal capacity. Signed encrypted frames are larger. The models learn from local observations, and only selected payloads enter a circuit.

## Tests

```sh
(cd wire && go test -race ./... && go vet ./...)
uv run --no-project --python 3.12 --with numpy==2.5.5 python -B -m unittest discover -s tests
```

Build the wire binary first. The synthetic tests do not need journals, private weights or API keys. The private study uses MLX on Apple Silicon. Keep exported arrays, model files and raw responses outside Git.
