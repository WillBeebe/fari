# Gorilla memory and loops

A listener can open a named memory, revisit a phrase and stop as soon as a choice deserves another hearing. Here is [first_doubt.fari](../examples/first_doubt.fari).

```fari
fari 1
memory sensory
    codec gorilla
    retain 4096
    persist
end

for observation decision in sensory last 32
    heard = a <say> $observation
    choice = b <echo> $decision @heard
    if recalled $heard $choice 0.75
        agree = a <refer><01> @choice
    else
        ask = a <which> @choice
        break
    end
end
```

Each iteration sends two fresh frames over Comlink. A question stops the loop. A choice can prompt a question because the latest decision changed or because its confidence fell below the threshold. A remembered payload has no authority to cite a receipt from an older conversation.

## Start with an empty directory

Use the [build prerequisites](source.md). The first program learns three examples with `repeat 3`. Its second invocation replays those examples from the same memory.

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
go -C wire build -mod=readonly -trimpath -o ../bin/faritime ./cmd/faritime
root=$(mktemp -d)
bin/faric run examples/afterimage.fari -memory "$root" -seat demo
bin/faric run examples/afterimage.fari -memory "$root" -seat demo -plan
bin/faric run examples/first_doubt.fari -memory "$root" -seat demo -plan
bin/faritime inspect -memory "$root/sensory" -seat demo
```

* Declare one memory after the header and optional input. `memory sensory` selects `ROOT/sensory/SEAT.ftm`. Keep the root private. Existing programs without a declaration continue to use `ROOT/SEAT.ftm`.
* The declaration requires `codec gorilla`, `retain N` (1–1,048,576 events) and `persist`. Optional `page N` sets the maximum rows per new compressed page from 1 to 4,096. The default is 16. A change to page size affects later writes. Retention limits the visible suffix while preserving the file's complete history.
* `repeat N` runs exactly N iterations unless interrupted. `for seen choice in sensory last N` visits up to N retained pairs, oldest first, and does nothing on an empty history. Both counts are literal integers from 1 to 256. The compiler checks a conservative budget of 256 executable instructions across expanded bodies, counting both branches. Nesting multiplies the cost. The [source limits](source.md) also apply.
* `break` exits the innermost loop. Finish open streams before entering, leaving or breaking from a loop. Names created in an iteration stay local. A loop may cite an outer receipt but can only clarify a question created within that iteration. Register HTTP routes outside loops.
* `remember` proposes a write. Every read in the program sees the same committed snapshot. The dual runner compares both native programs' plans and commits the agreed writes once against the starting head. A stale writer fails. `-plan` shows the memory name, page size, retention, committed event count and rows decoded without committing.
* The new language operations compile to native Go and Rust control flow. Both targets use the existing shared Go runtime for persistent storage. The standalone Go and Rust index benchmarks below use independent implementations.

## How much did the listeners decode?

The [replay](../bench/timeline/listen.py) read each of 23 archived timelines on the Mac, created a separate private indexed frame of 1,088 events for each listener, and compared every exported byte with its source. It ran both generated programs with writes disabled and checked their frames against an independent full-history calculation. The observations came from [generated sights and sounds](timeline.md). The 0.75 rule tests the estimated prior reliability of the selected perception route. It is an explicit program rule.

| Program | Decisions checked per target | Agreed | Asked | Rows decoded per target |
| --- | ---: | ---: | ---: | ---: |
| [Last eight](../examples/listen_back.fari) | 184 | 175 | 9 | 368 |
| [First doubt in last 32](../examples/first_doubt.fari) | 626 | 621 | 5 | 688 |

The eight-beat pass decoded one 16-row page per listener, 1.47% of 25,024 rows. The second program could have made 736 checks. Five listeners encountered a question, saving 110 iterations. Both runs use the same history, so their decisions can overlap. The counts in [the report](../bench/timeline/results/loop-replay.json) describe agreement with program rules. They do not score musical accuracy or voluntary behavior.

The indexed files used 589,818 bytes including framing. The original private timelines used 479,020. Indexes trade space for selective reads. Initial conversion and full verification decode everything. Ordinary indexed reads still read and hash the chain and validate directories at open. Only requested pages are decompressed. A reader caches its last page and does not materialize the rest of a loop after a break.

To rerun with a private directory of existing `.ftm` timelines, set `SOURCE` to that directory. The demonstration supports up to 4,096 events per source file. The destination must be new. It prints aggregate counts and leaves the private copies at the requested location.

```sh
work=$(mktemp -d)
bin/faric build -o "$work/listen_back" examples/listen_back.fari
bin/faric build -o "$work/first_doubt" examples/first_doubt.fari
go -C wire build -o "$work/faritime" ./cmd/faritime
python3 bench/timeline/listen.py --source "$SOURCE" --bin "$work" --out "$work/eight"
python3 bench/timeline/listen.py --source "$SOURCE" --bin "$work" --out "$work/early" --first-doubt
```

## What a query costs

These are medians in microseconds for **256 queries** at 16 events per page. Both paths start with the same open, in-memory index. The full path pays for one full decode plus the same indexed searches. The hot path already has every decoded row resident. File access, opening the index, transport, hashing the journal and building pages are outside those three timings.

| Input | Language | Selective | Full + searches | Already decoded | Open separately |
| --- | --- | ---: | ---: | ---: | ---: |
| Mac · 25,024 archived events | Go | 147.8 | 1,099.8 | 17.4 | 28.8 |
| Mac · 25,024 archived events | Rust | 76.0 | 545.7 | 9.3 | 21.8 |
| Elora · 1,048,576 synthetic mixed events | Go | 169.8 | 43,280.9 | 87.6 | 2,241.8 |
| Elora · 1,048,576 synthetic mixed events | Rust | 171.3 | 31,216.2 | 91.0 | 1,547.7 |

On this Mac the 16-row index cost about 5.2% more space than 4,096-row pages. The selective path still led at 128 rows per page and fell behind at 256. Tiny pages suit sparse recall. A fully decoded working set wins for repeated dense searches when RAM permits. On Elora the 16-row high-entropy fixture expanded from 2,097,152 to 2,472,407 bytes.

The Mac used an unpinned Apple M4 with 48 timed passes per backend. Elora used one pinned Ryzen 7 5700X logical CPU with eight passes. The hosts used different inputs. All archived listener data remained on the Mac for this comparison. Both hosts alternated execution order and used one warmup per launch. Each case samples rows with SplitMix64(k) modulo the row count, flipping the high bit of every fourth key. Every case had 192 hits. A fixed-stride pilot was discarded because it aligned with repeating signal patterns. Packed bytes and counters agreed in all 35 final cases.

[Mac samples](../bench/timeline/results/seek-mac.json) · [Elora samples](../bench/timeline/results/seek-elora.json) · [Comparison harness](../bench/timeline/seek.py)

```sh
rustc --edition=2021 -O wire/timeline/codec.rs -o bin/faritime-rs
dest=$(mktemp -d)
python3 bench/timeline/fixtures.py "$dest" --rows 65536 --stress 1048576
python3 bench/timeline/fixtures.py "$dest/small" --rows 25024 --stress 0
cp "$dest/small/jitter.raw" "$dest/jitter25k.raw"
python3 bench/timeline/seek.py --cpu 6 --go bin/faritime --rust bin/faritime-rs \
  --out "$dest/result.json" "$dest/jitter25k.raw" "$dest/repeat.raw" \
  "$dest/entropy.raw" "$dest/stress.raw"
python3 bench/timeline/seek_dashboard.py "$dest/seek.html"
```

Choose an available logical CPU on Linux. Omit `--cpu` on macOS. The offline dashboard reads the checked-in reports. For the private fixture, use the [Phase XI fixture recipe](../bench/timeline/README.md), adding the 44-wave journal as the last argument to `grouped`. Each listener has 136 exchanges. Use `--pairs 6 --repeats 8`.

## Format and validation

`faritime pack RAWFILE PAGESIZE` produces an FGI1 index. A 16-byte header has the magic, row count, page size and page count. Each sorted eight-byte entry contains a 32-bit observation fingerprint and insertion position. An absolute offset directory includes a final end offset. Metadata integers are little-endian. Payloads use independent [Gorilla v2](../bench/timeline/README.md) pages. The newest candidate must match the full observation. Fingerprint collisions can cause extra page reads.

`faritime append -page 16 -memory DIR -seat NAME -head DIGEST` appends up to 4,096 canonical rows from stdin. The FTG1 frame contains the first and last timestamps followed by FGI1, all covered by the existing seat and predecessor digest chain. Older FTM1, FTM2 and FTR1 frames remain readable. They require full decoding on open and count toward `Decoded`. A full `inspect` or `export` also checks all page contents, ordering and fingerprint entries. A raw FGI1 file alone provides no integrity guarantee. The [private store's trust and recovery limits](timeline.md) still apply.
