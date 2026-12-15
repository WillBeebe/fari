"""Local perception for Phase V. No sensor can observe the opposite panel."""

from pathlib import Path

import numpy as np

from .sensors import project
from .speech import N, require

# Three switches can appear using either of two forms in each panel position.
# The label here is part of local scene rendering only. No names go on the wire.
LEVELS = (("closed", "open"), ("down", "up"), ("dark", "bright"))
CAL = ("still", "mist", "day", "fog", "cold", "blue", "light", "soft")
PLAY = ("frost", "dew", "late", "haze", "dusk", "rain", "wind", "warm")


def normalized(x):
    return x / np.maximum(np.linalg.norm(x, axis=-1, keepdims=True), 1e-8)


def text(lane, value, weather):
    part = ("shutter", "lever", "lamp")[lane // 3]
    place = ("left", "middle", "right")[lane % 3]
    reading = LEVELS[lane // 3][value]
    # A repeated local reading plus a distractor. Same sensor, different weather.
    return f"{place} {part}. {reading}. still {reading}. {reading} in {weather}."


def cluster(features, glyphs):
    """Unsupervised two-means. IDs are assigned by affinity to local glyph vectors."""
    x = np.array(features, dtype=float)
    c = x.mean(0)
    anchors = np.argmax(np.sum((x - c) ** 2, axis=1))
    far = np.argmax(np.sum((x - x[anchors]) ** 2, axis=1))
    centers = x[[anchors, far]]
    for _ in range(15):
        assignment = ((x[:, None] - centers) ** 2).sum(-1).argmin(1)
        require(np.unique(assignment).size == 2, "degenerate sensor")
        updated = np.stack([x[assignment == i].mean(0) for i in (0, 1)])
        if np.array_equal(centers, updated):
            break
        centers = updated
    # Use both semantic context and each center, assigning distinct symbols.
    affinity = normalized(centers) @ glyphs.T
    sums = affinity[0, :, None] + affinity[1, None, :]
    np.fill_diagonal(sums, -np.inf)
    tokens = np.asarray(np.unravel_index(sums.argmax(), sums.shape))
    return centers, tokens


def calibrate(study, out):
    rng = np.random.default_rng(2351)
    templates = [f"<{n:02}>" for n in range(16)]
    for words in (CAL, PLAY):
        templates.extend(
            text(lane, v, w) for lane in range(9) for v in (0, 1) for w in words
        )
    local, books, clean, readings = [], [], [], []
    for seat in range(N):
        x = project(Path(study), seat, templates).astype(float)
        glyphs = normalized(x[:16] - x[:16].mean(0))
        local.append(glyphs)
        calibration, held = x[16:].reshape(2, 9, 2, 8, -1)
        book, anchors, sent = [], [], []
        for train, test in zip(calibration, held, strict=True):
            centers, words = cluster(rng.permutation(train.reshape(16, -1)), glyphs)

            def see(values, centers=centers, words=words):
                return words[((values[..., None, :] - centers) ** 2).sum(-1).argmin(-1)]

            sent.append(see(test))
            # Only the offline scorer uses calibration anchors and bit labels.
            anchors.append(see(train.mean(1)))
            book.append(words)
        books.append(book)
        clean.append(anchors)
        readings.append(sent)
    path = Path(out)
    with path.open("xb") as f:
        np.savez_compressed(
            f,
            glyphs=np.array(local),
            books=np.array(books),
            anchors=np.array(clean),
            emissions=np.array(readings),
        )


def worlds():
    for d in range(1, N):
        for i in range(N):
            yield (i - d) % N, (i + d) % N, i


def scene(seed):
    """Independent panels observed concurrently. The lamp wiring changes by world."""
    rng = np.random.default_rng(seed)
    words = np.arange(8)[:, None] >> np.arange(3) & 1
    deck = rng.permutation(64)
    a, b = words[deck // 8], words[deck % 8]
    y = (
        a[:, rng.permutation(3)]
        ^ b[:, rng.permutation(3)]
        ^ rng.integers(2, size=(1, 3))
    )
    return a, b, y


def observe(emissions, lanes, values, rng):
    """Index a cached local text projection. Weather is independent per reading."""
    lanes = np.array(lanes)
    require(values.shape[1] == len(lanes), "wrong sensor count")
    return emissions[lanes, values, rng.integers(len(PLAY), size=values.shape)]


if __name__ == "__main__":
    import argparse
    import os

    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--study", required=True, type=Path)
    ap.add_argument("--out", required=True, type=Path)
    opt = ap.parse_args()
    os.umask(0o077)
    calibrate(opt.study, opt.out)
