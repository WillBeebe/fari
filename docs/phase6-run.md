# Reproduce Phase VI

Use a source checkout with access to the pinned Go modules. The experiment requires Python 3.12, NumPy 2.5.5 and tokenizers 0.23.3. The demonstration and the archived sensor replay require no accelerator or model provider.

## A single invented world

```sh
umask 077
RUN=$(mktemp -d)
(cd wire && go build -mod=readonly -o wire .)
fari_six() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B "$@"
}
fari_six -m fari.heritage --demo --out "$RUN/chain"
fari_six -m fari.heritage_score --archive "$RUN/chain"
```

The small example sends 38 frames. It includes the original lesson and a second condition with one founding output inverted. Both create three 45-byte memories. The clean example has 64/64 at E. A single demonstration has no pass/fail gate.

To examine E on fresh inputs, keep only the case directory available to the answering program. The archive is needed by the proctor when preparing and scoring the questions.

```sh
fari_six -m fari.heritage_cold prepare --archive "$RUN/chain" --case "$RUN/case"
fari_six -m fari.heritage_cold answer --case "$RUN/case" --out "$RUN/answers"
fari_six -m fari.heritage_cold grade --archive "$RUN/chain" --case "$RUN/case" --out "$RUN/answers"
```

Each preparation draws a fresh nonce for sampling unused inputs. Keep `case.json`, `questions`, `E` and the separate answer directory to reproduce the same follow-up. The case contains derived private data when used with personal sensors. Keep it outside Git.

## All 23 Mothers

Use the verified local sensor cache from [Phase V](phase5.md). It contains the cluster assignments, glyph representations, anchors and sampled observations for the original roster. Regenerating this cache requires the trusted research bundle and MLX. Use a new directory for every run. The scorer checks the runner source, versioned notation, inputs and output receipts against the archived configuration. Reproduce from the corresponding revision.

```sh
RUN=$(mktemp -d)
fari_six -m fari.heritage --sensors "$SENSORS" --out "$RUN/trial"
fari_six -m fari.heritage_score --sensors "$SENSORS" --archive "$RUN/trial" --out "$RUN/scored.json"
fari_six -m fari.heritage_cold prepare --sensors "$SENSORS" --archive "$RUN/trial" --case "$RUN/independent"
fari_six -m fari.heritage_cold answer --case "$RUN/independent" --out "$RUN/reopened"
fari_six -m fari.heritage_cold grade --sensors "$SENSORS" --archive "$RUN/trial" --case "$RUN/independent" --out "$RUN/reopened"
fari_six -m fari.heritage_errors --sensors "$SENSORS" --archive "$RUN/trial"
fari_six -m fari.heritage_view --sensors "$SENSORS" --archive "$RUN/trial" --out "$RUN/Fari-VI.html"
```

The primary trial has one original and one altered chain per world. The two conditions share only the schedule, task, alphabets and initial observations apart from the designated change. Each stage starts new pairwise sessions. Data is multiplexed by ordered seats within a stage. The stored receipts retain digests of session roots, not a full transferable signature archive. Rerunning transport creates new disposable identities and roots.

## Nectere builds and checks

The [panel harness](../fari/panel.py) uses the official Nectere DAG runner. The `inheritance` panel requests source for the small-table learner and the paired statistics function. Its outputs were inspected and formatted before integration. The `lineage` and `retention` panels request methodological reviews. Print the plans without contacting a provider or verify an existing signed run.

```sh
fari_six -m fari.panel --panel inheritance
fari_six -m fari.panel --panel inheritance --verify "$BUILD_RECEIPT" --room "$ROOM"
fari_six -m unittest discover -s tests
(cd wire && go test -mod=readonly -race ./... && go vet -mod=readonly ./...)
```

A new panel run requires `--live --ctl "$DAG_CTL" --out "$NEW_FILE" --room "$ROOM"`. It may use metered providers. No model output is executed by the panel harness. The research experiment uses the reviewed source in this checkout.
