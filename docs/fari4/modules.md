# Pinned Fari 4 modules

A module has a logical identity such as `example.org/replay/policy`. Faric checks its consumers against a public JSON contract. Go compiles the provider and each caller as separate packages. Both the import path and an interface-specific Go symbol must resolve before the program can start.

## Replay the live round policy

The [round policy](../../wire/internal/roundpolicy/policy.fari) used by the actor and session adapters explicitly exports `abstains`, `meets_threshold` and `has_veto` for pinned callers. Its standalone Go library also exposes the choice-valued decisions that those adapters already use. Module mode keeps those decisions private.

Run the offline comparison and the independent adapter checks from the Fari checkout.

```sh
go -C wire test -count=1 ./fari4/modules ./actor ./fari4/sessions \
    -run 'AsyncModulesRoundPolicyReplay|ActorVoteBoundaries|TallyRoundPolicyReplay|TallyDecisionMatrix|RoundAdmissionAndSettlement'
```

The [legacy](../../wire/fari4/modules/testdata/round/legacy.fari) and [checked](../../wire/fari4/modules/testdata/round/checked.fari) test callers pin the same production source under its real Go import path. For a nine-member round, the legacy caller permits a zero threshold. The checked caller requires a quorum between one and nine. The [offline host](../../wire/fari4/modules/testdata/round/replay.go) checks both against independent rules across 120 voter and threshold pairs, ten veto counts and four abstention cases. It includes unreachable thresholds and the largest unsigned 64-bit input. Two clean builds must reproduce the interfaces, Go packages and all 134 decision records byte for byte. No live request or effect runs during replay.

The [production adapter test](../../wire/fari4/sessions/policy_test.go) repeats the matrix through `NewTally` with distinct verified senders. Nine substantive replies satisfy quorum nine. The test checks invalid thresholds against the diagnostic code and source location.

## Build the two example consumers

Run these commands in the Fari checkout. They write into a fresh directory. The [provider](../../wire/fari4/modules/testdata/policy.fari) exports a bounded vote, a PCM chunk, a request protocol and pure functions. The [votes](../../wire/fari4/modules/testdata/votes.fari) and [audio](../../wire/fari4/modules/testdata/audio.fari) sources each pin its interface independently.

```sh
set -eu
out=$(mktemp -d)
src=wire/fari4/modules/testdata
deps="$out/deps"
id=example.org/replay/policy
mkdir -p "$deps/example.org/replay" "$out/policy" "$out/votes" "$out/audio"
go -C wire build -o "$out/faric" ./cmd/faric
cp "$src/policy.fari" "$deps/$id.fari"
"$out/faric" interface -module "$id" -o "$deps/$id.json" "$deps/$id.fari"
"$out/faric" go -module "$id" -package policy -o "$out/policy/policy.go" "$deps/$id.fari"
for caller in votes audio
do
    mod="example.org/replay/$caller"
    "$out/faric" check -module "$mod" -modules "$deps" "$src/$caller.fari"
    "$out/faric" explain -json -module "$mod" -modules "$deps" "$src/$caller.fari"
    "$out/faric" go -module "$mod" -modules "$deps" -package "$caller" \
        -o "$out/$caller/$caller.go" "$src/$caller.fari"
done
cp "$src/replay.go" "$out/main.go"
go -C "$out" mod init example.org/replay
GOWORK=off GOPROXY=off go -C "$out" run . >"$out/decisions.txt"
diff -u "$src/decisions.txt" "$out/decisions.txt"
```

For a new dependency, read `interface_digest` from its published JSON. Put those 64 lowercase hex digits in the second quoted string of the import. The first string is the module path. For example, the votes caller begins with

```fari
fari 4
import "example.org/replay/policy" "69e943f5802bf0bcbeb4870133b2bd27a69e5c9368847aed6e7656a631a1ee77"
```

Use the same `-module` identity across machines. The supported path format is a lowercase dotted host name followed by slash-separated ASCII alphanumeric segments, with underscores or hyphens allowed after the first character. Go's `internal` visibility rules apply. Import dependencies by their logical paths without a `vendor/` prefix. A physical filename supplies diagnostic locations only. Module mode requires a Fari 4 library. A missing, cyclic, ambiguous or unpinned dependency fails at its declaration. An invalid call fails at the call site.

## What changes the pin

`source_digest` is SHA-256 of the original source bytes. `interface_digest` is SHA-256 of the compact Go JSON encoding of `contract`. The [schema](../../wire/fari4/modules/interface.go) fixes field order, orders maps by key and sorts exports and dependency pins by name. Parameter positions matter. Private declaration order and source locations are excluded. The contract covers

- ABI `fari.go_library/1`, logical path, Go library target and a digest of the complete reference profile including the primitive cost table
- Reusable ownership, transparent aliases, inclusive bounds and signed 16-bit PCM layouts in rate, channel and frame order
- Protocol roles, transitions, deadlines, payloads, transport codec identities, reply references and terminal states
- Exported function kind, argument and result types, closed effect row and resource summary, including imported work
- Each direct dependency's logical path and pin, which in turn bind its own imports

A comment or a private implementation change that preserves the contract leaves the pin unchanged. A compatible replacement can change a decision. Run a behavior replay before deploying it. A changed bound, PCM layout, protocol or resource summary requires an explicit pin update. Added effects are rejected in this ABI. Source provenance in an old JSON file describes the version that published it. Rebuild the provider from the intended source when deploying a compatible replacement.

In module mode, generated prelude types and constructors stay private. An exported function named `option` still has the Go name `Option` when a replacement starts using `Some(x)` internally. The [replacement test](../../wire/fari4/modules/modules_test.go) runs both Boolean inputs through the original caller before and after replacing the provider.

## Admission and scope

`check`, `explain`, `interface` and `go` use the same [loader](../../wire/fari4/modules/loader.go), checker, independent IR recheck and Go emission checks. Full builds read `<path>.json` and `<path>.fari` beneath `-modules`, compile the provider separately and compare the resulting contract with the pin. Only its exported signatures, aliases and protocol descriptions enter the caller. A Go library function has a minimum work estimate of one step, even when it returns a literal. Each imported call contributes to the resource budget, including failed match guards before a later arm succeeds. `explain -json` lists the pins under `imports` and reports effects and costs for each local function.

The [example host](../../wire/fari4/modules/testdata/replay.go) passes `policy.Vote` and `policy.Clip` directly into the generated callers. Imported type names stay in the provider's Go package. A transparent range alias uses `uint64` in module mode, and the generated functions validate inclusive bounds on entry. The loader independently derives the codec for each imported protocol payload and checks its identity against the published descriptor.

For an editor with only the JSON files, add `-interfaces-only` to `check` or `explain`. This traverses pinned contracts without opening provider sources. It cannot verify the installed implementation or produce a Go file. The normal build repeats admission with source verification. The Go symbol check catches a stale generated provider even when its Go parameter types are unchanged. These checks assume a trusted compiler and generated packages. A digest does not authenticate a publisher.

The first ABI accepts explicit `export` declarations for pure monomorphic nonrecursive decisions and refrains, transparent closed aliases and closed protocol schemas. Boundary values are `Bool`, `UInt`, `Range`, `Ascii`, `Utf8`, `Text` and fixed `PCM` with at most 32,768 samples per chunk. Protocols are checked descriptions. This library target does not execute actors or exchange protocol frames. Public records, choices, opaque types, generics, authority-bearing values, effectful functions, import aliases and top-level scripts are outside this ABI. Imports use unqualified names and conflicts are errors. The loader permits up to 64 modules including the caller, 16 nested levels and 4 MiB per JSON interface.

Run `go -C wire test -count=1 ./fari4/modules ./cmd/faric -run AsyncModules` to rebuild twice in clean directories, compare generated interfaces, libraries and recorded decisions, relink unchanged clients against a replacement implementation and check refusal before dispatch.
