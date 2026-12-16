//go:build cgo

#include "_cgo_export.h"

// Function pointers belong to the invoking program. No process-global
// dispatch table and no additional symbols required from legacy programs.
int call_actor_start(fari_actor_start start, uintptr_t handle) {
    return start(handle);
}

int call_actor_receive(fari_actor_receive receive, const fari_actor_input *in, fari_actor_output *out) {
    return receive(in, out);
}
