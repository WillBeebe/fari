"""Validate and measure a closed Phase VI archive. Never uses live Comlink or providers."""

import argparse
import json
import os
from pathlib import Path

import numpy as np

from .heritage import ARMS, STAGES, compact, schedule, settings
from .heritage_fit import fit, predict
from .heritage_memory import digest, recall
from .heritage_stats import summarize
from .heritage_world import SEED, N, alphabets, encode, flip, preferences, roster, world
from .lightbox_score import physical
from .speech import require


def exact(a, b):
    return (a == b).all(-1)


def count(mask):
    return {
        "hits": int(mask.sum()),
        "total": int(mask.size),
        "rate": float(mask.mean()) if mask.size else None,
    }


def load_arm(path, arm, binding, receipt, roles, blocks, y, order):
    n = len(roles)
    sessions = receipt["sessions"]
    expected = {"C": 4, "D": 3, "E": 3}
    for s in STAGES:
        expected["ask-" + s] = 2
        expected["reply-" + s] = 1
    require(set(sessions) == set(expected), "missing sessions")
    for k, multiple in expected.items():
        row = sessions[k]
        calls = (253 if k in STAGES else 23) if n == N else (2 if k == "C" else 1)
        require(
            row["frames"] == multiple * n
            and row["sessions"] == calls
            and len(bytes.fromhex(row["roots"])) == 32,
            "wrong transport counts",
        )
    data = path / "received.npz"
    require(digest(data.read_bytes()) == receipt["received"], "changed archive")
    with np.load(data, allow_pickle=False) as raw:
        arr = dict(raw)
    require(
        all(v.dtype == np.uint8 and np.all(v < 16) for v in arr.values()),
        "invalid words",
    )
    require(np.array_equal(blocks[3], arr["exam"]), "different exam")
    for j, s in enumerate(STAGES):
        x = arr[s + "_x"]
        seats = roles[:, 2 + j]
        require(
            np.array_equal(x, blocks[j]) and np.array_equal(arr[s + "_y"], y),
            "replayed or mismatched examples",
        )
        stamp = json.loads((path / (s + ".json")).read_bytes())
        require(receipt["states"][s] == stamp, "changed receipt")
        q = np.concatenate([blocks[j + 1], blocks[3]], axis=1) if j < 2 else blocks[3]
        preds = recall(path / s, binding, s, arm, seats, stamp, q)
        require(np.array_equal(preds[:, -64:], arr[s]), "changed forecasts")
        states = np.stack(
            [fit(u, v, order[r]) for u, v, r in zip(x, y, seats, strict=True)]
        )
        require(
            states.tobytes() == (path / s).read_bytes(), "non-reproducible learning"
        )
        if j < 2:
            y = preds[:, :48]
    return arr


def offline(w, data, n, order):
    # Refit both downstream learners. No current exam labels enter these fits.
    rng = np.random.default_rng([SEED + n, 12])
    xd, xe, q = (data[k][n] for k in ("D_x", "E_x", "exam"))
    yd, ye = (data[k][n] for k in ("D_y", "E_y"))

    def final(z):
        return predict(fit(xe, z, order[2]), q)

    def relay(z):
        return final(predict(fit(xd, z, order[1]), xe))

    def full(x, y, orders):
        answers = {}
        for s, query, rank in zip(STAGES, (xd, xe, q), orders, strict=True):
            st = fit(x, y, rank)
            answers[s] = predict(st, q)
            x, y = query, predict(st, query)
        return answers

    other = encode(w.lamp, w.oracle(other=True)[48:96])
    clean = full(w.x[w.first], encode(w.lamp, w.oracle()[:48]), order)
    plain = full(data["C_x"][n], data["C_y"][n], np.tile(np.arange(16), (3, 1)))
    return {
        "shuffled": relay(rng.permutation(yd)),
        "shuffled_last": final(rng.permutation(ye)),
        "unrelated": relay(other),
        "empty": encode(w.lamp, rng.integers(2, size=(64, 3))),
        "fixed_E": plain["E"],
        **{"clean_" + k: v for k, v in clean.items()},
    }


def fidelity(earlier, later, gold):
    right = exact(earlier, gold)
    same = exact(earlier, later)
    return {
        "agreement": count(same),
        "retained_correct": count(same[right]),
        "copied_error": count(same[~right]),
        "repaired_error": count(exact(later, gold)[~right]),
    }


def run(sensors, root):
    n = N if sensors is not None else 1
    params = settings(sensors, n)
    receipt = json.loads((root / "receipt.json").read_bytes())
    binding = digest(compact(params))
    require(
        receipt["params"] == params and receipt["binding"] == binding,
        "incompatible run",
    )
    roles = roster()[:n]
    table = alphabets(sensors)
    order = preferences(table)
    blocks, labels = schedule(table, roles)
    original, changed = [
        load_arm(
            root / arm, arm, binding, receipt["arms"][arm], roles, blocks, y, order
        )
        for arm, y in zip(ARMS, labels, strict=True)
    ]
    sessions = [v for arm in ARMS for v in receipt["arms"][arm]["sessions"].values()]
    require(len({v["roots"] for v in sessions}) == len(sessions), "repeated root group")
    worlds = [world(table, row, i) for i, row in enumerate(roles)]
    truth = [w.oracle()[-64:] for w in worlds]
    gold = np.stack(
        [encode(w.lamp, bits) for w, bits in zip(worlds, truth, strict=True)]
    )
    base = [offline(w, original, i, order[roles[i, 2:]]) for i, w in enumerate(worlds)]
    answers = {s: original[s] for s in STAGES}
    answers.update({k: np.stack([v[k] for v in base]) for k in base[0]})
    scores = {k: exact(v, gold) for k, v in answers.items()}
    fliprates = {}
    phys = {}
    for stage in STAGES:
        expected = np.stack(
            [flip(answers[stage][i], w.lamp, w.position) for i, w in enumerate(worlds)]
        )
        fliprates[stage] = count(exact(changed[stage], expected))
        phys[stage] = count(
            np.stack(
                [
                    physical(original[stage][i], truth[i], w.anchors)
                    for i, w in enumerate(worlds)
                ]
            )
        )
    retention = {
        a + b: fidelity(original[a], original[b], gold) for a, b in ("CD", "DE", "CE")
    }
    results = {
        "study": params,
        "received": {k: count(v) for k, v in scores.items()},
        "physical": phys,
        "one_column_response": fliprates,
        "retention": retention,
        "fixed_order_agreement": count(exact(answers["E"], answers["fixed_E"])),
        "worlds_with_perfect_CE_agreement": int(
            exact(answers["C"], answers["E"]).all(1).sum()
        ),
        "frames": sum(row["frames"] for row in sessions),
        "sessions": sum(row["sessions"] for row in sessions),
        "changed_E_vs_original_gold": count(exact(changed["E"], gold)),
        "collapsed_output_worlds": sum(
            int(np.any(w.anchors[:, 0] == w.anchors[:, 1])) for w in worlds
        ),
    }
    if n == N:
        controls = ("shuffled", "unrelated", "empty")
        stats = summarize({k: scores[k] for k in (*STAGES, *controls)}, roles)
        results["stats"] = stats
        results["passed"] = bool(
            stats["rates"]["E"] >= 0.50
            and retention["CE"]["agreement"]["rate"] >= 0.80
            and min(stats["simultaneous"][k][0] for k in controls) > 0.15
            and fliprates["E"]["rate"] >= 0.80
        )
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", required=True, type=Path)
    parser.add_argument("--sensors", type=Path)
    parser.add_argument("--out", type=Path)
    a = parser.parse_args()
    results = run(a.sensors, a.archive)
    if a.out:
        with os.fdopen(
            os.open(a.out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w"
        ) as f:
            json.dump(results, f, indent=2, allow_nan=False)
    print(json.dumps(results, allow_nan=False))
