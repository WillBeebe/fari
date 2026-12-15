"""Read a fixed prefix of the private cooperation study without opening a home."""

import json
import os
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
MOTHERS = (
    Path(os.environ.get("MOTHERS", HERE.parents[1] / "mothers")).expanduser().resolve()
)
SERIES = (
    Path(
        os.environ.get(
            "FARI_SERIES",
            Path.home() / ".local/share/mothers-cooperation/returning-100",
        )
    )
    .expanduser()
    .resolve()
)
COUNT, TRAIN = 24, 18


def directory():
    os.umask(0o077)
    base = Path(os.environ["STUDY"]).resolve(strict=True)
    if (
        not base.is_dir()
        or base.stat().st_uid != os.getuid()
        or base.stat().st_mode & 0o077
        or base.is_relative_to(SERIES)
        or base.is_relative_to(HERE.parent)
        or any((p / ".git").exists() for p in (base, *base.parents))
    ):
        raise ValueError("use a private study folder outside Git")
    return base


def verify(cut, count):
    sys.path.insert(0, str(MOTHERS / "scripts"))
    import cooperate as op
    import partner_audit as audit
    from returning_stats import summarize

    previous, heads = None, None
    blocks, rows, rounds = [], [], []
    for i in range(1, count + 1):
        folder = SERIES / f"{i:03}"
        marker = op.read(folder.with_suffix(".done"))
        rid = marker["pin"]
        plan = op.checked(folder, rid)
        block = op.read(folder / "verified.json")
        names = sorted(op.seats())
        op.check(
            marker["round"] == i
            and marker["previous"] == (previous or rid)
            and marker["digest"] == op.digest(op.compact(block))
            and block["names"] == names
            and block["rounds"] == [rid]
            and all(e["Round"] == rid for e in block["events"])
            and (not heads or plan["heads"] == heads),
            "broken series",
        )
        blocks.append((folder, plan, block, marker["heads"]))
        rows.extend(block["events"])
        rounds.append(rid)
        previous, heads = op.digest(op.compact(marker)), marker["heads"]
    op.check(previous == cut and len(names) == 23, "unexpected cut")
    summarize({"names": names, "rounds": rounds, "events": rows})
    history = json.loads(
        subprocess.check_output(
            ["go", "run", "-mod=readonly", HERE / "verify.go"],
            cwd=MOTHERS,
            input=op.compact(heads).encode(),
        )
    )
    index = {n: {e["Head"]: i for i, e in enumerate(h)} for n, h in history.items()}
    tasks = []
    for folder, plan, block, end in blocks:
        marks = {}
        for name in names:
            data = history[name][
                index[name][plan["heads"][name]] + 1 : index[name][end[name]] + 1
            ]
            for item in data:
                mark = item["Mark"]
                op.check(
                    mark and mark["Round"] == block["rounds"][0], "wrong signed round"
                )
                if name == mark["Origin"]:
                    op.check(item["ID"] not in marks, "duplicate author")
                    marks[item["ID"]] = dict(mark, ID=item["ID"])
        for e in block["events"]:
            m = marks.pop(e["ID"])
            op.check(
                all(
                    e[k] == m[k]
                    for k in (
                        "Origin",
                        "Round",
                        "Action",
                        "Principal",
                        "Partner",
                        "Peer",
                        "Thread",
                    )
                ),
                "event disagrees with journal",
            )
            tasks.append((folder, plan, m, e))
        op.check(not marks, "missing event")

    def check_one(args):
        model, task = audit.verify(*args)
        op.check(model == args[-1]["Model"], "route changed")
        return task

    with ThreadPoolExecutor(3) as pool:
        op.check(len(set(pool.map(check_one, tasks))) == len(rows), "reused task")
    return names, rounds, rows


def load(cut, audit=False, count=COUNT):
    root = directory()
    if audit:
        if any(root.iterdir()) or count <= 0 or len(cut) != 64:
            raise ValueError(
                "need a fresh private folder, positive round count and pinned cut"
            )
        names, rounds, rows = verify(cut, count)
        (root / "audit.json").write_text(
            json.dumps(
                {"cut": cut, "count": len(rows), "rounds": count, "train": TRAIN}
            )
        )
    else:
        # Keep the actual text in the original verified files. Recheck their
        # hashes on every read, even after a successful full audit.
        manifest = json.loads((root / "audit.json").read_text())
        if manifest["cut"] != cut or manifest["train"] != TRAIN:
            raise ValueError("audit mismatch")
        import hashlib

        def digest(d):
            return hashlib.sha256(
                json.dumps(d, ensure_ascii=False, separators=(",", ":")).encode()
            ).hexdigest()

        rows, rounds, previous = [], [], None
        for i in range(1, manifest["rounds"] + 1):
            folder = SERIES / f"{i:03}"
            m = json.loads(folder.with_suffix(".done").read_bytes())
            one = json.loads((folder / "verified.json").read_bytes())
            if m["previous"] != (previous or m["pin"]) or m["digest"] != digest(one):
                raise ValueError("stale audit")
            rows.extend(one["events"])
            rounds.append(m["pin"])
            previous, names = digest(m), one["names"]
        if previous != cut or len(rows) != manifest["count"]:
            raise ValueError("changed projection")
    return names, rounds, rows


if __name__ == "__main__":
    names, rounds, rows = load(
        sys.argv[1], True, int(sys.argv[2]) if len(sys.argv) > 2 else COUNT
    )
    print(len(names), "signing homes,", len(rows), "verified authored choices")
