import numpy as np


def _array(value):
    if not isinstance(value, np.ndarray):
        raise TypeError("expected a NumPy array")
    return np.asarray(value)


def suppress(pcm):
    pcm = _array(pcm)
    if pcm.dtype.kind != "i" or pcm.dtype.itemsize != 2:
        raise TypeError("pcm must contain signed 16-bit integers")
    if pcm.shape != (16000,):
        raise ValueError("pcm must have shape (16000,)")

    spectrum = np.fft.rfft(pcm.reshape(8, 2000), axis=1)
    magnitude = np.abs(spectrum)
    floor = np.percentile(magnitude, 35, axis=0, method="linear")
    gain = np.maximum(magnitude - floor, 0.0)
    np.divide(gain, magnitude, out=gain, where=magnitude > 0)

    samples = np.fft.irfft(spectrum * gain, n=2000, axis=1).ravel()
    return np.clip(np.rint(samples), -32768, 32767).astype(np.int16)


def _unit_rows(values):
    if values.dtype.kind not in "iu":
        raise TypeError("calibration and route arrays must contain integers")
    if values.min() < 0 or values.max() > 15:
        raise ValueError("nibble values must be in [0, 15]")

    rows = values.astype(np.float64)
    norms = np.linalg.norm(rows, axis=1, keepdims=True)
    norms[norms == 0] = 1.0
    return rows / norms


def choose(clean, raw, filtered):
    clean, raw, filtered = map(_array, (clean, raw, filtered))
    if clean.ndim != 2 or clean.shape[1] != 72 or clean.shape[0] < 2:
        raise ValueError("clean must have shape (n, 72) with n >= 2")
    if raw.shape != clean.shape or filtered.shape != clean.shape:
        raise ValueError("all three arrays must have the same shape")

    examples = _unit_rows(clean)

    def score(route):
        cosine = _unit_rows(route) @ examples.T
        same = cosine.diagonal().copy()
        np.fill_diagonal(cosine, -np.inf)
        return float(np.mean(same - cosine.max(axis=1)))

    scores = (score(raw), score(filtered))
    return int(scores[1] - scores[0] > 1e-9), scores
