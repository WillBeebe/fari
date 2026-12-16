"""No home or archive access. Use synthetic audited Fari exchanges only."""

import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from test_beat_audit import event

from fari.timeline import EVENT, Timelines, project, project_many, restore, word

BINARY = Path(__file__).resolve().parents[1] / "bin" / "faritime"
ORDER = [2, 0, 1]


def receipt(i=0, phase="learn", lamp=0):
    row = event(i)
    row.update(
        phase=phase,
        lamp=lamp,
        seat="demo",
        wave=i,
        pulls=[0, 0, 0],
        rewards=[0.0, 0.0, 0.0],
        times_ms=[[125 * (j + 1), 0, 0] for j in range(8)],
    )
    return row


class TimelineTest(unittest.TestCase):
    def test_replay_is_causal(self):
        row = receipt()
        data = project(row)
        self.assertEqual(len(data), 8 * EVENT.size)
        for i, (t, obs, decision, confidence) in enumerate(EVENT.iter_unpack(data)):
            self.assertEqual(t, (i + 1) * 125_000_000)
            self.assertEqual(obs, word(row["frames"][i + 1]["tokens"]))
            self.assertEqual(confidence, 0.5)
            self.assertEqual(decision & 0xFFFFF, 0 if i < 7 else 0x20070)
        self.assertNotEqual(word([0, 1]), word([1]))
        mem = restore(data, ORDER)
        self.assertEqual(mem.pulls.sum(), 1)
        self.assertAlmostEqual(mem.rewards[0, 2], 7 / 24)
        follow = receipt(1)
        follow.update(pulls=mem.pulls[0].tolist(), rewards=mem.rewards[0].tolist())
        data2 = project(follow, start=1_000_000_000)
        self.assertEqual(EVENT.unpack_from(data2)[3], (1 + 7 / 24) / 3)
        self.assertEqual(restore(data + data2).pulls.sum(), 2)

    def test_revision_resets_fusion_and_transfer_is_frozen(self):
        rows = [receipt(), receipt(1, "harmonics"), receipt(2, "transfer", 1)]
        raw = b"".join(project_many(rows))
        mem = restore(raw, ORDER)
        self.assertEqual(mem.pulls.sum(), 1)
        self.assertEqual(mem.pulls[0, 2], 1)

    def test_invalid_replay(self):
        data = project(receipt())
        with self.assertRaisesRegex(ValueError, "route drift"):
            restore(data, [0, 1, 2])
        with self.assertRaisesRegex(ValueError, "incomplete"):
            restore(data[:-1])
        with self.assertRaisesRegex(ValueError, "ordering"):
            restore(data + data)
        t, obs, d, _ = EVENT.unpack_from(data)
        with self.assertRaisesRegex(ValueError, "confidence drift"):
            restore(EVENT.pack(t, obs, d, 0.9) + data[EVENT.size :])
        with self.assertRaisesRegex(ValueError, "invalid beat"):
            restore(EVENT.pack(t, obs, d | 1, 0.5) + data[EVENT.size :])
        for time in (0, 125, float("nan"), float("inf")):
            row = receipt()
            row["times_ms"][1][0] = time
            with self.assertRaises(ValueError):
                project(row)
        row = receipt()
        row["frames"][-1]["tokens"][2] = 8
        with self.assertRaisesRegex(ValueError, "feedback"):
            project(row)

    @unittest.skipUnless(BINARY.is_file(), "build bin/faritime for the CLI test")
    def test_extend_and_recover(self):
        rows = [receipt(), receipt(1, "live", 1)]
        with TemporaryDirectory() as directory:
            timelines = Timelines(BINARY, Path(directory))
            head, state = timelines.sync("demo", rows[:1], ORDER)
            self.assertEqual(head["Events"], 8)
            with timelines.stream("demo", head, ORDER) as extend:
                result, mem = extend(rows[1], state)
                self.assertEqual(state.pulls.sum(), 1)
                with self.assertRaisesRegex(ValueError, "route"):
                    extend(receipt(2, "live", 1), mem)
                with self.assertRaisesRegex(ValueError, "wrong listener"):
                    extend(rows[1] | {"seat": "other"}, mem)
            self.assertEqual(
                timelines.verified_export("demo"), b"".join(project_many(rows))
            )
            self.assertEqual(result["Events"], 16)
            self.assertEqual(mem.pulls.sum(), 2)
            same, replayed = timelines.sync("demo", rows, ORDER)
            self.assertEqual(result, same)
            self.assertTrue((replayed.rewards == mem.rewards).all())
            self.assertEqual(
                timelines.run("demo", "export"), b"".join(project_many(rows))
            )
            Path(directory, "demo.ftm").rename(Path(directory, "prior.ftm"))
            recovered, _ = timelines.sync("demo", rows, ORDER)
            self.assertEqual(recovered["Events"], 16)
            self.assertEqual(
                timelines.run("demo", "export"), b"".join(project_many(rows))
            )
