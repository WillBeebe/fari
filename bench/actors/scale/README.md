# Actor Scale Baseline (`v0` Caps, Unoptimized)

Baseline measurements of Fari's in-memory `actor.Mesh` (`wire/actor/mesh.go`) and disposable per-ticket Comlink circuit (`wire/link/pair.go`) under unchanged `limits.V0` caps (`Actors = 64`, `Tickets = 256`, `MailboxDepth = 32`), with a trivial echo handler (`scaleEchoHandler`, 4-nibble request payload `[1, 2, 3, 4]`).

**Host & toolchain:** Linux `x86_64`, Intel Xeon CPU @ 2.20 GHz (24 logical CPUs / 12 cores), Go `1.27.4` (`-mod=readonly`), benchmark source [`wire/actor/scale_bench_test.go`](../../../wire/actor/scale_bench_test.go). Raw outputs are saved in [`raw.txt`](raw.txt) and CPU profiles in [`cpuprofile.txt`](cpuprofile.txt).

## Reproduce

```sh
go -C wire test -mod=readonly -run xxx -bench ActorScale ./actor
go -C wire test -mod=readonly -run xxx -bench ActorScale ./actor -count=3
```

## Measured Per-Ticket Wall Time and Resource Peaks (`-count=3`)

`BenchmarkActorScale` runs complete end-to-end meshes (`NewMesh` -> `Spawn` -> `Send` + `Await` -> `Close`). Open file descriptors (`/proc/self/fd`) and live `/tmp/fari-*` temp directories are polled outside the timed loop on an untimed resource pass (`measureMeshResources`) so sampling never perturbs wall time.

| Actors | Tickets | Run 1 (`ms/ticket`) | Run 2 (`ms/ticket`) | Run 3 (`ms/ticket`) | Median (`ms/ticket`) | Mean (`ms/ticket`) | Peak FDs (total / delta) | Peak concurrent `/tmp/fari-*` | Cumulative temp dirs / mesh |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 8 | 64 | 8.812 | 8.866 | 15.74 | **8.866** | 11.139 | 57 / 48 | 9–10 | 64 |
| 8 | 256 | 13.03 | 8.746 | 9.630 | **9.630** | 10.469 | 57 / 48 | 9–10 | 256 |
| 64 | 64 | 5.957 | 5.870 | 8.220 | **5.957** | 6.682 | 341–371 / 332–362 | 57–64 | 64 |
| 64 | 256 | 4.083 | 4.056 | 7.180 | **4.083** | 5.106 | 385–390 / 376–381 | 65–66 | 256 |

- **Reference single-run command (`go -C wire test -mod=readonly -run xxx -bench ActorScale ./actor`):** `(8, 64) = 6.334 ms/ticket` (`57 / 48` FDs, `9` temp dirs), `(8, 256) = 5.581 ms/ticket` (`57 / 48` FDs, `11` temp dirs), `(64, 64) = 3.144 ms/ticket` (`347 / 338` FDs, `63` temp dirs), `(64, 256) = 4.031 ms/ticket` (`385 / 376` FDs, `65` temp dirs).
- **FD and temp-dir accounting:** Each concurrent `link.WithPairContext` holds **6 open socket FDs** (`2 * 3` Unix listener/client/accepted sockets) and **1** `/tmp/fari-*` directory, giving exact theoretical concurrency bounds of `8 * 6 = 48` delta FDs (`8` dirs) at 8 actors and `64 * 6 = 384` delta FDs (`64` dirs) at 64 actors (one earlier `-cpuprofile` run measured exact `384` delta FDs / `394` total FDs). Process-local `delta-fds` stays strictly `<= 6 * actors`; `/tmp/fari-*` is host-global, so concurrent tests writing `/tmp/fari-*` can occasionally add 1–3 transient entries.

## Where the Time Goes Per Ticket

Every single ticket in `wire/actor/mesh.go:235` enters `link.WithPairContext`, which spins up a brand-new socket directory, generates 5 fresh cryptographic identities (1 circuit issuer, 2 circuit handsets, 2 Nexum identities), mints 2 certificates, connects 2 local Comlink handsets, dials and answers a call, exchanges 2 signed Nexum frames, and tears down both handsets.

### 1. Timed Stage Breakdown (`BenchmarkActorScaleBreakdown`, 3 runs, sequential 1 ticket/op)

| Stage | Operations included | Run 1 (`ms`) | Run 2 (`ms`) | Run 3 (`ms`) | Median (`ms`) | Share of 5-stage sum |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| `temp_dir` | `os.MkdirTemp("/tmp", "fari-")` + `os.RemoveAll` | 0.178 | 0.159 | 0.134 | **0.159** | 0.6% |
| `key_generation` | 3x `circuit.NewIdentity` + 2x `circuit.Mint` + 2x `nex.NewIdentity` + 2x `Public` | 2.437 | 2.463 | 2.715 | **2.463** | 9.1% |
| `handset_connect` | 2x `handset.Connect` + `Dial`/`ring`/`answer` + 2x `phone.Close` | 12.898 | 13.631 | 14.006 | **13.631** | 50.5% |
| `signing` | SHA-256 binding + 2x `decision.New` + 2x (`decision.Sign` + `Graph.Merge` + JSON) | 1.202 | 1.205 | 1.125 | **1.202** | 4.5% |
| `transfer` | 2x (`phone.Act("say")` + `receive` + `Packet` JSON marshal) over open call | 9.518 | 9.372 | 9.921 | **9.518** | 35.3% |
| **5-stage sum** | | | | | **26.973** | **100.0%** |
| `full_pair_ticket` | Full sequential `link.WithPairContext` + 2x `pair.Send` + echo | 29.917 | 34.880 | 27.171 | **29.917** | — |

### 2. CPU Profile Evidence ([`cpuprofile.txt`](cpuprofile.txt))

Running `BenchmarkActorScale/actors=64/tickets=256` with `-benchtime=3s -cpuprofile` (`137.46s` samples across 24 CPUs, `1442.92%` CPU utilization, `2.333 ms/ticket` in that quiet run):

- **`circuit.State.validate` + `ed25519.Verify` (`48.84%` cum / `47.10%` cum):** `circuit.Packet.Verify` (`37.03%`) and `circuit.Credential.Verify` (`26.33%`) inside `handset.Phone` (`(*localLink).read` `35.20%`, `(*Phone).ActSubmission` `26.04%`, `link.pair` `21.29%`) consume nearly half of all CPU across worker and handset goroutines.
- **X25519 key agreement & generation (`25.00%` cum):** `crypto/ecdh.x25519ScalarMult` (`ECDH` `17.03%`, `NewPrivateKey` `8.16%`) inside `circuit.Open`/`dialLocal`/`connect`.
- **Transfer vs pair setup:** `link.pair` (`21.29%` cum), `link.transfer` (`20.10%` cum), and `link.connect` (`11.29%` cum) dominate; `full_pair_ticket` (`4.63s` samples) shows the same split (`circuit.State.validate` `49.46%`, `ed25519.Verify` `44.28%`, `x25519ScalarMult` `28.08%`, `Syscall6` `6.70%` flat).
- **Why 64 actors barely beats 8 actors:** All 24 hardware threads saturate on Ed25519/X25519 cryptography once ~8–12 actors run concurrently; going from 8 to 64 actors improves median wall time by ~2.2x under `-count=3` (`8.866 -> 4.083 ms/ticket`) while multiplying open FDs by ~8x (`48 -> 381`).

## Extrapolations (NOT Measured)

> **Warning:** Every figure below for `1,024` and `16,384` actors is an **extrapolation** from the `v0` `64`-actor measurements (`4.083 ms/ticket` `-count=3` median on 24 threads; `6` socket FDs and `1` `/tmp/fari-*` directory per active actor ticket). Current `limits.V0.Actors = 64` and `limits.V0.Tickets = 256` cap actual execution at 64 actors / 256 tickets.

| Scale target | Basis (1 ticket per actor, 1 round) | Extrapolated wall time (24 threads) | Extrapolated peak open FDs | Extrapolated concurrent `/tmp/fari-*` dirs | Bottleneck |
| ---: | --- | ---: | ---: | ---: | --- |
| **1,024 actors** | **EXTRAPOLATION** (`1,024` tickets x `4.083 ms/ticket`; `6 FDs` & `1 dir` / active actor) | **~4.18 s** | **~6,144 FDs** | **~1,024** (`2,048` sockets) | Exceeds default `ulimit -n = 1024`–`4096` |
| **16,384 actors** | **EXTRAPOLATION** (`16,384` tickets x `4.083 ms/ticket`; `6 FDs` & `1 dir` / active actor) | **~66.9 s** | **~98,304 FDs** | **~16,384** (`32,768` sockets) | Exceeds default `30s` actor timeout and OS FD limits |
| **16,384 actors @ 65,536 `v1` tickets** | **EXTRAPOLATION** (`65,536` tickets x `4.083 ms/ticket`) | **~267.6 s (~4.5 min)** | **~98,304 FDs** | **~16,384** (`65,536` dirs created total) | CPU-bound Ed25519/X25519 + handset/tmpdir churn |

## Shared Handset Sessions (`v1`, Measured)

`NewMeshV1` (`wire/actor/mesh.go`) shares a lazy, bounded `link.PairPool` (`wire/link/pool.go`) of `S = min(max(GOMAXPROCS*2, 8), 64)` (`48` on this 24-CPU host) independent local Comlink handset pairs across tickets while keeping `NewMesh` (`v0`) unchanged (disposable `link.WithPairContext` per ticket).

- **Why multiple `MaxCalls=1` handset pairs instead of many calls on one handset:** Pinned `comlink/internal/handset` holds per-`Phone` `p.mu` during `circuit.Seal`, `circuit.Apply`, and `circuit.Unseal` (`handset.go:683–732, 864–990`) and enforces `handset.MaxCallsLimit = 128` (`handset.go:33`). Using `48` independent `MaxCalls=1` handset pairs eliminates `p.mu` contention without modifying Comlink, holds `48 * 6 = 288` delta FDs, and shares a single `/tmp/fari-pool-*` socket directory (removed on `Close`).
- **Per-ticket cryptographic isolation & non-blocking handlers:** Every ticket still runs a fresh, independently signed `fari/stream/v1` two-turn `link.NewDialogueV1` bound to `sha256("fari/actor/2\x00" + digest + "\x00" + from + "\x00" + to + "\x00" + ticket)` (matching migrated listeners in `wire/actor/worker.go` and `migration.go`), with both signatures verified on both endpoints and unique 64-hex `Request`/`Response` IDs and roots. The handset lane is held only during the `Act("say")` + `receive` relay and released while the actor handler executes, so all pool handlers may block concurrently without deadlock.

Raw outputs are saved in [`v1_raw.txt`](v1_raw.txt). Host FD limit: `ulimit -Sn = ulimit -Hn = 131072`.

### Reproduce (`v1`)

```sh
FARI_SCALE_TEST=1 go -C wire test -mod=readonly -v -count=1 -timeout=5m ./actor -run TestMeshV1TenThousandActorBar
go -C wire test -mod=readonly -run xxx -bench BenchmarkActorScaleV1 -benchtime=1x -count=3 -timeout=10m ./actor
```

### Measured End-to-End `v1` Pool Rounds (`-benchtime=1x -count=3`)

Each iteration runs `NewMeshV1` -> `Spawn("conductor")` + `SpawnPool("choir", pool)` -> `SendGroup` -> `AwaitAll` (verifying count, ascending member index, ticket, payload, `Seq == 1/2`, `ReplyTo`, and unique 64-hex `Request`/`Response` IDs and roots for every reply) -> `Close`.

| Total actors (pool size) | Run 1 (`s/round`) | Run 2 (`s/round`) | Run 3 (`s/round`) | Median (`s/round`) | Median (`ms/ticket`) | Lanes dialed / reused | Peak FDs (total / delta) | Peak `/tmp/fari-*` |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **64** (`63` pool) | 0.1790 | 0.1709 | 0.1959 | **0.1790** | 2.841 | 48 / 78 | 297 / 288 | 1 |
| **1,024** (`1,023` pool) | 0.8487 | 0.9026 | 0.9497 | **0.9026** | 0.8823 | 48 / 1,998 | 297 / 288 | 1 |
| **10,001** (`10,000` pool) | 6.799 | 9.292 | 10.58 | **9.292** | 0.9292 | 48 / 19,952 | 297 / 288 | 1 |
| **16,384** (`16,383` pool) | 16.52 | 17.28 | 16.59 | **16.59** | 1.013 | 48 / 32,718 | 297 / 288 | 1 |

- **10,000-actor 30 s bar:** **PASS.** Standalone `TestMeshV1TenThousandActorBar` completed in **6.55 s** (8.81 s on an earlier run under concurrent swarm load); `BenchmarkActorScaleV1` completed in **6.80–10.58 s** (median **9.29 s**), ~3.2–4.6× faster than the 30 s bar, with all 10,000 replies verified.
- **FD and temp-dir reduction at 16,384 actors:** Peak open files stay flat at **297 total / 288 delta** (0.23% of this host's `131,072` `ulimit -n`, and ~341× below the `v0` extrapolation of ~98,304 FDs), with **1** temporary socket directory (`0` left behind after `Close`).
