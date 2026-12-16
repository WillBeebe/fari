"""No signed home, external files, model or private aggregate required."""

import hashlib
import json
import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from fari import beat_workshop as workshop
from fari.beat_workshop import load_snapshot, settle, valid

HUSH = "C-E-G-EC"
ECHO = "CEG-CEG-"
BAD = "CEG-CEGC"
NAMES = ["a", "b", "c"]
SNAPSHOT = {n: {"seat": n, "cost_due": 1, "repairs_due": 2} for n in NAMES}


def wave(i):
    return [
        {
            "wave": i,
            "seat": name,
            "peer": peer,
            "event": f"{i}/{name}",
            "brief": "echo",
            "seen": "echo",
            "score": ECHO,
            "heard": ECHO,
            "confirm": True,
        }
        for name, peer in zip(NAMES, ["b", "c", "a"])
    ]


class WorkshopTest(unittest.TestCase):
    def test_rules(self):
        for brief, good, bad in (
            ("hush", HUSH, ["C-E-G-EE", "C-E-C-EC", "CEGCEG-C"]),
            ("echo", ECHO, ["CEGGCEGG", "CEG-ECG-", "C-C-C-C-"]),
            ("climb", "C-CEGEGG", ["CEG-CEGC", "GCECG-EG", "CEG--CEG"]),
        ):
            self.assertTrue(valid(brief, good))
            for score in bad + [good + " ", good.lower(), good.replace("-", "–"), ""]:
                self.assertFalse(valid(brief, score))
        self.assertFalse(valid("unknown", ECHO))

    def test_slot_priority_help_and_oldest_first(self):
        rows = wave(0) + wave(1) + wave(2) + wave(3)
        rows[0]["score"] = BAD  # a confirms b's error
        rows[2].update(score=BAD, heard=BAD, confirm=False)  # c disputes a
        rows[5].update(
            brief="hush", seen="hush", score="C-E-G-EE", heard="C-E-G-EE", confirm=False
        )  # a still helps during rest
        # b's suppressed trial cannot impose another cost or debt.
        rows[4]["score"] = BAD
        before = deepcopy(rows)
        result = settle(rows, NAMES, SNAPSHOT)
        self.assertEqual(rows, before)
        a, b, c = result["seats"]
        events = result["events"]
        self.assertEqual(
            [e["slot"] for e in events[::3]], ["commission", "rest", "repair", "repair"]
        )
        self.assertFalse(events[3]["settled"])
        self.assertFalse(events[4]["settled"])
        self.assertTrue(events[5]["settled"])
        self.assertEqual(
            events[6]["repair"],
            {
                "method": "mechanical editor",
                "event": "0/c",
                "brief": "echo",
                "score": ECHO,
            },
        )
        self.assertEqual(events[9]["repair"]["event"], "1/c")
        self.assertEqual(events[9]["repair"]["score"], HUSH)
        self.assertEqual(events[4]["repair"]["event"], "0/a")
        self.assertEqual(
            (a["cost_due"], a["turns_lost"], a["confirmed_in_error"]), (0, 1, 1)
        )
        self.assertEqual(
            (a["broken"], a["repairs_due"], a["verified_repairs"]), (2, 0, 2)
        )
        self.assertEqual((a["accepted"], a["valid_deliveries"]), (4, 2))
        self.assertEqual(
            (b["turns_lost"], b["repair_attempts"], c["broken"]), (0, 1, 0)
        )
        self.assertEqual(a["peer"], SNAPSHOT["a"])
        self.assertEqual(result, settle(rows, NAMES, SNAPSHOT))

    def test_terminal_obligations_and_correct_dispute(self):
        rows = wave(0)
        rows[0]["score"] = BAD
        rows[1].update(heard=BAD, confirm=False)  # valid score wrongly disputed
        rows[2].update(score=BAD, heard=BAD, confirm=False)
        a, b, c = settle(rows, NAMES, SNAPSHOT)["seats"]
        self.assertEqual((a["cost_due"], a["turns_lost"], a["repairs_due"]), (1, 0, 1))
        self.assertEqual((b["repairs_due"], b["repair_attempts"]), (1, 0))
        self.assertEqual((c["broken"], c["valid_deliveries"], c["cost_due"]), (0, 1, 0))

    def test_failed_repair_remains_open(self):
        rows = wave(0) + wave(1)
        rows[0]["score"] = BAD
        with patch.object(workshop, "_edit", return_value=BAD):
            b = settle(rows, NAMES, SNAPSHOT)["seats"][1]
        self.assertEqual(
            (b["repair_attempts"], b["verified_repairs"], b["repairs_due"]), (1, 0, 1)
        )

    def test_reject_malformed_or_reused(self):
        for changes in [
            {"event": "0/a"},
            {"seat": "b"},
            {"peer": "a"},
            {"wave": True},
            {"wave": 0},
            {"brief": "other"},
            {"heard": "CEG"},
            {"confirm": 1},
            {"seen": "hush"},
            {"confirm": False},
            {"score": "CEG-CEG "},
        ]:
            rows = wave(0) + wave(1)
            rows[3].update(changes)
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                settle(rows, NAMES, SNAPSHOT)
        with self.assertRaises(ValueError):
            settle(wave(0)[:-1], NAMES, SNAPSHOT)


class SnapshotTest(unittest.TestCase):
    def setUp(self):
        self.names = [f"n{i}" for i in range(23)]
        self.seats = [
            dict.fromkeys(workshop._COUNTS, 0)
            | {
                "seat": n,
                "decisions": 8,
                "personal_models": ["m"] * 4,
                "routes": {"m": 8},
            }
            for n in self.names
        ]

    def read(self, override=None):
        data = {
            "schema": "material-scores/v1",
            "rounds": 4,
            "checkpoint": workshop._CHECKPOINT,
            "decisions": 184,
        }
        raw = json.dumps(data | {"seats": self.seats}).encode()
        digest = hashlib.sha256(raw).hexdigest()
        meta = data | {"aggregate_path": "aggregate", "aggregate_sha256": digest}
        meta.update(override or {})
        with (
            patch.object(workshop, "_SHA256", digest),
            patch.object(
                Path, "read_bytes", side_effect=[json.dumps(meta).encode(), raw]
            ),
        ):
            return load_snapshot(Path("handoff"), self.names)

    def test_snapshot(self):
        self.assertEqual(self.read()["n5"], self.seats[5])
        for override in [
            {"rounds": 3},
            {"checkpoint": "wrong"},
            {"aggregate_sha256": "wrong"},
            {"decisions": 0},
        ]:
            with self.assertRaises(ValueError):
                self.read(override)
        self.names[1] = "unlisted"
        with self.assertRaises(ValueError):
            self.read()

    def test_inconsistent_counts(self):
        for field in [
            "cost_due",
            "repairs_due",
            "accepted",
            "decisions",
            "verified_repairs",
        ]:
            self.seats[2][field] += 1
            with self.subTest(field=field), self.assertRaises(ValueError):
                self.read()
            self.seats[2][field] -= 1
