"""Reconstruct the 64-way test. Labels enter only the offline examiner."""

import argparse
import json
from hashlib import sha256
from pathlib import Path

import numpy as np

from .improv import LINKS, PAIRS, counts, lesson_data, load, read
from .improv_detail import amend, challenge, materials, problem, rank
from .improv_score import verify
from .soundings import HELD, SCENES


def distinct(bag):
    div = np.maximum(np.gcd.reduce(bag, axis=1, keepdims=True), 1)
    return len(np.unique(bag // div, axis=0))


def detail_score(folder):
    artists, seed, pin = load(folder)
    views, words, extra = materials(artists, seed)
    lessons = read(folder / "lessons.npz")
    record = read(folder / "detail.npz")
    verify(
        record["pin"],
        sha256(
            b"fari9/more" + bytes.fromhex(pin) + lessons["roots"].tobytes()
        ).hexdigest(),
    )
    verify(record["links"], LINKS)
    verify(len(set(record["roots"])), len(PAIRS))
    verify(record["frames"], np.full(len(PAIRS), 16))
    matches = []
    hidden = []
    asked = []
    known = []
    capacity = []
    for k, (src, dst) in enumerate(LINKS):
        items, options, random = problem(seed, src, dst)
        verify(np.sort(options, axis=1), np.tile(np.arange(64), (64, 1)))
        bag = counts([words[src][i] for i in items])
        verify(record["heard"][k], bag)
        candidates = views[dst][options]
        x, y = lesson_data(lessons, k, 0, artists[dst])
        taught = x.sum(0) > 0
        capacity.append([distinct(bag), distinct(bag * taught)])
        before, margin = rank(x, y, bag, candidates)
        guesses = [before]
        ids = challenge(margin)
        for arm, selected in enumerate((ids, random)):
            reply = record["replies"][k, arm]
            verify(reply, extra[src, items[selected]])
            out = rank(x, y, amend(bag, selected, reply), candidates)[0]
            guesses.append(out)
        verify(record["answers"][k], guesses)
        signs = record["replies"][k, 0]
        guesses.append(rank(x, y, amend(bag, ids, np.roll(signs, 1)), candidates)[0])
        positions = options[np.arange(64), np.array(guesses)]
        matches.append(SCENES[positions] == SCENES[items])
        hidden.append(HELD[items])
        asked.append(np.isin(np.arange(64), ids))
        known.append(taught[extra[src, items]])
    ok = np.stack(matches)
    right = ok.all(-1)
    result = {
        "seed": seed,
        "frames": int(record["frames"].sum()),
        "sessions": len(PAIRS),
        "distinct": np.sum(capacity, 0).tolist(),
    }
    for key, mask in (
        ("all", np.ones_like(hidden, dtype=bool)),
        ("held", np.array(hidden)),
    ):
        before, after, random, shifted = right.transpose(1, 0, 2)[:, mask]
        used = np.array(asked) & mask
        result[key] = {
            "n": int(mask.sum()),
            "ordinary": int(before.sum()),
            "revised": int(after.sum()),
            "random": int(random.sum()),
            "shifted": int(shifted.sum()),
            "asked": int(used.sum()),
            "taught": int((used & known).sum()),
            "repaired": int((~before & after).sum()),
            "lost": int((before & ~after).sum()),
            "attributes": ok.transpose(1, 0, 2, 3)[:, mask].sum(1).tolist(),
        }
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    args = parser.parse_args()
    print(json.dumps(detail_score(args.folder), indent=2))
