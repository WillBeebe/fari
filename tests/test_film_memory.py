"""Synthetic shots only. No archive, network or live model needed."""

import json
import unittest
from pathlib import Path
from unittest.mock import patch

import numpy as np

from fari.film_memory import FILMS, _predict, direct, gallery
from fari.film_senses import describe


def synthetic():
    # Distinct spatial positions, identical mean color, orthogonal audio.
    data = np.zeros((2, 5, 3, 80), np.uint8)
    for i in range(5):
        data[:, i, :, 3 * i] = 10
        data[:, i, :, 48 + i] = 12
    return data


class FilmMemoryTest(unittest.TestCase):
    def test_raw_tracks(self):
        pcm = np.zeros(48000, "<i2")
        pcm[16000:32000] = np.rint(4000 * np.sin(np.arange(16000) * 0.2))
        starts = []

        def track(args, **_):
            self.assertEqual(args[args.index("-protocol_whitelist") + 1], "file")
            path = Path(args[args.index("-i") + 1])
            self.assertIn(path.name, ("beat-000.mp4", "beat-001.mp4"))
            start = 0 if path.name == "beat-000.mp4" else 2
            span = f"trim=start={start}:end={start + 3}"
            if "-af" in args:
                self.assertIn("a" + span, args[args.index("-af") + 1])
                return pcm.tobytes()
            self.assertIn(span, args[args.index("-vf") + 1])
            starts.append((path.parent.name, start))
            return b"".join(bytes([n]) * (4 * 36 * 64 * 3) for n in (17, 34, 51))

        with (
            patch.object(Path, "is_file", return_value=True),
            patch("fari.film_memory.subprocess.check_output", side_effect=track),
        ):
            data = gallery(Path("synthetic"))
        self.assertEqual(starts, [(name, t) for t in (0, 2) for name in FILMS])
        self.assertEqual(data.shape, (2, 5, 3, 80))
        self.assertEqual(data.dtype, np.uint8)
        np.testing.assert_array_equal(data[1, 0, :, 0], [1, 2, 3])
        self.assertTrue(data[:, :, 1, 48:].any())
        self.assertFalse(data[:, :, (0, 2), 48:].any())

    def test_short_tracks_and_missing_files(self):
        with (
            patch.object(Path, "is_file", return_value=False),
            self.assertRaises(ValueError),
        ):
            gallery(Path("missing"))
        for tracks in (
            [bytes(11 * 36 * 64 * 3)],
            [bytes(12 * 36 * 64 * 3), bytes(95999)],
        ):
            with (
                patch.object(Path, "is_file", return_value=True),
                patch("fari.film_memory.subprocess.check_output", side_effect=tracks),
                self.assertRaises(ValueError),
            ):
                gallery(Path("short"))

    def test_permutations(self):
        data = synthetic()
        before = data.copy()
        report = direct(data)
        json.dumps(report, allow_nan=False)
        self.assertEqual(report["permutations"], 120)
        for name in ("vision", "audio", "combined"):
            self.assertEqual(report[name]["hits"], 5)
            self.assertEqual(report[name]["predictions"], list(range(5)))
            self.assertEqual(report[name]["null_ge"], 1)
        # With equally strong orthogonal evidence, discordant pairs tie.
        self.assertEqual(
            report["combined"]["soundtrack_histogram"], [44, 45, 20, 10, 0, 1]
        )
        self.assertEqual(report["combined"]["soundtrack_ge"], 1)
        self.assertEqual(report["rgb"]["predictions"], [-1] * 5)
        np.testing.assert_array_equal(data, before)

    def test_scrambled_soundtracks(self):
        data = synthetic()
        data[1, :, :, 48:] = np.roll(data[1, :, :, 48:], 1, axis=0)
        report = direct(data)
        self.assertEqual(report["audio"]["predictions"], [4, 0, 1, 2, 3])
        self.assertEqual(report["vision"]["hits"], 5)
        self.assertEqual(report["combined"]["predictions"], [-1] * 5)
        self.assertEqual(report["combined"]["soundtrack_ge"], 120)

    def test_silent_and_blank(self):
        data = synthetic()
        data[:, :, :, 48:] = 0
        report = direct(data)
        self.assertEqual(report["audio"]["predictions"], [-1] * 5)
        self.assertEqual(report["combined"]["hits"], 5)
        self.assertEqual(report["combined"]["soundtrack_ge"], 120)
        data.fill(0)
        report = direct(data)
        for name in ("vision", "audio", "combined", "rgb"):
            self.assertEqual(report[name]["predictions"], [-1] * 5)
            self.assertEqual(report[name]["null_ge"], 120)
        rgb = np.zeros((4, 36, 64, 3), np.uint8)
        self.assertFalse(describe(rgb, np.zeros(16000, np.int16)).any())

    def test_rounded_before_scoring(self):
        data = synthetic()
        data[1, 0, :, :48] = 0
        data[1, 0, 0, 0] = 1
        self.assertEqual(direct(data)["vision"]["predictions"][0], -1)

    def test_ambiguous_and_invalid(self):
        scores = np.array([[1, 1 - 5e-11], [1, 1 - 2e-10], [-1, -1], [np.nan, 1]])
        np.testing.assert_array_equal(_predict(scores), [-1, 0, -1, -1])
        data = synthetic()
        for bad in (
            None,
            data[1:],
            data.astype(float),
            data.astype(bool),
            data + 16,
            data.astype(int) - 1,
        ):
            with self.assertRaises(ValueError):
                direct(bad)
