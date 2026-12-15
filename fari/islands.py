"""An iterated naming game. Each child receives one community's data on stdin."""

import argparse
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from hashlib import sha256
from io import BytesIO
from itertools import combinations, permutations
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .lexicon import fit
from .soundings import ISLANDS, TRAIN, personalize, samples
from .teaching import NOTATION, frame
from .transport import circuit

ORDERS = list(permutations(range(3)))
ROUNDS = 12
SEEDS = (81001, 81002, 81003)


def invent(logits):
    """One-to-one within a slot. Let the strongest associations choose first."""
    bids = logits.copy()
    table = np.empty((3, 4), int)
    for axis, board in enumerate(bids):
        for _ in range(4):
            value, glyph = divmod(int(board.argmax()), 16)
            table[axis, value] = glyph
            board[value, :] = -np.inf
            board[:, glyph] = -np.inf
    return table


def name(percepts, order, vocab):
    """Encode actual local observations. Erasures can never index a vocabulary."""
    words = vocab[np.arange(3), np.maximum(0, percepts)]
    return np.where(percepts < 0, -1, words)[..., order]


def infer(percepts, received):
    """Infer what a peer meant from her words and local perception alone."""
    order, table = fit(percepts, received)
    return order, table[np.argsort(order), :4]


def play(style, seed, scores, neutral):
    seats = ISLANDS[style]
    count = len(seats)
    assert scores.shape == neutral.shape == (count, 3, 4, 16)
    tokenizer = Tokenizer.from_file(str(NOTATION))
    rng = np.random.default_rng([seed, style, 17])
    noise = rng.gumbel(size=scores.shape) * 0.68
    vocab = np.array(list(map(invent, scores + noise)))
    plain = np.array(list(map(invent, neutral + noise)))
    order = rng.integers(0, len(ORDERS), size=count)
    memory = scores * 0.12
    ballots = np.zeros((count, 6))
    record = []
    observations = list(samples(style, seed))
    keys, cards, local = map(np.array, zip(*(o[:3] for o in observations)))
    if np.any(local < 0) or len(np.unique(local, axis=0)) != len(TRAIN):
        raise ValueError("ambiguous local training stimuli")
    binding = sha256(
        f"fari8:{style}:{seed}".encode() + scores.tobytes() + cards.tobytes()
    ).hexdigest()
    with ExitStack() as stack:
        pairs = {
            (i, j): stack.enter_context(circuit(binding, str(seats[i]), str(seats[j])))
            for i, j in combinations(range(count), 2)
        }
        for turn in range(ROUNDS + 1):
            rules = np.array(ORDERS)[order]
            record.append(np.column_stack([rules, vocab.reshape(count, 12)]))
            if turn == ROUNDS:
                break
            memory *= 0.52
            ballots *= 0.52
            for (i, j), channel in pairs.items():
                # Joint attention during local play only. Each partner sees the same scene.
                observed = rng.permutation(local)
                for src, dst, side in ((i, j, "a"), (j, i, "b")):
                    sent = name(observed, rules[src], vocab[src])
                    heard, _ = frame(channel, tokenizer, side, "say", sent)
                    alignment, usage = infer(observed, heard)
                    if np.any(usage < 0):
                        raise ValueError("missing local association")
                    memory[dst] += np.eye(16)[usage]
                    ballots[dst, ORDERS.index(tuple(alignment))] += 1
            # The form used by a seat herself also has one vote. Adoption is simultaneous.
            memory += np.eye(16)[vocab]
            ballots += np.eye(6)[order]
            playfulness = 0.83 * max(0, 1 - turn / 6)
            bids = memory + 0.16 * scores + playfulness * rng.gumbel(size=scores.shape)
            vocab = np.array(list(map(invent, bids)))
            order = (ballots + playfulness * rng.gumbel(size=ballots.shape)).argmax(
                axis=1
            )
        roots = np.array([ch.root for ch in pairs.values()])
        frames = sum(ch.count for ch in pairs.values())
        if frames != count * (count - 1) * ROUNDS:
            raise ValueError("missing local frames")
    return {
        "states": record,
        "plain": plain,
        "cards": cards,
        "keys": keys,
        "local": local,
        "roots": roots,
        "frames": frames,
        "binding": binding,
        "seats": seats,
        "seed": seed,
    }


def isolate(style, seed, scores, neutral, out):
    request = BytesIO()
    np.savez(request, scores=scores, neutral=neutral, style=style, seed=seed)
    raw = subprocess.check_output(
        [sys.executable, "-B", "-m", "fari.islands", "--child"],
        input=request.getvalue(),
    )
    with (out / f"island-{style}.npz").open("xb") as f:
        f.write(raw)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--child", action="store_true", help=argparse.SUPPRESS)
    action.add_argument("--study", type=Path)
    action.add_argument("--personal", type=Path)
    action.add_argument("--demo", action="store_true")
    parser.add_argument("--voice", type=Path)
    parser.add_argument("--out", type=Path)
    parser.add_argument("--seed", type=int, default=SEEDS[0])
    args = parser.parse_args()
    if args.child:
        with np.load(BytesIO(sys.stdin.buffer.read()), allow_pickle=False) as request:
            result = play(
                int(request["style"]),
                int(request["seed"]),
                request["scores"],
                request["neutral"],
            )
        buf = BytesIO()
        np.savez(buf, **result)
        sys.stdout.buffer.write(buf.getvalue())
        return
    if not args.out:
        parser.error("--out required")
    if args.study:
        if not args.voice:
            parser.error("--voice required for personal projection")
        personalize(args.study, args.voice, args.out)
        return
    if args.personal:
        with np.load(args.personal, allow_pickle=False) as f:
            scores, neutral = f["scores"], f["neutral"]
    else:
        scores = np.random.default_rng(8100).normal(size=(23, 3, 4, 16))
        neutral = scores
    args.out.mkdir(mode=0o700)
    with ThreadPoolExecutor(4) as pool:
        tasks = [
            pool.submit(
                isolate,
                i,
                args.seed,
                scores[list(seats)],
                neutral[list(seats)],
                args.out,
            )
            for i, seats in enumerate(ISLANDS)
        ]
        for task in tasks:
            task.result()


if __name__ == "__main__":
    main()
