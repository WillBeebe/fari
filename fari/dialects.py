"""Offline Phase III. Learn abbreviations, teach a newcomer, test production."""

import argparse
import hashlib
import json
import tempfile
from pathlib import Path

import numpy as np

from .speech import N, load
from .speech import require as _check

SEED = 38129
UNKNOWN = 15  # an explicit abstention, charged as a miss
ARMS = ("untreated", "taught", "shuffled", "ordinary", "best_drop")


def roles(learner):
    """A rotating seat and two disjoint circles. Five teachers, six new partners."""
    seats = np.random.default_rng(SEED).permutation(N)
    others = np.roll(seats, -int(np.flatnonzero(seats == learner)[0]))[1:]
    return others[:5], others[5:11], others[11:]


def _drop(words, skip):
    kept = np.delete(words, skip, axis=1).astype(np.int64)
    return kept[:, 0] * 16 + kept[:, 1]


def _best_drop(early):
    """Strong shared 8-bit baseline. Select the retained pair on training only."""
    candidates = []
    scores = []
    labels = early.labels[:, 0].astype(int) * 32 + early.labels[:, 1]
    for skip in range(3):
        index = _drop(early.codes, skip)
        count = np.zeros((256, 11 * 32), dtype=int)
        np.add.at(count, (index, labels), 1)
        # For unseen pairs, the training majority predicts the joint label.
        table = count.argmax(1)
        table[count.sum(axis=1) == 0] = count.sum(axis=0).argmax()
        candidates.append(table)
        scores.append(np.sum(table[index] == labels))
    ix = int(np.argmax(scores))
    return {
        "drop": np.array(ix),
        "drop_table": candidates[ix],
        "drop_scores": np.array(scores),
    }


def _book(counts):
    # No group ID, rotation or random cipher enters the abbreviation ranking.
    order = np.argsort(-counts, kind="stable")[:UNKNOWN]
    chosen = order[counts[order] > 0]
    encoding = np.full(256, UNKNOWN, dtype=np.int16)
    encoding[chosen] = np.arange(len(chosen))
    return encoding


def _inverse(book):
    reverse = np.full(16, -1, dtype=np.int16)
    known = np.flatnonzero(book != UNKNOWN)
    reverse[book[known]] = known
    return reverse


def _prefix(word):
    return int(word[0]) * 16 + int(word[1])


def _word(word):
    return _prefix(word) * 16 + int(word[2])


def evolve(early, reader, learner):
    """Continue updating individual usage counts only after grounded success."""
    teachers, partners, outside = roles(learner)
    speakers = (np.r_[teachers, partners], outside)
    peers = {
        int(s): np.roll(group, -i - 1)[:-1]
        for group in speakers
        for i, s in enumerate(group)
    }
    neighbors = {int(s): group for group in speakers for s in group}
    counts = np.zeros((N, 256), dtype=np.int32)
    visits = np.zeros(N, dtype=int)
    hits = successes = attempts = 0
    for s, w, gold in zip(early.owners, early.codes, early.labels):
        if s == learner:
            continue
        peer = peers[s][visits[s] % len(peers[s])]
        visits[s] += 1
        attempts += 1
        p = _prefix(w)
        # First try the current abbreviation, otherwise show the full form.
        short = _book(counts[s])[p]
        recognized = short != UNKNOWN and _inverse(_book(counts[peer]))[short] == p
        if np.array_equal(reader[_word(w), peer], gold):
            hits += int(recognized)
            successes += 1
            # All local witnesses observe success. Both participants also
            # remember their direct experience. No evidence crosses circles.
            counts[neighbors[s], p] += 1
            counts[[s, peer], p] += 1 + int(recognized)
    return counts, [attempts, successes, hits]


def _adapt(shared, prefixes, forms):
    # Learn substitutions from paired demonstrations, with shared fallback.
    votes = np.zeros((256, 16), dtype=int)
    np.add.at(votes, (prefixes, forms), 1)
    result = shared.copy()
    seen = votes.sum(axis=1) > 0
    result[seen] = votes[seen].argmax(1)
    return result


def _learn(early, lessons, reader):
    # Shared starting book uses all early forms, irrespective of circle.
    frequency = np.bincount([_prefix(w) for w in early.codes], minlength=256)
    shared = _book(frequency)
    counts, learners, demonstrations, progress = [], [], [], []
    for learner in range(N):
        usage, history = evolve(early, reader, learner)
        counts.append(usage)
        progress.append(history)
        teachers, _, _ = roles(learner)
        books = np.stack([_book(c) for c in usage])
        q = np.flatnonzero(np.isin(lessons.owners, teachers))
        s = lessons.owners[q]
        prefixes = np.array([_prefix(w) for w in lessons.codes[q]])
        short = books[s, prefixes]
        # No lesson for an abstention. Both arms receive identical examples.
        keep = short != UNKNOWN
        q, s, prefixes, short = (v[keep] for v in (q, s, prefixes, short))
        shuffled = short.copy()
        rng = np.random.default_rng(SEED + 1 + learner)
        for t in teachers:
            shuffled[s == t] = rng.permutation(short[s == t])
        learners.append(
            [
                shared,
                _adapt(shared, prefixes, short),
                _adapt(shared, prefixes, shuffled),
            ]
        )
        for event, sender, form in zip(q, s, short):
            demonstrations.append([learner, event, sender, *lessons.codes[event], form])
    return dict(
        **_best_drop(early),
        counts=np.array(counts),
        learners=np.array(learners),
        demonstrations=np.array(demonstrations, dtype=int).reshape(-1, 7),
        progress=np.array(progress),
    )


def _score(books, read, w, target, reader):
    p, z = _prefix(w), int(w[2])
    tags = books[:, p]
    prefixes = read[tags]
    # Unknown is a miss. Do not index a missing entry into the decoder.
    correct = (prefixes >= 0) & np.all(
        reader[np.maximum(prefixes, 0) * 16 + z] == target, axis=1
    )
    return tags, correct


def _rates(results):
    return {
        k: {
            "correct": int(v.sum()),
            "total": len(v),
            "rate": float(v.mean()) if len(v) else None,
        }
        for k, v in zip(ARMS, results.T)
    }


def _divergence(counts, learner):
    teachers, partners, outside = roles(learner)
    local = np.r_[teachers, partners]
    books = np.stack([_book(c) for c in counts])

    def compare(a, b):
        i, j = books[a], books[b]
        shared = (i != UNKNOWN) & (j != UNKNOWN)
        return np.array([int((shared & (i != j)).sum()), int(shared.sum())])

    # Compare every unordered within-circle pair, and all cross-circle pairs.
    within = sum(
        compare(i, j)
        for group in [local, outside]
        for i in group
        for j in group
        if i < j
    )
    across = sum(compare(i, j) for i in local for j in outside)
    return np.array([within, across])


def _gate(scores):
    n = len(scores)
    if not n:
        return False
    untreated, taught, shuffled = scores[:, :3].sum(axis=0)
    return bool(20 * (taught - max(untreated, shuffled)) >= n)


def _compare(div):
    return {
        name: {
            "different": int(a),
            "common": int(b),
            "rate": float(a / b) if b else None,
        }
        for name, (a, b) in zip(["within", "across"], div)
    }


def evaluate(state, lessons, future, reader):
    """No updates or decisions based on future observations beyond scoring."""
    drop = state["drop_table"][_drop(future.codes, int(state["drop"]))]
    demonstrations = state["demonstrations"]
    results, masks, plays, owners, profiles = [], [], [], [], []
    changed = seen = candidate = 0
    dispersion = np.zeros((2, 2), dtype=int)
    for learner, (usage, books) in enumerate(zip(state["counts"], state["learners"])):
        teachers, partners, _ = roles(learner)
        candidate += int(np.isin(lessons.owners, teachers).sum())
        demo = demonstrations[demonstrations[:, 0] == learner]
        seen_codes = set(map(tuple, demo[:, 3:6]))
        seen_meanings = set(map(tuple, lessons.labels[demo[:, 1]]))
        seen_prefixes = {_prefix(w) for w in seen_codes}
        dispersion += _divergence(usage, learner)
        decoders = {j: _inverse(_book(usage[j])) for j in partners}
        start = len(results)
        q = np.flatnonzero(future.owners == learner)
        for event in q:
            word, label = future.codes[event], future.labels[event]
            unseen = [
                tuple(word) not in seen_codes,
                tuple(label) not in seen_meanings,
                _prefix(word) not in seen_prefixes,
            ]
            simple = drop[event] == 32 * int(label[0]) + int(label[1])
            for j in partners:
                tags, correct = _score(books, decoders[j], word, label, reader[:, j])
                ordinary = np.array_equal(reader[_word(word), j], label)
                plays.append([learner, event, j, tags[1], word[2]])
                results.append([*correct, ordinary, simple])
                masks.append(unseen)
                owners.append(learner)
            changed += int(tags[1] != tags[0])
            seen += int(tags[1] != UNKNOWN)
        profiles.append(
            {
                "learner": learner,
                "decisions": len(q),
                "lessons": len(demo),
                "scores": _rates(np.asarray(results[start:])),
            }
        )
    hits, subset, authors = np.array(results), np.array(masks), np.array(owners)
    totals = _rates(hits)
    novelty = {}
    for name, ix in zip(
        ("new_code", "new_joint_meaning", "new_prefix", "new_code_and_meaning"),
        [*subset.T, subset[:, 0] & subset[:, 1]],
    ):
        novelty[name] = {
            "decisions": int(ix.sum() // 6),
            "scores": _rates(hits[ix]),
            "passed": _gate(hits[ix]),
        }
    attempts, successes, abbreviated = map(int, state["progress"].sum(axis=0))
    summary = {
        "passed": _gate(hits),
        "scores": totals,
        "novel": novelty,
        "improvement_pp": {
            arm: 100 * (totals["taught"]["rate"] - totals[arm]["rate"])
            for arm in ARMS
            if arm != "taught"
        },
        "rotations": N,
        "unique_decisions": len(future.codes),
        "partners_per_rotation": 6,
        "candidates": candidate,
        "demonstrations": len(demonstrations),
        "production_changes": changed,
        "encodable": seen,
        "early": {
            "contacts": attempts,
            "understood": successes,
            "abbreviated": abbreviated,
        },
        "divergence": _compare(dispersion),
        "by_learner": profiles,
    }
    return summary, {
        "plays": np.array(plays),
        "correct": hits,
        "novel": subset,
        "learner": authors,
        "labels": future.labels,
    }


def replay(out):
    """Yield anonymous, paired teaching tokens followed by frozen productions.

    For teach, the first three symbols are the plain example. The next two are
    its local contraction. A say with first symbol 15 signals an abstention.
    These examples are for optional external replay, never for taking action.
    """
    out = Path(out)
    pins = json.loads((out / "dialects.json").read_text())["artifacts"]
    _check(
        all(_sha(out / k) == pins[k] for k in ("conventions.npz", "test.npz")),
        "changed replay data",
    )
    with np.load(out / "conventions.npz", allow_pickle=False) as d:
        demo = d["demonstrations"]
    with np.load(out / "test.npz", allow_pickle=False) as d:
        plays = d["plays"]
    for q in demo.tolist():
        learner, event, sender, x, y, z, code = q
        yield {
            "stage": "teach",
            "learner": learner,
            "event": event,
            "sender": sender,
            "receiver": learner,
            "kind": "teach",
            "tokens": [x, y, z, code, z],
        }
    for learner, event, partner, code, z in plays.tolist():
        yield {
            "stage": "test",
            "learner": learner,
            "event": event,
            "sender": learner,
            "receiver": partner,
            "kind": "say",
            "tokens": [code, z],
        }


def _private(out, filename, write):
    with tempfile.NamedTemporaryFile(dir=out) as f:
        write(f)
        f.flush()
        # Atomic and exclusive publication. Do not replace earlier evidence.
        (out / filename).hardlink_to(f.name)


def _sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run(study, out):
    study, out = Path(study).resolve(), Path(out).resolve()
    _check(
        not out.is_relative_to(study)
        and not any((p / ".git").exists() for p in [out, *out.parents]),
        "keep derived data outside source studies and Git",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=True)
    _check(
        out.stat().st_mode & 0o077 == 0 and not any(out.iterdir()),
        "need a fresh, private output directory",
    )
    sources = ["decisions.npz", "listening.npz", "follow/original.npz"]
    pins = {k: _sha(study / k) for k in sources}
    data = load(study)
    early, lessons, future = data.train, data.held, data.late
    _check(all(pins[k] == _sha(study / k) for k in sources), "study changed")
    state = _learn(early, lessons, data.table)
    _private(out, "conventions.npz", lambda f: np.savez_compressed(f, **state))
    with np.load(out / "conventions.npz", allow_pickle=False) as d:
        restored = dict(d)
    _check(
        all(np.array_equal(v, restored[k]) for k, v in state.items()),
        "state changed during reload",
    )
    summary, recorded = evaluate(restored, lessons, future, data.table)
    _private(out, "test.npz", lambda f: np.savez_compressed(f, **recorded))
    summary.update(
        seed=SEED,
        sources=pins,
        drop_position=int(state["drop"]) + 1,
        drop_early_correct=state["drop_scores"].tolist(),
        rows={
            "early": len(early.codes),
            "lessons": len(lessons.codes),
            "future": len(future.codes),
        },
        artifacts={k: _sha(out / k) for k in ["conventions.npz", "test.npz"]},
    )
    _private(
        out,
        "dialects.json",
        lambda f: f.write(
            json.dumps(summary, indent=2, allow_nan=False).encode() + b"\n"
        ),
    )
    return summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--study", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args()
    result = run(args.study, args.out)
    print(json.dumps({k: v for k, v in result.items() if k != "by_learner"}))


if __name__ == "__main__":
    main()
