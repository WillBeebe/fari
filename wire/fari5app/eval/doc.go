// Package eval implements the independent Reference Evaluator and Deterministic
// Replay Engine for the Fari 5 Application Profile (fari.application/1).
//
// Architectural invariants:
//   - Operates directly on verified *ir.Program nodes with zero shared code from
//     any codegen emitter (Go, JS/TS, Python, Erlang/OTP, UI) or host runtime.
//   - Imports only the Go standard library and github.com/WillBeebe/fari/wire/fari5app/ir.
//   - Always verifies *ir.Program via ir.Verify before executing and validates all
//     boundary inputs recursively against declared types and bounds before
//     evaluating any expression (e.g., rejecting over-limit sequences and malformed
//     suffixes before running a single fold step).
//   - Enforces exact deterministic step, work, call-depth, allocation-byte,
//     output-byte, effect-call, and pending-ticket budgets.
//   - Supports P1 bounded computation & portable data, P2 resumable state machines
//     with checkpoints, continuations, version pins, all 5 failure windows, and
//     offline zero-executor replay, and P3 bounded multi-actor execution,
//     supervision, select, race, join, quorum, deadlines, retries, cancellation,
//     and LIFO compensation.
package eval
