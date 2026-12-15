"""Reconstruct the blinded trial from archived receiver copies. Diagnostic controls are offline."""

import argparse
import json
from collections import Counter
from hashlib import sha256
from pathlib import Path

import numpy as np

from .improv import (
    BUDGET,
    HOME,
    LINKS,
    MENU,
    PAIRS,
    SEATS,
    ask,
    choices,
    counts,
    features,
    guess,
    lesson_data,
    load,
    observations,
    read,
    speak,
)
from .motif import learn
from .soundings import EXAM, TRAIN


def verify(actual, expected):
    if not np.array_equal(actual, expected):
        raise ValueError("archived trial mismatch")


def modality(a, held, keep):
    # Relearn from the same sort of raw observations with one channel removed.
    x = a["raw"].copy()
    y = held.copy()
    x[:, ~keep] = 0
    y[:, ~keep] = 0
    model = {**a, "lo": np.where(keep, a["lo"], 0)}
    # Match the same initialization and row permutation used in the full game.
    model["atoms"] = learn(features(model, x)[a["examples"]], a["initial"])
    return counts(speak(model, x)), counts(speak(model, y))


def score(folder):
    artists, seed, pin = load(folder)
    lessons = read(folder / "lessons.npz")
    exam = read(folder / "exam.npz")
    verify(lessons["pin"], pin)
    verify(
        exam["pin"], sha256(bytes.fromhex(pin) + lessons["roots"].tobytes()).hexdigest()
    )
    for data, frames in ((lessons, 4 * (1 + 2 * BUDGET)), (exam, 6)):
        verify(data["links"], LINKS)
        verify(data["frames"], np.full(len(PAIRS), frames))
        verify(len(set(data["roots"])), len(PAIRS))
    starts = read(folder / "starts.npz")
    held = [observations(seed, i, True) for i in range(SEATS)]
    views = [features(a, y) for a, y in zip(artists, held, strict=True)]
    train_counts = []
    tests = []
    lengths = Counter()
    unique = []
    inventory = []
    baselines = []
    for i, a in enumerate(artists):
        a.update(initial=starts["initial"][i], examples=starts["examples"][i])
        raw = observations(seed, i)
        verify(raw, a["raw"])
        verify(learn(features(a, raw)[a["examples"]], a["initial"]), a["atoms"])
        train = speak(a, raw)
        test = speak(a, held[i])
        verify(counts(test), counts([word[::-1] for word in test]))
        train_counts.append(counts(train))
        tests.append(counts(test))
        lengths.update(map(len, test))
        unique.append(len(set(tuple(sorted(w)) for w in train + test)))
        inventory.append(len({x for word in train for x in word}))
        baselines.append(
            [
                modality(a, held[i], mask)
                for mask in (np.arange(88) < 16, np.arange(88) >= 16)
            ]
        )
    success = []
    new = []
    within = []
    for k, (src, dst) in enumerate(LINKS):
        order, options = choices(seed, src, dst)
        label = (options == order[:, None]).argmax(axis=1)
        verify(options[np.arange(len(order)), label], order)
        verify(np.sort(order), np.arange(len(EXAM)))
        ix = np.random.default_rng([seed, src, dst, 23]).permutation(len(TRAIN))[:MENU]
        menu = train_counts[src][ix]
        verify(lessons["menu"][k], menu)
        chosen = []
        for _ in range(BUDGET):
            chosen.append(ask(menu, chosen))
        verify(lessons["asked"][k], np.stack((chosen, np.arange(BUDGET))))
        verify(lessons["reply"][k], artists[src]["raw"][ix[lessons["asked"][k]]])
        test = tests[src][order]
        verify(exam["heard"][k], test)
        candidates = views[dst][options]
        scores = {}
        for arm, name in enumerate(("curious", "random")):
            x, y = lesson_data(lessons, k, arm, artists[dst])
            predicted = guess(x, y, test, candidates)
            verify(exam["answers"][k, arm], predicted)
            scores[name] = predicted == label
            for n in (4, 8, 12):
                scores[name + str(n)] = guess(x[:n], y[:n], test, candidates) == label
        x, y = lesson_data(lessons, k, 0, artists[dst])
        scores["shifted"] = guess(x, np.roll(y, 1, axis=0), test, candidates) == label
        # One-hot length preserves all length information and no glyph identities.
        length = np.eye(16)
        scores["length"] = (
            guess(length[x.sum(1)], y, length[test.sum(1)], candidates) == label
        )
        neighbor = next(
            i for i in range(SEATS) if i not in (src, dst) and HOME[i] == HOME[src]
        )
        scores["other"] = guess(x, y, tests[neighbor][order], candidates) == label
        for name, (train, test_alt) in zip(
            ("image", "sound"), baselines[src], strict=True
        ):
            m = train[ix]
            probe = []
            for _ in range(BUDGET):
                probe.append(ask(m, probe))
            # Only speaker production is restricted. Replies and options stay complete.
            alt = features(artists[dst], artists[src]["raw"][ix[probe]])
            scores[name] = guess(m[probe], alt, test_alt[order], candidates) == label
        new.append(~(test[:, None] == x[None]).all(2).any(1))
        within.append(HOME[src] == HOME[dst])
        success.append(scores)
    results = {name: np.stack([r[name] for r in success]) for name in success[0]}
    who = np.array(within)
    unseen = np.array(new)
    live = results["curious"]
    worst = int(live.sum(1).argmin())
    return {
        "seed": seed,
        "n": live.size,
        "scores": {key: int(values.sum()) for key, values in results.items()},
        "within": [int(live[who].sum()), int(live[who].size)],
        "across": [int(live[~who].sum()), int(live[~who].size)],
        "novel": [int(live[unseen].sum()), int(unseen.sum())],
        "repeat": [int(live[~unseen].sum()), int((~unseen).sum())],
        "worst": [*LINKS[worst], int(live[worst].sum()), len(EXAM)],
        "lengths": dict(sorted(lengths.items())),
        "unique": unique,
        "inventory": inventory,
        "frames": int(lessons["frames"].sum() + exam["frames"].sum()),
        "sessions": int(len(PAIRS) * 2),
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    args = parser.parse_args()
    print(json.dumps(score(args.folder), indent=2))
