"""Synthetic controls for room capture, stationary noise removal and route selection."""

import unittest
from unittest.mock import patch

import numpy as np

from fari.ear_choice import choose, suppress
from fari.hearing import calibrate, capture
from fari.soundings import SCENES, TRAIN, sketch, stimulus


class EarChoiceTest(unittest.TestCase):
    def test_filter_removes_steady_components_and_preserves_a_burst(self):
        # DC in all windows, with one alternating burst at the Nyquist bin.
        burst = np.zeros(16000, dtype=np.int16)
        burst[:2000:2] = 12000
        burst[1:2000:2] = -12000
        mixed = burst + 500
        before = mixed.copy()
        result = suppress(mixed)
        self.assertEqual(result.dtype, np.int16)
        np.testing.assert_array_equal(result, burst)
        np.testing.assert_array_equal(mixed, before)
        np.testing.assert_array_equal(suppress(np.zeros_like(mixed)), 0)

    def test_filter_requires_one_second_of_pcm16(self):
        for invalid in ([], np.zeros(16000), np.zeros(16000, np.uint16)):
            with self.assertRaises(TypeError):
                suppress(invalid)
        for shape in [(15999,), (8, 2000)]:
            with self.assertRaises(ValueError):
                suppress(np.zeros(shape, np.int16))

    def test_margin_and_tie_break(self):
        clean = np.eye(3, 72, dtype=int)
        wrong = np.roll(clean, 1, axis=0)
        self.assertEqual(choose(clean, wrong, clean), (1, (-1.0, 1.0)))
        self.assertEqual(choose(clean, clean, wrong), (0, (1.0, -1.0)))
        self.assertEqual(choose(clean, clean * 15, clean), (0, (1.0, 1.0)))
        blank = np.zeros_like(clean)
        self.assertEqual(choose(clean, blank, blank), (0, (0.0, 0.0)))

    def test_malformed_calibration_examples(self):
        a = np.eye(3, 72, dtype=int)
        for bad in (a[:1], a[:, :-1], a[:, :, None], -a, a * 16):
            with self.assertRaises(ValueError):
                choose(bad, bad, bad)
        with self.assertRaises(ValueError):
            choose(a, a[:2], a)
        with self.assertRaises(TypeError):
            choose(a, a, a.astype(float))


class HearingTest(unittest.TestCase):
    def test_paired_rooms_and_deterministic_replay(self):
        scenes = SCENES[:3].copy()
        quiet = capture(405, 22, scenes, 0, 1)
        noisy = capture(405, 22, scenes, 1, 1)
        replay = capture(405, 22, scenes, 1, 1)
        np.testing.assert_array_equal(scenes, SCENES[:3])
        np.testing.assert_array_equal(quiet[0], quiet[1])
        np.testing.assert_array_equal(quiet[0], noisy[0])
        np.testing.assert_array_equal(noisy, replay)
        self.assertFalse(np.array_equal(noisy[0][:, 16:], noisy[1][:, 16:]))
        for route in quiet + noisy:
            self.assertEqual(route.shape, (3, 88))
            self.assertIn(route.dtype.kind, "iu")
            self.assertTrue(((0 <= route) & (route < 16)).all())
            np.testing.assert_array_equal(route[:, :16], quiet[0][:, :16])

    def test_render_and_tone_change_with_take(self):
        scenes = np.repeat(SCENES[:1], 2, axis=0)
        rgb = np.zeros((240, 320, 3), dtype=np.uint8)
        with (
            patch(
                "fari.hearing.stimulus", return_value=(rgb, np.zeros(16000))
            ) as render,
            patch("fari.hearing.suppress", wraps=suppress) as filtered,
        ):
            capture(3, 7, scenes, 1, 0)
            capture(3, 7, scenes[:1], 1, 1)
        self.assertEqual(len({call.args[2] for call in render.call_args_list}), 3)
        waves = [call.args[0] for call in filtered.call_args_list]
        self.assertFalse(np.array_equal(waves[0], waves[1]))
        for wave in waves:
            self.assertEqual(wave.dtype, np.int16)
            spectrum = np.abs(np.fft.rfft(wave.reshape(8, 2000), axis=1))
            np.testing.assert_array_equal(spectrum.argmax(axis=1), 29)
            np.testing.assert_allclose(
                spectrum[:, 29] / (1000 * 32767), 0.32, atol=1e-5
            )

    def test_quiet_uses_equal_gain_for_both_routes(self):
        rgb, music = stimulus(0, SCENES[2], 703)
        pcm = np.rint(music * 0.65 * 32767).astype(np.int16)
        with patch("fari.hearing.stimulus", return_value=(rgb, music)):
            clean, raw, filtered = capture(9, 4, SCENES[2:3], 0, 5)
        np.testing.assert_array_equal(clean[0], sketch(rgb, pcm))
        np.testing.assert_array_equal(raw, clean)
        np.testing.assert_array_equal(filtered[0], sketch(rgb, suppress(pcm)))

    def test_calibrate_uses_training_audio_only(self):
        x = np.eye(len(TRAIN), 88, k=16, dtype=int)
        y = np.roll(x, 1, axis=0)
        y[:, :16] = 15
        with patch("fari.hearing.capture", return_value=(x, y, x)) as record:
            self.assertEqual(calibrate(4, 9, 1), (1, (-1.0, 1.0)))
        record.assert_called_once_with(4, 9, TRAIN, 1, stream=0)

    def test_invalid_inputs(self):
        for scenes in (
            [],
            SCENES[:0],
            SCENES[0],
            SCENES[:, 1:],
            SCENES.astype(float),
            -SCENES,
            SCENES + 1,
        ):
            with self.assertRaises(ValueError):
                capture(1, 0, scenes, 0, 1)
        for args in (
            (-1, 0, 0, 0),
            (0, 23, 0, 0),
            (0, 0, 2, 0),
            (0, 0, 0, -1),
            (True, 0, 0, 0),
            (1, 1.0, 1, 1),
        ):
            seed, seat, room, stream = args
            with self.assertRaises((TypeError, ValueError)):
                capture(seed, seat, SCENES[:1], room, stream)
