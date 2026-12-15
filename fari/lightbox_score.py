"""Offline scoring only after both teachers have received the forecasts."""

import argparse
import json
from hashlib import sha256
from itertools import product
from pathlib import Path

import numpy as np

from .lightbox import worlds
from .speech import N, require
from .teaching import SEED, SPLIT, learner, load_table, prepare, unpack

CONTROLS = ["only_A", "only_B", "shuffle_lesson", "shuffle_B"]


def exact(a, b):
    return (a == b).all(1)


def counts(x):
    return {
        "hits": int(x.sum()),
        "total": x.size,
        "rate": float(x.mean()) if x.size else None,
    }


def physical(pred, bits, anchors):
    # Two states with the same local symbol cannot identify a unique physical reading.
    match = pred[:, :, None] == anchors[None, :, :]
    return (match.sum(2) == 1).all(1) & exact(match.argmax(2), bits)


def missing(x, y, t):
    """One panel, with knowledge of how the held-out split was constructed."""
    options = list(product(*(np.unique(col) for col in y.T)))
    predictions = []
    for q in t:
        used = set(map(tuple, y[(x == q).all(1)]))
        predictions.append(next((v for v in options if v not in used), options[0]))
    return np.asarray(predictions)


def contrasts(glyphs, x, y, t, rng):
    shuffled = t.copy()
    shuffled[:, 3:] = rng.permutation(shuffled[:, 3:])
    # Negative controls include the full demonstration outputs even for one view.
    guesses = {
        "only_A": learner(glyphs, x[:, :3], y, t[:, :3]),
        "only_B": learner(glyphs, x[:, 3:], y, t[:, 3:]),
        "shuffle_lesson": learner(glyphs, x, rng.permutation(y), t),
        "shuffle_B": learner(glyphs, x, y, shuffled),
        "additive": learner(glyphs, x, y, t, degree=1),
        "one_hot": learner(np.eye(16), x, y, t),
        "random_receiver": learner(glyphs[rng.permutation(16)], x, y, t),
        "order_only": y.copy(),
        "missing_A": missing(x[:, :3], y, t[:, :3]),
        "missing_B": missing(x[:, 3:], y, t[:, 3:]),
    }
    # Relabel every feature independently with a fixed bijection per column.
    random = np.vstack([x, t])
    for k in range(random.shape[1]):
        random[:, k] = rng.permutation(16)[random[:, k]]
    guesses["random_teacher_ids"] = learner(glyphs, random[:SPLIT], y, random[SPLIT:])
    return guesses


def paired_interval(v):
    # Each draw keeps 32 test rows and all paired predictions from the same world.
    rng = np.random.default_rng(80351)
    weights = rng.multinomial(len(v), np.full(len(v), 1 / len(v)), size=10000)
    draws = weights @ v / len(v)
    alpha = 0.025 / len(CONTROLS)
    return np.quantile(draws, [alpha, 1 - alpha], axis=0).T.tolist()


def run(sensors, archive):
    from .eliminate import predict as solve

    path = archive / "received.npz"
    stamp = json.loads((archive / "receipt.json").read_text())
    require(
        stamp["sensors"] == sha256(sensors.read_bytes()).hexdigest()
        and stamp["received"] == sha256(path.read_bytes()).hexdigest(),
        "archive changed",
    )
    table = load_table(sensors)
    with np.load(path, allow_pickle=False) as blobs:
        X, Y, T = (blobs[f"block{i}"] for i in range(3))
        predictions = blobs["predictions"]
    roster = np.array(list(worlds()))
    require(
        len(predictions) == len(roster)
        and sha256(predictions.tobytes()).hexdigest() == stamp["forecast"],
        "wrong forecasts",
    )
    scores = []
    forced = []
    valid = []
    for n, (a, b, c) in enumerate(roster):
        transmitted, (target, bits, atlas, _, _) = prepare(table, (a, b, c), SEED + n)
        x, y, t, p = X[n], Y[n], T[n], predictions[n]
        require(
            all(
                np.array_equal(u, v)
                for u, v in zip(unpack(transmitted), (x, y, t), strict=True)
            ),
            "different transmitted symbols",
        )
        glyphs = table["glyphs"][c]
        require(np.array_equal(learner(glyphs, x, y, t), p), "different forecast")
        other = contrasts(glyphs, x, y, t, np.random.default_rng(SEED + 9000 + n))
        # Give this blind control even the scorer's two possible anchor codes
        # per lamp, without any lessons or examples pairing codes to events.
        bits0 = np.random.default_rng(901025 + n).integers(2, size=t[:, :3].shape)
        other["no_lesson_oracle_alphabet"] = atlas[np.arange(3), bits0]
        latin, mask, ok = solve(x, y, t)
        require(mask.shape == (len(target),), "wrong split baseline mask")
        forced.append(mask)
        valid.append(ok)
        readings = {
            "joint": exact(p, target),
            "physical": physical(p, bits, atlas),
            "elimination": exact(latin, target),
            "word_seen": np.any((t[:, None] == x[None]).all(-1), axis=1),
        }
        readings.update({k: exact(v, target) for k, v in other.items()})
        for name in ("one_hot", "random_teacher_ids", "random_receiver"):
            readings[name + "_agrees"] = exact(other[name], p)
        scores.append(readings)

    entries = {k: np.stack([r[k] for r in scores]) for k in scores[0]}
    rates = {k: counts(v) for k, v in entries.items()}
    delta = (
        entries["joint"].mean(1)[:, None]
        - np.array([entries[k].mean(1) for k in CONTROLS]).T
    )
    intervals = paired_interval(delta)
    others = np.array(valid, dtype=bool)[:, None] & ~np.stack(forced)
    affected = np.array(
        [entries["joint"][np.all(roster != s, axis=1)].mean() for s in range(N)]
    )
    learners = [float(entries["joint"][roster[:, 2] == i].mean()) for i in range(N)]
    gain = rates["joint"]["rate"] - rates["elimination"]["rate"]
    return {
        "passed": bool(
            rates["joint"]["rate"] >= 0.6
            and min(lo for lo, hi in intervals) > 0.15
            and gain > 0
        ),
        "seed": SEED,
        "worlds": len(roster),
        "rates": rates,
        "uniform_guess": 0.125,
        "margin_ci95_simultaneous": dict(zip(CONTROLS, intervals, strict=True)),
        "exact_layout_worlds": int(sum(valid)),
        "forced_on_valid": int((np.stack(forced) & np.array(valid)[:, None]).sum()),
        "unforced": {k: counts(entries[k][others]) for k in ("joint", "elimination")},
        "held_words_absent": counts(entries["joint"][~entries["word_seen"]]),
        "accuracy_without_one_agent": [float(affected.min()), float(affected.max())],
        "learner_range": [min(learners), max(learners)],
        "by_learner": learners,
        "wire": {name: stamp[name] for name in ("teach", "replies")},
    }


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    for flag in ("sensors", "archive", "out"):
        ap.add_argument("--" + flag, type=Path, required=True)
    a = ap.parse_args()
    results = run(a.sensors, a.archive)
    with a.out.open("x") as f:
        json.dump(results, f, allow_nan=False, indent=2)
    print(json.dumps({k: v for k, v in results.items() if k != "by_learner"}))
