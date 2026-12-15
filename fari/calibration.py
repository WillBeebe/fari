"""Phase VII additional blinded trial. Run from the separate fresh-seed checkout."""

import os
import secrets
from pathlib import Path

import numpy as np

from . import correction_wire as wire
from .calibration_vote import consensus
from .correction import arguments, arm, implementation, persist, restart, write
from .correction_data import NOISE, fresh_sensor, prepare
from .correction_score import verify
from .heritage import compact, token
from .heritage_fit import fit, predict
from .heritage_memory import digest, worker
from .heritage_wire import lesson
from .heritage_world import SEED, N, alphabets
from .speech import require


def inputs(s, table, held):
    require(
        SEED == 721821 and NOISE == 72881 and len(s.roles) == N,
        "use the fresh-seed checkout",
    )
    cols = []
    for n, (w, _) in enumerate(held):
        i = int(s.roles[n, 2])
        d = (int(s.roles[n, 1]) - i) % 23
        cols.append([(i + k * d) % 23 for k in range(5, 11)])
    seats = np.array(cols, dtype=np.uint8)
    require(np.array_equal(seats[:, :3], s.roles[:, 6:]), "different witnesses")
    anchors = table["anchors"][seats, 6:9]
    flags = (anchors[:, :, :, 0] != anchors[:, :, :, 1]).astype(np.uint8)
    readings = np.stack(
        [
            np.stack(
                [
                    fresh_sensor(
                        table,
                        p,
                        w.oracle()[144:192],
                        w.lamp,
                        np.random.default_rng([NOISE, i, int(p)]),
                    )
                    for p in seats[i]
                ]
            )
            for i, (w, _) in enumerate(held)
        ]
    )
    require(np.array_equal(readings[:, :3], s.witnesses), "unmatched panel")
    return seats, flags, readings


def consult(s, obs, seats, flags, readings, pin, workers):
    jobs = [
        ((i, j), seats[i, j], s.roles[i, 4])
        for i, mask in enumerate(obs["mask"])
        if mask.any()
        for j in range(6)
    ]

    def play(key, send, peer, e):
        i, j = key
        x, ref = wire.panels(send, e, obs["x"][i])
        require(np.array_equal(x, s.audit[i]), "unknown exercise")
        offer, ref = send(peer, "echo", wire.identity(seats[i, j]), ref)
        mask, ref = send(e, "which", obs["mask"][i], ref)
        require(mask.any() and wire.parse(offer) == seats[i, j], "unrequested evidence")
        reply, _ = send(
            peer, "clarify", np.r_[offer, flags[i, j], readings[i, j].ravel()], ref
        )
        require(wire.parse(reply[:2]) == seats[i, j], "wrong witness")
        return reply[2:5], reply[5:].reshape(48, 3)

    rows, receipt = wire.exchange(jobs, pin, workers, play)
    received = np.zeros_like(readings)
    qualified = np.zeros_like(flags)
    for key, (v, y) in rows.items():
        qualified[key] = v
        received[key] = y
    return qualified, received, receipt


def update(s, prior, obs, seats, flags, readings):
    states = prior.copy()
    allowed = np.zeros((N, 3), dtype=bool)
    for i, mask in enumerate(obs["mask"]):
        if not mask.any():
            continue
        y, ok = consensus(seats[i], s.roles[i, 3], flags[i], readings[i])
        allowed[i] = ok
        x = obs["x"][i]
        old = predict(prior[i], x)
        y[:, ~ok] = old[:, ~ok]
        proposal = fit(x, y, s.order[s.roles[i, 4]])
        gain = (old != y).sum(axis=0) - (predict(proposal, x) != y).sum(axis=0)
        accept = mask.any(0) & ok & (gain >= 3)
        states[i, accept] = proposal[accept]
    return states, allowed


def setup(sensors, archive, case):
    s, held = prepare(sensors, archive, case)
    seats, flags, y = inputs(s, alphabets(sensors), held)
    version = digest(
        Path(__file__).read_bytes()
        + Path(__file__).with_name("calibration_vote.py").read_bytes()
    )
    params = {"parent": s.binding, "source": implementation(), "version": version}
    return s, held, seats, flags, y, params


def run(sensors, archive, case, out, workers):
    os.umask(0o077)
    require(
        not any((p / ".git").exists() for p in out.resolve().parents),
        "private output only",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    s, _, seats, flags, y, params = setup(sensors, archive, case)
    params["nonce"] = secrets.token_hex(16)
    pin = digest(compact(params))
    proof = arm(s, "natural", out / "baseline", pin, workers)
    obs, prior, _, _, _ = verify(s, "natural", out / "baseline", pin, proof)
    key = digest(compact([pin, proof]))
    q, received, panel = consult(s, obs, seats, flags, y, key, workers)
    states, _ = update(s, prior, obs, seats, q, received)
    history = {"consult": panel}

    def bind(stage):
        return token(key, "calibrated", history, stage)

    e, f = s.roles[:, 4], s.roles[:, 5]
    binding = bind("learn")
    se = persist(out, states, binding, "E", e)
    del states
    labels = restart(out, binding, "E", e, se, s.teach)
    tx, ty, history["teach"] = lesson(
        s.roles[:, 4:6], s.teach, labels, bind("teach"), workers
    )
    feed = np.column_stack([tx.reshape(N, -1), ty.reshape(N, -1), s.order[f]])
    fitted = worker("fit", N, 0, feed.tobytes())
    probe = fitted[:32].hex()
    sf = persist(
        out,
        np.frombuffer(fitted[32:], dtype=np.uint8).reshape(N, 3, 15),
        binding,
        "F",
        f,
    )
    del fitted, feed
    exam, history["exam"] = wire.exam(f, s.quiz, s.valid, bind("exam"), workers)
    result = restart(out, binding, "F", f, sf, exam, probe)
    final, history["return"] = wire.exam(
        f, result, s.valid, bind("reply"), workers, reply=True
    )
    with (out / "received.npz").open("xb") as fh:
        np.savez_compressed(
            fh, flags=q, readings=received, x=tx, y=ty, exam=exam, final=final
        )
    stamp = {
        "plan": params,
        "base": proof,
        "history": history,
        "E": se,
        "F": sf,
        "probe": probe,
        "received": digest((out / "received.npz").read_bytes()),
    }
    write(out / "receipt.json", compact(stamp))
    print(
        "Finished calibrated instruction",
        sum(row["frames"] for row in history.values()),
        "frames",
    )


if __name__ == "__main__":
    p = arguments(__doc__)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--workers", type=int, choices=range(1, 9), default=6)
    a = p.parse_args()
    run(a.sensors, a.archive, a.case, a.out, a.workers)
