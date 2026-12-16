//go:build cgo

#include <stdint.h>

// Keep the trampoline separate from the weak fallback so an optimizer
// cannot inline the fallback into a generated program.
extern int fari_program(uintptr_t, uint16_t *, int);

int call_fari_program(uintptr_t handle, uint16_t *input, int inputCount) {
    return fari_program(handle, input, inputCount);
}
