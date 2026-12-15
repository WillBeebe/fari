"""Private schedule and offline oracle. Never imported in the learner process."""

from dataclasses import dataclass

import numpy as np

from .lightbox import observe
from .speech import require
from .teaching import load_table

SEED = 614231
N = 506
INPUTS = ((0, 1, 2, 3), (3, 4, 5, 0))
BITS = (np.arange(256)[:, None] >> np.arange(8) & 1).astype(np.uint8)


def roster():
    return np.array(
        [
            [(i + k * d) % 23 for k in (-1, 1, 0, 2, 3)]
            for d in range(1, 23)
            for i in range(23)
        ],
        dtype=np.uint8,
    )


def alphabets(path):
    if path is None:
        rng = np.random.default_rng(871)
        books = np.array(
            [rng.choice(16, 2, replace=False) for _ in range(23 * 9)]
        ).reshape(23, 9, 2)
        return {
            "books": books,
            "anchors": books,
            "emissions": np.repeat(books[..., None], 8, axis=3),
            "glyphs": np.tile(np.eye(16), (23, 1, 1)),
        }
    table = load_table(path)
    require(table["books"].shape == (23, 9, 2), "shape")
    for k in ("books", "anchors", "emissions"):
        v = table[k]
        require(
            v.dtype.kind in "iu" and v.min() >= 0 and v.max() < 16, "bad sensor values"
        )
    require(
        np.all(np.diff(table["books"].astype(int), axis=2) != 0), "collapsed alphabet"
    )
    for k in ("anchors", "emissions"):
        v = table[k].reshape(23, 9, -1, 1)
        require((v == table["books"][:, :, None, :]).any(-1).all(), "unknown symbol")
    return table


def preferences(table):
    # A local, deterministic order used only to resolve equal counts.
    g = table["glyphs"]
    return np.argsort(-np.sum(g * g[:, :1], axis=2), axis=1, kind="stable").astype(
        np.uint8
    )


def law(rng):
    supports = []
    while len(supports) < 3:
        row = tuple(sorted(rng.choice(8, 3, replace=False).tolist()))
        if row[0] < 4 <= row[-1] and row not in supports:
            supports.append(row)
    # Three distinct odd-weight rows are independent over GF(2).
    return np.bitwise_xor.reduce(BITS[:, np.array(supports)], axis=-1) ^ rng.integers(
        2, size=3, dtype=np.uint8
    )


def encode(code, values):
    return code[np.arange(len(code)), values].astype(np.uint8)


def flip(y, book, position):
    z = y.copy()
    lo, hi = book[position]
    require(
        np.all((z[:, position] == lo) | (z[:, position] == hi)), "outside lamp alphabet"
    )
    z[:, position] = np.where(z[:, position] == lo, hi, lo)
    return z


@dataclass
class World:
    first: np.ndarray
    observations: np.ndarray
    messages: np.ndarray
    x: np.ndarray
    lamp: np.ndarray
    anchors: np.ndarray
    index: np.ndarray
    position: int
    number: int

    def oracle(self, other=False):
        # Regenerate independently after the last forecast. No answer arrays on disk.
        return law(np.random.default_rng([SEED + self.number, 9 if other else 4]))[
            self.index
        ]


def world(table, roles, n):
    a, b = map(int, roles[:2])
    key = SEED + n

    def rng(j):
        return np.random.default_rng([key, j])

    channels = [
        (s, lane) for s, group in zip((a, b), INPUTS, strict=True) for lane in group
    ]
    channels.extend([(a, 6), (b, 7), (a, 8)])

    def take(name):
        return np.stack([table[name][s, k] for s, k in channels]).astype(np.uint8)

    anchors = take("anchors")
    book = take("books")
    codes = np.where((anchors[:, :1] != anchors[:, 1:]), anchors, book)
    x = encode(codes[:8], BITS)
    idx = rng(0).permutation(256)[:48]
    obs = np.column_stack(
        [
            observe(
                table["emissions"][s], group, BITS[idx, 4 * j : 4 * j + 4], rng(1 + j)
            )
            for j, (s, group) in enumerate(zip((a, b), INPUTS, strict=True))
        ]
    ).astype(np.uint8)
    observed_index = (obs != codes[None, :8, 0]).astype(int) @ (1 << np.arange(8))
    require(np.array_equal(x[observed_index], obs), "unrecognized input")
    # Reserve every original event and every sensed word, including misreadings.
    unseen = np.setdiff1d(np.arange(256), np.r_[idx, observed_index])
    fresh = rng(3).permutation(unseen)[:160]
    require(len(fresh) == 160 and len(set(fresh)) == 160, "query collision")
    labels = law(rng(4))[idx]
    lamps = np.column_stack(
        [
            observe(table["emissions"][s], [6 + j], labels[:, j : j + 1], rng(5 + j))
            for j, s in enumerate((a, b, a))
        ]
    ).astype(np.uint8)
    return World(
        idx,
        obs,
        lamps,
        x,
        codes[8:],
        anchors[8:],
        np.r_[idx, fresh],
        int(rng(8).integers(3)),
        n,
    )


def check_blocks(blocks):
    """Reject overlap across blocks while allowing sensor collisions inside the first."""
    seen = set()
    for i, (data, rows) in enumerate(zip(blocks, (48, 48, 48, 64), strict=True)):
        require(data.shape == (rows, 8), "missing inputs")
        entries = set(map(bytes, data.astype(np.uint8)))
        require(
            (i == 0 or len(entries) == rows) and not (entries & seen),
            "replayed example",
        )
        seen.update(entries)
