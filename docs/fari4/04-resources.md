# 04 · Resources and effects

## Three ways to hold a value

| Use discipline | Copy | Discard | Examples |
| --- | --- | --- | --- |
| Reusable | yes | yes | Glyph, authorized snapshot, completed receipt reference within its scope |
| Affine | no | yes | Opportunity to clarify, revocable one-use permit |
| Linear | no | no | Stream tail, outstanding ticket, one-shot closure, recording writer |

Copy implies Drop. Usage is structural. A product or sum admits an operation only if every possible contained value admits it. After matching a sum, each arm knows its actual payload. An affine right and a ticket form a linear pair. Returning a pair moves both. Discarding a hidden linear field with `_` is an error. Destructuring is atomic. Partial moves out of ordinary records are excluded. Every primitive that changes state consumes the old handle and, when appropriate, returns a new one. The runtime must invalidate the old generation, including at foreign interfaces.

A generic `swap<A: Type,B: Type>` may permute two arguments once. A generic `repeat_value` needs Copy for multiple uses and Drop if its count can be zero. An operation that accepts an unconstrained T must account for exactly one use on every path. No zero-byte optimization can erase a use obligation.

**Observation.** `inspect` on a resource invokes an approved pure projection such as the public status of a ticket. It returns a copyable value with the appropriate label. Its loan is nonescaping and ends before the next step. There are no user-addressable mutable references. Resource state cannot change across a reentrant host call under a live loan. A foreign language adapter must close this hole with opaque handles and dynamic generation checks.

## Authority and effects answer different questions

```text
read<Seat>      propose<Seat>      commit<Seat>
send<C>         await<M>           supervise<M>
clock<K>        present<S>         play<S>          record<S>
publish<R>      fail<Code>         release<Policy>
```

Effects are a finite set of possible operations indexed by the relevant identities. A function signature declares an upper bound on observable behavior. A permit is a value required to perform a particular operation. A budget charges occurrences. Duplicating an effect label in a union never doubles authority or hides a second charge.

```text
propose   : (WritePermit<S>, Lesson) -> Proposal<S> ! {propose<S>}
commit    : (CommitPermit<S>, Proposal<S>) -> Result<Head<S>,CommitError> ! {commit<S>}
preview   : Lesson -> Word<16,1,15> ! {}
```

These are kernel signatures with S implicit. Permit use is specified per primitive. In this example each consumes its permit. A permit may be made reusable only by an explicit issuer contract. A pure function can build data that describes an action. It cannot perform the action or mint a permit. A ruling is data. A receipt is evidence. A host issuer must check its own policy, audience, live binding, purpose, revocation and expiry before issuing or spending an authorized handle.

Calling a function adds the effects of evaluating the function and arguments in order, then its latent row. Constructing a closure captures values now and delays the body effects. Higher-order functions must include all invoked callback effects. A closed total pure function admits `! {}`. An effectful operation cannot masquerade as pure by discarding its return. A function returning `Result` may be pure. Handling a failure removes only the named failure exit, leaving all earlier observed effects and cleanup costs.

```text
scope S by issuer in body
    S is fresh, tied to the issuer's runtime identity and current generation
    outward values, closures and effects cannot leak S
    exported summary abstracts local activity to the issuer's declared outer effects
    every exit drains outstanding obligations or takes the terminal cleanup contract
```

Only a trusted binder can introduce a generative scope. Two openings of an identical file, two attempts with the same logical ID, and two new sessions with the same peer have distinct identity. Runtime pins can be compared through a checked operation yielding a local equality witness for the pinned object if applicable. Comparing text or hashes does not unify live handle lifetimes.

## Failure is a control edge

Use `Result<A,E>` for an expected alternative. Use `try` to return through a named recoverable failure edge. Every `expect` that can fail contributes an edge carrying its error code, reader policy, live context and remaining budget. During left-to-right call evaluation, bind intermediate results into the caller's context until invocation. If a later argument fails, earlier moved handles need cleanup or transfer on that exit. Carry restricted control labels from each step into the next. `try` must transfer the error payload to the handler and account for any obligations in it. A statement-level `recourse as err` handles the declared set of recoverable exits. Join those contexts before checking the handler. Where they disagree, require local handling or a tagged result with explicit residual resources. A preferred fallback value in an expression and a list of suggested next steps in a ruling are ordinary data.

```text
submit(request, permission) → accepted(Ticket) | refused(Unsent) | unknown(Retired)
await(ticket)  → replied(VerifiedReply) | timed_out | cancelled | failed(Fault)
```

These schematic results describe post-states. The submit operation takes an unsent request and its send permission. Refusal before any external action can return the original unspent permission. Unknown delivery consumes it and retires that attempt. All await outcomes consume the pending ticket. Timeouts cannot authorize a retransmission. A new attempt requires an independently admitted retry, fresh identity and the application's deduplication contract.

An `encore N` permits at most N+1 attempts plus one final failure handler. The entry resources must be restored for each retried path, or a finite tuple of new attempt allowances must be issued in advance. Checked arithmetic can retry over fresh data. Arbitrary sends cannot be rolled back. A pending memory proposal can be discarded before commit. An acknowledged write remains committed. A compiler must not lift an irreversible action across a failure or replay it merely because its result was unused.

**Cleanup.** Lexical `using` scopes may register an infallible local terminal transition with a finite budget. Registration moves the handle into the scope. Any operation on it threads the current state through that slot. Explicit completion empties the slot. On exit, close remaining slots exactly once in reverse order. Network cancellation is fallible, so terminal cleanup can retire a local handle and mark remote state unknown. It cannot assert a remote acknowledgement. Untrusted verification failure, stale owner binding, cancellation from the host and exhausted safety budgets are terminal to that invocation. User recourse cannot catch them and mint new work. Abrupt process death lies outside the static guarantee.

## Observation policy

A label L denotes the set of principals permitted to observe the value. Public is the universe. NoReaders is empty. Information can flow from L to M when `M ⊆ L`. Combining observations intersects allowed sets. Label a value at its outer constructor for presence, length and variant tag. Fields can be further restricted. Projection intersects the outer, field and current control labels. Output of a pure calculation is at least as restrictive as its operands and control path.

- Branching on a confidential test narrows p in **both** arms. A sink with audience A requires `A ⊆ readers(value) ∩ p`. This includes choosing a sound, emitting a count, failure text, frame presence, log lines and a blank response.
- After a secret-dependent early exit, the surviving control path remains restricted. Restore the outer label at a postdominating join only when all paths reach it. The return value and exit tag retain their inferred restrictions. Loop trip counts affect the bodies and effect traces.
- A private sequence's length, an equality bit, a digest and reversible audio inherit restrictions. `Data` does not imply Public. Publishing aggregated information needs an explicit issuer-approved release function fixed to a purpose, target and output shape. No arbitrary relabel or declassification cast.
- A module receiving an opaque credential can request an issuer operation with that credential. Credentials are never printable, serializable, inspectable by equality, or embedded in a decision, trace, waveform or user-controlled closure that outlives the scope.

The release primitive is the sole trusted exception to reader monotonicity. It consumes the authorized value and required release permission, checks destination policy and records the release under the appropriate restricted audit label. This is a discipline for explicit values and modeled control effects. It gives no blanket guarantee about scheduling, timing, physical microphones, malicious host code or capacity side channels. High-sensitivity adapters require separate isolation and measurement.

## End-to-end counterexample

A branch asks whether a private recording contains an utterance. It plays one fixed public note on success and performs no operation on failure. The note itself is a constant. Its presence reveals the test. The call fails the control-label check even with a speaker handle and an ample audio budget. An authorized playback surface whose entire audience can receive the test may play it. Replacing the note with a badge, a failed public request or a different public exit code makes no difference to the rule.
