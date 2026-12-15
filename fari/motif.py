import numpy as np


def _matrix(a):
    a = np.asarray(a)
    if a.ndim != 2 or not a.shape[1] or a.dtype.kind not in "biuf":
        raise ValueError("expected a real matrix with at least one column")
    a = a.astype(np.float64, copy=True)
    if not np.isfinite(a).all() or (a < 0).any():
        raise ValueError("entries must be finite and nonnegative")
    return a


def _count(value, minimum):
    if (
        isinstance(value, bool)
        or not isinstance(value, (int, np.integer))
        or value < minimum
    ):
        raise ValueError(f"expected an integer >= {minimum}")
    return int(value)


def _scale(a, axis):
    peak = a.max(axis=axis, keepdims=True, initial=0.0)
    np.divide(a, peak, out=a, where=peak > 0)


def _inputs(x, atoms):
    x, h = _matrix(x), _matrix(atoms)
    if h.shape != (16, x.shape[1]):
        raise ValueError("dictionary must have shape (16, d)")
    _scale(h, 1)
    h /= np.maximum(np.linalg.norm(h, axis=1, keepdims=True), 1.0)
    return x, h


def learn(x, initial, steps=120):
    steps = _count(steps, 0)
    x, h = _inputs(x, initial)
    _scale(x, None)
    h[~h.any(axis=1)] = 1.0 / np.sqrt(h.shape[1])
    w = x @ h.T
    eps = 1e-12

    for _ in range(steps):
        w *= (x @ h.T) / np.maximum(w @ (h @ h.T), eps)
        updated = h * ((w.T @ x) / np.maximum((w.T @ w) @ h, eps))
        norms = np.linalg.norm(updated, axis=1, keepdims=True)
        np.divide(updated, norms, out=h, where=norms > 0)
        w *= norms.T

    return h


def sing(x, atoms, limit=5, cost=0.11):
    limit = _count(limit, 1)
    if (
        isinstance(cost, bool)
        or not isinstance(cost, (int, float, np.integer, np.floating))
        or not 0 <= cost < np.inf
    ):
        raise ValueError("cost must be finite and nonnegative")

    x, h = _inputs(x, atoms)
    valid = h.any(axis=1)
    if not valid.any():
        raise ValueError("at least one atom must be nonzero")
    _scale(x, 1)
    result = []

    for residual in x:
        energy = residual @ residual
        glyphs = []
        for _ in range(limit):
            correlations = h @ residual
            correlations[~valid] = -np.inf
            j = int(np.argmax(correlations))
            projection = max(0.0, float(correlations[j]))
            if glyphs and projection**2 / energy < cost:
                break
            glyphs.append(j)
            if energy == 0:
                break
            residual -= projection * h[j]
        result.append(tuple(glyphs))

    return result
