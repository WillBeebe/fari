package ui

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/cssw5"
)

// StylesheetOptions controls scoped extended stylesheet compilation.
type StylesheetOptions struct {
	Scope                string
	ReducedMotionSupport bool
}

// CompiledStylesheet holds deterministic, validated CSS output and metadata.
type CompiledStylesheet struct {
	Name         string   `json:"name"`
	Scope        string   `json:"scope,omitempty"`
	CSS          []byte   `json:"-"`
	SHA256       string   `json:"sha256"`
	Rules        int      `json:"rules"`
	Declarations int      `json:"declarations"`
	Layers       []string `json:"layers,omitempty"`
	Themes       []string `json:"themes,omitempty"`
}

func isCSSIdent(s string) bool {
	if len(s) == 0 || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryIsCssIdent(s)
	return err == nil && ok
}

func isFariIdent(s string) bool {
	if len(s) == 0 || !utf8.ValidString(s) {
		return false
	}
	if len(s) <= 128 {
		ok, err := cssw5.TryIsFariIdent(s)
		return err == nil && ok
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	prevUS := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			if prevUS {
				return false
			}
			prevUS = true
		} else if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			prevUS = false
		} else {
			return false
		}
	}
	return !prevUS
}

func isCSSCustomProp(s string) bool {
	if len(s) < 3 || len(s) > 130 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryIsCssCustomProp(s)
	return err == nil && ok
}

func classifyScopeSelPrefix(item string) string {
	sample := item
	if len(sample) > 4096 || !utf8.ValidString(sample) {
		// Prefix classification inspects at most the first 6 bytes (":root" + 1 boundary byte).
		var b strings.Builder
		for i, r := range item {
			if i >= 6 {
				break
			}
			if r == utf8.RuneError {
				b.WriteByte('!')
				break
			}
			b.WriteRune(r)
		}
		sample = b.String()
	}
	kind, err := cssw5.TryClassifyScopeSelPrefix(sample)
	if err != nil {
		return "PrefixOther"
	}
	return kind.Tag
}

// CompileStyleSheet compiles one ir.StyleSheetSpec into scoped, safe, deterministic CSS.
//
// Nesting semantics for ir.StyleRuleSpec:
//   - A rule whose Selector contains '&' attaches 1-level deep to the immediately
//     preceding non-'&' base rule selector (flattened into standard CSS).
//   - Nested '&' without a preceding base rule, or multi-level nesting (e.g., '&&'
//     or more than one '&' per selector item), is rejected fail-closed.
func CompileStyleSheet(spec ir.StyleSheetSpec) (*CompiledStylesheet, error) {
	scope := strings.TrimSpace(spec.Scope)
	if scope != "" && !isValidScopeIdent(scope) {
		return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "invalid stylesheet scope %q", spec.Scope)
	}
	var out bytes.Buffer
	res := &CompiledStylesheet{Name: spec.Name, Scope: scope}

	// Emit scoped design tokens first in deterministic sorted order.
	if len(spec.Tokens) > 0 {
		keys := make([]string, 0, len(spec.Tokens))
		for k := range spec.Tokens {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rootSel := ":root"
		if scope != "" {
			rootSel = fmt.Sprintf(`[data-fari-scope="%s"]`, scope)
		}
		fmt.Fprintf(&out, "%s {\n", rootSel)
		res.Rules++
		for _, k := range keys {
			propName, ok := normalizeTokenName(k)
			if !ok {
				return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "invalid CSS token name %q", k)
			}
			val := spec.Tokens[k]
			if !validCSSValue(val) {
				return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "invalid or unsafe CSS token value for %q", k)
			}
			res.Declarations++
			if res.Declarations > MaxCSSDeclarations {
				return nil, ir.NewDiag(ir.ErrLimit, spec.Span, "too many CSS declarations")
			}
			fmt.Fprintf(&out, "  %s: %s;\n", propName, val)
		}
		out.WriteString("}\n")
	}

	var lastBaseSelector string
	hasExplicitReducedMotion := false

	for _, rule := range spec.Rules {
		sel := strings.TrimSpace(rule.Selector)
		if sel == "" {
			return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "CSS rule requires a non-empty selector")
		}
		if len(rule.Properties) == 0 {
			return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "CSS rule %q requires at least one declaration", sel)
		}
		if rule.MediaQuery != "" {
			if !validCSSMedia(rule.MediaQuery) {
				return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "invalid or unsupported media query %q", rule.MediaQuery)
			}
			if strings.Contains(rule.MediaQuery, "prefers-reduced-motion: reduce") {
				hasExplicitReducedMotion = true
			}
		}

		var flatSel string
		if strings.Contains(sel, "&") {
			if lastBaseSelector == "" {
				return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "nested '&' selector %q has no enclosing base rule", sel)
			}
			var err error
			flatSel, err = flattenNestedSelector(lastBaseSelector, sel, rule.Span)
			if err != nil {
				return nil, err
			}
		} else {
			if !validCSSSelector(sel) {
				return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "invalid CSS selector %q", sel)
			}
			lastBaseSelector = sel
			flatSel = sel
		}

		scopedSel := scopeCSSSelector(flatSel, scope)
		res.Rules++
		if res.Rules > MaxCSSRules {
			return nil, ir.NewDiag(ir.ErrLimit, rule.Span, "CSS rule limit exceeded")
		}

		propKeys := make([]string, 0, len(rule.Properties))
		for k := range rule.Properties {
			propKeys = append(propKeys, k)
		}
		sort.Strings(propKeys)

		indent := ""
		if rule.MediaQuery != "" {
			fmt.Fprintf(&out, "@media %s {\n", rule.MediaQuery)
			indent = "  "
		}
		fmt.Fprintf(&out, "%s%s {\n", indent, scopedSel)
		for _, rawProp := range propKeys {
			propName, ok := normalizeCSSProperty(rawProp)
			if !ok {
				return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "unsupported CSS property %q", rawProp)
			}
			rawVal := rule.Properties[rawProp]
			important := false
			if strings.HasSuffix(rawVal, " !important") {
				important = true
				rawVal = strings.TrimSpace(strings.TrimSuffix(rawVal, " !important"))
			}
			if !validCSSValue(rawVal) {
				return nil, ir.NewDiag(ir.ErrSyntax, rule.Span, "invalid or unsafe CSS value for property %q", rawProp)
			}
			res.Declarations++
			if res.Declarations > MaxCSSDeclarations {
				return nil, ir.NewDiag(ir.ErrLimit, rule.Span, "too many CSS declarations")
			}
			if important {
				fmt.Fprintf(&out, "%s  %s: %s !important;\n", indent, propName, rawVal)
			} else {
				fmt.Fprintf(&out, "%s  %s: %s;\n", indent, propName, rawVal)
			}
		}
		fmt.Fprintf(&out, "%s}\n", indent)
		if rule.MediaQuery != "" {
			out.WriteString("}\n")
		}
		if out.Len() > MaxCSSOutputBytes {
			return nil, ir.NewDiag(ir.ErrLimit, rule.Span, "CSS output exceeds size limit")
		}
	}

	if spec.ReducedMotionSupport && !hasExplicitReducedMotion {
		target := "*"
		if scope != "" {
			target = fmt.Sprintf(`[data-fari-scope="%s"], [data-fari-scope="%s"] *`, scope, scope)
		}
		out.WriteString("@media (prefers-reduced-motion: reduce) {\n")
		fmt.Fprintf(&out, "  %s {\n", target)
		out.WriteString("    animation-duration: 0.01ms !important;\n")
		out.WriteString("    animation-iteration-count: 1 !important;\n")
		out.WriteString("    transition-duration: 0.01ms !important;\n")
		out.WriteString("    scroll-behavior: auto !important;\n")
		out.WriteString("  }\n")
		out.WriteString("}\n")
		res.Rules++
		res.Declarations += 4
	}

	if scope != "" {
		fmt.Fprintf(&out, `[data-fari-scope="%s"][data-reduced-motion="true"], [data-fari-scope="%s"][data-reduced-motion="true"] * {`+"\n", scope, scope)
		out.WriteString("  animation-duration: 0.01ms !important;\n")
		out.WriteString("  transition-duration: 0.01ms !important;\n")
		out.WriteString("  scroll-behavior: auto !important;\n")
		out.WriteString("}\n")
		res.Rules++
		res.Declarations += 3
	}

	res.CSS = out.Bytes()
	res.SHA256 = sha256Hex(res.CSS)
	return res, nil
}

// CompileStyleSheets compiles and concatenates multiple ir.StyleSheetSpec blocks deterministically.
func CompileStyleSheets(specs []ir.StyleSheetSpec) (*CompiledStylesheet, error) {
	var out bytes.Buffer
	combined := &CompiledStylesheet{Name: "bundle"}
	for _, sp := range specs {
		c, err := CompileStyleSheet(sp)
		if err != nil {
			return nil, err
		}
		combined.Rules += c.Rules
		combined.Declarations += c.Declarations
		if combined.Rules > MaxCSSRules || combined.Declarations > MaxCSSDeclarations {
			return nil, ir.NewDiag(ir.ErrLimit, sp.Span, "combined CSS bundle exceeds limits")
		}
		out.Write(c.CSS)
		if out.Len() > MaxCSSOutputBytes {
			return nil, ir.NewDiag(ir.ErrLimit, sp.Span, "combined CSS bundle exceeds byte limit")
		}
	}
	combined.CSS = out.Bytes()
	combined.SHA256 = sha256Hex(combined.CSS)
	return combined, nil
}

// flattenNestedSelector expands 1-level '&' nesting into a flat valid CSS selector list.
func flattenNestedSelector(parentSel, childSel string, span ir.Span) (string, error) {
	if strings.Contains(childSel, "&&") {
		return "", ir.NewDiag(ir.ErrSyntax, span, "multi-level '&&' nesting is forbidden: %q", childSel)
	}
	parents := splitCSSSelectorList(parentSel)
	children := splitCSSSelectorList(childSel)
	if len(parents) == 0 || len(children) == 0 {
		return "", ir.NewDiag(ir.ErrSyntax, span, "invalid nested selector %q", childSel)
	}
	if len(parents)*len(children) > MaxNestExpansion {
		return "", ir.NewDiag(ir.ErrLimit, span, "nested selector expansion exceeds %d selectors", MaxNestExpansion)
	}
	var expanded []string
	for _, ch := range children {
		ch = strings.TrimSpace(ch)
		if strings.Count(ch, "&") != 1 {
			return "", ir.NewDiag(ir.ErrSyntax, span, "1-level nested selector %q must contain exactly one '&'", ch)
		}
		for _, p := range parents {
			p = strings.TrimSpace(p)
			combined := strings.Replace(ch, "&", p, 1)
			combined = collapseSpaces(combined)
			if !validCSSSelector(combined) {
				return "", ir.NewDiag(ir.ErrSyntax, span, "flattened nested selector %q is invalid CSS", combined)
			}
			expanded = append(expanded, combined)
		}
	}
	return strings.Join(expanded, ", "), nil
}

func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			inSpace = false
			b.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteByte(c)
	}
	return strings.TrimSpace(b.String())
}

func scopeCSSSelector(sel, scope string) string {
	if scope == "" {
		return sel
	}
	prefix := fmt.Sprintf(`[data-fari-scope="%s"]`, scope)
	items := splitCSSSelectorList(sel)
	out := make([]string, len(items))
	for i, item := range items {
		item = strings.TrimSpace(item)
		switch classifyScopeSelPrefix(item) {
		case "PrefixRoot":
			out[i] = prefix + item[5:]
		case "PrefixHTML", "PrefixBody":
			out[i] = prefix + item[4:]
		default:
			out[i] = prefix + " " + item
		}
	}
	return strings.Join(out, ", ")
}

func normalizeTokenName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if len(name) == 0 || len(name) > 130 || !utf8.ValidString(name) {
		return "", false
	}
	res, err := cssw5.TryNormalizeTokenName(name)
	if err != nil || !res.Ok {
		return "", false
	}
	return res.Value, true
}

func normalizeCSSProperty(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if len(name) == 0 || len(name) > 130 || !utf8.ValidString(name) {
		return "", false
	}
	res, err := cssw5.TryNormalizeCssProperty(name)
	if err != nil || !res.Ok {
		return "", false
	}
	return res.Value, true
}

func validCSSLocalAssetPath(p string) bool {
	if len(p) == 0 || len(p) > 256 || !utf8.ValidString(p) {
		return false
	}
	ok, err := cssw5.TryValidCssLocalAssetPath(p)
	return err == nil && ok
}

// validCSSValue enforces strict CSS value safety:
//   - Printable UTF-8 inside quoted strings (rejects control chars, bidi overrides, surrogates, backslashes).
//   - Blocks data:, http:, https:, javascript:, vbscript:, file:, blob:, //, @import, expression(), image-set() external URLs, comments, semicolons, braces.
//   - Allows quoted local-only url('/...') asset paths matching validCSSLocalAssetPath.
func validCSSValue(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	lowerFull := strings.ToLower(s)
	if len(s) <= 4096 && len(lowerFull) <= 4096 {
		chk, err := cssw5.TryValidCssValue(s, lowerFull)
		if err != nil || !chk.Ok {
			return false
		}
		if chk.HasNonAscii {
			for _, r := range s {
				if r >= 0x80 && !isSafePrintableUTF8(r) {
					return false
				}
			}
		}
		return true
	}
	return validCSSValueLongFallback(s, lowerFull)
}

func validCSSValueLongFallback(s, lowerFull string) bool {
	if strings.TrimSpace(s) != s || strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return false
	}
	for _, forbidden := range []string{"@import", "javascript:", "vbscript:", "data:", "http:", "https:", "file:", "blob:", "expression(", "behavior:", "-moz-binding"} {
		if strings.Contains(lowerFull, forbidden) {
			return false
		}
	}
	depth := 0
	var identBuf strings.Builder
	sawSpace := false
	for i := 0; i < len(s); {
		c := s[i]
		if c == '"' || c == '\'' {
			quote := c
			i++
			closed := false
			for i < len(s) {
				if s[i] == quote {
					i++
					closed = true
					break
				}
				if s[i] == '\\' || s[i] == '\n' || s[i] == '\r' {
					return false
				}
				if s[i] < 0x80 {
					if s[i] < 0x20 || s[i] == 0x7f {
						return false
					}
					i++
					continue
				}
				r, size := utf8.DecodeRuneInString(s[i:])
				if (r == utf8.RuneError && size == 1) || !isSafePrintableUTF8(r) {
					return false
				}
				i += size
			}
			if !closed {
				return false
			}
			identBuf.Reset()
			sawSpace = false
			continue
		}
		if c == '(' {
			lower := strings.ToLower(identBuf.String())
			if lower == "expression" || lower == "image-set" || lower == "-webkit-image-set" {
				return false
			}
			if lower == "url" {
				if sawSpace || i+1 >= len(s) || (s[i+1] != '\'' && s[i+1] != '"') {
					return false
				}
				quote := s[i+1]
				end := strings.IndexByte(s[i+2:], quote)
				if end < 0 {
					return false
				}
				closeIdx := i + 2 + end + 1
				if closeIdx >= len(s) || s[closeIdx] != ')' || !validCSSLocalAssetPath(s[i+2:i+2+end]) {
					return false
				}
				i = closeIdx + 1
				identBuf.Reset()
				sawSpace = false
				continue
			}
			depth++
			if depth > 32 {
				return false
			}
			identBuf.Reset()
			sawSpace = false
			i++
			continue
		}
		if c == ')' {
			depth--
			if depth < 0 {
				return false
			}
			identBuf.Reset()
			sawSpace = false
			i++
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			if sawSpace {
				identBuf.Reset()
				sawSpace = false
			}
			identBuf.WriteByte(c)
			i++
			continue
		}
		if c == ' ' {
			if identBuf.Len() > 0 {
				sawSpace = true
			}
			i++
			continue
		}
		if strings.ContainsRune("#.,%+*/", rune(c)) {
			if c == '/' && i+1 < len(s) && s[i+1] == '/' {
				return false
			}
			identBuf.Reset()
			sawSpace = false
			i++
			continue
		}
		return false
	}
	return depth == 0
}

func isSafePrintableUTF8(r rune) bool {
	if r < 0 {
		return false
	}
	ok, err := cssw5.TryIsSafeUtf8ScalarPolicy(uint32(r))
	return err == nil && ok && unicode.IsPrint(r)
}

func validCSSMedia(s string) bool {
	if len(s) == 0 || len(s) > 2048 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssMedia(s)
	return err == nil && ok
}

func validCSSContainer(s string) bool {
	if len(s) == 0 || len(s) > 512 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssContainer(s)
	return err == nil && ok
}

func validCSSSelector(s string) bool {
	if len(s) == 0 || len(s) > 4096 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssSelector(s)
	return err == nil && ok
}

func splitCSSSelectorList(s string) []string {
	if len(s) <= 4096 && utf8.ValidString(s) {
		res, err := cssw5.TrySplitCssSelectorSpans(s)
		if err == nil && res.Ok {
			parts := make([]string, len(res.Spans))
			for i, sp := range res.Spans {
				parts[i] = strings.TrimSpace(s[sp.Start:sp.Stop])
			}
			return parts
		}
	}
	var parts []string
	start, paren, bracket := 0, 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case '[':
			bracket++
		case ']':
			if bracket > 0 {
				bracket--
			}
		case ',':
			if paren == 0 && bracket == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}
