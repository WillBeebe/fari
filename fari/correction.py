"""Phase VII. Question, corroborate, amend locally, then teach an isolated F."""

import argparse
import os
import secrets
from pathlib import Path

import numpy as np

from . import correction_wire as wire
from .correction_data import ARMS, prepare
from .heritage import compact, token
from .heritage_memory import digest, worker
from .heritage_wire import lesson
from .heritage_worker import validate
from .revision import revise
from .speech import require


def implementation():
    names = ("correction", "correction_data", "correction_wire", "revision")
    return digest(
        b"".join(Path(__file__).with_name(n + ".py").read_bytes() for n in names)
    )


def write(path, data):
    with os.fdopen(
        os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb"
    ) as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def persist(path, states, pin, role, seats):
    validate(states)
    write(path / role, states.tobytes())
    return digest(bytes.fromhex(pin) + role.encode() + bytes(seats) + states.tobytes())


def restart(path, pin, role, seats, stamp, queries, probe=None):
    raw = (path / role).read_bytes()
    require(
        len(raw) == 45 * len(seats)
        and stamp == digest(bytes.fromhex(pin) + role.encode() + bytes(seats) + raw),
        "invalid memory",
    )
    n, rows, width = queries.shape
    require(
        n == len(seats)
        and width == 8
        and queries.dtype == np.uint8
        and queries.max() < 16,
        "wrong query",
    )
    data = worker("predict", n, rows, raw + queries.tobytes())
    require(probe is None or probe == data[:32].hex(), "cold probe")
    return np.frombuffer(data[32:], dtype=np.uint8).reshape(n, rows, 3)


def amend(prior, roles, orders, requests, other):
    n = len(roles)
    roots = np.full((n, 4), 255, dtype=np.uint8)
    reports = np.zeros((n, 4, 48, 3), dtype=np.uint8)
    after = prior.copy()
    revised = np.zeros((n, 3), dtype=bool)
    for i, (x, _, mask, reply) in enumerate(requests):
        if not mask.any():
            require(reply is None, "unrequested reply")
            continue
        items = [other[i, 3], reply, other[i, 7], other[i, 8]]
        for k, (origin, reading) in enumerate(items):
            roots[i, k] = origin
            reports[i, k] = reading
        after[i], revised[i] = revise(
            prior[i], x, mask, roles[i, 3], roots[i], reports[i], orders[roles[i, 4]]
        )
    return after, revised, roots, reports


def arm(s, condition, path, pin, workers):
    path.mkdir(mode=0o700)
    roles = s.roles
    n = len(roles)
    (_, d_readings), (old, _) = s.origins[ARMS[condition]]
    e, f = roles[:, 4], roles[:, 5]
    scout = s.misleading if condition == "misleading" else s.witnesses[:, 0]
    history = {}

    def bind(stage):
        return token(pin, condition, history, stage)

    requests, history["scout"] = wire.scouts(
        roles, s.audit, scout, old, bind("scout"), workers
    )
    x, g, mask = [np.stack([a[k] for a in requests]) for k in range(3)]
    require(
        np.array_equal(x, s.audit) and np.array_equal(g, scout), "different readings"
    )
    print(condition, "questioning", int(mask.any((1, 2)).sum()), "worlds", flush=True)
    copies = None
    if condition == "echo":
        copies, history["relay"] = wire.relay(roles, requests, bind("relay"), workers)
    other, history["checks"] = wire.corroborate(
        roles, requests, d_readings, s.witnesses[:, 1:], copies, bind("checks"), workers
    )
    states, revised, roots, reports = amend(old, roles, s.order, requests, other)
    require(np.array_equal(revised, (states != old).any(2)), "unaudited edit")
    binding = bind("learn")
    stamp_e = persist(path, states, binding, "E", e)
    del states, other, requests, copies
    y = restart(path, binding, "E", e, stamp_e, s.teach)
    tx, ty, history["teach"] = lesson(roles[:, 4:6], s.teach, y, bind("teach"), workers)
    require(np.array_equal(tx, s.teach) and np.array_equal(ty, y), "bad lesson")
    # E's worker and her circuits have closed before F starts. No questions,
    # ancestor data, metadata, checkpoints or evaluation words enter F's fit.
    feed = np.column_stack([tx.reshape(n, -1), ty.reshape(n, -1), s.order[f]])
    fitted = worker("fit", n, 0, feed.tobytes())
    probe = fitted[:32].hex()
    stamp_f = persist(
        path,
        np.frombuffer(fitted[32:], dtype=np.uint8).reshape(n, 3, 15),
        binding,
        "F",
        f,
    )
    del fitted, feed
    q, history["exam"] = wire.exam(f, s.quiz, s.valid, bind("exam"), workers)
    result = restart(path, binding, "F", f, stamp_f, q, probe)
    answers, history["return"] = wire.exam(
        f, result, s.valid, bind("return"), workers, reply=True
    )
    require(
        np.array_equal(q, s.quiz) and np.array_equal(answers[s.valid], result[s.valid]),
        "bad exam",
    )
    record = path / "evidence.npz"
    with record.open("xb") as handle:
        np.savez_compressed(
            handle,
            x=x,
            scout=g,
            mask=mask,
            roots=roots,
            reports=reports,
            revised=revised,
            tx=tx,
            ty=ty,
            q=q,
            valid=s.valid,
            answers=answers,
        )
    manifest = {
        "binding": binding,
        "E": stamp_e,
        "F": stamp_f,
        "probe": probe,
        "history": history,
        "evidence": digest(record.read_bytes()),
    }
    write(path / "complete.json", compact(manifest))
    print(
        condition,
        "closed",
        sum(v["frames"] for v in history.values()),
        "frames",
        flush=True,
    )
    return manifest


def run(sensors, archive, case, out, workers):
    os.umask(0o077)
    require(
        not any((p / ".git").exists() for p in out.resolve().parents),
        "use private storage",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    s, _ = prepare(sensors, archive, case)
    params = {
        "version": "fari/correction/1",
        "source": implementation(),
        "parent": s.binding,
        "nonce": secrets.token_hex(16),
        "worlds": len(s.roles),
    }
    pin = digest(compact(params))
    write(out / "plan.json", compact(params))
    proofs = {}
    for name in ARMS:
        proofs[name] = arm(s, name, out / name, pin, workers)
    write(out / "receipt.json", compact({"pin": pin, "arms": proofs}))


def arguments(description):
    p = argparse.ArgumentParser(description=description)
    p.add_argument("--archive", type=Path, required=True)
    p.add_argument("--case", type=Path, required=True)
    p.add_argument("--sensors", type=Path)
    return p


if __name__ == "__main__":
    p = arguments(__doc__)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--workers", type=int, choices=range(1, 9), default=5)
    a = p.parse_args()
    run(a.sensors, a.archive, a.case, a.out, a.workers)
