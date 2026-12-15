import numpy as np


def interval(before, after, valid):
    """Return mean world accuracies and a paired bootstrap interval for gain."""
    for name, matrix in (("before", before), ("after", after), ("valid", valid)):
        if type(matrix) is not np.ndarray or matrix.dtype != np.bool_:
            raise TypeError(f"{name} must be a boolean ndarray")
        if matrix.shape != (506, 16):
            raise ValueError(f"{name} must have shape (506, 16)")

    counts = valid.sum(axis=1)
    keep = counts > 0
    if not keep.any():
        raise ValueError("at least one cell must be valid")

    counts = counts[keep]
    before_acc = (before & valid).sum(axis=1)[keep] / counts
    after_acc = (after & valid).sum(axis=1)[keep] / counts
    gains = after_acc - before_acc
    worlds = gains.size

    rng = np.random.default_rng(712900)
    samples = np.empty(10_000)
    for start in range(0, samples.size, 128):
        batch = samples[start : start + 128]
        indices = rng.integers(worlds, size=(batch.size, worlds))
        batch[:] = gains[indices].mean(axis=1)

    tail = 0.05 / (2 * 4)
    return {
        "worlds": int(worlds),
        "before": float(before_acc.mean()),
        "after": float(after_acc.mean()),
        "gain": float(gains.mean()),
        "bounds": np.quantile(samples, [tail, 1 - tail]).tolist(),
    }
