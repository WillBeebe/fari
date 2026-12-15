"""A game played after the exam. Can strangers agree on two single-glyph nicknames?"""

from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256

import numpy as np
from tokenizers import Tokenizer

from .crossing import HOME, LINKS, PAIRS, load_islands, read, reload_fit, save, utter
from .lexicon import translate
from .soundings import samples
from .teaching import NOTATION, frame
from .transport import circuit

OBJECTS = [0, 11]
ROUNDS = 6
CHOICES = 16


def imitate(current, received, local, order, table, rng):
    """Resolve a proposed name through a known word. Unrecognized proposals carry no vote."""
    translated = translate(received[:, 1:], order, table)
    updated = current.copy()
    for nick, word in zip(received[:, 0], translated, strict=True):
        idx = np.flatnonzero(np.all(local == word, axis=1))
        if len(idx) == 1 and rng.random() < 0.5:
            updated[idx[0]] = nick
    return updated if updated[0] != updated[1] else current.copy()


def decide(codes, mine, heard):
    """Output 1 for same, 0 for different, -1 for an unknown sign."""
    return np.where(heard == codes[mine], 1, np.where(heard == codes[1 - mine], 0, -1))


def session(ch, tok, local, fits, streams):
    codes = np.stack([r.choice(16, 2, replace=False) for r in streams])
    history = [codes]
    for _ in range(ROUNDS):
        proposals = []
        for k, side in enumerate("ab"):
            proposal = streams[k].permutation(np.column_stack([codes[k], local[k]]))
            received, _ = frame(ch, tok, side, "teach", proposal)
            proposals.append(received)
        # Both choose simultaneously. The opposite direction has its own fitted translator.
        codes = np.stack(
            [
                imitate(codes[k], proposals[1 - k], local[k], *fits[1 - k], streams[k])
                for k in range(2)
            ]
        )
        history.append(codes)
    chosen = np.stack([r.integers(2, size=CHOICES) for r in streams])
    traffic = []
    for flip in (0, 1):
        received = []
        for k, side in enumerate("ab"):
            heard, _ = frame(ch, tok, side, "say", codes[k, chosen[k] ^ flip])
            received.append(heard)
        traffic.append(received)
    # One glyph per trial. Original and counterfactual predictions are independent.
    judged = [
        [decide(codes[k], chosen[k], heard[1 - k]) for k in range(2)]
        for heard in traffic
    ]
    return {"history": history, "chosen": chosen, "signals": traffic, "judged": judged}


def duet(folder, workers):
    _, states, seed, stamp = load_islands(folder)
    lessons = reload_fit(folder, stamp)
    exam = read(folder / "exam.npz")
    if str(exam["stamp"]) != stamp or not np.array_equal(exam["links"], LINKS):
        raise ValueError("different exam")
    pin = sha256(bytes.fromhex(stamp) + exam["roots"].tobytes()).hexdigest()
    scenes = np.array([[o[2] for o in samples(i, seed, exam=True)] for i in range(4)])[
        :, OBJECTS
    ]

    def pair(item):
        index, (a, b) = item
        streams = [np.random.default_rng([seed, i, j, 89]) for i, j in ((a, b), (b, a))]
        local = [utter(states[i], scenes[HOME[i]]) for i in (a, b)]
        fits = [
            (lessons["order"][k], lessons["table"][k])
            for k in (4 * index, 4 * index + 2)
        ]
        tok = Tokenizer.from_file(str(NOTATION))
        with circuit(pin, str(a), str(b)) as ch:
            row = session(ch, tok, local, fits, streams)
            if ch.count != 2 * ROUNDS + 4:
                raise ValueError("missing nickname frames")
            return {**row, "frames": ch.count, "roots": ch.root}

    with ThreadPoolExecutor(workers) as pool:
        rows = list(pool.map(pair, enumerate(PAIRS)))
    save(
        folder / "duet.npz",
        stamp=stamp,
        pairs=PAIRS,
        **{k: np.array([r[k] for r in rows]) for k in rows[0]},
    )
