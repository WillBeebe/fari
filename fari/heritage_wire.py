"""Transient encrypted teaching and exam sessions. A session never spans generations."""

from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256

import numpy as np
from tokenizers import Tokenizer

from .speech import require
from .teaching import NOTATION, frame
from .transport import circuit


def deliver(jobs, pin, workers):
    # Each job is (world, role, source, destination, tuple of teaching blocks).
    groups = defaultdict(list)
    for n, role, a, b, blocks in jobs:
        groups[tuple(sorted((int(a), int(b))))].append((n, role, int(a), blocks))

    def one(item):
        (a, b), entries = item
        tok = Tokenizer.from_file(str(NOTATION))
        got = {}
        with circuit(pin, f"seat-{a}", f"seat-{b}") as ch:
            for n, role, sender, blocks in entries:
                values = []
                ref = None
                for block in blocks:
                    side = sender
                    data, ref = frame(
                        ch,
                        tok,
                        "a" if side == a else "b",
                        "say" if role == "exam" else "teach",
                        block,
                        ref,
                    )
                    require(np.array_equal(data, block), "altered handoff")
                    values.append(data.astype(np.uint8))
                got[n, role] = tuple(values)
            return ch.count, ch.root, got

    received = {}
    roots = set()
    count = 0
    with ThreadPoolExecutor(workers) as pool:
        for size, root, items in pool.map(one, sorted(groups.items())):
            require(
                root and root not in roots and not received.keys() & items.keys(),
                "duplicate receipt",
            )
            roots.add(root)
            count += size
            received.update(items)
    require(
        count == sum(len(j[-1]) for j in jobs) and len(received) == len(jobs),
        "missing message",
    )
    return received, {
        "frames": count,
        "sessions": len(roots),
        "roots": sha256("".join(sorted(roots)).encode()).hexdigest(),
    }


def founding(roles, x, y, pin, workers):
    jobs = []
    for n, (a, b, c, _, _) in enumerate(roles):
        jobs.append((n, "a", a, c, (x[n, :, :4], y[n][:, [0, 2]])))
        jobs.append((n, "b", b, c, (x[n, :, 4:], y[n, :, 1:2])))
    got, rec = deliver(jobs, pin, workers)
    xs, ys = [], []
    for n in range(len(roles)):
        (u, v), (w, z) = got[n, "a"], got[n, "b"]
        xs.append(np.column_stack([u, w]))
        ys.append(np.column_stack([v[:, 0], z[:, 0], v[:, 1]]))
    return np.stack(xs), np.stack(ys), rec


def lesson(seats, x, y, pin, workers):
    jobs = [
        (n, "teach", a, b, (x[n, :, :4], x[n, :, 4:], y[n]))
        for n, (a, b) in enumerate(seats)
    ]
    got, rec = deliver(jobs, pin, workers)
    pairs = [got[n, "teach"] for n in range(len(seats))]
    return (
        np.stack([np.column_stack([u, w]) for u, w, _ in pairs]),
        np.stack([v for _, _, v in pairs]),
        rec,
    )


def exam(seats, q, pin, workers, returning=False):
    if returning:
        jobs = [(n, "exam", a, 23, (q[n],)) for n, a in enumerate(seats)]
    else:
        jobs = [
            (n, "exam", 23, a, (q[n, :, :4], q[n, :, 4:])) for n, a in enumerate(seats)
        ]
    got, rec = deliver(jobs, pin, workers)
    return np.stack([np.column_stack(got[n, "exam"]) for n in range(len(seats))]), rec
