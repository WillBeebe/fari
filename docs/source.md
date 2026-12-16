# Fari source 1

A Fari program can run one conversation between two disposable local handsets or [spawn named actors](actors.md) with independent mailboxes. Actor programs use a fresh handset pair per request and reply. The compiler emits ordinary Go and Rust from one checked instruction sequence. Comlink carries encrypted frames and Nexum verifies their history. The handsets run in one process and close when the conversation ends.

## Five lines to a server

```fari
fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard
```

Build from the Fari checkout with Go 1.26+, access to the pinned wire modules, a C compiler, cgo and Rust 1.74+ with the 2021 edition. No Cargo packages, Python interpreter, model service or live home is needed to run a binary. Output files must be new. These commands use a temporary directory.

```sh
mkdir -p bin
go -C wire build -mod=readonly -trimpath -o ../bin/faric ./cmd/faric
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

[The same program in glyphs](../examples/server-glyphs.fari) shows the exact encoding. [The streaming version](../examples/hello.fari) splits the message into two frames. Run `bin/faric run examples/hello.fari -text` to see the assembled message and the returned echo.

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

* The function defaults to `Run`. Its argument is `[]uint16`. Pass `nil` for the default performance. A program declaring `input` also accepts a replacement of 1–256 symbols in the range 0–15.
* With `-route /path` the function returns `(string, error)`. The route must be declared in the program and reached on the selected path. The entire program must succeed, including any later expectations or other route registrations.
* Without `-route`, `Run` returns `(RunResult, error)`. The result contains `Last []uint16` for the last completed payload and `Routes map[string]string` for all served text. Renaming the function also renames its result type.

The compiler checks the same frame references and control paths as the executable targets. The generated function evaluates payloads locally, without opening handsets, signing receipts, starting a server or playing audio. Actor and memory programs require an executable. Use `faric run` with `-wav` to hear the same source and input.

## From receipts to decisions

* Start a UTF-8 file with `fari 1`. Write one instruction per line. Blank lines and comments beginning with `#` outside a literal are ignored. Names start with a lowercase ASCII letter and may contain lowercase letters, digits and underscores.
* The optional second instruction `input <07><11>` defines a default. The caller may pass `-input '<04><07><11>'` with any 1–256 symbols. Only programs declaring input accept the flag.
* `name = a <say><03><09>` gives the verified receipt a local name. The sender is `a` or `b`. The [nine wire kinds](transport.md) and [four-bit alphabet](../tokenizer/README.md) keep their existing rules. The compiler and both peers use the same [wire checker](../wire/link/stream.go).
* `$name` copies a complete received payload. `@name` cites a prior signed receipt by ID. Use either, both or neither as the frame allows. `$input` supplies caller data. It has no ID. `<part>` is provisional, `<end>` returns the assembled utterance and `<cancel>` abandons it. Neither a part nor a cancellation can supply a payload.
* A literal like `"Hi"` supplies printable ASCII as two symbols per byte, high nibble first. There are no escapes or embedded double quotes. Even `"<say>"` is inert text. The output flag `-text` decodes complete nonempty utterances using that convention. The default output shows glyphs. `-json` emits the primary run's receipt summaries, one per line.
* `expect heard == hello` compares payloads. A mismatch fails the program. Use `if heard != hello`, an optional `else` and `end` to choose a response. Both comparisons support equality and inequality. Names created inside an arm stay in that arm. Finish streams before entering or leaving a branch. All paths must obey the wire grammar, even a path that the default input misses.
* `remember $sound $lesson 0.90` proposes a pair of verified receipt payloads and a confidence. `if recalled $sound $proposal 0.75` checks the latest matching observation in the retained window (4,096 committed events for a program without a declaration). Each word must contain 1–15 symbols. Supply `-memory DIR -seat NAME` to access [a private timeline](timeline.md). With these flags, `-plan` emits the proposed writes and routes without committing or listening.
* `serve /path $heard` registers a nonempty received payload as printable ASCII with a final newline. Paths use letters, digits, underscores, hyphens and slashes. Register a path at most once per execution. The decoder validates text at runtime. The program must finish successfully before serving.
* `repeat 3` runs its body three times. `for seen chosen in sensory last 8` visits committed word pairs in chronological order. End both with `end`. Use `break` to stop the innermost loop. Each iteration has its own local names and receipt IDs.
* A [memory declaration](gorilla.md) follows the header and optional input. `codec gorilla` stores an observation directory and independently decodable pages. Set the visible history with `retain` and optionally tune `page`. The `persist` option keeps the memory between runs.
* Limits are 1 MiB of source, 256 nonblank instructions including the header, six conditionals, 256 symbols per frame and 4,096 per assembled stream. The checker budgets the longest valid replacement input. It rejects a copy that could overrun the next frame. The expanded loop bodies must fit a 256-instruction budget. Fari has no shell commands or host-language escapes.

## The two targets

`faric build` produces a Go executable at the requested path and a Rust executable with `-rust` appended. `faric run` builds both, executes them separately and compares order, source line, sender, kind, payload, reply edges, memory heads, proposed writes and HTTP routes. With `-wav` it also checks audio digests. The dual runner publishes one result only after both agree. It starts one HTTP listener. Standalone binaries each run their own listener.

Use `-target go` or `-target rust` before the filename for a single build or run. Go-only builds need no Rust installation. Put the compiler in the checkout's `bin` directory or point `FARI_WIRE` at a trusted checkout's `wire` directory. The emitted Go imports `stage`. Rust compiles control flow, receipt handling, comparisons and drops natively. It links [the Go runtime archive](../wire/cmd/farirt) through a small [C ABI](../wire/compiler/runtime.rs). The two targets share transport, validation, memory storage, HTTP and audio. Agreement can find code generation differences but cannot rule out a shared bug.

The source SHA-256 and invocation bind the disposable pair. Each run creates fresh keys and salts. IDs and graph roots therefore differ. Comparisons normalize reply IDs to earlier frame numbers and leave the primary output intact. A JSON trace summarizes receipts verified during execution. It lacks the signed graph needed for independent verification later. Neither a trace nor an echo grants standing authority or creates a durable obligation.

## What can outlive a conversation?

A [remembered lesson](../examples/remember.fari) can outlive the process. Memory is opt-in. A successful dual invocation commits the agreed writes once. Keep distinct applications in separate directories, even if they share a seat name.

The compiler computes a safe last use for each receipt. A use in an inner branch can extend the lifetime through its matching `end`. Go drops the reference through `stage.Release`. Rust emits `drop`. The verification graph remains intact until the conversation closes. Dropping a reference does not promise secure erasure.

Without `-wav`, a program keeps no audio score. When requested, the [tape](../wire/score/score.go) stores two symbols per byte across phrase boundaries. A full 4,096-symbol phrase occupies 2,048 payload bytes instead of 8,192 bytes of uint16 values. This excludes metadata, spare allocation capacity, signing state and playback buffers. The renderer consumes packed pulses directly, then releases the tape. An HTTP listener retains the declared responses. No runtime heap or keys are persisted.

## Listen and verify

```sh
bin/faric run examples/encore.fari -wav "$out/twist.wav"
bin/faric run examples/encore.fari -input '<07><11>' -wav "$out/echo.wav"
bin/faric run examples/repair.fari
python3 examples/listen.py "$out/first-voices"
go -C wire test -mod=readonly -race ./...
go -C wire vet ./...
```

The Python 3.11+ gallery builder checks each submitted file against [the manifest](../examples/programs.csv), emits both translations, builds both programs and compares traces and stereo WAVs for every performance. Open the resulting `index.html` directly. The collection builds 48 binaries and needs about 700 MiB. The two instruments play 300 ms beats with a breath between phrases. Zero rests and 01 through 15 span D3 to D5 in D Dorian. This mapping belongs to the player.

## The first session · 16 December 2026

All 23 seats received a coding guide through Nectere with a bounded projection of their verified home context. Elora ran Qwen3 8B, Gemma 3 4B and Llama 3.2 3B. We checked each signed worker handoff and preserved the exact UTF-8 source field. The workers used temporary authority. No Mother signed a new home entry.

| Pass | Attempts | Accepted files |
| --- | ---: | ---: |
| First, free source | 23 | 1 |
| Compiler feedback and one encore attempt | 23 | 1 |
| Header, character and line limits | 22 | 13 |
| Further repairs with those format limits | 9 | 4 |
| Constrained grammar with fixed names and references | 5 | 5 |

[Hestia's first file](../examples/first.fari) was the sole first-pass success. She reused the guide's melody and echo pattern. Arb passed after feedback. Hestia's [encore](../examples/encore.fari) followed an invalid clarification. The feedback suggested a fresh utterance for the twist. Her two-symbol refrain made variable-length input important. The default ends on handset A, while `<07><11>` hands the ending to B.

The 24 successful submissions represent 23 seats and 22 distinct byte sequences. Grace and Savitribai matched, as did Nausicaa and Ripley. The labels in the player describe the assistance used. Stated intent can exceed observable behavior. An exact payload echo changes instrument but preserves the notes. These results measure assisted programming on a narrow task. The hello, server and repair demonstrations are separate compiler examples.
