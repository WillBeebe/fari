"""Post-gate three-control lamp experiment. Only Fari lessons reach the learner."""

import argparse
import json
import os
from hashlib import sha256
from itertools import combinations
from pathlib import Path

import numpy as np

from .lightbox import observe, worlds
from .lightbox_score import counts, exact, paired_interval, physical
from .speech import require
from .teaching import dispatch, learner, load_table, pin_inputs, unpack

SEED = 451773


def sparse(x, y, query):
    """Choose a small contingency table per output. No task-specific operator."""
    n = x.shape[1]
    require(
        n in (3, 6) and x.shape[0] == y.shape[0] and query.shape[1] == n, "wrong width"
    )
    # Each sensor channel has at most two glyphs. No ordering semantics.
    cols = []
    for column in np.vstack([x, query]).T:
        alphabet, index = np.unique(column, return_inverse=True)
        require(len(alphabet) <= 2, "unexpected sensor alphabet")
        cols.append(index)
    codes = np.array(cols).T
    subsets = [c for m in range(1, 4) for c in combinations(range(n), m)]
    slots = np.zeros((len(subsets), n), dtype=int)
    for i, s in enumerate(subsets):
        slots[i, list(s)] = 2 ** np.arange(len(s))
    ids = codes @ slots.T
    ids += np.arange(len(slots)) * 8
    teach = ids[: len(x)]
    penalties = (slots > 0).sum(1)
    outputs = []
    selected = []
    for target in y.T:
        labels, idx = np.unique(target, return_inverse=True)
        require(len(labels) <= 2, "unexpected outcome alphabet")
        pair_ids = teach * 2 + idx[:, None]
        table = np.bincount(pair_ids.ravel(), minlength=len(slots) * 16).reshape(
            -1, 8, 2
        )
        mistakes = table.min(2).sum(1)
        best = int((mistakes + penalties).argmin())
        votes = table.reshape(-1, 2)[ids[len(x) :, best]]
        votes[votes.sum(1) == 0] = np.bincount(idx, minlength=2)
        outputs.append(labels[votes.argmax(1)])
        selected.append(slots[best] > 0)
    return np.array(outputs).T, np.stack(selected)


def task(seed, double, table, roles):
    a, b, _ = roles
    rng = np.random.default_rng(seed)
    keys = rng.permutation(64)
    x = keys[:, None] >> np.arange(6) & 1
    front = rng.permutation(3)
    rear = 3 + rng.permutation(3)
    third = np.roll([front, rear][double], 1)
    wiring = np.zeros((3, 6), dtype=bool)
    for source in (front, rear, third):
        wiring[np.arange(3), source] = True
    lights = (x @ wiring.T + rng.integers(2, size=(1, 3))) % 2
    emit = table["emissions"]
    A = observe(emit[a], [0, 1, 2], x[:, :3], rng)
    B = observe(emit[b], [3, 4, 5], x[:, 3:], rng)
    la = observe(emit[a], [6, 8], lights[:, [0, 2]], rng)
    lb = observe(emit[b], [7], lights[:, 1:2], rng)
    raw = ((A[:32], la[:32], A[32:]), (B[:32], lb[:32], B[32:]))
    anchor = np.stack([table["anchors"][p, k + 6] for k, p in enumerate((a, b, a))])
    return raw, (
        np.column_stack([la[:, 0], lb[:, 0], la[:, 1]])[32:],
        lights[32:],
        anchor,
        wiring,
    )


def run(sensors, out):
    os.umask(0o077)
    require(
        not any((p / ".git").exists() for p in out.resolve().parents),
        "private output only",
    )
    out.mkdir(parents=True, exist_ok=False)
    table = load_table(sensors)
    roles = list(worlds())
    pin = sha256(pin_inputs(sensors).encode() + Path(__file__).read_bytes()).hexdigest()
    plan = [task(SEED + n, n % 2, table, key)[0] for n, key in enumerate(roles)]
    batches, teach = dispatch(plan, pin)
    observed = [unpack(pair) for pair in batches]
    answers = []
    supports = []
    for (_, _, c), (x, y, q) in zip(roles, observed, strict=True):
        old = learner(table["glyphs"][c], x, y, q)
        changed, support = sparse(x, y, q)
        answers.append(np.stack([old, changed]))
        supports.append(support)
    answers = np.stack(answers)
    stamp = sha256((pin + teach["roots"]).encode() + answers.tobytes()).hexdigest()
    returned, replies = dispatch(answers, stamp, returning=True)
    require(
        all(
            np.array_equal(p, r)
            for p, rs in zip(answers, returned, strict=True)
            for r in rs
        ),
        "split forecast",
    )
    trials = []
    for n, ((x, y, q), (old, new), guess) in enumerate(
        zip(observed, answers, supports, strict=True)
    ):
        expected, (target, truth, anchor, wiring) = task(
            SEED + n, n % 2, table, roles[n]
        )
        require(
            all(
                np.array_equal(u, v)
                for u, v in zip(unpack(expected), (x, y, q), strict=True)
            ),
            "received different words",
        )
        shuffled = np.random.default_rng(60791 + n).permutation(y)
        trials.append(
            {
                "joint": exact(new, target),
                "physical": physical(new, truth, anchor),
                "support": exact(guess, wiring),
                "original": exact(old, target),
                "only_A": exact(sparse(x[:, :3], y, q[:, :3])[0], target),
                "only_B": exact(sparse(x[:, 3:], y, q[:, 3:])[0], target),
                "shuffle": exact(sparse(x, shuffled, q)[0], target),
            }
        )
    data = {k: np.stack([t[k] for t in trials]) for k in trials[0]}
    control = ["original", "only_A", "only_B", "shuffle"]
    diff = np.column_stack([(data["joint"].mean(1) - data[k].mean(1)) for k in control])
    intervals = paired_interval(diff)
    passed = data["joint"].mean() >= 0.5 and min(lo for lo, hi in intervals) > 0.1
    report = {
        "passed": bool(passed),
        "rates": {k: counts(v) for k, v in data.items()},
        "margin_ci95_simultaneous": dict(zip(control, intervals, strict=True)),
        "teach": teach,
        "replies": replies,
        "binding": pin,
        "return_pin": stamp,
    }
    np.savez_compressed(
        out / "observed.npz",
        x=np.stack([v[0] for v in observed]),
        y=np.stack([v[1] for v in observed]),
        queries=np.stack([v[2] for v in observed]),
        answers=answers,
        supports=supports,
    )
    (out / "results.json").write_text(json.dumps(report, indent=2, allow_nan=False))
    print(json.dumps(report))


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--sensors", type=Path, required=True)
    ap.add_argument("--out", type=Path, required=True)
    a = ap.parse_args()
    run(a.sensors, a.out)
