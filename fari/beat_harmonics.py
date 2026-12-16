import numpy as np


def _array(values):
    try:
        return np.asarray(values)
    except (TypeError, OverflowError) as exc:
        raise ValueError("Invalid array data") from exc


def _amplitudes(x):
    x = _array(x)
    if x.ndim not in (1, 2) or x.shape[-1] != 6 or x.size == 0:
        raise ValueError("Expected shape (6,) or (n, 6) with n > 0")
    if (
        x.dtype.kind not in "iuf"
        or not np.isfinite(x).all()
        or np.any(x < 0)
        or np.any(x > 1)
    ):
        raise ValueError("Amplitudes must be finite real numbers in [0, 1]")
    return x


def _expand(x):
    maxima = np.maximum(x[..., :3], x[..., 3:])
    return np.concatenate((x, maxima), axis=-1)


def expand(x):
    return _expand(_amplitudes(x))


def augment(x, y):
    x = _amplitudes(x)
    if x.ndim != 2:
        raise ValueError("Expected shape (n, 6) with n > 0")

    n = x.shape[0]
    y = _array(y)
    if y.shape != (n,) or y.dtype.kind not in "iu" or np.any(y < 0) or np.any(y > 3):
        raise ValueError("Expected shape (n,) with integer labels in [0, 3]")

    rows = np.tile(x, (3, 1))
    rows[n : 2 * n, :3] = 0
    rows[2 * n :, 3:] = 0
    return _expand(rows), np.tile(y, 3)
