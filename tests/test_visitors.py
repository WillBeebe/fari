"""Offline checks only. No subscription or inference CLI is invoked."""

import json
import os
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from fari import visitors as v


def reply(obj, code=0, stderr=b""):
    return subprocess.CompletedProcess([], code, json.dumps(obj).encode(), stderr)


class TestPuzzles(unittest.TestCase):
    def test_puzzle_reproducibility_blinding_and_balance(self):
        self.assertEqual(v.LAWS.count("sum"), 2)
        self.assertEqual(v.LAWS.count("xor"), 2)
        questions = set()
        for i in range(4):
            grid, target = v.puzzle(i)
            self.assertEqual((grid, target), v.puzzle(i))
            self.assertEqual(len(target), 16)
            q = v.prompt(grid)
            questions.add(q)
            self.assertEqual(q.count("??"), 17)  # One in instructions.
            for clue in ("xor", "latin", "addition", "permutation", "sum", "modulo"):
                self.assertNotIn(clue, q.lower())
            for line, row in zip(q.splitlines()[-8:], grid, strict=True):
                self.assertEqual(
                    line.split(), ["??" if x is None else f"{x:02d}" for x in row]
                )
            for group in [*grid, *zip(*grid)]:
                self.assertLessEqual(group.count(None), 3)
            missing = iter(target)
            solved = [[next(missing) if x is None else x for x in row] for row in grid]
            self.assertEqual(list(missing), [])
            for group in [*solved, *zip(*solved)]:
                self.assertEqual(sorted(group), list(range(8)))
        self.assertEqual(len(questions), 4)

    def test_scores_and_limits_of_the_control(self):
        report = v.report({})
        self.assertEqual(report["uniform_expected"], 8)
        self.assertEqual(report["trivial_correct"], 53)
        self.assertEqual(report["propagated_correct"], 64)
        self.assertEqual(sum(p["single_candidate"] for p in report["puzzles"]), 47)
        self.assertEqual(v.propagate([[None] * 8 for _ in range(8)]), [None] * 64)
        for i in range(4):
            grid, key = v.puzzle(i)
            self.assertEqual(v.propagate(grid), key)
            self.assertEqual(grid, v.puzzle(i)[0])

    def test_only_glyphs(self):
        answer = " 00 1 02 3 4 5 6 7\n" * 2
        self.assertEqual(v.parse(answer), list(range(8)) * 2)
        for bad in (
            "",
            answer + "0",
            answer[3:],
            answer.replace("00", "08"),
            answer.replace("00", "+1"),
            "Response " + answer,
        ):
            self.assertIsNone(v.parse(bad))


class TestVisitors(unittest.TestCase):
    def test_cli_isolation(self):
        with (
            patch.dict(
                os.environ, {"ANTHROPIC_API_KEY": "example", "XAI_API_KEY": "example"}
            ),
            patch.object(subprocess, "run") as invoke,
        ):
            v.call(["fake"], 10)
            args = invoke.call_args.kwargs
            self.assertNotIn("ANTHROPIC_API_KEY", args["env"])
            self.assertNotIn("XAI_API_KEY", args["env"])
            self.assertFalse(Path(args["cwd"]).exists())
        for name in v.TIMEOUT:
            cmd = v.command(name, "question")
            self.assertEqual(cmd[cmd.index("--tools") + 1], "")
            self.assertEqual(cmd[cmd.index("--max-turns") + 1], "1")
            self.assertEqual(cmd[-1], "question")
            self.assertNotIn("--dangerously-skip-permissions", cmd)

    def test_subscription_gate(self):
        for method, plan, expected in (
            ("claude.ai", "pro", True),
            ("claude.ai", "max", True),
            ("api", "pro", False),
            ("claude.ai", "free", False),
        ):
            with patch.object(
                v,
                "call",
                return_value=reply(
                    {"loggedIn": True, "authMethod": method, "subscriptionType": plan}
                ),
            ):
                self.assertEqual(v.subscription(), expected)

    def test_sensitive_free_text_never_persisted(self):
        obj = {
            "result": "opaque individual text",
            "thinking": "hidden detail",
            "usage": {
                "input_tokens": 53,
                "debug": "opaque",
                "reasoning_tokens": "text",
            },
        }
        row = v.outcome(reply(obj))
        self.assertEqual(row["usage"], {"input_tokens": 53})
        self.assertEqual(row["status"], "invalid_answer")
        self.assertIsNone(row["answers"])
        self.assertNotIn("opaque", json.dumps(row))
        self.assertNotIn("hidden", json.dumps(row))
        self.assertEqual(v.outcome(reply({}, 1, b"login required"))["status"], "access")

    def test_status_in_success_envelope(self):
        for msg, status in [("please sign in", "access"), ("quota exceeded", "quota")]:
            self.assertEqual(v.outcome(reply({"result": msg}))["status"], status)

    def test_access_failure_makes_no_requests(self):
        with (
            tempfile.TemporaryDirectory() as root,
            patch.object(v, "subscription", return_value=False),
            patch.object(v, "call") as request,
            patch("builtins.print"),
        ):
            rows = v.provider("claude", Path(root))
            self.assertEqual([x["status"] for x in rows], ["access"] + ["stopped"] * 3)
            request.assert_not_called()

    def test_error_and_quota_scoring(self):
        def fake_call(cmd, timeout):
            if cmd[0] == "grok":
                return reply({}, 1, b"rate limit")
            if cmd[1] == "auth":
                return reply(
                    {
                        "loggedIn": True,
                        "authMethod": "claude.ai",
                        "subscriptionType": "pro",
                    }
                )
            i = [v.prompt(v.puzzle(n)[0]) for n in range(4)].index(cmd[-1])
            if i == 2:
                raise subprocess.TimeoutExpired([], timeout)
            answer = " ".join(map(str, v.puzzle(i)[1]))
            return reply({"result": answer, "usage": {"input_tokens": 12}})

        with (
            tempfile.TemporaryDirectory() as root,
            patch.object(v, "call", side_effect=fake_call) as client,
            patch("builtins.print"),
        ):
            out = Path(root) / "visitors"
            summary = v.run(out)
            claude, grok = [summary["providers"][key] for key in ("claude", "grok")]
            self.assertEqual(claude["statuses"], ["ok", "ok", "timeout", "ok"])
            self.assertEqual(claude["correct"], 48)
            self.assertEqual(claude["total"], 64)
            self.assertEqual(claude["usage"], {"input_tokens": 36})
            self.assertEqual(
                grok["statuses"], ["quota", "stopped", "stopped", "stopped"]
            )
            self.assertEqual(grok["errors"], 1)
            self.assertEqual(grok["correct"], 0)
            self.assertEqual(client.call_count, 6)  # 4 Claude + 1 auth check + 1 Grok
            self.assertEqual(json.loads((out / "visitors.json").read_text()), summary)
            self.assertEqual(stat.S_IMODE(out.stat().st_mode), 0o700)
            for path in out.iterdir():
                self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
            with self.assertRaises(FileExistsError):
                v.run(out)
            self.assertEqual(client.call_count, 6)


if __name__ == "__main__":
    unittest.main()
