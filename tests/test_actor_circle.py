"""The circle must distinguish a matching word from a matching route."""

import json
import re
import tempfile
import unittest
from pathlib import Path

from bench.actors import circle, report


class CircleTest(unittest.TestCase):
    def setUp(self):
        self.names = ["a", "b", "c"]
        self.routes = [
            ("a", "b"),
            ("a", "c"),
            ("b", "c"),
            ("b", "a"),
            ("c", "a"),
            ("c", "b"),
        ]
        # B and C produce identical answer symbols for different reasons.
        self.facts = {
            "a": ([1], ("refer", [1])),
            "b": ([2], ("refer", [2])),
            "c": ([3], ("which", [2])),
        }

    def trace(self, crossed):
        rows = []
        for step in ("ask", "back"):
            for i in reversed(range(6)):
                a, b = self.routes[i]
                decision, answer = self.facts[a][0], self.facts[b][1]
                request, reply = ("say", decision), answer
                if step == "back":
                    neighbor = self.routes[i ^ 1][1] if crossed else b
                    word = self.facts[neighbor][1][1]
                    request = ("teach", word)
                    reply = ("echo", decision) if answer[1] == word else ("which", [])

                def frame(seq, content):
                    n = 2 * len(rows) + seq
                    return {
                        "Seq": seq,
                        "From": "ab"[seq - 1],
                        "Kind": content[0],
                        "Tokens": content[1],
                        "ID": f"{n:064x}",
                        "Root": f"{100 + n:064x}",
                        "ReplyTo": f"{n - 1:064x}" if seq == 2 else "",
                    }

                rows.append(
                    {
                        "Ticket": f"{step}_{i}",
                        "From": a,
                        "To": b,
                        "ReplyLine": 4,
                        "Request": frame(1, request),
                        "Response": frame(2, reply),
                    }
                )
        return rows

    def test_swapped_equal_words_and_receipt_navigation(self):
        with tempfile.TemporaryDirectory() as temp:
            base = Path(temp)
            for tag in ("matched", "crossed"):
                crossed = tag == "crossed"
                data = "\n".join(map(json.dumps, self.trace(crossed)))
                audit = circle.audit(data, self.routes, self.facts, crossed)
                self.assertEqual(audit["echoes"], 2 if crossed else 6)
                (base / f"{tag}.jsonl").write_text(data)
            page = report.build(base)
            self.assertEqual(page.count('class="proof"'), 24)
            self.assertIn("The swap changed 4 words", page)
            self.assertFalse(
                set(re.findall(r'<a [^>]*href="#([^"]+)"', page))
                - set(re.findall(r' id="([^"]+)"', page))
            )

    def test_wrong_sender_memory_fails_the_oracle(self):
        rows = self.trace(False)
        rows[-1]["Response"]["Tokens"] = [3]
        with self.assertRaisesRegex(ValueError, "back_0"):
            circle.audit(
                "\n".join(map(json.dumps, rows)), self.routes, self.facts, False
            )

    def test_matching_and_crossed_programs_only_change_return_bindings(self):
        matched = circle.source(self.names, self.routes, False)
        crossed = circle.source(self.names, self.routes, True)
        self.assertIn("back_0 = send a to b <teach> $heard_0", matched)
        self.assertIn("back_0 = send a to b <teach> $heard_1", crossed)
        self.assertEqual(
            *[re.sub(r"\$heard_\d+", "word", src) for src in (matched, crossed)]
        )
