//go:build cgo

// Command farirt builds the C archive for native Fari backends. A generated
// program exports fari_program and calls FariRun, passing arguments without argv[0].
// All pointers are borrowed for one synchronous call. No Go pointer escapes.
package main

/*
#include <stdint.h>
int call_fari_program(uintptr_t handle, uint16_t *input, int inputCount);
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"runtime/cgo"
	"slices"
	"unsafe"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/stage"
)

func main() {}

type execution struct {
	session *stage.Session
	err     error
}

// The caller must keep the handle on this callback's thread and discard it
// when the callback returns. Never let a later failure mask an earlier one.
func run(s *stage.Session) error {
	e := &execution{session: s}
	handle := cgo.NewHandle(e)
	defer handle.Delete()
	// Supply an aligned non-null pointer even to programs without input.
	buf := make([]C.uint16_t, limits.V0.InputSymbols)
	for i, v := range s.Input {
		buf[i] = C.uint16_t(v)
	}
	status := C.call_fari_program(C.uintptr_t(handle), &buf[0], C.int(len(s.Input)))
	if e.err != nil {
		return e.err
	}
	if status != 0 {
		return fmt.Errorf("native program failed (status %d)", status)
	}
	return nil
}

// symbols borrows one foreign input or payload. Slices are never retained.
func symbols(p *C.uint16_t, count, limit C.int) ([]uint16, error) {
	if count == 0 {
		return nil, nil
	}
	if count < 0 || count > limit || p == nil {
		return nil, errors.New("invalid native payload")
	}
	values := unsafe.Slice((*uint16)(unsafe.Pointer(p)), count)
	for _, v := range values {
		if v > 15 {
			return nil, errors.New("expected <00> through <15>")
		}
	}
	return values, nil
}

//export FariRun
func FariRun(argc C.int, argv **C.char, digest *C.char, defaults *C.uint16_t, defaultCount C.int) C.int {
	status := func(err error) C.int { return C.int(stage.ExitCode(os.Stderr, err)) }
	if argc < 0 || (argc > 0 && argv == nil) || digest == nil {
		return status(errors.New("invalid native invocation"))
	}
	args := make([]string, argc)
	for i, arg := range unsafe.Slice(argv, argc) {
		if arg == nil {
			return status(errors.New("missing native argument"))
		}
		args[i] = C.GoString(arg)
	}
	initial, err := symbols(defaults, defaultCount, C.int(limits.V0.InputSymbols))
	if err != nil {
		return status(err)
	}
	return status(stage.Execute(args, os.Stdout, os.Stderr, C.GoString(digest), initial, run))
}

// FariSend writes a 64-character hex ID with its NUL terminator and up to
// 4096 reassembled tokens. The caller provides both buffers. Returns -1 on
// failure, otherwise the number of valid output symbols (possibly zero).
//
//export FariSend
func FariSend(handle C.uintptr_t, line C.int, name, from, kind *C.char, payload *C.uint16_t, count C.int, reply, outID *C.char, outTokens *C.uint16_t) C.int {
	e := cgo.Handle(handle).Value().(*execution)
	if e.err != nil {
		return -1
	}
	if name == nil || from == nil || kind == nil || outID == nil || outTokens == nil {
		e.err = fmt.Errorf("line %d: missing native frame or output buffer", line)
		return -1
	}
	values, err := symbols(payload, count, C.int(limits.V0.FrameSymbols))
	if err != nil {
		e.err = fmt.Errorf("line %d: %w", line, err)
		return -1
	}
	r, err := e.session.Send(int(line), C.GoString(name), C.GoString(from), C.GoString(kind), values, C.GoString(reply))
	if err != nil {
		e.err = err
		return -1
	}
	if len(r.ID) != 64 || len(r.Tokens) > limits.V0.StreamSymbols {
		e.err = fmt.Errorf("line %d: receipt exceeds native output bounds", line)
		return -1
	}
	id := unsafe.Slice((*byte)(unsafe.Pointer(outID)), 65)
	copy(id, r.ID)
	id[64] = 0
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(outTokens)), len(r.Tokens)), r.Tokens)
	return C.int(len(r.Tokens))
}

//export FariFailed
func FariFailed(handle C.uintptr_t, line C.int, expect *C.char) {
	e := cgo.Handle(handle).Value().(*execution)
	if e.err == nil {
		e.err = stage.Failed(int(line), C.GoString(expect))
	}
}

// FariServe takes a snapshot of completed speech before the caller frees
// its receipt. It accepts up to the full stream limit, including end frames.
//
//export FariServe
func FariServe(handle C.uintptr_t, line C.int, path *C.char, input *C.uint16_t, count C.int) C.int {
	e := cgo.Handle(handle).Value().(*execution)
	if e.err != nil {
		return -1
	}
	if path == nil {
		e.err = fmt.Errorf("line %d: missing native route", line)
		return -1
	}
	values, err := symbols(input, count, C.int(limits.V0.StreamSymbols))
	if err != nil {
		e.err = fmt.Errorf("line %d: %w", line, err)
		return -1
	}
	if err := e.session.Serve(int(line), C.GoString(path), slices.Clone(values)); err != nil {
		e.err = err
		return -1
	}
	return 0
}
