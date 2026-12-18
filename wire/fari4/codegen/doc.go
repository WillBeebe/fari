// Package codegen implements Package H2 of the Fari 4 compiler:
//   - pure stdlib-only Go library lowering with checked boundary validators and
//     1-based choice tags (so Go's zero value is never a valid variant),
//   - standalone executable Go emission for pure and stream Fari 4 programs,
//   - Nectere model-guide legacy translation and 3,700-case parity verification,
//   - windowed attention-projection evaluation, and
//   - the legacy Fari 3 three-state recognizer adapter.
package codegen
