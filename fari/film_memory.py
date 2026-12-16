"""Match disjoint windows of five paired shots, without a face or identity model."""

import subprocess
from itertools import permutations
from pathlib import Path

import numpy as np

from .film_senses import describe, match

FILMS = ("ada", "balsa", "grace", "savitribai", "nausicaa")
_ORDER = np.arange(len(FILMS))
_PERMS = np.array(list(permutations(_ORDER)))


def _decode(path, start):
    """Trim the two native tracks before sampling. Never pad a missing window."""
    if not path.is_file():
        raise ValueError(f"missing local beat {path.name}")
    base = [
        "ffmpeg",
        "-nostdin",
        "-v",
        "error",
        "-xerror",
        "-protocol_whitelist",
        "file",
        "-f",
        "mov",
        "-i",
        str(path),
        "-t",
        "3",
    ]

    def track(args, size):
        try:
            data = subprocess.check_output(
                [*base, *args, "-"], stderr=subprocess.PIPE, timeout=30
            )
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as err:
            raise ValueError(f"could not decode {path.name}") from err
        if len(data) != size:
            raise ValueError(f"incomplete track in {path.name}")
        return data

    span = f"start={start}:end={start + 3}"
    pixels = track(
        [
            "-map",
            "0:v:0",
            "-an",
            "-vf",
            f"trim={span},setpts=PTS-STARTPTS,fps=4:round=down,scale=64:36",
            "-pix_fmt",
            "rgb24",
            "-f",
            "rawvideo",
        ],
        12 * 36 * 64 * 3,
    )
    samples = track(
        [
            "-map",
            "0:a:0",
            "-vn",
            "-af",
            f"atrim={span},asetpts=PTS-STARTPTS",
            "-ar",
            "16000",
            "-ac",
            "1",
            "-f",
            "s16le",
        ],
        3 * 16000 * 2,
    )
    rgb = np.frombuffer(pixels, np.uint8).reshape(3, 4, 36, 64, 3)
    pcm = np.frombuffer(samples, "<i2").astype(np.int16, copy=False).reshape(3, 16000)
    return np.stack([describe(v, a) for v, a in zip(rgb, pcm, strict=True)])


def gallery(films):
    """Return [shot, film, second, channel] for [0,3) of beat 0 and [2,5) of beat 1.

    The second shot shares a visual anchor with the first. Never use the joined
    movie as the probe since it actually contains the enrollment footage.
    """
    films = Path(films)
    return np.stack(
        [
            np.stack(
                [_decode(films / n / f"beat-{beat:03d}.mp4", start) for n in FILMS]
            )
            for beat, start in enumerate((0, 2))
        ]
    )


def _predict(scores):
    best = np.argmax(scores, axis=1)
    runner, peak = np.partition(scores, -2, axis=1)[:, -2:].T
    valid = np.isfinite(scores).all(axis=1) & (peak >= 0) & (peak - runner > 1e-10)
    return np.where(valid, best, -1)


def _score(scores):
    predicted = _predict(scores)
    hits = int(np.sum(predicted == _ORDER))
    null = np.sum(_PERMS == predicted, axis=1)
    return {
        "predictions": predicted.tolist(),
        "hits": hits,
        "null_ge": int(np.sum(null >= hits)),
    }


def _rgb(ref, query):
    # Ignore tile positions entirely. No valid color signal for black frames.
    def means(x):
        return x[:, :48].reshape(len(x), 16, 3).mean(axis=1)

    a, b = means(query), means(ref)
    norms = np.linalg.norm(a, axis=1)[:, None] * np.linalg.norm(b, axis=1)
    return np.divide(a @ b.T, norms, out=np.full_like(norms, -1.0), where=norms > 0)


def direct(data):
    """Count matches without relaying words. Each shot contributes just one vote.

    null_ge compares to every relabeling of the five probes. soundtrack_ge
    permutes only probe soundtracks, keeping the correct visual targets fixed.
    Both enumerate all 120 arrangements including the original alignment.
    """
    if (
        not isinstance(data, np.ndarray)
        or data.shape != (2, len(FILMS), 3, 80)
        or data.dtype.kind not in "iu"
        or data.min() < 0
        or data.max() > 15
    ):
        raise ValueError(
            "expected two shots of five films with three 80-nibble windows"
        )
    ref, query = np.rint(data.mean(axis=2)).astype(np.uint8)
    scores = match(ref, query)
    report = {
        name: _score(scores[:, :, i])
        for i, name in enumerate(("vision", "audio", "combined"))
    }
    report["rgb"] = _score(_rgb(ref, query))
    report["permutations"] = len(_PERMS)
    trials = []
    mixed = query.copy()
    for order in _PERMS:
        mixed[:, 48:] = query[order, 48:]
        choice = _predict(match(ref, mixed)[:, :, 2])
        trials.append(np.sum(choice == _ORDER))
    result = report["combined"]
    result["soundtrack_ge"] = int(np.sum(np.asarray(trials) >= result["hits"]))
    result["soundtrack_histogram"] = np.bincount(trials, minlength=6).tolist()
    return report
