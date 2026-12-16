//go:build cgo

package main

/*
#include <stdint.h>
*/
import "C"

import (
	"errors"
	"runtime/cgo"
	"unsafe"
)

//export FariGorilla
func FariGorilla(h C.uintptr_t, name *C.char, retain, page C.int) C.int {
	e := cgo.Handle(h).Value().(*execution)
	if e.err != nil {
		return -1
	}
	if name == nil {
		e.err = errors.New("missing memory name")
		return -1
	}
	e.err = e.session.Gorilla(C.GoString(name), int(retain), int(page))
	if e.err != nil {
		return -1
	}
	return 0
}

//export FariRecent
func FariRecent(h C.uintptr_t, count, step C.int, dst *C.uint16_t) C.int {
	e := cgo.Handle(h).Value().(*execution)
	if e.err != nil {
		return -1
	}
	if dst == nil {
		e.err = errors.New("missing memory buffer")
		return -1
	}
	lesson, ok, err := e.session.Recent(int(count), int(step))
	if err != nil {
		e.err = err
		return -1
	}
	if !ok {
		return 0
	}
	out := unsafe.Slice((*uint16)(unsafe.Pointer(dst)), 32)
	for k, word := range [][]uint16{lesson.Observation.Tokens, lesson.Decision.Tokens} {
		offset := 16 * k
		out[offset] = uint16(len(word))
		copy(out[offset+1:offset+16], word)
	}
	return 1
}
