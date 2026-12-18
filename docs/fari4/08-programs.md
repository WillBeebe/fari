# 08 · Programs under pressure

These examples use the same types in four places the existing code makes decisions. They are proposed signatures and worked reductions. Each example has its own module. Assume the named checked line constructors and predicates are available from the corresponding prelude or defining module. Each states what a compiler must establish, what the runtime still measures, and which failures must be visible.

## A guide for one model

Nectere's guide domain is small enough to enumerate completely. `internal/modelguide/policy/policy.go` admits five roles, five tiers including the empty legacy tier, and two access modes. The first-class value of a guide is a total function from 50 inputs to a closed choice. Treat a grant with score zero and a denial as different variants.

```fari
fari 4

choice Role
    Implement
    Design
    Plan
    Research
    Review
end

choice Tier
    Unspecified
    Trivial
    Standard
    Complex
    Critical
end

record Work
    role      : Role
    tier      : Tier
    read_only : Bool
end

type Score = Range<0,100>
opaque Line = Utf8<1,1024> derives Data

choice Advice
    Recommend(score: Score, brief: Line)
    Decline(reason: Line)
end

decision assignment(w: Work) -> Advice ! {}
    return match w.role | w.tier | w.read_only
        Design    | _       | _     -> Recommend(90, line("Define the constraint and its test."))
        Implement | _       | true  -> Recommend(50, line("Inspect and report."))
        Implement | Trivial | false -> Recommend(25, line("Keep the edit local."))
        Implement | _       | false -> Recommend(50, line("Protect the invariant."))
        Plan      | _       | _     -> Recommend(50, line("Test the riskiest assumption."))
        Research  | _       | _     -> Recommend(50, line("Compare the evidence."))
        Review    | _       | _     -> Recommend(50, line("Find a counterexample."))
    end
end
```

This deliberately shortened policy illustrates typing. Preserve the original text and scores in an actual translation. `line` is a defining-module checked literal constructor for UTF-8 without NUL, CR or LF. A dynamic string uses `parse_line` returning a Result. Enforce byte length. Literal validation is a closed compiler primitive for this refinement. The opaque brand alone cannot prove a line is valid.

**Derivation.** Multiply the finite input cardinalities, 5 × 5 × 2. Expand the first arm to ten tuples. The read-only implementation arm takes five, trivial write takes one, remaining implementation writes take four, and the last three roles take ten each. The union is 50. Removing the final implementation arm leaves four uncovered. One witness is `Work(Implement,Standard,false)`. A value of 101 fails the constructor. Constructing `Decline` with a score fails arity. No consumer can accidentally interpret a denial as a low positive recommendation.

At the legacy boundary, map the empty tier to Unspecified and unknown role or tier to an input error. Resolve an exact tier key before wildcard fallback, including the empty tier. Translate `Recommend` to grant and a canonical decimal score only at the adapter. Retain the distinction between old catch-all behavior on arbitrary strings and the new validated domain. A guide optimizer may lower to an array of 50 entries if all inputs are validated, every observation is preserved and there are no latent effects. Keep source digest and revision-scoped learning evidence separate from the inferred type. Updating a score changes content, even when the type is unchanged.

## A ruling with a typed ladder

```fari
choice Verdict<G: Data, W: Data, E: Data>
    Grant(G)
    Deny
    Defer(W)
    Escalate(E)
end

record Ruling<G: Data, W: Data, E: Data, Next: Data, N: Nat>
    verdict  : Verdict<G,W,E>
    reason   : Line
    recourse : Window<Next,N>
end
```

Use `Unit` for a verdict with no payload. If denial itself carries a payload, define a local choice. The reason belongs to the entire ruling. A `Window` preserves order and duplicates unless the program explicitly removes them. Define `Next` as a closed set of candidate steps, each with the payload required by that step. An application requiring a ladder on escalation can choose a sum whose Escalate branch contains a `NonEmpty<Next,N>`. Avoid a nullable bag where unrelated fields must agree by convention.

A new total decision must return exactly one result on every successful path. Surface `grant`, `deny`, `defer` and `escalate` lower to terminal construction of the declared ruling. `recourse x` appends one checked suggestion on that path. `recourse as err` introduces a failure handler. `prefer` with a fallback selects a value. Their common vocabulary does not make them interchangeable effects. A guarded ruling that misses requires another branch or an explicit optional outcome. `rest` continues. Neither successful denial nor an empty ladder is a thrown error.

For the legacy Fari 3 recognizer preserve at least these three possibilities when the representation provides them.

```text
None                                   no ruling
Some(Deny)                             a ruling without a value
Some(Grant(false))                     a ruling with an explicit false value
```

Where an older library already collapsed absence into the zero value, expose a compatibility result with unknown presence or re-evaluate from a richer source. Never fabricate the missing distinction.

## A search that spends tickets

Nectere's `internal/swarm/fari_hedge.go` illustrates why the bounds language needs both algebra and checked admission. Let depth D ≥ 1, global retained width K, and candidate arms A. One root exists. Each further depth retains at most K nodes **across the entire frontier**. Each node spends A candidate tickets plus one judgment ticket.

```text
nodes   ≤ 1 + K × (D − 1)
tickets ≤ (1 + K × (D − 1)) × (A + 1)

A=63, K=3, D=342   →   1,024 nodes   →   65,536 tickets
A=63, K=3, D=343   →   1,027 nodes   →   65,728 tickets
```

For constants evaluate exactly. For runtime arguments call a checked planner before sending. It returns either a structured refusal or an existential package containing a fresh plan identity, immutable parameters and a linear reservation. Dispatch requires a matching identity and consumes the appropriate slice. Each split conserves remaining slots. Finish releases unused slots without refunding cumulative sends. The exact threshold succeeds only for an otherwise empty mesh with compatible per-recipient, actor, byte and work budgets. A separate proof must establish the global frontier cap. A per-parent cap would require a geometric bound.

This yields a useful rule for the optimizer. A transparent refactor from one frontier to many local frontiers can invalidate a type even when ordinary test cases return the same answer.

## A recording that requires standing

Separate user choices `enabled`, `instructions` and `private_exchanges` from host-provided `owner_bound` and `private_turn`. A pure policy consumes facts and produces a decision. The host then joins a real operator gesture with a live owner binding for this exact pair. Only the trusted operation can open a writer.

```text
decide      : (Preferences, Facts) -> CaptureDecision ! {}
open        : (Owner<S>, Start<S>, CaptureDecision) -> Result<Writer<S>,Refusal>
append      : (Writer<S>, VerifiedEvent<S>) -> Written<S> | Interrupted<S>
finish      : Writer<S> -> Sealed<S> | Partial<S>
```

These are shorthand for closed outcome choices. Open, append and finish carry `record<S>`. Owner is scoped and Start is one-use. `Written` returns a successor writer. `Interrupted` retires it and carries a partial-history report. The writer checks owner and authorization on every append. Expiry triggers bounded retirement. The policy decision can be cached only under matching facts. Permission, plaintext and keys do not become fields in a presentation snapshot. Listening has its own audience and permission.

## A shared task projection

```fari
choice AttentionKind
    QuestionAnswered
    PendingPermission
    Other
end

record Summary
    kind : AttentionKind
    body : Ascii<0,2048>
end

refrain actionable(s: Summary) -> Bool
    return match s.kind
        QuestionAnswered  -> false
        PendingPermission -> true
        Other             -> contains_question(s.body)
    end
end

type VisibleRows = Window<Task,32>
```

The closed kind is assigned by an adapter after testing the **whole** kind. The existing substring policy in `internal/swarm/views/progress/summary.fari` may inspect long input in overlapping windows. A windowed search for phrases with a maximum of P bytes needs at least P−1 bytes of overlap for direct byte matching, a window at least P long and a strictly positive stride. Apply the same normalization as the original policy. Empty phrase sets, boundary semantics and case folding need explicit tests. A fragment must never masquerade as an exact whole-field kind. For a longer text, combine hits only for Other. A question already answered stays suppressed even when the text is a match.

`VisibleRows` is ordinary data. Pass a scoped snapshot of it to a projection. A stable row ID identifies the task, a separate revision identifies the facts, and an emitted intent must carry both. The host validates current standing before any action. None of these require a versioned Attention service. The reusable language concepts are the bounded sequence, identity, read effect and deterministic projection.
