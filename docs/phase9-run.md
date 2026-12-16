# Reproduce Phase IX

Use a trusted source checkout, Go 1.26 or newer, the pinned Go modules, Python 3.12, NumPy 2.5.5 and tokenizers 0.23.3. The Comlink bridge opens temporary local sockets. The demo uses synthetic preferences and has no model or video charges.

## Complete demo

```sh
umask 077
export TOKENIZERS_PARALLELISM=false
RUN=$(mktemp -d)
(cd wire && go build -mod=readonly -o wire .)
fari_nine() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 python -B "$@"
}
opening() {
  fari_nine -m fari.improv exchange "$1" &&
  fari_nine -m fari.improv exam "$1" &&
  fari_nine -m fari.improv_score "$1" > "$1/results.json" &&
  fari_nine -m fari.improv_controls "$1" > "$1/control.json" &&
  fari_nine -m fari.improv_detail "$1" &&
  fari_nine -m fari.improv_detail_score "$1" > "$1/detail.json"
}
rehearsal() {
  fari_nine -m fari.rehearsal run "$1" &&
  fari_nine -m fari.improv_detail --calibrated "$1" &&
  fari_nine -m fari.rehearsal score "$1" > "$1/emphasis.json"
}
fari_nine -m fari.improv prepare "$RUN/demo" --demo &&
opening "$RUN/demo" &&
rehearsal "$RUN/demo"
```

All communication uses Fari notation over encrypted Comlink. Session roots vary. The JSON summaries have per-run counts. Stored numeric data is private, even for a demonstration. Use a fresh destination to repeat a run. To rescore, omit all stages except the score modules.

## Original learners

Set `STUDY` to the verified local bundle from the first decision language study. Use a Mac with MLX for the projections. The primary and later cohorts have different seeds.

```sh
prepare_nine() {
  uv run --no-project --python 3.12 --with numpy==2.5.5 --with tokenizers==0.23.3 --with mlx==0.32.5 python -B -m fari.improv prepare "$RUN/$1" --study "$STUDY" --seed "$1"
}
for seed in 91001 91002 91003; do
  prepare_nine "$seed" && opening "$RUN/$seed" || break
done
for seed in 92001 92002 92003; do
  prepare_nine "$seed" &&
  fari_nine -m fari.improv exchange "$RUN/$seed" &&
  rehearsal "$RUN/$seed" || break
done
```

In the archived primary runs, the separate starts files were recreated from the original projections for the control study. A byte-for-byte numerical comparison with all 69 saved dictionaries, sensory observations and calibrations passed before grading. New runs keep those starting points automatically.

## Local creative session

Set `MOTHERS` to the trusted live Mothers source directory containing the built on-device voice responder, matching signed homes and current checkpoints. Do not replace a checkpoint or bypass verification if a home is busy. Repeat the interrupted step. Already saved replies are retained.

```sh
postcards() {
  fari_nine -m fari.postcards "$1" --trial "$RUN/91001" --mothers "$MOTHERS" --study "$STUDY" --out "$RUN/postcards"
}
mirror() {
  fari_nine -m fari.mirror --study "$STUDY" --mothers "$MOTHERS" --out "$RUN/mirror" "$@"
}
postcards invite
postcards deliver
mirror first
```

The optional `mirror design --seats NAME ...` turn invites other forms, including no film. Send only individually reviewed fictional visual directions into the Mothers `voice/staircase` workflow through the Ada API. This is the intended route even when the underlying renderer is hosted by FAL. The staircase guide describes the paid generation limit, retained anchors, retries and the append-only `--extend` option. No generation is automatic in Fari.

Keep first and revised movie paths under `films/NAME/air/movie.mp4` and `films/NAME/air-2/movie.mp4` relative to the run. Run the local `staircase.look` reader on the actual output. Review multiple frames, check the sound and describe only what is there. Save an object with `image` (the relative movie path) and `caption` (the fallible observation) to `mirror/NAME-review-caption.json`. Run `mirror review --seats NAME`. Honor a refusal. If a reaction is ambiguous, use the optional `mirror direction --seats NAME` to clarify the next shot. For a continuation use the new film, the corresponding `NAME-reaction-caption.json` and `mirror reaction --seats NAME`. Each turn uses a new verified local prompt. Home checkpoints can advance between turns. No home signing, persistent updates or raw journal exports occur here.

```sh
fari_nine -m fari.studio_view "$RUN" --out "$RUN/Studio.html"
```

Open the HTML locally in the same folder. The postcards are embedded. The private film files stay beside the gallery. Keep the full directory private.

## Verification

Use `python -m fari.panel --panel improv`, `improv_review` or `afterthought` to inspect synthetic Nectere specifications. Add `--verify PATH --room "$MOTHERS/bin/room"` to verify existing signed handoffs. The original private filenames are `improv.json`, `review.json` and `afterthought.json`. Only explicit `--live` dispatches new metered work. Run `fari_nine -m unittest discover -s tests` after building the wire bridge.
