"""Paired quiet and noisy recordings for the Phase X hearing trial."""

import numpy as np

from .ear_choice import choose, suppress
from .improv import HOME
from .soundings import SCENES, TRAIN, sketch, stimulus


def _index(value):
    if isinstance(value, bool) or not isinstance(value, (int, np.integer)):
        raise TypeError("expected an integer index")
    if value < 0:
        raise ValueError("expected a nonnegative index")
    return int(value)


def _pcm(signal):
    return np.rint(signal * 32767).astype(np.int16)


def capture(seed, seat, scenes, room, stream):
    """Return clean, raw and filtered 88-symbol sketches in the given scene order.

    Stream zero is reserved for calibration. Equal streams use matched music and
    lighting across rooms. A different phase is drawn for every one-second take.
    """
    seed, seat, room, stream = map(_index, (seed, seat, room, stream))
    if seat not in HOME or room not in (0, 1):
        raise ValueError("unknown seat or room")
    if (
        not isinstance(scenes, np.ndarray)
        or scenes.ndim != 2
        or scenes.shape[1] != SCENES.shape[1]
        or not len(scenes)
        or scenes.dtype.kind not in "iu"
        or scenes.min() < 0
        or scenes.max() > SCENES.max()
    ):
        raise ValueError("expected a nonempty (n, 3) array of scene codes in 0..3")

    # 232 Hz is exactly bin 29 in each 2,000-sample window at 16 kHz.
    angle = (2 * np.pi * 232 / 16000) * np.arange(16000)
    rng = np.random.default_rng([seed, seat, stream, 1001])
    clean = np.empty((len(scenes), 88), dtype=int)
    raw = np.empty_like(clean)
    filtered = np.empty_like(clean)
    for i, scene in enumerate(scenes):
        rgb, music = stimulus(HOME[seat], scene, rng.integers(2**31))
        phase = rng.uniform(0, 2 * np.pi)
        # Fixed gain leaves headroom for the tone without clipping either route.
        signal = 0.65 * music
        clean[i] = sketch(rgb, _pcm(signal))
        if room == 1:
            signal += 0.32 * np.sin(angle + phase)
        pcm = _pcm(signal)
        raw[i] = sketch(rgb, pcm) if room else clean[i]
        filtered[i] = sketch(rgb, suppress(pcm))
    return clean, raw, filtered


def calibrate(seed, seat, room):
    """Select one route using only the training examples' 72 audio columns."""
    takes = capture(seed, seat, TRAIN, room, stream=0)
    return choose(*(take[:, 16:] for take in takes))
