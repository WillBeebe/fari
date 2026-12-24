// Package stylesheet compiles the checked Fari 4 stylesheet subset to CSS.
package stylesheet

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet/internal/stylew5"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

const maxSource = 1 << 20
const maxRules = 4096
const maxDeclarations = 32768
const maxOutput = 4 << 20

// Program contains the checked entry point, emitted bytes and source totals.
type Program struct {
	Entry               string
	CSS                 []byte
	Rules, Declarations int
	Layers              []string
	Themes              []string
}

// IsStylesheet uses lexer tokens, so strings and comments cannot impersonate a declaration.
func IsStylesheet(src []byte) bool {
	if len(src) > maxSource || !bytes.Contains(src, []byte("stylesheet")) {
		return false
	}
	ts, _ := syntax.Lex(spec.NewSourceFile("", src), spec.DefaultProfile())
	exported := false
	for _, t := range ts {
		if t.Kind == spec.TokNewline {
			continue
		}
		if exported && t.Raw == "stylesheet" {
			return true
		}
		exported = t.Kind == spec.TokExport
	}
	return false
}

var ident = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
var cssIdent = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,127}$`)
var customPropName = regexp.MustCompile(`^--[a-zA-Z_][a-zA-Z0-9_-]{0,127}$`)
var sizeFeature = regexp.MustCompile(`^\((?:(?:min|max)-(?:width|height): [0-9]{1,5}px|(?:width|height) (?:<=|>=|<|>) [0-9]{1,5}px)\)$`)
var mediaFeature = regexp.MustCompile(`^\((?:prefers-reduced-motion: (?:reduce|no-preference)|prefers-color-scheme: (?:light|dark)|hover: (?:none|hover)|pointer: (?:coarse|fine|none))\)$`)
var keyframePct = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,3})?%$`)
var localAssetPath = regexp.MustCompile(`^/[a-zA-Z0-9_.-]+(?:/[a-zA-Z0-9_.-]+)*$`)
var nth = regexp.MustCompile(`^(?:odd|even|[+-]?[0-9]+|[+-]?[0-9]*n(?: *[+-] *[0-9]+)?)$`)
var attr = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]*(?:[~|^$*]?=(?:[a-zA-Z0-9_-]+|\"[a-zA-Z0-9_.:/() -]*\"|'[a-zA-Z0-9_.:/() -]*'))?$")

var vendorProperties = map[string]string{
	"webkit-appearance":      "-webkit-appearance",
	"webkit-backdrop-filter": "-webkit-backdrop-filter",
	"webkit-box-orient":      "-webkit-box-orient",
	"webkit-font-smoothing":  "-webkit-font-smoothing",
	"webkit-line-clamp":      "-webkit-line-clamp",
}

var properties = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields(`
		accent-color align-content align-items align-self animation animation-delay animation-direction animation-duration
		animation-fill-mode animation-iteration-count animation-name animation-play-state
		animation-timing-function appearance aspect-ratio backdrop-filter background background-color
		background-image background-position background-repeat background-size border border-bottom
		border-bottom-color border-bottom-left-radius border-bottom-right-radius border-bottom-style
		border-bottom-width border-collapse border-color border-inline-start border-left border-left-color border-left-style
		border-left-width border-radius border-right border-right-color border-right-style border-right-width
		border-spacing border-style border-top border-top-color border-top-left-radius border-top-right-radius border-top-style
		border-top-width border-width bottom box-shadow box-sizing caption-side caret-color clear clip clip-path color
		color-scheme column-gap contain contain-intrinsic-size container-name container-type content
		content-visibility cursor display empty-cells field-sizing fill fill-opacity filter flex flex-basis flex-direction
		flex-flow flex-grow flex-shrink flex-wrap float font font-family font-size font-style font-synthesis
		font-variant-ligatures font-variant-numeric font-weight gap grid grid-area grid-auto-columns grid-auto-flow grid-auto-rows
		grid-column grid-column-end grid-column-start grid-row grid-row-end grid-row-start grid-template
		grid-template-areas grid-template-columns grid-template-rows height image-rendering inset isolation justify-content
		justify-items justify-self left letter-spacing line-height list-style margin margin-block margin-bottom
		margin-inline margin-inline-start margin-left margin-right margin-top max-height max-width min-height
		min-width object-fit opacity order outline outline-color outline-offset outline-style outline-width
		overflow overflow-wrap overflow-x overflow-y overscroll-behavior overscroll-behavior-x padding
		padding-block padding-bottom padding-inline padding-left padding-right padding-top place-items
		pointer-events position resize right rotate row-gap rx ry scale scroll-behavior scroll-margin-top
		scroll-padding-top scrollbar-color scrollbar-width shape-rendering stop-color stop-opacity stroke
		stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-opacity stroke-width tab-size
		table-layout text-align text-decoration text-overflow text-shadow text-transform text-underline-offset
		text-wrap top touch-action transform transform-box transform-origin transition transition-delay
		transition-duration transition-property transition-timing-function user-select vector-effect
		vertical-align visibility white-space width will-change word-break word-spacing z-index
	`) {
		m[s] = true
	}
	return m
}()

type themeRule struct {
	selector string
	decls    []string
}

type blockFrame struct {
	kind       string // "layer", "media", "container", "keyframes", "theme"
	name       string
	rules      int
	themeRules []themeRule
}

type propSpec struct {
	name         string
	syntax       string
	hasSyntax    bool
	inherits     string
	hasInherits  bool
	initialValue string
	hasInitial   bool
	decls        int
}

// Compile parses and checks a complete stylesheet before emitting any CSS.
func Compile(src []byte) (*Program, error) {
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "stylesheet exceeds source limit")
	}
	sf := spec.NewSourceFile("", src)
	fail := func(span spec.Span, format string, args ...any) (*Program, error) {
		return nil, spec.NewDiag(spec.ErrSyntax, span, format, args...)
	}
	ts, ds := syntax.Lex(sf, spec.DefaultProfile())
	if ds.HasErrors() {
		return nil, ds.Err()
	}
	var lines [][]spec.Token
	// Build lines by actual source positions, including lexer-suppressed newlines.
	for _, t := range ts {
		if t.Kind == spec.TokEOF || t.Kind == spec.TokNewline {
			continue
		}
		for len(lines) < t.Span.Start.Line {
			lines = append(lines, nil)
		}
		lines[t.Span.Start.Line-1] = append(lines[t.Span.Start.Line-1], t)
	}
	if len(lines) == 0 || len(lines[0]) != 2 || lines[0][0].Raw != "fari" || lines[0][1].Raw != "4" {
		return fail(sf.SpanOf(0, min(len(src), 6)), "expected first line fari 4")
	}
	p := &Program{}
	state := "header"
	var blocks []blockFrame
	var curProp *propSpec
	var out bytes.Buffer
	var seen map[string]bool
	seenLayers := map[string]bool{}
	seenThemes := map[string]bool{}

	recordLayer := func(name string) {
		if !seenLayers[name] {
			seenLayers[name] = true
			p.Layers = append(p.Layers, name)
		}
	}
	recordTheme := func(name string) {
		if !seenThemes[name] {
			seenThemes[name] = true
			p.Themes = append(p.Themes, name)
		}
	}
	topKind := func() string {
		if len(blocks) == 0 {
			return ""
		}
		return blocks[len(blocks)-1].kind
	}
	canNestConditional := func() bool {
		return len(blocks) == 0 || (len(blocks) == 1 && blocks[0].kind == "layer")
	}

	for n := 1; n < len(lines); n++ {
		line := lines[n]
		if len(line) == 0 {
			continue
		}
		t := line[0]
		span := t.Span.Merge(line[len(line)-1].Span)
		switch state {
		case "header":
			if len(line) != 3 || t.Raw != "export" || line[1].Raw != "stylesheet" || !ident.MatchString(line[2].Raw) {
				return fail(span, "expected export stylesheet and a lower_snake_name")
			}
			p.Entry = line[2].Raw
			state = "body"
		case "body":
			if len(line) == 1 && t.Raw == "end" {
				if len(blocks) > 0 {
					frame := blocks[len(blocks)-1]
					blocks = blocks[:len(blocks)-1]
					if frame.rules == 0 {
						if frame.kind == "keyframes" {
							return fail(span, "keyframes block requires a stop")
						}
						return fail(span, "%s block requires a rule", frame.kind)
					}
					indent := strings.Repeat("  ", len(blocks))
					if frame.kind == "theme" {
						writeThemeBlock(&out, indent, frame.name, frame.themeRules)
					} else {
						fmt.Fprintf(&out, "%s}\n", indent)
					}
					if out.Len() > maxOutput {
						return nil, spec.NewDiag(spec.ErrLimit, span, "CSS output exceeds limit")
					}
				} else {
					state = "done"
				}
				continue
			}

			// Top-level @layer order statement: `layer base, tokens, components, utilities`
			if t.Raw == "layer" && len(line) >= 4 {
				if len(blocks) != 0 {
					return fail(span, "layer order statement must be at top level")
				}
				names, ok := parseLayerOrder(line)
				if !ok {
					return fail(span, "invalid layer order statement")
				}
				for _, name := range names {
					recordLayer(name)
				}
				fmt.Fprintf(&out, "@layer %s;\n", strings.Join(names, ", "))
				if out.Len() > maxOutput {
					return nil, spec.NewDiag(spec.ErrLimit, span, "CSS output exceeds limit")
				}
				continue
			}

			// Top-level @layer block: `layer "components"`
			if t.Raw == "layer" {
				if len(blocks) != 0 {
					return fail(span, "layer block must be at top level")
				}
				if len(line) != 2 {
					return fail(span, "invalid layer declaration")
				}
				v, ok := literal(line[1])
				if !ok || !validLayerName(v) {
					return fail(span, "invalid layer name")
				}
				recordLayer(v)
				fmt.Fprintf(&out, "@layer %s {\n", v)
				blocks = append(blocks, blockFrame{kind: "layer", name: v})
				continue
			}

			// Top-level @property block: `property --name <syntax>` or `property "--name" "<syntax>"` or `property "--name"`
			if t.Raw == "property" {
				if len(blocks) != 0 {
					return fail(span, "property block must be at top level")
				}
				name, syntaxStr, hasSyntax, ok := parsePropertyHeader(line)
				if !ok {
					return fail(span, "invalid @property declaration")
				}
				curProp = &propSpec{
					name:      name,
					syntax:    syntaxStr,
					hasSyntax: hasSyntax,
				}
				state = "property"
				continue
			}

			// Conditional blocks: media, container, theme (top-level or 1-level nested inside layer)
			if len(line) == 2 && canNestConditional() {
				switch t.Raw {
				case "media":
					v, ok := literal(line[1])
					if !ok || !validMedia(v) {
						return fail(span, "unsupported media condition")
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					fmt.Fprintf(&out, "%s@media %s {\n", strings.Repeat("  ", len(blocks)), v)
					blocks = append(blocks, blockFrame{kind: "media"})
					continue
				case "container":
					v, ok := literal(line[1])
					if !ok || !validContainer(v) {
						return fail(span, "unsupported container condition")
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					fmt.Fprintf(&out, "%s@container %s {\n", strings.Repeat("  ", len(blocks)), v)
					blocks = append(blocks, blockFrame{kind: "container"})
					continue
				case "theme":
					v, ok := parseThemeName(line[1])
					if !ok {
						return fail(span, "unsupported theme (want dark or light)")
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					recordTheme(v)
					blocks = append(blocks, blockFrame{kind: "theme", name: v})
					continue
				}
			}

			// Top-level keyframes block
			if len(line) == 2 && len(blocks) == 0 && t.Raw == "keyframes" {
				v, ok := literal(line[1])
				if !ok || !validKeyframeName(v) {
					return fail(span, "invalid keyframes name")
				}
				fmt.Fprintf(&out, "@keyframes %s {\n", v)
				blocks = append(blocks, blockFrame{kind: "keyframes", name: v})
				continue
			}

			if topKind() == "keyframes" {
				if len(line) != 2 || t.Raw != "stop" {
					return fail(span, "expected stop or end")
				}
				selector, ok := literal(line[1])
				if !ok || !validKeyframeSelector(selector) {
					return fail(line[1].Span, "invalid keyframe stop")
				}
				p.Rules++
				if p.Rules > maxRules {
					return nil, spec.NewDiag(spec.ErrLimit, span, "too many rules")
				}
				blocks[len(blocks)-1].rules++
				fmt.Fprintf(&out, "%s%s {\n", strings.Repeat("  ", len(blocks)), selector)
				seen = map[string]bool{}
				state = "rule"
				continue
			}
			if len(line) != 2 || t.Raw != "rule" {
				return fail(span, "expected rule, layer, property, theme, media, container, keyframes, or end")
			}
			selector, ok := literal(line[1])
			if !ok || !validSelector(selector) {
				return fail(line[1].Span, "invalid CSS selector")
			}
			p.Rules++
			if p.Rules > maxRules {
				return nil, spec.NewDiag(spec.ErrLimit, span, "too many rules")
			}
			if len(blocks) > 0 {
				blocks[len(blocks)-1].rules++
			}
			if topKind() == "theme" {
				top := &blocks[len(blocks)-1]
				top.themeRules = append(top.themeRules, themeRule{selector: selector})
			} else {
				fmt.Fprintf(&out, "%s%s {\n", strings.Repeat("  ", len(blocks)), selector)
			}
			seen = map[string]bool{}
			state = "rule"
		case "property":
			if len(line) == 1 && t.Raw == "end" {
				if !curProp.hasSyntax {
					return fail(span, "property block requires syntax")
				}
				if !curProp.hasInherits {
					return fail(span, "property block requires inherits")
				}
				if curProp.syntax != "*" && !curProp.hasInitial {
					return fail(span, "property block requires initial_value when syntax is not \"*\"")
				}
				if curProp.hasInitial && curProp.syntax != "*" && strings.Contains(strings.ToLower(curProp.initialValue), "var(") {
					return fail(span, "property initial_value must not reference var() when syntax is not \"*\"")
				}
				p.Rules++
				if p.Rules > maxRules {
					return nil, spec.NewDiag(spec.ErrLimit, span, "too many rules")
				}
				decls := 2
				if curProp.hasInitial {
					decls = 3
				}
				p.Declarations += decls
				if p.Declarations > maxDeclarations {
					return nil, spec.NewDiag(spec.ErrLimit, span, "too many declarations")
				}
				fmt.Fprintf(&out, "@property %s {\n", curProp.name)
				fmt.Fprintf(&out, "  syntax: %q;\n", curProp.syntax)
				fmt.Fprintf(&out, "  inherits: %s;\n", curProp.inherits)
				if curProp.hasInitial {
					fmt.Fprintf(&out, "  initial-value: %s;\n", curProp.initialValue)
				}
				out.WriteString("}\n")
				curProp = nil
				state = "body"
				if out.Len() > maxOutput {
					return nil, spec.NewDiag(spec.ErrLimit, span, "CSS output exceeds limit")
				}
				continue
			}
			if len(line) != 3 || line[1].Kind != spec.TokEq {
				return fail(span, "expected property descriptor (syntax, inherits, or initial_value)")
			}
			switch line[0].Raw {
			case "syntax":
				if curProp.hasSyntax {
					return fail(span, "duplicate property syntax descriptor")
				}
				v, ok := literal(line[2])
				if !ok || !validPropertySyntax(v) {
					return fail(line[2].Span, "invalid @property syntax")
				}
				curProp.syntax = v
				curProp.hasSyntax = true
			case "inherits":
				if curProp.hasInherits {
					return fail(span, "duplicate property inherits descriptor")
				}
				var v string
				if line[2].Kind == spec.TokString {
					var ok bool
					v, ok = literal(line[2])
					if !ok {
						return fail(line[2].Span, "invalid @property inherits value")
					}
				} else if line[2].Kind == spec.TokTrue || line[2].Kind == spec.TokFalse {
					v = line[2].Raw
				}
				if v != "true" && v != "false" {
					return fail(line[2].Span, "invalid @property inherits value (want true or false)")
				}
				curProp.inherits = v
				curProp.hasInherits = true
			case "initial_value":
				if curProp.hasInitial {
					return fail(span, "duplicate property initial_value descriptor")
				}
				v, ok := literal(line[2])
				if !ok || !validValue(v) {
					return fail(line[2].Span, "invalid @property initial_value")
				}
				curProp.initialValue = v
				curProp.hasInitial = true
			default:
				return fail(line[0].Span, "unsupported @property descriptor %q", line[0].Raw)
			}
		case "rule":
			if len(line) == 1 && t.Raw == "end" {
				if len(seen) == 0 {
					return fail(span, "rule requires a declaration")
				}
				if topKind() != "theme" {
					fmt.Fprintf(&out, "%s}\n", strings.Repeat("  ", len(blocks)))
				}
				state = "body"
				continue
			}
			token := false
			at := 0
			if t.Raw == "token" {
				token = true
				at = 1
			}
			important := false
			if !token && len(line) == at+4 && line[at+3].Raw == "important" {
				important = true
			} else if len(line) != at+3 {
				return fail(span, "expected a declaration")
			}
			if !ident.MatchString(line[at].Raw) || line[at+1].Kind != spec.TokEq {
				return fail(span, "expected a declaration")
			}
			name := strings.ReplaceAll(line[at].Raw, "_", "-")
			if token {
				name = "--" + name
			} else if vendor, ok := vendorProperties[name]; ok {
				name = vendor
			} else if !properties[name] {
				return fail(line[at].Span, "unsupported CSS property %q", name)
			}
			if seen[name] {
				return fail(span, "duplicate CSS property %q", name)
			}
			value, ok := literal(line[at+2])
			if !ok || !validValue(value) {
				return fail(line[at+2].Span, "invalid CSS value")
			}
			seen[name] = true
			p.Declarations++
			if p.Declarations > maxDeclarations {
				return nil, spec.NewDiag(spec.ErrLimit, span, "too many declarations")
			}
			var declLine string
			if important {
				declLine = fmt.Sprintf("%s: %s !important;", name, value)
			} else {
				declLine = fmt.Sprintf("%s: %s;", name, value)
			}
			if topKind() == "theme" {
				top := &blocks[len(blocks)-1]
				r := &top.themeRules[len(top.themeRules)-1]
				r.decls = append(r.decls, declLine)
			} else {
				fmt.Fprintf(&out, "%s  %s\n", strings.Repeat("  ", len(blocks)), declLine)
			}
		default:
			return fail(span, "unexpected content after stylesheet end")
		}
		if out.Len() > maxOutput {
			return nil, spec.NewDiag(spec.ErrLimit, span, "CSS output exceeds limit")
		}
	}
	if state != "done" || p.Rules == 0 {
		return fail(sf.SpanOf(len(src), len(src)), "incomplete stylesheet or no rules")
	}
	p.CSS = out.Bytes()
	return p, nil
}

// literal decodes a Fari string token, permitting only \", \uXXXX, and
// \UXXXXXXXX (non-control, non-surrogate scalar values up to 0x10ffff) so
// Fari sources stay printable ASCII without allowing raw escapes.
func literal(t spec.Token) (string, bool) {
	if t.Kind != spec.TokString || len(t.Raw) < 2 || t.Raw[0] != '"' || t.Raw[len(t.Raw)-1] != '"' {
		return "", false
	}
	s := t.Raw[1 : len(t.Raw)-1]
	if !strings.ContainsRune(s, '\\') {
		return s, !strings.ContainsAny(s, "\"\n\r")
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\n' || c == '\r' {
			return "", false
		}
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		switch s[i+1] {
		case '"':
			b.WriteByte('"')
			i++
		case 'u', 'U':
			digits := 4
			if s[i+1] == 'U' {
				digits = 8
			}
			if i+2+digits > len(s) {
				return "", false
			}
			r, ok := parseHexEscape(s[i+2 : i+2+digits])
			if !ok {
				return "", false
			}
			b.WriteRune(r)
			i += 1 + digits
		default:
			return "", false
		}
	}
	return b.String(), true
}

func parseHexEscape(s string) (rune, bool) {
	if len(s) <= 8 && utf8.ValidString(s) {
		code, err := stylew5.TryParseHexEscape(s)
		if err != nil {
			panic(fmt.Sprintf("stylew5.TryParseHexEscape internal error: %v", err))
		}
		if code < 0 {
			return 0, false
		}
		return rune(code), true
	}
	var code uint32
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		default:
			return 0, false
		}
		code = (code << 4) | d
	}
	if code < 0x20 || code == 0x7f || (code >= 0xd800 && code <= 0xdfff) || code > 0x10ffff {
		return 0, false
	}
	return rune(code), true
}

func validLocalAssetPath(p string) bool {
	if len(p) == 0 || len(p) > 256 || !localAssetPath.MatchString(p) {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func validMedia(s string) bool {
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
			if !sizeFeature.MatchString(c) && !mediaFeature.MatchString(c) {
				return false
			}
		}
	}
	return true
}

func validContainer(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	rest := s
	if !strings.HasPrefix(rest, "(") {
		name, after, ok := strings.Cut(rest, " ")
		if !ok || !cssIdent.MatchString(name) || len(name) > 64 {
			return false
		}
		rest = after
	}
	clauses := strings.Split(rest, " and ")
	if len(clauses) == 0 || len(clauses) > 4 {
		return false
	}
	for _, c := range clauses {
		if !sizeFeature.MatchString(c) {
			return false
		}
	}
	return true
}

func validKeyframeName(s string) bool {
	if !cssIdent.MatchString(s) {
		return false
	}
	return !isCSSWideKeyword(s)
}

func validKeyframeSelector(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	parts := strings.Split(s, ",")
	if len(parts) > 32 {
		return false
	}
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if part == "from" || part == "to" {
			continue
		}
		if !keyframePct.MatchString(part) {
			return false
		}
		v, err := strconv.ParseFloat(part[:len(part)-1], 64)
		if err != nil || v < 0 || v > 100 {
			return false
		}
	}
	return true
}

func validValue(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return false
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
				if r == utf8.RuneError && size == 1 || !unicode.IsPrint(r) {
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
			if lower == "expression" {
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
				if !validLocalAssetPath(s[i+2 : i+2+end]) {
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
			identBuf.Reset()
			sawSpace = false
			i++
			continue
		}
		return false
	}
	return depth == 0
}

// validSelector admits selector lists composed of simple CSS compounds and
// combinators. Every list item must be complete, including nested selectors.
func validSelector(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || len(s) > 4096 {
		return false
	}
	return selectorList(s, 0, false)
}

func selectorList(s string, depth int, relative bool) bool {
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
					if i == len(s) || !attr.MatchString(s[start:i]) {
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
							if !selectorList(arg, depth+1, pseudo == "has") {
								return false
							}
						case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type":
							if !nth.MatchString(arg) {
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

func isCSSWideKeyword(s string) bool {
	if len(s) > 32 || !utf8.ValidString(s) {
		return false
	}
	lower := strings.ToLower(s)
	if len(lower) > 32 || !utf8.ValidString(lower) {
		return false
	}
	ok, err := stylew5.TryIsCssWideKeyword(lower)
	if err != nil {
		panic(fmt.Sprintf("stylew5.TryIsCssWideKeyword internal error: %v", err))
	}
	return ok
}

func validLayerName(s string) bool {
	if s == "" || len(s) > 128 || strings.TrimSpace(s) != s {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if !cssIdent.MatchString(part) || isCSSWideKeyword(part) {
			return false
		}
	}
	return true
}

func parseLayerOrder(line []spec.Token) ([]string, bool) {
	if len(line) < 4 || line[0].Raw != "layer" {
		return nil, false
	}
	var names []string
	seen := map[string]bool{}
	i := 1
	for i < len(line) {
		if line[i].Kind == spec.TokString || line[i].Kind == spec.TokComma {
			return nil, false
		}
		var b strings.Builder
		b.WriteString(line[i].Raw)
		prevEnd := line[i].Span.End.Offset
		i++
		for i < len(line) && line[i].Kind != spec.TokComma {
			if line[i].Kind == spec.TokString || line[i].Span.Start.Offset != prevEnd {
				return nil, false
			}
			b.WriteString(line[i].Raw)
			prevEnd = line[i].Span.End.Offset
			i++
		}
		name := b.String()
		if !validLayerName(name) || seen[name] {
			return nil, false
		}
		seen[name] = true
		names = append(names, name)
		if len(names) > 32 {
			return nil, false
		}
		if i < len(line) {
			if line[i].Kind != spec.TokComma || i+1 >= len(line) {
				return nil, false
			}
			i++
		}
	}
	if len(names) < 2 {
		return nil, false
	}
	return names, true
}

var propertySyntaxTypes = map[string]bool{
	"<length>":             true,
	"<number>":             true,
	"<percentage>":         true,
	"<length-percentage>":  true,
	"<color>":              true,
	"<image>":              true,
	"<url>":                true,
	"<integer>":            true,
	"<angle>":              true,
	"<time>":               true,
	"<resolution>":         true,
	"<transform-function>": true,
	"<transform-list>":     true,
	"<custom-ident>":       true,
}

func validPropertySyntax(s string) bool {
	if s == "" || len(s) > 256 || strings.TrimSpace(s) != s {
		return false
	}
	if s == "*" {
		return true
	}
	parts := strings.Split(s, "|")
	if len(parts) > 16 {
		return false
	}
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if part == "" {
			return false
		}
		if strings.HasSuffix(part, "+") || strings.HasSuffix(part, "#") {
			part = part[:len(part)-1]
		}
		if !propertySyntaxTypes[part] {
			return false
		}
	}
	return true
}

// parsePropertyHeader parses `property --name <syntax>`, `property "--name" "<syntax>"`,
// or `property "--name"`. Note that `#`-multiplied syntaxes (e.g. `"<length>#"`) must be
// quoted because `#` begins a Fari line comment.
func parsePropertyHeader(line []spec.Token) (name, syntaxStr string, hasSyntax, ok bool) {
	if len(line) < 2 || line[0].Raw != "property" {
		return "", "", false, false
	}
	i := 1
	if line[i].Kind == spec.TokString {
		var litOK bool
		name, litOK = literal(line[i])
		if !litOK {
			return "", "", false, false
		}
		i++
	} else {
		var b strings.Builder
		b.WriteString(line[i].Raw)
		prevEnd := line[i].Span.End.Offset
		i++
		for i < len(line) && line[i].Span.Start.Offset == prevEnd {
			if line[i].Kind == spec.TokString {
				return "", "", false, false
			}
			b.WriteString(line[i].Raw)
			prevEnd = line[i].Span.End.Offset
			i++
		}
		name = b.String()
	}
	if !customPropName.MatchString(name) {
		return "", "", false, false
	}
	if i == len(line) {
		return name, "", false, true
	}
	if i == len(line)-1 && line[i].Kind == spec.TokString {
		var litOK bool
		syntaxStr, litOK = literal(line[i])
		if !litOK || !validPropertySyntax(syntaxStr) {
			return "", "", false, false
		}
		return name, syntaxStr, true, true
	}
	var b strings.Builder
	prevEnd := -1
	for j := i; j < len(line); j++ {
		if line[j].Kind == spec.TokString {
			return "", "", false, false
		}
		if prevEnd >= 0 && line[j].Span.Start.Offset > prevEnd {
			b.WriteByte(' ')
		}
		b.WriteString(line[j].Raw)
		prevEnd = line[j].Span.End.Offset
	}
	syntaxStr = b.String()
	if !validPropertySyntax(syntaxStr) {
		return "", "", false, false
	}
	return name, syntaxStr, true, true
}

func parseThemeName(tok spec.Token) (string, bool) {
	var v string
	if tok.Kind == spec.TokString {
		var ok bool
		v, ok = literal(tok)
		if !ok {
			return "", false
		}
	} else {
		v = tok.Raw
	}
	if v != "dark" && v != "light" {
		return "", false
	}
	return v, true
}

func writeThemeBlock(out *bytes.Buffer, indent, theme string, rules []themeRule) {
	fmt.Fprintf(out, "%s@media (prefers-color-scheme: %s) {\n", indent, theme)
	for _, r := range rules {
		fmt.Fprintf(out, "%s  %s {\n", indent, scopeThemeSelector(r.selector, theme, true))
		for _, d := range r.decls {
			fmt.Fprintf(out, "%s    %s\n", indent, d)
		}
		fmt.Fprintf(out, "%s  }\n", indent)
	}
	fmt.Fprintf(out, "%s}\n", indent)
	for _, r := range rules {
		fmt.Fprintf(out, "%s%s {\n", indent, scopeThemeSelector(r.selector, theme, false))
		for _, d := range r.decls {
			fmt.Fprintf(out, "%s  %s\n", indent, d)
		}
		fmt.Fprintf(out, "%s}\n", indent)
	}
}

func scopeThemeSelector(selector, theme string, isMedia bool) string {
	opp := "light"
	if theme == "light" {
		opp = "dark"
	}
	items := splitSelectorList(selector)
	scoped := make([]string, len(items))
	for i, item := range items {
		lower := strings.ToLower(item)
		isRootPrefix := lower == ":root" || (strings.HasPrefix(lower, ":root") && len(item) > 5 && strings.ContainsRune(" .#[:>+~", rune(item[5])))
		isHTMLPrefix := lower == "html" || (strings.HasPrefix(lower, "html") && len(item) > 4 && strings.ContainsRune(" .#[:>+~", rune(item[4])))
		if isMedia {
			switch {
			case isRootPrefix:
				scoped[i] = fmt.Sprintf(`:root:not([data-theme="%s"])%s`, opp, item[5:])
			case isHTMLPrefix:
				scoped[i] = fmt.Sprintf(`html:not([data-theme="%s"])%s`, opp, item[4:])
			default:
				scoped[i] = fmt.Sprintf(`:root:not([data-theme="%s"]) %s`, opp, item)
			}
		} else {
			switch {
			case isRootPrefix:
				scoped[i] = fmt.Sprintf(`:root[data-theme="%s"]%s`, theme, item[5:])
			case isHTMLPrefix:
				scoped[i] = fmt.Sprintf(`html[data-theme="%s"]%s`, theme, item[4:])
			default:
				scoped[i] = fmt.Sprintf(`[data-theme="%s"] %s`, theme, item)
			}
		}
	}
	return strings.Join(scoped, ", ")
}

func splitSelectorList(s string) []string {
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
