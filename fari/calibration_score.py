"""Reconstruct every fresh-seed handoff and compare the qualified and unqualified votes."""

import json
import os
from pathlib import Path

import numpy as np

from .calibration import setup, update
from .calibration_stats import interval
from .correction import arguments, restart
from .correction_data import proctor
from .correction_score import verify
from .heritage import compact, token
from .heritage_fit import fit, predict
from .heritage_memory import digest
from .heritage_score import count, exact
from .heritage_world import N
from .speech import require


def batch(states, x):
    return np.stack([predict(st, q) for st, q in zip(states, x, strict=True)])


def pupil(s, y):
    return np.stack(
        [
            fit(x, t, s.order[f])
            for x, t, f in zip(s.teach, y, s.roles[:, 5], strict=True)
        ]
    )


def run(sensors, archive, case, out):
    s, held, seats, flags, y, params = setup(sensors, archive, case)
    stamp = json.loads((out / "receipt.json").read_bytes())
    plan = dict(stamp["plan"])
    pin = digest(compact(plan))
    require(
        len(bytes.fromhex(plan.pop("nonce"))) == 16 and params == plan,
        "wrong configuration",
    )
    proof = stamp["base"]
    obs, prior, _, _, network = verify(s, "natural", out / "baseline", pin, proof)
    history = stamp["history"]
    asked = obs["mask"].any((1, 2))
    require(
        history["consult"]["frames"] == 30 * int(asked.sum())
        and history["teach"]["frames"] == 3 * N
        and history["exam"]["frames"] == history["return"]["frames"] == N,
        "incomplete transport",
    )
    key = digest(compact([pin, proof]))
    binding = token(key, "calibrated", {"consult": history["consult"]}, "learn")
    path = out / "received.npz"
    require(digest(path.read_bytes()) == stamp["received"], "changed record")
    with np.load(path, allow_pickle=False) as raw:
        data = dict(raw)
    for k, v in (
        ("x", s.teach),
        ("exam", s.quiz),
        ("flags", flags * asked[:, None, None]),
        ("readings", y * asked[:, None, None, None]),
    ):
        require(np.array_equal(data[k], v), "changed exercise or reply")
    new, available = update(s, prior, obs, seats, data["flags"], data["readings"])
    require(new.tobytes() == (out / "E").read_bytes(), "unreproducible update")
    e, f = s.roles[:, 4], s.roles[:, 5]
    responses = restart(
        out, binding, "E", e, stamp["E"], np.concatenate([s.teach, s.quiz], axis=1)
    )
    require(
        np.array_equal(responses[:, :48], data["y"])
        and pupil(s, data["y"]).tobytes() == (out / "F").read_bytes(),
        "changed lesson",
    )
    last = restart(out, binding, "F", f, stamp["F"], data["exam"], stamp["probe"])
    require(np.array_equal(last[s.valid], data["final"][s.valid]), "changed successor")
    ignore, _ = update(s, prior, obs, seats, np.ones_like(flags), data["readings"])
    random = np.random.default_rng(77801).permuted(flags, axis=1)
    random_state, _ = update(s, prior, obs, seats, random, data["readings"])

    def teach(state):
        return batch(pupil(s, batch(state, s.teach)), s.quiz)

    gold, _ = proctor(held)
    answers = {
        "before": batch(prior, s.quiz),
        "corrected": responses[:, 48:],
        "successor": last,
        "frozen": teach(prior),
        "three": obs["answers"],
        "ignore_flags": teach(ignore),
        "random_flags": teach(random_state),
    }
    clear = np.array([np.all(w.anchors[:, 0] != w.anchors[:, 1]) for w, _ in held])
    subset = s.valid & clear[:, None]
    scores = {k: exact(v, gold) for k, v in answers.items()}
    stats = {
        k: interval(scores[b], scores[a], subset)
        for k, b, a in [
            ("E", "before", "corrected"),
            ("F", "frozen", "successor"),
            ("vs_three", "three", "successor"),
            ("flags", "ignore_flags", "successor"),
        ]
    }
    repaired = ~scores["before"] & scores["corrected"] & subset
    damaged = scores["before"] & ~scores["corrected"] & subset
    report = {
        "intervals": stats,
        "unambiguous": {},
        "physical": {},
        "word": {},
        "lamps": {},
        "questions": network["questions"] + int(asked.sum()) * 6,
        "frames": network["frames"] + sum(r["frames"] for r in history.values()),
        "sessions": network["sessions"] + sum(r["sessions"] for r in history.values()),
        "changed_worlds": int((new != prior).any((1, 2)).sum()),
        "unavailable_lamps": int((~available & obs["mask"].any(1)).sum()),
        "repaired": int(repaired.sum()),
        "damaged": int(damaged.sum()),
        "retained": count(scores["successor"][repaired]),
        "durable_gain": bool(all(stats[k]["bounds"][0] > 0 for k in ("E", "F"))),
        "flags_helped": bool(stats["flags"]["bounds"][0] > 0),
    }
    for k, hit in scores.items():
        report["unambiguous"][k] = count(hit[subset])
        # Distinct anchors coincide with the canonical codes in the clear subset.
        report["physical"][k] = count((hit & clear[:, None])[s.valid])
        report["word"][k] = count(hit[s.valid])
        report["lamps"][k] = [
            count((answers[k][:, :, j] == gold[:, :, j])[subset]) for j in range(3)
        ]
    return report


if __name__ == "__main__":
    p = arguments(__doc__)
    p.add_argument("--trial", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    a = p.parse_args()
    results = run(a.sensors, a.archive, a.case, a.trial)
    with os.fdopen(
        os.open(a.out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w"
    ) as f:
        json.dump(results, f, indent=2, allow_nan=False)
    print(json.dumps({k: v for k, v in results.items() if k != "lamps"}))
