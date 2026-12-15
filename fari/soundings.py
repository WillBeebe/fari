"""Phase VIII. Local descriptions and small, measured Fari sensory sketches."""

import random
from itertools import product

import numpy as np

DRAW = 1126226673
POOL = (
    "Indonesian gamelan",
    "Colombian and Ecuadorian marimba music",
    "Azerbaijani tar",
    "Chinese guqin",
    "Malian and Burkinabè balafon",
    "Portuguese fado",
    "Mexican mariachi",
    "Turkish ebru marbling",
    "Cabo Verde morna",
    "Japanese washi paper craft",
    "Spanish flamenco",
    "Jamaican reggae",
    "Malagasy Zafimaniry woodwork",
    "Senegalese sabar drums",
    "Bulgarian Bistritsa Babi",
    "Finnish and Estonian kantele",
    "Argentine and Uruguayan tango",
    "Irish harping",
    "Mongolian morin khuur",
    "Trinidad and Tobago steelpan",
)


def draw():
    r = random.Random(DRAW)
    names = r.sample(POOL, 4)
    seats = r.sample(range(23), 23)
    return tuple(names), tuple(tuple(seats[i : i + 6]) for i in range(0, 23, 6))


NAMES, ISLANDS = draw()
SCENES = np.array(list(product(range(4), repeat=3)))
HELD = SCENES.sum(axis=1) % 4 == 0
TRAIN, EXAM = SCENES[~HELD], SCENES[HELD]

INVITATION = (
    "Surprise a friend. Invent a nickname. A mistake is an invitation to try again."
)
CARDS = (
    "In Lisbon, a singer carries a poem. Listen for the pluck of a pear-shaped Portuguese guitar with twelve strings.",
    "Watch a carved horse's head above a trapezoid. Imagine the bow drawing a long tone from two strings.",
    "Listen for interlocking strokes. A metal key rings and a gong answers across the ensemble.",
    "Wooden bars sing beside drums and maracas on the Pacific coast of southern Colombia and in Esmeraldas, Ecuador.",
)
LIGHT = ("high left", "high right", "low left", "low right")
TUNE = ("climbs", "falls", "crests", "dips")
TIME = (
    "even footsteps",
    "paired knocks",
    "a long wait, then two taps",
    "a pause in the middle",
)


def sketch(rgb, pcm):
    """Four by four luma, eight amplitudes, eight by eight short-time spectral peaks."""
    image = rgb.astype(float).mean(axis=-1).reshape(4, 60, 4, 80).mean(axis=(1, 3))
    beats = pcm.reshape(8, 2000).astype(float)
    rms = np.sqrt((beats**2).mean(axis=1))
    spectrum = abs(np.fft.rfft(beats * np.hanning(2000), axis=1))
    # Equal 32 Hz bands spanning 168 to 424 Hz in 8 Hz bins.
    bands = spectrum[:, 21:53].reshape(8, 8, 4).max(axis=-1)

    def scale(a):
        return a / max(1e-8, a.max())

    return np.rint(
        15 * np.r_[scale(image).ravel(), scale(rms), scale(bands).ravel()]
    ).astype(int)


def perceive(card):
    """Shared instruments. A blank channel produces an erasure rather than a guess."""
    from .instruments import BEATS, NOTES

    if card.shape != (88,) or not np.all((card >= 0) & (card < 16)):
        raise ValueError("invalid sketch")
    light = card[:16].reshape(2, 2, 2, 2).sum(axis=(1, 3)).ravel()
    position = light.argmax() if (light == light.max()).sum() == 1 else -1
    energy = card[16:24]
    active = np.sort(np.argsort(energy)[-4:])
    rhythm = next((i for i, b in enumerate(BEATS) if np.array_equal(b, active)), -1)
    if energy[active].min() == 0:
        rhythm = -1
    spec = card[24:].reshape(8, 8)[active]
    peaks = spec.argmax(axis=-1)
    melody = -1
    if spec.max(axis=1).min() > 0 and len(set(peaks)) == 4:
        ranks = np.argsort(np.argsort(peaks))
        melody = next((i for i, m in enumerate(NOTES) if np.array_equal(m, ranks)), -1)
    return np.array([position, melody, rhythm])


def describe(style, percept, ear):
    p, m, r = percept
    if min(percept) < 0:
        raise ValueError("incomplete local observation")
    return (
        f"{INVITATION} {NAMES[style]}. {CARDS[style]} "
        f"Light {LIGHT[p]}. The tune {TUNE[m]}. I hear {TIME[r]}. Last glide {ear}."
    )


def stimulus(style, scene, seed):
    from .instruments import render

    return render(style, *map(int, scene), int(seed))


def samples(style, seed, exam=False):
    rng = np.random.default_rng([DRAW, seed, style, int(exam)])
    for scene in EXAM if exam else TRAIN:
        key = int(rng.integers(2**31))
        rgb, wave = stimulus(style, scene, key)
        card = sketch(rgb, wave)
        yield key, card, perceive(card), wave


def preferences(data, percepts):
    """Contrast the personal states elicited by four values along each dimension."""

    def normalize(x):
        x = x - x.mean(axis=-2, keepdims=True)
        return x / np.maximum(np.linalg.norm(x, axis=-1, keepdims=True), 1e-8)

    vectors = data[16:]
    cues = np.array(
        [[vectors[axis == v].mean(axis=0) for v in range(4)] for axis in percepts.T]
    )
    scores = normalize(cues) @ normalize(data[:16]).T
    return scores / np.maximum(scores.std(axis=(1, 2), keepdims=True), 1e-8)


def personalize(study, voice, out):
    """New projections only for local play. Optional external Mothers voice module."""
    import importlib.util

    from tokenizer.notation import DIGITS

    from .sensors import project

    spec = importlib.util.spec_from_file_location("ear", voice / "ear_model.py")
    ear = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(ear)
    scores = np.empty((23, 3, 4, 16))
    neutral = np.empty_like(scores)
    ears = []
    for style, seats in enumerate(ISLANDS):
        observations = list(samples(style, 0))
        seen = np.array([o[2] for o in observations])
        tails = [
            ear.listen((np.clip(o[3], -1, 1) * 32767).astype("<i2").tobytes(), 16000)[
                "contour"
            ]
            for o in observations
        ]
        ears.append(tails)
        texts = [
            describe(style, obs, tail) for obs, tail in zip(seen, tails, strict=True)
        ]
        generic = [
            f"{INVITATION} Light {LIGHT[p]}. The tune {TUNE[m]}. I hear {TIME[r]}."
            for p, m, r in seen
        ]
        for seat in seats:
            data = project(study, seat, [*DIGITS, *texts, *generic])
            scores[seat] = preferences(data[:64], seen)
            neutral[seat] = preferences(np.vstack([data[:16], data[64:]]), seen)
    if not np.isfinite(scores).all() or not np.isfinite(neutral).all():
        raise ValueError("nonfinite projections")
    with out.open("xb") as f:
        np.savez(f, scores=scores, neutral=neutral, ears=ears)
