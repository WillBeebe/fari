# Threads and thread pools

Each `spawn` in an [actor program](actors.md) processes its mailbox in FIFO order, one request at a time by default. Only runnable work needs a worker. Two declarations control concurrency.

- **Named thread pools** (`pool NAME threads N`) cap concurrency across a group of actors (or an entire `fari 2` indexed actor pool). Each serial actor placed `in POOL` still keeps its strict FIFO mailbox and private `previous` word.
- **Multithreaded actors** (`spawn NAME [as ROLE] threads N`) dispatch up to `N` concurrent handlers for requests sent to one recipient from its shared bounded queue.

See [examples/pool.fari](../examples/pool.fari) for a runnable example combining both. All Fari 2 scheduling rules and bounds below also apply to [Fari 3](fari3.md). Try [eight actors on two workers](../examples/fari3/choir.fari) with six-bit replies.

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
| `pool stage threads 2` | Set a shared concurrency limit (`1–64` in `fari 1`; `1–16,384` in `fari 2`). Declare pools before any `spawn` (in either order with `supervisor`). |
| `spawn worker_a as singer in stage` | Run `worker_a` on the `stage` pool while keeping serial FIFO execution (`threads 1`). |
| `spawn echoes as mirror threads 4` | Allow up to 4 concurrent handlers for `echoes` without a named pool. |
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
* **Trace order.** Each ticket carries a signed Nexum exchange over Comlink. `Script.Await` records results in explicit `await` order. The default runner compares Go and Rust traces for Fari 1 actors. Fari 2 actors require `-target go`.
* **Supervision and durability.** Serial actors (`threads 1`) placed `in POOL` work with `under SUPERVISOR`, `-mailbox DIR`, `pause`, `resume` and `migrate`. Multithreaded actors (`threads > 1`) cannot be supervised (compile error) and cannot run with `-mailbox DIR` (runtime error), because supervision and durable mailboxes assume single-writer head-of-line ownership.

## Runtime mapping

`faric` emits `Control` calls (`pool`, `assign`, `threads`) before `Spawn` or `SpawnPool`. The [actor mesh](../wire/actor/mesh.go) and [Go worker pool](../wire/threadpool) use the same [scheduler implementation](../wire/internal/schedule), each with its own admission rules, queue and cancellation scope.

Unpooled actors share a scheduler within the mesh. Each recipient has a FIFO queue and a concurrency limit. A named pool adds its own shared cap. The scheduler takes a job from the next ready queue and puts the queue back at the end if it has more work and a free slot. Serial handlers finish before their next request starts. With `threads N`, completion order can vary.

Go starts worker goroutines on demand. They exit when no queues are ready. A `threads` declaration sets a concurrency budget without pinning OS threads. `Mesh.Close` cancels exchanges, drains pending requests and waits for workers. Stateless `faric go -package` output excludes actors.

## Using a pool from Go

Import `github.com/WillBeebe/fari/wire/threadpool`. `threadpool.NewPool(ctx, workers, queueSize)` accepts 1–64 workers and 1–4,096 waiting jobs. `Submit` allows parallel execution. `SubmitKey(key, fn)` serializes tasks with the same nonempty key in submission order, useful for preserving a stream’s turn order. Different keys may run concurrently. Admission returns `ErrPoolFull` when the waiting queue is full.

Each future supports one `Await(ctx)`. Canceling that wait cancels the task’s context. `Close` stops admission, cancels running jobs, resolves queued futures and waits for workers to exit. Tasks should honor context cancellation promptly.
