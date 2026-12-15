import numpy as np

from .heritage_fit import fit, predict


def _check_uint8(name, array, shape, upper=15):
    if not isinstance(array, np.ndarray) or array.dtype != np.uint8:
        raise ValueError(f"{name} must be a uint8 array")
    if array.shape != shape:
        raise ValueError(f"{name} must have shape {shape}")
    if np.any(array > upper):
        raise ValueError(f"{name} values must be in 0..{upper}")


def _check_inputs(state, x):
    _check_uint8("state", state, (3, 15), 255)
    _check_uint8("x", x, (48, 8))


def challenge(state, x, scout):
    _check_inputs(state, x)
    _check_uint8("scout", scout, (48, 3))
    return (predict(state, x) != scout).astype(np.uint8)


def revise(state, x, mask, prior, roots, readings, order):
    _check_inputs(state, x)
    _check_uint8("mask", mask, (48, 3), 1)
    _check_uint8("readings", readings, (4, 48, 3))
    _check_uint8("order", order, (16,))

    if np.unique(order).size != 16:
        raise ValueError("order must be a permutation of 0..15")
    if (
        not isinstance(prior, (int, np.integer))
        or np.asarray(prior).dtype.kind not in "iu"
        or not 0 <= int(prior) <= 22
    ):
        raise ValueError("prior must be an integer in 0..22")
    if (
        not isinstance(roots, np.ndarray)
        or roots.shape != (4,)
        or roots.dtype.kind not in "iu"
        or np.any(roots < 0)
        or np.any(roots > 22)
    ):
        raise ValueError("roots must be an integer array of shape (4,) in 0..22")

    new = state.copy()
    changed = np.zeros(3, dtype=bool)
    unique = (roots[:, None] == roots[None, :]).sum(axis=1) == 1
    independent = unique & (roots != int(prior))
    votes = readings[independent]

    if len(votes) < 3 or not mask.any():
        return new, changed

    inherited = predict(state, x)
    glyphs = np.arange(16, dtype=np.uint8)
    counts = (votes[..., None] == glyphs).sum(axis=0)
    resolved = counts.max(axis=-1) * 2 > len(votes)
    targets = counts.argmax(axis=-1).astype(np.uint8)
    targets[~resolved] = inherited[~resolved]

    candidate = fit(x, targets, order)
    proposed = predict(candidate, x)
    old_errors = np.count_nonzero(inherited != targets, axis=0)
    new_errors = np.count_nonzero(proposed != targets, axis=0)

    changed = mask.any(axis=0) & resolved.all(axis=0) & (old_errors - new_errors >= 3)
    new[changed] = candidate[changed]
    return new, changed
