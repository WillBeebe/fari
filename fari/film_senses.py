import numpy as np


_HANN = np.hanning(800)
_FREQS = np.fft.rfftfreq(800, 1 / 16000)
_EDGES = np.geomspace(60, 7600, 33)
_COUNTS = np.maximum(1, np.histogram(_FREQS, bins=_EDGES)[0])


def describe(rgb, pcm):
    if (
        not isinstance(rgb, np.ndarray)
        or rgb.shape != (4, 36, 64, 3)
        or rgb.dtype.type is not np.uint8
    ):
        raise ValueError("Expected uint8 RGB array of shape (4, 36, 64, 3)")
    if (
        not isinstance(pcm, np.ndarray)
        or pcm.shape != (16000,)
        or pcm.dtype.type is not np.int16
    ):
        raise ValueError("Expected int16 PCM array of shape (16000,)")

    tiles = np.asarray(rgb).reshape(4, 4, 9, 4, 16, 3)
    vision = tiles.mean(axis=(0, 2, 4)).ravel() / 17.0

    chunks = np.asarray(pcm).reshape(20, 800) * _HANN
    magnitudes = np.abs(np.fft.rfft(chunks, axis=1)).mean(axis=0)
    sums = np.histogram(_FREQS, bins=_EDGES, weights=magnitudes)[0]
    audio = np.log1p(sums / _COUNTS)
    if peak := audio.max():
        audio *= 15.0 / peak

    return np.rint(np.concatenate((vision, audio))).astype(np.uint8)


def _nibbles(x):
    if (
        not isinstance(x, np.ndarray)
        or x.ndim != 2
        or x.shape[0] == 0
        or x.shape[1] != 80
        or x.dtype.kind not in "iu"
        or x.min() < 0
        or x.max() > 15
    ):
        raise ValueError("Expected a nonempty (n, 80) integer array in [0, 15]")
    return np.asarray(x, dtype=np.float64)


def _cosine(ref, query):
    norms = np.linalg.norm(query, axis=1)[:, None] * np.linalg.norm(ref, axis=1)
    scores = np.full_like(norms, -1.0)
    np.divide(query @ ref.T, norms, out=scores, where=norms > 0)
    return np.minimum(scores, 1.0)


def match(ref, query):
    ref, query = _nibbles(ref), _nibbles(query)
    vision = _cosine(ref[:, :48], query[:, :48])
    audio = _cosine(ref[:, 48:], query[:, 48:])
    combined = np.where(
        (vision < 0) | (audio < 0),
        np.maximum(vision, audio),
        (vision + audio) * 0.5,
    )
    return np.stack((vision, audio, combined), axis=-1)
