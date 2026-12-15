"""Phase VIII. Synthetic scenes only. Live checks require the disposable wire bridge."""

import io
import unittest
import wave
from itertools import permutations

import numpy as np
from tokenizers import Tokenizer

from fari.adapt import next_word
from fari.crossing import LINKS, PAIRS, meet, return_words, utter
from fari.curiosity import choose
from fari.duet import decide, imitate
from fari.feedback import MASKS, conversation, restrict
from fari.instruments import png, wav
from fari.islands import infer, invent
from fari.lexicon import fit, translate
from fari.partial import fit_partial
from fari.soundings import EXAM, ISLANDS, NAMES, TRAIN, perceive, samples, stimulus
from fari.teaching import NOTATION, frame
from fari.transport import circuit


def state(order, offset):
    return np.r_[order, (np.arange(12) + offset) % 16]


class IslandsTest(unittest.TestCase):
    def test_draw_and_pairs(self):
        self.assertEqual(len(PAIRS), 198)
        self.assertEqual(len(set(LINKS)), 396)
        self.assertEqual(sorted(sum(ISLANDS, ())), list(range(23)))
        self.assertEqual(ISLANDS[3], (13, 16, 10, 1, 17))
        self.assertEqual(NAMES[0], "Portuguese fado")
        for seats in ISLANDS:
            for i in seats:
                self.assertEqual(
                    {b for a, b in LINKS if a == i}, set(range(23)) - set(seats)
                )

    def test_compositions(self):
        self.assertEqual(len(set(map(tuple, TRAIN)) | set(map(tuple, EXAM))), 64)
        for column in TRAIN.T:
            np.testing.assert_array_equal(np.bincount(column), np.full(4, 12))
        for style in range(4):
            for held, scenes in ((False, TRAIN), (True, EXAM)):
                rows = list(samples(style, 615, held))
                np.testing.assert_array_equal([r[2] for r in rows], scenes)
                for _, card, _, _ in rows:
                    self.assertEqual(card.shape, (88,))
                    self.assertTrue(np.all((card >= 0) & (card <= 15)))
                    self.assertEqual(perceive(restrict(card, 1))[0], -1)
                    np.testing.assert_array_equal(
                        perceive(restrict(card, 0))[1:], [-1, -1]
                    )

    def test_media(self):
        pixels, signal = stimulus(0, TRAIN[0], 222)
        self.assertEqual(png(pixels)[:8], b"\x89PNG\r\n\x1a\n")
        with wave.open(io.BytesIO(wav(signal))) as clip:
            self.assertEqual((clip.getframerate(), clip.getnframes()), (16000, 16000))
            self.assertEqual(clip.getnchannels(), 1)

    def test_naming(self):
        table = invent(np.zeros((3, 4, 16)))
        for row in table:
            self.assertEqual(len(set(row)), 4)
        for order in permutations(range(3)):
            target = state(order, 9)
            words = utter(target, TRAIN)
            rules, names = infer(TRAIN, words)
            np.testing.assert_array_equal(rules, order)
            np.testing.assert_array_equal(names.ravel(), target[3:])
            self.assertEqual((utter(target, np.array([-1, 1, 2])) < 0).sum(), 1)

    def test_fit_and_erasures(self):
        left = state((1, 2, 0), 14)
        right = state((2, 0, 1), 11)
        x, y = utter(left, TRAIN), utter(right, TRAIN)
        expected = utter(right, EXAM)
        for method in (fit, fit_partial):
            np.testing.assert_array_equal(
                translate(utter(left, EXAM), *method(x, y)), expected
            )
            self.assertTrue(np.all(translate(x, *method(x[:0], y[:0])) == -1))
        y[:, 1] = -1
        _, table = fit_partial(x, y)
        self.assertTrue(np.all(table[1] == -1))
        with self.assertRaises(ValueError):
            fit(x, y)
        with self.assertRaises(ValueError):
            translate(x, np.array([1, 2, 2]), table)

    def test_questions(self):
        x = TRAIN.copy()
        y = x[:, ::-1].copy() + 6
        for method in (choose, next_word):
            asked = []
            for _ in range(8):
                asked.append(method(x, asked, y[asked]))
            self.assertEqual(len(set(asked)), 8)
            with self.assertRaises(ValueError):
                method(x, [0, 0], y[:2])
            with self.assertRaises(ValueError):
                method(x, [0, 1], np.zeros((2, 3), int))
            with self.assertRaises(ValueError):
                method(x, list(range(len(x))), y)
        missing = np.full((5, 3), -1, int)
        self.assertEqual(next_word(x, list(range(5)), missing), 5)

    def test_no_nickname_from_unknown(self):
        current = np.array([3, 8])
        meanings = EXAM[[0, 11]]
        rng = np.random.default_rng(207)
        order, table = fit(TRAIN[:0], TRAIN[:0])
        unchanged = imitate(
            current, np.column_stack(([4, 7], meanings)), meanings, order, table, rng
        )
        np.testing.assert_array_equal(unchanged, current)
        np.testing.assert_array_equal(
            decide(current, np.array([0, 1, 1]), np.array([3, 3, 5])), [1, 0, -1]
        )

    def test_live_replay(self):
        cards = {tuple(obs): card for _, card, obs, _ in samples(2, 44)}
        listener = state((2, 1, 0), 7)
        tok = Tokenizer.from_file(str(NOTATION))
        menu = np.random.default_rng(1).permutation(TRAIN)[:24]
        with circuit("aa" * 32, "left", "right") as ch:
            lesson = meet(ch, tok, "a", menu, cards, listener, True)
            self.assertEqual(len(set(lesson["asked"])), 6)
            _, ref = frame(ch, tok, "a", "say", EXAM)
            guesses = translate(EXAM, lesson["order"], lesson["table"])
            guesses[0, 2] = -1
            np.testing.assert_array_equal(
                return_words(ch, tok, "a", guesses, ref), guesses
            )
            masks = np.array(MASKS)
            first = conversation(ch, tok, "a", menu, cards, listener, masks)
            second = conversation(ch, tok, "a", menu, cards, listener, masks[::-1])
            self.assertNotEqual(first["asked"], second["asked"])
            replay = conversation(
                ch, tok, "a", menu, cards, listener, masks, first["asked"]
            )
            np.testing.assert_array_equal(first["aligned"], replay["aligned"])
            self.assertEqual(ch.count, 66)
