"""Contact between communities. Only the listener sees the fit and the translator."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from itertools import combinations
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .curiosity import choose
from .islands import name
from .lexicon import fit, translate
from .soundings import ISLANDS, perceive, samples
from .teaching import NOTATION, frame
from .transport import circuit

HOME = {seat: i for i, seats in enumerate(ISLANDS) for seat in seats}
PAIRS = [(a, b) for a, b in combinations(range(23), 2) if HOME[a] != HOME[b]]
LINKS = [link for a, b in PAIRS for link in ((a, b), (b, a))]
BUDGET = 6
MENU = 24


def save(path, **data):
    with path.open("xb") as f:
        np.savez_compressed(f, **data)


def read(path):
    with np.load(path, allow_pickle=False) as archive:
        return dict(archive)


def utter(state, observations):
    return name(observations, state[:3], state[3:].reshape(3, 4))


def meet(channel, tok, side, menu, examples, listener, active):
    other = "b" if side == "a" else "a"
    foreign, ref = frame(channel, tok, side, "say", menu)
    asked = []
    native = np.empty((0, 3), int)
    evidence = []
    for _ in range(BUDGET):
        index = choose(foreign, asked, native) if active else len(asked)
        question, cite = frame(channel, tok, other, "which", foreign[index], ref)
        # Speaker sees only the referenced question. Match by word, never by row number.
        answer = examples[tuple(question)]
        received, _ = frame(channel, tok, side, "clarify", answer, cite)
        if received.shape != (88,):
            raise ValueError("invalid demonstration length")
        local = utter(listener, perceive(received))
        if np.any(local < 0):
            raise ValueError("unreadable full demonstration")
        asked.append(index)
        evidence.append(received)
        native = np.vstack((native, local))
    order, table = fit(foreign[asked], native)
    return {
        "menu": foreign,
        "asked": asked,
        "sketches": evidence,
        "aligned": native,
        "order": order,
        "table": table,
    }


def load_islands(folder):
    worlds = [read(folder / f"island-{i}.npz") for i in range(4)]
    stamp = sha256(b"fari8/reunion")
    states = np.empty((23, 15), int)
    seed = int(worlds[0]["seed"])
    for group, sa in zip(worlds, ISLANDS, strict=True):
        if not np.array_equal(group["seats"], sa) or int(group["seed"]) != seed:
            raise ValueError("island mismatch")
        states[list(sa)] = group["states"][-1]
        for field in ("states", "roots", "binding", "cards"):
            stamp.update(group[field].tobytes())
    return worlds, states, seed, stamp.hexdigest()


def archive(folder, path, stamp, pairs, rows):
    data = {key: np.array([r[key] for r in rows]) for key in rows[0]}
    save(
        folder / path,
        stamp=stamp,
        links=LINKS,
        frames=[p[0] for p in pairs],
        roots=[p[1] for p in pairs],
        **data,
    )


def contact(folder, workers):
    worlds, states, seed, stamp = load_islands(folder)

    def pair(link):
        a, b = link
        tok = Tokenizer.from_file(str(NOTATION))
        meetings = []
        with circuit(stamp, str(a), str(b)) as ch:
            for src, dst, side in ((a, b, "a"), (b, a, "b")):
                rng = np.random.default_rng([seed, src, dst, 28])
                island = worlds[HOME[src]]
                subset = rng.choice(len(island["cards"]), MENU, replace=False)
                menu = utter(states[src], island["local"][subset])
                examples = {
                    tuple(w): island["cards"][k]
                    for w, k in zip(menu, subset, strict=True)
                }
                for active in (True, False):
                    meetings.append(
                        meet(ch, tok, side, menu, examples, states[dst], active)
                    )
            if ch.count != 4 * (1 + 2 * BUDGET):
                raise ValueError("missing query frames")
            return ch.count, ch.root, meetings

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(pair, PAIRS))
    archive(folder, "contact.npz", stamp, pairs, [row for p in pairs for row in p[2]])


def reload_fit(folder, stamp):
    fitlog = read(folder / "contact.npz")
    if str(fitlog["stamp"]) != stamp or not np.array_equal(fitlog["links"], LINKS):
        raise ValueError("different dialect generation")
    return fitlog


def return_words(ch, tok, side, predicted, ref):
    """Three glyphs and a three-bit availability mask per word."""
    other = "b" if side == "a" else "a"
    bits = np.array([1, 2, 4])
    mask = (predicted >= 0) @ bits
    block = np.column_stack((mask, np.maximum(0, predicted)))
    received, _ = frame(ch, tok, other, "echo", block, ref)
    return np.where((received[:, :1] & bits) != 0, received[:, 1:], -1)


def exam(folder, workers):
    _, states, seed, stamp = load_islands(folder)
    lessons = reload_fit(folder, stamp)
    charts = np.array([[o[2] for o in samples(i, seed, exam=True)] for i in range(4)])
    pin = sha256(bytes.fromhex(stamp) + lessons["roots"].tobytes()).hexdigest()

    def pair(item):
        index, (a, b) = item
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(pin, str(a), str(b)) as ch:
            for j, (src, dst, side) in enumerate(((a, b, "a"), (b, a, "b"))):
                order = np.random.default_rng([seed, src, dst, 47]).permutation(
                    len(charts[0])
                )
                spoken = utter(states[src], charts[HOME[src], order])
                # Only a receiver copy of the bare words and a reopened table enter translate.
                heard, ref = frame(ch, tok, side, "say", spoken)
                answers = []
                for k in (4 * index + 2 * j, 4 * index + 2 * j + 1):
                    guesses = translate(heard, lessons["order"][k], lessons["table"][k])
                    answers.append(return_words(ch, tok, side, guesses, ref))
                rows.append({"permutation": order, "exam": heard, "answers": answers})
            if ch.count != 6:
                raise ValueError("missing exam frames")
            return ch.count, ch.root, rows

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(pair, enumerate(PAIRS)))
    archive(folder, "exam.npz", stamp, pairs, [row for p in pairs for row in p[2]])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("contact", "exam", "duet"))
    parser.add_argument("folder", type=Path)
    parser.add_argument("--workers", type=int, default=4)
    args = parser.parse_args()
    if args.stage == "duet":
        from .duet import duet

        duet(args.folder, args.workers)
    else:
        {"contact": contact, "exam": exam}[args.stage](args.folder, args.workers)


if __name__ == "__main__":
    main()
