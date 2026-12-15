# Reproduce Phase VII

Run in a source checkout with Go 1.26+, access to the pinned modules, Python 3.12, NumPy 2.5.5 and tokenizers 0.23.3. Use a new private directory for every run. These commands create disposable encrypted connections on one machine.

## One invented world

```sh
umask 077
RUN=$(mktemp -d)
(cd wire && go build -mod=readonly -o wire .)
fari_seven() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B "$@"
}
fari_seven -m fari.heritage --demo --out "$RUN/chain"
fari_seven -m fari.heritage_cold prepare --archive "$RUN/chain" --case "$RUN/case"
fari_seven -m fari.correction --archive "$RUN/chain" --case "$RUN/case" --out "$RUN/demo"
fari_seven -m fari.correction_score --archive "$RUN/chain" --case "$RUN/case" --trial "$RUN/demo" --out "$RUN/demo.json"
```

The clean one-world example makes no inquiry on the natural arm, corrects the inversion, rejects the repeated source, and leaves the correct model unchanged when given a false scout report. There are 89 frames across the four conditions. The demo carries no statistical gate.

## Original cohort

Set `VI` to the trusted [Phase VI](phase6-run.md) archive, `SENSORS` to the corresponding Phase V sensor file and `RUN` to a fresh absolute path. The full trial needs the original `trial` and `independent` directories. An independent reproduction with different archived cold questions has different test members. Use the original archive for exact replay. The exercises and audit records stay private.

```sh
fari_seven -m fari.correction --archive "$VI/trial" --case "$VI/independent" --sensors "$SENSORS" --out "$RUN/trial"
fari_seven -m fari.correction_score --archive "$VI/trial" --case "$VI/independent" --sensors "$SENSORS" --trial "$RUN/trial" --out "$RUN/full.json"
fari_seven -m fari.correction_view --archive "$VI/trial" --case "$VI/independent" --sensors "$SENSORS" --trial "$RUN/trial" --out "$RUN/Fari-VII.html"
```

To score an existing archive, skip the transport command and point `--trial` at its existing directory. Choose unused paths for outputs. Handoff digests and nonces vary with new runs.

## Separate worlds and Comlink compatibility

The new seed changes the Phase VI source binding. Use a disposable clone so the original source and earlier receipts remain usable. This procedure also tests Comlink v1.3.0 without moving the main checkout’s pins. The study used a separately built equivalent binary from a scratch copy of `wire`.

```sh
FRESH=$(mktemp -d)
git clone --no-hardlinks . "$FRESH/fari"
cd "$FRESH/fari"
python3 - <<'PY'
from pathlib import Path
for name, old, new in [
    ("heritage_world", "SEED = 614231", "SEED = 721821"),
    ("correction_data", "NOISE = 71039", "NOISE = 72881")
]:
    p = Path("fari") / (name + ".py")
    text = p.read_text()
    assert text.count(old) == 1
    p.write_text(text.replace(old, new))
PY
(cd wire && go mod edit -require=github.com/WillBeebe/comlink@v1.3.0 && go mod tidy && go build -mod=readonly -o wire . && go test -race ./... && go vet ./...)
fari_seven -m fari.heritage --sensors "$SENSORS" --out "$RUN/new-chain"
fari_seven -m fari.heritage_cold prepare --archive "$RUN/new-chain" --sensors "$SENSORS" --case "$RUN/new-case"
fari_seven -m fari.calibration --archive "$RUN/new-chain" --sensors "$SENSORS" --case "$RUN/new-case" --out "$RUN/new-trial"
fari_seven -m fari.calibration_score --archive "$RUN/new-chain" --sensors "$SENSORS" --case "$RUN/new-case" --trial "$RUN/new-trial" --out "$RUN/cal-results.json"
fari_seven -m fari.correction_view --calibrated --archive "$RUN/new-chain" --sensors "$SENSORS" --case "$RUN/new-case" --trial "$RUN/new-trial" --out "$RUN/Fari-VIIb.html"
```

The follow-up uses a random reserve nonce. The archived `new-case` fixes that split. To replay exactly, run only the last two commands after preparing the seed-specific source, using the archived input locations and new output paths. The HTML files link to each other when stored together. Neither file needs network access or runs JavaScript.

## Verify the builds

Nectere's `correction` and `calibration` DAGs returned Python source for inspection. The `dissent` and `interpretation7` DAGs returned critiques. The panels never load archived sensor data. To check an existing handoff with the local verifier, supply the corresponding run file and the Mothers `room` executable.

```sh
fari_seven -m fari.panel --panel correction --verify "$BUILD_RECEIPT" --room "$ROOM"
fari_seven -m unittest discover -s tests
(cd wire && go test -mod=readonly -race ./... && go vet -mod=readonly ./...)
```

New builds require an explicit `--live` and may use metered inference. The archived builds and the included Python modules are sufficient for replay.
