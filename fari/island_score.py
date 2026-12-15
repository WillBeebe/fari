"""Independent post-hoc checks and descriptive counts. No scoring in an agent."""

import argparse
import json
from itertools import permutations
from pathlib import Path

import numpy as np

from .crossing import BUDGET, HOME, LINKS, PAIRS, load_islands, read, reload_fit, utter
from .curiosity import choose
from .duet import decide
from .feedback import MASKS, restrict
from .lexicon import fit, translate
from .partial import fit_partial
from .soundings import EXAM, ISLANDS, TRAIN, perceive, samples


def check(value, reason):
    if not value:
        raise ValueError(reason)


def same(x, y):
    check(np.array_equal(x, y), "archive mismatch")


def metrics(pred, gold):
    match = pred == gold
    return {
        "n": int(match.size // 3),
        "exact": int(match.all(-1).sum()),
        "covered": int((pred >= 0).all(-1).sum()),
        "slots": match.reshape(-1, 3).sum(axis=0).tolist(),
    }


def duet_score(game):
    same(game["pairs"], PAIRS)
    history = game["history"]
    choices = game["chosen"]
    truth = choices[:, 0] == choices[:, 1]
    answers = game["judged"]
    check(np.all(history[:, :, :, 0] != history[:, :, :, 1]), "nickname collision")
    cold = []
    replay = []
    for i, (a, b) in enumerate(PAIRS):
        for j, (me, peer) in enumerate(((a, b), (b, a))):
            mine, theirs = choices[i, j], choices[i, 1 - j]
            for flip in (0, 1):
                signals = game["signals"][i, flip, 1 - j]
                same(signals, history[i, -1, 1 - j, theirs ^ flip])
                same(decide(history[i, -1, j], mine, signals), answers[i, flip, j])
            cold.append(
                decide(history[i, 0, j], mine, history[i, 0, 1 - j, theirs]) == truth[i]
            )
            # Same sender and referents, a different partner from this receiver's island.
            seats = ISLANDS[HOME[me]]
            alternate = seats[(seats.index(me) + 1) % len(seats)]
            idx = PAIRS.index(tuple(sorted((peer, alternate))))
            other_code = history[idx, -1, PAIRS[idx].index(peer)]
            replay.append(
                decide(history[i, -1, j], mine, other_code[theirs]) == truth[i]
            )
    correct = answers[:, 0] == truth[:, None]
    swapped = answers[:, 1] != answers[:, 0]
    reversed_correct = answers[:, 1] == ~truth[:, None]
    return {
        "agree": (history[:, :, 0] == history[:, :, 1]).all(-1).sum(axis=0).tolist(),
        "distinct_pairs": len(np.unique(history[:, -1, 0], axis=0)),
        "n": correct.size,
        "correct": int(correct.sum()),
        "cold": int(np.sum(cold)),
        "replay": int(np.sum(replay)),
        "unknown": int((answers[:, 0] < 0).sum()),
        "both": int((correct & swapped & reversed_correct).sum()),
    }


def local_score(worlds, seed):
    check(
        len(set(map(tuple, TRAIN)) & set(map(tuple, EXAM))) == 0, "overlapping scenes"
    )
    report = []
    for style, island in enumerate(worlds):
        same(island["local"], TRAIN)
        for k, card, seen, _ in samples(style, seed):
            idx = np.flatnonzero(island["keys"] == k).item()
            same(card, island["cards"][idx])
            same(seen, TRAIN[idx])
        same(np.array([o[2] for o in samples(style, seed, True)]), EXAM)
        history = island["states"]
        final = history[-1]
        pairs = list(permutations(range(len(final)), 2))
        agreement = []
        for turn in history:
            spoken = np.stack([utter(state, TRAIN) for state in turn])
            agreement.append(
                int(sum(np.all(spoken[i] == spoken[j], axis=1).sum() for i, j in pairs))
            )
        first = history[0, :, 3:]
        report.append(
            {
                "agreement": agreement,
                "n": len(TRAIN) * len(pairs),
                "conventions": [len(np.unique(row, axis=0)) for row in history],
                "order": final[0, :3].tolist(),
                "changed": int((first != final[:, 3:]).sum()),
                "context": int((first != island["plain"].reshape(first.shape)).sum()),
                "names": first.size,
            }
        )
    return report


def audits(exam, lesson, worlds, states, arms):
    same(exam["links"], LINKS)
    same(lesson["links"], LINKS)
    for i, (src, dst) in enumerate(LINKS):
        permutation = exam["permutation"][i]
        same(np.sort(permutation), np.arange(len(EXAM)))
        same(exam["exam"][i], utter(states[src], EXAM[permutation]))
        island = worlds[HOME[src]]
        cards = {
            tuple(w): c
            for w, c in zip(utter(states[src], TRAIN), island["cards"], strict=True)
        }
        for z in range(arms):
            k = arms * i + z
            asked = lesson["asked"][k]
            menu = lesson["menu"][k]
            check(
                len(set(map(tuple, menu))) == len(menu)
                and all(tuple(w) in cards for w in menu),
                "bad catalogue",
            )
            check(len(set(asked)) == len(asked), "repeated question")
            y = lesson["aligned"][k]
            for t, q in enumerate(asked):
                source = cards[tuple(menu[q])]
                if arms == 3:
                    source = restrict(source, lesson["masks"][k, t])
                same(source, lesson["sketches"][k, t])
                same(utter(states[dst], perceive(source)), y[t])
            order, table = (fit if arms == 2 else fit_partial)(menu[asked], y)
            same(order, lesson["order"][k])
            same(table, lesson["table"][k])
            same(translate(exam["exam"][i], order, table), exam["answers"][i, z])


def controls(lessons, exam, states, gold):
    curves = []
    controls = {k: [] for k in ("shifted", "dark", "silent", "memorized", "renamed")}
    blind = 0
    rng = np.random.default_rng(815)
    for k, (_, dst) in enumerate(LINKS):
        words = exam["exam"][k]
        for arm in (0, 1):
            i = 2 * k + arm
            menu = lessons["menu"][i]
            asked = lessons["asked"][i]
            x = menu[asked]
            y = lessons["aligned"][i]
            curves.append(
                [translate(words, *fit(x[:t], y[:t])) for t in range(1, BUDGET + 1)]
            )
            if arm == 1:
                same(asked, np.arange(BUDGET))
                same(menu, lessons["menu"][i - 1])
                continue
            # In the clean game the question sequence needs no knowledge of reply values.
            plan = []
            for _ in range(BUDGET):
                plan.append(choose(menu, plan, menu[plan]))
            blind += int(np.array_equal(plan, asked))
            controls["shifted"].append(translate(words, *fit(x, np.roll(y, 1, axis=0))))
            for mask, label in enumerate(("silent", "dark")):
                sparse = np.stack(
                    [
                        utter(states[dst], perceive(restrict(c, mask)))
                        for c in lessons["sketches"][i]
                    ]
                )
                controls[label].append(translate(words, *fit_partial(x, sparse)))
            dictionary = {tuple(a): b for a, b in zip(x, y, strict=True)}
            controls["memorized"].append(
                [dictionary.get(tuple(w), [-1] * 3) for w in words]
            )
            u, v = np.array([[rng.permutation(16) for _ in range(3)] for _ in range(2)])
            p = np.arange(3)
            pred = translate(u[p, words], *fit(u[p, x], v[p, y]))
            restored = np.where(pred >= 0, np.argsort(v, axis=1)[p, pred], -1)
            controls["renamed"].append(restored)
    curve = np.asarray(curves).reshape(len(LINKS), 2, BUDGET, len(EXAM), 3)
    same(curve[:, :, -1], exam["answers"])
    return {
        "blind_same": blind,
        "curve": [
            [metrics(v, gold) for v in arm.swapaxes(0, 1)]
            for arm in curve.swapaxes(0, 1)
        ],
        "literal": metrics(exam["exam"], gold),
        **{k: metrics(np.array(v), gold) for k, v in controls.items()},
    }


def score(folder):
    worlds, states, seed, stamp = load_islands(folder)
    local = local_score(worlds, seed)
    lessons = reload_fit(folder, stamp)
    exam = read(folder / "exam.npz")
    game = read(folder / "duet.npz")
    partial = read(folder / "partial.npz")
    retest = read(folder / "retest.npz")
    for record in (exam, game, partial, retest):
        same(record["stamp"], stamp)
    same(exam["exam"], retest["exam"])
    same(exam["permutation"], retest["permutation"])
    partial["menu"] = np.repeat(lessons["menu"][::2], 3, axis=0)
    same(partial["masks"][::3], partial["masks"][2::3])
    same(partial["asked"][1::3], partial["asked"][2::3])
    same(np.sort(partial["masks"], axis=1), np.tile(MASKS, (len(LINKS) * 3, 1)))
    audits(exam, lessons, worlds, states, 2)
    audits(retest, partial, worlds, states, 3)
    gold = np.stack(
        [
            utter(states[dst], EXAM[ix])
            for (_, dst), ix in zip(LINKS, exam["permutation"], strict=True)
        ]
    )
    comparisons = controls(lessons, exam, states, gold)
    full = exam["answers"][:, 0]
    fb = retest["answers"]
    changed = partial["asked"][::3] != partial["asked"][2::3]
    directions = {}
    for a, b in permutations(range(4), 2):
        ids = [i for i, (s, t) in enumerate(LINKS) if (HOME[s], HOME[t]) == (a, b)]
        directions[f"{a}-{b}"] = [
            metrics(p[ids], gold[ids])["exact"]
            for p in (full, exam["answers"][:, 1], fb[:, 0], fb[:, 2])
        ] + [len(ids) * len(EXAM)]
    records = [*worlds, lessons, exam, game, partial, retest]
    roots = np.concatenate([doc["roots"] for doc in records])
    check(
        len(np.unique(roots)) == len(roots) and all(len(r) == 64 for r in roots),
        "receipt mismatch",
    )
    good = (fb[:, 0] == gold).all(-1)
    yoked = (fb[:, 2] == gold).all(-1)
    return {
        "seed": seed,
        "local": local,
        "directions": directions,
        "controls": comparisons,
        "duet": duet_score(game),
        "frames": int(sum(doc["frames"].sum() for doc in records)),
        "sessions": len(roots),
        "changed": changed.sum(axis=0).tolist(),
        "diverged": int(changed.any(1).sum()),
        "gained": int((good & ~yoked).sum()),
        "lost": int((yoked & ~good).sum()),
        "feedback": [metrics(p, gold) for p in fb.swapaxes(0, 1)],
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    opts = parser.parse_args()
    print(json.dumps(score(opts.folder), indent=2))
