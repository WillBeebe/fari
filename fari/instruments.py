"""Original audiovisual stimuli. Timbral and pictorial allusions, not field recordings."""

import io
import math
import operator
import struct
import wave
import zlib
from functools import lru_cache

import numpy as np

BEATS = ((0, 2, 4, 6), (0, 1, 4, 5), (0, 3, 4, 7), (0, 2, 5, 7))
NOTES = ((0, 1, 2, 3), (3, 2, 1, 0), (0, 3, 2, 1), (3, 0, 1, 2))
HZ = (196, 247, 294, 392)
_RATE = 16000

# Dark paper, ink, middle value, accent, highlight.
_PALETTES = (
    ("0d2034", "18324b", "227887", "e69751", "ffedc4"),
    ("281b2e", "492029", "b03e2e", "e48648", "ffecae"),
    ("09232c", "143b3e", "2e7a69", "d28c29", "fff1ac"),
    ("191835", "321c43", "9b335c", "f96748", "ffdcad"),
)


class _Print:
    """Threefold supersampled cutout layers, cached once per instrument."""

    def __init__(self, style):
        self.inks = [tuple(bytes.fromhex(c)) for c in _PALETTES[style]]
        self.rgb = np.empty((360, 480, 3), dtype=np.uint8)
        self.rgb[:] = self.inks[0]
        self.y, self.x = (np.arange(n) / 3 + 1 / 6 for n in (360, 480))
        self.y = self.y[:, None]
        self.x = self.x[None, :]

    def oval(self, ink, x, y, a, b=None):
        b = a if b is None else b
        mask = ((self.x - x) / a) ** 2 + ((self.y - y) / b) ** 2 <= 1
        self.rgb[mask] = self.inks[ink]

    def poly(self, ink, *points):
        mask = np.zeros(self.rgb.shape[:2], dtype=bool)
        a, b = points[-1]
        for x, y in points:
            if b != y:
                mask ^= ((self.y > b) != (self.y > y)) & (
                    self.x < a + (x - a) * (self.y - b) / (y - b)
                )
            a, b = x, y
        self.rgb[mask] = self.inks[ink]

    def line(self, ink, a, b, w=1):
        x, y = a
        u, v = b
        k = w * 0.5 / math.hypot(u - x, v - y)
        dx, dy = (u - x) * k, (v - y) * k
        self.poly(
            ink, (x - dy, y + dx), (u - dy, v + dx), (u + dy, v - dx), (x + dy, y - dx)
        )

    def image(self):
        return self.rgb.reshape(120, 3, 160, 3, 3).mean((1, 3)).astype(np.uint8)


def _guitar(p):
    # Six double courses leading to the fan of pegs.
    p.oval(1, 55, 77, 30, 28)
    p.poly(1, (47, 50), (84, 41), (92, 51), (83, 84))
    p.oval(2, 55, 77, 27, 25)
    p.poly(2, (47, 53), (83, 44), (89, 51), (80, 82))
    p.oval(3, 55, 77, 24, 22)
    p.poly(3, (53, 55), (82, 46), (87, 51), (76, 80))
    p.oval(1, 65, 70, 12)
    p.oval(4, 65, 70, 10)
    p.oval(1, 65, 70, 8)
    p.line(1, (40, 82), (52, 98), 3)
    p.line(1, (79, 57), (112, 31), 13)
    p.poly(1, (103, 32), (108, 40), (135, 30), (119, 13))
    p.oval(2, 122, 24, 8)
    p.oval(1, 122, 24, 5)
    p.oval(3, 122, 24, 2)
    for t in range(6):
        x, y = 83 + 4 * t, 54 - 3.2 * t
        p.line(3, (x - 3, y - 4), (x + 3, y + 4), 0.9)
        for d in (-1.6, -1.1):
            v = t * 1.55 + d - 2.5
            p.line(
                4, (46 + v * 0.63, 90 + v * 0.78), (111 + v * 0.63, 32 + v * 0.78), 0.33
            )
        a = -2.2 + 0.57 * t
        p.oval(1, 122 + 14 * math.cos(a), 24 + 14 * math.sin(a), 1.9)


def _fiddle(p):
    p.poly(1, (53, 61), (97, 61), (108, 103), (42, 103))
    p.poly(3, (55, 64), (95, 64), (104, 100), (46, 100))
    p.poly(2, (59, 67), (91, 67), (100, 97), (50, 97))
    for x in (60, 90):
        p.oval(1, x, 82, 3, 10)
        p.oval(3, x, 82, 2, 7)
        p.oval(1, x, 82, 1, 4)
    p.line(1, (75, 74), (75, 20), 10)
    p.line(3, (75, 60), (75, 25), 5)
    p.poly(
        1,
        (78, 32),
        (90, 32),
        (86, 25),
        (84, 16),
        (80, 13),
        (80, 6),
        (75, 12),
        (69, 8),
        (70, 14),
        (59, 26),
        (63, 31),
        (70, 28),
        (72, 36),
    )
    p.poly(2, (74, 14), (79, 15), (82, 26), (76, 20), (65, 27))
    p.oval(4, 72, 18, 1.3)
    for s in (-1, 1):
        y = 40 + s * 4
        p.line(1, (75, y), (75 + 10 * s, y), 2.5)
        p.oval(1, 75 + 10 * s, y, 2.5)
        p.line(4, (75 + s * 1.6, 35), (75 + s * 2.5, 97), 0.9)
    p.line(1, (67, 86), (83, 86), 2.5)
    p.poly(1, (26, 83), (41, 71), (117, 50), (135, 50), (130, 55), (118, 54), (41, 74))
    p.line(4, (35, 81), (130, 55), 1.3)


def _gongs(p):
    for y in (33, 74):
        p.line(1, (26, y), (132, y), 6)
    for x in (32, 126):
        p.line(1, (x, 27), (x, 84), 5)
        p.oval(2, x, 25, 5)
        p.oval(3, x, 25, 2)
    for x, y, r in ((55, 53, 14), (106, 53, 12), (81, 48, 27)):
        for i, d in enumerate((1, 0.90, 0.81, 0.74, 0.68, 0.33, 0.23)):
            p.oval([1, 3, 1, 2, 1, 3, 4][i], x, y, r * d)
        p.oval(3, x + 1, y + 1, r * 0.19)
        p.oval(4, x - 2, y - 2, r * 0.07)
    p.poly(1, (36, 76), (123, 76), (133, 100), (26, 100))
    for i in range(8):
        x = 36 + 11 * i
        offset = (i - 3.5) * 2.1
        p.poly(3, (x, 78), (x + 9, 78), (x + offset + 9, 97 - i), (x + offset, 97 - i))
        p.line(4, (x, 79), (x + offset, 96 - i), 1.5)
    p.line(1, (98, 90), (141, 69), 3)
    p.oval(2, 99, 90, 6)
    p.oval(4, 98, 88, 2)


def _marimba(p):
    for i in range(9):
        x = 37 + i * 11
        y = 99 - i * 3
        p.line(1, (x, 54), (x + 10, y), 8)
        p.line(2, (x, 54), (x + 10, y), 4)
        p.oval(1, x + 10, y, 4, 2)
    p.poly(1, (27, 33), (123, 29), (138, 58), (39, 73))
    for i in range(9):
        x = 28 + 11 * i
        y = 35 - i / 2
        v = 70 - i * 1.65
        p.poly(2, (x, y), (x + 9, y), (x + 21, v), (x + 12, v + 1))
        p.poly(3, (x, y), (x + 8, y), (x + 20, v - 3), (x + 12, v - 2))
        p.line(4, (x + 1, y + 1), (x + 12, v - 3), 1)
        p.oval(1, x + 6, y + 5, 1)
        p.oval(1, x + 14, v - 6, 1)
    for sign in (-1, 1):
        x = 85 + sign * 20
        p.line(1, (85 - sign * 24, 16), (x, 52), 3)
        p.oval(1, x, 52, 6)
        p.oval(4, x - 1, 51, 3.4)


@lru_cache(maxsize=8)
def _plate(style, lit):
    p = _Print(style)
    if lit:
        p.oval(2, 80, 60, 75, 56)
        p.oval(4, 80, 60, 72, 53)
        for i in range(32):
            a = i * math.tau / 32
            c, s = math.cos(a), math.sin(a)
            p.line(3, (80 + 60 * c, 60 + 43 * s), (80 + 69 * c, 60 + 50 * s), 1)
        (_guitar, _fiddle, _gongs, _marimba)[style](p)
    else:
        for color, a, b in [(1, 73, 54), (0, 72, 53), (1, 47, 35), (0, 46, 34)]:
            p.oval(color, 80, 60, a, b)
        for i in range(12):
            a = i * math.tau / 12
            p.oval(2, 80 + 59 * math.cos(a), 60 + 44 * math.sin(a), 1)
        p.poly(
            2,
            (80, 48),
            (82, 58),
            (92, 60),
            (82, 62),
            (80, 72),
            (78, 62),
            (68, 60),
            (78, 58),
        )
        p.oval(3, 80, 60, 2)
    return p.image()


def _picture(style, position, rng):
    picture = np.tile(_plate(style, False), (2, 2, 1))
    y, x = divmod(position, 2)
    dy, dx = rng.integers(-3, 4, 2)
    picture[120 * y : 120 * y + 120, 160 * x : 160 * x + 160] = np.roll(
        _plate(style, True), (dy, dx), axis=(0, 1)
    )
    rows, cols = rng.integers([0, 0], [240, 320], (110, 2)).T
    picture[rows, cols] = np.array([tuple(bytes.fromhex(_PALETTES[style][3]))])
    return picture


def _music(style, melody, rhythm, rng):
    mix = np.zeros(_RATE)
    t = np.arange(_RATE // 8) / _RATE
    # Leave the ends of each beat quiet. Slightly vary tuning, attack and touch.
    end = np.clip((0.12 - t) / 0.018, 0, 1)
    for j, (step, note) in enumerate(zip(BEATS[rhythm], NOTES[melody], strict=True)):
        pitch = HZ[note] * rng.uniform(0.996, 1.004)
        phase = math.tau * pitch * t
        noise = rng.standard_normal(len(t))
        attack = 1 - np.exp(-t * rng.uniform(620, 930))
        if style == 0:
            # Closely paired plucked tones.
            tone = 0.5 * (np.sin(phase) + np.sin(phase * 1.006))
            tone += 0.24 * np.sin(phase * 2) + 0.13 * np.sin(phase * 3) * np.exp(
                -19 * t
            )
            tone += 0.065 * noise * np.exp(-130 * t)
            shape = attack * np.exp(-12 * t)
        elif style == 1:
            # A little scoop and vibrato, with the rasp of the bow.
            phase += 0.36 * np.sin(math.tau * 7 * t) - 0.75 * (1 - np.exp(-120 * t))
            tone = np.sin(phase) + 0.26 * np.sin(2 * phase) + 0.18 * np.sin(3 * phase)
            tone += 0.09 * np.sin(4 * phase) + 0.025 * noise
            shape = (1 - np.exp(-105 * t)) * np.exp(-4 * t)
        elif style == 2:
            # A bell with alternating metallic overtones.
            tone = np.sin(phase) + 0.27 * np.sin(phase * 2.72) * np.exp(-14 * t)
            tone += 0.16 * np.sin(phase * (4.1 + 0.24 * (j % 2))) * np.exp(-20 * t)
            shape = attack * np.exp(-8 * t)
        else:
            # Rounded wooden strike, hollow overtone and a trailing rattle.
            tone = np.sin(phase) + 0.27 * np.sin(phase * 4) * np.exp(-30 * t)
            tone += 0.12 * np.sin(phase * 9.16) * np.exp(-56 * t)
            tone += 0.06 * noise * np.exp(-(((t - 0.064) / 0.011) ** 2))
            shape = attack * np.exp(-17 * t)
        start = step * len(t)
        mix[start : start + len(t)] = tone * shape * end * rng.uniform(0.84, 1)
    return mix * (0.86 / np.max(np.abs(mix)))


def render(style, position, melody, rhythm, seed):
    """Return 240×320 RGB and one second of mono audio at 16 kHz."""
    codes = tuple(map(operator.index, (style, position, melody, rhythm)))
    if any(i not in range(4) for i in codes):
        raise ValueError("expected four codes in 0..3")
    style, position, melody, rhythm = codes
    rng = np.random.default_rng(operator.index(seed))
    return _picture(style, position, rng), _music(style, melody, rhythm, rng)


def png(pixels):
    """Losslessly encode a frame as RGB PNG."""
    if pixels.dtype != np.uint8 or pixels.ndim != 3 or pixels.shape[2] != 3:
        raise ValueError("expected 8-bit RGB pixels")
    h, w, _ = pixels.shape

    def chunk(key, data):
        return (
            struct.pack(">I", len(data))
            + key
            + data
            + struct.pack(">I", zlib.crc32(key + data))
        )

    header = struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)
    rows = b"".join(b"\x00" + row.tobytes() for row in pixels)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(rows))
        + chunk(b"IEND", b"")
    )


def wav(samples):
    """Quantize and encode the measured waveform as mono PCM16LE."""
    if (
        samples.ndim != 1
        or not np.isfinite(samples).all()
        or np.max(np.abs(samples)) > 1
    ):
        raise ValueError("expected normalized mono samples")
    stream = io.BytesIO()
    with wave.open(stream, "wb") as out:
        out.setparams((1, 2, _RATE, 0, "NONE", "not compressed"))
        out.writeframes(np.rint(samples * 32767).astype("<i2").tobytes())
    return stream.getvalue()
