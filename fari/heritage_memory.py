"""Pass a checkpoint through disk and a process exit, independently of Comlink."""

import os
import subprocess
import sys
import tempfile
from hashlib import sha256
from pathlib import Path

import numpy as np

from .heritage_worker import validate
from .speech import require


def digest(data):
    return sha256(data).hexdigest()


def worker(mode, n, rows, data):
    with tempfile.TemporaryDirectory() as directory:
        for name in ("heritage_fit.py", "heritage_worker.py"):
            (Path(directory) / name).write_bytes(
                Path(__file__).with_name(name).read_bytes()
            )
        # Only these two files, no user site, no inherited environment or open files.
        proc = subprocess.run(
            [sys.executable, "-I", "-B", "heritage_worker.py", mode, str(n), str(rows)],
            cwd=directory,
            input=data,
            env={"OPENBLAS_NUM_THREADS": "1", "OMP_NUM_THREADS": "1"},
            stdout=subprocess.PIPE,
            check=True,
            timeout=120,
        )
        return proc.stdout


def tag(binding, stage, arm, seats):
    require(stage in ("C", "D", "E") and arm in ("original", "changed"), "unknown role")
    return (
        b"fari/heritage/v1"
        + bytes.fromhex(binding)
        + stage.encode()
        + arm.encode()
        + bytes(seats)
    )


def learn(path, binding, stage, arm, seats, x, y, orders):
    n = len(seats)
    require(
        x.shape == (n, 48, 8) and y.shape == (n, 48, 3) and orders.shape == (n, 16),
        "lesson shape",
    )
    for v in (x, y, orders):
        require(v.dtype == np.uint8 and np.all(v < 16), "bad lesson")
    feed = np.column_stack([x.reshape(n, -1), y.reshape(n, -1), orders])
    raw = worker("fit", n, 0, feed.tobytes())
    require(len(raw) == 32 + 45 * n, "wrong checkpoint length")
    probe, states = raw[:32], raw[32:]
    validate(np.frombuffer(states, dtype=np.uint8).reshape(n, 3, 15))
    with os.fdopen(
        os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb"
    ) as f:
        f.write(states)
        f.flush()
        os.fsync(f.fileno())
    return {
        "probe": probe.hex(),
        "pin": digest(tag(binding, stage, arm, seats) + probe + states),
    }


def recall(path, binding, stage, arm, seats, stamp, q):
    n = len(seats)
    require(
        q.ndim == 3
        and q.shape[0] == n
        and q.shape[2] == 8
        and q.dtype == np.uint8
        and np.all(q < 16),
        "bad queries",
    )
    require(
        path.is_file() and not path.is_symlink() and path.stat().st_size == 45 * n,
        "missing memory",
    )
    state = path.read_bytes()
    check = tag(binding, stage, arm, seats) + bytes.fromhex(stamp["probe"]) + state
    require(digest(check) == stamp["pin"], "wrong memory binding")
    raw = worker("predict", n, q.shape[1], state + q.tobytes())
    require(raw[:32].hex() == stamp["probe"], "restart changed answers")
    return np.frombuffer(raw[32:], dtype=np.uint8).reshape(n, q.shape[1], 3)
