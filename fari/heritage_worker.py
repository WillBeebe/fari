"""Isolated batch worker. Its two local source files have no world or scoring code."""

import sys
from hashlib import sha256

import numpy as np


def validate(states):
    if states.dtype != np.uint8 or states.ndim != 3 or states.shape[1:] != (3, 15):
        raise ValueError("invalid memory shape")
    positions = states[:, :, :3].astype(int)
    base = states[:, :, 3:6]
    pad = positions == 255
    if not (
        np.all((positions < 8) | pad)
        and np.all(positions[:, :, 0] < 8)
        and np.all((np.diff(positions, axis=2) > 0) | pad[:, :, 1:])
        and np.all(np.where(pad, base == 255, base < 16))
        and np.all(states[:, :, 6:] < 16)
    ):
        raise ValueError("invalid memory fields")


def run(mode, n, rows, data, fit, predict):
    data = np.frombuffer(data, dtype=np.uint8)
    if mode == "fit":
        items = data.reshape(n, 48 * 11 + 16)
        state = np.stack(
            [
                fit(r[:384].reshape(48, 8), r[384:528].reshape(48, 3), r[528:])
                for r in items
            ]
        )
        result = state.tobytes()
    elif mode == "predict":
        state = data[: 45 * n].reshape(n, 3, 15)
        q = data[45 * n :].reshape(n, rows, 8)
    else:
        raise ValueError("unknown worker")
    validate(state)
    # A deterministic diagnostic unrelated to any particular world.
    probe = np.random.default_rng(0).integers(16, size=(31, 8), dtype=np.uint8)
    check = sha256(b"".join(predict(s, probe).tobytes() for s in state)).digest()
    if mode == "predict":
        result = b"".join(
            predict(s, x).tobytes() for s, x in zip(state, q, strict=True)
        )
    return check + result


if __name__ == "__main__":
    from pathlib import Path

    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from heritage_fit import fit, predict

    sys.stdout.buffer.write(
        run(
            sys.argv[1],
            int(sys.argv[2]),
            int(sys.argv[3]),
            sys.stdin.buffer.read(),
            fit,
            predict,
        )
    )
