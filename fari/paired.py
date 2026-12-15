import numpy as np


def changes(base, adjusted, mask):
    arrays = (base, adjusted, mask)
    if not all(isinstance(a, np.ndarray) and a.dtype == np.bool_ for a in arrays):
        raise TypeError("base, adjusted and mask must be boolean NumPy arrays")
    if base.ndim != 2 or not (base.shape == adjusted.shape == mask.shape):
        raise ValueError("inputs must have the same two-dimensional shape")

    base, adjusted, mask = map(np.asarray, arrays)
    gains = np.count_nonzero(mask & ~base & adjusted, axis=1)
    losses = np.count_nonzero(mask & base & ~adjusted, axis=1)
    fixed = int(gains.sum())
    lost = int(losses.sum())
    n = int(np.count_nonzero(mask))
    before = int(np.count_nonzero(mask & base))

    return {
        "n": n,
        "before": before,
        "after": before + fixed - lost,
        "fixed": fixed,
        "lost": lost,
        "unchanged": n - fixed - lost,
        "improved_pairs": int(np.count_nonzero(gains > losses)),
        "regressed_pairs": int(np.count_nonzero(gains < losses)),
        "tied_pairs": int(np.count_nonzero(mask.any(axis=1) & (gains == losses))),
    }
