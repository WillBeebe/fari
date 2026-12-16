import numpy as np


def _matrix(value):
    if np.ma.is_masked(value):
        raise ValueError("success matrices cannot contain masked entries")
    try:
        a = np.asarray(value)
    except (TypeError, OverflowError) as exc:
        raise ValueError("expected a success matrix") from exc
    if a.ndim != 2 or a.shape[0] != 23 or a.shape[1] == 0:
        raise ValueError("expected shape (23, n) with n > 0")
    if a.dtype.kind not in "biu" or not np.all((a == 0) | (a == 1)):
        raise ValueError("expected boolean or 0/1 integer entries")
    return a.astype(np.int8, copy=False)


def contrast(new, old):
    new, old = _matrix(new), _matrix(old)
    if new.shape != old.shape:
        raise ValueError("paired matrices must have equal shapes")

    change = new - old
    listener_delta = change.mean(axis=1)
    draws = np.random.default_rng(110003).integers(23, size=(10000, 23))
    lower, upper = np.percentile(listener_delta[draws].mean(axis=1), [2.5, 97.5])
    return {
        "gains": int(np.count_nonzero(change == 1)),
        "losses": int(np.count_nonzero(change == -1)),
        "delta": float(new.mean() - old.mean()),
        "lower": float(lower),
        "upper": float(upper),
    }
