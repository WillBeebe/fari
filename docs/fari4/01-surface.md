# 01 · Writing types

Keep the line, the named utterance, the refrain, the match, the reason and `end`. Make type declarations read like the rest of Fari. A caller who sends five glyphs and expects an echo should still be able to write five lines.

```fari
fari 4
input motif : Word<64,1,5> = <00><16><31><47><63>
call = a <say> $motif
answer = b <echo> $call @call
expect answer == call
```

Here `motif` can change at invocation. Its default has length five. Its declared interval is one through five. `call` and `answer` are separate receipts. The legacy comparison form on receipt names elaborates to equality of completed token sequences. It never proves receipt identity. The failure path is part of this program's contract.

## Vocabulary

| Form | Meaning |
| --- | --- |
| `type Score = Range<0,100>` | Transparent abbreviation. A refined number remains a number. |
| `opaque TaskId = Bytes<16,16>` | Fresh nominal type. Only its defining module sees the representation. Export validated constructors and deliberate observations. |
| `record Task ... end` | Named immutable product. Construction checks every field. |
| `choice Status ... end` | Closed nominal sum. New alternatives require checking consumers again. |
| `{id: TaskId, ..R}` | Structural record with a tail of field kind `Row`. |
| `Vec<T,N>`, `Window<T,N>` | Exactly N elements, or at most N elements. |
| `Option<T>`, `Result<T,E>` | `None / Some(T)` and `Ok(T) / Err(E)`. Empty text, zero, false and a missing value remain distinct. |
| `Fn(A) -> B ! E` | Reusable function with a latent effect row. `Once` requires exactly one call or transfer. |
| `exists N: Nat where N <= 32 . Vec<T,N>` | Hide a particular length, retaining its bound and identity when opened. |
| `T @ L` | A value whose observation requires the reader policy L. Omitted annotations on local expressions are inferred. |
| `Never`, `Unit` | No value and the single value `()`. `Never` eliminates only after a checked contradiction or a terminal exit. |

```fari
opaque TaskId = Bytes<16,16> derives Data, Eq

choice Status
    Ready
    Blocked(reason: Ascii<1,192>)
    Done
end

record Task
    id     : TaskId
    status : Status
end

refrain needs_help(task: Task) -> Bool
    return match task.status
        Ready      -> false
        Blocked(_) -> true
        Done       -> false
    end
end

refrain identity_of<R: Row>(row: {id: TaskId, ..R}) -> TaskId
    return row.id
end
```

A `derives` clause exposes the listed structural predicates of a nominal type. Validate them against its representation, including all hidden alternatives. Opaque types expose no structural predicates by default. Exporting Data also exports Copy and Drop. No predicate can manufacture a derivation for a capability. Ordinary transparent records and choices derive Data and their safe use operations automatically.

A `Row` in structural data ranges over copyable data fields. The field `id` imposes `lacks(R,id)`. Calling `identity_of(fields(task))` borrows no hidden privilege. `fields` is a pure projection available for transparent data records. Opaque modules must publish their own. Extending a row requires absence of the new field. Updating an existing field preserves its type and all undisclosed fields. No implicit structural conversion throws away a field, particularly a private one.

## Kinds and admissible constraints

Kinds classify static arguments. They have no runtime tags.

| Binder | Range |
| --- | --- |
| `T: Type` | Any small value type, including a resource. No assumed copy, drop, comparison, size or codec. |
| `T: Data` | Shorthand for `T: Type where Data(T)`. Finite, immutable, first-order, scope-free data with a bounded representation after instantiation. |
| `N: Nat` | Nonnegative static integer. Not a runtime `UInt`. |
| `U: Dim` | Normalized dimension expression. |
| `R: Row`, `E: Effects` | Finite sets of named data fields or indexed effects, with at most one open tail per row. |
| `L: Label` | Reader policy over the declared principals. |
| `C: Scope` | Rigid, generative identity. Only approved binders introduce fresh identities. |
| `S: State<P>` | State of a declared finite protocol P. Different protocols have disjoint states. |

`Data` entails `Copy`, `Drop` and a closed size bound at use. A scoped receipt may be copyable without being Data. Data can be confidential. It need not support equality or any public encoding. Predicates `Copy`, `Drop`, `Data`, `Eq` and `Ord` are closed and compiler derived. `Ord` includes `Eq`. Numbers with the same dimension are ordered. Products and sums can derive structural equality when their components allow it. Named types opt in to public equality and ordering, with order fixed by field or constructor declaration order. Secrets taint the comparison. Functions, rights and receipts have no implicit equality.

```fari
refrain twice<T: Type>(x: T) -> (T,T) where Copy(T)
    return (x,x)
end

refrain map_page<A: Data, B: Data, N: Nat, E: Effects>(
    xs: Window<A,N>, f: Fn(A) -> B ! E
) -> Window<B,N> ! E
    return map(xs, f)
end
```

`map` preserves actual length. It visits elements from left to right, stops on failure and charges N invocations of the supplied callback in the worst case. Its reusable callback cannot close over a ticket. The callback's work summary travels separately from E. Write `map_page(rows, needs_help)`, or `map_page::<Task,Bool,32,{}>(rows, needs_help)` when inference lacks evidence. No generic argument can name a live scope it does not possess.

## Indexed choices

A constructor can establish equalities. This permits a bounded family of different results without type casts. This form of indexed sum is a generalized algebraic data type.

```fari
choice Request<T: Data>
    StatusOf(TaskId) returns Request<Status>
    IsReady(TaskId)  returns Request<Bool>
end

refrain answer<T: Data>(r: Request<T>, task: Task) -> Option<T>
    return match r
        StatusOf(id) -> if id == task.id then Some(task.status) else None
        IsReady(id)  -> if id == task.id then Some(is_ready(task.status)) else None
    end
end
```

Here `TaskId` exports `Eq` and `is_ready` is a pure predicate. Inside the second arm the checker learns `T = Bool`. When the arm ends it forgets that equality. Constructor results may refine indices of their own fully applied type only. Index patterns use first-order types, closed constructors, rigid names and supported affine expressions. No equations on arbitrary functions. Indexed elimination requires an expected result type. Hidden constructor variables are opened as fresh rigid variables. An impossible constructor may be omitted only with a checked contradiction.

## Surface grammar contract

This grammar covers the added type-bearing forms. Layout, operator precedence for legacy instructions and the nine wire acts remain edition-selected. `nl` denotes a logical line break. A newline within matched delimiters continues the line.

```text
decl     ::= ["export"] ("type" | "opaque") U params? "=" ty derives?
           | ["export"] "record" U params? derives? nl (field nl)+ "end"
           | ["export"] "choice" U params? derives? nl variant+ "end"
           | ["export"] ("refrain" l params? | "decision" l) args
             "->" ty effects? where? depth? nl body "end"
           | "input" l ":" ty ["=" expr]
derives  ::= "derives" U ("," U)*
params   ::= "<" binder ("," binder)* ">"
binder   ::= U ":" kind
args     ::= "(" [field ("," field)*] ")"
field    ::= l ":" ty
variant  ::= U ["(" [payload ("," payload)*] ")"] ["returns" ty] nl
payload  ::= [l ":"] ty
ty       ::= atom ["@" label]
atom     ::= U ["<" static ("," static)* ">"]
           | "(" [ty ("," ty)*] ")"
           | "{" [field ("," field)*] [","? ".." U] "}"
           | ("Fn" | "Once") "(" [ty ("," ty)*] ")" "->" ty effects?
           | "exists" binder where? "." ty
static   ::= ty | nat | dim | row | label | effectset | scope | state
effects  ::= "!" (effectset | U)
where    ::= "where" predicate ("," predicate)*
depth    ::= "depth" nat
call     ::= l ["::" "<" static ("," static)* ">"] "(" [expr ("," expr)*] ")"
```

Uppercase ASCII initials name types, static binders and constructors. Lowercase initials name ordinary bindings. Each may continue with ASCII letters, digits or underscore up to 64 characters total. Old contextual words such as `page` and `first` are ordinary names outside their grammatical roles in the new edition. Legacy actor and wire identifiers retain their existing restrictions. A constructor name must resolve uniquely in the expected type or be qualified, e.g. `Status.Ready`. Tuple arity one is grouping. Empty tuple is Unit. Whitespace is insignificant around type punctuation. `#` starts a comment outside a quoted string. Legacy printable ASCII literals keep their spelling. Explicit UTF-8 data enters through a checked byte decoder.

**The lexer must know where a type starts.** In a type slot, `Text<32>` contains a decimal bound. In an expression `<32>` is one glyph. After a sender `<say>` is a frame kind. Nested `>>` closes two constructors. Only `::<` selects explicit type application in expression position. In a type argument, parse by declared kind after collecting declarations. No dependence on the value of a symbol or its runtime type. Acoustic scanning remains byte-oriented even when the token in type context is a number.

Declarations are module-level. The `derives` clause is disallowed on transparent aliases. A file is the default module. Imports resolve through a locked, acyclic compilation unit. Local value bindings are immutable, nonrecursive and monomorphic. A top-level `refrain` with declared parameters is the unit of generalization. Only an explicitly annotated refrain can recursively call itself under a finite depth. An implementation may introduce local syntax sugar only with a unique desugaring to these rules.
