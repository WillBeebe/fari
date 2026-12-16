"""Measured, causal RGB/PCM stimuli and private, per-seat Phase XI instruments."""

from dataclasses import dataclass
from hashlib import sha256

import numpy as np

from .beat_choice import choose, fit
from .beat_harmonics import augment, expand
from .beat_senses import measure
from .beat_workshop import BRIEFS, NOTES, _options, valid

RATE = 16000
SAMPLES = RATE // 8
PITCHES = (262, 330, 392)
LAMP = (3, 8, 13)
SEED = 110001
ARMS = ("position + fundamental", "color + octave", "fusion")
Y, X = np.mgrid[:24, :36]
TIME = np.arange(SAMPLES) / RATE
FADE = np.minimum(1, np.minimum(TIME, TIME[::-1]) * 160)


@dataclass(frozen=True)
class Scene:
    brief: str
    score: str
    lamp: int
    noise: int
    clip: int


def schedule(seat, passes=2):
    """Same exact sound under opposing commissions, fresh pairs on each pass."""
    rng = np.random.default_rng([SEED, seat, 1])
    scores = {b: iter(rng.permutation(_options(b)).tolist()) for b in BRIEFS}
    plan = []
    for block in range(passes):
        pairs = []
        for j in range(11):
            correct = (j + seat + block) % 3
            wrong = (correct + 1 + (j // 3 + seat) % 2) % 3
            score = next(scores[BRIEFS[correct]])
            lamp = (j // 3 + j + seat + block) % 3
            clip = block * 11 + j
            for brief in (correct, wrong):
                pairs.append(scene(seat, BRIEFS[brief], score, lamp, clip))
        rng.shuffle(pairs)
        plan.extend(pairs)
    return plan


def scene(seat, brief, score, lamp, clip):
    # The nuisance mapping is random by seat, independent of identity evidence.
    profile = np.random.default_rng([SEED, seat, 2]).permutation(3)
    return Scene(brief, score, lamp, int(profile[lamp]), clip)


def render(brief, note, lamp, noise, rng):
    """One independent beat. Interference can mimic a competing light or pitch."""
    pos = hue = brief
    low = high = note
    if noise in (0, 1):
        distractor = (brief + int(rng.integers(1, 3))) % 3
        intruder = (note + int(rng.integers(1, 4))) % 4
        if rng.random() < 0.75:
            if noise == 0:
                hue = distractor
            else:
                pos = distractor
        if rng.random() < 0.42:
            if noise == 0:
                high = intruder
            else:
                low = intruder
        if rng.random() < 0.025:
            low = high = intruder
    elif noise == 2:
        # Intermittent loss of one harmonic. Both ears together can fill gaps.
        loss = rng.random()
        if loss < 0.34:
            low = 3
        elif loss < 0.68:
            high = 3

    pixels = rng.normal(6, 2, (24, 36, 3))
    pixels[:4] += LAMP[lamp] * 17 - 6
    x, y = 6 + 12 * pos + rng.uniform(-1, 1), rng.uniform(10, 18)
    disk = (X - x) ** 2 + (Y - y) ** 2 < rng.uniform(4.2, 5.3) ** 2
    pixels[disk] += 27
    pixels[:, :, hue][disk] += rng.uniform(155, 220)
    pcm = rng.normal(0, 450, SAMPLES)
    for multiple, pitch in ((1, low), (2, high)):
        amp, phase = rng.uniform(8400, 12100), rng.uniform(-np.pi, np.pi)
        if pitch != 3:
            pcm += amp * np.sin(2 * np.pi * PITCHES[pitch] * multiple * TIME + phase)
    return np.clip(pixels, 0, 255).astype(np.uint8), np.rint(pcm * FADE).astype(
        np.int16
    )


def capture(item, seat, beat):
    rng = np.random.default_rng([SEED, seat, 3, item.clip, beat])
    return render(
        BRIEFS.index(item.brief),
        NOTES.index(item.score[beat]),
        item.lamp,
        item.noise,
        rng,
    )


def basis(artist):
    """Use all of the archived dictionary in a fixed hidden feature map."""
    a = artist["atoms"].astype(float)
    if a.shape != (16, 88) or not np.isfinite(a).all():
        raise ValueError("bad instrument")
    projection = np.random.default_rng(SEED).normal(size=(88, 12))
    return np.tanh(a @ projection)


def alphabet(artist):
    # One-to-one ordered teaching ramp, not an emergent grammar.
    return tuple(map(int, np.argsort(basis(artist).mean(axis=1), kind="stable")))


def design(x, weight):
    return np.concatenate([x, np.maximum(0, x @ weight.T) / weight.shape[1]], axis=-1)


def indices(arm, base):
    return (
        slice(base, base + 6) if arm == 2 else slice(base + 3 * arm, base + 3 * arm + 3)
    )


class Bank:
    """Three fitted decoders per listener. No optimizer sees scored events."""

    def __init__(self, seat, artist, *, revised=False):
        self.revised = revised
        self.hidden = basis(artist)
        rng = np.random.default_rng([SEED, seat, 4])
        self.priority = rng.permutation(3)
        practice = [(v, a) for v in range(3) for a in range(4)] * 24
        x = (
            np.array(
                [
                    measure(*render(v, a, int(rng.integers(3)), -1, rng))[1:]
                    for v, a in practice
                ]
            )
            / 15
        )
        self.weights = []
        for arm in range(3):
            heads = []
            for base, y, k in zip((0, 6), np.array(practice).T, (3, 4), strict=True):
                cols = indices(arm, base)
                if revised and base == 6 and arm == 2:
                    richer, labels = augment(x[:, cols], y)
                    heads.append(fit(self._hearing(richer), labels, k))
                else:
                    heads.append(fit(design(x[:, cols], self.hidden[:, cols]), y, k))
            self.weights.append(heads)
        self.ids = [
            sha256(self.hidden.tobytes() + v.tobytes() + a.tobytes()).hexdigest()
            for v, a in self.weights
        ]

    def _hearing(self, richer):
        return np.concatenate(
            (design(richer[..., :6], self.hidden[:, 6:]), richer[..., 6:]), axis=-1
        )

    def predict(self, arm, values):
        x = np.asarray(values, dtype=float) / 15
        heads = []
        for base, w in zip((0, 6), self.weights[arm], strict=True):
            cols = indices(arm, base)
            if self.revised and base == 6 and arm == 2:
                h = self._hearing(expand(x[..., cols]))
            else:
                h = design(x[..., cols], self.hidden[:, cols])
            heads.append(h @ w[:-1] + w[-1])
        return heads


class Memory:
    def __init__(self):
        self.pulls = np.zeros((3, 3), dtype=int)
        self.rewards = np.zeros((3, 3))

    def route(self, lamp, priority):
        return choose(self.pulls[lamp], self.rewards[lamp], priority)

    def credit(self, lamp, model, feedback):
        truth, sight, hits, verdict = feedback
        if (
            truth not in (0, 1)
            or sight not in (0, 1)
            or not 0 <= hits <= 8
            or verdict not in (0, 1)
        ):
            raise ValueError("invalid feedback")
        self.pulls[lamp, model] += 1
        self.rewards[lamp, model] += (sight + hits / 8 + verdict) / 3


def decode(scale, word):
    if sorted(scale) != list(range(16)) or len(word) != 13:
        raise ValueError("invalid sensor packet")
    lamp, *features = (scale.index(x) for x in word)
    return LAMP.index(lamp), features


def verdict(tokens):
    if (
        len(tokens) != 10
        or tokens[0] not in range(3)
        or tokens[1] not in range(3)
        or any(n not in range(4) for n in tokens[2:])
    ):
        raise ValueError("invalid thought")
    return valid(BRIEFS[tokens[1]], "".join(NOTES[n] for n in tokens[2:]))


class Listener:
    """Only verified receiver glyphs enter. A canceled stream discards this state."""

    def __init__(self, bank, memory, scale):
        self.bank, self.memory, self.scale = bank, memory, scale
        self.prefix = []
        self.sight = np.zeros(3)
        self.notes = []
        self.words = ()
        self.done = False

    def hear(self, word):
        if self.done or len(self.notes) == 8:
            raise ValueError("closed stream")
        lamp, x = decode(self.scale, word)
        if not self.notes:
            self.lamp = lamp
            self.arm = self.memory.route(lamp, self.bank.priority)
        if self.lamp != lamp:
            raise ValueError("ambient setting changed")
        v, a = self.bank.predict(self.arm, x)
        self.sight += v
        self.notes.append(int(a.argmax()))
        self.words += tuple(word)
        self.prefix.append(
            {
                "word": "".join(format(d, "x") for d in word),
                "seen": BRIEFS[int(self.sight.argmax())],
                "heard": "".join(NOTES[n] for n in self.notes),
            }
        )

    def finish(self, tokens):
        if self.done or len(self.notes) != 8 or self.words != tuple(tokens):
            raise ValueError("unverified or incomplete perception")
        self.done = True
        return (self.arm, int(self.sight.argmax()), *self.notes)
