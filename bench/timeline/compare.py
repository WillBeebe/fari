"""Compare the two standalone Fari timeline CLIs on one Linux logical CPU.

Each backend validates every block and warms up before internal timing.
GNU time measures process-wide peak RSS including parsing, storage and checks.
The output contains aggregate metadata and timings, never event values.
"""

import argparse
import hashlib
import json
import os
import platform
import random
import statistics
import subprocess
import tempfile
from pathlib import Path
from time import perf_counter_ns


def digest(path):
    with path.open("rb") as src:
        return hashlib.file_digest(src, "sha256").hexdigest()


def check_blocks(bins, path, block, events, exhaustive, suffix):
    n = (events + block - 1) // block
    # Cover shifts between synthetic profiles, both ends and a middle block.
    indexes = (
        range(n)
        if exhaustive
        else sorted({k for k in (0, 2, 4, 6, n // 2, n - 1) if k < n})
    )
    sha = hashlib.sha256()
    size = 0

    def run(lang, cmd, data):
        return subprocess.run(
            [bins[lang], cmd + suffix],
            input=data,
            stdout=subprocess.PIPE,
            check=True,
            timeout=30,
        ).stdout

    with path.open("rb") as src:
        for i in indexes:
            src.seek(32 * block * i)
            raw = src.read(32 * block)
            go, rust = (run(lang, "encode", raw) for lang in bins)
            if (
                go != rust
                or run("rust", "decode", go) != raw
                or run("go", "decode", rust) != raw
            ):
                raise ValueError("encoded bytes or cross-decoded rows differ")
            size += len(go)
            sha.update(go)
    return {
        "checked": len(indexes),
        "total": n,
        "compressed_bytes": size,
        "encoded_sha256": sha.hexdigest(),
    }


def measure(exe, path, block, repeats, suffix):
    with tempfile.TemporaryDirectory() as tmp:
        report = Path(tmp) / "rss"
        args = [
            "/usr/bin/time",
            "-f",
            "%M",
            "-o",
            report,
            exe,
            "bench" + suffix,
            path,
            str(block),
            str(repeats),
        ]
        start = perf_counter_ns()
        sample = json.loads(subprocess.check_output(args, timeout=300))
        wall = perf_counter_ns() - start
        rss = int(report.read_text())
    if set(sample) != {"events", "bytes", "encode_ns", "decode_ns"}:
        raise ValueError("unexpected benchmark fields")
    for op in ("encode_ns", "decode_ns"):
        seq = sample[op]
        if len(seq) != repeats or any(not isinstance(ns, int) or ns <= 0 for ns in seq):
            raise ValueError("invalid timing sample")
    return dict(**sample, peak_kib=rss, process_ns=wall)


def summarize(runs):
    result = {}
    for lang in ("go", "rust"):
        group = [row for row in runs if row["lang"] == lang]
        metrics = {"peak_kib": max(row["peak_kib"] for row in group)}
        for op in ("encode", "decode"):
            ns = [n for row in group for n in row[op + "_ns"]]
            q1, mid, q3 = statistics.quantiles(ns, method="inclusive")
            metrics[op] = {
                "median_ns": mid,
                "q1_ns": q1,
                "q3_ns": q3,
                "mev_s": group[0]["events"] * 1e3 / mid,
            }
        result[lang] = metrics
    return result


def trial(bins, path, block, settings, reverse):
    size = path.stat().st_size
    if not size or size % 32:
        raise ValueError("expected contiguous 32-byte rows")
    n = size // 32
    suffix = "" if settings.version == 1 else "2"
    cross = check_blocks(bins, path, block, n, settings.exhaustive, suffix)
    runs = []
    for pair in range(settings.pairs):
        order = ("rust", "go") if (pair + reverse) % 2 else ("go", "rust")
        for lang in order:
            runs.append(
                dict(
                    lang=lang,
                    **measure(bins[lang], path, block, settings.repeats, suffix),
                )
            )
    if any(row["events"] != n or row["bytes"] != runs[0]["bytes"] for row in runs):
        raise ValueError("row count or total encoded bytes differ")
    packed = runs[0]["bytes"]
    if cross["checked"] == cross["total"] and cross["compressed_bytes"] != packed:
        raise ValueError("full encoded size disagrees with benchmark")
    return {
        "fixture": path.stem,
        "block": block,
        "events": n,
        "raw_bytes": size,
        "bytes": packed,
        "ratio": size / packed,
        "cross": cross,
        "runs": runs,
        "summary": summarize(runs),
    }


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--go", type=Path, required=True)
    p.add_argument("--rust", type=Path, required=True)
    p.add_argument(
        "--cpu", type=int, required=True, help="logical CPU in current affinity mask"
    )
    p.add_argument(
        "--version", type=int, choices=(1, 2), default=1, help="timeline format"
    )
    p.add_argument("--blocks", type=int, nargs="+", default=[16, 64, 256, 1024, 4096])
    p.add_argument(
        "--pairs", type=int, default=2, help="even number of launches per backend"
    )
    p.add_argument("--repeats", type=int, default=4, help="timed passes per launch")
    p.add_argument(
        "--exhaustive",
        action="store_true",
        help="cross-encode and cross-decode every block",
    )
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("files", type=Path, nargs="+", help="use non-identifying basenames")
    a = p.parse_args()
    if a.cpu not in os.sched_getaffinity(0):
        p.error("CPU unavailable")
    if (
        a.pairs < 2
        or a.pairs % 2
        or a.repeats < 1
        or any(not 1 <= b <= 4096 for b in a.blocks)
    ):
        p.error("use positive repeats, positive even pairs and block sizes in 1..4096")
    if len(set(a.blocks)) != len(a.blocks):
        p.error("block sizes must differ")
    if len({path.stem for path in a.files}) != len(a.files):
        p.error("fixture names must differ")
    if a.out.exists():
        p.error("choose a new output path")
    os.sched_setaffinity(0, {a.cpu})
    os.environ["GOMAXPROCS"] = "1"
    bins = {"go": a.go.resolve(), "rust": a.rust.resolve()}
    data = {
        "version": a.version,
        "cpu": a.cpu,
        "platform": platform.platform(),
        "python": platform.python_version(),
        "gomaxprocs": 1,
        "gomemlimit": os.getenv("GOMEMLIMIT"),
        "gogc": os.getenv("GOGC"),
        "repeats": a.repeats,
        "pairs": a.pairs,
        "warmups_per_launch": 1,
        "programs": {name: digest(path) for name, path in bins.items()},
        "raw_sha256": {path.stem: digest(path) for path in a.files},
        "cases": [],
    }
    cells = [(path, block) for path in a.files for block in a.blocks]
    random.Random(20261216).shuffle(cells)
    print(
        "fixture block ratio go_encode go_decode rust_encode rust_decode (million events/s)"
    )
    for i, (path, block) in enumerate(cells):
        row = trial(bins, path, block, a, i % 2)
        data["cases"].append(row)
        rates = [
            row["summary"][lang][op]["mev_s"]
            for lang in bins
            for op in ("encode", "decode")
        ]
        print(
            path.stem,
            block,
            f"{row['ratio']:.3f}x",
            *[round(v, 2) for v in rates],
            flush=True,
        )
    with a.out.open("x") as out:
        json.dump(data, out, indent=2, allow_nan=False)
        out.write("\n")


if __name__ == "__main__":
    main()
