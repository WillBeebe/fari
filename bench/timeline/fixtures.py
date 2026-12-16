"""Generate deterministic synthetic Fari event tapes without personal records."""

import argparse
from pathlib import Path
from random import Random
from struct import Struct

ROW = Struct("<QQQd")
PROFILES = ("regular", "jitter", "repeat", "entropy")
SEED = 0x46415249


def generate(path, profile, count):
    # The jitter and repeat pairs consume identical random draws. Only the
    # confidence bits differ, isolating their contribution to compression.
    bits = Random(SEED).getrandbits
    t = 1_700_000_000_000_000_000
    buf = bytearray(8192 * ROW.size)
    pack = ROW.pack_into
    with path.open("xb") as file:
        for start in range(0, count, 8192):
            kind = PROFILES[start // 8192 % 4] if profile == "stress" else profile
            n = min(8192, count - start)
            for j in range(n):
                i = start + j
                if kind == "regular":
                    t += 10_000_000
                    obs, dec = (i // 31) % 257, (i // 89) % 31
                    conf = ((i // 16) % 33) / 32
                elif kind == "entropy":
                    t += bits(27)
                    obs, dec = bits(64), bits(64)
                    conf = bits(53) * 2.0**-53
                else:
                    # Multiple delta-of-delta windows, duplicate timestamps,
                    # long pauses and recurring state IDs.
                    shift = (6, 6, 6, 8, 8, 11, 13, 15)[bits(3)]
                    delta = 10_000_000 + bits(shift) - (1 << (shift - 1))
                    if i % 503 == 0:
                        delta = 0
                    elif i % 997 == 0:
                        delta += 1_000_000_000
                    t += delta
                    obs, dec = (i // 7) % 101, (i // 37) % 29
                    conf = bits(16) / 65536
                    if kind == "repeat":
                        conf = (0.875, 0.75, 1.0, -0.0)[(i // 256) % 4]
                pack(buf, j * ROW.size, t, obs, dec, conf)
            file.write(memoryview(buf)[: n * ROW.size])


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("directory", type=Path)
    p.add_argument("--rows", type=int, default=1 << 20)
    p.add_argument(
        "--stress", type=int, default=1 << 23, help="0 omits the mixed stress fixture"
    )
    args = p.parse_args()
    if not 1 <= args.rows <= 1 << 24 or not 0 <= args.stress <= 1 << 24:
        p.error("select 1 to 16,777,216 rows, or zero to omit stress")
    args.directory.mkdir(parents=True, exist_ok=True)
    for name in (*PROFILES, "stress"):
        n = args.stress if name == "stress" else args.rows
        if n:
            generate(args.directory / (name + ".raw"), name, n)
            print(name, n, flush=True)


if __name__ == "__main__":
    main()
