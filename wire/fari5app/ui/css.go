package ui

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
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

var (
	cssIdentRe       = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,127}$`)
	fariIdentRe      = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
	cssCustomPropRe  = regexp.MustCompile(`^--[a-zA-Z_][a-zA-Z0-9_-]{0,127}$`)
	cssSizeFeatureRe = regexp.MustCompile(`^\((?:(?:min|max)-(?:width|height): [0-9]{1,5}px|(?:width|height) (?:<=|>=|<|>) [0-9]{1,5}px)\)$`)
	cssMediaFeatRe   = regexp.MustCompile(`^\((?:prefers-reduced-motion: (?:reduce|no-preference)|prefers-color-scheme: (?:light|dark)|prefers-contrast: (?:more|less|no-preference)|hover: (?:none|hover)|pointer: (?:coarse|fine|none))\)$`)
	cssKeyframePctRe = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,3})?%$`)
	cssLocalAssetRe  = regexp.MustCompile(`^/[a-zA-Z0-9_.-]+(?:/[a-zA-Z0-9_.-]+)*$`)
	cssNthRe         = regexp.MustCompile(`^(?:odd|even|[+-]?[0-9]+|[+-]?[0-9]*n(?: *[+-] *[0-9]+)?)$`)
	cssAttrRe        = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]*(?:[~|^$*]?=(?:[a-zA-Z0-9_-]+|\"[a-zA-Z0-9_.:/() -]*\"|'[a-zA-Z0-9_.:/() -]*'))?$")
)

var cssVendorProps = map[string]string{
	"webkit-appearance":      "-webkit-appearance",
	"webkit-backdrop-filter": "-webkit-backdrop-filter",
	"webkit-box-orient":      "-webkit-box-orient",
	"webkit-font-smoothing":  "-webkit-font-smoothing",
	"webkit-line-clamp":      "-webkit-line-clamp",
}

// cssAllowedProperties is a strict superset of fari4/stylesheet properties
// adding P5 layout, logical, columns, writing-mode, place-content/place-self,
// and scroll-snap-* properties.
var cssAllowedProperties = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields(`
		accent-color align-content align-items align-self animation animation-delay animation-direction animation-duration
		animation-fill-mode animation-iteration-count animation-name animation-play-state
		animation-timing-function appearance aspect-ratio backdrop-filter background background-color
		background-image background-position background-repeat background-size border border-bottom
		border-bottom-color border-bottom-left-radius border-bottom-right-radius border-bottom-style
		border-bottom-width border-collapse border-color border-inline border-inline-end border-inline-start
		border-left border-left-color border-left-style border-left-width border-radius border-right
		border-right-color border-right-style border-right-width border-spacing border-style border-top
		border-top-color border-top-left-radius border-top-right-radius border-top-style
		border-top-width border-width bottom box-shadow box-sizing caption-side caret-color clear clip clip-path color
		color-scheme column-count column-fill column-gap column-rule column-rule-color column-rule-style
		column-rule-width column-span column-width columns contain contain-intrinsic-size container
		container-name container-type content content-visibility cursor display empty-cells field-sizing fill
		fill-opacity filter flex flex-basis flex-direction flex-flow flex-grow flex-shrink flex-wrap float font
		font-family font-size font-style font-synthesis font-variant-ligatures font-variant-numeric font-weight
		gap grid grid-area grid-auto-columns grid-auto-flow grid-auto-rows grid-column grid-column-end
		grid-column-start grid-row grid-row-end grid-row-start grid-template grid-template-areas
		grid-template-columns grid-template-rows height image-rendering inset inset-block inset-block-end
		inset-block-start inset-inline inset-inline-end inset-inline-start isolation justify-content
		justify-items justify-self left letter-spacing line-height list-style margin margin-block
		margin-block-end margin-block-start margin-bottom margin-inline margin-inline-end margin-inline-start
		margin-left margin-right margin-top max-height max-width min-height min-width object-fit opacity order
		outline outline-color outline-offset outline-style outline-width overflow overflow-anchor overflow-wrap
		overflow-x overflow-y overscroll-behavior overscroll-behavior-x overscroll-behavior-y padding
		padding-block padding-block-end padding-block-start padding-bottom padding-inline padding-inline-end
		padding-inline-start padding-left padding-right padding-top place-content place-items place-self
		pointer-events position resize right rotate row-gap rx ry scale scroll-behavior scroll-margin
		scroll-margin-block scroll-margin-bottom scroll-margin-inline scroll-margin-left scroll-margin-right
		scroll-margin-top scroll-padding scroll-padding-block scroll-padding-bottom scroll-padding-inline
		scroll-padding-left scroll-padding-right scroll-padding-top scroll-snap-align scroll-snap-stop
		scroll-snap-type scrollbar-color scrollbar-gutter scrollbar-width shape-rendering stop-color
		stop-opacity stroke stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-opacity
		stroke-width tab-size table-layout text-align text-decoration text-overflow text-shadow text-transform
		text-underline-offset text-wrap top touch-action transform transform-box transform-origin transition
		transition-delay transition-duration transition-property transition-timing-function user-select
		vector-effect vertical-align visibility white-space width will-change word-break word-spacing
		writing-mode z-index
	`) {
		m[s] = true
	}
	return m
}()

var cssPropertySyntaxTypes = map[string]bool{
	"<length>": true, "<number>": true, "<percentage>": true, "<length-percentage>": true,
	"<color>": true, "<image>": true, "<url>": true, "<integer>": true,
	"<angle>": true, "<time>": true, "<resolution>": true,
	"<transform-function>": true, "<transform-list>": true, "<custom-ident>": true,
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
	if scope != "" && !scopeIdentRe.MatchString(scope) {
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
		lower := strings.ToLower(item)
		switch {
		case lower == ":root":
			out[i] = prefix
		case strings.HasPrefix(lower, ":root") && len(item) > 5 && strings.ContainsRune(" .#[:>+~", rune(item[5])):
			out[i] = prefix + item[5:]
		case lower == "html":
			out[i] = prefix
		case strings.HasPrefix(lower, "html") && len(item) > 4 && strings.ContainsRune(" .#[:>+~", rune(item[4])):
			out[i] = prefix + item[4:]
		case lower == "body":
			out[i] = prefix
		case strings.HasPrefix(lower, "body") && len(item) > 4 && strings.ContainsRune(" .#[:>+~", rune(item[4])):
			out[i] = prefix + item[4:]
		default:
			out[i] = prefix + " " + item
		}
	}
	return strings.Join(out, ", ")
}

func normalizeTokenName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if strings.HasPrefix(name, "--") {
		if cssCustomPropRe.MatchString(name) {
			return name, true
		}
		return "", false
	}
	name = strings.ReplaceAll(name, "_", "-")
	full := "--" + name
	if cssCustomPropRe.MatchString(full) {
		return full, true
	}
	return "", false
}

func normalizeCSSProperty(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if cssCustomPropRe.MatchString(name) {
		return name, true
	}
	norm := strings.ReplaceAll(name, "_", "-")
	if vendor, ok := cssVendorProps[norm]; ok {
		return vendor, true
	}
	if strings.HasPrefix(norm, "-webkit-") {
		short := strings.TrimPrefix(norm, "-")
		if vendor, ok := cssVendorProps[short]; ok {
			return vendor, true
		}
	}
	if cssAllowedProperties[norm] {
		return norm, true
	}
	return "", false
}

func validCSSLocalAssetPath(p string) bool {
	if len(p) == 0 || len(p) > 256 || !cssLocalAssetRe.MatchString(p) {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// validCSSValue enforces strict CSS value safety:
//   - Printable UTF-8 inside quoted strings (rejects control chars, bidi overrides, surrogates, backslashes).
//   - Blocks data:, http:, https:, javascript:, vbscript:, file:, blob:, //, @import, expression(), image-set() external URLs, comments, semicolons, braces.
//   - Allows quoted local-only url('/...') asset paths matching validCSSLocalAssetPath.
func validCSSValue(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
		return false
	}
	if strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return false
	}
	lowerFull := strings.ToLower(s)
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
				if closeIdx >= len(s) || s[closeIdx] != ')' {
					return false
				}
				if !validCSSLocalAssetPath(s[i+2 : i+2+end]) {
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
			// Reject protocol-relative // outside strings.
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
	if r < 0x20 || r == 0x7f || (r >= 0xd800 && r <= 0xdfff) || r > 0x10ffff {
		return false
	}
	// Reject Bidi override/isolate format characters and line/paragraph separators.
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x2028 || r == 0x2029 {
		return false
	}
	return unicode.IsPrint(r)
}

func validCSSMedia(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	parts := strings.Split(s, ",")
	if len(parts) > 8 {
		return false
	}
	for i, raw := range parts {
		if i > 0 && !strings.HasPrefix(raw, " ") {
			return false
		}
		part := strings.TrimSpace(raw)
		if part == "" || (i > 0 && raw != " "+part) || (i == 0 && raw != part) {
			return false
		}
		clauses := strings.Split(part, " and ")
		if len(clauses) > 4 {
			return false
		}
		for _, c := range clauses {
			if !cssSizeFeatureRe.MatchString(c) && !cssMediaFeatRe.MatchString(c) {
				return false
			}
		}
	}
	return true
}

func validCSSContainer(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	rest := s
	if !strings.HasPrefix(rest, "(") {
		name, after, ok := strings.Cut(rest, " ")
		if !ok || !cssIdentRe.MatchString(name) || len(name) > 64 {
			return false
		}
		rest = after
	}
	clauses := strings.Split(rest, " and ")
	if len(clauses) == 0 || len(clauses) > 4 {
		return false
	}
	for _, c := range clauses {
		if !cssSizeFeatureRe.MatchString(c) {
			return false
		}
	}
	return true
}

func validCSSSelector(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || len(s) > 4096 {
		return false
	}
	return checkSelectorList(s, 0, false)
}

func checkSelectorList(s string, depth int, relative bool) bool {
	if depth > 8 {
		return false
	}
	i := 0
	needCompound := true
	have := false
	name := func() bool {
		start := i
		for i < len(s) {
			c := s[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				break
			}
			i++
		}
		return i > start && !(s[start] >= '0' && s[start] <= '9')
	}
	for i < len(s) {
		if needCompound {
			if relative && !have && (s[i] == '>' || s[i] == '+' || s[i] == '~') {
				i++
				for i < len(s) && s[i] == ' ' {
					i++
				}
				if i == len(s) {
					return false
				}
			}
			if s[i] == '*' {
				i++
			} else if s[i] == '.' || s[i] == '#' || s[i] == '[' || s[i] == ':' {
			} else if !name() {
				return false
			}
			for i < len(s) {
				switch s[i] {
				case '.', '#':
					i++
					if !name() {
						return false
					}
				case '[':
					i++
					start := i
					for i < len(s) && s[i] != ']' {
						i++
					}
					if i == len(s) || !cssAttrRe.MatchString(s[start:i]) {
						return false
					}
					i++
				case ':':
					i++
					if i < len(s) && s[i] == ':' {
						i++
					}
					start := i
					if !name() {
						return false
					}
					pseudo := s[start:i]
					if i < len(s) && s[i] == '(' {
						i++
						start = i
						level := 1
						var quote byte
						for i < len(s) && level > 0 {
							if quote != 0 {
								if s[i] == quote {
									quote = 0
								}
								i++
								continue
							}
							if s[i] == '"' || s[i] == '\'' {
								quote = s[i]
								i++
								continue
							}
							if s[i] == '(' {
								level++
							}
							if s[i] == ')' {
								level--
								if level == 0 {
									break
								}
							}
							i++
						}
						if i == len(s) {
							return false
						}
						arg := strings.TrimSpace(s[start:i])
						switch pseudo {
						case "not", "is", "where", "has":
							if !checkSelectorList(arg, depth+1, pseudo == "has") {
								return false
							}
						case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type":
							if !cssNthRe.MatchString(arg) {
								return false
							}
						default:
							return false
						}
						i++
					}
				default:
					goto compoundDone
				}
			}
		compoundDone:
			needCompound = false
			have = true
			continue
		}
		spaces := false
		for i < len(s) && s[i] == ' ' {
			spaces = true
			i++
		}
		if i == len(s) {
			return have
		}
		if s[i] == ',' {
			i++
			for i < len(s) && s[i] == ' ' {
				i++
			}
			if i == len(s) {
				return false
			}
			needCompound = true
			have = false
			continue
		}
		if s[i] == '>' || s[i] == '+' || s[i] == '~' {
			i++
			for i < len(s) && s[i] == ' ' {
				i++
			}
			if i == len(s) {
				return false
			}
			needCompound = true
			continue
		}
		if spaces {
			needCompound = true
			continue
		}
		return false
	}
	return have && !needCompound
}

func splitCSSSelectorList(s string) []string {
	var parts []string
	start := 0
	paren := 0
	bracket := 0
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
