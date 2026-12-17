# Threads and thread pools

By default, every `spawn` in an [actor program](actors.md) has its own serial worker and processes its FIFO mailbox one message at a time. Two declarations add explicit concurrency control without adding locks, shared mutable memory or new C ABI entry points:

- **Named thread pools** (`pool NAME threads N`) cap concurrency across a group of actors (or an entire `fari 2` indexed actor pool). Each serial actor placed `in POOL` still keeps its strict FIFO mailbox and private `previous` word.
- **Multithreaded actors** (`spawn NAME [as ROLE] threads N`) dispatch up to `N` concurrent handlers for requests sent to one recipient from its shared bounded queue.

See [examples/pool.fari](../examples/pool.fari) for a runnable example combining both.

```fari
fari 1
pool stage threads 2

spawn caller in stage
spawn worker_a as singer in stage
spawn worker_b as singer in stage
spawn echoes as mirror threads 4
```

In `fari 2`, the same clauses also attach to indexed actor pools so thousands of members can share a small bounded set of worker threads:

```fari
fari 2
pool stage threads 16

spawn caller in stage
spawn choir[1000] as singer in stage
```

## Syntax and bounds

| Form | Meaning |
| --- | --- |
| `pool stage threads 2` | Create a fixed-size worker pool (`1–64` in `fari 1`; `1–16,384` in `fari 2`). Declare pools before any `spawn` (in either order with `supervisor`). |
| `spawn worker_a as singer in stage` | Run `worker_a` on the `stage` pool while keeping serial FIFO execution (`threads 1`). |
| `spawn echoes as mirror threads 4` | Run `echoes` with 4 concurrent worker threads in its own pool. |
| `spawn chorus as mirror threads 2 in stage` | Allow up to 2 concurrent `chorus` requests sharing `stage`'s threads. |
| `spawn choir[100] as singer in stage` | (`fari 2`) Run 100 indexed serial actors sharing `stage`'s threads. Add `threads N` (before `in stage`) to allow up to `N` concurrent handlers per member. |

Optional clauses on `spawn` follow the order `spawn NAME [as ROLE] [threads N] [in POOL] [under SUPERVISOR]` (and `spawn NAME[COUNT] ...` in `fari 2`).

* Thread-pool, supervisor, actor and (`fari 2`) actor-pool names share one flat namespace (`^[a-z][a-z0-9_]{0,63}$`). In `fari 2`, reserved keywords cannot be used as thread-pool names.
* Total worker threads across all named pools and unpooled actors cannot exceed **64** in `fari 1` or **16,384** in `fari 2`. Many actors may share a single small pool (for example, 64 actors in `pool tiny threads 2` in `fari 1`, or 16,384 indexed pool members in `pool stage threads 16` in `fari 2`).
* An actor's `threads` count cannot exceed the size of the pool it joins. For an unpooled `fari 2` actor pool `spawn NAME[COUNT] threads N`, all `COUNT × N` threads count against the 16,384-thread bound.
* `pool` and `threads` remain contextual: stream programs may still name a frame `pool = a <say><01>`, and actor tickets or bindings may still be named `pool` or `threads` (and `in` in `fari 1`; in `fari 2`, `in` is a reserved keyword).

## Determinism and safety

* **No shared mutable state.** If any actor (or actor pool) with `threads > 1` uses role `R`, `faric` rejects any handler for `R` that reads `previous` (including inside `fari 2` compound handler conditions). The runtime also leaves `Incoming.Previous` empty for `threads > 1`. Immutable sensory snapshots (`$observation`, `$decision`, `if confident`) and `fari 2` `index` remain allowed and race-free.
* **No pool-induced deadlock.** Because handlers cannot send or `await` other actors, and every top-level `send` is nonblocking into a statically checked mailbox (32 slots per recipient in `fari 1`; 512 in `fari 2`), even a 1-thread pool cannot deadlock across the maximum actor count.
* **Dual-target parity.** Each ticket still carries a signed Nexum exchange over Comlink, and `Script.Await` records results in explicit `await` order. In `fari 1`, Go and Rust continue to match exchange for exchange. (`fari 2` actor programs currently target Go via `-target go`; the Rust actor target still emits a `compile_error!` stub.)
* **Supervision and durability.** Serial actors (`threads 1`) placed `in POOL` work with `under SUPERVISOR`, `-mailbox DIR`, `pause`, `resume` and `migrate`. Multithreaded actors (`threads > 1`) cannot be supervised (compile error) and cannot run with `-mailbox DIR` (runtime error), because supervision and durable mailboxes assume single-writer head-of-line ownership.

## Runtime mapping

`faric` emits existing `Control` calls (`pool`, `assign`, `threads`) prior to `Spawn` (or `SpawnPool` in `fari 2`), so the checked `FariActorControl` C ABI in `wire/cmd/farirt` and `wire/compiler/actors.rs` remain unchanged. Programs that do not declare a thread pool or `threads > 1` emit identical code to before.

In `wire/actor`, unpooled serial actors run on on-demand goroutines so large `fari 2` actor pools do not hold idle workers. Each named pool (and each unpooled actor with `threads > 1`) spawns worker goroutines lazily up to its configured `size` as runnable work arrives, pulling runnable actors from a FIFO ready queue (round-robin fairness across actors, strict FIFO per actor when `threads == 1`, and immediate wake-up or worker launch when `threads > 1` and more requests are queued). On the Go runtime, worker goroutines are multiplexed onto OS threads by Go's scheduler (`GOMAXPROCS`) rather than pinned with `runtime.LockOSThread`, giving multi-core execution without holding idle OS threads. `Mesh.Close()` cancels in-flight exchanges, synchronously drains queued futures with the mesh cancellation error, and joins every worker before returning.

Stateless Go library output (`faric go -package`) still accepts stream programs only and rejects actor programs (including pooled ones).
