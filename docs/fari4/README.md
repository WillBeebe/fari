# Fari types

**The type of a conversation** · Language design 01 · 17 December 2026

A question leaves two things in the world. There is a fact that it was asked. There is also a chance to answer it. Send the fact to a hundred readers. Only one of them can spend that chance.

Fari already knows this. Its grammar checker keeps an answered bit, its actor compiler tracks outstanding tickets, its decision compiler knows the difference between milliseconds and bytes, and its score can recover the exact program that played. The proposal is to let programmers name those distinctions, abstract over them, and have them survive composition.

```fari
fari 4

record Page<T: Data, N: Nat>
    rows  : Window<T,N>
    total : UInt
end

refrain first<T: Data, N: Nat>(page: Page<T,N>) -> Option<T>
    return head(page.rows)
end
```

`Page<Item,32>` can hold zero through thirty-two items. A caller can use `first` on an empty page. A caller who wants a guaranteed item must establish that one exists. A page of tickets fails before any layout or serialization decision because copying the page would copy obligations. A total can exceed the local page. A relation such as `len(rows) <= total` needs a checked constructor. Giving things names should never silently prove things about them.

## The central judgment

```text
under these assumptions, with these live resources
    this expression yields a value of this type
    leaves these resources and protocol states
    can perform these effects for these audiences
    and spends at most this much on each path
```

Most programs just write the value type. The compiler infers the rest locally. Across module boundaries, a checked interface preserves all five answers. Ask the compiler why a call is legal and it should be able to show its work.

**A type describes meaning. A codec describes spelling. Evidence describes how we know. A capability describes what we may do. A bound describes how much.** Any two of these can vary independently. One number may have two encodings. Two meanings may share one encoding. A verified recording of a grant can be true, private, perfectly replayable and powerless to perform the action again.

## Five decisions to protect

1. **One small core.** Products, sums, bounded sequences, functions, generative names, scoped resources and a decidable constraint language. A ruling, an actor round and a presentation are applications of that core.
2. **Precise when useful.** Exact lengths, intervals, units, open record rows, opaque identities, indexed choices and effects. Explicit checks turn uncertain external data into local evidence. The type checker never runs arbitrary user code to decide a type.
3. **Separate a reusable fact from a consumable action.** Receipt references can be shared inside their session. A clarification right can expire. An open stream must be closed. Permission to record is a host decision. These differences survive generics, closures and error handling.
4. **Compose before admitting.** Check the bounds and effects of the whole connected program. A thousand individually cheap children can exceed a parent's allowance. A loop through an adapter still counts as a loop.
5. **Preserve Fari's sound.** The type of `65` differs from that of `"A"`. Both may be spelled `<04><01>`. Keep that fact audible. Require the intended decoder at the receiving edge.

## How to read this design

| Chapter | The decision it settles |
| --- | --- |
| [01 · Writing types](01-surface.md) | Source notation, generic functions, rows, choices, kinds and inference boundaries |
| [02 · The checking kernel](02-kernel.md) | Judgments, normalization, solving, coverage, subtyping and generalization |
| [03 · Quantities and proofs](03-bounds.md) | Dimensions, partial operations, bounded data, refinement, recursion and checked witnesses |
| [04 · Resources and effects](04-resources.md) | Ownership, effects, failures, information flow and authority |
| [05 · Conversations](05-conversation.md) | The nine speech acts, protocol states, actors, pools, deadlines, voting and memory |
| [06 · Spelling and sound](06-spelling.md) | Typed erasure, codecs, compatibility, exact acoustic sizes and replay |
| [07 · Earning work](07-work.md) | Compositional costs, shared graphs, causal termination and clock domains |
| [08 · Programs under pressure](08-programs.md) | Model guides, recourse, search budgets, recording and the attention projection |
| [09 · Compiler contract](09-compiler.md) | Checked interfaces, lowering, diagnostics, trust boundary and independent work packages |
| [10 · Conformance](10-conformance.md) | Acceptance cases, negative tests, parity baselines and proof obligations |

**Status.** These chapters describe an opt-in source edition. The [current compiler](../../wire/fari4) implements a subset, including [HTML surfaces](html.md) and [typed local actors on Go and Erlang/OTP](async.md). Source 1–3 keep their current behavior. No wire revision is allocated. The examples are proposed syntax or explicitly marked kernel notation. The normative rules describe the proposed edition. Illustrative budgets and compiler switches are identified as such.

**Anchor revisions.** Fari [7164515](https://github.com/WillBeebe/fari/tree/7164515176bbded5bf44e31a0aad861c393aa47d) and Nectere [25b320ff](https://github.com/WillBeebe/nectere/tree/25b320ff239b59e7559a0db843faf80bab19db45). Source paths in the chapters are relative to those revisions. The design stands alone. Local copies of the repositories are useful for replaying the conformance baselines.
