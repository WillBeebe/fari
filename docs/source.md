# Fari source

This guide starts with Fari 1. A program runs one conversation between two local handsets or [spawns named actors](actors.md) with independent mailboxes. Comlink carries encrypted frames and Nexum verifies their history. For typed inputs and results see [Boolean routes in Fari 2](#boolean-routes-in-fari-2). For the expanded alphabet and reversible WAVs see [Fari 3 and sound](fari3.md).

For typed tracks, timed observations and revisable answers, see [Fari 5 conversations](fari5.md).

## Five lines to a server

```fari
fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard
```

With Go 1.26+ installed, the compiler builds offline. Checking and emitting source require only the compiler. Native `build` and `run` also need the [wire checkout](../wire) and its pinned modules. For dual execution, install a C compiler, cgo and Rust 1.74+ with the 2021 edition. The CLI writes new output files only.

```sh
mkdir -p bin
GOPROXY=off go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
out=$(mktemp -d)
bin/faric check examples/server.fari
bin/faric go -o "$out/server.go" examples/server.fari
bin/faric rust -o "$out/server.rs" examples/server.fari
bin/faric build -o "$out/server" examples/server.fari
"$out/server" -plan
"$out/server-rust" -plan
bin/faric run examples/server.fari -port 8080
```

In another terminal run `curl http://127.0.0.1:8080/`. Stop the foreground server with Ctrl-C. Use `-port 0` to choose a free port and read its URL on stderr. `-plan` prints the route table on stderr without opening a port. The server handles GET and HEAD on exact paths. It returns 404 for missing routes and 405 for other methods on known routes. Only IPv4 loopback is supported. Other processes on this machine can read served text. Keep private material out of responses.

The handler reads a snapshot of completed text. It cannot access the handsets, compiler, filesystem or a model through the request. An error or failed expectation prevents the listener from starting. There are no request-dependent computations yet.

[The same program in glyphs](../examples/server-glyphs.fari) shows the exact encoding. [The streaming version](../examples/hello.fari) splits the message into two frames. Run `bin/faric run examples/hello.fari -text -plan` to see the assembled message and the returned echo.

## Call Fari from Go

Use `-package` to translate a stateless program into a Go source file in an existing module. For example, from the Fari checkout you can build a small package in a temporary module.

```sh
out=$(mktemp -d)
mkdir "$out/greeting"
go -C "$out" mod init example.org/demo
bin/faric go -package greeting -func Hello -route / \
  -o "$out/greeting/hello.go" examples/server.fari
go -C "$out" test ./...
```

Import `example.org/demo/greeting` from the same module and call
`text, err := greeting.Hello(nil)`. The result is `"Hello, world!"` without the HTTP newline. The generated file uses only the Go standard library. Omit `-o` to write it to stdout.

For Fari 1 programs, the generated API follows these rules.

* The function defaults to `Run`. Its argument is `[]uint16`. Pass `nil` for the default performance. A program declaring `input` also accepts a replacement of 1–256 symbols in the range 0–15.
* With `-route /path` the function returns `(string, error)`. The route must be declared in the program and reached on the selected path. The entire program must succeed, including any later expectations or other route registrations.
* Without `-route`, `Run` returns `(RunResult, error)`. The result contains `Last []uint16` for the last completed payload and `Routes map[string]string` for all served text. Renaming the function also renames its result type.

The compiler checks the same frame references and control paths as the executable targets. The generated function evaluates payloads locally, without opening handsets, signing receipts, starting a server or playing audio. Actor and memory programs require an executable. Use `go -package` with `-wav source.wav` for a recoverable source sidecar. Named decisions expose the source digest through the result’s `SourceSHA256()` method.

## Boolean routes in Fari 2

For a Fari 2 rule with named inputs, `-func Busy` generates `BusyInput` and `DefaultBusyInput()`. Supply `-route /busy` to return a single `(bool, error)`. Save this rule as `busy.fari`.

```fari
fari 2
input disabled false
input active 0
input capacity 4
busy = match disabled | active
    true | _           -> true
    _    | >= capacity -> true
    _    | _           -> false
end
answer = a <say> $busy
serve /busy $answer
```

```sh
bin/faric go -package policy -func Busy -route /busy -o busy.go busy.fari
```

```go
in := policy.DefaultBusyInput()
in.Active = 4
busy, err := policy.Busy(in) // true, nil
```

The [Go emitter](../wire/compiler/scalar_match.go) generates a `switch` on the Go fields directly, skipping symbol conversion. This requires a single `match` followed by `say` and `serve`, only `bool` or `uint64` inputs, and literal Boolean answers. Columns must name inputs. Rows may contain wildcards or comparisons to literals or input fields of the same kind.

Omit `-route` for the full result, including `Last` and `Routes`. Full results, text or glyph inputs, computed operands, dynamic answers and `recourse` use the general evaluator, which preserves validation and failure handling. Both forms are local Go functions. Native decision execution uses `faric run -target go`.

## From receipts to decisions

* Start a UTF-8 file with `fari 1`, `fari 2` for decisions, or [`fari 3`](fari3.md) for 64 glyphs. Write one instruction per line. Blank lines and comments beginning with `#` outside a literal are ignored. Names start with a lowercase ASCII letter and may contain lowercase letters, digits and underscores.
* The optional second instruction `input <07><11>` defines a default. The caller may pass `-input '<04><07><11>'` with any 1–256 symbols. Only programs declaring input accept the flag.
* `name = a <say><03><09>` gives the verified receipt a local name. The sender is `a` or `b`. The [nine wire kinds](transport.md) keep their existing rules. Versions 1 and 2 accept `<00>` through `<15>`. Version 3 accepts `<00>` through `<63>`. The compiler and both peers use the same [wire checker](../wire/grammar/checker.go).
* `$name` copies a complete received payload. `@name` cites a prior signed receipt by ID. Use either, both or neither as the frame allows. `$input` supplies caller data. It has no ID. `<part>` is provisional, `<end>` returns the assembled utterance and `<cancel>` abandons it. Neither a part nor a cancellation can supply a payload.
* A literal like `"Hi"` supplies printable ASCII as two symbols per byte, high nibble first. There are no escapes or embedded double quotes. Even `"<say>"` is inert text. The output flag `-text` decodes complete nonempty utterances using that convention. The default output shows glyphs. `-json` emits the primary run's receipt summaries, one per line.
* `expect heard == hello` compares payloads. A mismatch fails the program. Use `if heard != hello`, an optional `else` and `end` to choose a response. Both comparisons support equality and inequality. Names created inside an arm stay in that arm. Finish streams before entering or leaving a branch. All paths must obey the wire grammar, even a path that the default input misses.
* `remember $sound $lesson 0.90` proposes a pair of verified receipt payloads and a confidence. `if recalled $sound $proposal 0.75` checks the latest matching observation in the retained window (4,096 committed events for a program without a declaration). Each word must contain 1–15 symbols. Supply `-memory DIR -seat NAME` to access [a private timeline](timeline.md). With these flags, `-plan` emits the proposed writes and routes without committing or listening.
* `serve /path $heard` registers a nonempty received payload as printable ASCII with a final newline. Paths use letters, digits, underscores, hyphens and slashes. Register a path at most once per execution. The decoder validates text at runtime. The program must finish successfully before serving.
* `repeat 3` runs its body three times. `for seen chosen in sensory last 8` visits committed word pairs in chronological order. End both with `end`. Use `break` to stop the innermost loop. Each iteration has its own local names and receipt IDs.
* A [memory declaration](gorilla.md) follows the header and optional input. `codec gorilla` stores an observation directory and independently decodable pages. Set the visible history with `retain` and optionally tune `page`. The `persist` option keeps the memory between runs.
* Limits are 1 MiB of source, 256 nonblank instructions including the header, six conditionals, 256 symbols per frame and 4,096 per assembled stream. The checker budgets the longest valid replacement input. It rejects a copy that could overrun the next frame. The expanded loop bodies must fit a 256-instruction budget. Fari has no shell commands or host-language escapes.

## The two targets

For Fari 1 and supported Fari 2 and 3 streams, `faric build` produces a Go executable at the requested path and a Rust executable with `-rust` appended. `faric run` builds both and a separate [comparison runner](../wire/internal/compare). The runner executes the programs separately and compares order, source line, sender, kind, payload, reply edges, memory heads, proposed writes and HTTP routes. With `-wav` it also checks audio digests. The dual runner publishes one result only after both agree. It starts one HTTP listener. Standalone binaries each run their own listener.

Use `-target go` or `-target rust` before the filename for a single build or run. Go-only builds need no Rust installation. Put the compiler in the checkout's `bin` directory or point `FARI_WIRE` at a trusted checkout's `wire` directory. The emitted Go imports `stage`. Rust compiles control flow, receipt handling, comparisons and drops natively. It links [the Go runtime archive](../wire/cmd/farirt) through a small [C ABI](../wire/compiler/runtime.rs). The two targets share transport, validation, memory storage, HTTP and audio. Agreement can find code generation differences but cannot rule out a shared bug.

Both the Go executable and Rust’s C interface select the stream version from the source header. `fari 1` uses `fari/source/1` and v0. `fari 2` uses `fari/source/2` and v1, with 4,096 symbols per input or frame and 65,536 per assembled stream. V1 JSON receipts and memory plans include `StreamVersion: 1`. This field is absent in v0. `fari 3` uses `fari/source/3` and v1 with the same length limits. Fari 2 and 3 actors and decision syntax require `-target go`. The Rust templates select their version process-wide, so use a separate process for each concurrent version.

The source SHA-256 and invocation bind the disposable pair. The [decision digest](../wire/stage/stage.go) also binds the decision name and effective input words in declaration order. Each run creates fresh keys and salts. IDs and graph roots therefore differ. Comparisons normalize reply IDs to earlier frame numbers and leave the primary output intact. A JSON trace summarizes receipts verified during execution. It lacks the signed graph needed for independent verification later. Neither a trace nor an echo grants standing authority or creates a durable obligation.

## Trace a Go program

Use `-trace` to follow a Go executable through the source. For example, run

```sh
bin/faric run -target go -trace examples/fari3/answer.fari -json -plan
```

The program writes one JSON object per step to stderr. The one-based source
line is `step`. A comparison includes its Boolean `test` result. A loop
reports the one-based `iteration` at the start of each pass, followed by
the executed body. A branch that the program skips produces no body events.
Verified receipts stay on stdout. Diagnostics and route plans also use stderr.

`faric go -trace` and `faric build -target go -trace` generate the same
hooks. To single-step a stream or decision, run the traced executable with
`FARI_STEP=1` and write one byte to stdin to continue after each event.
Closing stdin while it waits ends the run. Actors always continue without
waiting for input so their deadlines remain independent of the player.

## What can outlive a conversation?

A [remembered lesson](../examples/remember.fari) can outlive the process. Memory is opt-in. A successful dual invocation commits the agreed writes once. Keep distinct applications in separate directories, even if they share a seat name.

The compiler computes a safe last use for each receipt. A use in an inner branch can extend the lifetime through its matching `end`. Go drops the reference through `stage.Release`. Rust emits `drop`. The verification graph remains intact until the conversation closes. Dropping a reference does not promise secure erasure.

Generated executables embed the source. A run without `-wav` keeps no audio score. With `-wav`, the [tape](../wire/score/score.go) packs two symbols per byte for versions 1 and 2, or one symbol per byte for version 3. The runtime also records events for the acoustic encoding. Keep the source, binaries and WAV files private.

## Listen and verify

```sh
out=$(mktemp -d)
bin/faric check -wav "$out/source.wav" examples/fari3/answer.fari
bin/faric check -o "$out/back.fari" "$out/source.wav"
cmp examples/fari3/answer.fari "$out/back.fari"
bin/faric run "$out/source.wav" -plan -wav "$out/answer.wav"
bin/faric run examples/encore.fari -wav "$out/twist.wav"
bin/faric run examples/encore.fari -input '<07><11>' -wav "$out/echo.wav"
bin/faric run examples/repair.fari
go -C wire test -mod=readonly -race ./...
go -C wire vet ./...
```

[Fari 3 and sound](fari3.md) describes the exact PCM spelling, wire token API and recovery limits. Every source version can be recorded without execution. A successful run adds events, sustained notes for completed utterances and distinct closing phrases for rulings. Zero has a pitch. Only pauses and absent channels are silent. Changing the input to [encore](../examples/encore.fari) hands the closing phrase from handset `a` to handset `b`.
