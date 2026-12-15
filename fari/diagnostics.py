"""Exploratory offline controls. Uses invented clean sensors and optional saved lessons."""

import argparse
import json
from pathlib import Path

import numpy as np

from .lesson import synthetic
from .lightbox import worlds
from .lightbox_score import counts, exact
from .rewire import SEED as REWIRED
from .rewire import sparse, task
from .teaching import SEED, learner, load_table, prepare, unpack


def controls(sensors=None, archive=None):
    # The same seeds and splits, with deterministic injective sensors and one-hot IDs.
    clean = synthetic()
    table = load_table(sensors) if sensors else None
    data = {}
    if archive:
        with np.load(archive / "received.npz", allow_pickle=False) as blob:
            data = dict(blob)
    results = []
    for n, roles in enumerate(worlds()):
        checks = {}
        for name, (batch, (gold, *_)) in [
            ("first", prepare(clean, (0, 1, 2), SEED + n)),
            ("changed", task(REWIRED + n, n % 2, clean, (0, 1, 2))),
        ]:
            x, y, q = unpack(batch)
            checks[name + "_clean_pair"] = exact(learner(np.eye(16), x, y, q), gold)
            checks[name + "_clean_sparse"] = exact(sparse(x, y, q)[0], gold)
        if table and data:
            expected, (gold, *_) = prepare(table, roles, SEED + n)
            observed = tuple(data[f"block{i}"][n] for i in range(3))
            for a, b in zip(observed, unpack(expected), strict=True):
                np.testing.assert_array_equal(a, b)
            checks["first_replayed_sparse"] = exact(sparse(*observed)[0], gold)
        results.append(checks)
    return {k: counts(np.stack([r[k] for r in results])) for k in results[0]}


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--sensors", type=Path)
    ap.add_argument("--archive", type=Path)
    args = ap.parse_args()
    if bool(args.sensors) != bool(args.archive):
        ap.error("supply both --archive and --sensors, or neither")
    print(json.dumps(controls(args.sensors, args.archive), indent=2))
