"""Synthetic Phase X observations and disposable local Comlink handsets."""

import unittest
from unittest.mock import Mock, patch

import numpy as np

from fari.pulse import Playback, deliver, tokenizer
from fari.recognition import digest, names_for, recognize
from fari.transport import circuit


class RecognitionTest(unittest.TestCase):
    def test_missing_ambiguous_and_unique(self):
        words = [(1, 3), (2,), (3, 1), (4, 4, 5), (4, 5, 5)]
        self.assertIsNone(recognize(words, ()))
        self.assertIsNone(recognize(words, (15,)))
        self.assertIsNone(recognize(words, (3, 1)))  # same bag, different order
        self.assertIsNone(recognize(words, (4, 5)))
        self.assertEqual(recognize(words, (5, 4, 4)), 3)
        self.assertEqual(recognize(words, (2,)), 1)

    def test_no_glyph_for_blank_or_unobservable_input(self):
        state = {
            "lo": np.ones(80),
            "gain": np.ones(80),
            "perm": np.arange(80),
            "atoms": np.eye(16, 80),
        }
        samples = np.zeros((3, 80), dtype=int)
        samples[1] = 1
        samples[2, 9] = 15
        self.assertEqual(names_for(state, samples), [(), (), (9,)])

    def test_digest_preserves_component_boundaries(self):
        self.assertNotEqual(digest(b"ab", b"c"), digest(b"a", b"bc"))


class PlaybackTest(unittest.TestCase):
    def setUp(self):
        self.tok = tokenizer()

    def test_invalid_bounds_do_not_send(self):
        ch, decide = Mock(), Mock()
        for size in [0, -1, 256, True, 5.0]:
            with self.subTest(size=size), self.assertRaises(ValueError):
                Playback(ch, self.tok, size)
        player = Playback(ch, self.tok, 5)
        for tick in [-1, 65536, False, 0.0, "2"]:
            with self.subTest(tick=tick), self.assertRaises(ValueError):
                player.push(tick, (0,), decide)
        with self.assertRaises(ValueError):
            player.push(0, (3,) * 257, decide)
        self.assertEqual(player.last, -1)
        self.assertFalse(player.closed)
        ch.send.assert_not_called()
        decide.assert_not_called()

    def test_invalid_notation_never_sent(self):
        ch = Mock()
        for kind, digits in [
            ("part", ()),
            ("cancel", (2,)),
            ("say", (-1,)),
            ("say", (16,)),
            ("say", (True,)),
            ("say", (1,) * 257),
            ("unknown", (0,)),
        ]:
            with self.subTest(kind=kind, digits=digits), self.assertRaises(ValueError):
                deliver(ch, self.tok, "a", kind, digits)
        wrong = Mock()
        wrong.encode.return_value = self.tok.encode("<say><03>")
        with self.assertRaisesRegex(ValueError, "different notation"):
            deliver(ch, wrong, "a", "say", (2,))
        ch.send.assert_not_called()

    def test_foreign_receipt(self):
        ch = Mock()
        ch.read.return_value = Mock(kind="say", sender="b", reply_to=None)
        with self.assertRaisesRegex(ValueError, "unexpected receipt"):
            deliver(ch, self.tok, "a", "say", (2,))

    def test_unknown_entry_closes_driver(self):
        for choice in [-1, 5, 255, False, 0.0]:
            player = Playback(Mock(), self.tok, 5)
            parts = [Mock(id="p"), Mock(id="e", tokens=(0, 0, 0, 1, 7))]
            with (
                self.subTest(choice=choice),
                patch("fari.pulse.deliver", side_effect=parts) as send,
            ):
                with self.assertRaisesRegex(ValueError, "unknown gallery entry"):
                    player.push(1, (7,), Mock(return_value=choice))
                self.assertTrue(player.closed)
                with self.assertRaises(ValueError):
                    player.push(2, (7,), Mock(return_value=0))
                self.assertEqual(send.call_count, 2)
                self.assertEqual(player.actions, [])

    def test_cancel_abstain_then_commit(self):
        with circuit(digest(b"pulse-test"), "one", "two") as ch:
            player = Playback(ch, self.tok, 5)
            refs = [(0,), (1,), (2,), (3,), (4,)]
            decide = Mock(side_effect=lambda w: recognize(refs, w))
            self.assertIsNone(player.push(0, (), decide))
            decide.assert_not_called()
            self.assertEqual(ch.count, 2)
            with self.assertRaises(ValueError):
                player.push(0, (3,), decide)  # canceled tick stays consumed
            self.assertIsNone(player.push(1, (1, 2), decide))
            self.assertEqual(ch.count, 6)
            self.assertEqual(player.actions, [])
            result = player.push(0xABCD, (4,), decide)
            decide.assert_called_with((4,))
            self.assertEqual(result.choice, 4)
            self.assertEqual(result.tick, 0xABCD)
            self.assertEqual(result.root, ch.root)
            event, reply = ch.read(result.event), ch.read(result.reply)
            self.assertEqual(event.kind, "end")
            self.assertEqual(event.tokens, (10, 11, 12, 13, 4))
            self.assertEqual(ch.read(event.reply_to).kind, "part")
            self.assertEqual(
                (reply.kind, reply.reply_to, reply.tokens), ("echo", event.id, (0, 4))
            )
            for stale in (1, 0xABCD):
                with self.assertRaises(ValueError):
                    player.push(stale, (4,), decide)
            self.assertEqual(decide.call_count, 2)
            self.assertEqual(ch.count, 10)
            self.assertEqual(player.actions, [result])

    def test_maximum_tick_payload_and_entry(self):
        with circuit(digest(b"pulse-bounds"), "one", "two") as ch:
            player = Playback(ch, self.tok, 255)
            decide = Mock(return_value=254)
            result = player.push(65535, (15,) * 256, decide)
            decide.assert_called_once_with((15,) * 256)
            self.assertEqual(result.choice, 254)
            self.assertEqual(ch.read(result.reply).tokens, (15, 14))

    def test_no_action_if_acknowledgment_fails(self):
        with circuit(digest(b"pulse-interruption"), "one", "two") as ch:
            player = Playback(ch, self.tok, 5)

            def interrupted(*args, **kwargs):
                self.assertEqual(player.actions, [])
                if args[3] == "refer":
                    raise TimeoutError("no confirmation")
                return deliver(*args, **kwargs)

            with (
                patch("fari.pulse.deliver", side_effect=interrupted),
                self.assertRaises(TimeoutError),
            ):
                player.push(0, (4,), Mock(return_value=4))
            self.assertEqual(ch.count, 3)
            self.assertEqual(player.actions, [])
            self.assertTrue(player.closed)
            with self.assertRaises(ValueError):
                player.push(1, (4,), Mock(return_value=4))
