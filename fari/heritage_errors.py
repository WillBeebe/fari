"""Post-hoc error controls. Compare direct observation with inheriting a forecast."""

import argparse
import json
from pathlib import Path

import numpy as np

from .heritage import compact, settings
from .heritage_fit import fit, predict
from .heritage_memory import digest
from .heritage_score import count, exact, fidelity
from .heritage_world import (
    BITS,
    INPUTS,
    N,
    alphabets,
    encode,
    preferences,
    roster,
    world,
)
from .lightbox import observe
from .speech import require


def run(sensors, archive):
    receipt = json.loads((archive / "receipt.json").read_bytes())
    path = archive / "original" / "received.npz"
    require(
        digest(path.read_bytes()) == receipt["arms"]["original"]["received"]
        and digest(compact(settings(sensors, N))) == receipt["binding"],
        "different run",
    )
    with np.load(path, allow_pickle=False) as raw:
        c, e = raw["C"], raw["E"]
    table = alphabets(sensors)
    orders = preferences(table)
    gold = []
    clean = []
    noisy = []
    absent = []
    for n, r in enumerate(roster()):
        a, b, _, d, seat = r
        w = world(table, r, n)
        rng = np.random.default_rng(761000 + n)
        ids = w.index[48:96]
        xd = w.x[ids]
        truth = w.oracle()
        yd = encode(w.lamp, truth[48:96])
        xe = w.x[w.index[96:144]]
        q = w.x[w.index[144:]]
        gold.append(encode(w.lamp, truth[144:]))

        def transmit(x, y, xe=xe, q=q, d=d, seat=seat):
            # Replace C->D, then refit E from this new D on unchanged E queries.
            taught = predict(fit(x, y, orders[d]), xe)
            return predict(fit(xe, taught, orders[seat]), q)

        clean.append(transmit(xd, yd))
        # A counterfactual return of A/B on the D set only. New sensor errors
        # can collide with exam words. Compare on the same uncollided subset.
        fresh = np.column_stack(
            [
                observe(table["emissions"][s], group, BITS[ids, 4 * j : 4 * j + 4], rng)
                for j, (s, group) in enumerate(zip((a, b), INPUTS, strict=True))
            ]
        ).astype(np.uint8)
        labels = np.column_stack(
            [
                observe(table["emissions"][s], [6 + j], truth[48:96, j : j + 1], rng)
                for j, s in enumerate((a, b, a))
            ]
        )
        noisy.append(transmit(fresh, labels))
        absent.append(~(q[:, None, :] == fresh[None, :, :]).all(-1).any(1))
    mask = np.stack(absent)
    target = np.stack(gold)[mask]
    report = {"exam_subset": count(mask)}
    for k, v in {
        "inherited": e,
        "independent_noisy": noisy,
        "independent_clean": clean,
    }.items():
        guessed = np.asarray(v)[mask]
        report[k] = {
            "exact": count(exact(guessed, target)),
            **fidelity(c[mask], guessed, target),
        }
    same = exact(e[mask], np.stack(noisy)[mask])
    original = exact(e[mask], target)
    report["independent_check"] = {
        "coverage": count(same),
        "accurate_on_agreement": count(original[same]),
        "accurate_on_disagreement": count(original[~same]),
        "flagged_fraction_of_errors": count(~same[~original]),
    }
    return report


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--sensors", required=True, type=Path)
    p.add_argument("--archive", required=True, type=Path)
    a = p.parse_args()
    print(json.dumps(run(a.sensors, a.archive), indent=2))
