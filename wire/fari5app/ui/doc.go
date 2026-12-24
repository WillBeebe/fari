// Package ui implements the Fari 5 (P5) Full-Stack Reactive UI, Extended
// Stylesheet, Deterministic SVG/Canvas Graph Layout, Bounded Host-Supplied
// Stream Channel, Static SSR, Opt-In Interactive JS Runtime, and SwiftUI
// Shared View Subset compiler.
//
// Security and Architectural Invariants:
//   - Static SSR (UISpec.Interactive == false) is strictly script-free with
//     CSP `script-src 'none'`, zero <script> tags, and zero inline handlers.
//   - Interactive output requires BOTH UISpec.Interactive == true AND explicit
//     CompileOptions.AllowInteractive == true opt-in.
//   - Emitted JS uses zero eval, zero Function, zero innerHTML/outerHTML, and
//     zero arbitrary network escape hatches; streams are strictly host-supplied
//     event channels with hard bounded queues.
//   - Scoped extended CSS supports printable UTF-8, modern layout/scroll/writing
//     properties, and 1-level flattened `&` nesting while strictly rejecting
//     external/data/javascript URLs, @import, and expression().
//   - SwiftUI emission is strictly gated by caps.TargetSwiftUI to the shared
//     component/form/table/dialog view subset.
//
// Package boundaries: wire/fari5app/ui imports only Go stdlib, wire/fari5app/ir,
// and wire/fari5app/caps (zero Nexum or live host runtime imports).
package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/uiw5"
)

const (
	// ABI identifies the Fari 5 P5 UI compilation contract.
	ABI = "fari.ui/1"

	// StaticSSRCSP is the strict script-free Content-Security-Policy for static SSR.
	StaticSSRCSP = "default-src 'none'; script-src 'none'; style-src 'self'; img-src 'self'; connect-src 'none'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

	// InteractiveCSP is the opt-in interactive Content-Security-Policy (no inline scripts, no eval).
	InteractiveCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

	// Hard compiler & runtime safety bounds.
	MaxCSSSourceBytes   = 1 << 20
	MaxCSSOutputBytes   = 4 << 20
	MaxCSSRules         = 4096
	MaxCSSDeclarations  = 32768
	MaxNestExpansion    = 64
	MaxHTMLOutputBytes  = 4 << 20
	MaxDOMDepth         = 48
	MaxGraphNodes       = 512
	MaxGraphEdges       = 2048
	MaxCanvasOpsDefault = 4096
	MaxEvalSteps        = 65536
)

func isValidScopeIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	ok, err := uiw5.TryIsValidScopeIdent(s)
	return err == nil && ok
}

func isValidDOMIdent(s string) bool {
	if len(s) == 0 || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	ok, err := uiw5.TryIsValidDomIdent(s)
	return err == nil && ok
}

func isValidClassIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	ok, err := uiw5.TryIsValidClassIdent(s)
	return err == nil && ok
}

// sha256Hex returns the lowercase hexadecimal SHA-256 digest of b.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isUnsafeJSKey reports whether k could pollute Object prototypes in JS runtimes.
func isUnsafeJSKey(k string) bool {
	if len(k) == 0 || len(k) > 32 || !utf8.ValidString(k) {
		return false
	}
	ok, err := uiw5.TryIsUnsafeJsKey(k)
	return err == nil && ok
}

// isSafeLocalPath reports whether p is a single-slash local path without traversal or scheme.
func isSafeLocalPath(p string) bool {
	if len(p) == 0 || len(p) > 256 {
		return false
	}
	lower := strings.ToLower(p)
	if len(lower) > 768 {
		return false
	}
	ok, err := uiw5.TryIsSafeLocalPath([]byte(p), []byte(lower))
	return err == nil && ok
}
