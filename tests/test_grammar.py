"""Synthetic phase II checks. No model files, handsets, or real decisions."""

import io
import json
import unittest
from itertools import product
from types import SimpleNamespace
from unittest.mock import patch

import numpy as np

from fari import grammar, transport
from fari.speech import ACTIONS, N, Sources, phrase

FIELDS = ("pause clarity", "tone clarity") + tuple(f"field{i}" for i in range(30))
AXES = SimpleNamespace(actions=ACTIONS, fields=FIELDS)
PAIRS = np.array(list(product(range(len(ACTIONS)), range(len(FIELDS)))))


def pair(action, topic):
    return ACTIONS.index(action), FIELDS.index(topic)


def vocabulary():
    # Force ties in inherited symbols. Every label competes for the same form.
    training = PAIRS[~grammar.withheld(AXES, PAIRS)]
    return grammar.Lexicon(training, np.full((len(training), 3), 15, dtype=np.uint8))


class GrammarTests(unittest.TestCase):
    def test_withhold_only_the_five_pairs(self):
        expected = {
            pair("decline", "pause clarity"),
            pair("invite", "tone clarity"),
            pair("deliver", "pause clarity"),
            pair("dispute", "pause clarity"),
            pair("close", "tone clarity"),
        }
        mask = grammar.withheld(AXES, PAIRS)
        self.assertEqual(set(map(tuple, PAIRS[mask])), expected)
        for k in range(2):
            self.assertEqual(set(PAIRS[~mask, k]), set(PAIRS[:, k]))

    def test_all_meanings_are_prefix_free_including_untaught_pairs(self):
        lex = vocabulary()
        words = {lex.say(row) for row in PAIRS}
        self.assertEqual(len(words), 352)
        self.assertEqual(sum(len(word) == 2 for word in words), 11 * 14)
        self.assertEqual(sum(len(word) == 3 for word in words), 11 * 18)
        for row in PAIRS:
            wire = lex.say(row)
            self.assertTrue(all(type(t) is int and 0 <= t < 16 for t in wire))
            self.assertEqual(lex.hear(wire), tuple(row))
            self.assertEqual(lex.inverse[0][wire[:1]], row[0])
            self.assertFalse(any(wire[:k] in words for k in range(1, len(wire))))
        self.assertIn((15, 15), lex.inverse[1])

    def test_missing_axis_and_incomplete_words(self):
        for slot in (0, 1):
            incomplete = PAIRS[PAIRS[:, slot] != 0]
            with self.assertRaises(ValueError):
                grammar.Lexicon(incomplete, np.zeros((len(incomplete), 3), dtype=int))
        lex = vocabulary()
        long = next(lex.say(row) for row in PAIRS if len(lex.say(row)) == 3)
        for bad in ((), long[:1], long[:2], long + (1,), (16,) + long[1:]):
            with self.subTest(word=bad), self.assertRaises((KeyError, ValueError)):
                lex.hear(bad)

    def test_readouts_ignore_test_labels_and_statistics(self):
        # A training-constant feature and a speaker without a personal example.
        rng = np.random.default_rng(403)
        x = rng.normal(size=(30, 4))
        x[:, 0] = 1.0
        y = np.arange(30) % 3
        who = np.arange(30) % 4
        keep = np.arange(30) < 24
        who[-1] = N - 1
        pred, fitted = grammar.train_readouts(x, y, who, keep, 3)
        changed = y.copy()
        changed[~keep] = (changed[~keep] + 1) % 3
        pred2, fitted2 = grammar.train_readouts(x, changed, who, keep, 3)
        np.testing.assert_array_equal(pred, pred2)
        x[~keep] *= 100_000
        _, fitted3 = grammar.train_readouts(x, changed, who, keep, 3)
        for a, b, c in zip(fitted, fitted2, fitted3):
            self.assertTrue(np.isfinite(a).all())
            np.testing.assert_allclose(a, b)
            np.testing.assert_allclose(a, c)
        # The unobserved homes must back off to the same pooled estimate.
        heads = fitted[2]
        np.testing.assert_allclose(heads[-1], heads[-2])

    def test_report_counts_direct_dispute_error_and_excludes_author(self):
        truth = np.array([pair("dispute", "pause clarity"), pair("invite", "tone clarity")])
        codes = np.array([[15, 15, 15], [15, 15, 14]], dtype=np.uint8)
        sources = Sources(np.array([0, N - 1]), truth, codes)
        table = np.zeros((4096, N, 2), dtype=np.int64)
        # Only the author is right in the first row and wrong in the second.
        table[phrase(codes[0]), 0] = truth[0]
        table[phrase(codes[1]), :-1] = truth[1]
        study = SimpleNamespace(actions=ACTIONS, fields=FIELDS, table=table)
        guessed = truth.copy()
        guessed[0, 0] = ACTIONS.index("confirm")
        stats = grammar.points(study, sources, guessed)
        self.assertEqual(stats["disputes"], 1)
        self.assertEqual(stats["misheard_as_confirm"], 1)
        self.assertEqual(stats["original_on_withheld"], 0.5)
        self.assertEqual(stats["withheld"]["joint"], 0.5)
        self.assertEqual(stats["withheld"]["topic"], 1.0)
        self.assertEqual(stats["per_combination"]["dispute/pause clarity"]["joint"], 0.0)


class StreamTests(unittest.TestCase):
    def setUp(self):
        # Keep the actual Python framing and assembly code. Substitute a byte
        # buffer and receipt callback for the external process.
        self.lex = vocabulary()
        self.sent = []
        self.proc = SimpleNamespace(stdin=io.BytesIO(), stdout=None)
        self.channel = transport._Channel(self.proc)
        self.start_receiving = patch.object(transport, "_receive", side_effect=self.receipt)
        self.start_receiving.start()
        self.addCleanup(self.start_receiving.stop)

    def receipt(self, _):
        packet = json.loads(self.proc.stdin.getvalue().splitlines()[-1])
        n = len(self.sent) + 1
        self.sent.append(packet)
        return dict(packet, id=f"{n:064x}", root=f"{100 + n:064x}", seq=n)

    def check_chain(self, kinds, senders):
        self.assertEqual([p["kind"] for p in self.sent], kinds)
        self.assertEqual([p["from"] for p in self.sent], list(senders))
        self.assertNotIn("reply_to", self.sent[0])
        for i, packet in enumerate(self.sent[1:], 1):
            self.assertEqual(packet["reply_to"], f"{i:064x}")

    def test_direct_echo_does_not_ask_for_labels(self):
        target = pair("decline", "pause clarity")
        self.assertEqual(grammar.stream(self.channel, self.lex, target, target), (target, False))
        self.check_chain(["part", "end", "echo"], "aab")
        prefix, suffix, echo = [p["tokens"] for p in self.sent]
        self.assertEqual(len(prefix), 1)
        self.assertEqual(tuple(prefix + suffix), self.lex.say(target))
        self.assertEqual(echo, list(target))

    def test_rare_dispute_and_topic_only_error_require_explicit_repair(self):
        for guessed in [pair("confirm", "pause clarity"), pair("dispute", "tone clarity")]:
            with self.subTest(guessed=guessed):
                self.sent.clear()
                channel = transport._Channel(self.proc)
                target = pair("dispute", "pause clarity")
                result = grammar.stream(channel, self.lex, guessed, target)
                self.assertEqual(result, (target, True))
                self.check_chain(["part", "end", "echo", "refer", "which", "clarify"], "aababa")
                prefix, suffix, echo, reject, question, clarification = [
                    p["tokens"] for p in self.sent
                ]
                self.assertEqual(tuple(prefix + suffix), self.lex.say(guessed))
                self.assertEqual(echo, list(guessed))
                self.assertEqual((reject, question), ([], []))
                self.assertEqual(clarification, list(target))

    def test_changed_receipt_stops_before_echo_or_repair(self):
        def substituted(pipe):
            receipt = self.receipt(pipe)
            if receipt["kind"] == "end":
                receipt["tokens"] = [999]
            return receipt

        target = pair("dispute", "pause clarity")
        with (
            patch.object(transport, "_receive", side_effect=substituted),
            self.assertRaises(RuntimeError),
        ):
            grammar.stream(self.channel, self.lex, target, target)
        self.assertEqual(len(self.sent), 2)
        with self.assertRaises(RuntimeError):
            self.channel.send("a", "say", [1])


if __name__ == "__main__":
    unittest.main()
