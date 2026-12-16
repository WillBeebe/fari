# Sensory timelines on Elora

See [selective recall](../../docs/gorilla.md) for indexed reads, the comparison with predecoded data and the FGI1 format.

The [listener experiment](../../docs/timeline.md) produced a stream of observations, decisions and confidence. These measurements separate the work of compressing a block in memory from the work of safely adding it to disk.

## One pinned CPU

Elora ran Linux on an AMD Ryzen 7 5700X. Each implementation used logical CPU 6, with `GOMAXPROCS=1`. Independent standard-library [Go](../../wire/timeline/codec.go) and [Rust](../../wire/timeline/codec.rs) implementations encoded identical bytes for all 23 archived blocks. Each recovered the original bytes from the other implementation. The codec benchmark measures new output buffers, excluding file access, hashing, raw conversion and validation passes before timing.

| Fixture and version | Raw bytes | Encoded bytes | Go encode / decode | Rust encode / decode |
| --- | ---: | ---: | ---: | ---: |
| Phase XI · v1 | 541,696 | 315,758 | 27.89 / 19.78 | 44.69 / 36.91 |
| Phase XI · v2 | 541,696 | 241,248 | 31.16 / 20.28 | 41.90 / 38.58 |
| Mixed stress · v1 | 268,435,456 | 91,859,259 | 52.49 / 30.03 | 69.40 / 56.67 |
| Mixed stress · v2 | 268,435,456 | 76,419,754 | 50.53 / 30.25 | 66.96 / 61.77 |

Speeds are millions of events per second, using median pass time. Alternating launch order, one warmup per launch, 48 measured passes per language on the 16,928 captured events in 736-row blocks and eight on 8,388,608 synthetic events in 4,096-row blocks. Each program verified all blocks before timing. The comparison harness cross-checked six of 2,048 mixed blocks plus aggregate sizes. All timing samples, quartiles and input and binary hashes are in [results](results).

The v2 timing change saved another 23.6% of the v1 archive. Each encoded beat averaged 14.25 bytes, down from 32 raw. Twenty-three storage frames add another 2,392 bytes. The same compression varies from 1.13× for high entropy to 48.30× on regular synthetic data with 1,024-event blocks.

In the mixed v2 run, peak resident memory was 1,193,632 KiB for Go and 526,412 KiB for Rust. With `GOMEMLIMIT=640MiB`, Go used 677,652 KiB, a 43.2% reduction at a 1.2% lower median encode rate. This is a soft target. RSS includes the entire benchmark process, input, decoded rows and verification buffers. It cannot be interpreted as memory per listener.

## The cost of a durable decision

The Go store benchmark used a real ext4 filesystem over LVM. Each eight-event batch took the seat lock or used the open stream's lock, appended a chained frame and waited for `fsync`. Times in milliseconds are medians of nine run means, 16 batches each, on warm files without competing writers.

| Prior events | Full read | Reopen and append | Read then append | Open stream |
| ---: | ---: | ---: | ---: | ---: |
| 736 | 0.043 | 1.009 | 1.390 | 1.002 |
| 65,536 | 3.234 | 4.451 | 7.758 | 1.014 |

The open stream verifies its initial prefix before timing. It uses 944 allocated bytes per batch at either history length and verifies the final head after timing. The other append paths verify the existing history on each call. All existing prefixes were compacted to blocks of up to 4,096. Long sequences of short blocks can cost more at restart. [Method and quartiles](results/durable.txt) · [Individual runs](results/durable-stream-raw.txt)

## Format

This is an adaptation of the [Gorilla paper](https://www.vldb.org/pvldb/vol8/p1816-teller.pdf) with its own wire format. Each canonical row has four little-endian 64-bit fields. Time ranges from zero to the maximum signed 64-bit nanosecond and never decreases. Observation and decision are unsigned words. Confidence is finite IEEE-754 binary64 in [0, 1], preserving the sign of zero.

* A block starts with a big-endian 16-bit count from 1 through 4,096. The bitstream is most significant bit first. The first row uses four literal 64-bit values. Zero bits pad the last byte.
* Time uses an unsigned 63-bit second-row delta. Subsequent rows use delta of delta. Zero uses a single zero bit. The other short forms use prefixes `10`, `110` and `1110` followed by the smallest fitting signed 7, 9 or 12 bits. The `1111` escape uses 64 signed bits in v1. In v2 it uses six bits for width minus one, followed by the minimum-width zigzag value.
* Each of the remaining three fields keeps its own XOR window. Zero difference takes one zero bit. Prefix `10` reuses a covering window if its width is at most 12 bits wider than the new significant interval. Otherwise `11` starts a new interval using six bits for leading zeroes, six for width minus one, and the significant bits. A zero difference leaves the window intact.
* The [store](../../wire/timeline/store.go) wraps a payload with four bytes of version, a big-endian 32-bit length, a 32-byte seat hash, a 32-byte previous digest and a trailing 32-byte SHA-256 over header and payload. New frames choose `FTM2` or `FTR1` raw when compression would tie or expand. Readers accept `FTM1` as well.

## Run it

From the checkout root on Linux, with a C compiler, Go, Rust, Python 3.11+, GNU time and the pinned modules available, choose a free logical CPU in your affinity mask. Use a disk-backed temporary directory for the store benchmark.

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faritime ./cmd/faritime
rustc --edition=2021 -O wire/timeline/codec.rs -o bin/faritime-rs
dest=$(mktemp -d)
python3 bench/timeline/fixtures.py "$dest"
python3 bench/timeline/compare.py --cpu 6 --go bin/faritime --rust bin/faritime-rs \
  --version 2 --blocks 4096 --out "$dest/stress.json" "$dest/stress.raw"
python3 bench/timeline/compare.py --cpu 6 --go bin/faritime --rust bin/faritime-rs \
  --version 2 --out "$dest/sweep.json" "$dest/regular.raw" "$dest/jitter.raw" \
  "$dest/repeat.raw" "$dest/entropy.raw"
GOMAXPROCS=1 taskset -c 6 go -C wire test -trimpath ./timeline -run '^$' \
  -bench '^BenchmarkStore$' -benchmem -benchtime=16x -count=9
python3 bench/timeline/dashboard.py "$dest/index.html"
```

The dashboard uses the checked-in aggregate reports. It embeds demonstration WAVs if `question.wav` and `reprise.wav` are beside the requested destination. Generate them using the [two-process example](../../docs/timeline.md). For v1 or for a soft Go memory target, repeat the comparison with `--version 1` or the desired environment setting and a fresh output name.

For the optional private archive benchmark set `XI` to the Phase XI directory and keep the numeric fixture in a private temporary directory. This benchmark concatenates each listener's records in sorted seat order on one elapsed clock. Each seat starts a separate block. The live store has an independent clock for each listener.

```sh
umask 077
python3 -B - "$XI" "$dest/phase11.raw" <<'PY'
from pathlib import Path
import sys
from fari.timeline import grouped, project_many

base = Path(sys.argv[1])
seats = grouped([base / "main/calls.sqlite", base / "revised/calls.sqlite"])
assert len(seats) == 23 and all(len(rows) == 92 for rows in seats.values())
with Path(sys.argv[2]).open("xb") as out:
    out.writelines(project_many(row for rows in seats.values() for row in rows))
PY
python3 bench/timeline/compare.py --cpu 6 --go bin/faritime --rust bin/faritime-rs \
  --version 2 --blocks 736 --exhaustive --pairs 6 --repeats 8 \
  --out "$dest/phase11.json" "$dest/phase11.raw"
```
