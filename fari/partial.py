import itertools

import numpy as np


def fit_partial(x, y):
    for name, a, lower in (("x", x, 0), ("y", y, -1)):
        if not isinstance(a, np.ndarray) or a.dtype.kind not in "iu":
            raise TypeError(f"{name} must be an integer ndarray")
        if a.ndim != 2 or a.shape[1] != 3:
            raise ValueError(f"{name} must have shape (n, 3)")
        if np.any(a < lower) or np.any(a > 15):
            raise ValueError(f"{name} glyphs must be in {lower}..15")
    if x.shape != y.shape:
        raise ValueError("x and y must have the same shape")

    x = np.asarray(x, dtype=np.intp)
    y = np.asarray(y, dtype=np.intp)
    costs = np.empty((3, 3), dtype=np.intp)
    tables = np.empty((3, 3, 16), dtype=np.intp)

    for j, target in enumerate(y.T):
        observed = target != -1
        t = target[observed]
        for i, source in enumerate(x.T):
            pairs = 16 * source[observed] + t
            counts = np.bincount(pairs, minlength=256).reshape(16, 16)
            best = counts.max(axis=1)
            costs[j, i] = 2 * t.size - best.sum() - counts.max(axis=0).sum()
            tables[j, i] = np.where(best > 0, counts.argmax(axis=1), -1)

    slots = np.arange(3)
    order = min(itertools.permutations(range(3)), key=lambda p: costs[slots, p].sum())
    return np.array(order), tables[slots, order]
