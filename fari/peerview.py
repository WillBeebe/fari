"""Re-encode rounds 33–37 in each frozen personal model for offline comparison."""

import argparse
import os
import sys
import tempfile
from pathlib import Path

import numpy as np

from .project import LAST, prefix, read
from .speech import ACTIONS, N, array_file, numbers, require, verify_bundle

FIRST = 33
COUNT = 420


def checked_rows(study, fresh, history):
    """Align the exact verified chronological inputs before running any model."""
    rows = [r for r in history if FIRST <= r["r"] + 1 <= LAST]
    rounds = np.array([r["r"] + 1 for r in rows])
    require(len(rows) == COUNT and set(rounds) == set(range(FIRST, LAST + 1)), "wrong cohort")
    channel = array_file(study / "channel.npz", "actions", "fields")
    fields = channel["fields"].tolist()
    require(
        tuple(channel["actions"]) == ACTIONS
        and len(set(fields)) == len(fields) == 32
        and fields[-1] == "other",
        "changed vocabulary",
    )
    labels = np.array(
        [
            (ACTIONS.index(r["act"]), fields.index(r["field"]) if r["field"] in fields else 31)
            for r in rows
        ]
    )
    owners = numbers([r["owner"] for r in rows], (COUNT,), N)
    with np.load(fresh, allow_pickle=False) as src:
        source_rounds = src["rounds"]
        require(source_rounds.ndim == 1 and source_rounds.dtype.kind in "iu", "invalid rounds")
        ix = (source_rounds >= FIRST) & (source_rounds <= LAST)
        require(
            np.array_equal(source_rounds[ix], rounds)
            and np.array_equal(src["owners"][ix], owners)
            and np.array_equal(src["labels"][ix], labels),
            "projection alignment changed",
        )
        original = src["hidden"][ix]
    require(
        original.shape == (COUNT, 4, 4, 192) and np.isfinite(original).all(),
        "unexpected author projections",
    )
    return rows, owners, original[:, 3, 3]


def export(study, fresh, fleet, output):
    os.umask(0o077)
    os.environ.update(GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local")
    sys.dont_write_bytecode = True
    sys.path.insert(0, str(fleet.resolve(strict=True)))
    import mlx.core as mx
    import models
    import snapshot
    from tokenizers import Tokenizer

    study = study.resolve(strict=True)
    parent = output.parent.resolve(strict=True)
    require(
        not parent.is_relative_to(study)
        and not parent.is_relative_to(Path(__file__).resolve().parents[1])
        and not output.exists(),
        "choose a fresh private destination",
    )
    verify_bundle(study)
    cut = prefix(snapshot.SERIES, study)
    lab = Path.home() / ".local/share/mothers-lab"
    with tempfile.TemporaryDirectory(dir=lab) as scratch:
        os.environ["STUDY"] = scratch
        snapshot.load(cut, audit=True, count=LAST)
        names, history = models.history()

    meta = read(study / "models.json")
    require(names == meta["names"] and len(names) == N, "roster changed")
    rows, owners, original = checked_rows(study, fresh, history)
    tok = Tokenizer.from_file(str(study / "tokenizer.json"))
    require(tok.get_vocab_size() == meta["vocab"], "changed tokenizer")
    values, bounds = map(np.array, zip(*(models.encode(tok, row) for row in rows)))
    net = models.Model(tok.get_vocab_size())
    views = np.full((N, COUNT, 192), np.nan, dtype=np.float32)
    # Keep the exact same standardized input order for every checkpoint.
    # Observe returns [row, layer, summary, channel]. Summary 3 is the mean
    # over work and reason positions, layer 3 is the final transformer block.
    for i in range(N):
        net.load_weights(str(study / f"home-{i:02}.safetensors"))
        net.eval()
        for offset in range(0, COUNT, 32):
            b = slice(offset, offset + 32)
            hidden, _, _ = models.observe(net, mx.array(values[b]), mx.array(bounds[b]))
            views[i, b] = hidden[:, 3, 3]
    require(np.isfinite(views).all(), "invalid listener projection")
    require(
        np.allclose(views[owners, np.arange(COUNT)], original, rtol=1e-4, atol=5e-5),
        "author projection mismatch",
    )
    verify_bundle(study)
    require(prefix(snapshot.SERIES, study) == cut, "source changed during projection")
    with tempfile.NamedTemporaryFile(dir=parent) as dst:
        np.savez_compressed(dst, views=views)
        dst.flush()
        os.fsync(dst.fileno())
        os.link(dst.name, output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("study", "fresh", "fleet", "out"):
        parser.add_argument("--" + name, type=Path, required=True)
    args = parser.parse_args()
    try:
        export(args.study, args.fresh, args.fleet, args.out)
    except Exception as error:  # noqa: BLE001 - suppress any private exception content
        sys.exit(f"Peer view export stopped ({type(error).__name__})")
