"""Phase II. Train 23 personal readouts, then stream a factored learned vocabulary."""

import argparse
import hashlib
import json
from pathlib import Path

import numpy as np

from .speech import load, panels, phrase, require
from .transport import circuit

HOLD = (
    ("decline", "pause clarity"),
    ("invite", "tone clarity"),
    ("deliver", "pause clarity"),
    ("dispute", "pause clarity"),
    ("close", "tone clarity"),
)


def withheld(study, y):
    keys = [(study.actions.index(a), study.fields.index(t)) for a, t in HOLD]
    return np.logical_or.reduce([(y == k).all(1) for k in keys])


class Lexicon:
    """Induce an injective prefix table from the old language's surface statistics.

    We impose one action symbol, then one or two topic symbols. Short topics get
    priority by support. Each axis inherits frequent old forms where possible.
    """

    def __init__(self, y, codes):
        self.words = [{}, {}]
        for slot, width in enumerate((11, 32)):
            counts = np.bincount(y[:, slot], minlength=width)
            require(np.all(counts > 0), "a withheld component vanished")
            used = set()
            for rank, k in enumerate(np.argsort(-counts, kind="stable")):
                rows = codes[y[:, slot] == k]
                if slot == 0 or rank < 14:
                    size = 16 if not slot else 14
                    votes = np.bincount(rows[:, slot * 2], minlength=16)
                    word = max(
                        ((i,) for i in range(size) if (i,) not in used),
                        key=lambda w: votes[w[0]],
                    )
                else:
                    votes = np.bincount(rows[:, 1] * 16 + rows[:, 2], minlength=256)
                    word = max(
                        (
                            (i, j)
                            for i in (14, 15)
                            for j in range(16)
                            if (i, j) not in used
                        ),
                        key=lambda w: votes[16 * w[0] + w[1]],
                    )
                self.words[slot][int(k)] = word
                used.add(word)
        self.inverse = [{v: k for k, v in d.items()} for d in self.words]

    def say(self, pair):
        return self.words[0][pair[0]] + self.words[1][pair[1]]

    def hear(self, word):
        return (self.inverse[0][tuple(word[:1])], self.inverse[1][tuple(word[1:])])


def train_readouts(x, y, who, train, n):
    # Class-balancing and personal adaptation are fit using eligible history only.
    require(
        x.ndim == 2
        and np.isfinite(x).all()
        and train.dtype == bool
        and who.shape == train.shape == y.shape == (len(x),)
        and train.any()
        and who.dtype.kind in "iu"
        and ((0 <= who) & (who < 23)).all()
        and y.dtype.kind in "iu"
        and ((0 <= y[train]) & (y[train] < n)).all(),
        "bad readout data",
    )
    mean, scale = x[train].mean(0), np.maximum(x[train].std(0), 1e-5)
    z = np.clip((x - mean) / np.maximum(scale, 1e-5), -5, 5).astype(np.float64)
    z = np.column_stack([z, z * z - 1, np.ones(len(z))])
    support = np.bincount(y[train], minlength=n)
    weights = (support[y[train]] / support.mean()) ** (-0.5)
    features = z[train]
    target = np.eye(n)[y[train]]
    design = features.T * weights
    pooled = np.linalg.solve(
        design @ features + np.eye(z.shape[1]) * 55, design @ target
    )
    residual = target - features @ pooled
    readouts, guess = [], np.zeros(len(x), dtype=int)
    for i in range(23):
        local = who[train] == i
        a = features[local]
        # Shrink a personal residual head toward the common estimate.
        w = pooled + a.T @ np.linalg.solve(
            a @ a.T + np.eye(len(a)) * 500, residual[local]
        )
        guess[who == i] = (z[who == i] @ w).argmax(1)
        readouts.append(w)
    return guess, (mean, scale, np.stack(readouts))


def count_stats(y, pred, who):
    require(
        len(y) > 0 and y.shape == pred.shape == (len(who), 2), "invalid scoring slice"
    )
    right = y == pred
    joint = right.all(1)
    counts = np.bincount(who, minlength=23)
    totals = np.bincount(who, weights=joint, minlength=23)
    ids = np.flatnonzero(counts)
    picks = np.random.default_rng(2404).choice(ids, (5000, len(ids)))
    ci = np.quantile(totals[picks].sum(1) / counts[picks].sum(1), [0.025, 0.975])
    return {
        "n": len(y),
        "speakers": len(ids),
        "correct": int(joint.sum()),
        "joint": float(joint.mean()),
        "action": float(right[:, 0].mean()),
        "topic": float(right[:, 1].mean()),
        "ci": ci.tolist(),
    }


def points(study, sources, guess):
    truth, owners = sources.labels, sources.owners
    mask = withheld(study, truth)
    old = study.table[phrase(sources.codes)[:, None], panels(sources)]
    votes = (old == truth[:, None]).all(-1)
    output = {
        "all": count_stats(truth, guess, owners),
        "withheld": count_stats(truth[mask], guess[mask], owners[mask]),
        "original_on_withheld": float(votes[mask].mean()),
        "original_all": float(votes.mean()),
        "per_combination": {},
    }
    for a, t in HOLD:
        pair = [study.actions.index(a), study.fields.index(t)]
        m = (truth == pair).all(1)
        if m.any():
            output["per_combination"][a + "/" + t] = count_stats(
                truth[m], guess[m], owners[m]
            )
    d, c = (study.actions.index(k) for k in ("dispute", "confirm"))
    output["disputes"] = int((truth[:, 0] == d).sum())
    output["misheard_as_confirm"] = int(((truth[:, 0] == d) & (guess[:, 0] == c)).sum())
    return output


def stream(ch, lex, pred, intended):
    # Neither side can authorize work. Only the sender knows the intended labels.
    wire = lex.say(pred)
    first = ch.send("a", "part", wire[:1])
    partial = lex.inverse[0][ch.read(first).tokens]
    end = ch.send("a", "end", wire[1:], reply_to=first)
    inferred = lex.hear(ch.read(end).tokens)
    require(partial == inferred[0], "provisional reading changed")
    echo = ch.send("b", "echo", list(inferred), reply_to=end)
    if tuple(intended) == ch.read(echo).tokens:
        return inferred, False
    failed = ch.send("a", "refer", [], reply_to=echo)
    question = ch.send("b", "which", [], reply_to=failed)
    repair = ch.send("a", "clarify", [int(x) for x in intended], reply_to=question)
    return ch.read(repair).tokens, True


def run(study, out):
    require(
        not out.resolve().is_relative_to(study.resolve())
        and not any((d / ".git").exists() for d in out.resolve().parents),
        "use private storage outside Git",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    s = load(study)
    y = np.concatenate([v.labels for v in (s.train, s.held, s.late)])
    who = np.concatenate([v.owners for v in (s.train, s.held, s.late)])
    h = np.concatenate(
        [np.load(study / f)["hidden"] for f in ("states.npz", "follow/states.npz")]
    )
    n = len(s.train.labels)
    keep = ~withheld(s, s.train.labels)
    train = np.r_[keep, np.zeros(len(y) - n, dtype=bool)]
    lex = Lexicon(y[train], s.train.codes[keep])
    act, a = train_readouts(h[:, 0, 0], y[:, 0], who, train, 11)
    topic, t = train_readouts(h[:, 1, 1], y[:, 1], who, train, 32)
    predicted = np.column_stack([act, topic])
    words = [lex.say(p) for p in predicted[n:]]
    guess = np.array([lex.hear(word) for word in words])
    require(np.array_equal(guess, predicted[n:]), "lossy grammar")
    np.savez_compressed(
        out / "heads.npz",
        action_mean=a[0],
        action_scale=a[1],
        action_heads=a[2],
        topic_mean=t[0],
        topic_scale=t[1],
        topic_heads=t[2],
        lexicon=json.dumps(lex.words),
    )
    np.savez_compressed(out / "predictions.npz", decoded=guess)
    pin = hashlib.sha256((out / "heads.npz").read_bytes()).hexdigest()
    held = points(s, s.held, guess[: len(s.held.labels)])
    late = points(s, s.late, guess[len(s.held.labels) :])
    # Matched readouts and payload, listener constrained to complete seen meanings.
    # For an unfamiliar combination it selects the closest observed whole word.
    observed = np.unique(y[train], axis=0)
    best = observed[(guess[:, None] != observed).sum(-1).argmin(1)]
    group = withheld(s, s.held.labels)
    holistic = float((best[: len(group)][group] == s.held.labels[group]).all(1).mean())
    agreements, repairs, frames, roots = 0, 0, 0, set()
    for i in range(23):
        with circuit(pin, f"seat-{i}", f"seat-{(i + 1) % 23}") as ch:
            for j in np.flatnonzero(who[n:] == i):
                result, changed = stream(ch, lex, guess[j], y[n + j])
                agreements += int(tuple(y[n + j]) == result)
                repairs += int(changed)
            frames += ch.count
            roots.add(ch.root)
    require(len(roots) == 23 and None not in roots, "missing sessions")
    passed = (
        held["withheld"]["joint"] >= 0.5
        and held["withheld"]["joint"] - holistic >= 0.1
        and agreements == len(guess)
    )
    report = {
        "passed": bool(passed),
        "train": int(train.sum()),
        "excluded": n - int(train.sum()),
        "held": held,
        "late": late,
        "holistic_withheld": holistic,
        "holistic_all": float((best == y[n:]).all(1).mean()),
        "two_symbols": sum(len(x) == 2 for x in words),
        "three_symbols": sum(len(x) == 3 for x in words),
        "wire": {
            "sessions": len(roots),
            "frames": frames,
            "repairs": repairs,
            "matches_after_explicit_repair": agreements,
        },
    }
    (out / "grammar.json").write_text(json.dumps(report, indent=2, allow_nan=False))
    return report


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--study", type=Path, required=True)
    ap.add_argument("--out", type=Path, required=True)
    a = ap.parse_args()
    print(json.dumps(run(a.study, a.out)))


if __name__ == "__main__":
    main()
