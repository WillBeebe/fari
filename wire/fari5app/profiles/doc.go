// Package profiles implements the P4 Complete Application Profile Generators
// for the Fari 5 Application Compiler (fari.application/1).
//
// From a single verified *ir.Program, this package emits standalone,
// deterministic Go code (plus ES module / TypeScript client bindings) for all
// six P4 application profiles:
//
//   - service:  typed routes, boundary validators, structured errors, idempotency
//   - workflow: durable multi-step execution, bounded retries, checkpoints, reverse compensation
//   - store:    bounded entities, indexes, unique/CAS conflict plans, compatible checkpoint rollback,
//               and versioned schema migrations requiring explicit host approval
//   - protocol: multi-party typed session state machine with role, deadline, and terminal enforcement
//   - cli:      typed subcommand/arg/flag parser and route dispatcher
//   - client:   typed Go SDK and JS ESM / TypeScript client bindings with bounded idempotent retries
//
// Architectural invariants:
//   - Zero Nexum dependency: neither this package nor any emitted artifact imports
//     github.com/WillBeebe/nexum/v3 or any external runtime.
//   - Strict host boundary: native hosts retain network listeners, database drivers,
//     credentials/auth verification, durable atomic commits, filesystem/process access,
//     and explicit approval of every schema migration.
//   - Single state-visibility point: durable state, idempotency records, and checkpoints
//     commit atomically via HostCommitBackend.CommitAtomic so pre-commit and post-commit
//     (lost-response) interruptions both recover to one consistent state.
package profiles
