# Fari 2 Hedges

A **hedge** asks a pool of voices the same question, waits up to a bounded deadline, scores the replies with a judge, and lets a deterministic Fari policy table decide whether to grant an answer, refine one or more leaders deeper in the beam, escalate to stronger voices on a ladder, or hand back to the caller via `recourse`.

Fari keeps **bytes**, **meaning**, and **authority** separate:

- **Voices** answer in read-only concurrent rounds over `fari/stream/v1`. Late stragglers and non-fatal voice errors are omitted from the round without crashing the hedge.
- **The judge** is a separate author returning bounded whole-percent marks (`0..100`). Its marks are signed data, not control flow.
- **The Fari policy** (`screen` / `triage` or a compiled `hedge` match table) rules deterministically using static thresholds, beam width, and depth limits checked before the first send.

## Choosing an integration path

| Path | When to use it | Key files / commands |
| --- | --- | --- |
| **1. Pure policy library** (`faric go -package`) | You want stdlib-only Go `Screen` / `Triage` functions with zero runtime dependencies. | [examples/fari2/hedge_policy.fari](../examples/fari2/hedge_policy.fari), [wire/hedge/policy_gen.go](../wire/hedge/policy_gen.go) |
| **2. `wire/hedge` Go driver** | You want a Go library driving beam-search rounds directly over `link.PairPool.Exchange` with `Voice` and `Judge` interfaces, parent/judge receipt bindings, and `TreeRoot`. | [wire/hedge/hedge.go](../wire/hedge/hedge.go), [wire/hedge/codec.go](../wire/hedge/codec.go), [wire/hedge/budget.go](../wire/hedge/budget.go), [wire/hedge/marks.go](../wire/hedge/marks.go) |
| **3. Compiled `ladder` + `hedge` actor program** | You want a `.fari` actor program orchestrating pools, `when ROLE receives ... host` callbacks (or scripted handlers), and beam rulings natively. | [examples/fari2/hedge_host.fari](../examples/fari2/hedge_host.fari), [examples/fari2/hedge_scripted.fari](../examples/fari2/hedge_scripted.fari) |

## The contract

| Form | Meaning |
| --- | --- |
| `when voice receives <say> host` | Declares a blockless host-answered role (`<say>` or `<teach>`) under `fari 2`. Emits `s.Control("host", role, kind, 0)` and routes deliveries to `actor.HostFunc(ctx, in)` passed via `actor.ExecuteV1WithHosts` / `ExecuteV1WithHostsContext`. Fails closed before the first send if any declared `"role/kind"` slot is unset. |
| `ladder choir voices, elders` | Declares a flat escalation ladder of 1 or more non-duplicate declared actor pools (`spawn NAME[N]`). All rungs stay flat up front; no actor ever spawns sub-actors. |
| `hedge solve(q) [keep K] depth D` ... `end` | Declares a bounded beam-search hedge with beam width `K >= 1` (default `1`) and maximum depth `D >= 1`. Callable at top level as `ans = solve("...")` or bare `solve("...")`. |
| `round = send conductor to choir <say> $q` | Inside `hedge`, dispatches the round's payload from singleton `conductor` to the current rung pool of `ladder`. |
| `takes = tally round [within 5s]` | Collects verified replies in ascending member-index order before the optional `within` deadline, canceling stragglers and omitting handler errors/timeouts. Propagates uncatchable wire/signature/transport faults immediately. |
| `marks = judge [by ACTOR] takes [floor 40%]` | Scores a non-empty `takes` slice via `ACTOR` (default `judge`, requiring a `<say>` handler) and filters out takes with `sound < floor` in the runtime (`EvalHedgeMarks`), ignoring any judge-supplied survivor count. Zero-reply rounds skip calling the judge (`ZeroHedgeMarks`). |
| `match survivors marks \| nobody marks \| done marks \| lead marks` | Evaluates round-local rulings against plain `survivors` and `0..100%` metrics (`nobody`, `done`, `lead`), ending with a mandatory `_ \| _ \| _ \| _ -> ...` catch-all row. |
| `grant top marks` / `defer top marks` / `defer leaders marks` / `escalate` / `deny` | Round-local verdicts: `grant top` stops at the current depth level (multi-grant tie-break: highest `sound`, lowest `RoundID`); `defer top` nominates the top survivor; `defer leaders` nominates up to `keep` survivors; `escalate` moves to `tier + 1` on `ladder` (failing closed on exhaustion); `deny` drops the round's candidates. |
| `recourse [as why] ... end` | Runs when a hedge exhausts its ladder/frontier, completes depth `D` with `defer` fallback disabled/absent, or hits a judge handler/marks error. Uncatchable wire, signature, transport, and parent context errors bypass `recourse` and fail immediately. |

All new hedge vocabulary words (`host`, `ladder`, `hedge`, `judge`, `keep`, `floor`, `survivors`, `nobody`, `done`, `lead`, `top`, `leaders`) remain **contextual** under `fari 2`, preserving the frozen 98-keyword `fari2Reserved` set and full `fari 1` compatibility.

## Static budgets and wire limits

Worst-case rounds for beam width `K = keep` and depth `D = depth` grow linearly instead of exponentially:

```text
beamRounds(K, D) = 1 + K * (D - 1)
```

All arithmetic is checked with overflow-safe `uint64` (`math/bits`) at compile time (`wire/compiler/hedge.go`) and pre-run reservation (`hedge.ReserveBudget` in `wire/hedge/budget.go`):

- **Actors (`limits.V1.Actors = 16,384`):** Sum of singleton actors and pool sizes must stay `<= 16,384` (and `2 + sum(len(tier.Voices)) <= 16,384` in `wire/hedge`).
- **Tickets (`limits.V1.Tickets = 65,536`):** Each hedge call reserves `beamRounds(K, D) * (maxRungArms + 1)` tickets (`maxRungArms` voices plus `1` judge per round), summed across all calls and outer sends. Voice ticket names (`%s__h%d[%d]`) and judge ticket names (`%s__hj%d`) must each fit within `64` bytes.
- **Mailbox depth (`limits.V1.MailboxDepth = 512`):** `keep` and `queued + keep <= 512` for every ladder rung pool (and any member mailbox) plus the judge actor.
- **Expanded work (`limits.V1.ExpandedWork = 4,096`):** `beamRounds(K, D) * (4 + len(matchRows)) + len(recourseOps) <= 4,096` summed across calls.

### 16-symbol nibble framing (`<= 2,047` B inline vs `> 2,047` B commitment)

Fari `fari/stream/v1` frames carry up to `limits.V1.FrameSymbols = 4,096` symbols in the `0..15` nibble alphabet (`2` nibbles per byte = `2,048` raw bytes max):

- **Inline (`0x00`):** Payloads `<= 2,047` bytes encode as `[0x00] || raw_bytes` (up to `(1 + 2,047) * 2 = 4,096` symbols).
- **Digest commitment (`0x01`):** Payloads `> 2,047` bytes encode as `[0x01] || sha256(payload)` (`33` bytes = `66` symbols), with full payload integrity verified against the signed SHA-256 digest on both ends (`wire/hedge/codec.go` and `wire/actor/hedge.go`).

### Signed receipt bindings and `TreeRoot`

- **Child round binding (`HedgeParentDigest`):** Child rounds grown from a deferred take bind their Comlink/Nexum `PairPool.Exchange` digest to the parent binding, round ID, parent judge receipt ID/root, and parent take response receipt ID/root. Widened rounds bind to the parent binding, round ID, and parent judge receipt ID/root.
- **Judge binding (`HedgeJudgeParentDigest`):** Every judge exchange binds to the round's parent digest, round ID, and every verified take's request and response receipt IDs and roots.
- **`TreeRoot` (`wire/hedge`):** Deterministically commits to every round executed—including denied takes, omitted/timed-out attempts, beam-pruned branches, and losing multi-grant ties.

## Try it

Build `faric` from the checkout and verify all three hedge examples:

```sh
mkdir -p bin && go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric

bin/faric check examples/fari2/hedge_policy.fari
bin/faric check examples/fari2/hedge_scripted.fari
bin/faric check examples/fari2/hedge_host.fari

# Self-contained scripted hedge (runs end-to-end with -target go):
bin/faric run -target go examples/fari2/hedge_scripted.fari -json

# Host-answered hedge fails closed before sending when host handlers are unset:
bin/faric run -target go examples/fari2/hedge_host.fari
```

To embed a compiled host-answered hedge inside Go, either populate `hostHandlers` alongside the generated `runWithHosts`, or use [wire/hedge](../wire/hedge) directly with `hedge.Run(ctx, pool, cfg, question)` and `faric go -package hedge` for `Screen`/`Triage`.

> [!NOTE]
> **Rust target status (`compile_error!` stub):** As with all `fari 2` actor programs ([docs/fari2.md §10](fari2.md#10-rust-template-c-interface-and-verification-on-a-rust-host)), `emitActorsV2` emits `compile_error!("Fari 2 actor programs are not yet supported on the Rust target; use -target go")` for Rust output, and `rustc` is not installed on the current verification host. Always pass `-target go` to `faric build` and `faric run` for `fari 2` actor and hedge programs.
