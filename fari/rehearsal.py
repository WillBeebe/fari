"""Ask a peer about the faintest available sign in the practice words before the exam."""

import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .emphasis import weight
from .improv import (
    LINKS,
    NOTATION,
    PAIRS,
    circuit,
    counts,
    features,
    frame,
    lesson_data,
    load,
    parse,
    read,
    save,
    sing,
    word_stream,
)
from .improv_detail import amend, challenge, materials, problem, rank
from .improv_score import verify
from .paired import changes
from .soundings import HELD


def practice(artists, lessons, pin):
    verify(lessons["pin"], pin)
    verify(lessons["links"], LINKS)
    stamp = sha256(
        b"fari9/more" + bytes.fromhex(pin) + lessons["roots"].tobytes()
    ).hexdigest()
    short = []
    extra = []
    for a in artists:
        x = features(a, a["raw"])
        initial = sing(x, a["atoms"])
        long = sing(x, a["atoms"], cost=0)
        if any(
            len(w) >= 5 or t[: len(w)] != w for w, t in zip(initial, long, strict=True)
        ):
            raise ValueError("missing extra sign")
        short.append(initial)
        extra.append([t[len(w)] for w, t in zip(initial, long, strict=True)])
    return stamp, short, np.array(extra)


def rehearse(folder, workers):
    artists, _, pin = load(folder)
    lessons = read(folder / "lessons.npz")
    stamp, short, extra = practice(artists, lessons, pin)

    def contact(link):
        i, (a, b) = link
        tok = Tokenizer.from_file(str(NOTATION))
        data = []
        with circuit(stamp, str(a), str(b)) as ch:
            for j, (src, dst, side, peer) in enumerate(
                ((a, b, "a", "b"), (b, a, "b", "a"))
            ):
                idx = 2 * i + j
                x, y = lesson_data(lessons, idx, 0, artists[dst])
                # Bind to the prior received sensory examples, including any word collisions.
                raw = artists[src]["raw"]
                cards = lessons["reply"][idx, 0]
                rows = [np.flatnonzero((raw == card).all(1)).item() for card in cards]
                sent = word_stream([short[src][k] for k in rows])
                heard, prior = frame(ch, tok, side, "teach", sent)
                verify(counts(parse(heard, len(rows))), x)
                question, cite = frame(
                    ch, tok, peer, "which", np.arange(len(rows)), prior
                )
                more = extra[src, np.asarray(rows)[question]]
                reply, _ = frame(ch, tok, side, "clarify", more, cite)
                data.append((weight(x, y, reply), reply))
            if ch.count != 6:
                raise ValueError("missing practice frames")
            return ch.root, ch.count, data

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(contact, enumerate(PAIRS)))
    strengths, replies = zip(*(row for p in pairs for row in p[2]), strict=True)
    save(
        folder / "rehearsal.npz",
        pin=stamp,
        links=LINKS,
        roots=[p[0] for p in pairs],
        frames=[p[1] for p in pairs],
        weight=strengths,
        more=replies,
    )


def score(folder):
    artists, seed, pin = load(folder)
    lessons = read(folder / "lessons.npz")
    stamp, short, practice_more = practice(artists, lessons, pin)
    rehearsal = read(folder / "rehearsal.npz")
    verify(rehearsal["pin"], stamp)
    record = read(folder / "weighted.npz")
    verify(
        record["pin"],
        sha256(bytes.fromhex(stamp) + rehearsal["roots"].tobytes()).hexdigest(),
    )
    verify(record["links"], LINKS)
    views, words, extra = materials(artists, seed)
    mask = []
    outcomes = []
    for k, (src, dst) in enumerate(LINKS):
        order, options, random = problem(seed, src, dst)
        x, y = lesson_data(lessons, k, 0, artists[dst])
        rows = [
            np.flatnonzero((artists[src]["raw"] == c).all(1)).item()
            for c in lessons["reply"][k, 0]
        ]
        verify(rehearsal["more"][k], practice_more[src, rows])
        verify(x, counts([short[src][r] for r in rows]))
        strength = weight(x, y, rehearsal["more"][k])
        verify(strength, rehearsal["weight"][k])
        bag = counts([words[src][r] for r in order])
        verify(record["heard"][k], bag)
        candidates = views[dst][options]
        base, margin = rank(x, y, bag, candidates)
        live = challenge(margin)
        additional = extra[src, order[live]]
        verify(record["replies"][k, 0], additional)
        verify(record["replies"][k, 1], extra[src, order[random]])

        def changed(ids, reply, factor, x=x, y=y, bag=bag, candidates=candidates):
            return rank(x, y, amend(bag, ids, reply, factor), candidates)[0]

        pred = [
            base,
            changed(live, additional, 1),
            changed(random, record["replies"][k, 1], 1),
            changed(live, additional, strength),
        ]
        verify(record["answers"][k], pred)
        pred.extend(
            (
                changed(live, additional, 0.25),
                changed(live, np.roll(additional, 1), strength),
            )
        )
        outcomes.append(options[np.arange(64), np.stack(pred)] == order)
        mask.append(HELD[order])
    data = np.stack(outcomes).transpose(1, 0, 2)
    keys = ("ordinary", "full", "random", "weighted", "quarter", "shifted")
    counts_by_weight = Counter(rehearsal["weight"].tolist())
    return {
        "seed": seed,
        "weights": dict(sorted(counts_by_weight.items())),
        "frames": int(sum(r["frames"].sum() for r in (lessons, rehearsal, record))),
        "comparison": {
            name: changes(row, data[3], np.stack(mask))
            for name, row in zip(keys, data, strict=True)
        },
    }


if __name__ == "__main__":
    import json

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("run", "score"))
    parser.add_argument("folder", type=Path)
    parser.add_argument("--workers", type=int, default=4)
    args = parser.parse_args()
    if args.stage == "score":
        print(json.dumps(score(args.folder), indent=2))
    else:
        rehearse(args.folder, args.workers)
