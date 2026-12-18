# 05 · Conversations

Fari's nine frame kinds already define a protocol. Give that protocol a type, then allow applications to refine it. Preserve the independent runtime checks on both peers. The type checker reasons about the program's next legal move. Only the receiver can accept an actual signed frame.

## The three products of a turn

```text
payload     Word<A,L,H> or Tokens<L,H>          reusable, carries a label
reference   Ref<C,I,Sender,Kind,L,H>            scoped, reusable, citable as permitted
next move   Answer<C,I,Peer> or Tail<C,S,I,N>   affine right or linear obligation
```

These are kernel families. C is a fresh dialogue identity pinned to its protocol, invocation, peer identities and source context. I is a fresh admitted frame identity, S a sender and N an accumulated-length witness. Roles and kinds in these signatures are closed finite indices. A surface receipt binds its available projections. `$r` projects a complete payload. `@r` requests the appropriate reference or continuation according to the receiving operation. Both can be used on the same line. A raw input has a value and no reference. A reference copied ten times still addresses one origin in the resource context.

Use F = 4,096 symbols per frame and U = 65,536 per assembled utterance for a stream v1 target. The corresponding v0 bounds are 256 and 4,096. Let n be the incoming payload length with `0 ≤ n ≤ F`. A normal citation is an admitted, earlier, same-circuit frame other than part or cancel. The following table specifies the base transitions from `wire/grammar/checker.go`.

| Act | Required evidence | Result after verification |
| --- | --- | --- |
| say | n positive, optional normal citation | Complete utterance of n |
| teach | n positive, optional normal citation | Complete utterance of n. No implicit memory write |
| refer | Normal citation required | Complete value of n, possibly empty |
| echo | Normal citation required | Complete value of n. Equal content needs a separate proof |
| which | Cite a peer's normal frame whose kind is not which | Citable question, n may be zero, issue one Answer right for the peer |
| clarify | Cite a peer's which, spend the corresponding Answer, n positive | Complete answer, no remaining right for that question |
| part, first | Sender has no open tail, n positive, optional normal citation | New Tail at n. No usable payload |
| part, next | Spend the latest tail for this sender, cite its ID, n positive, N+n ≤ U | Fresh Tail at N+n |
| end | Spend and cite latest tail, N+n ≤ U, n may be zero | Complete citable assembled value of length N+n |
| cancel | Spend and cite latest tail, n = 0 | Closed sender stream. No payload or normal citation |

A sender can have at most one pending chain. Each peer has its own chain. An ordinary act does not advance another chain. The initial source profile requires both tails closed at conditional and iteration boundaries, as in the existing compiler. At normal finish all tails are closed. Unanswered questions are legal. `Answer` belongs to the answering role, even in a single program controlling both roles. Branch join keeps a right only if it is still available in all reachable incoming paths. This gives exactly the existing OR of the answered bit.

```fari
fari 4
opening = a <part><00><16>
whole = a <end><63> @opening
q = b <which> @whole
explanation = a <clarify> $whole @q
heard = b <echo> $explanation @explanation
expect heard == whole
```

| After | Live facts | Consumable context |
| --- | --- | --- |
| opening | Fresh part ID, length 2 | Must close a's latest tail |
| whole | `$whole : Word<64,3,3>` and a citable ref | Tail discharged |
| q | `@q` is reusable where a question citation is legal | May answer q once as a |
| explanation | Both q and its answer remain in history | Answer right spent |
| heard | Fresh receipt citing explanation | No pending action |

Another `a <clarify> <01> @q` fails even if it uses an alias of q. `a <refer> @q` remains legal. An assembled 4,097-symbol response must be split before copying to a single frame. A late or malformed peer turn is checked against the admitted prefix and verified before state advances. A rejected candidate leaves the local prefix unchanged. Uncertain delivery retires the affected live operation. A static proof cannot decide whether a remote machine saw a send.

## Session types for application protocols

An application can restrict which base moves are allowed. A protocol is a finite, named graph with roles, transitions, payload codecs, state indices and terminal states. Here is protocol notation for a single exchange.

```text
protocol Consult<Q: Data, A: Data> roles caller worker
    Idle    caller -> worker   say    Q                     Asked
    Asked   worker -> caller   refer  Result<A,Refusal> @ask Done
    Asked   deadline                                      Expired
    terminal Done Expired
end
```

Read `@ask` as the exact request that entered Asked. Q and the answer must have approved, nonempty-when-required, fitting encodings. Runtime failure and cancellation edges exist on every state. The compiler constructs the product with the base frame checker. No application edge may weaken the base preconditions.

A linear `Endpoint<C,S>` advances once per successful operation. Send consumes the old state and produces the successor or a typed delivery outcome. Receive yields a closed choice of admitted transitions with their corresponding successor endpoints. Selecting an outbound variant is the peer's inbound choice. Link two roles by checking dual endpoints, agreement on signed context and codecs, covered failure outcomes, unique decodability and correlation. Two alternatives on the same base act require a disjoint on-wire discriminator or a prior shared state that determines the choice. Types erased to identical words cannot serve as discriminators.

For the initial profile, restrict application protocols to two peers, a single party choosing at each state, finite bounded internal repetitions, and explicit time budgets. Use independent tickets for group exchanges. Unbounded service lifetimes are a succession of externally admitted sessions. A timeout settles a local endpoint and prevents a late response from reentering an old generation. Duality gives agreement on permitted successful turns. It cannot promise progress under a partition, honesty, real-time delivery or global deadlock freedom.

## Actor and worker types

```text
Actor<M,Role,Mode>                stable name in mesh M
Ticket<M,I,From,To,A>            linear obligation for one signed exchange
Round<M,I,From,Pool,N,A>         linear obligation for N independent exchanges
Reply<M,I,From,To,A>             scoped verified outcome tied to its original sender
Tally<I,N>                        opaque settled counts indexed by this round
```

A handler has one request and one reply obligation. Every successful arm answers exactly once with an allowed act. Handlers cannot send or await other actors, including through callbacks. Serial handlers may read `previous` for that sender. The capability is absent in a multithreaded role, even if only one deployment of that role uses multiple workers. Immutable sensory snapshots and a checked `Fin<N>` member index are safe. Supervision, migration and durable head-of-line ownership require serial mode. A shared worker pool preserves each serial actor's FIFO state. Pause, resume and migration thread a separate ownership state. Arms must agree at join.

**Admission algebra.** For a v1 mesh, limit actors and worker slots separately to 16,384 each. Sum each shared pool's capacity once plus each unpooled deployment's member count times its threads. Per-member threads cannot exceed the shared pool. Count cumulative admitted tickets against 65,536, and simultaneously outstanding tickets against 512 per recipient. A send to a pool of N consumes N cumulative slots and adds one live slot at every recipient, including any individual traffic already pending. Reserve atomically before dispatch. Charge waiter tasks, buffered bytes and verification work separately. A two-worker pool answering eight requests costs eight tickets.

Only the initiating sender can reuse a reply as its actor reply value. All settlement operators consume the ticket or round once, including deadline paths. Branch-local tickets must settle before leaving their scope in the initial actor surface. Both arms must agree on pending outer tickets. Late callbacks after cancellation are discarded by generation. Charging reclaimed slots requires runtime confirmation of retirement or a conservative outstanding count.

- `all` requires agreement on the verified payloads and yields one word. A collection of replies is a separate evidence-bearing operation.
- `any` yields Option of a verified reply in the new type system, inside a Result for operational failure. `Some(empty)` differs from no winner. Record the winning identity for replay. A simulated index order is no prediction of a real race.
- `count word` counts matching verified replies with `rawMatches ≤ R`. A settled tally separately treats an empty which as an abstention. An empty refer is not an abstention.
- If N members yield R verified responses and V substantive votes, then substantive tally counts satisfy `0 ≤ matches ≤ V ≤ R ≤ N` and `sum(counts)=V`. Quorum q checks V ≥ q. Majority needs q ≥ 1, quorum and `matches > floor(V/2)`. Unanimity needs q ≥ 1, quorum and matches = V. A veto needs one matching substantive vote. Index by round so a numerator from yesterday cannot use today's denominator.

## Memory and standing

A timeline word is `Word<16,1,15>`. A lesson constructor requires eligible verified payloads, a checked confidence and scoped authority for the operation. A read uses a pinned, bounded history snapshot. An observation of a past decision does not give its original authority. Proposals and commits are distinct effects. Compare runs before publishing an agreed write once. Reading a synthetic player trace or decoding a WAV can yield ordinary data, never a live verified receipt. A generated stateless decision library must satisfy a target with no live conversation, persistent store or playback privileges.
