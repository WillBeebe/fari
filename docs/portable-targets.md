# Local actors, conversation scores and finite decision libraries

Run these examples from the Fari repository root with a current build of `faric`. All five commands emit their outputs offline.

## Erlang/OTP actors

For Fari 4, see [typed local actors on Go and Erlang/OTP](fari4/async.md). The original Fari 1 target below remains available.

```sh
faric erlang -o ensemble.erl examples/actors.fari
erlc -Werror ensemble.erl
erl -noshell -eval 'io:format("~p~n", [ensemble:run()]), halt().'
```

Each Fari 1 singleton actor gets its own linked OTP `gen_server`. The sender forwards each request to its recipient. The recipient evaluates its role's handler, remembers the last word from that sender and sends its answer back. The sender completes the caller's ticket. The example submits two messages before awaiting either and returns `[{high,{echo,...}}, {low,{echo,...}}, {encore,{refer,...}}]` in await order. Each run starts fresh actors and stops them on exit.

The filename supplies the Erlang module name. Standard output uses `fari_actors`. The target supports local send, await, literal or copied words, equality branches and per-sender history. The Fari checker enforces the source program's outstanding-ticket and mailbox bounds. OTP controls scheduling across independent senders. Signed transport, durable memory, pools and supervision directives require the native runtime.

## Follow and hear a conversation

```sh
faric score -o clarification.svg examples/fari4/clarify_trace.fari
faric midi -voices -o clarification.mid examples/fari4/clarify_trace.fari
faric check -o recovered.fari clarification.mid
cmp examples/fari4/clarify_trace.fari recovered.fari
```

Open the SVG directly in a browser. Read down the lanes in execution order. A curve joins each reply to the earlier turn it cites. Click or keyboard-activate a turn to highlight its executed source and hear the frame payload in the existing Fari stereo token spelling. An empty question has a visible turn and no sounding tokens. The score uses the bounded local player and embeds up to 16,384 payload tokens. The vertical spacing shows turn order. It carries no measurement of network latency. Use `-decision name` to select a decision when the player needs one.

The MIDI file carries the exact source on the monophonic track named `Fari source/1`. With `-voices`, each executed speaker also has a track on a shared timeline. Solo a speaker to follow its part. For a stylesheet, library or other checked file, omit `-voices` to encode just the source. Decode an edited source track with `faric check -o`, which checks the recovered program before writing it.

Source note numbers 32–95 spell literal glyphs 00–63. Every other source byte is a pair of notes, 96–111 for its high nibble and 112–127 for its low nibble. Editing glyph note 95 to 94 changes `<63>` to `<62>`. Whitespace, UTF-8 comments and repeated notes survive a round trip. Preserve the track name, note order and monophony. Timing and nonzero attack velocity are editable. Speaker tracks are performances and can be edited independently. The source limit is 1 MiB.

## Call a finite decision from Wasm or C

```sh
faric wasm -o signal.wasm examples/fari4/signal.fari
node -e 'const m = new WebAssembly.Module(require("fs").readFileSync("signal.wasm")); console.log(new WebAssembly.Instance(m).exports.fari_advance(1, 1))'

faric cabi -o signal.go examples/fari4/signal.fari
go build -buildmode=c-archive -o signal.a signal.go
```

Both targets use the checked Fari 4 decision tables. Each exported pure decision or refrain becomes `fari_<name>`. Inputs and results are signed 32-bit integers. Bool uses 0 and 1. A choice without payloads uses zero-based declaration order, including choices with explicit wire tags. The example returns 2 (`Answered`) for `advance(Heard, true)`. An out-of-domain input returns −1. The existing finite-table limits apply, including 4,096 rows per export. Text, payload-bearing choices and effectful entry points are outside this ABI.

The Wasm module has no imports and keeps its lookup data in private memory. The C command emits a Go package for cgo. Building the archive also produces `signal.h` with the prototypes. A C host includes that header and links the archive. Compiling the Fari source itself requires only Go.
