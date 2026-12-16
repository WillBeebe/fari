"""Measure FGI1 indexed reads in the standalone Go and Rust CLIs.

Use non-identifying input stems. Only aggregate counters, digests and timings
are written. Pass --cpu on Linux to pin all launches to one logical CPU.
"""

import argparse
import hashlib
import json
import os
import platform
import random
import statistics
import struct
import subprocess
import tempfile
from bisect import bisect_right
from pathlib import Path

OPS = ("pack", "open", "lookup", "full", "hot")
QUERIES = 256
U32 = struct.Struct("<I")
U64 = struct.Struct("<Q")
PAIR = struct.Struct("<II")
HEADER = struct.Struct("<4sIII")


def fingerprint(obs):
    return ((obs * 0x9E3779B97F4A7C15) >> 32) & 0xFFFFFFFF


def seek_sample(k, n):
    # Match SplitMix64(k) in both native benchmarks, with replacement.
    mask = (1 << 64) - 1
    z = (k + 0x9E3779B97F4A7C15) & mask
    z = ((z ^ (z >> 30)) * 0xBF58476D1CE4E5B9) & mask
    z = ((z ^ (z >> 27)) * 0x94D049BB133111EB) & mask
    return (z ^ (z >> 31)) % n


def inspect_pack(raw, packed, page):
    """Validate independent metadata and replay each query against raw rows."""
    n = len(raw) // 32
    pages = (n + page - 1) // page
    if HEADER.unpack_from(packed) != (b"FGI1", n, page, pages):
        raise ValueError("invalid pack header")
    index_bytes = PAIR.size * n
    table = HEADER.size + index_bytes
    start = table + U32.size * (pages + 1)

    def obs(i):
        return U64.unpack_from(raw, i * 32 + 8)[0]

    def entry(i):
        return PAIR.unpack_from(packed, HEADER.size + PAIR.size * i)

    # Each row has only one valid fingerprint, so strict ordering and range
    # checks also prove all n rows occur exactly once.
    prev = (-1, -1)
    for i in range(n):
        pair = entry(i)
        fp, row = pair
        if pair <= prev or row >= n or fingerprint(obs(row)) != fp:
            raise ValueError("incorrect fingerprint directory")
        prev = pair
    lo = start
    for p in range(pages):
        offset, end = PAIR.unpack_from(packed, table + U32.size * p)
        if offset != lo or not offset + 2 <= end <= len(packed):
            raise ValueError("invalid page offsets")
        if struct.unpack_from(">H", packed, lo)[0] != min(page, n - p * page):
            raise ValueError("invalid page row count")
        lo = end
    if lo != len(packed):
        raise ValueError("unaccounted bytes after final page")

    hits = decoded = 0
    for k in range(QUERIES):
        key = obs(seek_sample(k, n))
        if k % 4 == 3:
            key ^= 1 << 63
        target = fingerprint(key)
        pos = bisect_right(range(n), target, key=lambda i: entry(i)[0])
        cached = None
        while pos:
            pos -= 1
            fp, row = entry(pos)
            if fp != target:
                break
            candidate = row // page
            if candidate != cached:
                decoded += min(page, n - candidate * page)
                cached = candidate
            if obs(row) == key:
                hits += 1
                break
    return {
        "events": n,
        "page": page,
        "bytes": len(packed),
        "queries": QUERIES,
        "hits": hits,
        "decoded": decoded,
    }, {
        "pages": pages,
        "index_bytes": index_bytes,
        "metadata_bytes": start - index_bytes,
        "payload_bytes": len(packed) - start,
        "packed_sha256": hashlib.sha256(packed).hexdigest(),
    }


def verify(bins, path, page):
    size = path.stat().st_size
    if not 32 <= size <= 32 * (1 << 20) or size % 32:
        raise ValueError("expected 1 to 1,048,576 complete 32-byte events")
    go, rust = (
        subprocess.check_output([exe, "pack", path, str(page)], timeout=300)
        for exe in bins.values()
    )
    if go != rust:
        raise ValueError("Go and Rust packed bytes differ")
    return inspect_pack(path.read_bytes(), go, page)


def measure(exe, path, expected, repeats):
    # wait4 measures each child separately, including its setup and validation.
    # Only the native timing arrays measure the operations themselves.
    cmd = [exe, "seekbench", path, str(expected["page"]), str(repeats)]
    with tempfile.TemporaryFile() as out:
        with subprocess.Popen(cmd, stdout=out) as proc:
            _, status, usage = os.wait4(proc.pid, 0)
            proc.returncode = os.waitstatus_to_exitcode(status)
            if proc.returncode:
                raise subprocess.CalledProcessError(proc.returncode, cmd)
        out.seek(0)
        result = json.load(out)
    if set(result) != set(expected) | {op + "_ns" for op in OPS}:
        raise ValueError("unexpected benchmark fields")
    for field, value in expected.items():
        got = result.pop(field)
        if type(got) is not int or got != value:
            raise ValueError(f"incorrect {field} counter, expected {value}, got {got}")
    for key, ns in result.items():
        if len(ns) != repeats or any(type(t) is not int or t <= 0 for t in ns):
            raise ValueError(f"invalid measurements for {key}")
    # Darwin reports bytes and Linux reports KiB.
    rss = usage.ru_maxrss
    result["peak_kib"] = (rss + 1023) // 1024 if platform.system() == "Darwin" else rss
    return result


def summarize(runs, lang):
    group = [r for r in runs if r["lang"] == lang]
    arrays = {op: [v for r in group for v in r[op + "_ns"]] for op in OPS}
    # Same number of indexed queries, with the cost of a fresh decode of all
    # pages added only to the full-then-hot baseline.
    arrays["full_hot"] = [
        f + h for f, h in zip(arrays["full"], arrays["hot"], strict=True)
    ]
    stats = {"peak_kib": max(r["peak_kib"] for r in group)}
    for op, values in arrays.items():
        q1, median, q3 = statistics.quantiles(values, method="inclusive")
        stats[op] = {"median_ns": median, "q1_ns": q1, "q3_ns": q3}
    lookup = stats["lookup"]["median_ns"]
    stats["lookup_ns_per_query"] = lookup / QUERIES
    stats["hot_ns_per_query"] = stats["hot"]["median_ns"] / QUERIES
    stats["full_hot_over_lookup"] = stats["full_hot"]["median_ns"] / lookup
    return stats


def trial(bins, path, page, args, reverse):
    counts, layout = verify(bins, path, page)
    runs = []
    for pair in range(args.pairs):
        order = ("rust", "go") if (pair + reverse) % 2 else ("go", "rust")
        for lang in order:
            result = measure(bins[lang], path, counts, args.repeats)
            runs.append({"lang": lang, **result})
    raw_size = counts["events"] * 32
    return {
        "fixture": path.stem,
        **counts,
        **layout,
        "raw_bytes": raw_size,
        "ratio": raw_size / counts["bytes"],
        "decoded_per_query": counts["decoded"] / QUERIES,
        "runs": runs,
        "summary": {name: summarize(runs, name) for name in bins},
    }


def digest(path):
    with path.open("rb") as src:
        return hashlib.file_digest(src, "sha256").hexdigest()


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--go", type=Path, required=True)
    p.add_argument("--rust", type=Path, required=True)
    p.add_argument("--cpu", type=int, help="logical CPU on Linux")
    p.add_argument(
        "--pages", type=int, nargs="+", default=[16, 32, 64, 128, 256, 1024, 4096]
    )
    p.add_argument("--pairs", type=int, default=2, help="even launches per language")
    p.add_argument("--repeats", type=int, default=4, help="timed passes per launch")
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("files", type=Path, nargs="+")
    a = p.parse_args()
    if platform.system() not in ("Darwin", "Linux"):
        p.error("this runner measures peak RSS on Linux and macOS")
    if a.cpu is not None:
        if not hasattr(os, "sched_getaffinity") or a.cpu not in os.sched_getaffinity(0):
            p.error("CPU unavailable on this host")
        os.sched_setaffinity(0, {a.cpu})
    if a.pairs < 2 or a.pairs % 2 or a.repeats < 1:
        p.error("expected even positive pairs and positive repeats")
    if len(set(a.pages)) != len(a.pages) or any(not 1 <= n <= 4096 for n in a.pages):
        p.error("specify distinct page sizes from 1 to 4096")
    if len({p.stem for p in a.files}) != len(a.files) or a.out.exists():
        p.error("choose distinct fixture names and a new output file")

    os.environ["GOMAXPROCS"] = "1"
    bins = {"go": a.go.resolve(), "rust": a.rust.resolve()}
    data = {
        "format": "FGI1",
        "sampling": "SplitMix64(k) mod n, observation XOR 2^63 for k mod 4 = 3",
        "cpu": a.cpu,
        "platform": platform.platform(),
        "python": platform.python_version(),
        "gomaxprocs": 1,
        "gomemlimit": os.getenv("GOMEMLIMIT"),
        "gogc": os.getenv("GOGC"),
        "pairs": a.pairs,
        "repeats": a.repeats,
        "warmups_per_launch": 1,
        "programs": {lang: digest(exe) for lang, exe in bins.items()},
        "raw_sha256": {f.stem: digest(f) for f in a.files},
        "cases": [],
    }
    cells = [(path, size) for path in a.files for size in a.pages]
    random.Random(20261216).shuffle(cells)
    print("fixture page bytes decoded_rows go_lookup_ns/query rust_lookup_ns/query")
    for i, (path, page) in enumerate(cells):
        row = trial(bins, path, page, a, i % 2)
        data["cases"].append(row)
        durations = [
            round(row["summary"][lang]["lookup_ns_per_query"]) for lang in bins
        ]
        print(path.stem, page, row["bytes"], row["decoded"], *durations, flush=True)
    with a.out.open("x") as out:
        json.dump(data, out, indent=2, allow_nan=False)
        out.write("\n")


if __name__ == "__main__":
    main()
