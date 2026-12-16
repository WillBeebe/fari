//go:build cgo

package main

/*
#include <stdint.h>

// A callback gets a fresh, pointer-free pair of records. No worker borrows
// the startup handle. Keep the layouts in sync with compiler/actors.rs.
typedef struct {
    double confidence;
    int count, observations, decisions, previousCount;
    uint16_t tokens[256], observation[15], decision[15], previous[256];
    uint8_t role[65], kind[6], from[65], to[65];
} fari_actor_input;

typedef struct {
    int line, count;
    uint16_t tokens[256];
    uint8_t kind[6];
} fari_actor_output;

typedef int (*fari_actor_start)(uintptr_t);
typedef int (*fari_actor_receive)(const fari_actor_input *, fari_actor_output *);
int call_actor_start(fari_actor_start, uintptr_t);
int call_actor_receive(fari_actor_receive, const fari_actor_input *, fari_actor_output *);
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"runtime/cgo"
	"slices"
	"unsafe"

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/stage"
)

// Only the synchronous start callback can invoke spawn, send and wait.
// Keep its first failure even if the caller continues after an error.
type actorExecution struct {
	script *actor.Script
	err    error
}

func (e *actorExecution) status(err error) C.int {
	if err != nil {
		e.err = err
		return -1
	}
	return 0
}

// A stale or unrelated handle is an ABI error. Do not unwind through C.
func actorHandle(h C.uintptr_t) (e *actorExecution) {
	defer func() {
		if recover() != nil {
			e = nil
		}
	}()
	e, _ = cgo.Handle(h).Value().(*actorExecution)
	if e != nil && e.err != nil {
		return nil
	}
	return e
}

//export FariActorControl
func FariActorControl(h C.uintptr_t, op, name, arg *C.char, limit C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if op == nil || name == nil || arg == nil {
		return e.status(errors.New("missing native actor control"))
	}
	return e.status(e.script.Control(C.GoString(op), C.GoString(name), C.GoString(arg), int(limit)))
}

//export FariActorSpawn
func FariActorSpawn(h C.uintptr_t, name, role *C.char) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if name == nil || role == nil {
		return e.status(errors.New("missing native actor name or role"))
	}
	return e.status(e.script.Spawn(C.GoString(name), C.GoString(role)))
}

//export FariActorSend
func FariActorSend(h C.uintptr_t, from, to, ticket, kind, source *C.char, payload *C.uint16_t, count C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if from == nil || to == nil || ticket == nil || kind == nil || source == nil {
		return e.status(errors.New("missing native actor request"))
	}
	tokens, err := symbols(payload, count, C.int(limits.V0.FrameSymbols))
	if err != nil {
		return e.status(err)
	}
	// Send can outlive the Rust slice even if it enqueues immediately.
	return e.status(e.script.Send(C.GoString(from), C.GoString(to), C.GoString(ticket), C.GoString(kind), C.GoString(source), slices.Clone(tokens)))
}

// FariActorWait copies a verified response into the caller's 256-word buffer.
//
//export FariActorWait
func FariActorWait(h C.uintptr_t, ticket *C.char, dst *C.uint16_t) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || dst == nil {
		return e.status(errors.New("missing native actor ticket or output"))
	}
	tokens, err := e.script.Await(C.GoString(ticket))
	if err != nil {
		return e.status(err)
	}
	if len(tokens) > limits.V0.FrameSymbols {
		return e.status(fmt.Errorf("native actor reply exceeds %d tokens", limits.V0.FrameSymbols))
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(dst)), len(tokens)), tokens)
	return C.int(len(tokens))
}

// actorText copies bounded nonempty ASCII into a zero-initialized field.
func actorText(dst []C.uint8_t, s string) bool {
	if len(s) == 0 || len(s) >= len(dst) {
		return false
	}
	for i := range len(s) {
		if s[i] == 0 || s[i] > 127 {
			return false
		}
		dst[i] = C.uint8_t(s[i])
	}
	return true
}

func actorWords(dst []C.uint16_t, tokens []uint16) bool {
	if len(tokens) > len(dst) {
		return false
	}
	for i, v := range tokens {
		if v > 15 {
			return false
		}
		dst[i] = C.uint16_t(v)
	}
	return true
}

func nativeReceive(receive C.fari_actor_receive, m actor.Incoming) (actor.Reply, error) {
	var in C.fari_actor_input
	if !actorText(in.role[:], m.Role) || !actorText(in.kind[:], m.Kind) ||
		!actorText(in.from[:], m.From) || !actorText(in.to[:], m.To) ||
		len(m.Tokens) == 0 || !actorWords(in.tokens[:], m.Tokens) ||
		!actorWords(in.observation[:], m.Observation) || !actorWords(in.decision[:], m.Decision) ||
		!actorWords(in.previous[:], m.Previous) || !(m.Confidence >= 0 && m.Confidence <= 1) {
		return actor.Reply{}, errors.New("invalid native actor input")
	}
	in.confidence = C.double(m.Confidence)
	in.count = C.int(len(m.Tokens))
	in.observations = C.int(len(m.Observation))
	in.decisions = C.int(len(m.Decision))
	in.previousCount = C.int(len(m.Previous))
	var out C.fari_actor_output
	if status := C.call_actor_receive(receive, &in, &out); status != 0 {
		return actor.Reply{}, fmt.Errorf("native actor handler failed (status %d)", status)
	}
	// Bound the scan even for malformed callbacks without a terminator.
	end := slices.Index(out.kind[:], 0)
	if end <= 0 {
		return actor.Reply{}, errors.New("invalid native actor reply kind")
	}
	kind := C.GoStringN((*C.char)(unsafe.Pointer(&out.kind[0])), C.int(end))
	if kind != "echo" && kind != "refer" && kind != "which" {
		return actor.Reply{}, errors.New("unsupported native actor reply kind")
	}
	tokens, err := symbols(&out.tokens[0], out.count, C.int(limits.V0.FrameSymbols))
	if err != nil {
		return actor.Reply{}, err
	}
	return actor.Reply{Kind: kind, Tokens: slices.Clone(tokens), Line: int(out.line)}, nil
}

// FariActors borrows C strings and two function pointers for one synchronous
// execution. Execute joins workers before the callback pointers expire.
//
//export FariActors
func FariActors(argc C.int, argv **C.char, digest, memory *C.char, retain C.int, start C.fari_actor_start, receive C.fari_actor_receive, inputSize, outputSize C.size_t) C.int {
	status := func(err error) C.int { return C.int(stage.ExitCode(os.Stderr, err)) }
	if argc < 0 || (argc > 0 && argv == nil) || digest == nil || memory == nil || start == nil || receive == nil ||
		inputSize != C.sizeof_fari_actor_input || outputSize != C.sizeof_fari_actor_output {
		return status(errors.New("invalid native actor invocation or ABI layout"))
	}
	args := make([]string, argc)
	for i, arg := range unsafe.Slice(argv, argc) {
		if arg == nil {
			return status(errors.New("missing native actor argument"))
		}
		args[i] = C.GoString(arg)
	}
	program := func(s *actor.Script) error {
		e := &actorExecution{script: s}
		h := cgo.NewHandle(e)
		defer h.Delete()
		ret := C.call_actor_start(start, C.uintptr_t(h))
		if e.err != nil {
			return e.err
		}
		if ret != 0 {
			return fmt.Errorf("native actor program failed (status %d)", ret)
		}
		return nil
	}
	handle := func(m actor.Incoming) (actor.Reply, error) { return nativeReceive(receive, m) }
	return status(actor.Execute(args, os.Stdout, os.Stderr, C.GoString(digest), C.GoString(memory), int(retain), program, handle))
}
