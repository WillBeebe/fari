//go:build cgo

// Command farirt builds the C archive for native Fari backends. A generated
// program exports fari_program and calls FariRunSource, passing
// arguments without argv[0]. All pointers are borrowed for one synchronous
// call. No Go pointer escapes.
package main

/*
#include <stdint.h>
#include <stdlib.h>
int call_fari_program(uintptr_t handle, uint16_t *input, int inputCount);
*/
import "C"

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime/cgo"
	"slices"
	"unicode/utf8"
	"unsafe"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/stage"
)

func main() {}

type execution struct {
	session *stage.Session
	lim     limits.Limits
	wide    bool
	err     error
}

func versionLimits(version C.int) (limits.Limits, error) {
	switch version {
	case 0:
		return limits.V0, nil
	case 1:
		return limits.V1, nil
	default:
		return limits.Limits{}, fmt.Errorf("unsupported native ABI version %d", version)
	}
}

// The caller must keep the handle on this callback's thread and discard it
// when the callback returns. Never let a later failure mask an earlier one.
func runWithLimits(lim limits.Limits, wide bool) stage.Program {
	return func(s *stage.Session) error {
		e := &execution{session: s, lim: lim, wide: wide}
		handle := cgo.NewHandle(e)
		defer handle.Delete()
		// Supply an aligned non-null pointer even to programs without input.
		buf := make([]C.uint16_t, lim.InputSymbols)
		if len(s.Input) > len(buf) {
			return fmt.Errorf("native input exceeds %d symbols", lim.InputSymbols)
		}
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
}

// symbols borrows one foreign input or payload. Slices are never retained.
func symbols(p *C.uint16_t, count, limit C.int) ([]uint16, error) {
	return frameSymbols(p, count, limit, false)
}

func frameSymbols(p *C.uint16_t, count, limit C.int, wide bool) ([]uint16, error) {
	if count == 0 {
		return nil, nil
	}
	if count < 0 || count > limit || p == nil {
		return nil, errors.New("invalid native payload")
	}
	values := unsafe.Slice((*uint16)(unsafe.Pointer(p)), count)
	maxSymbol := uint16(notation.MaxSymbol)
	if wide {
		maxSymbol = notation.MaxSymbol64
	}
	for _, v := range values {
		if v > maxSymbol {
			return nil, fmt.Errorf("expected <00> through <%02d>", maxSymbol)
		}
	}
	return values, nil
}

func cArgs(argc C.int, argv **C.char) ([]string, error) {
	if argc < 0 || (argc > 0 && argv == nil) {
		return nil, errors.New("invalid native invocation")
	}
	args := make([]string, argc)
	for i, arg := range unsafe.Slice(argv, argc) {
		if arg == nil {
			return nil, errors.New("missing native argument")
		}
		args[i] = C.GoString(arg)
	}
	return args, nil
}

func nativeSource(p *C.char, n C.int, digest *C.char, lim limits.Limits) (string, error) {
	if p == nil || n <= 0 || int(n) > lim.SourceBytes || digest == nil {
		return "", errors.New("invalid native source buffer")
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(p)), n)
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", errors.New("expected UTF-8 source without NUL")
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != C.GoString(digest) {
		return "", errors.New("native source digest mismatch")
	}
	return string(raw), nil
}

func fariRun(argc C.int, argv **C.char, digest *C.char, defaults *C.uint16_t, defaultCount C.int, lim limits.Limits, source string, wide bool) C.int {
	status := func(err error) C.int { return C.int(stage.ExitCode(os.Stderr, err)) }
	if digest == nil {
		return status(errors.New("invalid native invocation"))
	}
	args, err := cArgs(argc, argv)
	if err != nil {
		return status(err)
	}
	initial, err := frameSymbols(defaults, defaultCount, C.int(lim.InputSymbols), wide)
	if err != nil {
		return status(err)
	}
	execute := stage.Execute
	if wide {
		execute = stage.Execute64
	} else if lim == limits.V1 {
		execute = stage.ExecuteV1
	}
	program := runWithLimits(lim, wide)
	if source != "" {
		program = stage.WithSource(source, program)
	}
	return status(execute(args, os.Stdout, os.Stderr, C.GoString(digest), initial, program))
}

//export FariRun
func FariRun(argc C.int, argv **C.char, digest *C.char, defaults *C.uint16_t, defaultCount C.int) C.int {
	return fariRun(argc, argv, digest, defaults, defaultCount, limits.V0, "", false)
}

// FariRunV2 runs one native program with ABI version 0 (v0 limits) or 1 (v1 limits).
//
//export FariRunV2
func FariRunV2(argc C.int, argv **C.char, digest *C.char, defaults *C.uint16_t, defaultCount, version C.int) C.int {
	lim, err := versionLimits(version)
	if err != nil {
		return C.int(stage.ExitCode(os.Stderr, err))
	}
	return fariRun(argc, argv, digest, defaults, defaultCount, lim, "", false)
}

// FariRunSource extends FariRunV2 with the source bytes for audio. sourceLen
// excludes any terminator. digest remains a NUL-terminated SHA-256 hex string.
//
//export FariRunSource
func FariRunSource(argc C.int, argv **C.char, digest *C.char, defaults *C.uint16_t, defaultCount, version C.int, source *C.char, sourceLen C.int) C.int {
	// ABI version 2 is the six-bit source profile. The signed wire stays v1.
	wide := version == 2
	if wide {
		version = 1
	}
	lim, err := versionLimits(version)
	if err != nil {
		return C.int(stage.ExitCode(os.Stderr, err))
	}
	text, err := nativeSource(source, sourceLen, digest, lim)
	if err != nil {
		return C.int(stage.ExitCode(os.Stderr, err))
	}
	return fariRun(argc, argv, digest, defaults, defaultCount, lim, text, wide)
}

func executionHandle(handle C.uintptr_t) (e *execution) {
	defer func() {
		if recover() != nil {
			e = nil
		}
	}()
	e, _ = cgo.Handle(handle).Value().(*execution)
	return e
}

func fariSend(handle C.uintptr_t, line C.int, name, from, kind *C.char, payload *C.uint16_t, count C.int, reply, outID *C.char, outTokens *C.uint16_t, outCap C.int, hasCap bool) C.int {
	e := executionHandle(handle)
	if e == nil || e.err != nil {
		return -1
	}
	lim := e.lim
	if !hasCap {
		lim = limits.V0
	} else if lim.FrameSymbols == 0 {
		lim = limits.V0
	}
	if name == nil || from == nil || kind == nil || outID == nil || (!hasCap && outTokens == nil) || (hasCap && (outCap < 0 || (outCap > 0 && outTokens == nil))) {
		e.err = fmt.Errorf("line %d: missing native frame or output buffer", line)
		return -1
	}
	values, err := frameSymbols(payload, count, C.int(lim.FrameSymbols), e.wide && hasCap)
	if err != nil {
		e.err = fmt.Errorf("line %d: %w", line, err)
		return -1
	}
	if e.session == nil {
		e.err = fmt.Errorf("line %d: missing native session", line)
		return -1
	}
	r, err := e.session.Send(int(line), C.GoString(name), C.GoString(from), C.GoString(kind), values, C.GoString(reply))
	if err != nil {
		e.err = err
		return -1
	}
	if len(r.ID) != 64 || len(r.Tokens) > lim.StreamSymbols || (hasCap && (len(r.Tokens) > int(outCap) || (len(r.Tokens) > 0 && outTokens == nil))) {
		e.err = fmt.Errorf("line %d: receipt exceeds native output bounds", line)
		return -1
	}
	id := unsafe.Slice((*byte)(unsafe.Pointer(outID)), 65)
	copy(id, r.ID)
	id[64] = 0
	if len(r.Tokens) > 0 {
		copy(unsafe.Slice((*uint16)(unsafe.Pointer(outTokens)), len(r.Tokens)), r.Tokens)
	}
	return C.int(len(r.Tokens))
}

// FariSend writes a 64-character hex ID with its NUL terminator and up to
// 4096 reassembled tokens. The caller provides both buffers. Returns -1 on
// failure, otherwise the number of valid output symbols (possibly zero).
//
//export FariSend
func FariSend(handle C.uintptr_t, line C.int, name, from, kind *C.char, payload *C.uint16_t, count C.int, reply, outID *C.char, outTokens *C.uint16_t) C.int {
	return fariSend(handle, line, name, from, kind, payload, count, reply, outID, outTokens, 0, false)
}

// FariSendV2 writes a 64-character hex ID with its NUL terminator and up to
// outCap reassembled tokens within the session's version stream bound. Returns -1
// on failure or overflow, otherwise the number of valid output symbols.
//
//export FariSendV2
func FariSendV2(handle C.uintptr_t, line C.int, name, from, kind *C.char, payload *C.uint16_t, count C.int, reply, outID *C.char, outTokens *C.uint16_t, outCap C.int) C.int {
	return fariSend(handle, line, name, from, kind, payload, count, reply, outID, outTokens, outCap, true)
}

//export FariFailed
func FariFailed(handle C.uintptr_t, line C.int, expect *C.char) {
	e := executionHandle(handle)
	if e != nil && e.err == nil {
		e.err = stage.Failed(int(line), C.GoString(expect))
	}
}

// FariServe takes a snapshot of completed speech before the caller frees
// its receipt. It accepts up to the active version's stream limit.
//
//export FariServe
func FariServe(handle C.uintptr_t, line C.int, path *C.char, input *C.uint16_t, count C.int) C.int {
	e := executionHandle(handle)
	if e == nil || e.err != nil {
		return -1
	}
	if path == nil {
		e.err = fmt.Errorf("line %d: missing native route", line)
		return -1
	}
	lim := e.lim
	if lim.StreamSymbols == 0 {
		lim = limits.V0
	}
	values, err := frameSymbols(input, count, C.int(lim.StreamSymbols), e.wide)
	if err != nil {
		e.err = fmt.Errorf("line %d: %w", line, err)
		return -1
	}
	if e.session == nil {
		e.err = fmt.Errorf("line %d: missing native session", line)
		return -1
	}
	if err := e.session.Serve(int(line), C.GoString(path), slices.Clone(values)); err != nil {
		e.err = err
		return -1
	}
	return 0
}

func checkSendV2Output(rLen int, hasTokens bool, outCap int, streamLimit int) error {
	if rLen > streamLimit || rLen > outCap || (rLen > 0 && !hasTokens) {
		return errors.New("receipt exceeds native output bounds")
	}
	return nil
}

func fariRunV2Raw(version int, defaults []uint16, argv ...string) C.int {
	var defPtr *C.uint16_t
	var defBuf []C.uint16_t
	if len(defaults) > 0 {
		defBuf = make([]C.uint16_t, len(defaults))
		for i, v := range defaults {
			defBuf[i] = C.uint16_t(v)
		}
		defPtr = &defBuf[0]
	}
	var cArgs []*C.char
	var argvPtr **C.char
	if len(argv) > 0 {
		cArgs = make([]*C.char, len(argv))
		for i, s := range argv {
			cArgs[i] = C.CString(s)
		}
		defer func() {
			for _, p := range cArgs {
				C.free(unsafe.Pointer(p))
			}
		}()
		argvPtr = &cArgs[0]
	}
	digest := C.CString("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	defer C.free(unsafe.Pointer(digest))
	return FariRunV2(C.int(len(argv)), argvPtr, digest, defPtr, C.int(len(defaults)), C.int(version))
}

func fariServeCheck(wide bool, tokens []uint16) error {
	e := &execution{lim: limits.V1, wide: wide}
	handle := cgo.NewHandle(e)
	defer handle.Delete()
	path := C.CString("/wide")
	defer C.free(unsafe.Pointer(path))
	var ptr *C.uint16_t
	var buf []C.uint16_t
	if len(tokens) > 0 {
		buf = make([]C.uint16_t, len(tokens))
		for i, v := range tokens {
			buf[i] = C.uint16_t(v)
		}
		ptr = &buf[0]
	}
	if rc := FariServe(C.uintptr_t(handle), 7, path, ptr, C.int(len(tokens))); rc != 0 && e.err != nil {
		return e.err
	}
	return nil
}
