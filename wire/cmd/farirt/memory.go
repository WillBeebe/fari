//go:build cgo

package main

/*
#include <stdint.h>
*/
import "C"

import "runtime/cgo"

func memory(handle C.uintptr_t, line C.int, obs *C.uint16_t, n C.int, decision *C.uint16_t, m C.int, confidence C.double, recall bool) C.int {
	e := cgo.Handle(handle).Value().(*execution)
	if e.err != nil {
		return -1
	}
	a, err := symbols(obs, n, 15)
	if err != nil {
		e.err = err
		return -1
	}
	b, err := symbols(decision, m, 15)
	if err != nil {
		e.err = err
		return -1
	}
	if recall {
		var yes bool
		yes, e.err = e.session.Recalls(int(line), a, b, float64(confidence))
		if e.err != nil {
			return -1
		}
		if yes {
			return 1
		}
		return 0
	}
	e.err = e.session.Remember(int(line), a, b, float64(confidence))
	if e.err != nil {
		return -1
	}
	return 0
}

//export FariRemember
func FariRemember(h C.uintptr_t, l C.int, a *C.uint16_t, n C.int, b *C.uint16_t, m C.int, c C.double) C.int {
	return memory(h, l, a, n, b, m, c, false)
}

//export FariRecalls
func FariRecalls(h C.uintptr_t, l C.int, a *C.uint16_t, n C.int, b *C.uint16_t, m C.int, c C.double) C.int {
	return memory(h, l, a, n, b, m, c, true)
}
