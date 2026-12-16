import numpy as np

_WINDOW = np.hanning(2000)
_FREQS = np.fft.rfftfreq(2000, 1 / 16000)
_BANDS = tuple(np.abs(_FREQS - f) <= 14 for f in (262, 330, 392, 524, 660, 784))
_SCALE = 2 / _WINDOW.sum() / 900


def measure(rgb, pcm):
    if (
        not isinstance(rgb, np.ndarray)
        or rgb.shape != (24, 36, 3)
        or rgb.dtype != np.uint8
    ):
        raise ValueError("Expected uint8 rgb of shape (24, 36, 3)")
    if not isinstance(pcm, np.ndarray) or pcm.shape != (2000,) or pcm.dtype != np.int16:
        raise ValueError("Expected int16 pcm of shape (2000,)")

    body = rgb[4:]
    strips = body.reshape(20, 3, 12, 3).mean(axis=(0, 2, 3)) / 3
    channels = body.mean(axis=(0, 1)) / 3
    amplitudes = np.abs(np.fft.rfft(pcm * _WINDOW)) * _SCALE
    values = (
        rgb[:4].mean() / 17,
        *strips,
        *channels,
        *(amplitudes[band].max() for band in _BANDS),
    )
    return tuple(map(int, np.clip(np.rint(values), 0, 15)))
