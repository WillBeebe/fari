# 09 · Compiler contract

## What the front end promises

Use the opt-in `fari 4` header as the sole edition switch. Keep all prior parsers, validation order, diagnostics under test, CLI behavior, target selections, source digests, PCM spellings and ABI shapes for source 1–3. Do not send existing files through a stricter type checker in order to run them. An optional migration explanation may expose the facts the legacy front end actually knows. A permissive untagged legacy value becomes raw data at the boundary.

Use one typed intermediate representation for new source. Run one checker before choosing a target. A target may reject unsupported effects and representation sizes. It may never remove an obligation, silently change a real operation into a simulation, or use a narrower arithmetic interpretation.

| Existing anchor in the Fari repository | Reuse or preserve |
| --- | --- |
| `wire/compiler/compiler.go`, `fari2.go`, `scalar_match.go` | Preserve existing edition dispatch, value kinds, scalar validation and branch merge behavior. Keep new schemes separate from legacy untagged inference. |
| `wire/grammar/checker.go`, `wire/stream/` | Keep independent frame admission and verification on each side. Compare abstract transfer against concrete checker outcomes. |
| `wire/compiler/actors.go`, `thread_pool.go`, `wire/actor/` | Preserve mailbox, worker, role and group semantics. Enrich typed contexts with stable resource identities. |
| `wire/limits/limits.go` | Pin profile values into summaries. Track input text bytes independently of input symbols. |
| `wire/compiler/play*.go`, `library.go`, `fari2_go.go` | Distinguish simulated results, stateless library data and verified native receipts. Check every supplied field even under wildcard matches. |
| `wire/notation/`, `wire/score/` | Preserve exact bytes, token width, high glyphs, event order and decoder scope. |
| `docs/fari2.md`, `docs/fari3.md`, `docs/threads.md` | Compatibility examples and rationale. Check observed runtime behavior where a design note differs. |

The new pure library target should lower immutable data, explicit Option/Result and closed verdicts to generated Go types with checked constructors and explicit tags. Validate all inbound data before evaluation. Never assume the zero value of a foreign struct is a valid variant. Return an error on invalid input, keep denial distinct from error and avoid returning borrowed data backed by mutable host memory. The native stream and actor targets retain the runtime verifier. Player output bears a simulated provenance and its own event/fuel limits. A later Rust target must pass the same typed fixtures. No existing target support is implied for the new edition.

## Elaboration sequence

1. Preserve original bytes and source spans. Read header. Enforce byte, token, nesting and declaration caps before recursive descent. Resolve locked imports and collect signatures.
2. Kind-check every declaration, normalize transparent aliases, check nominal and constructor identities, rule out cyclic expansion, infer derived capabilities and compute canonical representation bounds.
3. Type each definition under rigid parameters. Elaborate to explicit let, case, move, copy, drop, primitive and exception edges. Check pattern coverage, refinements, residual usage and effect rows together. Preserve source spans on inserted operations.
4. Build a closed application graph, including callback targets. Check depth, latent costs and effect dependencies. Link protocol and adapter summaries before admitting the selected root. Reject cycles with unknown bounds.
5. Recheck the explicit intermediate form, all generated proof steps and every external contract. Freeze a semantic interface and a target admission report. A stale proof fails validation even when the generated code still links.
6. Optimize only under a refinement proof or a second check. Generate code, boundary validators and source maps. Compare interpreter and target traces. Keep deterministic diagnostics and output order despite parallel checking.

## Interface as a checkable contract

An exported signature includes binder kinds in order, constraints, nominal identities, input and output types, exit postconditions, closure use, required authority, effect row, control-label transformer, cost expression, codec references and target assumptions. Distinguish the scope of a quantified role from the scope of a live invocation. The contract is inspectable independently of executable code.

```text
example normalized interface, omitting spans
  name        mirror
  bind        T:Type, N:Nat
  require     Data(T)
  input       Seq(T,N,N)
  output      Seq(T,2*N,2*N)
  normal      no live obligations changed
  failure     none
  control     outputReaders = inputReaders ∩ pc
  effects     {}
  elements    copied ≤ 2*N
  storage     added payload ≤ 2*N*width(T), plus target representation overhead
  admission   concrete result and peak must fit the selected profile
```

Maintain four independent identities. Exact **source identity** hashes the original bytes, including comments. **Type identity** uses the locked module identity, declaration name and nominal lineage for opaque declarations. **Interface identity** covers normalized checked public contracts and their dependencies. **Codec identity** covers canonical exchange shape, units, framing and agreed semantic names. A comment edit changes the source and source sound. It need not change a type, interface or codec. A bound change can preserve physical width and still invalidate the interface. A new nominal lineage is required on incompatible opaque representation change.

Proposed identity serialization uses a purpose-specific ASCII domain, zero byte and a length-prefixed canonical tree. Represent each node as a minimal unsigned varint length followed by its payload. Prefix a payload with one byte for its form, 0 for UTF-8 text, 1 for an unsigned minimal varint, 2 for a list of framed children. Represent signed integers by a list of sign and magnitude without negative zero. Represent records by lists of key/value pairs sorted by UTF-8 key bytes. Reject duplicates. Ordered fields, constructor tags and parameter order remain ordered lists. Resolve names, alpha-number binders by declaration position, sort sets and normalize equivalent affine expressions before hashing. Use SHA-256 over this byte sequence with distinct domains `fari/types/1`, `fari/interface/1` and `fari/codec/1`. The existing exact-source digest is unchanged. These proposed local identifiers alone convey no trust. Freeze the complete node vocabulary and golden preimages before exchanging artifacts between implementations.

Generic compilation may share erased code by representation or specialize closed instances in a deterministic order. Never treat representation equality as type equality. No new runtime code generation on opening an existential. Pass a validated length, tag or dictionary when an erased program still needs it. Track specialization work separately from execution work. A monomorphization cache key includes the definition, normalized arguments, dependency contracts and target profile. Keep authority handles and dynamic data out of that cache.

## Initial conformance profile

These are design limits for reproducible acceptance tests. Profile changes require new admission results. They do not grant additional wire capacity.

| Dimension | Initial ceiling |
| --- | --- |
| Parsed type nesting, including transparent alias expansion | 64 |
| Static binders per declaration, open tails per row | 32, 1 |
| Normalized type nodes per module, counting specialization products | 65,536 |
| Distinct closed instances per module | 4,096 |
| Integer coefficient magnitude during proof construction | 256 bits |
| Atomic constraints per checked body | 4,096 |
| Checked proof steps and pattern splits per body | 65,536 total |
| Finite enumeration for a pure decision | 4,096 input tuples |
| Expanded execution steps in the compact reference profile | 4,096, with a separately declared primitive work table |
| Other source, session and actor bounds | Existing v1 limits for the corresponding dimension |

A proof cap error carries its own code and the dominating expression. Never interpret exhaustion as validity, as a lie about a program being impossible, or as permission to run unchecked. The selected profile must bind a finite work table for primitives, target representations and adapter summaries. An absent entry rejects the affected operation.

## Diagnostics are part of the design

```text
F4-USE  question q has already been answered
  7  answer = a <clarify> $whole @q     spends Answer<C,q,a>
  9  again  = a <clarify> <01> @q      needs the same right
  @q is still a valid citation for refer.

F4-SIZE  body may require 131072 symbols
  declared input  Ascii<0,65536>
  codec           two nibbles per byte
  required        1..4096 symbols for say
  witness         2049 bytes would require 4098 symbols
  narrow the input or choose an explicit multi-turn protocol.

F4-COVER  the decision misses a case
  role = Implement, tier = Standard, read_only = false

F4-CAUSE  automatic activation reaches its own producer
  view.row → cache.load → cache.insert → eviction → view.row
  no edge consumes a decreasing allowance
```

Each error carries a stable code, source span, related spans, expected and inferred forms, failing constraint and an optional safe witness. Never interpolate private runtime values. Keep a short human explanation and a machine-readable derivation. `explain` should expose erased dimensions, inferred effects, ownership transfers, coverage witnesses and cost contributors. Group secondary errors behind the first invalid premise.

Diagnostic families distinguish the failed premise. Use the earliest primary failing rule and report downstream errors as related causes.

| Families | Interpretation, in order |
| --- | --- |
| `F4-KIND`, `F4-TYPE`, `F4-INFER`, `F4-ROW` | Wrong static argument or inadmissible data element, incompatible values, ambiguous instantiation, row constraints |
| `F4-BOUND`, `F4-UNIT`, `F4-SIZE` | Arithmetic or index proof, dimension mismatch, encoded transmission capacity |
| `F4-COVER`, `F4-SHADOW`, `F4-RECUR` | Missing case, unreachable case, forbidden recursion |
| `F4-USE`, `F4-ESCAPE`, `F4-SCOPE` | Ownership, leaked static witness, live identity mismatch or escape |
| `F4-EFFECT`, `F4-AUTH`, `F4-FLOW`, `F4-RETRY` | Missing effect, missing authority, invalid audience, inadmissible retry |
| `F4-PROTOCOL`, `F4-ROLE`, `F4-CODEC` | Illegal act, role restriction, invalid descriptor |
| `F4-CAUSE`, `F4-BUDGET`, `F4-LIMIT` | Activation proof, runtime resource bound, compiler capacity |
| `F4-PROOF`, `F4-TARGET` | Invalid evidence, unsupported target contract |

## Independent ownership

| Package | Owns | Contract required from peers | Done when |
| --- | --- | --- | --- |
| A · Syntax | Edition gate, lossless spans, signatures, pretty printing | Shared node vocabulary | Round-trip source bytes and disambiguate every angle token |
| B · Core | Kinds, schemes, rows, evidence, bidirectional checker | A trees, C proof queries | Recheck explicit forms with inference disabled |
| C · Bounds | Arithmetic, coverage witnesses, bounded recursion proofs | Stable normalized terms | Replay successful proofs and exhaustively compare small domains |
| D · Uses | Exit contexts, effects, labels, cleanup | B types and control graph | Negative paths reject leaks through aliases, guards and callbacks |
| E · Sessions | Stream product, actors, tickets, memory | D transfers, F descriptors | Differentially match the runtime checker on base transitions |
| F · Spelling | Codec derivation, identity preimages, acoustic bounds | B closed data descriptors | Canonical laws, raw compatibility and exact source recovery hold |
| G · Cost | Primitive summaries, upper envelopes, causal ranking | B–F explicit contracts | Reject over-budget products and cross-component feedback |
| H · Consumers | Pure decision lowering, Go adapters, guide parity | Checked interfaces from B–G | Every baseline outcome matches, including denial and absence |
| I · Independent checks | Negative vectors, proof replay, differential oracle | Only frozen public contracts | Mutations of type, usage, codec and cost evidence are rejected |

Freeze the kinds, exit map, origin representation, proof vocabulary and error codes together first. Parallelize against those interfaces. The first vertical slice is a closed pure model guide with a complete coverage witness and generated checked boundary. The second is the typed question/clarification trace. The third is the bounded projection. A feature becomes available only on targets that can enforce its visible obligations. These are slices of the type system, without dependencies on new services, transports or UI frameworks.
