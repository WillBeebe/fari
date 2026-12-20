// Package compiler checks Fari source and emits Go and supported Rust programs.
// It never evaluates source as host code, shells out, or opens a handset.
//
// # Pipeline & Entry Points
//
// Callers choose the narrowest entry point so unused backends and formatting
// are skipped:
//
//   - [Check]: parse and run full semantic checks (including actor programs and
//     Fari 2 decisions/routes/rulings) without hashing or code generation.
//   - [CompileGo] / [Compile]: emit gofmt-canonical Go only.
//   - [CompileRust]: emit Rust only.
//   - [Generate] / [GenerateWithOptions]: select Go, Rust, and alignment via
//     [EmitOptions].
//   - [CompileGoLibrary]: emit an importable, stdlib-only Go package for
//     stateless programs, including the compiler's own Fari 4 policies.
//
// All Go emitters produce gofmt-canonical output directly without calling
// go/format.Source at compile time (verified by gofmt_parity_test.go).
//
// # File Layout
//
// Core frontend & shared utilities:
//   - compiler.go: exported APIs, line/comment scanner, Fari 1 block/branch/frame checker.
//   - loop.go: repeat and recent-memory loop checking.
//   - emit_util.go: shared zero-alloc scanners, identifier checks, hex IDs, indent/number writers.
//   - emit.go: Fari 1 executable Go/Rust emitter and O(N) scope-stack lastUses analysis.
//   - library.go: Fari 1 stdlib-only Go library emitter.
//
// Actors (Fari 1 & Fari 2):
//   - actors.go, thread_pool.go: actor, pool, supervision, control, and voting validation.
//   - actor_emit.go, actors.rs, runtime.rs: Go/Rust actor emitters and embedded Rust runtimes.
//
// Fari 2 frontend (AST, lexing, parsing, refrain analysis):
//   - fari2.go: AST/IR types, reserved word index, path merge, ref visitors.
//   - fari2_kinds.go: adapt wire/internal/kindpolicy to the parser and diagnostics.
//   - internal/syntaxpolicy: Fari 2/3 reserved words, refrain purity and control flow.
//   - fari2_lex.go: line tokenizer, numeric/unit literals, top-level clause scanners.
//   - fari2_expr.go: exprParser for expressions, conditions, predicates, and match cells.
//   - fari2_decl.go: inputs, sets, decisions, recourse/encore blocks, and lexical scope guards.
//   - fari2_stmt.go: frames, bindings, rulings, expect, serve, match, and statement dispatch.
//   - fari2_refrain.go: refrain parsing, purity, termination, self-call work bounds, kind checking.
//
// Fari 2 Go backend (and shared internal/ac package):
//   - fari2_go.go: tier1Go state, goRep/goVal, hoisted-slice & set-memo pools, low-level emitters.
//   - fari2_go_fold.go: compile-time constant folding, purity analysis, runtime ref evaluators.
//   - fari2_go_expr.go: typed expression/value lowering, boxing/decoding, prefer, best of, calls.
//   - fari2_go_cond.go: comparisons, between, set/phrase tests, and boolean condition lowering.
//   - fari2_go_match.go: match cell folding, guard planning, match binding/statement emission.
//   - fari2_go_stmt.go: stmtCtx, control flow, goto recourse lowering, encore, rulings, expect.
//   - fari2_go_refrain.go: refCollector monomorphization, return-rep inference, refrain emission.
//   - fari2_go_helpers.go: emitted set vars, hoisted vars, and runtime helper functions.
//   - fari2_go_ac.go: Go table emitter wrapping wire/compiler/internal/ac.
//   - fari2_go_exec.go: checkFari2, EmitOptions dispatch, Rust stub, and executable CLI emission.
//   - fari2_go_lib.go: route validation, multi-decision wrappers, and stdlib library emission.
//   - internal/ac: target-agnostic deterministic Aho-Corasick boolean substring DFA builder.
//
// # Seams for Future Refactors
//
//  1. Shared Fari 2 IR & real Rust backend: fari2_go_fold.go (constant folding
//     and purity), refCollector in fari2_go_refrain.go, and prepareMatch in
//     fari2_go_match.go hold the target-agnostic optimization logic. Extracting
//     a typed IR struct between those passes and Go syntax emission lets a real
//     Fari 2 Rust backend reuse them (alongside internal/ac) instead of
//     fari2RustStub.
//  2. Actor frontend split: actors.go (~2,000 lines) is ready to split into
//     AST/state, handler/reaction parsing, pools/controls, and voting once
//     in-flight actor/hedge features settle.
//  3. Large emitters: emitGoLibraryUnit (fari2_go_lib.go), writeHelpers
//     (fari2_go_helpers.go), and emitFari2ExecBody (fari2_go_exec.go) can each
//     be decomposed into input/body/result helpers independently now that they
//     live in isolated files.
//  4. Shared formatting utilities: if a second backend package moves under
//     internal/, emit_util.go can move to internal/emitbuf without touching
//     the public compiler API.
package compiler
