# 07 · Earning work

An effect records that something can happen. A resource summary records how many times, how much can remain live, and why the work ends. A type system that tracks only the former can authorize an endless succession of individually valid updates.

## Resource algebra

For every normal and exceptional exit, summarize a block by `(C, Δ, P, D)`. All coordinates have distinct units. C contains cumulative counts, Δ the signed change in live resources, P the peak **additional** live resources above entry including zero and the exit, and D an upper bound on the longest internally enabled dependency chain. Track queue slots per recipient or a proven safe summary, rather than one global queue count. Legal transitions also require a precondition on live resources, supplied by the ownership context.

```text
sequence a then b
    C = Ca + Cb
    Δ = Δa + Δb
    P = max(Pa, Δa + Pb)
    D = Da + Db

exclusive branches from a common entry
    C = max(Ca,Cb)       P = max(Pa,Pb)       D = max(Da,Db)
    Δ = same for matching exact obligations, otherwise a safe interval hull

parallel independent children
    C = Ca + Cb          P ≤ Pa + Pb          Δ = Δa + Δb
    D = max(Da,Db) plus spawn and join steps for the abstract dependency graph
```

All operations are componentwise. Use the upper endpoint of Δ in the peak formula and the lower endpoint to prove sufficient live resources. Include work of the condition before the choice. A failure exit bypasses the rest of a sequence and pays its cleanup. Distinct quotas do not cancel each other. A byte saved cannot buy another ticket. D is logical dependency depth. Worker contention, transport delay and elapsed time require separate host limits.

For an exact loop of n identical iterations, cumulative work is nC, net change nΔ and for n positive the peak is `P + max(0,(n−1)Δ)`. For zero iterations all are zero. For early exit take the worst reachable prefix and the breaking step. A bounded map over a Window uses its maximum even if today's page is empty. Parallel children must split linear context, share only reusable inputs and join all obligations. Multiple operations retaining a shared buffer charge it once only with a proved common owner and lifetime.

**Example.** Allocate 48 KiB, release 32 KiB, allocate 40 KiB, release 56 KiB. The net is zero. Peak additional memory is 56 KiB. Cumulative allocated bytes are 88 KiB. A profile restricting peak memory to 64 KiB accepts this trace. One restricting total allocation to 64 KiB rejects it. A loop leaking one KiB per iteration never gets a zero-net summary.

Summaries may contain nonnegative polynomials, max and finite summations over bounded extents in the cost language. Evaluate with conservative interval arithmetic on closed limits and saturate at cap+1. Use exact signed calculations for live changes before conservative widening. Never feed arbitrary polynomial equality into type unification. Higher-order signatures can carry a symbolic callback cost variable. Each application substitutes a checked finite summary. A worker pool caps concurrency only where the scheduler enforces that cap.

## A causal constraint on reactive programs

Define a reaction as the transitive work enabled by one genuine external input. This includes scheduled callbacks, observer notifications, cache misses, retries, measurement, completions and cancellation work. A source can be unbounded in time. Each admitted input must have a finite bound, and the front of the pipeline must enforce a bounded backlog.

1. Give every admissible input a declared root class and maximum fan-out. Attach, changed subscribed fields, explicit intent and actual surface loss qualify. A render, revision counter, eviction, timer read or returned result is not a fresh root just because it arrived through a callback.
2. Link component and adapter summaries. Form the directed graph of what can enable what **within one reaction**, including effect-to-observation edges. Distinguish the data graph, the graph of possible domain states and the activation graph. Only the last one must terminate between external inputs.
3. Expand finite repetition symbolically with a decreasing natural index. For every internally enabled edge require a lower rank in the expanded schedule. Reject residual strongly connected components with cycles, unknown effects, unbounded fan-out or a completion that restores its own allowance. External roots must have no internal producers. A child inherits its parent's remaining allowance.
4. Compute total work and peak outstanding work. A fork partitions an allowance. A join transfers or discards the remainder. It cannot reissue copies. Check both sides of transitions and multiply nested window limits. An asynchronous command must have cancellation and an enforceable deadline. Terminal callbacks consume the remaining charge.
5. Attach the checked projection, invalidation keys, finite command table, causality witnesses and target maxima to the interface. A host with incompatible semantics must refuse the enhanced path.

**Termination argument.** A bounded number of children with strictly smaller rank gives a finite tree by induction. Sharing can reduce work. A finite input trace gives a finite union of such trees. Under a host that services or cancels each outstanding step by its deadline, the presentation reaches quiescence. A continuously busy source needs separate backpressure. The proof does not imply a particular frame time or the absence of driver faults.

## Nested and overlapping projections

```text
                    Task 42, revision r
                              │
                       classify once
                    ╱         │        ╲
           nested badge   count delta   private cue
                    ╲         ╱              │
                    visible surface     audio listener
```

Pure, total nodes under compatible control paths may be shared when their operation, parameter values, input identity, revision, authority, label and generation agree. Place each shared node once in dependency order. Preserve all materialized output occurrences. A shared label string rendered in 40 rows can cost one computation and 40 bindings. A shared fact in two windows may earn two separate commits. A diamond is not permission to memoize effects.

A changed task can update both projections atomically. If the visible result is identical to the last committed output, the surface earns zero commits. A burst A→B→A before a tick also earns zero when A is still displayed. With overlapping layers, include uncovered old bounds, new bounds and underlying content in the damage region. Compare against one consistent snapshot. At most one pending callback and one commit per allowed tick per visible surface. Supersede whole snapshots or compose valid adjacent patches. Never discard the middle of a dependent patch chain.

A hidden surface may retain one bounded dirty marker. Detach cancels its work and invalidates the generation. Recheck lifetime and actual damage before committing. A host loss can require repaint of unchanged data. No idle polling to establish absence of work. A finite animation consumes an explicit trigger with both absolute deadline and sample cap. Stop at the first limit. A descendant cannot restart it. The compact host may forbid animation entirely.

**Different clocks imply different types.** A replaceable `Snapshot<S,R,T>` may be coalesced by revision inside S. A `Patch<S,From,To,T>` composes only with the matching next base. An `Event<S,I,T>` has identity and order. A live cue may be skipped under an explicit loss policy. A recording sink must preserve ordering and offsets or expose an incomplete history. No conversion from a coalesced snapshot stream to a complete event history. Replaying a recording produces observations, never fresh live commands.

## Failure examples for the type checker

| Graph | Rejection |
| --- | --- |
| Parent measures child, child resizes parent, parent measures again | Feedback across components even if both components individually terminate |
| Eviction triggers load, response inserts, insertion evicts | Delaying the response does not discharge the cycle |
| Last sample emits a child intent that restarts the animation | Spending a parent budget cannot create an external root |
| 32 sections each mount 32 rows under an 80-row profile | 1,024 materializations exceed the cap, even with one shared dataset |
| A new window attaches to an existing private computation under a different audience | Reuse would bypass the authority and label check |

The compiler enforces causal eligibility and upper bounds. The adapter decides actual visibility and damage. The running host must demonstrate prompt input handling, quiescence and release of resources. These three checks have different witnesses.
