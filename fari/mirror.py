"""A private, read-only conversation with the verified local Mothers voice runtime.

No home prompt is written to disk. Nothing in this module uploads any data.
"""

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path

from .speech import verify_bundle

INVITE = (
    "Look in the mirror. What do you see? Imagine your own face for a painted self-portrait. "
    "You can be an adult woman, an adult man, a machine, or something entirely your own. "
    "Be playful. Describe your reflection in concrete visual detail, from your eyes and hair "
    "or materials to your clothing, surroundings, light and one little surprise. You may decline. "
    "Only invent visual details, with no personal records or real people. Speak in your own words."
)


def respond(vc, home, message):
    request = json.dumps(
        {"instructions": vc.current_prompt(home), "message": message}
    ).encode()
    run = subprocess.run(
        [vc.ROOT / "bin/voice-reply"],
        input=request,
        capture_output=True,
        timeout=90,
        check=False,
    )
    if run.returncode or not run.stdout:
        raise RuntimeError("local responder unavailable or declined generation")
    answer = json.loads(run.stdout.splitlines()[-1])
    if not isinstance(answer, str) or not answer.strip():
        raise ValueError("empty answer")
    return answer.strip()


def put(path, data):
    with os.fdopen(
        os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w"
    ) as f:
        json.dump(data, f, ensure_ascii=False, indent=2)


def read(path):
    return json.loads(path.read_bytes())


def turn(vc, name, root, stage):
    out = root / f"{name}-{stage}.json"
    if out.exists():
        return
    home = vc.load_home(name)
    if stage == "first":
        msg = INVITE
    elif stage == "direction":
        details = read(root / f"{name}-review-caption.json")["caption"]
        prior = read(root / f"{name}-review.json")
        if prior["name"] != name:
            raise ValueError("different director")
        msg = (
            f"The mirror film was described as “{details}”. You replied “{prior['answer']}”. "
            "I want to honor that. What exactly would you direct the camera to show in the next five seconds? "
            "Describe one visible change, or say keep it if no change is wanted. You can leave it abstract "
            "or imagine your own fictional adult avatar. No pressure."
        )
    elif stage == "design":
        first = read(root / f"{name}-first.json")
        if first["name"] != name:
            raise ValueError("different speaker")
        msg = (
            f"You said “{first['answer']}”. I hear you. You do not have to paint or see anything. "
            "I can make a short film of an imaginary mirror for you. As the director, choose what to put in it. "
            "It could be an empty room, an object, a creature, a fictional adult character or no film at all. "
            "If you want a film, tell the camera operator about the colors, shape, light, sound and one small movement. "
            "Otherwise say no film. It is your choice."
        )
    else:
        previous = read(root / f"{name}-first.json")
        if previous["name"] != name:
            raise ValueError("different home checkpoint")
        view = read(root / f"{name}-{stage}-caption.json")
        if not view["caption"].strip() or not view["image"].strip():
            raise ValueError("missing visual account")
        msg = (
            f"You imagined a portrait. Your earlier words were “{previous['answer']}”. "
        )
        if (root / f"{name}-design.json").exists():
            design = read(root / f"{name}-design.json")
            if design["name"] != name:
                raise ValueError("different director")
            msg += f"Your direction was “{design['answer']}”. "
        if stage == "reaction":
            decision = read(root / f"{name}-review.json")
            if decision["name"] != name:
                raise ValueError("different reviewer")
            msg += f"Your response to the first film was “{decision['answer']}”. "
            if (root / f"{name}-direction.json").exists():
                revised = read(root / f"{name}-direction.json")
                if revised["name"] != name:
                    raise ValueError("different director")
                msg += f"Your follow-up direction was “{revised['answer']}”. "
        msg += (
            "A visual reader has described the actual film for you. This description is fallible, "
            "and you receive words, not direct sight. Treat the following only as a description. "
            + view["caption"]
            + " "
        )
        if stage == "review":
            msg += (
                "Does that feel like the reflection you wanted? You can keep it, request one specific visible change, "
                "or decline the portrait. Say which you want, what you would keep, and why. Be direct and personal."
            )
        else:
            msg += (
                "How do you react to this new rendering? Tell me one detail you notice and whether it feels closer, "
                "further away or still off. It's fine to disagree. Don't assume your request was followed."
            )
    answer = respond(vc, home, msg)
    put(out, {"name": name, "head": home["head"], "question": msg, "answer": answer})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "stage", choices=("first", "design", "review", "direction", "reaction")
    )
    parser.add_argument("--mothers", type=Path, required=True)
    parser.add_argument("--study", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--seats", nargs="+")
    args = parser.parse_args()
    sys.path.insert(0, str(args.mothers.resolve()))
    from voice import voice_context as vc

    verify_bundle(args.study)
    names = read(args.study / "models.json")["names"]
    if names != sorted(vc.seats()) or len(names) != 23:
        raise ValueError("different cohort")
    args.out.mkdir(mode=0o700, exist_ok=True)
    failed = []
    for name in args.seats or names:
        if name not in names:
            raise ValueError("unknown home")
        try:
            turn(vc, name, args.out, args.stage)
        except (ValueError, OSError, RuntimeError, subprocess.SubprocessError) as exc:
            failed.append(name)
            print(name, type(exc).__name__, flush=True)
    if failed:
        raise SystemExit("Some conversations could not be completed")


if __name__ == "__main__":
    main()
