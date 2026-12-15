from itertools import combinations

import numpy as np

_SUBSETS = tuple(s for k in range(1, 4) for s in combinations(range(8), k))
_SIZES = np.array([len(s) for s in _SUBSETS])
_POSITIONS = np.array([s + (255,) * (3 - len(s)) for s in _SUBSETS], dtype=np.uint8)
_WEIGHTS = np.array([1, 2, 4], dtype=np.intp)
_ROWS = np.arange(3)


def _matrix(a, width, rows=None):
    a = np.asarray(a)
    if a.ndim != 2 or a.shape[1] != width or (rows is not None and len(a) != rows):
        raise ValueError("Invalid glyph matrix shape")
    if not np.issubdtype(a.dtype, np.integer) or np.any((a < 0) | (a > 15)):
        raise ValueError("Glyphs must be integers in [0, 15]")
    return a.astype(np.uint8, copy=False)


def _extremes(a, order, rank):
    r = rank[a]
    first = order[r.min(axis=0)]
    last = order[r.max(axis=0)]
    if np.any((a != first) & (a != last)):
        raise ValueError("Each column may contain at most two distinct glyphs")
    return first, last


def _bins(x, positions, first):
    different = x[:, np.minimum(positions, 7)] != first
    return (different & (positions != 255)) @ _WEIGHTS


def fit(x, y, order):
    x = _matrix(x, 8, 48)
    y = _matrix(y, 3, 48)
    order = np.asarray(order)
    if (
        order.shape != (16,)
        or not np.issubdtype(order.dtype, np.integer)
        or not np.array_equal(np.sort(order), np.arange(16))
    ):
        raise ValueError("order must be an integer permutation of 0..15")
    order = order.astype(np.uint8, copy=False)
    rank = order.argsort()
    x_first, _ = _extremes(x, order, rank)
    y_first, y_last = _extremes(y, order, rank)

    first = np.where(_POSITIONS == 255, 255, x_first[np.minimum(_POSITIONS, 7)])
    bins = _bins(x, _POSITIONS, first).T
    labels = (y != y_first).T[:, None, :]
    offsets = np.arange(3 * len(_SUBSETS)).reshape(3, -1, 1)
    codes = (offsets * 8 + bins) * 2 + labels
    counts = np.bincount(codes.ravel(), minlength=offsets.size * 16)
    counts = counts.reshape(3, -1, 8, 2)

    mistakes = counts.min(axis=-1).sum(axis=-1)
    best = (mistakes + _SIZES).argmin(axis=1)
    local = counts[_ROWS, best]
    totals = local.sum(axis=1)
    majority = np.where(totals[:, 1] > totals[:, 0], y_last, y_first)
    table = np.where(local[:, :, 1] > local[:, :, 0], y_last[:, None], y_first[:, None])
    table = np.where(local.sum(axis=-1) == 0, majority[:, None], table)

    state = np.empty((3, 15), dtype=np.uint8)
    state[:, :3] = _POSITIONS[best]
    state[:, 3:6] = first[best]
    state[:, 6:14] = table
    state[:, 14] = majority
    return state


def predict(state, q):
    state = np.asarray(state)
    if state.shape != (3, 15) or state.dtype != np.uint8:
        raise ValueError("state must be a (3, 15) uint8 array")
    q = _matrix(q, 8)
    bins = _bins(q, state[:, :3], state[:, 3:6])
    return state[_ROWS, 6 + bins]
