"""Phase IIIb. Two-position rank conventions and transfer to new speakers."""

import argparse
import heapq
import json
from pathlib import Path

import numpy as np

from .dialects import _best_drop, _private, _sha, roles
from .speech import ACTIONS, N, Sources, load, numbers, phrase, require

SEED = 38130
DRAWS = 10_000
ROUNDS = np.arange(28, 33)
ARMS = ("untreated", "taught", "shuffled", "best_drop", "ordinary")
TARGETS = (
    "new_pair",
    "new_pair_familiar_symbols",
    "new_symbol",
    "new_joint_meaning",
    "new_pair_and_meaning",
    "new_full_word",
)


def _frequencies(words):
    return np.stack([np.bincount(slot, minlength=16) for slot in words.T])


def _rank(count):
    """Per-position lexical rank. Identical input counts give identical ranks."""
    return np.argsort(np.argsort(-count, axis=1, kind="stable"), axis=1)


def _encode(book, words):
    return np.column_stack([book[k, x] for k, x in enumerate(words.T)])


def _lengths(counts):
    """Huffman lengths by rank, with one pseudo-observation for every symbol."""
    result = []
    for slot in counts:
        heap = [(int(n) + 1, (i,)) for i, n in enumerate(slot)]
        heapq.heapify(heap)
        lengths = np.zeros(16, dtype=int)
        while len(heap) > 1:
            a, x = heapq.heappop(heap)
            b, y = heapq.heappop(heap)
            lengths[list(x + y)] += 1
            heapq.heappush(heap, (a + b, x + y))
        result.append(np.sort(lengths))
    return np.array(result)


def _learn_map(global_rank, words, local):
    """Greedy one-to-one vote assignments. Fill unobserved entries by pooled rank."""
    book = np.full((2, 16), -1, dtype=int)
    for k, target in enumerate(book):
        votes = np.zeros((16, 16), dtype=int)
        np.add.at(votes, (words[:, k], local[:, k]), 1)
        for idx in np.argsort(-votes.ravel(), kind="stable"):
            x, y = divmod(idx, 16)
            if not votes[x, y]:
                break
            if target[x] < 0 and y not in target:
                target[x] = y
        ordered = global_rank[k].argsort()
        target[ordered[target[ordered] < 0]] = np.setdiff1d(np.arange(16), target)
    return book


def _lessons(data):
    return Sources(
        *(
            np.concatenate([getattr(data.held, k), getattr(data.late, k)])
            for k in ("owners", "labels", "codes")
        )
    )


def fit(early, lessons):
    """Freeze all compressors, translations and readout before opening fresh data."""
    state = _best_drop(early)
    skip = int(state["drop"])
    words = np.delete(early.codes, skip, axis=1)
    examples = np.delete(lessons.codes, skip, axis=1)
    pooled = _frequencies(words)
    canonical = _rank(pooled)
    students, books, lengths, demonstrations = [], [], [], []
    for i in range(N):
        teachers, partners, other = roles(i)
        circles = [np.r_[teachers, partners], other]
        counts = [
            _frequencies(words[np.isin(early.owners, members)]) for members in circles
        ]
        local, abroad = map(_rank, counts)
        books.append([local, abroad])
        lengths.append(_lengths(counts[0]))
        ix = np.flatnonzero(np.isin(lessons.owners, teachers))
        plain = examples[ix]
        compressed = _encode(local, plain)
        noise = compressed.copy()
        rng = np.random.default_rng(SEED + 1 + i)
        for teacher in teachers:
            group = lessons.owners[ix] == teacher
            noise[group] = rng.permutation(compressed[group])
        students.append(
            [
                canonical,
                _learn_map(canonical, plain, compressed),
                _learn_map(canonical, plain, noise),
            ]
        )
        for q, x, y in zip(ix, plain, compressed):
            demonstrations.append([i, q, lessons.owners[q], *x, *y])
    state.update(
        books=np.stack(books),
        lengths=np.stack(lengths),
        pooled_lengths=_lengths(pooled),
        students=np.stack(students),
        demo=np.asarray(demonstrations, dtype=int).reshape(-1, 7),
    )
    return state


def fresh_data(path):
    with np.load(path, allow_pickle=False) as f:
        required = {"codes", "owners", "labels", "rounds"}
        require(
            required <= set(f.files) <= required | {"hidden"}, "unexpected fresh data"
        )
        r = f["rounds"]
        require(
            r.ndim == 1 and r.dtype.kind in "iu" and (r > 0).all(), "invalid rounds"
        )
        ix = np.isin(r, ROUNDS)
        n = int(ix.sum())
        require(n and all(len(f[k]) == len(r) for k in required), "unaligned inputs")
        codes = numbers(f["codes"][ix], (n, 3), 16)
        labels = numbers(f["labels"][ix], (n, 2), 32)
        owner = numbers(f["owners"][ix], (n,), N)
        require((labels[:, 0] < len(ACTIONS)).all(), "unknown action")
        require(
            set(owner) == set(range(N)) and set(r[ix]) == set(ROUNDS),
            "incomplete rounds or roster",
        )
        return Sources(owner, labels, codes), r[ix]


def _gate(hits, lower):
    """Two paired gains and a non-inferiority margin, using exact counts."""
    n = len(hits)
    before, taught, shuffled, best, _ = hits.sum(0)
    return bool(
        n
        and min(lower) > 0
        and 20 * (taught - max(before, shuffled)) >= n
        and 20 * (best - taught) <= n
    )


def _compare(hits, owner):
    """Resample speakers with replacement, retaining all decisions and listeners."""
    delta = hits[:, 1:2].astype(int) - hits[:, [0, 2]]
    clusters = np.stack([delta[owner == i].sum(0) for i in range(N)])
    sizes = np.bincount(owner, minlength=N)
    draw = np.random.default_rng(SEED).integers(N, size=(DRAWS, N))
    estimates = clusters[draw].sum(1) / sizes[draw].sum(1)[:, None]
    lo, hi = np.quantile(estimates, [0.025, 0.975], axis=0)
    return _gate(hits, lo), {
        key: {
            "gain_pp": float(100 * delta[:, k].mean()),
            "interval95_pp": [float(100 * lo[k]), float(100 * hi[k])],
            "speakers_positive": int((clusters[:, k] > 0).sum()),
            "speakers_negative": int((clusters[:, k] < 0).sum()),
        }
        for k, key in enumerate(("untreated", "shuffled"))
    }


def _rates(hits):
    return {
        k: {
            "correct": int(v.sum()),
            "total": len(v),
            "rate": float(v.mean()) if len(v) else None,
        }
        for k, v in zip(ARMS, hits.T)
    }


def _pack(words):
    return words[:, 0].astype(int) * 16 + words[:, 1]


def _novel(demo, lessons, pair, src):
    new_pair = ~np.isin(_pack(pair), _pack(demo[:, 3:5]))
    known = np.isin(pair[:, 0], demo[:, 3]) & np.isin(pair[:, 1], demo[:, 4])
    seen = set(map(tuple, lessons.labels[demo[:, 1]]))
    meaning = np.array([tuple(y) not in seen for y in src.labels])
    full = ~np.isin(phrase(src.codes), phrase(lessons.codes[demo[:, 1]]))
    return np.column_stack(
        [new_pair, new_pair & known, ~known, meaning, new_pair & meaning, full]
    )


def evaluate(state, lessons, fresh, rounds, table):
    """Score locked role assignments, one production per source and six readings."""
    n = len(fresh.owners)
    words = np.delete(fresh.codes, int(state["drop"]), axis=1)
    gold = fresh.labels[:, 0].astype(int) * 32 + fresh.labels[:, 1]
    hits = np.zeros((n, 6, len(ARMS)), dtype=bool)
    guessed = np.zeros((n, 6, len(ARMS)), dtype=int)
    novel = np.zeros((n, len(TARGETS)), dtype=bool)
    sends, profiles = [], []
    bits = np.zeros((n, 3), dtype=int)
    same_word, differing, changed, exact = 0, 0, 0, 0
    for learner in range(N):
        _, partners, _ = roles(learner)
        ix = np.flatnonzero(fresh.owners == learner)
        x = words[ix]
        observations = state["demo"]
        demo = observations[observations[:, 0] == learner]
        part = Sources(fresh.owners[ix], fresh.labels[ix], fresh.codes[ix])
        novel[ix] = _novel(demo, lessons, x, part)
        resident, foreign = state["books"][learner]
        reverse = resident.argsort(axis=1)
        # Compare both dictionaries on identical uncompressed inputs.
        local = _encode(resident, x)
        differing += int(np.any(local != _encode(foreign, x), axis=1).sum())
        canonical, taught, noise = [
            _encode(book, x) for book in state["students"][learner]
        ]
        changed += int(np.any(canonical != taught, axis=1).sum())
        exact += int((local == taught).all(1).sum())
        same_word += int((canonical == local).all(1).sum())
        for a, msg in enumerate([canonical, taught, noise]):
            decoded = _encode(reverse, msg)
            guessed[ix, :, a] = state["drop_table"][_pack(decoded), None]
        guessed[ix, :, 3] = state["drop_table"][_pack(x), None]
        heard = table[phrase(part.codes)[:, None], partners[None, :]]
        guessed[ix, :, 4] = heard[:, :, 0] * 32 + heard[:, :, 1]
        hits[ix] = guessed[ix] == gold[ix, None, None]
        for k, (scheme, msg) in enumerate(
            [
                (state["lengths"][learner], local),
                (state["lengths"][learner], taught),
                (state["pooled_lengths"], canonical),
            ]
        ):
            bits[ix, k] = _encode(scheme, msg).sum(1)
        for event, code in zip(ix, taught):
            sends.extend([learner, event, peer, *code] for peer in partners)
        profiles.append(
            {
                "learner": learner,
                "decisions": len(ix),
                "lessons": len(demo),
                "scores": _rates(hits[ix].reshape(-1, len(ARMS))),
            }
        )
    summary, outcomes = _report(state, fresh, rounds, hits, guessed, novel, bits)
    summary.update(
        by_learner=profiles,
        production_changes=changed,
        convention_matches={"before": same_word, "after": exact, "total": n},
        divergence={"different": differing, "total": n, "rate": differing / n},
    )
    outcomes["plays"] = np.array(sends)
    return summary, outcomes


def _report(state, fresh, rounds, hits, guessed, novel, bits):
    def scores(ix):
        return {
            "decisions": int(ix.sum()),
            "scores": _rates(hits[ix].reshape(-1, len(ARMS))),
        }

    def confusion(src, dst):
        selected = fresh.labels[:, 0] == ACTIONS.index(src)
        mixed = guessed[selected] // 32 == ACTIONS.index(dst)
        return {
            "decisions": int(selected.sum()),
            "misread": {
                name: {
                    "count": value["correct"],
                    "total": value["total"],
                    "rate": value["rate"],
                }
                for name, value in _rates(mixed.reshape(-1, len(ARMS))).items()
            },
        }

    flat = hits.reshape(-1, len(ARMS))
    passed, paired = _compare(flat, np.repeat(fresh.owners, 6))
    totals = _rates(flat)
    report = {
        "passed": passed,
        "scores": totals,
        "improvement_pp": {
            arm: 100 * (totals["taught"]["rate"] - totals[arm]["rate"])
            for arm in ARMS
            if arm != "taught"
        },
        "paired": paired,
        "bootstrap_draws": DRAWS,
        "unique_decisions": len(rounds),
        "partners_per_rotation": 6,
        "rotations": N,
        "demonstrations": len(state["demo"]),
        "novel": {key: scores(ix) for key, ix in zip(TARGETS, novel.T)},
        "by_action": {
            name: scores(fresh.labels[:, 0] == k) for k, name in enumerate(ACTIONS)
        },
        "by_round": {str(num): scores(rounds == num) for num in ROUNDS},
        "bias": {
            "dispute_to_confirm": confusion("dispute", "confirm"),
            "decline_to_accept": confusion("decline", "accept"),
        },
        "estimated_payload_bits": {
            key: {"sum": int(x.sum()), "mean": float(x.mean()), "decisions": len(x)}
            for key, x in zip(("resident", "taught", "pooled"), bits.T)
        },
    }
    return report, {
        "labels": fresh.labels,
        "owners": fresh.owners,
        "rounds": rounds,
        "correct": hits,
        "guess": guessed,
        "novel": novel,
        "bits": bits,
    }


def replay(out):
    """Yield paired canonical and local teaching examples, then test words."""
    out = Path(out)
    pins = json.loads((out / "transfer.json").read_text())["artifacts"]
    require(
        all(_sha(out / k) == pins[k] for k in ("conventions.npz", "test.npz")),
        "changed replay data",
    )
    with np.load(out / "conventions.npz", allow_pickle=False) as stored:
        demo = stored["demo"]
    with np.load(out / "test.npz", allow_pickle=False) as stored:
        plays = stored["plays"]
    for learner, event, sender, x, y, a, b in demo.tolist():
        yield {
            "stage": "teach",
            "learner": learner,
            "event": event,
            "sender": sender,
            "receiver": learner,
            "kind": "teach",
            "tokens": [x, y, a, b],
        }
    for learner, event, partner, a, b in plays.tolist():
        yield {
            "stage": "test",
            "learner": learner,
            "event": event,
            "sender": learner,
            "receiver": partner,
            "kind": "say",
            "tokens": [a, b],
        }


def run(study, fresh, out):
    study, fresh, out = [Path(path).resolve() for path in (study, fresh, out)]
    require(
        not out.is_relative_to(study)
        and not any((p / ".git").exists() for p in [out, *out.parents]),
        "keep derived data outside source studies and Git",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(
        out.stat().st_mode & 0o077 == 0 and not any(out.iterdir()),
        "need a fresh, private output directory",
    )
    sources = ["decisions.npz", "listening.npz", "follow/original.npz"]
    pins = {k: _sha(study / k) for k in sources}
    data = load(study)
    require(all(pins[k] == _sha(study / k) for k in sources), "study changed")
    lessons = _lessons(data)
    state = fit(data.train, lessons)
    _private(out, "conventions.npz", lambda f: np.savez_compressed(f, **state))
    with np.load(out / "conventions.npz", allow_pickle=False) as stored:
        restored = dict(stored)
    require(
        all(np.array_equal(v, restored[k]) for k, v in state.items()),
        "state changed during reload",
    )

    pins["fresh"] = _sha(fresh)
    future, rounds = fresh_data(fresh)
    require(pins["fresh"] == _sha(fresh), "fresh input changed")
    summary, recorded = evaluate(restored, lessons, future, rounds, data.table)
    _private(out, "test.npz", lambda f: np.savez_compressed(f, **recorded))
    summary.update(
        seed=SEED,
        sources=pins,
        method_sha256=_sha(Path(__file__)),
        drop_position=int(state["drop"]) + 1,
        drop_early_correct=state["drop_scores"].tolist(),
        rows={
            "early": len(data.train.codes),
            "lessons": len(lessons.codes),
            "future": len(future.codes),
        },
        artifacts={k: _sha(out / k) for k in ["conventions.npz", "test.npz"]},
    )
    _private(
        out,
        "transfer.json",
        lambda f: f.write(
            json.dumps(summary, indent=2, allow_nan=False).encode() + b"\n"
        ),
    )
    return summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--study", required=True, type=Path)
    parser.add_argument("--fresh", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args()
    result = run(args.study, args.fresh, args.out)
    print(json.dumps({k: v for k, v in result.items() if k != "by_learner"}))


if __name__ == "__main__":
    main()
