"""Does the next question depend on the answer? Paired counterfactual replay."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .adapt import next_word
from .crossing import (
    HOME,
    LINKS,
    PAIRS,
    archive,
    load_islands,
    read,
    reload_fit,
    return_words,
    utter,
)
from .lexicon import translate
from .partial import fit_partial
from .soundings import perceive, samples
from .teaching import NOTATION, frame
from .transport import circuit

MASKS = [0, 0, 0, 1, 1, 1, 2, 2]


def restrict(sketch, mask):
    partial = sketch.copy()
    if mask == 0:
        partial[16:] = 0
    elif mask == 1:
        partial[:16] = 0
    elif mask != 2:
        raise ValueError("unexpected channel")
    return partial


def conversation(ch, tok, side, words, cards, listener, masks, replay=None):
    other = "b" if side == "a" else "a"
    menu, ref = frame(ch, tok, side, "say", words)
    asked = []
    aligned = np.empty((0, 3), int)
    received = []
    for i in range(len(MASKS)):
        index = next_word(menu, asked, aligned) if replay is None else replay[i]
        probe, cite = frame(ch, tok, other, "which", menu[index], ref)
        signal = restrict(cards[tuple(probe)], masks[i])
        reply, _ = frame(ch, tok, side, "clarify", signal, cite)
        received.append(reply)
        asked.append(index)
        aligned = np.vstack([aligned, utter(listener, perceive(reply))])
    order, table = fit_partial(menu[asked], aligned)
    return {
        "asked": asked,
        "sketches": received,
        "aligned": aligned,
        "order": order,
        "table": table,
        "masks": masks,
    }


def trial(folder, workers):
    worlds, states, seed, stamp = load_islands(folder)
    menus = reload_fit(folder, stamp)["menu"][::2]
    pin = sha256(b"fari8/partial" + bytes.fromhex(stamp) + menus.tobytes()).hexdigest()

    def pair(item):
        index, (a, b) = item
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(pin, str(a), str(b)) as ch:
            for j, (src, dst, side) in enumerate(((a, b, "a"), (b, a, "b"))):
                island = worlds[HOME[src]]
                words = utter(states[src], island["local"])
                cards = {
                    tuple(word): card
                    for word, card in zip(words, island["cards"], strict=True)
                }
                rng = np.random.default_rng([seed, src, dst, 81])
                ma, mb = rng.permutation(MASKS), rng.permutation(MASKS)
                args = ch, tok, side, menus[index * 2 + j], cards, states[dst]
                live = conversation(*args, ma)
                other = conversation(*args, mb)
                yoked = conversation(*args, ma, replay=other["asked"])
                rows.extend((live, other, yoked))
            if ch.count != 6 * (1 + 2 * len(MASKS)):
                raise ValueError("missing frames")
            return ch.count, ch.root, rows

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(pair, enumerate(PAIRS)))
    archive(folder, "partial.npz", stamp, pairs, [r for p in pairs for r in p[2]])


def test(folder, workers):
    _, states, seed, stamp = load_islands(folder)
    lessons = read(folder / "partial.npz")
    if str(lessons["stamp"]) != stamp or not np.array_equal(lessons["links"], LINKS):
        raise ValueError("different dialects")
    sights = np.array([[o[2] for o in samples(i, seed, exam=True)] for i in range(4)])
    pin = sha256(bytes.fromhex(stamp) + lessons["roots"].tobytes()).hexdigest()

    def pair(item):
        index, (a, b) = item
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(pin, str(a), str(b)) as ch:
            for j, (src, dst, side) in enumerate(((a, b, "a"), (b, a, "b"))):
                order = np.random.default_rng([seed, src, dst, 47]).permutation(
                    len(sights[0])
                )
                spoken = utter(states[src], sights[HOME[src], order])
                heard, ref = frame(ch, tok, side, "say", spoken)
                answers = []
                for arm in range(3):
                    k = 6 * index + 3 * j + arm
                    guesses = translate(heard, lessons["order"][k], lessons["table"][k])
                    answers.append(return_words(ch, tok, side, guesses, ref))
                rows.append({"exam": heard, "answers": answers, "permutation": order})
            if ch.count != 8:
                raise ValueError("missing answers")
            return ch.count, ch.root, rows

    with ThreadPoolExecutor(workers) as pool:
        pairs = list(pool.map(pair, enumerate(PAIRS)))
    archive(folder, "retest.npz", stamp, pairs, [r for p in pairs for r in p[2]])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("trial", "test"))
    parser.add_argument("folder", type=Path)
    parser.add_argument("--workers", type=int, default=4)
    args = parser.parse_args()
    (trial if args.stage == "trial" else test)(args.folder, args.workers)
