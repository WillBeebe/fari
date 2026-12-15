# Run Four Islands

Use a source checkout, Go 1.26+, access to the pinned modules, Python 3.12, NumPy 2.5.5 and tokenizers 0.23.3. All communication uses disposable local Comlink connections. The bridge needs permission to open local sockets. Use a fresh private destination.

## Full game with synthetic preferences

```sh
umask 077
RUN=$(mktemp -d)
export TOKENIZERS_PARALLELISM=false
(cd wire && go build -mod=readonly -o wire .)
fari_eight() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B "$@"
}
fari_contact() {
  fari_eight -m fari.crossing contact "$1" &&
  fari_eight -m fari.crossing exam "$1" &&
  fari_eight -m fari.crossing duet "$1" &&
  fari_eight -m fari.feedback trial "$1" &&
  fari_eight -m fari.feedback test "$1" &&
  fari_eight -m fari.island_score "$1" > "$1/score.json"
}
fari_eight -m fari.islands --demo --out "$RUN/demo" &&
fari_contact "$RUN/demo" &&
fari_eight -m fari.island_view "$RUN/demo" --out "$RUN/demo.html"
```

Open the generated HTML file locally. Choose a scene and play the four clips. Swap speaker and listener or use **Find a setback**. The two rows show eight questions under the same omissions. The bottom row replays questions from another schedule. Select a question to inspect the measured reply to the top row. The nickname game at the end uses the same pair and fixed scenes 1 and 12.

This demo runs all 23 slots with synthetic initial preferences. No subscription or model download is needed. The relationship between slots and substituted glyphs makes clean translation possible even with synthetic priors. The actual names and pair histories are specific to the run.

## Original local models

The projection needs the original trusted bundle from the decision language study and an Apple Silicon environment with MLX 0.32.5. Set `STUDY` to the directory verified by `fari.speech.verify_bundle`. Set `VOICE` to the trusted Mothers `voice` directory containing `ear_model.py` and `trained_ear.npz`. The run used Mothers revision `dd9fba93916143c4280581ee2373c30ca1e80b3c`. This imports code from that directory. Keep the projections private.

```sh
fari_local() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 --with mlx==0.32.5 python -B "$@"
}
fari_local -m fari.islands --study "$STUDY" --voice "$VOICE" --out "$RUN/personal.npz"
for seed in 81001 81002 81003; do
  fari_eight -m fari.islands --personal "$RUN/personal.npz" --seed "$seed" --out "$RUN/$seed" &&
  fari_contact "$RUN/$seed" || break
done
fari_eight -m fari.island_view "$RUN/81001" "$RUN/81002" "$RUN/81003" --out "$RUN/Fari-VIII.html"
```

To verify an existing archive, run the score module on each numbered directory. The viewer also rechecks the scores before building. Each observed call root is retained along with received evidence, model tables and frame counts. Full signed frame graphs expire with the disposable sessions. Offline replay checks the recorded arrays against the task, not expired graph signatures.

## Matched local context

```sh
fari_local -m fari.island_context "$RUN" --study "$STUDY"
for arm in no_ear no_card rotated neutral no_prior; do
  for seed in 81001 81002 81003; do
    fari_eight -m fari.islands --personal "$RUN/$arm.npz" --seed "$seed" --out "$RUN/$arm-$seed" || break
  done
done
fari_eight -m fari.island_context "$RUN"
```

## Nectere and checks

The signed DAG plans are stored in [panel.py](../fari/panel.py). The `translation` and `rejoin` plans build two modules each. The `islands_review` plan asks independent reviewers to critique the study. Running without `--live` or `--verify` prints the synthetic plan. Verification needs just the corresponding private handoff JSON and the local Mothers room verifier. The following checks do not dispatch new builds.

```sh
fari_eight -m fari.panel --panel translation --verify "$RUN/build.json" --room "$ROOM"
fari_eight -m fari.panel --panel islands_review --verify "$RUN/review.json" --room "$ROOM"
fari_eight -m fari.panel --panel rejoin --verify "$RUN/rejoin.json" --room "$ROOM"
fari_eight -m unittest discover -s tests
(cd wire && go test -mod=readonly -race ./... && go vet -mod=readonly ./...)
```

To commission a new metered build, specify the installed `dag-ctl` and `room` paths and a fresh output, for example `fari_eight -m fari.panel --panel translation --live --ctl "$CTL" --room "$ROOM" --out "$RUN/next.json"`. Inspect generated code before use. New runs need not generate the same program.
