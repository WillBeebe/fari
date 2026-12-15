"""Exploratory matched replays of local play. Keep the invitation, observations and noise fixed."""

import argparse
from pathlib import Path

import numpy as np

from tokenizer.notation import DIGITS

from .crossing import read, save
from .islands import SEEDS
from .sensors import project
from .soundings import CARDS, ISLANDS, NAMES, describe, preferences, samples

ARMS = ("no_ear", "no_card", "rotated", "neutral", "no_prior")


def prepare(study, folder):
    original = read(folder / "personal.npz")
    base = original["scores"]
    priors = {arm: np.zeros_like(base) for arm in ARMS}
    priors["neutral"] = original["neutral"]
    for style, seats in enumerate(ISLANDS):
        seen = np.stack([o[2] for o in samples(style, 0)])
        tails = original["ears"][style]
        full = [describe(style, x, t) for x, t in zip(seen, tails, strict=True)]
        no_ear = [text.rsplit(" Last glide ", 1)[0] for text in full]
        no_card = [
            text.replace(f"{NAMES[style]}. {CARDS[style]} ", "") for text in full
        ]
        rotated = [
            describe((style + 1) % 4, x, t) for x, t in zip(seen, tails, strict=True)
        ]
        for seat in seats:
            control = preferences(project(study, seat, [*DIGITS, *full]), seen)
            np.testing.assert_allclose(control, base[seat], rtol=1e-5, atol=1e-6)
            for arm, texts in (
                ("no_ear", no_ear),
                ("no_card", no_card),
                ("rotated", rotated),
            ):
                priors[arm][seat] = preferences(
                    project(study, seat, [*DIGITS, *texts]), seen
                )
    for arm, prior in priors.items():
        save(folder / f"{arm}.npz", scores=prior, neutral=original["neutral"])


def compare(folder):
    for arm in ARMS:
        first = last = frames = converged = 0
        for seed in SEEDS:
            for i in range(4):
                key = f"island-{i}.npz"
                orig = read(folder / str(seed) / key)
                outcome = read(folder / f"{arm}-{seed}" / key)
                for field in ("seats", "cards", "keys", "local", "seed", "frames"):
                    np.testing.assert_array_equal(orig[field], outcome[field])
                a, b = orig["states"], outcome["states"]
                np.testing.assert_array_equal(a[:, :, :3], b[:, :, :3])
                first += int((a[0, :, 3:] != b[0, :, 3:]).sum())
                last += int((a[-1, 0, 3:] != b[-1, 0, 3:]).sum())
                converged += int(len(np.unique(b[-1], axis=0)) == 1)
                frames += int(outcome["frames"])
        print(
            arm,
            first,
            "/828 initial",
            last,
            "/144 final",
            converged,
            "/12 converged",
            frames,
            "frames",
        )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--study", type=Path)
    args = parser.parse_args()
    if args.study:
        prepare(args.study, args.folder)
    else:
        compare(args.folder)
