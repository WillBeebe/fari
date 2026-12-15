"""Private offline projection of fixed rounds 28–37. No analysis or training."""

import argparse
import hashlib
import json
import os
import sys
import tempfile
from pathlib import Path

import numpy as np

from .speech import ACTIONS, N, array_file, encode, numbers, require, verify_bundle

FIRST, LAST = 28, 37


def read(path):
    return json.loads(path.read_bytes())


def prefix(series, study):
    """Plan pins and completed marker digests are distinct commitments."""
    previous = None
    frozen = {24: study / "audit.json", 27: study / "follow/audit.json"}
    for i in range(1, LAST + 1):
        tag = series / f"{i:03}"
        marker = read(tag.with_suffix(".done"))
        # The initial plan pin is the first marker's predecessor.
        pin = read(tag.with_suffix(".pin")) if i > 1 else marker["pin"]
        require(
            marker["round"] == i
            and marker["pin"] == pin
            and marker["previous"] == (previous or pin),
            "broken prefix",
        )
        raw = json.dumps(marker, separators=(",", ":"), ensure_ascii=False).encode()
        previous = hashlib.sha256(raw).hexdigest()
        if i in frozen:
            audit = read(frozen[i])
            require(audit["rounds"] == i and previous == audit["cut"], "changed cut")
    return previous


def project(study, fleet, output):
    # Run as a standalone command. All imported helpers use the local cache.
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
        # Verify all heads, authors, accepted artifacts and task bindings first.
        snapshot.load(cut, audit=True, count=LAST)
        names, history = models.history()
    meta = read(study / "models.json")
    require(names == meta["names"] and len(names) == N, "roster changed")
    rows = [r for r in history if FIRST <= r["r"] + 1 <= LAST]
    rounds = np.array([r["r"] + 1 for r in rows], dtype=np.int32)
    require(set(rounds) == set(range(FIRST, LAST + 1)), "incomplete rounds")
    owners = numbers([r["owner"] for r in rows], (len(rows),), N)
    w = array_file(study / "channel.npz")
    fields = w["fields"].tolist()
    require(
        tuple(w["actions"]) == tuple(meta["actions"]) == ACTIONS
        and len(set(fields)) == len(fields) == 32
        and fields[-1] == "other",
        "changed vocabulary",
    )
    labels = np.array(
        [
            [
                ACTIONS.index(r["act"]),
                fields.index(r["field"]) if r["field"] in fields else len(fields) - 1,
            ]
            for r in rows
        ],
        dtype=np.int32,
    )
    tok = Tokenizer.from_file(str(study / "tokenizer.json"))
    require(tok.get_vocab_size() == meta["vocab"], "changed tokenizer")
    values, bounds = map(np.array, zip(*(models.encode(tok, r) for r in rows)))
    hidden = np.full((len(rows), 4, 4, 192), np.nan, dtype=np.float32)
    net = models.Model(tok.get_vocab_size())
    for i in range(N):
        idx = np.flatnonzero(owners == i)
        net.load_weights(str(study / f"home-{i:02}.safetensors"))
        net.eval()
        for j in range(0, len(idx), 32):
            b = idx[j : j + 32]
            hidden[b], _, _ = models.observe(net, mx.array(values[b]), mx.array(bounds[b]))
    require(np.isfinite(hidden).all(), "invalid projection")
    original = encode(hidden, w)
    maps = [{tuple(k): v for k, v in entries} for entries in read(study / "conventions.json")]
    codes = numbers(
        [maps[i].get(tuple(row), row) for i, row in zip(owners, original)], (len(rows), 3), 16
    )
    verify_bundle(study)
    require(prefix(snapshot.SERIES, study) == cut, "source changed during projection")
    # Publish a complete, owner-only file once, without clobbering another run.
    with tempfile.NamedTemporaryFile(dir=parent) as dst:
        np.savez_compressed(
            dst, hidden=hidden, owners=owners, rounds=rounds, labels=labels, codes=codes
        )
        dst.flush()
        os.fsync(dst.fileno())
        os.link(dst.name, output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("study", "fleet", "out"):
        parser.add_argument("--" + name, type=Path, required=True)
    args = parser.parse_args()
    try:
        project(args.study, args.fleet, args.out)
    except Exception as error:  # noqa: BLE001 - suppress any private exception content
        # Third-party exceptions can contain private values. Do not echo them.
        sys.exit(f"Projection stopped ({type(error).__name__})")
