# 03 · Quantities and proofs

## A small arithmetic of sizes

`Nat` lives at compile time. Runtime numbers are unsigned 64-bit values. An index may be a literal, a rigid parameter, a constant sum or a natural linear combination of indices. Subtraction requires proof that the result stays nonnegative. Normalize with exact integers before checking target limits. `2*N + 3` and `N + 3 + N` are definitionally equal. Multiplication of two unknowns is outside type equality.

Use finite conjunctions of affine equalities, inequalities, disequalities and modular tests by positive constants. Split disjunctions into branch assumptions. `min` and `max` create guarded cases or widen to safe intervals. Strict integer inequality `x < y` means `x + 1 <= y`. To prove a target add its negation and prove every case inconsistent.

**Reference proof procedure.** Substitute equalities with unit pivots. Derive lower and upper bounds, propagate interval sums, and normalize divisibility by constants. For remaining cases support exact integer linear elimination or a bounded search over the finite target domain. Each successful proof must reduce to a checked derivation. Accept a contradiction from a nonnegative combination of inequalities, division with integer floor, exact equality substitution, incompatible residues, or exhaustive integer splitting. External solvers may suggest witnesses. The kernel checks the derivation or replays a deterministic proof. A timeout means unknown. A counterexample must satisfy the original constraints. The compiler may conservatively reject a true proposition.

Declare limits on type depth, constraint count, coefficient bits, proof nodes and case splits. Count work during elaboration, including failed alternatives. The normative conformance profile in chapter 09 fixes these values. No unbounded normalization by the compiler itself.

## Closed data families

| Type or operation | Static contract |
| --- | --- |
| `Quantity<U,L,H>` | Dimension U, inclusive bounds within 0…2⁶⁴−1. `Range<L,H>` uses dimension One. `UInt` uses its full range. |
| `Seq<T,L,H>` | Immutable, `Data(T)`, inclusive element count. `Vec<T,N> = Seq<T,N,N>` and `Window<T,N> = Seq<T,0,N>`. |
| `Fin<N>` | Exactly the indices from 0 through N−1. `Fin<0>` has no inhabitants. Never form an unsigned −1 at zero. |
| `Bytes<L,H>`, `Ascii<L,H>`, `Utf8<L,H>` | Inclusive byte lengths. Printable ASCII means bytes 32…126. UTF-8 requires valid scalar encodings. Byte length is independent of glyph or character count. `Text<H>` abbreviates `Utf8<0,H>`. |
| `Word<A,L,H>` | `Seq<Glyph<A>,L,H>` for alphabet 16 or 64. `Tokens<L,H>` uses Token. No implicit number parsing. |
| `NonEmpty<T,N>` | `Seq<T,1,N>` where N ≥ 1. |
| `head(xs)` | Option of the element type. `first_of(xs)` requires a static lower bound of one. |
| `at(xs,i)` | Total when `i: Fin<L>` for a lower bound L or when `i < len(xs)` is proved for this binding. `get` returns Option otherwise. |
| `append(xs,ys)` | `Seq<T,L₁+L₂,H₁+H₂>` subject to size admission. |
| `filter(xs,p)` | `Window<T,H>`. Order preserved. `partition` additionally returns a witness that both lengths sum to the input length. |
| `zip(xs,ys)` | Two vectors with a common exact length. `zip_checked` returns a mismatch or an existential equal-length result. Truncation requires `zip_shortest`. |
| `Index<K,V,N>` | At most N distinct keys, `Ord(K)`. Checked insertion returns duplicate or full errors. Iteration uses canonical key order. |
| `Set<K,N>` | An Index with Unit values. Legacy phrase matching has its own text semantics. |
| `Tree<T,D,N>` | At most N nodes, depth at most D, ordered children. A checked constructor verifies both. Depth alone cannot bound width. |

Every element, key and value of a Seq, Index, Set or Tree must satisfy Data. Raw cyclic values are excluded. Declare recursive structures by a bounded tree or a finite table of opaque node IDs and edges. A graph may contain cycles. Traversal needs a fixed work bound or a bounded visited set and one charge per vertex and edge. Reject recursive alias expansion, including recursion hidden by wrappers. Indexed recursion over runtime code has a separate fuel rule.

## Quantities that keep their meaning

Use a free abelian group of dimensions with fixed bases for milliseconds, bytes, items, symbols, PCM sample frames and declared nominal measures. Normalize multiplication by adding exponents and division by subtracting. Derive ratios only between commensurate quantities when expecting a plain number. A millisecond timestamp is an opaque `Instant<Clock>`. Subtracting two instants requires the same clock identity and checked ordering. Adding a duration preserves that identity. A wall clock cannot silently become a replay offset.

Legacy suffixes normalize before type checking. `1s = 1000ms`, `1m = 60000ms`, `1h = 3600000ms`, `1d = 86400000ms`. Counts `k,M,G` use powers of 1000. Sizes `KiB,MiB,GiB` use powers of 1024. Whole percent points form a distinguished scalar `Percent`. `Share` refines it to 0…100. `180%` is a valid factor and an invalid Share. A plain integer and a percent are distinct. Use `p percent of x` for a wide intermediate and floor division by 100.

| Operation on [a,b] and [c,d] | Required proof and result |
| --- | --- |
| plus | Same dimension. [a+c,b+d], upper fits |
| minus | Same dimension. If bivariate facts prove left ≥ right, [max(0,a−d),b−c]. Otherwise reject the ordinary operator |
| times | Product dimension. [ac,bd], upper fits |
| divided by | Quotient dimension. c ≥ 1. [floor(a/d),floor(b/c)]. Remainder rounds toward zero |
| percent of | Left Percent, right ordinary quantity. [floor(ac/100),floor(bd/100)], right dimension, final result fits |
| compare | Same dimension. Equality is by value. Distinct nominal IDs never compare through base units |

A literal overflow is ill typed. Ordinary operators require a proof. `checked_add`, `checked_sub`, `checked_mul`, `checked_div` and `checked_percent_of` return Result with the relevant error alternatives. `try` forwards only the Err path as a recoverable failure. There is no wraparound. If an endpoint expression falls outside the affine fragment, use a proven constant envelope, a bounded interval computed at a closed call, or a checked result. Do not introduce symbolic nonlinear equality as a side effect of interval inference.

## Proof by observation

```fari
refrain pair<T: Data, N: Nat>(xs: Window<T,N>) -> Option<(T,T)>
    if len(xs) >= 2
        return Some((at(xs,0), at(xs,1)))
    end
    return None
end

refrain mirror<T: Data, N: Nat>(xs: Vec<T,N>) -> Vec<T,2*N>
    return append(xs,xs)
end
```

A successful guard introduces an interval fact about that immutable binding. `len(xs)` is a stable witness for xs alone. A different page with the same capacity has a different length witness. Changing a subscription, revision or scope invalidates old associations. Short-circuit `and` contributes left-hand truth to the right. `or` contributes its negation. A false arm gets the complementary constraint. Negated conjunctions split or conservatively forget. Preserve labels on the fact and the success bit.

`narrow::<Score>(x)` checks a decidable data refinement and yields `Result<Score,RangeError>`. It cannot create an opaque value, fresh identity, signature, reader permission or protocol transition. A private constructor can check a more complex invariant, e.g. strict sorting. The client sees a nominal type. No arbitrary predicate is promoted to a solver axiom.

**Dependent results.** Opening `freeze(xs)` gives `exists K: Nat where L <= K, K <= H . Vec<T,K>` for `xs: Seq<T,L,H>`. Enumerate it as pairs `(Fin<K>,T)`. A successful test of two lengths may locally unify K and J. The values can then be zipped without a dynamic failure. An escaped result must repackage the existential or widen to a closed capacity.

## Totality and recursion

A `repeat N`, traversal or fold has a static maximum count. Each iteration must preserve a declared resource invariant or carry a typed state token to the next iteration. A break discharges the local obligations and returns a valid loop exit. A bounded reducer may return early. A scan over a remote universe followed by `take 32` still owes the scan.

Recursive refrains must have an explicit result, unchanged static instantiation, and `depth D`. D counts allowed body entries on a call chain. Entry at zero takes the depth failure or a declared nonrecursive fallback. Given local work C and at most b recursive calls per entry, the upper bound obeys `W(0)=fallback` and `W(d+1)=C+b*W(d)`. Use checked or saturating arithmetic at the profile limit plus one. Distinguish sequential calls from exclusive branches. Reject mutually recursive groups and recursion through higher-order cycles in this edition. A pure structural fold is preferred when the whole size is already known.

Runtime-dependent multiplication still matters. A checked admission primitive may compute a nonlinear product in wide arithmetic, compare it to a fixed cap and return an opaque reservation linked to the exact inputs. Outside the primitive the checker uses the cap and the identity of that reservation. It never infers a universally valid multiplication theorem from a single successful run.
