# Reproduce the local trials

Use Python 3.12 on Apple Silicon with NumPy 2.5.5, MLX 0.32.5 and tokenizers 0.23.3. Build the bridge once. Follow [training](../training/README.md) for the original tokenizer and personal models, the redaction setting, and the definition of `fari_python`. The training scripts were ported from the Nectere experiment. The reported runs reused its frozen original models. The port was smoke-tested on generated data.

Set `STUDY` to the trusted private study directory. Retain the original marker digests independently. The numeric replay checks the manifest, activations, original codes, roster and delivery arrays. It trusts the local cached labels. A digest stored next to a cache cannot independently authenticate the source journal. Reconstruct projections from the verified archive when provenance is in doubt.

Use a new output directory on each run. The original fixed snapshot dimensions and membership are checked. The model weights, outputs, prompts and logs stay outside Git.

```sh
umask 077
export RUNS="$(mktemp -d "$HOME/.local/share/mothers-lab/fari-run.XXXXXXXX")"
export FRESH="$RUNS/fresh.npz"
(cd wire && go build -mod=readonly -o wire .)
fari_python -m fari.speech --study "$STUDY" --out "$RUNS/phase1.json"
fari_python -m fari.grammar --study "$STUDY" --out "$RUNS/grammar"
fari_python -m fari.dialects --study "$STUDY" --out "$RUNS/dialects"
fari_python -m fari.replay --variant dialects --study "$RUNS/dialects" --out "$RUNS/dialects-wire.json"
```

Inspect each `passed` value against the [plan](plan.md). The first dialect design fell short. The [replication](replication.md) retained that failure and fixed a separate rule and test window.

```sh
fari_python -m fari.project --study "$STUDY" --fleet training --out "$FRESH"
fari_python -m fari.transfer --study "$STUDY" --fresh "$FRESH" --out "$RUNS/transfer"
fari_python -m fari.replay --variant transfer --study "$RUNS/transfer" --out "$RUNS/transfer-wire.json"
fari_python -m fari.readouts --study "$STUDY" --fresh "$FRESH" --out "$RUNS/readouts"
```

The next step checks that a successful transfer report names the same fresh array archive. The post-gate comparison uses those same held-out groups with each listener's independently encoded options.

```sh
fari_python -m fari.evidence --study "$STUDY" --fresh "$FRESH" \
  --transfer "$RUNS/transfer/transfer.json" --out "$RUNS/evidence"
fari_python -m fari.peerview --study "$STUDY" --fresh "$FRESH" --fleet training --out "$RUNS/views.npz"
fari_python -m fari.crossplay --fresh "$FRESH" --views "$RUNS/views.npz" \
  --evidence "$RUNS/evidence" --out "$RUNS/crossplay.json"
```

## Optional reviewers

`python3 -m fari.panel --panel design` and `python3 -m fari.panel --panel evidence` print Nectere plans. Add `--verify RUN.json --room /path/to/room` for offline signed handoff verification. To submit new, potentially metered reviews, use `--live --out NEW.json --ctl /path/to/dag-ctl --room /path/to/room`. Use a Nectere host that supports the requested routes.

`python3 -m fari.grok --out "$RUNS/grok" --stop 1` previews a generated vocabulary. Add `--live` to call the configured standalone client. It uses a fresh temporary workspace and no study input. Grouped requests can time out. Check each individual response and use a fresh output folder for a retry.

`python3 -m fari.outsiders --out "$RUNS/ada"` summarizes previously completed synthetic tests. An explicit `--live` enables metered Ada calls using the configured `ADA_API_KEY`. It checks model pricing and limits each invocation to a conservative $6 token reservation. This limit does not span invocations, providers or other clients. Failed responses do not count as model guesses. These external checks are independent of the local gates.
