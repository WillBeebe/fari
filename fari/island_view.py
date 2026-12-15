"""Private offline player. Check each run before displaying recordings or aggregate counts."""

import argparse
import json
from base64 import b64encode
from pathlib import Path

import numpy as np

from .crossing import HOME, LINKS, load_islands, read, utter
from .instruments import png, wav
from .island_score import score
from .islands import SEEDS
from .soundings import (
    CARDS,
    EXAM,
    INVITATION,
    ISLANDS,
    LIGHT,
    NAMES,
    TIME,
    TUNE,
    samples,
    stimulus,
)


def media(style, seed):
    result = []
    for scene, (key, _, _, _) in zip(EXAM, samples(style, seed, True), strict=True):
        pixels, wave = stimulus(style, scene, key)
        result.append([b64encode(file).decode() for file in (png(pixels), wav(wave))])
    return result


def traces(folder):
    checks = score(folder)
    _, states, seed, _ = load_islands(folder)
    lessons = read(folder / "contact.npz")
    exam = read(folder / "exam.npz")
    partial = read(folder / "partial.npz")
    retest = read(folder / "retest.npz")
    duets = read(folder / "duet.npz")
    calls = []
    for i, (a, b) in enumerate(LINKS):
        j = i * 3
        order = np.argsort(exam["permutation"][i])
        calls.append(
            {
                "a": a,
                "b": b,
                "said": exam["exam"][i, order],
                "want": utter(states[b], EXAM),
                "full": exam["answers"][i, 0, order],
                "own": retest["answers"][i, 0, order],
                "replay": retest["answers"][i, 2, order],
                "questions": lessons["menu"][2 * i, partial["asked"][[j, j + 2]]],
                "evidence": partial["sketches"][j],
                "responses": partial["aligned"][j],
                "masks": partial["masks"][j],
                "history": duets["history"][i // 2][:, :: 1 if a < b else -1],
            }
        )
    return {
        "seed": seed,
        "checks": checks,
        "calls": calls,
        "clips": [media(i, seed) for i in range(4)],
        "dialects": [utter(states[seats[0]], EXAM) for seats in ISLANDS],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", nargs="+", type=Path)
    parser.add_argument("--out", required=True, type=Path)
    opts = parser.parse_args()
    data = {
        "runs": [traces(root) for root in opts.folder],
        "names": NAMES,
        "cards": CARDS,
        "invitation": INVITATION,
        "home": HOME,
        "seats": ISLANDS,
        "original": SEEDS,
        "descriptions": [
            f"Light {LIGHT[p]} · the tune {TUNE[m]} · {TIME[r]}" for p, m, r in EXAM
        ],
    }
    raw = json.dumps(data, default=lambda x: x.tolist(), separators=(",", ":")).replace(
        "<", r"\u003c"
    )
    html = (
        Path(__file__)
        .with_name("island_view.html")
        .read_text()
        .replace("__DATA__", raw)
    )
    with opts.out.open("x") as f:
        f.write(html)


if __name__ == "__main__":
    main()
