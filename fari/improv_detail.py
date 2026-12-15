"""All 64 candidates and one more sign. A challenge never asks for an audio or pixel sketch."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .improv import (
    HOME,
    LINKS,
    NOTATION,
    PAIRS,
    SEATS,
    circuit,
    counts,
    features,
    frame,
    lesson_data,
    listen,
    load,
    parse,
    read,
    save,
    sing,
    unit,
    word_stream,
)
from .soundings import SCENES, sketch, stimulus

HALF = 32


def sights(seed, seat):
    rng = np.random.default_rng([seed, seat, 94])
    return np.stack(
        [sketch(*stimulus(HOME[seat], scene, rng.integers(2**31))) for scene in SCENES]
    )


def materials(artists, seed):
    raw = [sights(seed, i) for i in range(SEATS)]
    views = [features(a, x) for a, x in zip(artists, raw, strict=True)]
    words = []
    extra = []
    for x, a in zip(views, artists, strict=True):
        short = sing(x, a["atoms"])
        long = sing(x, a["atoms"], cost=0)
        if any(
            len(w) >= 5 or t[: len(w)] != w for w, t in zip(short, long, strict=True)
        ):
            raise ValueError("no available extra glyph")
        words.append(short)
        extra.append([t[len(w)] for w, t in zip(short, long, strict=True)])
    return views, words, np.array(extra)


def problem(seed, src, dst):
    rng = np.random.default_rng([seed, src, dst, 95])
    items = rng.permutation(64)
    options = np.stack([rng.permutation(64) for _ in items])
    return items, options, np.sort(rng.choice(64, HALF, replace=False))


def rank(x, y, bag, candidates):
    pred = unit(listen(x, y, bag))
    similarity = np.einsum("nd,nkd->nk", pred, candidates)
    best = np.partition(similarity, -2, axis=1)[:, -2:]
    return similarity.argmax(1), best[:, -1] - best[:, -2]


def challenge(margin):
    return np.sort(np.argsort(margin, kind="stable")[:HALF])


def amend(bag, selected, reply, amount=1.0):
    if len(np.unique(selected)) != HALF or len(reply) != HALF:
        raise ValueError("incomplete clarification")
    revised = bag.astype(float)
    revised[selected, reply] += amount
    return revised


def dispatch(folder, workers, calibrated=False):
    artists, seed, pin = load(folder)
    lessons = read(folder / "lessons.npz")
    if str(lessons["pin"]) != pin or not np.array_equal(lessons["links"], LINKS):
        raise ValueError("different peer model")
    stamp = sha256(
        b"fari9/more" + bytes.fromhex(pin) + lessons["roots"].tobytes()
    ).hexdigest()
    if calibrated:
        rehearsal = read(folder / "rehearsal.npz")
        if str(rehearsal["pin"]) != stamp or not np.array_equal(
            rehearsal["links"], LINKS
        ):
            raise ValueError("rehearsal does not match")
        stamp = sha256(bytes.fromhex(stamp) + rehearsal["roots"].tobytes()).hexdigest()
    views, words, extra = materials(artists, seed)

    def contact(pair):
        index, (a, b) = pair
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(stamp, str(a), str(b)) as ch:
            for k, (src, dst, side, peer) in enumerate(
                ((a, b, "a", "b"), (b, a, "b", "a"))
            ):
                order, options, random = problem(seed, src, dst)
                stream = word_stream([words[src][i] for i in order])
                signal, ref = frame(ch, tok, side, "say", stream)
                test = counts(parse(signal, 64))
                candidates = views[dst][options]
                x, y = lesson_data(lessons, 2 * index + k, 0, artists[dst])
                before, margin = rank(x, y, test, candidates)

                # Four nibbles per pair of answers are needed beyond 16 candidates.
                def answer(indices, peer=peer, ref=ref):
                    split = np.stack((indices // 16, indices % 16), axis=1)
                    actual, _ = frame(ch, tok, peer, "echo", split, ref)
                    return 16 * actual[:, 0] + actual[:, 1]

                decisions = [answer(before)]
                replies = []
                for ask in (challenge(margin), random):
                    indices = np.column_stack([ask // 16, ask % 16])
                    request, cite = frame(ch, tok, peer, "which", indices, ref)
                    positions = 16 * request[:, 0] + request[:, 1]
                    more = extra[src, order[positions]]
                    received, _ = frame(ch, tok, side, "clarify", more, cite)
                    replies.append(received)
                    updated = amend(test, ask, received)
                    decisions.append(answer(rank(x, y, updated, candidates)[0]))
                if calibrated:
                    strength = rehearsal["weight"][2 * index + k]
                    updated = amend(test, challenge(margin), replies[0], strength)
                    decisions.append(answer(rank(x, y, updated, candidates)[0]))
                rows.append((test, decisions, replies))
            if ch.count != (18 if calibrated else 16):
                raise ValueError("missing returns")
            return ch.root, ch.count, rows

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(contact, enumerate(PAIRS)))
    heard, answers, replies = zip(*(row for p in pairs for row in p[2]), strict=True)
    save(
        folder / ("weighted.npz" if calibrated else "detail.npz"),
        pin=stamp,
        links=LINKS,
        roots=[p[0] for p in pairs],
        frames=[p[1] for p in pairs],
        heard=heard,
        answers=answers,
        replies=replies,
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--workers", type=int, default=4)
    parser.add_argument("--calibrated", action="store_true")
    args = parser.parse_args()
    dispatch(args.folder, args.workers, args.calibrated)
