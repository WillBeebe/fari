"""Closeout of a Phase VII run. Verify every state and reply before aggregate scoring."""

import json
import os
from pathlib import Path

import numpy as np

from .correction import arguments, implementation, restart
from .correction_data import ARMS, prepare, proctor
from .heritage import compact, token
from .heritage_fit import fit, predict
from .heritage_memory import digest
from .heritage_score import count, exact
from .heritage_world import N
from .lightbox_score import physical
from .revision import revise
from .revision_stats import compare
from .speech import require


def check_transport(history, n, asked, echo):
    expected = {
        "scout": {"say": 3 * n, "which": asked, "clarify": asked},
        "checks": {
            "say": 6 * asked,
            "echo": 3 * asked,
            "which": 3 * asked,
            "clarify": 3 * asked,
        },
        "teach": {"teach": 3 * n},
        "exam": {"say": n},
        "return": {"say": n},
    }
    if echo:
        expected["relay"] = {"say": 4 * asked, "teach": 2 * asked}
    require(set(history) == set(expected), "missing stage")
    for stage, counts in expected.items():
        log = history[stage]
        require(
            log["frames"] == sum(counts.values())
            and len(bytes.fromhex(log["roots"])) == 32,
            "frame count",
        )
        if stage != "teach":
            require(
                log["kinds"] == {k: v for k, v in counts.items() if v},
                "inconsistent kinds",
            )
        require((log["sessions"] > 0) == bool(log["frames"]), "missing session")
    return {
        "questions": 4 * asked,
        **{k: sum(v[k] for v in history.values()) for k in ("frames", "sessions")},
    }


def verify(s, arm, path, pin, manifest):
    r = s.roles
    n = len(r)
    require(
        (path / "complete.json").read_bytes() == compact(manifest)
        and digest((path / "evidence.npz").read_bytes()) == manifest["evidence"],
        "changed archive",
    )
    with np.load(path / "evidence.npz", allow_pickle=False) as raw:
        a = dict(raw)
    history = manifest["history"]
    prefix = {k: v for k, v in history.items() if k in ("scout", "checks", "relay")}
    binding = token(pin, arm, prefix, "learn")
    require(binding == manifest["binding"], "stage binding")
    (_, dy), (prior, pre) = s.origins[ARMS[arm]]
    scout = s.misleading if arm == "misleading" else s.witnesses[:, 0]
    for k, v in (
        ("x", s.audit),
        ("tx", s.teach),
        ("q", s.quiz),
        ("valid", s.valid),
        ("scout", scout),
    ):
        require(a[k].dtype == v.dtype and np.array_equal(a[k], v), "changed exercises")
    mask = (pre != scout).astype(np.uint8)
    asked = mask.any((1, 2))
    require(np.array_equal(a["mask"], mask), "inconsistent question")
    network = check_transport(history, n, int(asked.sum()), arm == "echo")
    origins = r[:, [3, 6, 7, 8]].copy()
    reports = np.stack([dy, scout, s.witnesses[:, 1], s.witnesses[:, 2]], axis=1)
    if arm == "echo":
        origins[:, 2:] = origins[:, 1:2]
        reports[:, 2:] = reports[:, 1:2]
    origins[~asked] = 255
    reports[~asked] = 0
    require(
        np.array_equal(a["roots"], origins) and np.array_equal(a["reports"], reports),
        "unexpected evidence",
    )
    after = prior.copy()
    changes = np.zeros((n, 3), dtype=bool)
    for i in np.flatnonzero(asked):
        args = (prior[i], s.audit[i], mask[i], r[i, 3])
        order = s.order[r[i, 4]]
        after[i], changes[i] = revise(*args, origins[i], reports[i], order)
        # Keep the very same answers, but label H and I as copies of G.
        shared = np.array([r[i, 3], r[i, 6], r[i, 6], r[i, 6]])
        unchanged, edited = revise(*args, shared, reports[i], order)
        require(
            not edited.any() and np.array_equal(unchanged, prior[i]),
            "counted shared evidence",
        )
    require(
        np.array_equal(changes, a["revised"])
        and after.tobytes() == (path / "E").read_bytes(),
        "different edit",
    )
    # A fresh process receives only E's bytes and unlabeled exercises.
    y = restart(
        path,
        binding,
        "E",
        r[:, 4],
        manifest["E"],
        np.concatenate([s.teach, s.quiz], axis=1),
    )
    require(np.array_equal(y[:, :48], a["ty"]), "different transmitted lesson")
    f = np.stack([fit(s.teach[i], a["ty"][i], s.order[r[i, 5]]) for i in range(n)])
    require(f.tobytes() == (path / "F").read_bytes(), "different successor")
    pred = restart(
        path, binding, "F", r[:, 5], manifest["F"], s.quiz, manifest["probe"]
    )
    require(
        np.array_equal(pred[s.valid], a["answers"][s.valid]), "different test replies"
    )
    return a, prior, after, y[:, 48:], network


def controls(s, i, prior, scout, ty):
    """Same lesson budget for F. Compare with no edit, deference, and unrestricted refitting."""
    x, t, q = s.audit[i], s.teach[i], s.quiz[i]
    order = s.order[s.roles[i, 4]]
    f_order = s.order[s.roles[i, 5]]

    def successor(labels):
        return predict(fit(t, labels, f_order), q)

    def passed_on(target):
        return successor(predict(fit(x, target, order), t))

    # For the repeated-source condition the two absent independent readings
    # are a hypothetical extra experiment, never received by the live student.
    h, j = s.witnesses[i, 1:]
    majority = np.where(h == j, h, scout)
    return {
        "before": predict(prior, q),
        "frozen": successor(predict(prior, t)),
        "scout": passed_on(scout),
        "refit": passed_on(majority),
        "shuffled": successor(np.random.default_rng(71719 + i).permutation(ty)),
    }


def evaluate(s, held, gold, truth, verified):
    a, prior, _after, reopened, network = verified
    valid = s.valid
    c = [controls(s, i, prior[i], a["scout"][i], a["ty"][i]) for i in range(len(prior))]
    forecasts = {k: np.stack([row[k] for row in c]) for k in c[0]}
    forecasts.update(corrected=reopened, successor=a["answers"])
    scores = {k: exact(v, gold) for k, v in forecasts.items()}
    if len(prior) == N:
        stats = compare(
            {k: v for k, v in scores.items() if k != "refit"}, s.roles, valid
        )
    else:
        stats = {"rates": {}}
    stats["rates"]["refit"] = float(
        ((scores["refit"] & valid).sum(1) / valid.sum(1)).mean()
    )
    for k, v in scores.items():
        stats["rates"].setdefault(k, float(v[valid].mean()))
    first, second, last = [scores[k] for k in ("before", "corrected", "successor")]
    repaired = ~first & second & valid
    regress = first & ~second & valid
    auth = {}
    for k in ("before", "corrected", "successor"):
        unique = np.stack(
            [
                physical(forecasts[k][i], truth[i], w.anchors)
                for i, (w, _) in enumerate(held)
            ]
        )
        auth[k] = count(unique[valid])
    clear = np.array([np.all(w.anchors[:, 0] != w.anchors[:, 1]) for w, _ in held])
    by_anchor = {}
    for group, rows in (("unique", clear), ("ambiguous", ~clear)):
        active = valid & rows[:, None]
        by_anchor[group] = {
            "worlds": int(rows.sum()),
            "cells": int(active.sum()),
            "repairs": int((active & repaired).sum()),
            "regressions": int((active & regress).sum()),
        }
    flipped = np.array([a["revised"][i, w.position] for i, (w, _) in enumerate(held)])
    return {
        "by_anchor": by_anchor,
        "network": network,
        "worlds_asked": int(a["mask"].any((1, 2)).sum()),
        "worlds_changed": int(a["revised"].any(1).sum()),
        "changed_lamps": int(a["revised"].sum()),
        "designated_lamp_changed": count(flipped),
        "stats": stats,
        "pooled": {k: count(v[valid]) for k, v in scores.items()},
        "physical": auth,
        "repaired": count(second[valid & ~first]),
        "damaged": count(~second[valid & first]),
        "retained_repairs": count(last[repaired]),
        "copied_regressions": count(~last[regress]),
        "successor_agreement": count(exact(reopened, a["answers"])[valid]),
        "worlds_refit_differs": int(
            (~exact(forecasts["refit"], forecasts["successor"]) & valid).any(1).sum()
        ),
        "by_world": {k: (v & valid).sum(axis=1).tolist() for k, v in scores.items()},
    }


def run(sensors, archive, case, trial):
    s, held = prepare(sensors, archive, case)
    plan = json.loads((trial / "plan.json").read_bytes())
    receipt = json.loads((trial / "receipt.json").read_bytes())
    require(
        plan["source"] == implementation()
        and plan["parent"] == s.binding
        and plan["worlds"] == len(s.roles)
        and receipt["pin"] == digest(compact(plan))
        and set(receipt["arms"]) == set(ARMS),
        "wrong study",
    )
    verified = {
        k: verify(s, k, trial / k, receipt["pin"], receipt["arms"][k]) for k in ARMS
    }
    require(
        np.array_equal(verified["echo"][1], verified["echo"][2]), "echo changed memory"
    )
    echo = verified["echo"][0]
    original = verified["inverted"][0]
    for key in ("x", "scout", "mask", "tx", "q"):
        require(np.array_equal(echo[key], original[key]), "unmatched echo")
    frozen = np.stack(
        [
            controls(s, i, st, original["scout"][i], original["ty"][i])["frozen"]
            for i, st in enumerate(verified["inverted"][1])
        ]
    )
    require(np.array_equal(frozen[s.valid], echo["answers"][s.valid]), "echo changed F")
    gold, truth = proctor(held)
    result = {k: evaluate(s, held, gold, truth, v) for k, v in verified.items()}
    report = {
        "arms": result,
        "sizes": s.valid.sum(1).tolist(),
        "pin": receipt["pin"],
        "network": {
            k: sum(v["network"][k] for v in result.values())
            for k in ("frames", "sessions", "questions")
        },
    }
    if len(s.roles) == N:
        gates = {}
        for k, minimum in (("natural", 0.0), ("inverted", 0.2)):
            entry = result[k]
            limits = entry["stats"]["intervals"]
            gates[k] = (
                all(
                    limits[z][0] > minimum
                    for z in ("corrected-before", "successor-frozen")
                )
                and (entry["retained_repairs"]["rate"] or 0) >= 0.85
            )
        gates["echo"] = result["echo"]["changed_lamps"] == 0
        report.update(gates=gates, passed=all(gates.values()))
    return report


if __name__ == "__main__":
    p = arguments(__doc__)
    p.add_argument("--trial", required=True, type=Path)
    p.add_argument("--out", required=True)
    args = p.parse_args()
    report = run(args.sensors, args.archive, args.case, args.trial)
    with os.fdopen(
        os.open(args.out, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w"
    ) as f:
        json.dump(report, f, indent=2, allow_nan=False)
    print(json.dumps({k: v for k, v in report.items() if k not in ("arms", "sizes")}))
    for name, value in report["arms"].items():
        print(name, value["stats"]["rates"])
