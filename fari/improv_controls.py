"""Offline paired diagnostics. Regenerate selection for each alternative speaker."""

import argparse
import json
from pathlib import Path

import numpy as np

from .improv import (
    BUDGET,
    LINKS,
    MENU,
    SEATS,
    ask,
    choices,
    counts,
    features,
    fit_speaker,
    guess,
    load,
    observations,
    read,
    speak,
)
from .improv_score import verify
from .soundings import TRAIN


def experiment(folder):
    artists, seed, _ = load(folder)
    lessons = read(folder / "lessons.npz")
    starts = read(folder / "starts.npz")
    test = [observations(seed, i, True) for i in range(SEATS)]
    views = [features(a, test[i]) for i, a in enumerate(artists)]
    totals = {}
    for mode in ("original", "random_start", "untrained"):
        productions = []
        for i, a in enumerate(artists):
            if mode == "random_start":
                glyphs = np.random.default_rng([i, 888]).normal(size=(16, 192))
                model = fit_speaker(a["raw"], glyphs, seed, i)
            elif mode == "untrained":
                model = {**a, "atoms": starts["initial"][i]}
            else:
                model = a
            productions.append(
                (counts(speak(model, a["raw"])), counts(speak(model, test[i])))
            )
        total = 0
        shuffled = 0
        for k, (a, b) in enumerate(LINKS):
            order, options = choices(seed, a, b)
            truth = (options == order[:, None]).argmax(1)
            ix = np.random.default_rng([seed, a, b, 23]).permutation(len(TRAIN))[:MENU]
            full, held = productions[a]
            menu = full[ix]
            asked = []
            for _ in range(BUDGET):
                asked.append(ask(menu, asked))
            raw = artists[a]["raw"][ix[asked]]
            x = menu[asked]
            y = features(artists[b], raw)
            pred = guess(x, y, held[order], views[b][options])
            total += int((pred == truth).sum())
            if mode == "original":
                verify(lessons["asked"][k, 0], asked)
                verify(lessons["reply"][k, 0], raw)
                rng = np.random.default_rng([seed, a, b, 111])
                for _ in range(10):
                    wrong = guess(x, rng.permutation(y), held[order], views[b][options])
                    shuffled += int((wrong == truth).sum())
        totals[mode] = total
        if mode == "original":
            totals["random_bindings_10"] = shuffled
    return totals


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    print(json.dumps(experiment(parser.parse_args().folder)))
