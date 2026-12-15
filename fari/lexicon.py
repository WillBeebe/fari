from itertools import permutations

import numpy as np


def _validate(a, name, shape, low=0, high=15):
    if not isinstance(a, np.ndarray) or not np.issubdtype(a.dtype, np.integer):
        raise TypeError(f"{name} must be an integer NumPy array")
    if a.ndim != len(shape) or any(
        s is not None and s != d for s, d in zip(shape, a.shape)
    ):
        raise ValueError(f"invalid {name} shape")
    a = np.asarray(a)
    if a.size and (int(a.min()) < low or int(a.max()) > high):
        raise ValueError(f"{name} values must be in [{low}, {high}]")
    return a.astype(int, copy=False)


def fit(x, y):
    x = _validate(x, "x", (None, 3))
    y = _validate(y, "y", x.shape)

    counts = np.zeros((3, 3, 16, 16), dtype=int)
    for j in range(3):
        for i in range(3):
            np.add.at(counts[j, i], (x[:, i], y[:, j]), 1)

    errors = (
        2 * len(x) - counts.max(axis=3).sum(axis=2) - counts.max(axis=2).sum(axis=2)
    )
    cols = np.arange(3)
    best = min(permutations(range(3)), key=lambda p: errors[cols, p].sum())
    order = np.array(best, dtype=int)

    aligned = counts[cols, order]
    table = aligned.argmax(axis=2)
    table[aligned.sum(axis=2) == 0] = -1
    return order, table


def translate(words, order, table):
    words = _validate(words, "words", (None, 3))
    order = _validate(order, "order", (3,), 0, 2)
    table = _validate(table, "table", (3, 16), -1, 15)
    if np.unique(order).size != 3:
        raise ValueError("order must be a permutation of 0, 1, 2")
    return table[np.arange(3), words[:, order]]
