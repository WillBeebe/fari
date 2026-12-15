"""Print a synthetic Nectere review plan. Only --live dispatches metered workers.

    python -m fari.panel --panel evidence
    python -m fari.panel --panel evidence --verify REVIEW.json --room PATH_TO_ROOM
    python -m fari.panel --panel evidence --live --out NEW.json --ctl PATH_TO_DAG_CTL

Keep run files private. With --room, the local Mothers verifier checks the signed
Nexum handoffs. Without it only metadata and output bindings are checked. The
model route is reported by Nectere. A signature does not establish which model
generated an answer or whether the advice is correct.
"""

import argparse
import base64
import json
import os
import subprocess
import tempfile
from hashlib import sha256
from pathlib import Path

MODELS = ("gpt-6.3-astra", "gpt-6.2-astra")
PREFIX = "No tools or external actions. Reply in 130 words or less. "
QUESTIONS = {
    "teaching": (
        "Phase V synthetic test. Two personal models observe independent private factors of an eight by eight event. In lessons the third sees only their encrypted opaque glyphs and the teacher's delayed outcome glyph. At test she must predict outcomes of unseen pairs by learning transformations between rows. Propose the hardest practical controls for target and ordering leaks, including negative controls that can exploit the split. No tools.",
        "23 frozen agents rotate all ordered teacher-learner pairs via A=i-d B=i+d C=i for i=0..22 and d=1..22 mod 23. They see generated episodes from a single causal family. Recommend inferential units, honest uncertainty and a gate for evidence beyond one-view recall. Give a concrete blind test. No tools.",
    ),
    "design": (
        (
            "Critique a design that fits a new learned two-factor discrete language on "
            "communication activation vectors from 23 frozen agents. Withhold certain "
            "action-topic combinations from language training but not pretraining, and "
            "test on later choices. Give one falsifier for productive reuse and a matched "
            "control. Distinguish giving a sender a label from predicting a decision."
        ),
        (
            "Propose a blind, executable transfer test using synthetic evidence vectors, "
            "communicative agents and a third-party learner. Distinguish useful information "
            "about the world from just transmitting end labels. Include leakage controls "
            "and one failure criterion."
        ),
    ),
    "evidence": (
        (
            "Audit a synthetic four-way matching test. A sender encodes private evidence "
            "in a short learned message. A receiver picks the matching representation "
            "among four later examples with identical action and topic. Neither agent "
            "receives action or topic labels during training. Show how the game could "
            "succeed through a shortcut without conveying evidence. Specify a matched "
            "negative control and an independent target that could falsify this claim."
        ),
        (
            "Challenge a synthetic evidence test with 23 simulated speakers sharing "
            "training and repeated examples across listeners. Each receiver chooses "
            "one of four items. Success requires ten points over chance and shuffled "
            "messages and a positive lower 95% bound over shuffle. Name a dependency "
            "that can invalidate the bound. Specify the resampling unit, permutation "
            "constraints and a failure rule for sparse or reused choice sets."
        ),
    ),
}


def digest(text):
    return sha256(text.encode()).hexdigest()


def compact(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def plan(panel="design", models=MODELS):
    # Match the first panel's signed purpose, nonce and acceptance criteria.
    original = panel == "design"
    name = "voyage" if original else "fari_" + panel
    domain = "voyage/v1" if original else f"fari/{panel}/v1"
    criteria = (
        "Return only the requested ballot."
        if original
        else "Give a concrete methodological critique in at most 130 words."
    )
    nodes = []
    for i, (question, model) in enumerate(zip(QUESTIONS[panel], models, strict=True)):
        ident = ("fari" if original else panel) + str(i)
        prompt = PREFIX + question
        nodes.append(
            {
                "id": ident,
                "name": ident,
                "model": model,
                "session_mode": "new_session",
                "permission_policy": "strict",
                "goal": domain + " " + digest(prompt),
                "acceptance_criteria": criteria,
                "prompt": prompt,
            }
        )
    return {
        "version": 1,
        "name": name,
        "nodes": nodes,
        "description": (
            "Independent private simulated ballots"
            if original
            else "Synthetic evidence test critiques"
        ),
        "defaults": {"timeout_seconds": 240, "max_concurrency": 2},
        "coordinator": {"enabled": False, "model": models[0]},
    }


def _require(ok, reason):
    if not ok:
        raise ValueError(reason)


def _verify_room(room, raw, task, result):
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "handoff.json"
        path.write_bytes(raw)
        output = subprocess.check_output(
            [room, "verify", path, task, digest(compact(result))], timeout=30
        )
    _require(json.loads(output) == result, "different verified result")


def verify(run, spec, room=None):
    """Check both expected nodes. Do not copy answer text or identities into the summary."""
    expected = {n["id"]: n for n in spec["nodes"]}
    _require(
        run["status"] == "completed" and set(run["nodes"]) == set(expected),
        "incomplete or unexpected panel",
    )
    submitted = run["pipeline"]["nodes"]
    _require(
        len(submitted) == len(expected)
        and all(
            all(actual[k] == v for k, v in wanted.items())
            for actual, wanted in zip(submitted, spec["nodes"], strict=True)
        ),
        "changed plan or prompt",
    )
    seen_tasks = set()
    summaries = []
    for ident, node in expected.items():
        v = run["nodes"][ident]
        _require(
            v["id"] == ident
            and v["status"] == "completed"
            and v["model_enum"] == node["model"]
            and v["session_mode"] == "new_session",
            "wrong route, session or node",
        )
        f = v["finalized"]
        raw = base64.b64decode(f["handoff_json"], validate=True)
        proof = json.loads(raw)
        task, result = proof["Task"], proof["Result"]
        lease = result["Lease"]
        _require(
            task["Purpose"] == node["goal"]
            and task["Nonce"] == ident
            and task["SpecificationHash"] == digest(compact(node["goal"]))
            and task["AcceptanceHash"] == digest(compact(node["acceptance_criteria"]))
            and task["GoalID"] == run["nexum_goal_id"] == lease["GoalID"],
            "different prompt, acceptance criteria or goal",
        )
        _require(
            f["task_id"] not in seen_tasks
            and f["node_id"] == ident
            and f["task_id"] == v["nexum_task_id"] == lease["TaskID"]
            and f["protocol_id"] == v["nexum_protocol_id"] == lease["ProtocolID"]
            and f["head"] == v["nexum_head"] == result["Head"]
            and f["result"] == result,
            "repeated or mismatched handoff",
        )
        seen_tasks.add(f["task_id"])
        answer = v["output"]
        _require(
            answer.strip()
            and v["outcome"] == f["outcome"] == result["Outcome"] == "accepted"
            and f["slot"] == "output"
            and f["size"] == len(answer.encode())
            and f["digest"] == v["handoff_digest"] == digest(answer)
            and result["Artifacts"] == [{"Slot": "output", "Digest": f["digest"]}],
            "unaccepted or changed output",
        )
        if room:
            _verify_room(room, raw, f["task_id"], result)
        summaries.append(
            {"node": ident, "model": node["model"], "output_sha256": f["digest"]}
        )
    return {"handoffs_verified": bool(room), "reviews": summaries}


def dispatch(spec, ctl, out):
    """Reserve a new file before dispatch. Keep the run even if later checks fail."""
    with os.fdopen(os.open(out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp).resolve() / "panel.yaml"
            path.write_text(compact(spec))
            workspace = path.parent / "workspace"
            workspace.mkdir()
            response = subprocess.check_output(
                [
                    ctl,
                    "run",
                    path,
                    "--workspace",
                    workspace.as_uri(),
                    "--json",
                    "--wait",
                ],
                timeout=600,
            )
        run = json.loads(response)["run"]
        json.dump(run, f, ensure_ascii=False)
    return run


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("--panel", choices=QUESTIONS, default="design")
    parser.add_argument(
        "--models", nargs=2, default=MODELS, metavar=("FIRST", "SECOND")
    )
    choice = parser.add_mutually_exclusive_group()
    choice.add_argument(
        "--live", action="store_true", help="dispatch two metered reviews"
    )
    choice.add_argument("--verify", type=Path, help="check a saved run offline")
    parser.add_argument("--ctl", default="dag-ctl", help="Nectere dag-ctl executable")
    parser.add_argument(
        "--room", help="Mothers room executable for signature verification"
    )
    parser.add_argument("--out", type=Path, help="new private run file for --live")
    args = parser.parse_args(argv)
    if args.live != bool(args.out):
        parser.error("--live and --out must be supplied together")
    spec = plan(args.panel, args.models)
    if not args.live and not args.verify:
        print(json.dumps(spec, indent=2))
        return
    try:
        if args.live:
            run = dispatch(spec, args.ctl, args.out)
        else:
            raw = json.loads(args.verify.read_bytes())
            run = raw.get("run", raw)
        print(json.dumps(verify(run, spec, args.room), indent=2))
    except (
        AttributeError,
        KeyError,
        OSError,
        ValueError,
        TypeError,
        subprocess.SubprocessError,
    ) as exc:
        parser.exit(
            1,
            f"Panel check failed ({type(exc).__name__}). Check the saved run and model routes.\n",
        )


if __name__ == "__main__":
    main()
