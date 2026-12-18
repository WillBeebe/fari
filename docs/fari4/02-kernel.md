# 02 · The checking kernel

The kernel must be small enough that a second team can write a checker from the specification. Inference, convenient syntax and optimization are replaceable. An accepted program carries enough explicit information to recheck it without repeating inference.

## Contexts and exits

```text
Σ   declarations, type constructors, contracts and target profile
K   static variables and kinds, including fresh abstract identities
Φ   inequalities, constructor equalities, row exclusions and path facts
Γ   reusable bindings, including the labels on each value
Δ   affine rights, linear obligations and current states keyed by origin
p   current reader policy for control flow

Σ ; K ; Φ ; Γ ; Δ ; p  ⊢ e ⇒ T  ▷  X   ! ε   @ B
Σ ; K ; Φ ; Γ ; Δ ; p  ⊢ e ⇐ T  ▷  X   ! ε   @ B
```

`⇒` synthesizes a type. `⇐` checks against a supplied type. `X` maps exit kinds to post-contexts, result labels and path facts. Kinds include normal, return, break at a named loop, recoverable failure by code, and terminal abort. `ε` overapproximates observable effects. `B` maps each possible exit to a resource summary. An absent exit is unreachable. Keep exit distinctions until the matching binder. Use a finite join per kind at control-flow merges. This prevents a successful return from forgiving a leaked ticket on the failure path.

Elaborate to a left-to-right let calculus. Atoms are constants, variables, closed function names, constructors and captured tuples. Steps are let, destructure, case, apply, bounded fold, pack, open, invoke a primitive and handle a named failure. Branch conditions are evaluated once. A lowering must preserve errors in apparently unused inputs. A primitive has a checked signature and a trusted implementation contract. Every hidden copy, drop, checked conversion, join and cleanup becomes explicit.

## Rules worth deriving by hand

```text
COPY    Γ(x)=T                           MOVE    Δ=x:T, Δ₁
        ─────────────────────                     ──────────────────────
        Δ ⊢ x ⇒ T ▷ ok Δ                         Δ ⊢ x ⇒ T ▷ ok Δ₁

LET     Δ ⊢ e ⇒ A ▷ ok Δ₁ + X
        bind(x:A,Δ₁) ⊢ body ⇒ B ▷ Y     x discharged on all Y
        ───────────────────────────────────────────────────────
        Δ ⊢ let x=e in body ⇒ B ▷ join(X,Y)

CHECK   Δ ⊢ e ⇒ S ▷ X      Φ ⊢ S ≤ T     admissible(Δ,S,T)
        ────────────────────────────────────────────────────
        Δ ⊢ e ⇐ T ▷ X

CASE    Δ ⊢ scrutinee ⇒ S ▷ ok Δ₁ + X
        exhaustive(Φ,S,arms)
        each feasible i: Φ+factsᵢ ; bind(patternᵢ,Δ₁) ⊢ armᵢ ⇐ T ▷ Yᵢ
        ───────────────────────────────────────────────────────────
        Δ ⊢ case scrutinee ⇐ T ▷ join(X,Y₁,…,Yₙ)
```

Bind a value into Γ only when copying and weakening are both permitted. Otherwise bind into Δ under an origin stable through moves. In LET, X excludes the normal exit. A fallible step does not execute the suffix on failure. In CASE each alternative starts with the same post-scrutinee context, augmented with distinct constraints. Pattern decomposition consumes an owned sum once. Observing a shared discriminant borrows no ownership. Guards are pure, total and may inspect only copyable fields. Move fields only after the guard succeeds. As in LET, every alternative must discharge every pattern-bound obligation on every exit. The same rule applies to arguments and existential unpacking.

`join` keeps common facts, intersects remaining affine rights of identical origin and requires the same linear origins in compatible states. Insert explicit drops for any forfeited affine rights. A branch-local obligation may escape only inside a common typed result. Abstract a genuinely fresh origin with a permitted existential package. Two opaque live handles cannot be joined merely because their erased layouts agree. Any inconsistent linear exit is an error. Branch effects union. Costs use per-exit maximum after adding evaluation of the scrutinee. Reader sets intersect. Chapter 04 specifies exceptional cleanup.

## Equality, conversion and inference

Definitional equality is alpha equality after transparent alias expansion, normalization of units and numeral expressions, canonical row ordering and substitution of solved variables. Opaque names compare by defining identity. Normalization never unfolds general functions, reads files, uses source comments or depends on map iteration order. A comparison between distinct rigid names stays unknown unless freshness or disequality gives a proof.

Admit only the following implicit safe conversions, plus reflexivity and transitivity.

- `Never ≤ T` on an unreachable normal path. No coercion discards a pending exit.
- An interval can widen at either end within one dimension. `Glyph<16> ≤ Glyph<64> ≤ Token` as a numeric alphabet inclusion with no change in symbol count. `Token` is an unsigned 16-bit token, distinct from an application number.
- `Seq<A,L,H> ≤ Seq<B,I,J>` when `I ≤ L ≤ H ≤ J` and A converts pointwise to B without representation change, privilege gain or copying. Exact length is the equal-endpoint case. Arrays of resource values are excluded from Seq.
- Immutable tuples, Option and Result convert covariantly in each position when the conversion preserves use obligations and erasure. User-defined constructors are invariant in all arguments. Indexed families, references, functions, scopes, codec selections, rights and states remain invariant. No implicit record width conversion.
- Effects may widen to a declared upper row. Cost summaries may widen pointwise. Reader sets may shrink. Strengthening trust, widening a reader set or narrowing a runtime range requires an explicit checked operation with appropriate authority.

To synthesize a call, instantiate the named scheme with fresh unknowns. Collect constraints from expected result and positional arguments without using argument order as a tie breaker. Solve equalities with occurs and scope checks first. Unify same-headed constructors injectively. Unify rows by extracting common labels and extending flexible tails with disjoint remainders using one fresh shared tail. Propagate lacks constraints. Reject duplicate keys and recursive tails. Effect equality uses the same rule with idempotent identical entries. Effect inclusion against an open upper tail contributes required members. Residual inclusion between unrelated open tails must be explicitly declared.

For a direct covariant bound with several lower requirements choose the least representable hull. Infer a sequence's element type first. A bare numeric literal synthesizes a singleton plain quantity. Its suffix or a compatible plain expected interval can fix the range. It cannot acquire milliseconds implicitly. A glyph literal synthesizes a word with the smallest supported alphabet that contains its symbols and its exact length. The empty word requires an expected alphabet. An annotated input is always checked at the entire declared interval. A branch with no expected type can join identical constructors under the conversions above. Otherwise ask for an annotation. Never choose a codec, nominal brand, scope, unit or unused numeric parameter by default. No global principal-type claim is needed.

**Quantification.** Refrain signatures are rank one. A polymorphic name is instantiated at use. Function arguments are monomorphic functions. Inference cannot introduce an implicit forall, infer recursive signatures or generalize a partially applied effect. Check a generic body once under rigid parameters using its declared predicates. A generic identity can transport a ticket because it uses its argument exactly once. A generic discard needs `Drop(T)`. Every instantiation substitutes through types, effects, predicates, labels and costs.

**Closures.** Infer captured values by free-variable analysis. A reusable closure must capture only reusable bindings, and never becomes Data. A `Once` closure moves its environment at construction. Its body is checked with those resources and must account for them on every exit. Capturing an affine right inside Once is legal and conservatively imposes one use. Closed function summaries include a transformer for the invocation control label, argument labels, captured labels, result, exits and latent sink requirements. At a call intersect the current control readers with those allowed to observe the closure selection. Check every latent sink under that policy. Choosing a public-output callback by a secret bit cannot hide a leak in a zero-argument function. Higher-order instantiation preserves these constraints along with costs. No captured local name outlives its scope. Higher-order recursion through a callback is checked at the closed application graph. An unresolved cycle is rejected.

## Witnesses and coverage

```text
PACK    K ⊢ n : Nat      Φ ⊢ P(n)      x : A(n)
        ───────────────────────────────────────────
        pack(n,x) : exists N:Nat where P(N) . A(N)

OPEN    t : exists N:Nat where P(N) . A(N)
        fresh k ; Φ + P(k) ; x:A(k) ⊢ body ⇐ B
        k absent from outward contexts, effects and B after abstraction
        ────────────────────────────────────────────────────────────────
        open t as (k,x) in body ⇐ B
```

A runtime vector length can be recovered as a witness already carried by the vector. Erase proofs and redundant witnesses only. A fresh skolem must also be absent from escaped closures and summaries. Costs that mention it require an enclosing bound, e.g. substitute the checked upper capacity. A hidden size that escapes without a binder is `F4-ESCAPE`. An escaping live scope or mismatched session is `F4-SCOPE`. Do not let an existential over a scope smuggle a live session outside its lifetime. Scoped elimination permits only repackaging within the parent scope. No user-created scope equality.

**Pattern matrix.** Specialize first by finite constructor, then by literal range boundaries. Add constructor equalities and length facts. Split products column by column, retaining correlations. Subtract earlier *unguarded* coverage in source order. A guard covers its row only when entailed on the remaining region. Arbitrary text containment needs a fallback. Report a concrete uncovered tuple whenever representable. Report an entirely shadowed arm as an error. Use a wildcard to close an open domain. If the coverage budget expires, ask for a smaller match or unconditional fallback. Never treat uncertainty as exhaustive. For `match` yielding an instruction like `rest`, that arm explicitly continues with the same live obligations.

## Worked elaboration of a higher-order call

Consider `map_page(rows,needs_help)` under `rows: Window<Task,32> @ Team`. Assume `Task` satisfies Data, the predicate is total and pure, its code is public and its only observation is the task's status. The caller runs under policy p.

1. Instantiate the four binders with fresh unknowns `?A, ?B, ?N, ?E`. Demand Data for the first two. Keep the callback's control transformer and cost variable attached to the application.
2. Normalize the first formal to `Seq<?A,0,?N>`. The actual fixes A to Task and gives `32 ≤ ?N`. Choose 32 as the least capacity when no other constraint requires a wider one. Do not infer that all rows exist.
3. The second formal is `Fn(Task) -> ?B ! ?E`. The named function fixes B to Bool and the least effect row to empty. Its environment is reusable. Verify Data(Bool). No external sink is required.
4. The result checks as `Window<Bool,32>`. The actual length witness equals the input witness. A sink observing the complete result must have an audience contained in `Team ∩ p`. A downstream use of `first_of` still needs length evidence.
5. If the callback costs at most c steps and per-row traversal costs t, the declared summary includes `base + 32*(c+t)` and the output's physical size. A shorter observed page changes actual work, leaving the certified ceiling intact.

Replace the callback with one that moves a recording writer. Step 3 now fails the reusable closure check, even if the caller's page happens to contain one item. A function folding over a single linear state can instead take the writer as an explicit accumulator, return its successor on each iteration, and specify what happens to it on the first failure.

## Operational contract

Use a small-step configuration `⟨term, environment, live origins, admitted prefix, trace, budget⟩`. A pure reduction updates term and environment and debits work. A move transfers a binding in the live-origin map without changing the handle identity. A primitive first checks arguments and preconditions, then performs one declared transition and records the actual exit. A rejected preflight has no external effect. Once a send can have escaped, only the explicit acknowledgement or uncertain-delivery transitions are available. A verification callback can add an admitted receipt only on success.

Relate concrete origins to abstract ones with an injective map. Each live linear origin has one owner, including a temporary, cleanup slot or in-flight primitive. Each affine origin has at most one. Reference copies share the same identity and create no resource entries. A typed step preserves this relation or uses the declared terminal cleanup. On successful closed return the caller must own exactly the declared transferable obligations. On failure it must own exactly the obligations in that exit's contract. Instrument the reference interpreter with this assertion so a missing drop or duplicated move fails at the first bad step.

## Why the core can stay small

An indexed request refines a type variable. A nonempty list refines a length. A verified answer consumes an indexed right. These share substitution, case splitting and scope checks. No user-defined type reduction rules, implicit conversions via arbitrary code, subtyping search through imports, unchecked coercions, unsized fixed points or effectful compile-time evaluation belong in this edition.
