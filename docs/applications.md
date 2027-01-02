# Fari 5 applications (experimental)

`export application` defines a bounded program with the `fari.application/1` interface. It is separate from [`export conversation`](fari5.md). A conversation does not need a new flag, and the application compiler does not change the conversation format.

Opt in with `-experimental-app` before or after the command name, or set `FARI_EXPERIMENTAL_APP=1` for the commands that handle application source: `app`, `test`, `hunt`, `schema`, `check`, `fmt`, `explain` and `interface`. For applications with imports, pass `-modules dir` to resolve pinned dependencies. For `internal/` dependencies, identify the importing module explicitly: `-importer` on `app` and `test`, or `-module` on `check`, `explain` and `interface`. `assess` does not require opt-in.

## Try it offline

Run these commands from the Fari checkout with Go 1.27 or later and the pinned dependencies cached. If necessary, run `go -C wire mod download` while online first. Use a new directory for outputs: generation is not an update-in-place operation.

```sh
out=$(mktemp -d)
GOWORK=off GOPROXY=off go -C wire build -mod=readonly -trimpath -o "$out/faric" ./cmd/faric
src=wire/fari5app/examples
"$out/faric" app -experimental-app -caps-json -o "$out/caps.json"
(
  export FARI_EXPERIMENTAL_APP=1
  "$out/faric" check "$src/retry_budget.fari"
  "$out/faric" explain -json "$src/retry_budget.fari"
  "$out/faric" test -seed 42 -json "$src/retry_budget.fari"
  "$out/faric" app -profile go -target go_lib -outdir "$out/health" "$src/health_fold.fari"
)
```

The [retry example](../wire/fari5app/examples/retry_budget.fari) combines an explicit scenario with a generated property. The scenario checks the boundary at attempts two and three. The property checks 32 generated inputs using a repeatable seed. Keep the input, seed and compiler revision when reporting a failure. The reference evaluator is the default. To check the same scenario and property on the reference evaluator, Go, GJS and Python, add `-targets eval,go,js,python` before the source filename. Inspect `target_outcomes` for actual execution status; generating a runner is not the same as executing it.

The [health fold](../wire/fari5app/examples/health_fold.fari) accepts at most 64 observations. It validates the full input before stopping at the third consecutive healthy sample. The Go output is an importable package, not a server or a process launcher. Use `-profile js` or `-profile python` with `-outdir` for portable code and declarations. Support is per operation: inspect the matrix from the compiler you actually built, and check diagnostics for the selected source. A profile name is not a guarantee that every program can run on that target.

`test` exits unsuccessfully with `status: "no_tests"` in the JSON report if the program has neither a scenario nor a property. Use `check` for validation without running tests.

## Hunt for backend disagreements

`hunt` writes random programs, runs each one on the reference evaluator and on the Go, Python, JavaScript, Erlang and WebAssembly backends, and reduces whatever differs to a small source file. It needs no input, only the tools of the targets you select: `go`, `python3`, `gjs` (for JavaScript and WebAssembly), `erl` and `erlc`.

```sh
faric hunt -experimental-app -seed 1 -programs 10 -outdir hunt-1
faric hunt -experimental-app -seed 100 -programs 1000 -time 10m -targets python,js
```

The output directory holds `report.json` and one `.fari` file per finding, with the call and both answers in comments at the top. The command exits unsuccessfully if it finds anything. The same seed, program count, targets and compiler give the same programs. `-time` stops new programs from starting; reducing what was already found takes longer.

- A finding says that two answers differ. The evaluator is the reference, but read the program before deciding which side is wrong. If every backend gives the same other answer, suspect the evaluator.
- `declined` functions use something that a backend refuses to compile, such as `Float64` on Erlang. A refusal is not a disagreement.
- WebAssembly compiles a small part of the language, such as arithmetic, records, choices, `Seq` and casts. When it is a target, every second program stays within that part; when it is the only target, all of them do.
- One function that a backend cannot build hides nothing: the program is split until that function is alone. It does make the hunt slower, so fix those first.
- The programs use pure functions only. Effects, actors, services and user interfaces have [their own checks](../wire/fari5app/harness).
- No findings means that these programs agreed. It does not prove that the backends do.

## Step limits

The verifier checks each `repeat` and `fold` bound against the profile's
`max_loop_steps`. The reference evaluator also uses this ceiling for cumulative
work in a pure call. With default charges, even returning the literal `true`
costs two steps, one for the call and one for the literal. A one-step limit
produces `E-BUDGET`. Differential reports distinguish this as `F5-EVAL-STEPS`
so an unrelated bounds trap on another target cannot pass as a match.

Check `evaluator_step_meter` separately from `bounded_loops` in `-caps-json`.
Only the reference evaluation in `test_runner` has this meter. Generated
targets can complete the same call, which still fails the comparison. Enforce
independent time and memory limits in the host. If the exact step meter is
required, reject targets where the feature is false or missing.

## Rounding in casts

A cast that drops digits rounds the way a type tells it to. The modes are `half_even`, `half_up`, `trunc`, `floor` and `ceil`.

- **To `Fixed`:** the target type's mode. `2.5` as `Fixed<0, 9, floor>` is `2`.
- **From `Fixed` to an integer:** the mode of the type being cast. A `Fixed<2, 9, floor>` holding `-0.10` becomes `-1`, the same way that dividing it rounds.
- **From `Float64` to an integer:** the mode of the `Float64` type, which is the profile's `float_rounding` unless the type names its own.

Without a named mode, all of them use `half_even`. To round one cast differently, go through a `Fixed` with no decimals: `(price as Fixed<0, 9, ceil>) as Int64`. An unsigned target still refuses a negative result, so `-0.10` with `floor` is an overflow, not `0`. This rule covers the reference evaluator and the Go, Python, JavaScript, Erlang and WebAssembly backends; Erlang has no `Float64`. C declines numeric casts to or from `Fixed` and casts from `Float64` to an integer; WebAssembly declines a cast to `Result`.

## Application JSON versus host values

`json_encode` and `json_decode` use the application data model. A 64-bit integer is a JSON number, not a quoted string: for example, `9007199254740993` must survive a round trip exactly. In JavaScript use the generated codec, not a conversion through `Number`. A choice uses a `variant` discriminator with its payload fields at the same object level, for example `{"count":2,"variant":"Ready"}`. These are application documents, not the in-memory representation of a generated Go struct, a JavaScript binding, or a transport message.

A choice whose variants have no fields can be written as a plain string instead. Mark it with `json "string"`:

```fari
export choice Strategy json "string"
  nil_only
  keep
end
```

`Strategy.keep` is now `"keep"`, not `{"variant":"keep"}`. `json_decode` then refuses the object form. This changes only application JSON. The transport messages that the service and client profiles generate keep their own form.

`json_decode` ignores keys that a record does not declare. Mark the record with `json "closed"` to refuse them:

```fari
export record Reply json "closed"
  strategy: Strategy
end
```

## Describe a type as JSON Schema

`schema` turns Fari types into JSON Schema, so that whoever writes a value can be held to the type while writing it. Most servers for language models accept such a schema as the reply format.

```sh
faric schema -experimental-app replies.fari
faric schema -experimental-app -type BoolParams -shape -o replies.json replies.fari
faric schema -experimental-app -outdir replies replies.fari
```

The output is one JSON object with a schema for each exported record and choice, under its name in snake case. `-outdir` also writes a Go package and an Erlang module in which `decode_bool_params` reads the same JSON into the type. Erlang has no `Float64`, `Set` or `Queue` decoder, so select `-decoders go` for those.

- The schema never allows a shape that `json_decode` refuses. It is stricter in two places: it allows no unknown keys, even where `json_decode` would ignore them, and no `null` for a field marked `omit_if_missing`, which can be left out instead. `JsonValue` with a depth of 1 is a boolean, a number or a string.
- Properties keep the order of the declaration. A model fills them in that order, so put a `reason` before the answer it should support.
- Limits become `maxLength`, `minimum`, `maxItems` and so on. Use `-shape` for a host that accepts only the keywords that describe a shape. The decoder checks the limits either way.
- `Utf8` limits count bytes, while JSON Schema counts characters. Text outside ASCII can fit the schema and still be refused by the decoder. So can a number that JSON Schema accepts as an integer but that is not written as one, such as `1.0`.
- A type that contains itself, and a type without a JSON form such as `PQueue`, is an error.

A schema says what a reply looks like, not whether it is right. Keep the wrong answers possible and check them after decoding.

## Generate a service and its inspector

The [job service](../wire/fari5app/examples/job_service.fari) declares six related profiles and a UI in one program. Build the backend and interactive inspector in separate directories:

```sh
"$out/faric" app -experimental-app -profile bundle -outdir "$out/jobs" "$src/job_service.fari"
"$out/faric" app -experimental-app -profile ui -interactive -outdir "$out/inspector" "$src/job_service.fari"
(
  cd "$out/jobs"
  go mod init example.org/jobs
  GOWORK=off GOPROXY=off go build -mod=readonly ./...
)
```

`bundle` emits the declared service, workflow, store, protocol, CLI and client profiles together with shared types and a manifest. Request a single named profile instead when only that surface is needed. Each of these profiles needs `-outdir` for its complete set of files or `-o manifest.json` for metadata alone; a single Go file is not a complete bundle. The compiler refuses to overwrite existing output files. The inspector uses the HTML and companion assets together; serve the output directory at a site root. Interactive output requires explicit opt-in. Rendering a view does not open a network connection or authorize a backend operation.

The host still owns listeners, credentials, durable storage, schema approval and external execution. Checkpointing is not a promise of exactly-once delivery. Reconcile uncertain requests before retrying them. See [dispatch recovery](../wire/fari5app/examples/dispatch_recovery.fari) for the state-machine example and [quorum orchestration](../wire/fari5app/examples/quorum_orch.fari) for actors. The optional [Nexum bridge](../wire/fari5app/nexumbridge) is for checking replay evidence, not granting permission to act.

For OTP, use `-profile otp -outdir dir` for the complete output. A supervised application needs both its worker and supervisor modules. With `-o name.erl`, keep the sibling supervisor module alongside the worker; stdout alone cannot carry both.

## Evaluate candidates and run the gate

`"$out/faric" assess -json -o "$out/assessment.json" .` inventories the repository without porting its code. Use `-workspace` on a parent of multiple Git repositories. The analysis estimates **candidates** from source constructs; it does not compile them or prove a replacement. Report existing authored Fari, generated files, candidate estimates and externally attested replacements separately. Evidence pins can bind a claim to a particular source revision, but `assess` does not execute the supplied trace or verify that a deployment actually retired the claimed code. Tests and generated code are not new authored production code.

Run `bash scripts/check-applications.sh` with Go, a race-capable C toolchain, Rust, Erlang/OTP 27+, Python 3 and GJS on `PATH`. It builds the compiler, runs the scenario and property, verifies the emitted bundle and UI assets, builds the standalone Go module and runs the relevant package tests with the race detector. The self-host tests cover the bootstrap passes, not replacement of the entire Go compiler. The gate does not publish anything, deploy a service or change a downstream version pin.
