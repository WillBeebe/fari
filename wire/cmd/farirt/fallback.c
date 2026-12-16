//go:build cgo

#include <stdint.h>

// Go tests have no native entry point. A generated one overrides this weak
// definition. Fail closed when the linked program does not provide a callback.
__attribute__((weak))
int fari_program(uintptr_t handle, uint16_t *input, int inputCount) {
    return -1;
}
