"""Local disposable handsets only. Build with (cd wire && go build -o wire .)."""

import unittest
from hashlib import sha256

from fari.transport import _binding, circuit

BUNDLE = sha256(b"Fari transport test").hexdigest()


def local():
    return circuit(BUNDLE, "seat-1", "seat-2")


class TransportTest(unittest.TestCase):
    def test_binding(self):
        pin = _binding(BUNDLE, "a", "bc")
        self.assertNotEqual(pin, _binding(BUNDLE, "bc", "a"))
        self.assertNotEqual(pin, _binding(BUNDLE, "ab", "c"))
        self.assertNotEqual(pin, _binding("00" * 32, "a", "bc"))
        for args in [("x" * 64, "a", "b"), (BUNDLE, "", "b"), (BUNDLE, "a", "a")]:
            with self.assertRaises(ValueError):
                _binding(*args)

    def test_repair(self):
        with local() as ch:
            first = ch.send("a", "say", [11, 15, 8])
            another = ch.send("a", "say", [4])
            q = ch.send("b", "which", [], reply_to=first)
            self.assertEqual(ch.read(q).reply_to, first)
            answer = ch.send("a", "clarify", [0, 65535], reply_to=q)
            echo = ch.send("b", "echo", [0, 65535], reply_to=answer)
            teach = ch.send("a", "teach", [42], reply_to=echo)
            point = ch.send("b", "refer", [], reply_to=teach)
            frames = list(map(ch.read, [first, another, q, answer, echo, teach, point]))
            self.assertEqual(frames[3].tokens, (0, 65535))
            self.assertEqual([f.seq for f in frames], list(range(1, 8)))
            self.assertEqual(len({f.root for f in frames}), ch.count)
            self.assertEqual(ch.root, frames[-1].root)
            with self.assertRaises(ValueError):
                ch.send("a", "clarify", [4], q)  # already answered
            self.assertEqual(ch.count, 7)
        with self.assertRaises(RuntimeError):
            ch.read(first)
        with self.assertRaises(RuntimeError):
            ch.send("a", "say", [1])

    def test_interleaved_streams(self):
        with local() as ch:
            a = ch.send("a", "part", [1, 2])
            b = ch.send("b", "part", [7])
            second = ch.send("a", "part", [3], a)
            for sender, kind, ref in (
                ("a", "end", a),
                ("b", "cancel", second),
                ("b", "refer", second),
                ("b", "which", second),
            ):
                with self.assertRaises(ValueError):
                    ch.send(sender, kind, [], ref)
            finish = ch.send("a", "end", [4], second)
            self.assertEqual(ch.read(finish).tokens, (1, 2, 3, 4))
            stopped = ch.send("b", "cancel", [], b)
            self.assertEqual(ch.read(stopped).tokens, ())
            with self.assertRaises(ValueError):
                ch.send("b", "end", [], b)
            next_part = ch.send("b", "part", [8], finish)
            complete = ch.send("b", "end", [], next_part)
            self.assertEqual(ch.read(complete).tokens, (8,))
            self.assertEqual(ch.count, 7)

    def test_limit_and_cancel(self):
        with local() as ch:
            tail = None
            for _ in range(16):
                tail = ch.send("b", "part", [0] * 256, tail)
            with self.assertRaises(ValueError):
                ch.send("b", "end", [0], tail)
            with self.assertRaises(ValueError):
                ch.send("b", "cancel", [1], tail)
            ch.send("b", "cancel", [], tail)
            self.assertEqual(ch.count, 17)

    def test_foreign_references_and_malformed_frames(self):
        with local() as ch:
            old = ch.send("b", "say", [1])
        with local() as ch:
            own = ch.send("a", "say", [2])
            for args in [
                ("b", "which", [], old),
                ("a", "which", [], own),
                ("b", "clarify", [3], own),
                ("b", "refer", []),
                ("a", "echo", []),
                ("b", "end", []),
                ("c", "say", [1]),
                ("a", "approve", [2]),
            ]:
                with self.subTest(args=args), self.assertRaises(ValueError):
                    ch.send(*args)
            for tokens in ([], [None], [True], [-1], [65536], [1.25], [7] * 257):
                with self.assertRaises(ValueError):
                    ch.send("a", "say", tokens)
            self.assertEqual(ch.count, 1)
            self.assertEqual(ch.root, ch.read(own).root)
