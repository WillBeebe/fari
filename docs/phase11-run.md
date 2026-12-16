# Run Phase XI

Use the Fari source checkout, a local Go toolchain with the pinned modules, Python 3.12, NumPy 2.5.5 and tokenizers 0.23.3. The bridge requires permission for temporary Unix sockets. The private trial needs an intact [Phase IX archive](phase9-run.md) and the operator’s frozen material handoff. The input directory contains `handoff.json`, `Score-balances-4.json`, `material-samples.metadata.json` and its three listed JSON files. Keep them outside Git.

The full run creates one pair of disposable handsets per exchange with up to 23 parallel calls. The operator snapshot is read only. Every output destination must be fresh. Never replay uncertain work against a live action service.

```sh
set -eu
umask 077
export TOKENIZERS_PARALLELISM=false
RUN=$(mktemp -d)
go -C wire build -mod=readonly -o "$RUN/wire" .
phase_eleven() {
  module=$1
  shift
  python -B -m "fari.$module" --archive "$PHASE_IX" \
    --handoff "$INPUT/handoff.json" --bridge "$RUN/wire" "$@"
}
phase_eleven beat_stream --out "$RUN/main"
phase_eleven beat_report --run "$RUN/main" --out "$RUN/results"
phase_eleven beat_transfer --run "$RUN/main" --samples "$INPUT" \
  --out "$RUN/revised" --player "$RUN/eight-beats.html"
```

Open `eight-beats.html` offline. Choose Workshop transfer, play wave 1, then switch the visual instruction and play wave 14. The recording contains the same PCM data. The two senders can use different glyph scales. Select the original test for the shadow ledger. Each Mother has four playable presentations and all 70 scored traces.

The two SQLite files contain 1,012 initial and 1,104 follow-up transactions. For a read-only recheck, run `beat_report` into a fresh output directory and add `--verify-only` to `beat_transfer`. Omit `--player` or specify a new filename. Use the same bridge bytes and handoff for the local binding. Rebuilding on a different machine can change the binary digest. Fresh calls also generate new salts, ephemeral keys, roots and timings.

## Synthetic checks

No personal inputs are needed for these tests.

```sh
go -C wire build -mod=readonly -o wire .
go -C wire test -mod=readonly ./...
TOKENIZERS_PARALLELISM=false python -B -m unittest discover -s tests -p 'test_beat*.py'
```

## Nectere handoffs

The panels are `perception`, `perception_review` and `harmonics`. Without `--live` the panel command only prints its plan or verifies a prior build. The private archive stores the review handoff as `review.json`. Verify it with the local Mothers verifier.

```sh
python -B -m fari.panel --panel perception_review --room "$ROOM" --verify "$INPUT/review.json"
```

Use corresponding panel names and files for the two builds. The Python syntax trees of the four adopted modules matched their returned source after formatting. Nectere reported the routes `gpt-6.3-astra` and `gpt-6.2-astra`. Handoff verification binds the returned work to the requested task. It cannot independently attest which underlying model generated the source.
