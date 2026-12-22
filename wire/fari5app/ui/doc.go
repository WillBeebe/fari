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
	"regexp"
	"strings"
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

var (
	scopeIdentRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	domIdentRe   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_:-]{0,127}$`)
	classIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`)
)

// sha256Hex returns the lowercase hexadecimal SHA-256 digest of b.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isUnsafeJSKey reports whether k could pollute Object prototypes in JS runtimes.
func isUnsafeJSKey(k string) bool {
	return k == "__proto__" || k == "constructor" || k == "prototype"
}

// isSafeLocalPath reports whether p is a single-slash local path without traversal or scheme.
func isSafeLocalPath(p string) bool {
	if len(p) == 0 || len(p) > 256 || p[0] != '/' {
		return false
	}
	if strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\t \"'<>\\") {
		return false
	}
	lower := strings.ToLower(p)
	if strings.Contains(lower, "javascript:") || strings.Contains(lower, "data:") || strings.Contains(lower, "http:") || strings.Contains(lower, "https:") {
		return false
	}
	pathPart := p
	if idx := strings.IndexByte(pathPart, '?'); idx >= 0 {
		pathPart = pathPart[:idx]
	}
	for _, seg := range strings.Split(pathPart[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
