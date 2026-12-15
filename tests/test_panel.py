"""Offline panel checks using synthetic receipts and simulated subprocesses."""

import base64
import io
import json
import tempfile
import unittest
from contextlib import redirect_stdout
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from fari import panel


def fixture(spec):
    """Only the fields needed for local binding checks. These fixtures are unsigned."""
    run = {
        "status": "completed",
        "nexum_goal_id": "test",
        "pipeline": deepcopy(spec),
        "nodes": {},
    }
    for node in spec["nodes"]:
        i = node["id"]
        answer = "synthetic critique " + i
        digest = panel.digest(answer)
        task = {
            "Nonce": i,
            "GoalID": "test",
            "Purpose": node["goal"],
            "SpecificationHash": panel.digest(panel.compact(node["goal"])),
            "AcceptanceHash": panel.digest(panel.compact(node["acceptance_criteria"])),
        }
        result = {
            "Lease": {"GoalID": "test", "TaskID": i, "ProtocolID": i},
            "Head": i,
            "Outcome": "accepted",
            "Artifacts": [{"Slot": "output", "Digest": digest}],
        }
        proof = panel.compact({"Task": task, "Result": result}).encode()
        finalized = {
            "node_id": i,
            "head": i,
            "task_id": i,
            "protocol_id": i,
            "outcome": "accepted",
            "slot": "output",
            "size": len(answer.encode()),
            "result": result,
            "digest": digest,
            "handoff_json": base64.b64encode(proof).decode(),
        }
        run["nodes"][i] = {
            "id": i,
            "model_enum": node["model"],
            "status": "completed",
            "session_mode": "new_session",
            "output": answer,
            "outcome": "accepted",
            "nexum_task_id": i,
            "nexum_protocol_id": i,
            "nexum_head": i,
            "handoff_digest": digest,
            "finalized": finalized,
        }
    return run


class PanelTests(unittest.TestCase):
    def test_default_print_only(self):
        with patch.object(panel.subprocess, "check_output") as command:
            for stage in panel.QUESTIONS:
                out = io.StringIO()
                with redirect_stdout(out):
                    panel.main(["--panel", stage])
                plan = json.loads(out.getvalue())
                self.assertEqual(plan, panel.plan(stage))
                self.assertEqual(len(plan["nodes"]), 2)
                for node in plan["nodes"]:
                    self.assertEqual(node["permission_policy"], "strict")
                    self.assertEqual(node["session_mode"], "new_session")
                    self.assertTrue(node["goal"].endswith(panel.digest(node["prompt"])))
            command.assert_not_called()

    def test_metadata_only_and_rejection(self):
        spec = panel.plan()
        run = fixture(spec)
        with patch.object(panel.subprocess, "check_output") as command:
            self.assertFalse(panel.verify(run, spec)["handoffs_verified"])
            command.assert_not_called()
        for field in ("model_enum", "status", "output", "nexum_head", "nexum_task_id"):
            changed = deepcopy(run)
            changed["nodes"]["fari0"][field] = "different"
            with self.subTest(field=field), self.assertRaises(ValueError):
                panel.verify(changed, spec)
        with self.assertRaises(ValueError):
            panel.verify(run, panel.plan("evidence"))
        run["pipeline"]["nodes"][1]["prompt"] = "another question"
        with self.assertRaises(ValueError):
            panel.verify(run, spec)

    def test_room_checked_against_both_results(self):
        def local_room(cmd, timeout):
            self.assertEqual(cmd[:2], ["room", "verify"])
            result = json.loads(cmd[2].read_bytes())["Result"]
            self.assertEqual(cmd[3], result["Lease"]["TaskID"])
            self.assertEqual(cmd[4], panel.digest(panel.compact(result)))
            return json.dumps(result).encode()

        spec = panel.plan("evidence")
        run = fixture(spec)
        with patch.object(
            panel.subprocess, "check_output", side_effect=local_room
        ) as cmd:
            summary = panel.verify(run, spec, room="room")
            self.assertTrue(summary["handoffs_verified"])
            self.assertEqual(cmd.call_count, 2)
            self.assertNotIn("synthetic critique", str(summary))
        with (
            patch.object(panel.subprocess, "check_output", return_value=b"{}"),
            self.assertRaises(ValueError),
        ):
            panel.verify(run, spec, room="room")

    def test_preserve_run_and_refuse_overwrite(self):
        spec = panel.plan("evidence")
        run = fixture(spec)
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "review.json"
            with patch.object(
                panel.subprocess,
                "check_output",
                return_value=json.dumps({"run": run}).encode(),
            ) as cmd:
                panel.dispatch(spec, "dag-ctl", out)
                self.assertEqual(json.loads(out.read_text()), run)
                self.assertEqual(out.stat().st_mode & 0o077, 0)
                with self.assertRaises(FileExistsError):
                    panel.dispatch(spec, "dag-ctl", out)
                cmd.assert_called_once()
