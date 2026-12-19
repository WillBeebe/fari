"""End-to-end faric CLI, 4-target contract parity, Python, and JS conformance tests."""

from __future__ import annotations

import ast
import asyncio
import hashlib
import importlib.util
import os
import py_compile
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import ModuleType

REPO_ROOT = Path(__file__).resolve().parents[1]
WIRE_DIR = REPO_ROOT / "wire"
SELECTION_FARI = WIRE_DIR / "fari4" / "surface" / "testdata" / "selection.fari"
TASK_STEPS_FARI = WIRE_DIR / "fari4" / "surface" / "testdata" / "task_steps.fari"
STREAM_POLICY_FARI = WIRE_DIR / "grammar" / "stream_policy.fari"
TASK_TIER_FARI = REPO_ROOT / "examples" / "fari2" / "task_tier.fari"


def _load_module(name: str, path: Path) -> ModuleType:
    py_compile.compile(str(path), doraise=True)
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise AssertionError(f"failed to load module spec for {path}")
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def _parse_stub(path: Path) -> None:
    ast.parse(path.read_text("utf-8"), filename=str(path))


def _extract_regex(pattern: str, text: str, label: str) -> str:
    m = re.search(pattern, text)
    if m is None:
        raise AssertionError(f"missing {label} matching {pattern!r}")
    return m.group(1)


class FaricEndToEndConformanceTest(unittest.TestCase):
    _tmp: tempfile.TemporaryDirectory[str]
    _faric: Path
    _out_root: Path
    _mod_seq: int = 0

    @classmethod
    def setUpClass(cls) -> None:
        cls._tmp = tempfile.TemporaryDirectory(prefix="fari_p2d_e2e_")
        root = Path(cls._tmp.name)
        cls._faric = root / "faric"
        cls._out_root = root / "out"
        cls._out_root.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ)
        env["GOPROXY"] = "off"
        proc = subprocess.run(
            ["go", "build", "-mod=readonly", "-trimpath", "-o", str(cls._faric), "./cmd/faric"],
            cwd=WIRE_DIR,
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode != 0:
            raise AssertionError(f"failed to build faric:\n{proc.stdout}\n{proc.stderr}")

    @classmethod
    def tearDownClass(cls) -> None:
        cls._tmp.cleanup()

    def _run_faric(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(self._faric), *args],
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            check=False,
        )

    def _next_mod_name(self, prefix: str) -> str:
        type(self)._mod_seq += 1
        return f"_fari_p2d_{prefix}_{type(self)._mod_seq}"

    def test_cli_usage_help_and_py_alias(self) -> None:
        bare = self._run_faric()
        self.assertNotEqual(bare.returncode, 0)
        self.assertIn("faric js", bare.stderr)
        self.assertIn("faric python|py", bare.stderr)

        for cmd in ("js", "python", "py"):
            hlp = self._run_faric(cmd, "-h")
            self.assertEqual(hlp.returncode, 0, f"{cmd} -h failed: {hlp.stderr}")

        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="alias_"))
        py_out = work / "sel_python.py"
        py_alias_out = work / "sel_py.py"
        res1 = self._run_faric("python", "-stubs", "-o", str(py_out), str(SELECTION_FARI))
        self.assertEqual(res1.returncode, 0, res1.stderr)
        res2 = self._run_faric("py", "-stubs", "-o", str(py_alias_out), str(SELECTION_FARI))
        self.assertEqual(res2.returncode, 0, res2.stderr)
        self.assertEqual(py_out.read_bytes(), py_alias_out.read_bytes())
        self.assertEqual(
            (work / "sel_python.pyi").read_bytes(),
            (work / "sel_py.pyi").read_bytes(),
        )

    def test_four_way_contract_sha256_parity_on_surfaces(self) -> None:
        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="parity_"))
        for stem, fari_path in (("selection", SELECTION_FARI), ("task_steps", TASK_STEPS_FARI)):
            with self.subTest(surface=stem):
                src_sha = hashlib.sha256(fari_path.read_bytes()).hexdigest()
                go_out = work / f"{stem}_html.go"
                sw_out = work / f"{stem}.swift"
                js_out = work / f"{stem}.mjs"
                dts_out = work / f"{stem}.d.ts"
                py_out = work / f"{stem}.py"
                pyi_out = work / f"{stem}.pyi"

                for argv in (
                    ("go", "-html", "-package", f"{stem}pkg", "-o", str(go_out), str(fari_path)),
                    ("swift", "-namespace", f"{stem.title()}NS", "-o", str(sw_out), str(fari_path)),
                    ("js", "-format", "esm", "-dts", "-o", str(js_out), str(fari_path)),
                    ("python", "-stubs", "-o", str(py_out), str(fari_path)),
                ):
                    proc = self._run_faric(*argv)
                    self.assertEqual(proc.returncode, 0, f"{argv} failed:\n{proc.stderr}")

                go_txt = go_out.read_text("utf-8")
                sw_txt = sw_out.read_text("utf-8")
                js_txt = js_out.read_text("utf-8")
                dts_txt = dts_out.read_text("utf-8")
                pyi_txt = pyi_out.read_text("utf-8")

                py_mod = _load_module(self._next_mod_name(stem), py_out)
                _parse_stub(pyi_out)

                go_src = _extract_regex(r'const SourceSHA256 = "([0-9a-f]{64})"', go_txt, "Go SourceSHA256")
                sw_src = _extract_regex(r'sourceSHA256: Swift\.String = "([0-9a-f]{64})"', sw_txt, "Swift sourceSHA256")
                js_src = _extract_regex(r'export const SOURCE_SHA256 = "([0-9a-f]{64})"', js_txt, "JS SOURCE_SHA256")
                self.assertEqual(src_sha, go_src)
                self.assertEqual(src_sha, sw_src)
                self.assertEqual(src_sha, js_src)
                self.assertEqual(src_sha, py_mod.SOURCE_SHA256)

                go_contract = _extract_regex(r'const FariContractSHA256 = "([0-9a-f]{64})"', go_txt, "Go FariContractSHA256")
                sw_contract = _extract_regex(r'fariContractSHA256: Swift\.String = "([0-9a-f]{64})"', sw_txt, "Swift fariContractSHA256")
                js_contract = _extract_regex(r'export const FARI_CONTRACT_SHA256 = "([0-9a-f]{64})"', js_txt, "JS FARI_CONTRACT_SHA256")
                dts_contract = _extract_regex(r'export declare const FARI_CONTRACT_SHA256: "([0-9a-f]{64})"', dts_txt, "d.ts FARI_CONTRACT_SHA256")
                py_contract = py_mod.FARI_CONTRACT_SHA256
                self.assertIn("FARI_CONTRACT_SHA256: Final[str]", pyi_txt)

                self.assertEqual(go_contract, sw_contract)
                self.assertEqual(go_contract, js_contract)
                self.assertEqual(go_contract, dts_contract)
                self.assertEqual(go_contract, py_contract)

    def test_selection_python_execution_and_negative_boundaries(self) -> None:
        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="sel_"))
        out_py = work / "selection.py"
        res = self._run_faric("python", "-stubs", "-async", "-o", str(out_py), str(SELECTION_FARI))
        self.assertEqual(res.returncode, 0, res.stderr)
        _parse_stub(work / "selection.pyi")
        sel = _load_module(self._next_mod_name("sel"), out_py)

        task = sel.Task(id="task-1", generation="gen-1", label="Run tests")
        decoded_task = sel.decode_model(sel.encode_model(task))
        self.assertEqual(decoded_task, task)

        frame = sel.render(task)
        self.assertEqual(len(frame.nodes), 1)
        self.assertEqual(frame.nodes[0].kind, sel.NodeKind.BUTTON)
        self.assertEqual(frame.nodes[0].binding_slot, 0)
        self.assertIsNone(frame.binding(True))  # bool-as-int rejected
        self.assertIsNotNone(frame.binding(0))

        store = sel.MachineStore()
        self.assertIsInstance(store.state, sel.Selection_Empty)
        st1 = store.dispatch(0, frame)
        self.assertEqual(st1, sel.Selection_Selected(id="task-1"))
        st2 = store.dispatch(0, frame)
        self.assertIsInstance(st2, sel.Selection_Empty)
        st3 = store.send(sel.Intent_ToggleTask(id="task-2", generation="gen-9"))
        self.assertEqual(st3, sel.Selection_Selected(id="task-2"))
        st4 = store.send(sel.Intent_ClearSelection())
        self.assertIsInstance(st4, sel.Selection_Empty)

        async def _check_async() -> None:
            astore = sel.AsyncMachineStore()
            ast1 = await astore.dispatch(0, frame)
            self.assertEqual(ast1, sel.Selection_Selected(id="task-1"))
            ast2 = await astore.send(sel.decode_intent(sel.encode_intent(sel.Intent_ClearSelection())))
            self.assertIsInstance(ast2, sel.Selection_Empty)
            self.assertEqual(sel.decode_state(sel.encode_state(ast1)), ast1)

        asyncio.run(_check_async())

        # Negative boundaries: duplicate JSON keys, unknown tags, unknown fields, non-finite, control chars, validation.
        with self.assertRaises(sel.FariBoundaryError):
            sel.decode_model('{"id":"a","id":"b","generation":"g","label":"x"}')
        with self.assertRaises(sel.FariBoundaryError):
            sel.decode_state('{"tag":"BogusState"}')
        with self.assertRaises(sel.FariBoundaryError):
            sel.decode_intent('{"tag":"BogusIntent"}')
        with self.assertRaises(sel.FariBoundaryError):
            sel.decode_model('{"id":"a","generation":"g","label":"x","extra":1}')
        with self.assertRaises(sel.FariBoundaryError):
            sel.decode_model('{"id":"a","generation":"g","label":"bad\\rline"}')
        with self.assertRaises(sel.FariBoundaryError):
            sel.parse_strict_json('{"n": NaN}')
        with self.assertRaises(sel.FariValidationError):
            sel.Task(id="", generation="g", label="x")
        with self.assertRaises(sel.FariValidationError):
            sel.render("not-a-task")  # type: ignore[arg-type]

    def test_task_steps_python_execution_and_negative_boundaries(self) -> None:
        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="steps_"))
        out_py = work / "task_steps.py"
        res = self._run_faric("python", "-stubs", "-optimize-table", "-o", str(out_py), str(TASK_STEPS_FARI))
        self.assertEqual(res.returncode, 0, res.stderr)
        _parse_stub(work / "task_steps.pyi")
        ts = _load_module(self._next_mod_name("steps"), out_py)

        model = ts.Steps(
            percent=65,
            style=ts.Style.Studio,
            segments=(
                ts.Segment(
                    key="seg-1",
                    bucket=ts.Bucket.Done,
                    label="Compile Go",
                    selected=True,
                    target=ts.Target_Task(id="t1", generation="g1"),
                ),
                ts.Segment(
                    key="seg-2",
                    bucket=ts.Bucket.Pending,
                    label="Await Witness",
                    selected=False,
                    target=ts.Target_Passive(),
                ),
            ),
        )
        self.assertEqual(ts.decode_model(ts.encode_model(model)), model)
        frame = ts.render(model)
        self.assertEqual(len(frame.nodes), 2)
        self.assertEqual(frame.nodes[0].kind, ts.NodeKind.PROGRESS)
        self.assertEqual(frame.nodes[0].value, 65)
        self.assertEqual(frame.nodes[0].max, 100)
        group = frame.nodes[1]
        self.assertEqual(group.kind, ts.NodeKind.GROUP)
        self.assertEqual(group.classes, ("board-step-bar", "style-studio"))
        self.assertEqual(group.children[0].kind, ts.NodeKind.BUTTON)
        self.assertEqual(group.children[0].binding_slot, 0)
        self.assertIn("is-selected", group.children[0].classes)
        self.assertEqual(group.children[1].kind, ts.NodeKind.IMAGE)
        self.assertIsNone(group.children[1].binding_slot)

        empty_frame = ts.render(ts.Steps(percent=0, style=ts.Style.Pulse, segments=()))
        self.assertEqual(empty_frame.nodes, ())

        # Negative boundaries: bool-as-int, duplicate keys, unknown tags, range error, duplicate segment keys.
        with self.assertRaises(ts.FariValidationError):
            ts.Steps(percent=True, style=ts.Style.Studio, segments=())  # type: ignore[arg-type]
        with self.assertRaises(ts.FariBoundaryError):
            ts.decode_model('{"percent": true, "style": "Studio", "segments": []}')
        with self.assertRaises(ts.FariBoundaryError):
            ts.decode_model('{"percent": 1, "percent": 2, "style": "Studio", "segments": []}')
        with self.assertRaises(ts.FariBoundaryError):
            ts.decode_model('{"percent": 10, "style": "NoSuchStyle", "segments": []}')
        with self.assertRaises(ts.FariBoundaryError):
            ts.decode_model(
                '{"percent": 10, "style": "Studio", "segments": '
                '[{"key":"k","bucket":"BadBucket","label":"x","selected":false,"target":{"tag":"Passive"}}]}'
            )
        with self.assertRaises(ts.FariBoundaryError):
            ts.decode_model(
                '{"percent": 10, "style": "Studio", "segments": '
                '[{"key":"k","bucket":"Done","label":"x","selected":false,"target":{"tag":"BadTarget"}}]}'
            )
        with self.assertRaises(ts.FariValidationError):
            ts.Steps(percent=101, style=ts.Style.Studio, segments=())
        with self.assertRaises(ts.FariRuntimeError):
            dup_seg = ts.Segment(
                key="dup",
                bucket=ts.Bucket.Done,
                label="One",
                selected=False,
                target=ts.Target_Passive(),
            )
            ts.render(ts.Steps(percent=10, style=ts.Style.Studio, segments=(dup_seg, dup_seg)))

    def test_stream_policy_python_lut_and_unopt_parity_and_boundaries(self) -> None:
        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="policy_"))
        opt_py = work / "policy_opt.py"
        unopt_py = work / "policy_unopt.py"

        r1 = self._run_faric("python", "-stubs", "-optimize-table", "-o", str(opt_py), str(STREAM_POLICY_FARI))
        self.assertEqual(r1.returncode, 0, r1.stderr)
        r2 = self._run_faric("python", "-stubs", "-o", str(unopt_py), str(STREAM_POLICY_FARI))
        self.assertEqual(r2.returncode, 0, r2.stderr)
        _parse_stub(work / "policy_opt.pyi")
        _parse_stub(work / "policy_unopt.pyi")

        p_opt = _load_module(self._next_mod_name("policy_opt"), opt_py)
        p_unopt = _load_module(self._next_mod_name("policy_unopt"), unopt_py)
        self.assertIn("_F4_LUT_", opt_py.read_text("utf-8"))
        self.assertEqual(p_opt.FARI_CONTRACT_SHA256, p_unopt.FARI_CONTRACT_SHA256)

        for p in (p_opt, p_unopt):
            self.assertTrue(p.is_valid_sender(p.Sender.SenderA))
            self.assertFalse(p.is_valid_sender(p.Sender.SenderInvalid))
            self.assertTrue(p.is_multipart_kind(p.FrameKind.Part))
            self.assertFalse(p.is_multipart_kind(p.FrameKind.Say))
            self.assertTrue(p.is_uncitable_ref_kind(p.FrameKind.Cancel))

            ok_say = p.CheckInput(
                sender=p.Sender.SenderA,
                kind=p.FrameKind.Say,
                tokens_nonneg=True,
                tokens=4,
                frame_limit=4096,
                within_stream_limit=True,
                ref_status=p.RefStatus.RefNone,
                ref_kind=p.FrameKind.Say,
                ref_from_self=False,
                ref_answered=False,
                pending_open=False,
                matches_tail=False,
            )
            self.assertEqual(p.check_frame(ok_say), p.CheckOutcome.Allow)

            empty_say = p.CheckInput.from_json_obj({**ok_say.to_json_obj(), "tokens": 0})
            self.assertEqual(p.check_frame(empty_say), p.CheckOutcome.RejectEmptyUtterance)

            self_which = p.CheckInput.from_json_obj(
                {
                    **ok_say.to_json_obj(),
                    "kind": "Which",
                    "ref_status": "RefFound",
                    "ref_kind": "Say",
                    "ref_from_self": True,
                }
            )
            self.assertEqual(p.check_frame(self_which), p.CheckOutcome.RejectWhichMustCitePeerUtterance)

            ok_clarify = p.CheckInput.from_json_obj(
                {
                    **ok_say.to_json_obj(),
                    "kind": "Clarify",
                    "ref_status": "RefFound",
                    "ref_kind": "Which",
                    "ref_from_self": False,
                    "ref_answered": False,
                }
            )
            self.assertEqual(p.check_frame(ok_clarify), p.CheckOutcome.Allow)
            self.assertEqual(p.advance_effect(p.FrameKind.Clarify), p.TransitionEffect.MarkRefAnswered)
            self.assertEqual(p.check_finish(True), p.FinishOutcome.FinishUnfinishedStream)
            self.assertEqual(p.check_join_preconditions(False, False, True), p.JoinPrecheck.JoinAllow)
            self.assertEqual(p.join_entry_policy(True, False, False, False), p.JoinEntryAction.JoinConflict)
            self.assertEqual(p.join_entry_policy(True, True, False, True), p.JoinEntryAction.JoinMarkAnswered)

            # Negative boundary tests: bool-as-int, int-as-bool, duplicate keys, unknown tags.
            with self.assertRaises(p.FariValidationError):
                p.CheckInput(
                    sender=p.Sender.SenderA,
                    kind=p.FrameKind.Say,
                    tokens_nonneg=True,
                    tokens=True,  # type: ignore[arg-type]
                    frame_limit=4096,
                    within_stream_limit=True,
                    ref_status=p.RefStatus.RefNone,
                    ref_kind=p.FrameKind.Say,
                    ref_from_self=False,
                    ref_answered=False,
                    pending_open=False,
                    matches_tail=False,
                )
            with self.assertRaises(p.FariValidationError):
                p.check_finish(1)  # type: ignore[arg-type]
            with self.assertRaises(p.FariBoundaryError):
                p.CheckInput.from_json('{"sender":"SenderA","sender":"SenderB"}')
            with self.assertRaises(p.FariBoundaryError):
                p.CheckInput.from_json_obj({**ok_say.to_json_obj(), "tokens": True})
            with self.assertRaises(p.FariBoundaryError):
                p.Sender.from_json_obj("BogusSender")
            with self.assertRaises(p.FariBoundaryError):
                p.FrameKind.from_json_obj("BogusKind")
            with self.assertRaises(p.FariBoundaryError):
                p.RefStatus.from_json_obj("BogusStatus")

    def test_fari2_task_tier_end_to_end(self) -> None:
        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="fari2_"))
        tier_py = work / "task_tier.py"
        res = self._run_faric("python", "-stubs", "-o", str(tier_py), str(TASK_TIER_FARI))
        self.assertEqual(res.returncode, 0, res.stderr)
        _parse_stub(work / "task_tier.pyi")
        mod = _load_module(self._next_mod_name("tier"), tier_py)

        self.assertEqual(mod.run().tier, "standard")
        self.assertEqual(mod.run(mod.RunInput(name="auth", purpose="fix bug", paths=1)).tier, "critical")
        self.assertEqual(
            mod.run(mod.RunInput(name="worker", purpose="avoid race condition", paths=1)).tier,
            "critical",
        )
        self.assertEqual(mod.run(mod.RunInput(name="refactor", purpose="cleanup", paths=10)).tier, "complex")
        self.assertEqual(
            mod.run(mod.RunInput(name="scout", purpose="read files", paths=2, read_only=(1,))).tier,
            "trivial",
        )
        with self.assertRaises(mod.FariRuntimeError):
            mod.run(mod.RunInput(name="", purpose=""))

    def test_js_esm_execution_under_gjs(self) -> None:
        gjs = shutil.which("gjs")
        if gjs is None:
            self.skipTest("gjs not available on PATH")

        work = Path(tempfile.mkdtemp(dir=self._out_root, prefix="gjs_"))
        sel_mjs = work / "sel.mjs"
        steps_mjs = work / "steps.mjs"
        policy_mjs = work / "policy.mjs"
        for src, out in (
            (SELECTION_FARI, sel_mjs),
            (TASK_STEPS_FARI, steps_mjs),
            (STREAM_POLICY_FARI, policy_mjs),
        ):
            proc = self._run_faric("js", "-format", "esm", "-table", "-dts", "-o", str(out), str(src))
            self.assertEqual(proc.returncode, 0, proc.stderr)

        harness = work / "check.mjs"
        harness.write_text(
            """
import * as sel from './sel.mjs';
import * as steps from './steps.mjs';
import * as policy from './policy.mjs';

const frame = sel.render({ id: 't1', generation: 'g1', label: 'Run' });
if (frame.bindings.length !== 1) throw new Error('expected 1 sel binding');
const store = new sel.MachineStore();
store.dispatch(frame.bindings[0].intent);
if (store.getSnapshot().tag !== 'Selected') throw new Error('expected Selected');

let dupRejected = false;
try {
  sel.decodeModel('{"id":"a","id":"b","generation":"g","label":"x"}');
} catch (e) {
  dupRejected = true;
}
if (!dupRejected) throw new Error('expected duplicate JSON key rejection');

const sframe = steps.render({
  percent: 50,
  style: 'Studio',
  segments: [{ key: 's1', bucket: 'Done', label: 'Step', selected: false, target: { tag: 'Task', id: 's1', generation: '1' } }],
});
if (sframe.bindings.length !== 1) throw new Error('expected 1 steps binding');

const ci = {
  sender: policy.SenderA,
  kind: policy.Say,
  tokens_nonneg: true,
  tokens: 8n,
  frame_limit: 4096n,
  within_stream_limit: true,
  ref_status: policy.RefNone,
  ref_kind: policy.Say,
  ref_from_self: false,
  ref_answered: false,
  pending_open: false,
  matches_tail: false,
};
if (policy.checkFrame(ci).tag !== 'Allow') throw new Error('expected Allow');
const round = policy.decodePacked1CheckInput(policy.encodePacked1CheckInput(ci));
if (round.tokens !== 8n || round.sender.tag !== 'SenderA') throw new Error('packed1 mismatch');
print('GJS_ALL_OK');
""".lstrip(),
            encoding="utf-8",
        )
        run = subprocess.run([gjs, "-m", str(harness)], capture_output=True, text=True, check=False)
        self.assertEqual(run.returncode, 0, f"{run.stdout}\n{run.stderr}")
        self.assertIn("GJS_ALL_OK", run.stdout)


if __name__ == "__main__":
    unittest.main()
