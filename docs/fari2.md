# Fari 2 design note

> **Status:** Approved specification (Gate 1 passed 2026-12-16 20:27Z, incorporating Rounds 1–4; amended for Round 5 / Gate 2 passed 2026-12-16 22:40Z). Baseline `wire/` source citations were checked against commit `553adac` on branch `fari-2` (subsequent implementation commits on `fari-2` shifted some line numbers, e.g. in `wire/score/score.go` and `wire/link/stream.go`, so baseline citations below refer to `553adac`).

This note turns the approved Fari 2 plan and subsequent recorded user decisions into an exact specification grounded in the current `wire/` implementation.

## Recorded decisions and precedence

This specification incorporates the approved plan plus five rounds of user decisions (2026-12-16):

- **Plan baseline:** 16× scale under `fari 2` and `fari/stream/v1` (16,384 actors, 65,536 tickets, 16 score voices); `fari 1` and `fari/stream/v0` remain unchanged and verifiable; JSON envelopes kept; pool spelling `spawn choir[10000] as singer`; group awaits `all`, `any`, and `count`; choir audio; Go-only verification on this host (Rust updated without compiling here).
- **Round 1 (19:42Z):**
  - Fourth set test `contains` (substring match); phrase members supported.
  - Group-await stragglers: `await ... all` fails the program if any member fails, replies late, or differs; `await ... count` and `await ... any` use only verified replies that arrive before the deadline.
  - `match`: the last row must be all wildcards; omitting it is a compile error.
- **Round 2 (19:55Z) — supersedes "no arithmetic" and "no functions" in the plan:**
  - Adds the full decision vocabulary in [Section 6](#6-decision-vocabulary-and-build-order): rulings (`grant`, `deny`, `unless`, `because`, `defer`, `escalate`), recourse and preference (`recourse`, `prefer ... over`, `best of ... by`, `tiebreak`), bounded unsigned-integer numbers (`plus`, `minus`, `times`, `percent of`, `min`, `max`, `between`, and unit literals such as `4%`, `90s`, `6h`, `80k`), logic and lists (`and`, `or`, `not`, `all ... in`, `none ... in`, `ends`, `empty`, `count of`), pool voting (`quorum`, `majority`, `unanimous`, `veto`, `abstain`, `tally`), and reuse/music (`refrain`, `encore`, `rest`).
  - Phrase sets use `phrases` (comma-separated); `set` stays space-separated single words; `contains` works against either.
  - `await round any` with no reply before the deadline returns an empty word, testable with `empty` or handled by `recourse`.
  - After any group await, `replied round` and `members round` are readable numbers.
  - A pool member is displayed as `choir[7]` in traces.
- **Round 3 (19:58Z):**
  - **Recursion is confirmed** as a `refrain` calling itself with a compile-time-checkable depth limit, fail-closed on exhaustion, with every step charged to the work budget. It is **not** recursive actors (a pool member spawning a sub-pool is out of scope).
  - **`recourse` is confirmed** with both meanings: (a) a fallback ladder returned with the result for the Go host to walk, and (b) a handler that takes over when a rule hits `fail`.
- **Round 4 (20:27Z — Gate 1 passed; overrides earlier draft text wherever they differ):**
  - **A — Checked units:** Unit kinds (`percent`, `duration`, `count`, `size`, and `plain` number) are **checked at compile time**; comparing or adding different unit kinds is a compile error. Units are not untyped multipliers.
  - **B — List head/tail (Tier 2):** Add `first of X` (first word of a payload) and `after X` (the payload without its first word) so a recursive `refrain` can walk a list.
  - **C — Voting denominator & required quorum:** `majority` and `unanimous` are over votes cast (replies minus abstentions), and the compiler **requires** a `quorum` to be stated with them; omitting it is a compile error.
  - **D — Time bar & shared sessions:** A 10,000-actor round must complete in **under 30 s** on this host with every reply verified. Sharing handset sessions across tickets is therefore **required work**.
  - **Coordinator rulings on [Section 11](#11-open-issues):** Take the note's proposed answer for every issue except: **(1) path merging** uses the OR-join of `answered` with no path cap, provided equivalence tests show it accepts and rejects the exact same programs as the current exact-path checker on every existing branch test plus a generated corpus (if any difference is found, fall back to exact dedup with the 4,096 cap and report it); **(5) general division** adds `divided by`, failing closed on a zero divisor; **(12) `any` comparison** compares Go and Rust traces of an `any` round **by membership** (the winner must be one of that round's verified replies), not by identity.
- **Round 5 (22:40Z — Gate 2 passed; closes four pilot gaps in [Section 6.8](#68-pilot-wave-ergonomics-round-5)):**
  - Add `true`/`false` boolean values so generated Go exposes `bool` results instead of `"yes"`/`"no"` strings (and `bool` fields for boolean `input` defaults).
  - Add named `decision NAME ... end` blocks so one `.fari` file can generate multiple Go functions without a synthetic `mode` input.
  - Raise named text inputs to `65,536` printable ASCII bytes (`limits.V1.InputTextBytes`); quoted source literals keep the `2,048`-byte cap (`limits.V1.LiteralBytes`).
  - Add `lower` and `trim` unary text operators on printable ASCII.
  - **Not approved:** empty-string results remain disallowed; keep the `"none"` stand-in on `serve` (see [Section 6.8.5](#685-empty-string-results-disallowed-unchanged)).

**Still fixed:** Fari's own idiom (frames, payloads, plain words; **no user-written static type declarations**, with inferred compile-time unit-kind checking on numeric values per Round 4A), determinism, every construct bounded, `fari 1` programs unchanged, generated Go libraries import only the Go standard library, and Go-only verification on this host.

## 1. The `fari 2` header and `fari 1` compatibility

### Current behaviour

- `wire/cmd/faric/main.go` (`command`, line 86) reads at most `int64(compiler.MaxSource)+1` bytes (`1 MiB + 1`) before calling `compiler.Generate` or `compiler.CompileGoLibrary`.
- `wire/compiler/compiler.go` (`parseSource`, lines 83–102) rejects `len(src) > MaxSource`, invalid UTF-8, or NUL bytes; strips `#` comments outside double quotes via `stripComment` (line 390); caps non-blank instructions at `limits.V0.Instructions` (256, line 93); and requires `c.lines[0].text == "fari 1"` (line 99).
- `wire/compiler/emit.go` (`emit`, lines 59, 67), `wire/compiler/library.go` (`CompileGoLibrary`, line 59), and `wire/compiler/actor_emit.go` (`emitActors`, line 18) emit `// Code generated by faric from Fari source 1. DO NOT EDIT.` (or `// Code generated by faric. DO NOT EDIT.` for actors).
- `wire/stage/stage.go` (`Execute`, line 125) binds the disposable Comlink pair under `"fari/source/1"`, and `wire/actor/mesh.go` (`request.run`, line 234) binds each exchange under `"fari/actor/1"`.
- `fari 1` allows contextual keywords (`when`, `spawn`, `memory`, `for`, `repeat`, `supervisor`, `pause`, `resume`, `migrate`) as ordinary receipt/ticket names when followed by `=` (verified in `wire/compiler/actors_test.go`, `loop_test.go`, and `actor_control_test.go`).

### Specification

```ebnf
header := "fari 1" | "fari 2"
```

1. **Reading before version selection:** `command` (`wire/cmd/faric/main.go:86`) reads up to `int64(limits.V1.SourceBytes)+1` (`16 MiB + 1`). `parseSource` rejects invalid UTF-8, NUL bytes, and `len(src) > limits.V1.SourceBytes` up front, then scans the first non-blank, non-comment line to select `version` (`1` or `2`).
2. **Version-gated bounds:** Once `version` is read, `parseSource` selects `lim = limits.V0` (for `fari 1`) or `lim = limits.V1` (for `fari 2`), immediately rejects `len(src) > lim.SourceBytes` (so a `fari 1` file over 1 MiB—even in leading comments—still fails), and collects remaining non-blank lines up to `lim.Instructions` (including the header line, matching today's behaviour).
3. **What `fari 1` keeps:**
   - All `limits.V0` bounds and `fari/stream/v0`.
   - Byte-identical generated Go output from `faric go` and `faric go -package`, byte-identical traces, and byte-identical duet WAVs.
   - All existing `fari 1` contextual keyword-as-name compatibility.
   - Every `fari 2` form (`input NAME DEFAULT`, decimal literals, `< <= > >=`, `set`, `phrases`, `match`, pools, and all words in [Section 6](#6-decision-vocabulary-and-build-order)) is rejected in a `fari 1` file.
   - Domain tags remain `"fari/source/1"` and `"fari/actor/1"`.
4. **What `fari 2` selects:**
   - All `limits.V1` bounds and wire protocol `fari/stream/v1`.
   - Generated banner `// Code generated by faric from Fari source 2. DO NOT EDIT.`.
   - Runtime domain tags `"fari/source/2"` (via `stage.ExecuteV1` / `stage.MainV1`) and `"fari/actor/2"` (via `actor.ExecuteV1`), leaving `stage.Main`, `stage.Execute`, and `actor.Execute` pinned to `V0` / `fari/stream/v0`.
   - Keywords listed in [Section 5.1](#51-lexical-rules-and-reserved-keywords) are reserved under `fari 2` only (they cannot be used as receipt, variable, input, set, actor, pool, role, supervisor, ticket, or refrain names).
   - A `fari 2` program with no wire sends is allowed provided it contains at least one ruling (`grant`, `deny`, `defer`, or `escalate`); `fari 1` retains `c.sends == 0` rejection (`wire/compiler/compiler.go:142`).
   - Top-level dispatch keeps `fari 1`'s separation between stream/decision programs and actor programs (`supervisor`, `spawn`, or `when` starting the body after header/declarations, `wire/compiler/compiler.go:124–131`).

### Error cases

- Empty file or first non-blank line neither `fari 1` nor `fari 2` (e.g. `fari 3`, `fari 2 extra`, `fari  2` with multiple spaces; `strings.TrimSpace` is applied, then the exact string `"fari 1"` or `"fari 2"` is required, matching `wire/compiler/compiler.go:99`).
- Invalid UTF-8 or embedded NUL byte.
- Source larger than 1 MiB for `fari 1` or 16 MiB for `fari 2`.
- More than 256 non-blank instructions for `fari 1` or 4,096 for `fari 2` (counting the header).
- Any `fari 2` keyword/form in a `fari 1` file.
- `input` declared in an actor program (`wire/compiler/compiler.go:127`; settled in [Section 11, item 10](#11-open-issues)).

## 2. Limits

Taken verbatim from `wire/limits/limits.go` (added in commit `553adac`, tested by `TestTablesMatchPlan` in `wire/limits/limits_test.go`). The plan's combined "Mailbox file, channel message" row is stored as two fields (`MailboxBytes` and `ChannelBytes`).

| Plan row | `limits.Limits` field | `V0` (`fari 1`) | `V1` (`fari 2`) | Ratio |
| --- | --- | ---: | ---: | ---: |
| Source size | `SourceBytes` | `1 << 20` (1 MiB) | `16 << 20` (16 MiB) | 16× |
| Instructions per program | `Instructions` | 256 | 4,096 | 16× |
| Expanded loop work | `ExpandedWork` | 256 | 4,096 | 16× |
| `repeat N` and `last N` | `LoopCount` | 256 | 4,096 | 16× |
| `if` statements per stream program | `StreamIfs` | 6 | 96 | 16× |
| Nested conditions in a handler | `HandlerDepth` | 6 | 96 | 16× |
| ASCII bytes per literal | `LiteralBytes` | 128 | 2,048 | 16× |
| ASCII bytes per named text input (Round 5) | `InputTextBytes` | 128 | `64 << 10` (65,536 B) | 512× |
| Input symbols | `InputSymbols` | 256 | 4,096 | 16× |
| Symbols per frame | `FrameSymbols` | 256 | 4,096 | 16× |
| Symbols per assembled stream | `StreamSymbols` | 4,096 | 65,536 | 16× |
| Envelope size | `EnvelopeBytes` | `2 << 10` (2,048 B) | `32 << 10` (32,768 B) | 16× |
| Outstanding requests per recipient | `MailboxDepth` | 32 | 512 | 16× |
| Restart limit | `Restarts` | 16 | 256 | 16× |
| Mailbox file | `MailboxBytes` | `1 << 20` (1 MiB) | `16 << 20` (16 MiB) | 16× |
| Channel message | `ChannelBytes` | `1 << 20` (1 MiB) | `16 << 20` (16 MiB) | 16× |
| Memory page rows | `MemoryPageRows` | 4,096 | 65,536 | 16× |
| Actors per program | `Actors` | 64 | 16,384 | 256× |
| Tickets per mesh | `Tickets` | 256 | 65,536 | 256× |
| Score voices | `ScoreVoices` | 2 | 16 | 8× |

Additional compile-time / runtime bounds referenced in this note:

- **Distinct branch histories at `end`:** **no cap** under the primary OR-join merge of `answered` (every `end` collapses to 1 `Checker`); **4,096** is retained only as the fallback cap under exact-history deduplication if equivalence tests find any discrepancy (see [Section 4](#4-path-merging-for-if)).
- **`refrain` recursion `depth N`:** `1 <= N <= V1.LoopCount` (4,096), further constrained by `V1.ExpandedWork` (4,096).
- **`encore N` retries:** `1 <= N <= V1.Restarts` (256), further constrained by `V1.ExpandedWork` (4,096) and `V1.Tickets` (65,536).
- **Existing caps not in the plan table** (left unchanged in `553adac`, settled in [Section 11, item 18](#11-open-issues)): `timeline.MaxIndexRows = 1 << 20` (`wire/timeline/seek.go:10`, also `wire/compiler/loop.go:61`), `timeline.maxFrame = 256 << 10` (`wire/timeline/store.go:31`), `score.maxPulses = 8,192` (`wire/score/score.go:26`, lifted for v1 in [Section 8](#8-choir-audio)), `bufio.NewReaderSize(t, 4096)` for channel enrollment (`wire/link/channel.go:103`), `http.Server.MaxHeaderBytes = 16 << 10` (`wire/stage/http.go:81`), and default 64 KiB `bufio.NewScanner` limits (`wire/link/bridge.go:13`, `wire/actor/trace.go:111`).

## 3. Wire protocol `fari/stream/v1`

### Current behaviour

- `wire/link/decision.go` defines `const protocol = "fari/stream/v0"` (line 16), `type token uint16` with strict `UnmarshalJSON` rejecting `null` (line 18), `type turn` (line 27), and `type envelope` (line 54).
- `newReplica` (`wire/link/decision.go:79–86`) computes `ledger := nex.Hash([]string{protocol, call, bundle, a.ID(), b.ID()})`; `replica.record` (lines 88–97) sets `Scope: nex.Hash([]string{protocol, t.From})`.
- `replica.sign` (line 121) checks grammar, signs a `decision.Node`, merges into `r.graph`, and returns compact JSON `json.Marshal(envelope{t, r.seq, n.Signature})`.
- `replica.open` (line 135) calls `decode` (`DisallowUnknownFields`, rejects trailing values), re-marshals to require exact canonical compact JSON, verifies `From` and `Seq`, calls `r.check`, and merges into `r.graph`. Note: `replica.open` does **not** currently check `len(data) > EnvelopeBytes`; only `Dialogue.step` (`wire/link/dialogue.go:136`) checks `len(wire) > limits.V0.EnvelopeBytes`.
- `wire/link/stream.go` (`Checker`, line 31; `maxTokens`, `maxStream`, lines 24–25) enforces 256 tokens/frame and 4,096 tokens/assembled stream.
- `wire/link/pair.go` (`transfer`, line 118) sends `string(raw)` directly as a Comlink `say` packet (no prefix).
- `wire/link/channel.go` (`channelLimit`, line 25; `OpenChannel`, line 66; `Send`, line 272; `Receive`, line 299) chunks messages up to 1 MiB over `circuit.MaxText - 8` (`65,536 - 8 = 65,528` bytes; `circuit.MaxText` is `64 * 1024` in pinned `nexum/v3/circuit/circuit.go:46`).
- In Nectere (`~/repos/nectere-fari-decisions/fari/stream.go:24–33`, `comlink.go:77,93`), envelopes travel on Comlink binary data channels prefixed with `Prefix = Protocol + "\n"` (`"fari/stream/v0\n"`). Pinned `comlink/internal/handset/local.go:189` sizes its Unix-socket `bufio.Scanner` at `256 << 10` (256 KiB).

### Envelope format and size budget

`fari/stream/v1` keeps the **exact same canonical compact JSON envelope** as v0, with no added `protocol` or `version` field:

```json
{"from":"a","tokens":[0,1,15],"kind":"say","reply_to":"...","salt":"...","seq":1,"sig":"..."}
```

- `reply_to` is omitted when empty (`omitempty`). Field order and spelling remain frozen.
- Maximum canonical envelope sizes (measured with 7-char `"clarify"`, 64-hex `reply_to`, 32-hex `salt`, `seq: 65536`, 88-char base64 Ed25519 signature):
  - 256 nibbles (`15`): 1,037 B; 256 max `uint16` (`65535`): 1,805 B (both `<= 2,048` B).
  - 4,096 nibbles (`15`): 12,557 B; 4,096 max `uint16` (`65535`): 24,845 B (both `<= 32,768` B).
- With Nectere's 15-byte prefix `fari/stream/v1\n`, worst-case size is 24,860 B, well inside `circuit.MaxText` (65,536 B) and `localLink`'s 256 KiB scanner (base64 of a sealed 32,768 B envelope is ~43.7 KiB).
- Both `Dialogue.step` **and** `replica.open` must reject `len(data) > r.limits.EnvelopeBytes` before JSON decoding so non-canonical oversized payloads are never parsed. (For v0, rejecting `len(data) > 2,048` in `replica.open` preserves every valid canonical envelope, whose max is 1,805 B.)
- `Checker` gains an unexported `lim limits.Limits` field (zero value defaults to `limits.V0` via a helper so `var c link.Checker` stays v0).
- `Channel` in v1 sets `channelLimit = limits.V1.ChannelBytes` (16 MiB); its `events` buffer `channelLimit/channelChunk + 3` grows from 19 to 260 entries.

### Telling v0 and v1 apart

1. **Cryptographic domain separation:** `protocol` is `"fari/stream/v0"` for v0 and `"fari/stream/v1"` for v1. Because `newReplica` hashes `protocol` into `ledger` and `record` hashes `protocol` into `Scope`, a v0 envelope can never verify on a v1 replica and vice versa—even for a single-token frame.
2. **Data-channel framing prefix (Nectere / `SendData`):** `"fari/stream/v0\n"` vs `"fari/stream/v1\n"` prepended to the compact JSON body.
3. **In-process Go API (`wire/link`):** Export `ProtocolV0 = "fari/stream/v0"` and `ProtocolV1 = "fari/stream/v1"`. Keep all existing v0 constructors (`WithPair`, `WithPairContext`, `NewDialogue`, `OpenChannel`, `Bridge`) pinned to `ProtocolV0` / `limits.V0`. Add explicit v1 entrypoints (`NewCheckerV1`, `WithPairContextV1`, `NewDialogueV1`, `OpenChannelV1`, `BridgeV1`, or an unexported `protocol` helper). `wire/main.go` gains `-protocol` defaulting to `fari/stream/v0` (rejecting any value other than `fari/stream/v0` or `fari/stream/v1`).
4. **Nine wire kinds and `uint16` token grammar** stay unchanged; only `FrameSymbols` (256 → 4,096), `StreamSymbols` (4,096 → 65,536), and `EnvelopeBytes` (2,048 → 32,768) change.

### Fixtures

Today, `v0.json` exists only in Nectere (`fari/testdata/v0.json`, 4 turns, emitted from Fari commit `5a45ee9` using call ID `"test-call"`, hardcoded in `fari/stream_test.go:35`); `wire/link/` has no `testdata/` yet.

- Leave Nectere's `fari/testdata/v0.json` **byte-untouched**.
- Copy `v0.json` to `wire/link/testdata/v0.json` and add a test in `wire/link` verifying it under `ProtocolV0` (and confirming it fails verification under `ProtocolV1`).
- Generate `wire/link/testdata/v1.json` with fresh disposable signing keys and share the identical file into Nectere at `fari/testdata/v1.json`. Use the same JSON schema (`A`, `B`, `Bundle`, `Packets`, `IDs`, `Root`, plus `"Protocol": "fari/stream/v1"` and `"Call": "test-call"`). Include at least:
  1. Turn 1 (`a`, `say`, 257 tokens): passes v1, rejected by v0.
  2. Turn 2 (`b`, `which`, 0 tokens, replying to turn 1).
  3. Turn 3 (`a`, `clarify`, 4,096 tokens including `65535`, replying to turn 2): tests max v1 frame and envelope `> 2,048` B.
  4. Turns 4–5 (`b`, `part` 4,096 tokens + `end` 1 token): assembled stream 4,097 tokens (`> 4,096`), passes v1, rejected by v0.
- Both repos also test boundary rejections: v0 rejects 257 tokens, 4,097 assembled tokens, and 2,049 envelope bytes; v1 rejects 4,097 tokens, 65,537 assembled tokens, and 32,769 envelope bytes.

## 4. Path merging for `if`

### Exact `Checker` and `compiler` state

In `wire/link/stream.go` (lines 13–35), `Checker` contains exactly two fields:

```go
type reference struct {
    sender, kind string
    answered     bool
}
type fragment struct {
    tail string
    size int
}
type Checker struct {
    seen    map[string]reference
    pending map[string]fragment
}
```

(In Fari 2, `Checker` also carries the immutable `lim limits.Limits` bound.)

In `wire/compiler/compiler.go`, `branch(l)` (lines 274–320):
1. Calls `c.finish()` before entering the `then` arm (line 279), verifying `len(p.pending) == 0` for every `p` in `c.paths`.
2. Clones `c.paths` into `other` and saves `outer := c.names`.
3. Runs `arm()` with `c.names = maps.Clone(outer)`, requiring a non-empty arm (line 294) and calling `c.finish()` at exit (line 296).
4. If `else` is present, swaps `c.paths, other = other, c.paths` and runs `arm()` again.
5. At `end`, currently appends `c.paths = append(c.paths, other...)` without deduplication and restores `c.names = outer`.

With 96 `if` statements (`limits.V1.StreamIfs`), step 5 would produce up to $2^{96}$ paths.

### What survives `end` and the merge algorithm

Per the Round 4 coordinator ruling ([Section 11, item 1](#11-open-issues)), `fari 2` uses the **OR-join of `answered` with no path cap** at `end`, replacing step 5 with:

1. **Precondition:** Because `c.finish()` succeeded before `if` and at exit of every arm, `len(p.pending) == 0` for every candidate `p` in `c.paths` and `other`. (Likewise, `c.parts` in `compiler.go:45,360–368` is empty because every `part` opened inside an arm was closed by `end` or `cancel`.)
2. **Live outer receipts:** Compute `liveIDs = { v.id | v in outer, v.id != "" }`.
3. **Project and OR-join into one `Checker`:** Construct a single `Checker` `joined` with the same immutable `lim`, empty `pending`, and empty `seen`. Let `base` be the first candidate in `append(c.paths, other...)`. For each `id ∈ liveIDs` (in sorted order for determinism), take `ref := base.seen[id]` (`sender` and `kind` are invariant across all candidates because shadowing is forbidden) and set `ref.answered = true` iff `p.seen[id].answered` is `true` for **at least one** candidate `p` in `append(c.paths, other...)` (logical OR). Store `joined.seen[id] = ref`. Every arm-local key `id ∉ liveIDs` is dropped. (Exposed via `Retain`/`Join` helpers on `link.Checker` so the compiler never reaches into unexported fields.)
4. **No path cap:** Set `c.paths = []link.Checker{joined}` (`wire/compiler/compiler.go:43`). Because every `end` collapses all arms to `1` path, `len(c.paths)` stays bounded without a distinct-history cap.
5. **Restore lexical scope:** Set `c.names = outer`.

**Required equivalence-test gate and fallback:** The OR-join is retained **provided** automated tests demonstrate that it accepts and rejects the **exact same programs** as the current exact-path checker on **every existing branch test plus a generated corpus** (covering nested and sequential `if`/`else`, optional `clarify`, `part`/`end`/`cancel`, and loops within the exact checker's tractable budget). **If any difference is found**, implementations must **fall back** to exact-history deduplication—projecting `seen` to `liveIDs`, keeping the first `Checker` for each distinct canonical tuple `(id, sender, kind, answered)` over sorted `liveIDs`, and rejecting `len(merged) > 4096` with `"line N: branch paths exceed 4096 distinct histories"`—and report the discrepancy.

`match` follows the same rule: `match` increments `c.branches` once (regardless of row count), runs each row against a clone of the entry paths with `c.finish()` on entry and exit, and applies steps 2–5 once across all rows at `end`. (Value-binding `match` sends no frames, so it does not multiply `c.paths` at all.)

`refrain` / `encore` / `recourse` blocks (Section 6) likewise enforce `c.finish()` on entry and exit and merge at `end`.

### Why forgetting arm-local receipts and OR-joining preserves accept/reject

Inspect every read and write of `Checker.seen` and `Checker.pending` across `wire/link/stream.go` (`Accept` line 44, `Finish` line 60, `checkFrame` line 74, `advance` line 131):

- **`pending` (`tail`, `size`):** Always empty at `end` on every path, so nothing in `pending` differs or is dropped.
- **`seen[replyTo]` (`sender`, `kind`, `answered`):** After `end`, `c.names` is restored to `outer`. `frame()` (`wire/compiler/compiler.go:347–351`) obtains `replyTo` exclusively from `c.names[reply]`. Therefore no later frame can pass an `id ∉ liveIDs` as `replyTo`. Moreover, `frame()` rejects shadowing (`compiler.go:325`), so every outer name still maps to its original `v.id` with immutable `sender` and `kind`. Only `seen[id].answered` (for `id ∈ liveIDs` with `kind == "which"`) can change inside an arm—from `false` to `true` when `advance()` processes `clarify` (lines 142–145).
- **`seen[id]` (duplicate frame ID check, `Accept` line 48):** Forgetting an arm-local `id` is sound **if and only if** no subsequent `Accept` call ever passes that same `id` as the new frame's ID. Today, `frame()` sets `id := fmt.Sprintf("%064x", l.num)` (`compiler.go:354`), where `l.num` is the strictly increasing 1-based physical source line number, and `loop()` (`wire/compiler/loop.go:83`) checks its body only once—so no line after `end` can ever repeat an arm-local `l.num`. **Required Fari 2 invariant:** when `fari 2` introduces `encore` (or if frame-sending `refrain`s are ever added), synthetic IDs must switch to a strictly increasing monotonic counter `c.nextID++` (formatted `"%064x"`) so no re-checked body can reuse a dropped ID.
- **`c.outside` in loops:** `frame()` (`compiler.go:344–346`) rejects `clarify` citing any key in `c.outside`, so inside a loop body only loop-local `which` IDs can flip `answered`; both remain in `liveIDs` for nested `if`s inside the loop.
- **Anti-monotonicity of `answered` and error strings:** Across `wire/link/stream.go`, `reference.answered` is read in exactly one place: `checkFrame` (line 121), which rejects `clarify` when `!ok || ref.kind != "which" || ref.sender == from || ref.answered` with `"clarify must answer a pending peer question with tokens"`. No rule ever requires `ref.answered == true` to succeed, and `advance` (lines 142–145) only transitions `answered` monotonically from `false` to `true` (never back to `false`). Because `frame()` (`compiler.go:355–358`) requires every `p` in `c.paths` to succeed and returns the first error, `joined` accepts a future frame sequence iff **every** candidate `p` accepts it: if at least one `p` had `answered == true`, `joined` has `answered == true` and rejects a later `clarify @id` with the exact same error string; if all `p` had `answered == false`, `joined` has `answered == false` and accepts it, flipping `answered` to `true` just as every `p` would. (If any future grammar rule ever reads `answered` positively, the equivalence test catches it and triggers the exact-dedup fallback.)
- **`lastUses` (`wire/compiler/emit.go:172`):** Operates strictly on `c.ir`, not `c.paths`, so `stage.Release` / Rust `drop` placement is unaffected.
- **`fari 1` compatibility:** Because `c.paths` is not emitted into generated Go code, `fari 1` keeps exact path checking (at most $2^6 = 64$ paths under `limits.V0.StreamIfs = 6`) and byte-identical output; even under OR-join or the 4,096 exact-dedup fallback, accept/reject behaviour on `fari 1` is unchanged ($64 \le 4,096$).

### Checked against existing branch tests

| Test | Location | Behaviour with path merging |
| --- | --- | --- |
| `TestCompile` | `wire/compiler/compiler_test.go:11–43` | Nested `if`/`else` creates arm-local `q`, `fixed`, `a2`, `q`. Outer `liveIDs = {type, reply}` (neither is `which`). All 3 arm exits project identically → merges 3 → 1 path. Accepted, identical output. |
| `TestInvalidSource` (open stream) | `wire/compiler/compiler_test.go:63–64` | Rejected by `c.finish()` before entering/leaving arm, unchanged. |
| `TestInvalidSource` (syntax/scope) | `wire/compiler/compiler_test.go:65–68` | Missing `end`, empty branch, arm-local `y` out of scope (`c.names = outer`), invalid `clarify` in `else`: all rejected identically. |
| `TestInvalidSource` (optional `clarify`) | `wire/compiler/compiler_test.go:69` | `q = b <which> @x` is in `liveIDs`. `then` sets `seen[q].answered = true`; implicit `else` keeps `false`. OR-join collapses 2 → 1 path with `seen[q].answered = true`. Subsequent `z = a <clarify><04> @q` fails immediately with `"pending peer"`. Still rejected. (Under the exact-dedup fallback, both paths survive and the same error is returned on the `true` path.) |
| `TestInvalidSource` (7 `if`s) | `wire/compiler/compiler_test.go:79` | Rejected under `fari 1` (`StreamIfs = 6`); accepted under `fari 2` (`StreamIfs = 96`). |
| `TestSharedLifetime` | `wire/compiler/compiler_test.go:98–123` | `else` creates/answers arm-local `q`, dropped at `end`. `call` untouched → merges 2 → 1. `lastUses` unchanged. |
| `TestLoopChecks` (outer `clarify`) | `wire/compiler/loop_test.go:71` | Rejected by `c.outside` check inside loop, unchanged. |
| `TestCheckerClonesAndRejections` | `wire/link/pair_test.go:90–126` | `Clone()` stays independent; the merge helper is only called by the compiler at `end`. |
| `TestDualNative` | `wire/cmd/faric/dual_test.go:13–68` | `if input == reply` (`serve` vs arm-local `which`/`clarify`) → merges 2 → 1. Identical trace and WAV. |

### Many independent optional clarifies (why OR-join has no cap)

Suppose a `fari 2` program declares 13 (or 96) independent outer `which` frames (`q1..q13`) and writes sequential `if` statements where each `if` optionally executes `clarify ... @qi`. Under **OR-join**, every `end` collapses to **1** path (setting `seen[qi].answered = true` if the optional `clarify` appeared in an arm), so all 96 compile cleanly with no path cap. Under exact-history deduplication, 13 independent optional clarifies would yield $2^{13} = 8,192 > 4,096$ distinct subsets and be rejected; that rejection applies **only** if the exact-dedup fallback is triggered by a discrepancy in the equivalence tests (settled in [Section 11, item 1](#11-open-issues)).

## 5. Core Fari 2 decision forms

### 5.1 Lexical rules and reserved keywords

- **Identifiers:** `IDENT := [a-z][a-z0-9_]{0,63}` (1–64 chars, matching `identifier` in `wire/compiler/loop.go:12`).
- **Comments:** `#` to end of line outside `"..."` (`wire/compiler/compiler.go:390`, unchanged).
- **No escapes in strings:** `"..."` contains only printable ASCII `0x20..0x7E` excluding `"`, encoded as 2 symbols per byte, high nibble first (`textSymbols`, `wire/compiler/compiler.go:376`), up to `limits.V1.LiteralBytes` (2,048 bytes = 4,096 symbols). Empty `""` is 0 symbols.
- **Line structure:** One instruction per line; blank lines ignored.
- **Words (no user-written type declarations):** Every value is a sequence of 4-bit symbols `0..15` (0 to `V1.StreamSymbols = 65,536` symbols; single-frame payload up to `V1.FrameSymbols = 4,096`; named text inputs up to `V1.InputTextBytes = 65,536` ASCII bytes = 131,072 symbols locally per [Section 6.8.3](#683-larger-named-text-inputs-v1inputtextbytes--65536)). Booleans use `<00>` (`false`) and `<01>` (`true`). Numeric values additionally carry an inferred compile-time unit kind checked by the compiler and erased before encoding (no tag bits on the wire; see [Section 6.3](#63-numbers-arithmetic-and-unit-literals)); `bool` and `text` are likewise tracked at compile time and erased.
- **Reserved keywords (98, under `fari 2` only):** `fari`, `input`, `memory`, `codec`, `gorilla`, `retain`, `page`, `persist`, `set`, `phrases`, `refrain`, `depth`, `return`, `encore`, `repeat`, `for`, `in`, `last`, `break`, `if`, `else`, `end`, `expect`, `match`, `fail`, `serve`, `remember`, `recalled`, `supervisor`, `under`, `restarts`, `spawn`, `as`, `when`, `receives`, `reply`, `confident`, `pause`, `resume`, `migrate`, `to`, `send`, `await`, `all`, `any`, `none`, `count`, `of`, `within`, `replied`, `members`, `index`, `previous`, `observation`, `decision`, `starts`, `ends`, `contains`, `empty`, `after`, `and`, `or`, `not`, `plus`, `minus`, `times`, `divided`, `percent`, `min`, `max`, `between`, `grant`, `deny`, `defer`, `escalate`, `unless`, `because`, `recourse`, `prefer`, `over`, `best`, `by`, `highest`, `lowest`, `tiebreak`, `first`, `lexical`, `rest`, `quorum`, `majority`, `unanimous`, `veto`, `abstain`, `tally`, `true`, `false`, `lower`, `trim`.
- **Program declaration order (`fari 2`):**
  1. `fari 2`
  2. Zero or more `input` declarations (named `input NAME DEFAULT`; or at most one legacy `input <glyphs>`, never mixed).
  3. Optional `memory NAME ... end` declaration (not allowed in files with `decision` blocks).
  4. Zero or more `set`, `phrases`, and `refrain` declarations (in any order, provided each referenced `set`/`phrases`/`refrain` is declared earlier).
  5. Body: stream/decision statements (with optional trailing `recourse [as IDENT] ... end`), **or** one or more named `decision NAME ... end` blocks ([Section 6.8.2](#682-named-decisions-decision)), **or** actor declarations (`supervisor`, `spawn`, `when`) followed by actor statements.

### 5.2 Named `input`

- **Grammar:** `input_decl := "input" IDENT default_lit` where `default_lit := glyph_lit | string_lit | num_lit | unit_lit | bool_lit`.
- **Semantics:** Declares a named read-only input binding (`id: ""`, not citable with `@name`, readable as `NAME` in expressions/conditions or `$NAME` in frame sends/statements) initialized to `default_lit`. Static payload bound `value.count` (`wire/compiler/compiler.go:32–36`) is `limits.V1.InputSymbols` (4,096) for glyph/string defaults (matching `compiler.go:115`), `16` for numeric/unit defaults, and `1` for boolean defaults. The binding also inherits its compile-time kind from `default_lit`: `plain` for `num_lit`, the suffix's unit kind (`percent`, `duration`, `count`, or `size`) for `unit_lit` (use `0%`, `0ms`/`0s`, `0k`, `0KiB` for zero defaults), `text` for `string_lit` (including `""`), `bool` for `bool_lit` (`true`/`false`), and `untagged` for `glyph_lit` (see [Section 6.3](#63-numbers-arithmetic-and-unit-literals) and [Section 6.8.1](#681-boolean-literals-and-results-true-false)). Use `""` for an empty default; `<>` is rejected by `notation.Parse` (`wire/notation/notation.go:18`). In executable mode (`stage.ExecuteV1`), callers override named inputs with repeatable `-set name=value` CLI flags (glyph `<...>`, decimal/unit matching the declared unit kind, `true`/`false`, or raw printable ASCII depending on the default literal's form).
- **Example:**
  ```fari
  fari 2
  input strict false
  input spill  <00>
  input paths  3
  input name   "scout_repo"
  ```
- **Error cases:** Duplicate input name; reserved name; missing default; mixing legacy unnamed `input <glyphs>` with named `input`; default literal exceeding `V1.LiteralBytes` (2,048 ASCII bytes) or `V1.InputSymbols` (4,096 glyphs); declared in an actor program; at runtime, caller-supplied glyph input exceeding 4,096 symbols, string input exceeding `V1.InputTextBytes` (65,536 ASCII bytes), non-printable ASCII, symbol `> 15`, or `-set` boolean value other than `true`/`false`.

### 5.3 Decimal numbers and symbol encoding

- **Grammar:** `num_lit := "0" | [1-9][0-9]*` (unsigned; no `+`, `-`, underscores, or leading zeros like `007`, matching `bound()` in `wire/compiler/loop.go:14–16`).
- **Range:** Bounded unsigned 64-bit integer `0 .. 18446744073709551615` (`2^64 - 1`). No floats (existing `remember` / `if recalled` / `if confident` confidence thresholds `0..1` remain unchanged).
- **Symbol encoding (high symbol / nibble first, canonical):**
  - `0` encodes as `<00>` (1 symbol).
  - Any `n > 0` encodes as its shortest big-endian sequence of base-16 nibbles (1 to 16 symbols, first symbol in `<01>..<15>`).
  - Examples: `3` → `<03>`, `15` → `<15>`, `16` → `<01><00>`, `255` → `<15><15>`, `6667` → `<01><10><00><11>` (`0x1A0B`), `10000` → `<02><07><01><00>` (`0x2710`).
- **Decoding at numeric operations:** Any word passed to `<`, `<=`, `>`, `>=`, `between`, `best of` score, `quorum` threshold, or arithmetic (`plus`, `minus`, `times`, `divided by`, `percent of`, `min`, `max`) is decoded as a canonical 1..16-symbol big-endian `uint64`. Empty words (0 symbols), words longer than 16 symbols, and multi-symbol words starting with `<00>` (e.g. `<00><01>`) **fail closed** (settled in [Section 11, item 2](#11-open-issues)).
- **Example:**
  ```fari
  if paths >= 3
      expect paths <= 10000
  end
  ```
- **Error cases:** Literal `> 18446744073709551615`, negative literal, leading zero (`01`), decimal point (`3.5`) outside `remember`/`recalled`/`confident`; runtime decoding of empty, `> 16`-symbol, or leading-zero word in a numeric operator.

### 5.4 Ordered comparisons (`<`, `<=`, `>`, `>=`) and equality (`==`, `!=`)

- **Grammar:** `cmp_pred := value_expr ("==" | "!=" | "<" | "<=" | ">" | ">=") value_expr`
- **Semantics:** `==` and `!=` compare exact symbol slices (`slices.Equal`, matching `wire/stage/stage.go:40` and `wire/compiler/library.go:205`). `<`, `<=`, `>`, `>=` decode both operands as canonical unsigned `uint64` ([Section 5.3](#53-decimal-numbers-and-symbol-encoding)) and compare numerically. When both operands have known compile-time kinds ([Section 6.3](#63-numbers-arithmetic-and-unit-literals)), all six operators require matching kinds: comparing different numeric unit kinds (e.g. `4% == 4`, `4% < 90s`, `80k != 32KiB`) or a known numeric kind with `text` is a **compile error**; `<`, `<=`, `>`, `>=` also reject `text` operands at compile time. `if` and `expect` accept any `cond` (not just two bare identifiers as in `wire/compiler/compiler.go:56`).
- **Example:** `if paths >= 3 and name != "admin"`
- **Error cases:** Undefined name; mismatched compile-time unit kinds or `text` in an ordered comparison (compile error); non-canonical/empty/`> 16`-symbol operand in an ordered comparison (fails closed); citing a provisional (`part`) or cancelled receipt.

### 5.5 Pure local bindings

- **Grammar:** `bind_stmt := IDENT "=" value_expr ["recourse" value_expr]` (where `value_expr` does not start with `a|b <kind>`, `send`, `await`, `tally`, or `match`).
- **Semantics:** Evaluates `value_expr` locally without sending a wire frame and binds `IDENT` (`id: ""`, inheriting the inferred compile-time kind of `value_expr`, usable as `IDENT` in expressions/conditions or `$IDENT` in sends/statements, not citable with `@IDENT`). Shadowing an existing name in scope is a compile error (matching `compiler.go:325`). Charges 1 line and 1 work unit.
- **Example:**
  ```fari
  limit = 67 percent of total
  note = a <say> "ready"
  ```
- **Error cases:** Duplicate or reserved name; using `@name` on a local binding; using `serve /p $name` directly on a local binding (must first pass through a frame, e.g. `answer = a <say> $name` / `serve /p $answer`, matching `compiler.go:229`).

### 5.6 Word sets (`set`), phrase sets (`phrases`), and set tests

- **Grammar:**
  ```ebnf
  set_decl     := "set" IDENT string_lit
  phrases_decl := "phrases" IDENT string_lit
  set_pred     := value_expr "in" IDENT
                | ("any" | "all" | "none") value_expr "in" IDENT
                | value_expr ("starts" | "ends" | "contains") IDENT
  ```
- **Semantics:**
  - `set NAME "w1 w2 ..."` splits on ASCII whitespace (`strings.Fields`, matching `wordSet` in Nectere `internal/swarm/placement/task_tier.go:9–16`) and deduplicates members.
  - `phrases NAME "p1, p2, ..."` splits on `,`, trims leading/trailing ASCII space (`0x20`), and deduplicates members. (No escapes; a phrase cannot contain `,` or `"`.)
  - All tests decode `value_expr` as printable ASCII (pairs of nibbles, `0x20..0x7E`; failing closed on odd nibble count or non-printable byte) and are **exact, case-sensitive** byte comparisons (programs may normalize printable ASCII inline with `lower` and `trim` per [Section 6.8.4](#684-lower-and-trim); Unicode folding, control-whitespace trimming, and tokenization remain in Go). Passing an expression of a known numeric unit kind (`plain`, `percent`, `duration`, `count`, `size`) or `bool` to a set or phrase test is a compile error.
  - `x in NAME` (`set` or `phrases`): true iff the entire decoded string `x` equals some member of `NAME`.
  - `any x in SET` (`set` only): splits `x` on ASCII whitespace (`strings.Fields`); true iff at least one word is in `SET` (`false` if `x` has 0 words).
  - `all x in SET` (`set` only): splits `x` on ASCII whitespace; true iff `x` has **at least one word** and every word is in `SET` (`false` on empty/whitespace-only `x`, failing closed for allowlists; settled in [Section 11, item 6](#11-open-issues)).
  - `none x in SET` (`set` only): splits `x` on ASCII whitespace; true iff no word is in `SET` (`true` on empty/whitespace-only `x`).
  - `x starts NAME` (`set` or `phrases`): true iff `strings.HasPrefix(x, m)` for some member `m` of `NAME`.
  - `x ends NAME` (`set` or `phrases`): true iff `strings.HasSuffix(x, m)` for some member `m` of `NAME`.
  - `x contains NAME` (`set` or `phrases`): true iff `strings.Contains(x, m)` for some member `m` of `NAME`.
- **Example:**
  ```fari
  set lite "scout explore inventory summarize lint index triage"
  set risky_words "race deadlock"
  set suffixes ".go .fari"
  phrases risky "race condition, lock free, split brain"

  if name in lite and not (text contains risky)
      if any purpose in lite or name starts lite
          grant "trivial" because "lite signal"
      end
  end
  if all tags in lite and none tags in risky_words and path ends suffixes
      rest
  end
  ```
- **Error cases:** Empty `set ""` or whitespace-only `set "   "`; empty `phrases ""` or empty trimmed item (`"a, , b"`, `"a,"`, `",a"`); literal `> 2,048` bytes; duplicate/reserved set name; unknown set/phrases name; using `any`/`all`/`none` with a `phrases` name instead of a `set` name; runtime non-printable-ASCII payload (odd length or byte outside `0x20..0x7E`).

### 5.7 `match`

- **Grammar:**
  ```ebnf
  match_bind := IDENT "=" "match" col_list NEWLINE
                match_val_row+
                ["recourse" ["as" IDENT] "->" (value_expr | fail_stmt) NEWLINE]
                "end"
  match_stmt := "match" col_list NEWLINE
                match_cmd_row+
                ["recourse" ["as" IDENT] NEWLINE stmt+]
                "end"
  col_list      := value_expr ("|" value_expr)*
  match_val_row := cell ("|" cell)* "->" (value_expr | fail_stmt) NEWLINE
  match_cmd_row := cell ("|" cell)* "->" simple_stmt NEWLINE
  cell          := "_"
                 | literal
                 | ["not"] ("==" | "!=" | "<" | "<=" | ">" | ">=") value_expr
                 | ["not"] "between" value_expr "and" value_expr
                 | ["not"] "empty"
                 | ["not"] ("in" | "starts" | "ends" | "contains") IDENT
                 | ("any" | "all" | "none") "in" IDENT
  ```
- **Semantics:** Evaluates each column expression in `col_list` once, left-to-right. Tests rows top-to-bottom; a row matches iff every cell matches its column (AND across columns). `_` matches any value without decoding it. Each non-`_` cell is checked for compile-time unit-kind compatibility against its column's kind (matching [Section 6.3](#63-numbers-arithmetic-and-unit-literals)). The **first matching row wins** and executes only its right-hand side. The **last row must consist solely of `_` cells** (total coverage). A `match` counts as **1 instruction per row** (plus header/recourse) toward `Instructions` and `ExpandedWork`, and **1 branch point** toward `StreamIfs` (96) regardless of row count. In `match_bind`, the bound name's static `value.count` is the max across non-failing rows, and all non-failing row RHS expressions (plus any non-failing `recourse` RHS) must have compatible compile-time kinds (the bound name takes the unified known kind, or `untagged` if all are `untagged`).
- **Example:**
  ```fari
  pin = match strict | spill | explicit
      <01> | <01> | _    -> fail "strict_model_pin and allow_spillover are mutually exclusive"
      _    | _    | <00> -> "none"
      <01> | _    | <01> -> "strict"
      _    | <00> | <01> -> "strict"
      _    | _    | _    -> "soft"
  end
  answer = a <say> $pin
  serve /pin $answer
  ```
- **Error cases:** Missing `end`; zero rows; row cell count does not equal column count; last row is not all `_`; unreachable row after an earlier all-`_` row (compile error); `rest` on RHS of `match_bind`; unit-kind mismatch between a cell and its column or across non-failing `match_bind` rows (compile error); duplicate/reserved target `IDENT` in `match_bind`; column count mismatch or exceeding `V1.StreamIfs` branch points; runtime error evaluating a column or the winning row's RHS (caught by optional `recourse` if catchable).

### 5.8 `fail`

- **Grammar:** `fail_stmt := "fail" value_expr ["unless" cond]`
- **Semantics:** Signals a catchable failure with the decoded printable-ASCII message `value_expr`. If caught by an enclosing or inline `recourse` handler (or retried by `encore`), control transfers there; otherwise the program exits with that error (no routes served, no memory writes committed, no WAV written).
- **Example:** `fail "strict_model_pin and allow_spillover are mutually exclusive"`
- **Error cases:** Missing message; runtime non-printable-ASCII message (fails closed with `"invalid failure message"`).

### 5.9 Generated Go library signature

#### Current behaviour

`wire/compiler/library.go` (`CompileGoLibrary`, line 25; `libraryEmitter.emit`, line 150) emits a standalone Go file importing only `errors` (and `slices` if used):
- Without `-route`: `type RunResult struct { Last []uint16; Routes map[string]string }` and `func Run(input []uint16) (RunResult, error)`.
- With `-route /path`: `func Run(input []uint16) (string, error)` (using direct returns when `returnsRoute`, line 71, holds).
- `-func Name` renames both `Run` and `RunResult`.

#### Fari 2 signature

When a `fari 2` program declares **named `input`s**, `CompileGoLibrary` emits (with only Go standard library imports: `errors`, plus `math/bits`, `slices`, `strings` only when referenced):

1. **Input struct** `<Func>Input` and **`Default<Func>Input() <Func>Input`**, with one exported field per declared `input NAME DEFAULT` (converting `snake_case` to `PascalCase`, e.g. `max_paths` → `MaxPaths`). Field Go type matches the default literal's form (no extra type annotations in `.fari`; settled in [Section 11, item 9](#11-open-issues)):
   - `glyph_lit` (`<00>`) → `[]uint16` (`nil` treated as the declared default; otherwise validated `len <= 4096` and each symbol `<= 15`).
   - `num_lit` / `unit_lit` (`3`, `90s`, `4%`) → `uint64` in the unit kind's canonical base (`plain` integer, whole percent points, milliseconds for `duration`, integer count for `count`, bytes for `size`; unit-kind checking is purely compile-time inside `.fari`). No `nil` sentinel; callers start from `Default<Func>Input()` when overriding a subset so `0` is unambiguous.
   - `string_lit` (`"scout_repo"`) → `string` (validated `len <= 65536` per `limits.V1.InputTextBytes` and printable ASCII `0x20..0x7E`; callers start from `Default<Func>Input()` so `""` is unambiguous).
   - `bool_lit` (`true`, `false`) → `bool` (no `nil` sentinel; callers start from `Default<Func>Input()` so `false` is unambiguous).
2. **Result struct** `<Func>Result` (when `-route` is omitted):
   ```go
   type DecideResult struct {
       Pin      string            // one field per single-segment route `^/[a-z][a-z0-9_]*$` (`bool` for boolean routes; §6.8.1)
       Last     []uint16          // last completed payload
       Routes   map[string]string // all served routes (without HTTP trailing newline; "true"/"false" for boolean routes)
       Ruling   string            // "grant", "deny", "defer", "escalate", or ""
       Value    string            // optional ruling payload (printable ASCII), or "" (`bool` when all explicit ruling values are bool; §6.8.1)
       Reason   string            // from `because`, or ""
       Recourse []string          // ordered fallback ladder from `recourse`, or nil
   }
   ```
   Multi-segment routes (e.g. `/a/b`) or routes containing `-` appear only in `Routes`. A single-segment route whose `PascalCase` name collides with another route or with `Last`, `Routes`, `Ruling`, `Value`, `Reason`, or `Recourse` is a compile error.
3. **Function signatures:**
   - Without `-route`: `func Decide(in DecideInput) (DecideResult, error)`
   - With `-route /pin`: `func Decide(in DecideInput) (string, error)` (or `(bool, error)` when `/pin` is a boolean route; see [Section 6.8.1](#681-boolean-literals-and-results-true-false)).
   - For files containing named `decision NAME ... end` blocks, one set of `<Name>` / `<Name>Input` / `Default<Name>Input` / `<Name>Result` declarations is emitted per decision in the same output file (see [Section 6.8.2](#682-named-decisions-decision)).
   - If a `fari 2` program declares **no** named inputs, the input parameter remains `input []uint16` (validated up to `4,096` symbols) and `<Func>Result` gains the same `Ruling`/`Value`/`Reason`/`Recourse` and single-segment route fields.
   - `fari 1` output is completely unchanged.

**Example generated signature** (for `member_pin` with `-package swarm -func DecidePin`):

```go
type DecidePinInput struct {
    Strict   []uint16
    Spill    []uint16
    Explicit []uint16
}

func DefaultDecidePinInput() DecidePinInput {
    return DecidePinInput{
        Strict:   []uint16{0},
        Spill:    []uint16{0},
        Explicit: []uint16{0},
    }
}

type DecidePinResult struct {
    Pin      string
    Last     []uint16
    Routes   map[string]string
    Ruling   string
    Value    string
    Reason   string
    Recourse []string
}

func DecidePin(in DecidePinInput) (DecidePinResult, error)
```

Actor and memory programs remain executable-only (`wire/compiler/library.go:39,202`).

## 6. Decision vocabulary and build order

### 6.1 Rulings

All four ruling statements share one grammar and set the program's single ruling on the result (`Ruling`, `Value`, `Reason`). At most one ruling may execute per run; executing a second ruling fails closed (`"duplicate ruling"`), mirroring duplicate `serve` registration (`wire/stage/http.go:29–31`). `VALUE` (if present) must decode as printable ASCII (`<= 65,536` symbols).

```ebnf
ruling_stmt := ("grant" | "deny" | "defer" | "escalate")
               [value_expr] ["because" value_expr] ["unless" cond]
```

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `grant` | `grant [value_expr] [because value_expr] [unless cond]` | Records `Ruling = "grant"` (approved/allowed) with optional `Value` and `Reason`. | `grant "soft" because "default worker"` | Duplicate ruling in one run; non-ASCII `Value` or `Reason`; invalid `cond`. |
| `deny` | `deny [value_expr] [because value_expr] [unless cond]` | Records `Ruling = "deny"` (rejected/blocked) with optional `Value` and `Reason`. | `deny because "budget exhausted"` | Same as `grant`. |
| `defer` | `defer [value_expr] [because value_expr] [unless cond]` | Records `Ruling = "defer"` (postpone/re-queue) with optional `Value` and `Reason`. | `defer "later" because "cooldown active"` | Same as `grant`. |
| `escalate` | `escalate [value_expr] [because value_expr] [unless cond]` | Records `Ruling = "escalate"` (hand to higher tier/reviewer) with optional `Value` and `Reason`. | `escalate "critical" because "security tag"` | Same as `grant`. |
| `unless` | `simple_stmt "unless" cond` | Executes `simple_stmt` (ruling, `fail`, `serve`, or `recourse` ladder) only when `cond` evaluates to `false`. | `grant "fast" unless risky_flag == <01>` | Missing `cond`; attached to a block header or wire send; duplicate `unless` on one line. |
| `because` | `... "because" value_expr` | Attaches a printable-ASCII reason to a ruling (stored in `Reason`) or to `expect` (appended to the failure message). | `expect n >= 1 because "no candidates"` | Missing `value_expr`; standalone `because`; non-ASCII reason at runtime. |

### 6.2 Recourse and preference

`recourse` has two syntactically distinct, unambiguous forms (confirmed in Round 3). Catchable failures are `fail`, `expect` failure, arithmetic overflow/underflow/division-by-zero/range errors, invalid numeric decoding, invalid non-ASCII string decoding, `quorum 0` at runtime, and `refrain` depth exhaustion. **Cryptographic, signature, wire-grammar, and transport errors are never caught by `recourse`** (preserving fail-closed transport security).

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `recourse` (a: ladder) | `recourse value_expr ("," value_expr)* ["unless" cond]` | Appends ordered printable-ASCII fallback choices to the result's `Recourse` slice for the Go host to walk. Preserves order; does not deduplicate. | `recourse "flash", "flash_lite"` | Empty item; missing expression; non-ASCII or empty string at runtime; using `as` as first expression (reserved). |
| `recourse` (b: handler) | (1) `IDENT "=" rhs "recourse" value_expr`<br>(2) In `match_bind`: `recourse ["as" IDENT] "->" (value_expr \| fail_stmt)`<br>(3) In `match_stmt`, `encore`, `refrain`, or once at program tail: `recourse ["as" IDENT] NEWLINE stmt+` before `end` | Runs when the guarded RHS/block hits a catchable failure—or, for inline (1) on `await ... any`, when `any` returns an empty word. Optional `as IDENT` binds the failure reason (empty string for empty `await ... any`). A failure inside a `recourse` block is not caught by the same block. Streams must close before entry/exit (`c.finish()`). | `pin = match a \| b`<br>`    <01> \| <01> -> fail "conflict"`<br>`    _ \| _ -> "soft"`<br>`recourse as err -> "none"`<br>`end` | Duplicate `recourse` block on the same construct; attached to a wire send; unclosed stream; empty block (use `rest`); duplicate/reserved `as` name; missing `return`/`fail` inside a `refrain`'s `recourse`. |
| `prefer ... over` | `prefer value_expr "over" value_expr ("over" value_expr)*` or 2-way `prefer value_expr "over" value_expr ("if" \| "unless") cond` | Multi-way: evaluates left-to-right and returns the first non-empty word (or `""` if all empty). 2-way with `if` (`unless`): returns first operand if `cond` is true (`false`) and first is non-empty, else second. All operands must have compatible compile-time kinds. | `pick = prefer primary over "flash" over "lite"`<br>`tier = prefer "flash" over "pro" unless strict == <01>` | Missing `over`; fewer than two operands; `if`/`unless` on a 3+ operand chain (use `match` or `if`); conflicting compile-time unit kinds across operands (compile error). |
| `best of ... by` | `best of cand ":" value_expr ("," cand ":" value_expr)* "by" ("highest" \| "lowest") [tiebreak_clause]` | Evaluates each candidate's score as a canonical `uint64` and returns the candidate `cand` (`value_expr`) with the highest or lowest score. All score expressions must share one compatible numeric unit kind, and all candidate values must share one compatible kind. | `pick = best of "pro" : p, "flash" : f by highest` | Zero candidates; missing `:` or `by`; order other than `highest`/`lowest`; mismatched compile-time unit kinds across scores or candidates (compile error); non-`uint64` score at runtime (fails closed). |
| `tiebreak` | `tiebreak ("first" \| "last" \| "lexical" \| "fail")` | Optional suffix on `best of ... by` selecting deterministic tie resolution: `first` (default, earliest listed), `last` (latest listed), `lexical` (smallest symbol slice via `slices.Compare`), or `fail` (catchable failure `"tie in best of"`). | `pick = best of "a" : s1, "b" : s2 by lowest tiebreak lexical` | Used outside `best of`; unknown mode; runtime tie under `tiebreak fail`. |

### 6.3 Numbers, arithmetic, and unit literals

All arithmetic uses bounded unsigned 64-bit integers (`uint64`, `0 .. math.MaxUint64`). No floats, no negatives, no wraparound, no saturation. All failures are catchable by `recourse`.

**Precedence (highest to lowest):** `( ... )` → unary/call (`min`, `max`, `count of`, `first of`, `after`, `lower`, `trim`, `replied`, `members`, `refrain(...)`) → `times`, `divided by`, `percent of` (left-associative) → `plus`, `minus` (left-associative) → `prefer ... over`.

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `plus` | `value_expr "plus" value_expr` | Unsigned addition (`bits.Add64`). Operands must share one numeric unit kind `U` → `U`. | `total = base plus extra` | Mismatched unit kinds or `text` operand (compile error); overflow (`a + b > 2^64 - 1`) fails closed; non-`uint64` operand fails closed. |
| `minus` | `value_expr "minus" value_expr` | Unsigned subtraction (`bits.Sub64`). Operands must share one numeric unit kind `U` → `U`. | `left = quota minus used` | Mismatched unit kinds or `text` operand (compile error); underflow (`a < b`) fails closed; non-`uint64` operand fails closed. |
| `times` | `value_expr "times" value_expr` | Unsigned multiplication (`bits.Mul64`). `U times plain` → `U` and `plain times U` → `U` (no compound units). | `cost = units times rate` (at least one `plain`) | Both operands have non-`plain` unit kinds or either is `text` (compile error); overflow (`hi != 0`) fails closed; non-`uint64` operand fails closed. |
| `divided by` | `value_expr "divided by" value_expr` | Unsigned integer floor division `floor(a / b)` (truncating toward zero). `U divided by plain` → `U`; `U divided by U` → `plain` (dimensionless ratio). *(Settled in [Section 11, item 5](#11-open-issues).)* | `share = total divided by workers`<br>`ticks = 6h divided by 90s` | **Divisor `0` fails closed** (`"division by zero"`, catchable by `recourse`); incompatible unit kinds (e.g. `90s divided by 4%` or `100 divided by 90s`) or `text` operand (compile error); non-`uint64` operand fails closed. |
| `percent of` | `value_expr "percent of" value_expr` | Computes `floor((a * b) / 100)` using 128-bit intermediate `bits.Mul64(a, b)` followed by `bits.Div64(hi, lo, 100)`. Left operand must be `percent`, `plain`, or `untagged`; right operand has any numeric kind `U` (or `untagged`); result keeps kind `U`. (Divisor is fixed at 100, so divide-by-zero cannot occur.) | `need = 67 percent of members round` | Left operand is `duration`/`count`/`size` or either operand is `text` (compile error); quotient overflow (`hi >= 100`, i.e. `floor(a*b/100) > 2^64 - 1`) fails closed; non-`uint64` operand fails closed. (Floor rounding settled in [Section 11, item 4](#11-open-issues).) |
| `min` | `min "(" value_expr ("," value_expr)+ ")"` | Returns the smallest of 2 or more canonical `uint64` operands sharing one numeric unit kind `U` → `U`. | `cap = min(requested, 80k)` (`requested` is `count`) | Fewer than 2 arguments; missing parentheses; mismatched unit kinds or `text` operand (compile error); non-`uint64` operand. |
| `max` | `max "(" value_expr ("," value_expr)+ ")"` | Returns the largest of 2 or more canonical `uint64` operands sharing one numeric unit kind `U` → `U`. | `floor = max(rate, 4%)` (`rate` is `percent`) | Fewer than 2 arguments; missing parentheses; mismatched unit kinds or `text` operand (compile error); non-`uint64` operand. |
| `between` | `value_expr "between" value_expr "and" value_expr` | Inclusive numeric predicate: `lo <= x && x <= hi`. All three operands must share one numeric unit kind. The `and` belongs to `between` (operands are value expressions, so `x between 1 and 10 and y == 2` is unambiguous). | `if elapsed between 90s and 6h` (`elapsed` is `duration`) | Missing `and`; mismatched unit kinds or `text` operand (compile error); non-`uint64` operand; inverted range `lo > hi` fails closed (`"invalid between range"`, settled in [Section 11, item 4](#11-open-issues)). |

**Unit literals:** `unit_lit := num_lit unit_suffix` (no space between digits and suffix; converted at compile time to a canonical `uint64` word, failing at compile time if the scaled product overflows `uint64`).

| Suffix | Unit kind | Base / multiplier | Example → `uint64` |
| --- | --- | ---: | --- |
| `%` | `percent` | `1` (whole percent points) | `4%` → `4` |
| `ms`, `s`, `m`, `h`, `d` | `duration` | ms: `1`, `1_000`, `60_000`, `3_600_000`, `86_400_000` | `90s` → `90000`, `6h` → `21600000` |
| `k`, `M`, `G` | `count` | `1_000`, `1_000_000`, `1_000_000_000` | `80k` → `80000` |
| `KiB`, `MiB`, `GiB` | `size` | bytes: `1024`, `1048576`, `1073741824` | `32KiB` → `32768` |
| *(none)* | `plain` | `1` (also `count of`, `replied`, `members`, `index`, `await ... count`) | `3` → `3` |

**Compile-time checked unit kinds (Round 4A):** Units are **checked at compile time**, not untyped multipliers (settled in [Section 11, item 3](#11-open-issues)). The compiler tracks five numeric unit kinds—`percent`, `duration`, `count`, `size`, and `plain` (`count` for decimal `k`/`M`/`G` and `size` for binary `KiB`/`MiB`/`GiB` are kept distinct so decimal item counts cannot silently mix with binary byte sizes)—plus `text` (`string_lit` including `""`, `first of`, `after`, `lower`, `trim`), `bool` (`true`, `false`), and `untagged` (glyph literals, wire frame receipts, `await` / `await ... all|any`, and `memory` recalls). Unit kinds are inferred solely from literals and operators (no user-written type declarations in `.fari`) and erased to canonical big-endian `uint64` on the wire (zero runtime tag bits). Declare a zero-default `input` with a suffix (`0%`, `0ms`/`0s`, `0k`, `0KiB`) to assign its unit kind.

- **Compatibility rule:** `untagged` is compatible with any single kind `K` and adopts `K` in symmetric operators (`plus`, `minus`, `min`, `max`, `prefer`, `match_bind`); two `untagged` values yield `untagged`. `text` is rejected in all numeric operators and ordered comparisons. Any mismatch between two distinct known kinds is a **compile error**:
  - `plus`, `minus`, `min`, `max`, `between`: all operands must share the same numeric kind `U` → `U` (`bool` for `between`).
  - `<`, `<=`, `>`, `>=`, `==`, `!=`: both operands must share the same kind (`90s == 90000ms` is valid and `true`; `4% == 4`, `4% == 4ms`, `90s < 80k`, `80k plus 32KiB`, and `90s == "90s"` are all **compile errors**).
  - `times`: `U times plain` → `U`, `plain times U` → `U` (and `U` with `untagged` → `U`). Multiplying two non-`plain` kinds (e.g. `4% times 90s`, `2s times 3s`) is a **compile error** (no compound units; use `4% percent of 90s` for percentages of a unit).
  - `divided by`: `U divided by plain` → `U`; `U divided by U` → `plain` (dimensionless ratio, e.g. `6h divided by 90s` → `240` of kind `plain`); `U divided by V` when both are known, `V != plain`, and `U != V` (including `100 divided by 90s`) is a **compile error** (no inverse units). If either operand is `untagged`, the result is `untagged`.
  - `percent of`: left must be `percent`, `plain`, or `untagged` (`duration`/`count`/`size` is a **compile error**); right may be any numeric kind `U` (or `untagged`); result is `U` (or `untagged`).
  - `match` / `prefer ... over` / `best of`: `match` cells must match their column's kind; non-failing `match_bind` rows and `prefer` operands must unify to one compatible kind; `best of` scores must share one numeric kind and candidates must share one compatible kind.
  - `quorum` / `majority` / `unanimous` threshold `N`: must be `plain` (or `untagged`). `within`: must be a `duration` literal `> 0`.
  - `refrain`: checked per call site by argument-kind tuple (see [Section 6.6](#66-reuse-music-and-bounded-recursion)).

**Example (checked units and `divided by`):**

```fari
fari 2
input elapsed 0s
input budget  6h
input share   0%
input items   0k

if elapsed between 90s and budget and share >= 4%
    left = budget minus elapsed
    ticks = left divided by 90s
    cap = min(items, 80k)
    expect ticks >= 1 and cap <= 80k
    grant because "within window"
else
    deny because "out of window"
end
```

*(Compile errors: `4% plus 90s`, `4% == 4`, `80k plus 32KiB`, `90s times 2s`, `100 divided by 90s`, `90s percent of 100`.)*

Error cases: unknown suffix (e.g. `4x`, `10KB`); space before suffix (`90 s`); scaled value `> 2^64 - 1`; leading zeros (`04%`); any unit-kind mismatch above (compile error); `text` operand in a numeric operator (compile error).

### 6.4 Logic and lists

**Condition precedence (highest to lowest):** `( cond )` → `not` → `and` (short-circuit) → `or` (short-circuit).

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `and` | `cond "and" cond` | Short-circuit logical conjunction; right side is not evaluated if left is `false`. | `if a >= 1 and b >= 1` | Non-boolean operand (bare word without predicate is rejected). |
| `or` | `cond "or" cond` | Short-circuit logical disjunction; right side is not evaluated if left is `true`. | `if empty heard or heard == "no"` | Non-boolean operand. |
| `not` | `"not" cond` | Logical negation. | `if not (text contains risky)` | Missing `cond`; non-boolean operand. |
| `all ... in` | `"all" value_expr "in" IDENT` | True iff printable-ASCII `value_expr` has `>= 1` whitespace-separated word and all belong to `set` `IDENT`. See [Section 5.6](#56-word-sets-set-phrase-sets-phrases-and-set-tests). | `if all labels in safe` | Unknown `IDENT`; `IDENT` is `phrases` instead of `set`; non-ASCII payload. |
| `none ... in` | `"none" value_expr "in" IDENT` | True iff no whitespace-separated word of `value_expr` belongs to `set` `IDENT` (`true` on empty). | `if none labels in blocked` | Same as `all ... in`. |
| `ends` | `value_expr "ends" IDENT` | True iff printable-ASCII `value_expr` ends with a member of `set` or `phrases` `IDENT`. | `if file ends ext_set` | Unknown `IDENT`; non-ASCII payload. |
| `empty` | `"empty" value_expr` | True iff `len(value_expr) == 0` (0 symbols; whitespace `" "` has 2 symbols and is **not** empty). | `if empty heard` | Missing operand; provisional/cancelled receipt. |
| `first of` | `"first of" value_expr` | Splits printable-ASCII `value_expr` on ASCII whitespace (`strings.Fields`) and returns the first word (compile-time kind `text`, static `value.count` equal to the operand's `count`), or the empty word `""` (0 symbols) if `value_expr` has 0 words. *(Tier 2; Round 4B.)* | `head = first of labels` (`"scout lint triage"` → `"scout"`; `""` or `"   "` → `""`) | Missing operand; known numeric unit-kind operand (compile error); provisional/cancelled receipt; non-printable-ASCII payload at runtime (odd nibble count or byte outside `0x20..0x7E`, fails closed, catchable by `recourse`). |
| `after` | `"after" value_expr` | Splits printable-ASCII `value_expr` on ASCII whitespace (`strings.Fields`) and returns all words after the first, joined by a single ASCII space `0x20` (`strings.Join(fields[1:], " ")`; compile-time kind `text`, static `value.count` equal to the operand's `count`), or `""` (0 symbols) if `value_expr` has 0 or 1 words. *(Tier 2; Round 4B.)* | `tail = after labels` (`"scout lint triage"` → `"lint triage"`; `"a   b  c"` → `"b c"`; `"scout"` → `""`) | Same as `first of`. |
| `count of` | `"count of" value_expr` (words) or `"count of" IDENT [value_expr]` (tally) | On a word: canonical `uint64` (`plain`) count of whitespace-separated words in printable-ASCII `value_expr` (`len(strings.Fields(...))`). On a `tally` binding: total substantive votes `V`, or with `value_expr`, count of substantive votes matching that word. | `n = count of labels`<br>`yes = count of votes "yes"` | Known numeric unit-kind operand (compile error); non-ASCII word (for word form); unknown name; passing a second argument for a non-tally word. |

### 6.5 Voting for pools

Valid in `fari 2` actor programs alongside [Section 7](#7-pooled-actors). Let `M = members round` (pool size), `R = replied round` (verified replies before deadline, including `abstain`), `A` = abstentions, and `V = R - A` = substantive votes (votes cast). Per Round 4C, `majority` and `unanimous` evaluate over votes cast `V` and **require** a `quorum` clause to be stated inline; omitting it is a compile error.

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `abstain` | `"abstain"` (inside `when` handler) | Replies as an explicit abstention, encoded on the wire as a verified empty `<which>` (`Kind: "which", Tokens: nil`, `wire/link/dialogue.go:80`). Counts in `replied`, excluded from substantive votes `V`. | `when singer receives <say> as q`<br>`    if index == 0`<br>`        abstain`<br>`    else`<br>`        reply <echo> "yes"`<br>`    end`<br>`end` | Used outside a `when` handler; given arguments (`abstain "x"`). |
| `tally` | `IDENT "=" "tally" IDENT ["within" unit_lit]` | Consumes group ticket once (alternative to `await ... all\|any\|count`). Waits until all members finish or deadline expires, canceling stragglers. Failed/late members are not errors. Records `replied` and `members` and binds an immutable vote-tally handle `IDENT` (inspectable by `quorum`, `majority`, `unanimous`, `veto`, `count of`). | `votes = tally round within 5s` | Unknown/consumed/singleton ticket; duplicate/reserved target `IDENT`; passing `$votes` as a wire word; non-duration `within` literal (must use `ms`/`s`/`m`/`h`/`d`, `> 0`). |
| `quorum` | `"quorum" IDENT [atom] value_expr` | Predicate on `tally` binding `IDENT` (`atom` is a `literal` or `IDENT`). With 1 threshold `N` (`plain` or `untagged`): true iff `V >= N`. With `WORD` and `N`: true iff `count(WORD) >= N` (excluding abstentions unless `WORD` is empty `""`). | `if quorum votes 6667`<br>`if quorum votes "yes" 6667` | Non-tally `IDENT`; non-`plain` unit kind on `N` (compile error); non-`uint64` threshold `N`. |
| `majority` | `"majority" IDENT atom "quorum" value_expr` | Predicate over votes cast `V = R - A` with mandatory quorum threshold `N` (`atom` is a `literal` or `IDENT`; `N` is `plain` or `untagged`): true iff `N >= 1`, `V >= N`, and `2 * count(WORD) > V` (checked without overflow as `count(WORD) > V / 2`). Abstentions are excluded from `V`. *(Round 4C; settled in [Section 11, item 14](#11-open-issues).)* | `if majority votes "yes" quorum 6667` | **Omitting `quorum value_expr` (compile error)**; literal `quorum 0` (compile error); non-tally `IDENT`; non-`plain` unit kind on `N` (compile error); non-atom `WORD` (bind to a local name first); runtime `N == 0` or non-`uint64` `N` (fails closed, catchable by `recourse`). |
| `unanimous` | `"unanimous" IDENT atom "quorum" value_expr` | Predicate over votes cast `V = R - A` with mandatory quorum threshold `N`: true iff `N >= 1`, `V >= N`, and `count(WORD) == V` (every substantive vote equals `WORD`; abstentions ignored; pair with `replied round == members round` for full attendance). *(Round 4C; settled in [Section 11, item 14](#11-open-issues).)* | `if unanimous votes "ok" quorum 6667` | Same as `majority` (**omitting `quorum value_expr` is a compile error**; literal `quorum 0` is a compile error; non-tally `IDENT`; non-`plain` `N`; runtime `N == 0` or non-`uint64` `N` fails closed). |
| `veto` | `"veto" IDENT value_expr` | Predicate: `count(WORD) >= 1` (at least one substantive reply equaled `WORD`). | `if not veto votes "block"` | Non-tally `IDENT`. |

### 6.6 Reuse, music, and bounded recursion

| Word | Grammar | Meaning | Example | Error cases |
| --- | --- | --- | --- | --- |
| `refrain` | `refrain IDENT "(" [IDENT ("," IDENT)*] ")" ["depth" UINT] NEWLINE stmt+ ["recourse" ["as" IDENT] NEWLINE stmt+] "end"`<br>Return: `return value_expr`<br>Call: `IDENT "(" [value_expr ("," value_expr)*] ")"` | Pure, named, value-returning reusable block (no wire sends, `serve`, `memory`, rulings, or actor ops). Parameters are passed by value (immutable word copies); earlier `set` and `phrases` constants are readable. Declared at top level before statements; may call earlier `refrain`s and (with `depth N`) **itself**. Mutual recursion is forbidden. Callable in stream/decision programs, Go libraries, and actor handlers/scripts. | See recursion examples below. | Duplicate/reserved name or parameter; duplicate parameter; wrong arity; missing `return`/`fail` on any control path; side-effecting op inside body; mutual recursion; self-call without `depth N`; `depth` `0` or `> 4,096` or non-literal; no static base-case path; unit-kind mismatch at a call site, self-call, or across return paths (compile error); work budget overflow; runtime depth `> N` fails closed (catchable). |
| `encore` | `encore UINT NEWLINE stmt+ ["recourse" ["as" IDENT] NEWLINE stmt+] "end"` | Bounded retry: runs body up to `1 + N` attempts (`1 <= N <= limits.V1.Restarts = 256`; 1 initial + up to `N` retries) on **catchable failures only** (never on wire/signature/transport errors, preserving `wire/link/pair.go:230–231`). Stops on first success; after `N + 1` failures runs optional `recourse` or propagates last error. Streams must close before entry/exit (`c.finish()`); no `clarify` citing outer questions; no `serve` or `spawn`. In actor programs, per-attempt runtime tickets get `__try<k>` suffix and reserve `N + 1` tickets per send against `V1.Tickets`. | `encore 2`<br>`    r = send a to choir <say> "go"`<br>`    yes = await r count "ok" within 2s`<br>`    expect yes >= 3`<br>`recourse as err`<br>`    deny because err`<br>`end` | `N < 1` or `N > 256` or non-literal; empty body; `(N + 1) * bodyWork` exceeds `V1.ExpandedWork`; ticket reservation exceeds `V1.Tickets`; unclosed stream; outer `clarify`; `serve`/`spawn` inside body. |
| `rest` | `"rest"` | Explicit do-nothing statement. Succeeds, emits no frame and no code. Solves `"empty branch"` (`wire/compiler/compiler.go:294`) for intentionally blank `if`, `else`, `recourse`, or `match_stmt` arms. Charges 1 line and 1 work unit. | `if dry_run == <01>`<br>`    rest`<br>`else`<br>`    grant "go"`<br>`end` | Given arguments (`rest 1`); used inside an actor `when` handler (every handler branch must `reply` or `abstain`, `wire/compiler/actors.go:126`); used as RHS of `match_bind`. |

#### `refrain` recursion: depth bound, fail-closed rule, and work budget

1. **Syntax & arity:** Parameters are comma-separated `IDENT`s in `(...)` (0 to 16 parameters). Every control path through the body (and through an optional `recourse` block) must reach `return value_expr` or `fail`.
2. **Depth limit:** A non-recursive `refrain` omits `depth` (effective depth 1). A self-calling `refrain` **must** declare `depth N` where `N` is a compile-time integer literal `1 <= N <= limits.V1.LoopCount` (4,096). `N` is the maximum call-stack depth inclusive of the initial call (depth 1).
3. **Compile-time checks:**
   - Reject mutual recursion (a `refrain` may only call refrains declared earlier plus itself).
   - Reject self-calling `refrain`s with no static base-case path (at least one path must reach `return` or `fail` without a self-call).
   - Reject `depth` on a non-recursive `refrain` (`"depth is only valid on a recursive refrain"`) to catch dead annotations.
4. **Runtime check (fail closed):** Generated code passes a hidden `depth int` (starting at `1`). On entry: `if depth > N { return zero, errors.New("refrain NAME exceeded depth N") }`. The call fails closed before running the body; an enclosing `recourse` (or `encore`) may catch it.
5. **Work-budget accounting (charged statically to `V1.ExpandedWork = 4,096`):**
   - `bodyWork(f)` is the expanded work of `f`'s body (using `compiler.go:184` and `loop.go:135–138`), where a call to an earlier refrain `g` counts as `totalWork(g)` and each self-call counts as `1` (not re-expanded).
   - `k = maxSelfCalls(f)` is the maximum number of self-calls on any single control path through `f`'s body (taking `max` across `if`/`else`/`match` arms, multiplying by `M` inside `repeat M`).
   - Total worst-case work of one outer call to `f`:
     - `k == 0`: `totalWork(f) = bodyWork(f)`.
     - `k == 1` (linear recursion): `totalWork(f) = N * bodyWork(f)`.
     - `k >= 2` (branching recursion): `totalWork(f) = ((k^N - 1) / (k - 1)) * bodyWork(f)`.
   - Computed with overflow-checked `uint64` arithmetic; if it overflows or exceeds `limits.V1.ExpandedWork` (4,096), compilation fails—even if `f` is never called.
   - Each call site adds `totalWork(f)` to the caller's `c.work` (and multiplies by loop count `M` inside `repeat M`, and by `N + 1` inside `encore N`).
   - `refrain` declarations also count their source lines toward `limits.V1.Instructions` (4,096).
6. **Compile-time unit-kind checking:** Each call site checks the `refrain` body for its argument-kind tuple `(k_1, ..., k_m)` and memoizes the inferred return kind (so one `refrain` works across unit kinds without static type declarations, e.g. a parameterized `backoff(remaining, floor, left)` on `plain` or `duration` budgets). Every self-call must pass the same kind tuple `(k_1, ..., k_m)` as the enclosing instantiation (compile error on mismatch). The return kind is inferred from non-recursive `return` statements, and every return path (including those carrying a self-call result) must unify to one compatible kind. Every `refrain` is also checked once with all-`untagged` parameters so internal mismatches such as `4% plus 90s` are rejected even when the `refrain` is never called.

**Example (bounded linear recursion):**

```fari
fari 2
input budget 100
input steps  3

refrain backoff(remaining, left) depth 16
    if left == 0 or remaining <= 10
        return remaining
    end
    half = 50 percent of remaining
    next = left minus 1
    out = backoff(half, next)
    return out
end

floor = backoff(budget, steps)
if floor >= 15
    grant because "within reserve"
else
    deny because "below reserve"
end
```

(`bodyWork = 6`, `k = 1`, `N = 16` → `totalWork = 96 <= 4,096`.)

**Example (bounded list walk with `first of` and `after`, Tier 2):**

```fari
fari 2
input tags "scout lint triage"
set allow "scout lint index triage"

refrain count_allowed(items) depth 16
    head = first of items
    if empty head
        return 0
    end
    tail = after items
    sub = count_allowed(tail)
    if head in allow
        total = sub plus 1
        return total
    end
    return sub
end

matched = count_allowed(tags)
if matched >= 2
    grant because "enough allowed tags"
else
    deny because "too few allowed tags"
end
```

(`bodyWork = 9`, `k = 1`, `N = 16` → `totalWork = 144 <= 4,096`. Checking `empty head` rather than `empty items` terminates immediately on whitespace-only strings such as `"   "`.)

### 6.7 Build order (Tier 1 vs Tier 2)

Checked against the three gate-2 pilots in the plan (`member_pin_policy.go` truth table, `task_tier.go` keyword/phrase classification, and one threshold decision):

- **Tier 1 (three pilots — built in task F3):** `fari 2` header, path merging (OR-join of `answered` with no path cap, gated by equivalence tests; fallback to exact dedup + 4,096 cap), named `input`, decimal literals (canonical `uint64` big-endian nibble encoding), `==`, `!=`, `<`, `<=`, `>`, `>=`, pure local binding `name = expr`, `set`, `phrases`, `in`, `any ... in`, `starts`, `contains`, `empty`, `and`, `or`, `not`, `match` (`|`, `_`, `->`, `fail`, mandatory all-wildcard final row), standalone `fail`, `because` (on `expect`), `rest`, and the Go library named input/result structs.
- **Tier 2 (remaining vocabulary — follows Tier 1 in a dedicated task or wave):**
  - Rulings: `grant`, `deny`, `defer`, `escalate`, `unless`, `because` (on rulings).
  - Recourse & preference: `recourse` (both ladder and handler forms), `prefer ... over`, `best of ... by`, `tiebreak`.
  - Numbers & units: `plus`, `minus`, `times`, `divided by` (fail closed on zero divisor), `percent of`, `min`, `max`, `between`, unit literals (`%`, `ms/s/m/h/d`, `k/M/G`, `KiB/MiB/GiB`), and compile-time checked unit kinds (enforced whenever unit literals and numeric ops are introduced).
  - Logic & lists: `all ... in`, `none ... in`, `ends`, `first of`, `after`, `count of`.
  - Reuse & recursion: `refrain` (including `depth N` and `return`), `encore`.
  - Pool voting (depends on F4): `tally`, `abstain`, `quorum`, `majority` (requiring inline `quorum`), `unanimous` (requiring inline `quorum`), `veto`.
- **Parallel track tasks (not Tier 1/2 vocabulary):** `fari/stream/v1` (F2), pooled actors `spawn choir[N]`, `choir[i]`, `index`, group `send`, `await all|any|count`, `replied`, `members` (F4), benchmark/session pooling (F5), choir audio & RF64 WAV (F6).
- **Pilot-wave ergonomics (Round 5 — task `t2e_ergonomics`, [Section 6.8](#68-pilot-wave-ergonomics-round-5)):** `true`/`false` boolean literals and Go `bool` results, named `decision NAME ... end` blocks, `V1.InputTextBytes = 65,536`, and `lower` / `trim`.

### 6.8 Pilot-wave ergonomics (Round 5)

Added after Gate 2 (2026-12-16 22:40Z) to close the four expressiveness gaps observed in the `pilot_pin`, `pilot_tier`, and `pilot_threshold` ports while keeping `fari 1` and `fari/stream/v1` wire framing unchanged.

#### 6.8.1 Boolean literals and results (`true`, `false`)

- **Grammar:**
  ```ebnf
  bool_lit        := "true" | "false"
  bool_frame_send := IDENT "=" ("a" | "b") "<" [a-z]+ ">" bool_lit ["@" IDENT]
  ```
  `bool_lit` is accepted as a `literal` (expressions, `match` cells and rows, `prefer`, `best of` candidates), as an `input` default (`default_lit`), and as the literal payload of a frame send.
- **Meaning:** `false` encodes as `<00>` (1 symbol) and `true` encodes as `<01>` (1 symbol), matching [Section 5.1](#51-lexical-rules-and-reserved-keywords). Both carry inferred compile-time kind `bool` (`value.count = 1`), erased on the wire with no tag bits. The `bool` kind propagates through local bindings, `match_bind` rows, `prefer`, `best of` candidates, inline `recourse`, and non-streaming frame sends (`say`, `teach`, `echo`, `refer`, `clarify`); `part` and `end` produce `untagged`. Quoted `"true"` and `"false"` remain `text`. Equality (`==`, `!=`) compares exact symbol slices and accepts `bool` with `bool` or `untagged` (so `raw == true` compares `<01>`). Bare boolean identifiers are **not** conditions; write `flag == true` or `flag == false`.
  - **Go library inputs:** `input flag false` generates field `Flag bool` (no `nil` sentinel; callers start from `Default<Func>Input()`). Executables accept `-set flag=true` or `-set flag=false`.
  - **Go library routes:** A `serve /name $frame` whose receipt has kind `bool` makes `/name` a boolean route: `<Func>Result.Name` has type `bool` (for single-segment routes), and `Routes["/name"]` stores `"true"` or `"false"` so a served `false` stays distinct from an unserved route. With `-route /name`, the generated function returns `(bool, error)`. Unserved boolean routes leave `Name == false` and omit `/name` from `Routes` (or fail with `"missing route /name"` under `-route`). A second `serve` to the same boolean route fails as a duplicate even when the first value is `false`.
  - **Go library rulings:** If a program (or `decision`) has at least one ruling with an explicit value expression and every explicit ruling value has kind `bool`, `<Func>Result.Value` has type `bool` (bare rulings leave `Value == false`).
  - **Executable output and runtime decoding:** Before serving or printing a `bool` value, generated code verifies `len(w) == 1 && (w[0] == 0 || w[0] == 1)` (failing closed with `"expected boolean"` on any other word, e.g. from an `untagged` branch) and renders `"true"` or `"false"`.
- **Example:**
  ```fari
  fari 2
  input strict false
  input spill  false
  allow = match strict | spill
      true | _ -> false
      _    | true -> true
      _    | _ -> false
  end
  ans = a <say> $allow
  serve /allow $ans
  ```
- **Error cases:** Mixing `bool` with `text` or any numeric unit kind in `==`, `!=`, `match` cells, `match_bind` rows, `prefer`, `best of` candidates, or inline `recourse`; passing `bool` to `<`, `<=`, `>`, `>=`, arithmetic (`plus`, `minus`, `times`, `divided by`, `percent of`), `min`, `max`, `between`, `best of` scores, set/phrase tests, `first of`, `after`, `count of`, `lower`, `trim`, `fail`, `because`, or `recourse` ladders; serving both `bool` and non-`bool` receipts to the same route; mixing `bool` and non-`bool` explicit ruling values in the same program or `decision`; using a bare `bool` word as a condition (`if flag`); using `true`/`false` as identifiers or in `fari 1`; runtime word other than `<00>` or `<01>` decoded as `bool`; `-set flag=yes` in executable mode.

#### 6.8.2 Named decisions (`decision`)

- **Grammar:**
  ```ebnf
  decision_file := "fari 2" NEWLINE
                   input_decl*
                   set_or_phrases_decl*
                   decision_decl+
  decision_decl := "decision" IDENT NEWLINE
                   input_decl*
                   set_or_phrases_decl*
                   stmt+
                   ["recourse" ["as" IDENT] NEWLINE stmt+]
                   "end"
  ```
  `decision` is already a reserved keyword under `fari 2` (`fari 1` continues to allow `decision` as a variable and loop binding).
- **Meaning:** Each `decision NAME ... end` defines an independent decision body compiled into its own exported Go function in the same generated file, replacing a synthetic `mode` input. File-level `input`, `set`, and `phrases` declarations before the first `decision` are shared by every decision in the file; decision-local `input`, `set`, and `phrases` declarations are visible only inside that decision and cannot shadow shared names, though sibling decisions may declare the same local names with independent forms and kinds. Each decision begins with a fresh `link.Checker` (streams must finish before `end`) and its own `StreamIfs` (96) branch budget, while `Instructions` (4,096) and `ExpandedWork` (4,096) remain bounded across the entire file. Each decision must contain at least one frame send, ruling, or `recourse` ladder.
  - **Go library output:** Let `GoName = PascalCase(NAME)`. When `-func` is omitted or `"Run"` (the default in `faric` and `CompileGoLibrary`), each decision emits `<GoName>`, `<GoName>Result`, and (when it has shared or local named inputs) `<GoName>Input` and `Default<GoName>Input()`. When a non-default `-func Prefix` is supplied, `Prefix` is prepended (`<Prefix><GoName>`, etc.) to namespace multiple multi-decision files in the same package. Shared runtime helpers and shared set tables are emitted once per file with prefix `fari_<firstGoName>_`; decision-local set tables use `fari_<firstGoName>_d<index>_` to prevent collisions across files and sibling decisions. `-route` is rejected on files containing `decision` blocks.
  - **Executable output (`faric go` / `faric run -target go` / `faric check`):** Supports `-decision NAME` / `--decision NAME` (defaulting to the sole decision when there is only one; returning an error listing available decisions when omitted with two or more). `-set name=value` flags apply to the selected decision's inputs.
- **Example:** See `examples/fari2/decisions.fari`.
- **Error cases:** Mixing `decision` blocks with top-level statements or a top-level `recourse` block; declaring `memory` in a decision file; nesting `decision` inside `if`, `repeat`, `for`, `match`, `recourse`, or another `decision`; mixing `decision` with actor declarations; missing or extra tokens after `decision`; invalid, reserved, or duplicate `decision` name; colliding with a top-level `input`/`set`/`phrases` name or colliding on generated Go names (`<GoName>`, `<GoName>Input`, `<GoName>Result`, `Default<GoName>Input`); shadowing a shared `input`/`set` or colliding on a Go input field name inside a decision; `input` or `set`/`phrases` placed after body statements inside a decision; empty decision or decision with no frame send, ruling, or `recourse` ladder; missing `end`, stray `else`, or unclosed stream; passing `-route` with a decision file; using `decision` blocks in `fari 1`; unknown or omitted `-decision` (when `>= 2` decisions) at executable runtime.

#### 6.8.3 Larger named text inputs (`V1.InputTextBytes = 65,536`)

- **Grammar:** Unchanged (`input NAME string_lit`).
- **Meaning:** Named string inputs accept up to `limits.V1.InputTextBytes` (`65,536`) printable ASCII bytes (`0x20..0x7E`, encoded as up to 131,072 4-bit symbols) at runtime in both Go libraries and `-set name=value` CLI flags. Quoted literals in source—including `input` defaults, `set`, `phrases`, `a <say> "..."`, and inline string literals—keep the `limits.V1.LiteralBytes` (`2,048` bytes) cap. Named and unnamed glyph inputs keep `limits.V1.InputSymbols` (`4,096` symbols). Wire protocol `fari/stream/v1` is unchanged (`FrameSymbols = 4,096` symbols = 2,048 bytes per frame; `StreamSymbols = 65,536` symbols = 32,768 bytes per assembled stream). In Go library mode (local evaluation with no wire frames), values up to 65,536 bytes work across `==`/`!=`, `empty`, set/phrase tests, `lower`, `trim`, `first of`, `after`, `count of`, `match`, `prefer`, `best of`, and `serve`; `ruling` `Value` retains the `V1.StreamSymbols` (65,536 symbols = 32,768 bytes) cap from [Section 6.1](#61-rulings). In executable mode, sending a payload longer than 4,096 symbols (2,048 bytes) in a single wire frame is rejected at runtime by `fari/stream/v1`.
- **Example:** `input purpose ""` compiled to Go accepts `Purpose: strings.Repeat("a", 65536)` and rejects `len == 65537`.
- **Error cases:** Runtime string input of 65,537 or more bytes; runtime string input containing a byte `< 0x20` or `>= 0x7F`; source literal, `input` default, `set`, or `phrases` literal exceeding 2,048 bytes; glyph input exceeding 4,096 symbols; sending `> 2,048` bytes in a single wire frame in executable mode; ruling `Value` exceeding 65,536 symbols.

#### 6.8.4 `lower` and `trim`

- **Grammar:**
  ```ebnf
  unary_text_expr := ("lower" | "trim") primary_expr
  ```
  Because `primary_expr` accepts parenthesized expressions and chains recursively, `lower x`, `lower(x)`, `lower trim x`, and `trim (first of x)` are all valid.
- **Meaning:** Both operators decode their operand as printable ASCII (`0x20..0x7E`, two nibbles per byte, high nibble first) and return a value of inferred compile-time kind `text` with static `value.count` equal to the operand's `count`:
  - `lower X`: converts ASCII uppercase bytes `'A'..'Z'` (`0x41..0x5A`) to `'a'..'z'` (`0x61..0x7A`), leaving all other bytes in `0x20..0x7E` unchanged (matching Go's `strings.ToLower` on ASCII).
  - `trim X`: removes leading and trailing ASCII space bytes (`' '`, `0x20`), matching Go's `strings.TrimSpace` on ASCII space. Returns the empty word `""` (0 symbols) if `X` is empty or contains only spaces.
  - **Non-ASCII and non-printable bytes:** Because Fari 2 text is strictly printable ASCII (`0x20..0x7E`), non-ASCII bytes (`0x80..0xFF`, e.g. `É`, `U+212A`, `U+0130`, `U+00A0`) and non-printable ASCII bytes (`0x00..0x1F` including `\t`, `\n`, `\v`, `\f`, `\r`, and `0x7F`) are **rejected (fail closed)** rather than folded, trimmed, or passed through. Named string inputs reject them at entry (`"expected printable ASCII in string input"`); untagged glyph or receipt words passed to `lower` or `trim` reject them (and odd nibble counts or nibbles `> 15`) at runtime (`"expected printable ASCII"`, catchable by `recourse`). Callers needing Unicode case folding or stripping of control whitespace (`\t`, `\n`, `\r`) must normalize in Go before calling Fari.
- **Example:**
  ```fari
  fari 2
  input raw "  AUTO  "
  clean = lower trim raw
  is_auto = match clean
      "auto" -> true
      _      -> false
  end
  grant is_auto
  ```
- **Error cases:** Missing operand; operand of a known numeric unit kind or `bool` (compile error); provisional or cancelled receipt; use of `lower`/`trim` in `fari 1`; runtime odd nibble count, nibble `> 15`, non-printable ASCII byte, or non-ASCII byte; passing an empty result (e.g. `trim "   "`) to `a <say>`, `serve`, or a `recourse` ladder.

#### 6.8.5 Empty-string results (disallowed, unchanged)

Per Round 5, empty-string served results remain disallowed. `serve`, nonempty wire sends (`say`, `teach`, `part`, `clarify`), and `recourse` ladders continue to reject empty payloads (`""`, 0 symbols)—including empty values produced dynamically by `trim "   "` or `lower ""`. Use an explicit sentinel such as `"none"` (as in `pilot_tier`). Bare rulings without a value expression (`grant`, `deny`, `defer`, `escalate`) and `grant ""` retain their [Section 6.1](#61-rulings) behaviour (`Value == ""` while `Ruling` is nonempty).

## 7. Pooled actors

### Current behaviour

- `wire/compiler/actors.go` parses `supervisor` (`parseSupervisor`, line 141), `spawn NAME [as ROLE] [under SUP]` (`parseSpawn`, line 159), `when ROLE receives <say|teach> as PARAM` (`actors`, line 230), `reaction` (line 82), `send` (`actorSend`, line 55), and `await` (line 57). It reserves `observation`, `decision`, `previous` (`reservedWord`, line 80). Top-level actor scripts do not currently allow `if` or `expect`.
- `wire/actor/mesh.go` sets `actorName = ^[a-z][a-z0-9_]{0,63}$` (line 48 — rejects `[` and `]`), `maxActors`, `maxTickets`, `mailboxSize` (lines 43–45). `request.run` (lines 216–267) opens a fresh temp dir and two Comlink handsets per ticket via `link.WithPairContext` (line 235), bound to `"fari/actor/1"`. `Future.Await` (line 180) cancels `req.cancel()` on exit (line 185).
- `wire/actor/script.go` (`Execute`, line 46) checks `ctx.Err()` before rendering (line 93); `Spawn` updates `previous[msg.From]` only after `handle` returns with `ctx.Err() == nil` (line 138); `Await` appends to `s.completed` (line 220).
- `wire/actor/trace.go` (`ParseOptions`, line 33) defaults `-timeout` to `30s` (line 38); `checkResults` (line 71) rejects `len(results) == 0`; `DecodeResults` (line 110) scans JSON lines with default 64 KiB `bufio.NewScanner` (line 111).
- `wire/actor/durable.go` and `wire/mailbox/store.go` open two files (`.lock` + `.fmb`) per durable actor and rewrite `.fmb` on commit (`Open`, line 90).

### Forms, grammar, semantics, and error cases

1. **Pool spawn:** `spawn IDENT "[" UINT "]" ["as" IDENT] ["under" IDENT]`
   - Creates `N` independent mailboxes sharing `ROLE` (default `NAME`), indexed `0 .. N-1`. Counts as **1** instruction and **1** work unit.
   - `1 <= N <= limits.V1.Actors` (16,384). Sum of all singleton spawns and all pool sizes `N` must be `<= 16,384`.
   - Total formatted length of the largest member name `fmt.Sprintf("%s[%d]", name, N-1)` must be `<= 64` bytes (preserving the unscaled 64-char name bound).
   - Errors: `N < 1` or `N > 16,384`; total actors `> 16,384`; `len(name[N-1]) > 64`; duplicate/reserved name; conflicts with supervisor; unknown supervisor; spawn after any send/control op.

2. **Indexed member:** `member_ref := IDENT "[" UINT "]"` (e.g. `choir[7]`)
   - Allowed wherever a singleton actor name is allowed (`send` sender or recipient, `pause`, `resume`, `migrate`). `0 <= I < N` (canonical integer, no leading zeros except `0`).
   - Errors: unknown pool; indexing a singleton actor; `I >= N`; negative or non-literal index. (Whole-pool `pause`/`resume`/`migrate` is rejected; settled in [Section 11, item 16](#11-open-issues).)

3. **Member `index` (inside `when` handler):** `index`
   - Added to `reservedWord` under `fari 2` alongside `observation`, `decision`, `previous`.
   - Holds the receiving member's 0-based number as a canonical `uint64` word (`0` for `choir[0]`, `7` for `choir[7]`; `0` for singleton actors). Readable in comparisons/arithmetic and via `$index` in `reply`.
   - Errors: used outside a `when` handler; used as a parameter/actor/ticket name under `fari 2`.

4. **Group send:** `IDENT "=" "send" actor_ref "to" IDENT ("<say>" | "<teach>") payload`
   - `actor_ref` is a singleton actor or `member_ref` (not a pool). Destination `IDENT` is a pool of size `N`.
   - Counts as **1** source instruction and **1** work unit, and admits **`N` tickets** against `limits.V1.Tickets` (65,536) statically and at runtime (e.g. 6 rounds to 10,000 singers = 60,000 OK; 7th = 70,000 rejected).
   - Increments `queued[pool[i]]` by `1` for every `i ∈ [0, N)` (checked against `limits.V1.MailboxDepth = 512`).
   - Atomic runtime admission under `Mesh.mu`: if any member mailbox is full or total tickets would exceed 65,536, zero requests are enqueued and zero tickets are consumed.
   - `len(fmt.Sprintf("%s[%d]", ticket, N-1))` must be `<= 64` bytes.
   - Errors: sending from a pool; sending from a member of the destination pool (self-send); paused/migrated sender or any paused/migrated pool member; missing handler for `<say|teach>` on pool role; empty payload; total tickets `> 65,536`; any member mailbox `> 512`; `len(ticket[N-1]) > 64`; duplicate/reserved ticket.

5. **Group await:**
   ```ebnf
   group_await := [IDENT "="] "await" IDENT ("all" | "any" | "count" value_expr) ["within" unit_lit]
   ```
   - Consumes the group ticket **once** (same single-consumption rule as singleton `await`). Decrements `queued[pool[i]]` by `1` for all `i` once completed. If `IDENT =` is given, only the original sender `FROM` may reuse `$IDENT`.
   - `within unit_lit` (optional duration `ms/s/m/h/d`, `> 0`) sets a per-round deadline via a child `context.WithTimeout` capped by the remaining `-timeout` (`Script.ctx`). Note: because `Execute` checks `Script.ctx.Err()` before rendering (`wire/actor/script.go:93`), omitting `within` means a `-timeout` expiry ends the entire program; use `within` when stragglers should leave the program running (settled in [Section 11, item 15](#11-open-issues)).
   - **`all`:** Waits for all `N` verified replies. If any member fails (error, panic, invalid reply, transport failure) or misses the deadline, cancels all remaining member futures and **fails the program**. If all `N` arrive, compares `Response.Tokens` via `slices.Equal`; if any differs, **fails the program** (`Response.Kind` is ignored; settled in [Section 11, item 11](#11-open-issues)). Otherwise returns that single word.
   - **`any`:** Waits for the **first** verified reply before the deadline, immediately cancels all remaining `N - 1` member futures, and returns that word. Individual member failures/timeouts are ignored. If no verified reply arrives before the deadline (or all `N` fail), cancels remaining futures and returns the **empty word** (`[]uint16{}`), testable with `empty` or handled by inline `recourse`. In dual Go/Rust verification (`compareActors`, `wire/cmd/faric/actors.go:21,80–87`), an `any` round is compared **by membership** (the winning reply must be one of that round's verified replies, with matching `Group`, `From`, and `Request`, and matching outcome presence 0 vs 1), **not by identity**—`To`, `Ticket`, and `Response` need not be identical across the Go and Rust runs (settled in [Section 11, item 12](#11-open-issues)).
   - **`count WORD`:** Waits until every member finishes or the deadline expires (canceling any remaining stragglers). Individual failures/timeouts are ignored. Counts verified replies whose `Response.Tokens` equal `WORD` (abstentions only match empty `""`) and returns the count as a canonical `uint64` word.
   - **Errors:** Bare `await` on a group ticket; `all|any|count` on a singleton ticket; unknown, consumed, or unawaited ticket; non-duration or zero `within`; awaiting while any member is paused; duplicate/reserved bind name.

6. **`replied TICKET` and `members TICKET`:**
   - **Grammar:** `replied IDENT` | `members IDENT` (value expressions returning canonical `uint64`).
   - **Semantics:** Valid only after group ticket `IDENT` has been consumed by `await` or `tally`. `members` returns pool size `N`. `replied` returns the count of verified replies received before the deadline (`N` for `all` on success; `1` on `any` win or `0` on `any` timeout/all-fail; total verified replies including `abstain` and non-matching words for `count` and `tally`).
   - **Errors:** Unknown ticket, singleton ticket, or unawaited group ticket.

7. **Top-level control flow in `fari 2` actor programs:** `expect`, `if`/`else`/`end`, `match`, `encore`, `fail`, rulings, `recourse`, `rest`, `set`, `phrases`, `refrain`, and `tally` are permitted after setup declarations. Every ticket opened inside an `if`/`else`/`encore` arm must be awaited before that arm exits; tickets opened before `if` may be awaited either inside every arm or after `end`.

### Naming on the wire, in traces, and cancellation

- **Identifiers in v1 runtime:** `actorName` in `wire/actor/mesh.go:48` (and v1 checks in `trace.go`, `worker.go`, `durable.go`) accepts either `^[a-z][a-z0-9_]{0,63}$` or `^[a-z][a-z0-9_]*\[(0|[1-9][0-9]*)\]$` with total length `<= 64`. `fari 1` keeps the strict regex without brackets.
- **Traces:** Pool members appear as `choir[7]` (both text and JSON `Result.From`/`Result.To`), and per-member tickets appear as `round[7]`. `actor.Result` gains optional `Group string` (`json:",omitempty"`, set to `"round"`) and `Await string` (`json:",omitempty"`, set to `"all"`, `"any"`, `"count"`, or `"tally"`) so traces, `compareActors` (`any` membership checks), and choir audio identify exchanges belonging to one group send.
- **Deterministic trace ordering:** Verified `Result`s collected by a group `await`/`tally` are appended to `Script.completed` in **ascending member index order** (`choir[0]`, `choir[1]`, ...). Failed/canceled/late members are omitted.
- **Wire binding:** `sha256("fari/actor/2\x00" + digest + "\x00" + from + "\x00" + to + "\x00" + ticket)` with `to = "choir[7]"` and `ticket = "round[7]"`.
- **Example:**
  ```fari
  fari 2
  spawn conductor
  spawn choir[10000] as singer

  when singer receives <say> as note
      if index < 6667
          reply <echo> $note
      else
          reply <refer> "rest"
      end
  end

  round = send conductor to choir <say> "la"
  yes   = await round count "la" within 10s
  seen  = replied round
  total = members round
  expect seen >= yes and total == 10000
  expect yes >= 6667

  solo  = send conductor to choir[7] <say> "la"
  heard = await solo
  ```

- **Time bar, required session sharing, and durable note (Round 4D):** A **10,000-actor round must complete in under 30 s on this host with every reply verified**. Because `request.run` currently opens a fresh temp dir and two Comlink handsets per ticket (`wire/actor/mesh.go:216–267`), **sharing handset sessions across tickets is required work** in F5 (not optional). Coordinate around `comlink/internal/handset/handset.go:33` (`MaxCallsLimit = 128`) by reusing/closing calls within that cap per shared session (or changing it in its own reviewed task if the cap itself blocks the 30 s bar). F5 benchmarks 64, 1,024, 10,000 (the 30 s bar), and 16,384 actors. Durable pools will share one append-only mailbox store in the separate pool-mailbox task (not 16,384 × 2 = 32,768 open files).

## 8. Choir audio

### Current behaviour

In `wire/score/score.go`:
- Stereo 32 kHz 16-bit signed LE PCM: `rate = 32000`, `pulse = 9600` (300 ms), `channels = 2` (line 23), `stride = 4`, `ring = 4` pulses (`38,400` bytes/pulse, `128,000` bytes/sec).
- `maxPulses = 8,192` (line 26, ~41 min, ~300 MiB).
- `span.count` is `uint16` (line 54, max 65,535 — overflows at `V1.StreamSymbols = 65,536`).
- `mixer.notes` is already a slice sized by `limits.V0.ScoreVoices` (lines 107, 135, 145).
- `header` (lines 194–210) writes 32-bit `uint32(size+36)` (line 200) and `uint32(size)` (line 208), overflowing at `4,294,967,259` bytes (~111,848 pulses ≈ 9.32 hours).
- `Render` (line 99) already writes PCM one pulse at a time to `io.Writer`. `actor.Render` (`wire/actor/trace.go:135`) publishes via `publishScore` (line 184) to a temporary `*os.File`.

### Specification

1. **Grouping into one beat / chord:**
   - The conductor's group request plays **once** (not `N` times) as a single voice-0 phrase.
   - All verified replies sharing `Result.Group` are collected by `actor.Render` and appended as one `score.Chord` (a new `Tape.AppendChord` method).
   - Count singers per distinct `Tokens` slice; empty replies / abstentions are silence and do not consume a voice slot.
   - Sort distinct words by **descending singer count**, breaking ties by **lexicographically smallest `Tokens`** (`slices.Compare`). Keep the top `min(len(distinct), limits.V1.ScoreVoices)` (`16`) words; words ranked beyond 16 are omitted from the mix (settled in [Section 11, item 17](#11-open-issues)).
   - All kept voices start **simultaneously on the same beat** and step symbol-by-symbol for `max(1, max_v len(tokens_v))` pulses (shorter words rest once finished), followed by one breath pulse (matching `Append`). If all kept replies are empty, emit one silent beat plus breath.
2. **Loudness scaling & stereo panning (16 voices):**
   - For kept voice `v` with singer count `c_v` and total kept singers `C = sum(c_v)`: weight `w_v = sqrt(c_v)`, master gain `master = 0.60 + 0.35 * min(1, log2(C)/14)` (since `log2(16384) = 14`), per-voice gain `gain_v = (w_v / sum(w_k)) * master`. A word sung by more singers is strictly louder (e.g. 6,667 vs 3,333 is ~+3 dB), and a 16,384-singer unison choir reaches `0.95` headroom vs `0.60` for 1 singer. Final clamp `max(-1, min(1, x))` stays in place.
   - Output remains stereo (`channels = 2`). Pan kept voices evenly from left (`0.0`) to right (`1.0`): `pan = 0.5` when 1 voice, else `v / (numVoices - 1)`, with constant-power gains `cos(pan*π/2)` and `sin(pan*π/2)`.
   - `fari 1` duets keep the exact existing mallet/reed timbres and panning so existing WAVs are byte-identical.
3. **32-bit phrase length & 64-bit counters:** Widen `span.count` (`wire/score/score.go:54`) from `uint16` to `uint32`, and widen `Tape.symbols` and `Tape.pulses` from `int` to `int64`/`uint64`.
4. **Lifting `maxPulses` & streaming 64-bit WAV (RF64):**
   - `fari 1` / v0 `Tape` retains `maxPulses = 8,192` and standard 32-bit RIFF WAV.
   - `fari 2` / v1 `Tape` removes the `8,192` pulse cap (still bounded by the program's finite work/tickets).
   - Because `Tape` knows total `pulses` before `Render(w)` begins, `Render` computes `dataBytes = uint64(pulses + ring - 2) * pulse * stride`:
     - If `dataBytes <= math.MaxUint32 - 36` (`4,294,967,259` B): write the standard 44-byte `RIFF`/`WAVE`/`fmt `/`data` header.
     - If `dataBytes > math.MaxUint32 - 36`: write an **RF64** (EBU Tech 3306) header—`"RF64"` + `0xFFFFFFFF` + `"WAVE"` + `"ds64"` (28-byte payload: 64-bit LE `riffSize = dataBytes + 72`, `dataSize = dataBytes`, `sampleCount = dataBytes / stride`, 32-bit LE `tableLength = 0`) + `"fmt "` + `"data"` + `0xFFFFFFFF`—and stream PCM one pulse at a time directly to `io.Writer` with **no seeking** required.
   - If a streaming caller does not know total size upfront, an `io.WriteSeeker` wrapper writes a 36-byte `JUNK` placeholder (28-byte payload) after `RIFF` and upgrades `RIFF`→`RF64` and `JUNK`→`ds64` on `Close()` if `dataBytes` passes `math.MaxUint32 - 36`.

## 9. What stays unscaled

Per the plan, the following do **not** scale in Fari 2:

- **16-symbol alphabet (`00`..`15`):** `wire/notation/notation.go:18`, `wire/link/dialogue.go:73`, `wire/actor/mesh.go:134`, `wire/stage/stage.go:191`, `wire/compiler/library.go:165`, `wire/score/score.go:81`.
- **64-character names / identifiers:** `wire/compiler/loop.go:12`, `wire/compiler/actors.go:55–57`, `wire/actor/mesh.go:48`, `wire/actor/worker.go:16` (`lifeID` `{16,64}`), `wire/mailbox/store.go:34`, `wire/stage/gorilla.go:22`, `wire/supervise/supervise.go:25`, `wire/timeline/store.go:28` (and formatted `pool[N-1]` / `ticket[N-1]` must stay `<= 64` bytes).
- **Cryptographic sizes:** SHA-256 digests (32 B / 64 hex), 16-byte salts (32 hex), Ed25519 keys/signatures (32/64 B), AEAD nonce+tag (12+16 B, `wire/link/pair.go:135`).
- **10-second handshake and transfer timeout:** `wire/link/pair.go:79,112`.
- **External dependency caps:** Nectere swarm-member caps; Nexum `decision.MaxAuthors = 4,096` and `decision.MaxNodes = 65,536` (pinned `nexum/v3/decision/graph.go:18–19`); Comlink `handset.MaxCallsLimit = 128` (pinned `comlink/internal/handset/handset.go:33`; because handset session sharing is **required** by the 30 s / 10,000-actor bar in [Section 7](#7-pooled-actors), F5 must reuse/close calls within this cap per shared session, or raise it in its own reviewed task if the cap blocks the bar).
- **15-nibble `uint64`-packed sensory timeline word:** `wire/stage/memory.go:95`, `wire/stage/gorilla.go:57`, `wire/actor/worker.go:25`, `wire/cmd/farirt/memory.go:12`, `wire/cmd/farirt/gorilla.go:51–55`.
- **Stereo PCM output layout:** `channels = 2`, 32 kHz, 16-bit (`wire/score/score.go:20–24`).

## 10. Rust template, C interface, and verification on a Rust host

> **Warning:** `rustc` is **not** installed on this host. Every Rust template and Rust codegen change is left **unverified** here; only the Go side of `wire/cmd/farirt`, C archive tests (`TestCArchive` and `TestCArchiveV2` via `cc`), and `faric ... -target go` are built and tested here.

### Fixed sizes today and implemented V2 ABI changes

Because `faric` compiles the Rust file and `libfarirt.a` from the same checkout (`wire/cmd/faric/build.go:48–51`), the C structs and templates are updated in lockstep while keeping all v0 structs and entrypoints intact for `fari 1`:

1. **Stream ABI (`wire/cmd/farirt/main.go`, `wire/compiler/runtime.rs`, `wire/compiler/emit.go`):**
   - `fari 1` (v0) preserves `FariRun`, `FariSend`, `FariServe` (under v0 bounds when opened via `FariRun`), and `wire/cmd/farirt/testdata/host.c`.
   - V2 adds `FariRunV2(argc, argv, digest, defaults, defaultCount, version)` (`version` `0` -> `limits.V0`, `1` -> `limits.V1`; rejects other versions) and `FariSendV2(..., outCap C.int)` (explicit output capacity check returning `-1` on overflow or exceeding `lim.StreamSymbols`). `FariServe` uses the active execution's `lim.StreamSymbols` (`4096` for v0, `65536` for v1).
   - `wire/compiler/runtime.rs` adds `Limits::v0()` / `Limits::v1()`, process-wide atomic `ACTIVE_VERSION` (`AtomicI32`, matching `actors.rs` and staying compatible with Rust 1.74+), `FariRunV2` / `FariSendV2` externs, `run_v2(..., version: c_int)`, and heap-allocated `vec![0u16; lim.stream]` in `Session::send`, while preserving `run` and `FariRun`/`FariSend` for `fari 1`. `wire/compiler/emit.go` emits `run_v2("...", &[...], 1);` for `version >= 2` Rust stream programs and leaves `fari 1` and Go codegen unchanged.
   - **Stage wire limitation:** `wire/stage` (`stage.go:95,114,126`, `http.go:32`, `gorilla.go:74`) is unchanged by F8 and still calls `notation.Parse` (`256` input symbols) and v0 `link.WithPair` (`256` frame tokens / `4096` stream tokens), so `FariRunV2` enforces `V1` bounds at the `farirt` bridge (`4096` input / `4096` frame / `65536` stream) while `stage.Execute` continues to reject `> 256` input/frame symbols on stream programs until `wire/stage` adds `ExecuteV1` / `WithPairV1`. By contrast, `FariActorsV2(..., version=1)` calls `actor.ExecuteV1` directly and supports `> 256` tokens (verified with 300-token payloads and 4096-token output capacity via `TestCArchiveV2`).
2. **Actor ABI (`wire/cmd/farirt/{actors.go,actors.c}`, `wire/compiler/actors.rs`):**
   - `fari 1` (v0) preserves `fari_actor_input`, `fari_actor_output`, `FariActors`, `FariActorSpawn`, `FariActorSend`, `FariActorWait`, `FariActorControl`, and `TestNativeActorABI`.
   - V2 adds `fari_actor_input_v2` (adds `int index;` and pointer fields `const uint16_t *tokens, *previous;` while keeping unscaled `observation[15]`, `decision[15]`, `role[65]`, `kind[6]`, `from[65]`, `to[65]`), `fari_actor_output_v2` (`int line, count, cap; uint16_t *tokens; uint8_t kind[6];` backed by `C.malloc`/`C.calloc`+`defer C.free` on the Go side so no Go pointers enter C structs), and `FariActorsV2(..., version, start, receive, inputSize, outputSize)` checking `C.sizeof_fari_actor_input_v2` and `C.sizeof_fari_actor_output_v2` and dispatching to `actor.Execute` (`version=0`) or `actor.ExecuteV1` (`version=1`).
   - V2 actor control and pool entrypoints: `FariActorSpawnPool`, `FariActorSendGroup`, `FariActorAwaitGroup` (`mode` in `{"all","any","count"}`, explicit `dstCap`), `FariActorTally`, `FariActorTallyQuery` (`"cast"`, `"replied"`, `"members"`, `"count_word"`, `"quorum"`, `"quorum_word"`, `"majority"`, `"unanimous"`, `"veto"`), `FariActorReplied`, `FariActorMembers`, and `FariActorWaitV2(..., dstCap C.int)`.
   - `wire/compiler/actors.rs` mirrors `InputV2`, `OutputV2`, `Incoming.index`, `Limits`, process-wide atomic `ACTIVE_VERSION` (`AtomicI32`, safe when Go worker goroutines invoke `dispatch_v2` on arbitrary OS threads), V2 externs, `run_v2`, `vec![0u16; lim.frame]` in `Script::wait` / `await_group_all` / `await_group_any`, `Script::{spawn_pool,send_group,await_group_all,await_group_any,await_group_count,tally,tally_query,replied,members}`, and `dispatch_v2`, while keeping v0 `run`/`dispatch`/`FariActorWait` intact.
3. **Timeline Rust reference (`wire/timeline/codec.rs`, `wire/timeline/seek.rs`):** Governed by the timeline scale track (`f9_timeline_scale`), not modified in F8.
4. **Fari 2 actor/decision Rust codegen (`wire/compiler/actor_emit.go`):** `emitActorsV2` still emits a Rust `compile_error!` stub for `fari 2` actor programs; full Rust lowering of pools/voting/tier-2 expressions remains owed on a Rust host.

### Exact commands to run on a machine with Rust

Requires Go 1.26+, cgo, a C compiler, Rust 1.74+ (2021 edition), and Python 3.11+. From `~/repos/fari` on branch `fari-2`:

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
go -C wire vet ./...

# Run all six rustc-gated tests (confirm none print SKIP):
#   TestNativeActorABI (cmd/farirt), TestDualNative, TestNativeActors,
#   TestNativeMigration, TestNativeMemoryLoops, TestDualMemory (cmd/faric)
# Note: compareActors (wire/cmd/faric/actors.go:21,80-87) compares `await ... any`
# rounds by membership (winner in that round's verified replies), not by identity.
go -C wire test -mod=readonly -race -v ./cmd/farirt ./cmd/faric
go -C wire test -mod=readonly -race ./...

out=$(mktemp -d)
bin/faric run examples/choir.fari -text
bin/faric run examples/quorum.fari -wav "$out/quorum.wav"
python3 examples/listen.py "$out/first-voices"

# If wire/timeline/{codec,seek}.rs are modified in the timeline task:
rustc --edition=2021 --test wire/timeline/codec.rs -o "$out/test-codec" && "$out/test-codec"
rustc --edition=2021 -O wire/timeline/codec.rs -o "$out/faritime-rs"

rm -rf "$out"
```

## 11. Open issues

> **Status:** All 20 issues below are **settled** by Round 4 (Gate 1 passed, 2026-12-16 20:27Z). Items marked **(coordinator ruling)** or **(Round 4A–C)** record explicit overrides or additions; all other items adopt the note's proposed answer. (Round 4D—the **< 30 s** time bar for a verified 10,000-actor round and **required** handset session sharing—is recorded in [Section 7](#7-pooled-actors) and [Section 9](#9-what-stays-unscaled).)

1. **Path merging: exact dedup (4,096 cap) vs OR-join of `answered` — Settled (coordinator ruling):** Use the **OR-join of `answered` with no path cap** (collapsing every `end` to 1 `Checker`), **provided** tests show it accepts and rejects the exact same programs as the current exact-path checker on every existing branch test plus a generated corpus. If any difference is found, fall back to exact-history deduplication with the **4,096** distinct-history cap and report the discrepancy. (See [Section 4](#4-path-merging-for-if); `wire/link/stream.go:121`.)
2. **Numeric decoding: leading `<00>` nibbles and width — Settled (note's proposal):** Enforce canonical 1..16-symbol big-endian `uint64`; fail closed on empty, `> 16`-symbol, and multi-symbol leading-`<00>` words. Do **not** strip leading `<00>`s.
3. **Time unit base (`ms` vs `s`) and untyped unit erasure — Settled (note's proposal for base; Round 4A for checking):** Duration base stays milliseconds (`ms`: `90s` → `90000`, `6h` → `21600000`). **Units are checked at compile time** (not untyped multipliers): comparing or adding different unit kinds (`percent`, `duration`, `count`, `size`, `plain`) is a compile error, while values erase to canonical `uint64` on the wire with no tag bits. (See [Section 6.3](#63-numbers-arithmetic-and-unit-literals).)
4. **`percent of` rounding and inverted `between` — Settled (note's proposal):** `a percent of b` computes `floor((a * b) / 100)` via 128-bit arithmetic (not half-up, ceil, or fail-on-remainder), and `between lo and hi` fails closed when `lo > hi` (not `false`).
5. **General division operator — Settled (coordinator ruling):** Add **`divided by`** (unsigned floor division `floor(a / b)`), **failing closed on a zero divisor** (`"division by zero"`, catchable by `recourse`), subject to the checked unit rules in [Section 6.3](#63-numbers-arithmetic-and-unit-literals).
6. **`all x in SET` on empty input — Settled (note's proposal):** `all x in SET` returns `false` when `x` has 0 words (fail-closed for allowlists, not vacuous `true`); `none x in SET` returns `true` on empty/whitespace-only `x`.
7. **List/structure destructuring for recursive `refrain`s — Settled (Round 4B):** Add **`first of X`** (first whitespace-separated word of a printable-ASCII payload, or `""`) and **`after X`** (the payload without its first word, remaining words joined by a single ASCII space, or `""`) in **Tier 2** so a recursive `refrain` can walk a list. (Arbitrary nested-record indexing remains deferred.) (See [Section 6.4](#64-logic-and-lists).)
8. **Frame-sending `refrain`s and mutual recursion — Settled (note's proposal):** `refrain` stays pure, value-returning, and self-recursive only (no frame-sending `refrain`s, no mutual recursion). For `encore` in stream programs, replace `fmt.Sprintf("%064x", l.num)` (`wire/compiler/compiler.go:354`) with a strictly increasing monotonic counter `c.nextID++`.
9. **Generated Go `<Func>Input` field types — Settled (note's proposal):** Map default literals to `[]uint16` (glyph), `uint64` (number/unit, in canonical base units), and `string` (text), accompanied by `Default<Func>Input()`. `serve` cannot emit an empty string `""` through `a <say>` (`wire/link/stream.go:108–110` rejects `n == 0`); callers needing `""` (such as Nectere's `SuggestAutoTaskCostTier`, `task_tier.go:150`) use `grant ""` or a sentinel such as `"none"`.
10. **Named `input`s in actor programs — Settled (note's proposal):** Named `input`s remain disallowed in actor programs (preserving `wire/compiler/compiler.go:127`).
11. **`await ... all` reply `Kind` equality — Settled (note's proposal):** Compare `Response.Tokens` only (via `slices.Equal`), ignoring `Response.Kind` (`<echo>` vs `<refer>`).
12. **`await ... any` non-determinism in dual Go/Rust `compareActors` — Settled (coordinator ruling):** In `compareActors` (`wire/cmd/faric/actors.go:21,80–87`), Go and Rust traces of an `any` round are compared **by membership** (the winning reply must be one of that round's verified replies, with matching `Group`, `From`, `Request`, and outcome presence), **not by identity**. (See [Section 7](#7-pooled-actors).)
13. **Zero-reply program in `actor.checkResults` — Settled (note's proposal):** Allow `len(results) == 0` in v1 (`wire/actor/trace.go:71–74`) when at least one group await (`any`/`count`/`tally`) received zero verified replies.
14. **Voting denominator and `abstain` wire encoding — Settled (note's proposal + Round 4C):** `majority` and `unanimous` evaluate over votes cast `V = replied - abstain` (not `replied` or `members`), and **the compiler requires a `quorum` clause to be stated inline with them** (omitting it is a compile error; `quorum 0` is rejected). `abstain` encodes as a verified empty `<which>` (`wire/link/dialogue.go:80`; a voting round's handler reply slot is not shared with clarification questions). (See [Section 6.5](#65-voting-for-pools).)
15. **Per-round deadline (`within DURATION`) vs `Script.ctx` (`-timeout`) — Settled (note's proposal):** Support optional `within DURATION` (child context capped by `-timeout`) so a round deadline lets `any`/`count`/`tally` continue; omitting `within` keeps `wire/actor/script.go:93` behaviour where `-timeout` expiry ends the entire program.
16. **Whole-pool `pause`/`resume`/`migrate` — Settled (note's proposal):** Allow only individual members (`pause choir[7]`, `resume choir[7]`, `migrate choir[7]`); reject whole-pool `pause`/`resume`/`migrate`.
17. **Choir multi-symbol chord length and `> 16` distinct words — Settled (note's proposal):** Step all kept voices together for `max(1, max len)` pulses (shorter words rest once finished; do not truncate to 1 beat) and omit words ranked past the top 16 (do not fold excess voices).
18. **Unlisted limits & on-disk timeline format — Settled (note's proposal):** Keep the unlisted caps as documented for now: `wire/timeline/codec.go:271` (`uint16(len(events))` wrap at `65,536`) is deferred to the separate timeline task (new format version); `wire/timeline/store.go:31` (`256 << 10`), `wire/timeline/seek.go:10` / `wire/compiler/loop.go:61` (`1 << 20`), and default 64 KiB `bufio.NewScanner` (`wire/link/bridge.go:13`, `wire/actor/trace.go:111`) stay as documented; `phrases` cannot hold literal `,` or `"`.
19. **C ABI versioning (`FariRunV2` vs replacing `FariRun`) — Settled (note's proposal):** Keep v0 `FariRun`/`FariSend`/`FariActors` symbols (and v0 `fari_actor_input`/`fari_actor_output`) intact alongside the new `*V2` entrypoints (`FariRunV2`, `FariSendV2`, `FariActorsV2`, `FariActorWaitV2`) so `fari 1` and `wire/cmd/farirt/testdata/host.c` remain unchanged. (See [Section 10](#10-rust-template-c-interface-and-verification-on-a-rust-host).)
20. **Wire framing prefix on `Pair` vs `SendData` — Settled (note's proposal):** Keep raw JSON on `Pair` (`wire/link/pair.go:118`, version pinned at `WithPairContextV1`) and the `fari/stream/v1\n` framing prefix on `SendData` (`fari/comlink.go:77`). Add `"Call": "test-call"` and `"Protocol": "fari/stream/v1"` inside `v1.json`, and leave `v0.json` byte-untouched.
