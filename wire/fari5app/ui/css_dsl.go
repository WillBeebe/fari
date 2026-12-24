package ui

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/cssw5"
)

type cssThemeRule struct {
	selector string
	decls    []string
}

// CompileExtendedStylesheet compiles a Fari 4 or Fari 5 `export stylesheet` source
// file into deterministic CSS, supporting all fari4/stylesheet constructs (layers,
// @property, themes, media, container, keyframes, tokens, !important) PLUS P5
// extensions: printable UTF-8 string literals, extended properties (place-content,
// place-self, columns, writing-mode, scroll-snap-*), 1-level `nest "&..."` rule
// flattening, optional scoping, and strict URL safety.
func CompileExtendedStylesheet(src []byte, opts StylesheetOptions) (*CompiledStylesheet, error) {
	if len(src) > MaxCSSSourceBytes {
		return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "stylesheet exceeds source limit")
	}
	if !utf8.Valid(src) {
		return nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "stylesheet source is not valid UTF-8")
	}
	scope := strings.TrimSpace(opts.Scope)
	if scope != "" && !isValidScopeIdent(scope) {
		return nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "invalid stylesheet scope %q", opts.Scope)
	}

	sf := ir.NewSourceFile("stylesheet.fari", src)
	fail := func(lineNo int, format string, args ...any) (*CompiledStylesheet, error) {
		sp := ir.Span{File: sf.Name, Start: ir.Pos{Line: lineNo, Col: 1}, End: ir.Pos{Line: lineNo, Col: 1}}
		return nil, ir.NewDiag(ir.ErrSyntax, sp, format, args...)
	}

	rawLines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	type cssLine struct {
		no   int
		text string
	}
	var lines []cssLine
	for i, raw := range rawLines {
		t := stripLineComment(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		lines = append(lines, cssLine{no: i + 1, text: t})
	}
	if len(lines) == 0 || (lines[0].text != "fari 4" && lines[0].text != "fari 5") {
		return fail(1, "expected first line 'fari 4' or 'fari 5'")
	}

	type blockFrame struct {
		kind       string // layer, media, container, keyframes, theme
		name       string
		rules      int
		themeRules []cssThemeRule
	}
	type propSpec struct {
		name         string
		syntax       string
		hasSyntax    bool
		inherits     string
		hasInherits  bool
		initialValue string
		hasInitial   bool
	}
	type activeRule struct {
		selector string
		decls    []string
		seen     map[string]bool
	}

	res := &CompiledStylesheet{Scope: scope}
	state := "header"
	var blocks []blockFrame
	var curProp *propSpec
	var curRule *activeRule
	var curNest *activeRule
	var pendingNests []activeRule
	var out bytes.Buffer
	seenLayers := map[string]bool{}
	seenThemes := map[string]bool{}

	recordLayer := func(name string) {
		if !seenLayers[name] {
			seenLayers[name] = true
			res.Layers = append(res.Layers, name)
		}
	}
	recordTheme := func(name string) {
		if !seenThemes[name] {
			seenThemes[name] = true
			res.Themes = append(res.Themes, name)
		}
	}
	topKind := func() string {
		if len(blocks) == 0 {
			return ""
		}
		return blocks[len(blocks)-1].kind
	}
	canNestCond := func() bool {
		return len(blocks) == 0 || (len(blocks) == 1 && blocks[0].kind == "layer")
	}

	emitRule := func(sel string, decls []string) {
		if topKind() == "theme" {
			top := &blocks[len(blocks)-1]
			top.themeRules = append(top.themeRules, cssThemeRule{selector: sel, decls: decls})
			return
		}
		indent := strings.Repeat("  ", len(blocks))
		emittedSel := sel
		if topKind() != "keyframes" {
			emittedSel = scopeCSSSelector(sel, scope)
		}
		fmt.Fprintf(&out, "%s%s {\n", indent, emittedSel)
		for _, d := range decls {
			fmt.Fprintf(&out, "%s  %s\n", indent, d)
		}
		fmt.Fprintf(&out, "%s}\n", indent)
	}

	for idx := 1; idx < len(lines); idx++ {
		ln := lines[idx]
		line := ln.text
		switch state {
		case "header":
			fields := strings.Fields(line)
			if len(fields) != 3 || fields[0] != "export" || fields[1] != "stylesheet" || !isFariIdent(fields[2]) {
				return fail(ln.no, "expected 'export stylesheet <lower_snake_name>'")
			}
			res.Name = fields[2]
			state = "body"

		case "body":
			if line == "end" {
				if len(blocks) > 0 {
					fr := blocks[len(blocks)-1]
					blocks = blocks[:len(blocks)-1]
					if fr.rules == 0 {
						return fail(ln.no, "%s block requires a rule", fr.kind)
					}
					indent := strings.Repeat("  ", len(blocks))
					if fr.kind == "theme" {
						writeExtendedTheme(&out, indent, fr.name, scope, fr.themeRules)
					} else {
						fmt.Fprintf(&out, "%s}\n", indent)
					}
				} else {
					state = "done"
				}
				continue
			}

			if strings.HasPrefix(line, "layer ") {
				if len(blocks) != 0 {
					return fail(ln.no, "layer declaration must be at top level")
				}
				arg := strings.TrimSpace(strings.TrimPrefix(line, "layer "))
				if strings.HasPrefix(arg, "\"") {
					v, ok := decodeFariCSSString(arg)
					if !ok || !validCSSLayerName(v) {
						return fail(ln.no, "invalid layer name")
					}
					recordLayer(v)
					fmt.Fprintf(&out, "@layer %s {\n", v)
					blocks = append(blocks, blockFrame{kind: "layer", name: v})
					continue
				}
				parts := strings.Split(arg, ",")
				if len(parts) < 2 || len(parts) > 32 {
					return fail(ln.no, "invalid layer order statement")
				}
				var names []string
				dupCheck := map[string]bool{}
				for _, p := range parts {
					name := strings.TrimSpace(p)
					if !validCSSLayerName(name) || dupCheck[name] {
						return fail(ln.no, "invalid layer name %q in order list", name)
					}
					dupCheck[name] = true
					recordLayer(name)
					names = append(names, name)
				}
				fmt.Fprintf(&out, "@layer %s;\n", strings.Join(names, ", "))
				continue
			}

			if strings.HasPrefix(line, "property ") {
				if len(blocks) != 0 {
					return fail(ln.no, "property block must be at top level")
				}
				name, syn, hasSyn, ok := parseExtendedPropertyHeader(strings.TrimSpace(strings.TrimPrefix(line, "property ")))
				if !ok {
					return fail(ln.no, "invalid @property declaration")
				}
				curProp = &propSpec{name: name, syntax: syn, hasSyntax: hasSyn}
				state = "property"
				continue
			}

			if canNestCond() {
				if strings.HasPrefix(line, "media ") {
					v, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "media ")))
					if !ok || !validCSSMedia(v) {
						return fail(ln.no, "unsupported media condition")
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					fmt.Fprintf(&out, "%s@media %s {\n", strings.Repeat("  ", len(blocks)), v)
					blocks = append(blocks, blockFrame{kind: "media"})
					continue
				}
				if strings.HasPrefix(line, "container ") {
					v, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "container ")))
					if !ok || !validCSSContainer(v) {
						return fail(ln.no, "unsupported container condition")
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					fmt.Fprintf(&out, "%s@container %s {\n", strings.Repeat("  ", len(blocks)), v)
					blocks = append(blocks, blockFrame{kind: "container"})
					continue
				}
				if strings.HasPrefix(line, "theme ") {
					raw := strings.TrimSpace(strings.TrimPrefix(line, "theme "))
					v := raw
					if strings.HasPrefix(raw, "\"") {
						var ok bool
						v, ok = decodeFariCSSString(raw)
						if !ok {
							return fail(ln.no, "invalid theme string")
						}
					}
					if v != "dark" && v != "light" {
						return fail(ln.no, "unsupported theme %q", v)
					}
					if len(blocks) > 0 {
						blocks[len(blocks)-1].rules++
					}
					recordTheme(v)
					blocks = append(blocks, blockFrame{kind: "theme", name: v})
					continue
				}
			}

			if len(blocks) == 0 && strings.HasPrefix(line, "keyframes ") {
				v, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "keyframes ")))
				if !ok || !validCSSKeyframeName(v) {
					return fail(ln.no, "invalid keyframes name")
				}
				fmt.Fprintf(&out, "@keyframes %s {\n", v)
				blocks = append(blocks, blockFrame{kind: "keyframes", name: v})
				continue
			}

			if topKind() == "keyframes" {
				if !strings.HasPrefix(line, "stop ") {
					return fail(ln.no, "expected stop or end inside keyframes")
				}
				sel, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "stop ")))
				if !ok || !validCSSKeyframeSelector(sel) {
					return fail(ln.no, "invalid keyframe stop %q", sel)
				}
				res.Rules++
				if res.Rules > MaxCSSRules {
					return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "too many CSS rules")
				}
				blocks[len(blocks)-1].rules++
				curRule = &activeRule{selector: sel, seen: map[string]bool{}}
				pendingNests = nil
				state = "rule"
				continue
			}

			if !strings.HasPrefix(line, "rule ") {
				return fail(ln.no, "expected rule, layer, property, theme, media, container, keyframes, or end")
			}
			sel, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "rule ")))
			if !ok || !validCSSSelector(sel) {
				return fail(ln.no, "invalid CSS selector %q", sel)
			}
			res.Rules++
			if res.Rules > MaxCSSRules {
				return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "too many CSS rules")
			}
			if len(blocks) > 0 {
				blocks[len(blocks)-1].rules++
			}
			curRule = &activeRule{selector: sel, seen: map[string]bool{}}
			pendingNests = nil
			state = "rule"

		case "property":
			if line == "end" {
				if !curProp.hasSyntax || !curProp.hasInherits {
					return fail(ln.no, "property block requires syntax and inherits")
				}
				if curProp.syntax != "*" && !curProp.hasInitial {
					return fail(ln.no, "property block requires initial_value when syntax is not '*'")
				}
				if curProp.hasInitial && curProp.syntax != "*" && strings.Contains(strings.ToLower(curProp.initialValue), "var(") {
					return fail(ln.no, "property initial_value must not reference var() when syntax is not '*'")
				}
				res.Rules++
				res.Declarations += 2
				if curProp.hasInitial {
					res.Declarations++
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
				continue
			}
			lhs, rhs, ok := strings.Cut(line, "=")
			if !ok {
				return fail(ln.no, "expected property descriptor")
			}
			lhs = strings.TrimSpace(lhs)
			rhs = strings.TrimSpace(rhs)
			switch lhs {
			case "syntax":
				v, ok := decodeFariCSSString(rhs)
				if curProp.hasSyntax || !ok || !validCSSPropertySyntax(v) {
					return fail(ln.no, "invalid @property syntax")
				}
				curProp.syntax = v
				curProp.hasSyntax = true
			case "inherits":
				v := rhs
				if strings.HasPrefix(rhs, "\"") {
					var ok bool
					v, ok = decodeFariCSSString(rhs)
					if !ok {
						return fail(ln.no, "invalid @property inherits")
					}
				}
				if curProp.hasInherits || (v != "true" && v != "false") {
					return fail(ln.no, "invalid @property inherits")
				}
				curProp.inherits = v
				curProp.hasInherits = true
			case "initial_value":
				v, ok := decodeFariCSSString(rhs)
				if curProp.hasInitial || !ok || !validCSSValue(v) {
					return fail(ln.no, "invalid @property initial_value")
				}
				curProp.initialValue = v
				curProp.hasInitial = true
			default:
				return fail(ln.no, "unsupported @property descriptor %q", lhs)
			}

		case "rule":
			if line == "end" {
				if len(curRule.decls) == 0 && len(pendingNests) == 0 {
					return fail(ln.no, "rule requires a declaration")
				}
				if len(curRule.decls) > 0 {
					emitRule(curRule.selector, curRule.decls)
				}
				for _, nr := range pendingNests {
					emitRule(nr.selector, nr.decls)
				}
				curRule = nil
				pendingNests = nil
				state = "body"
				continue
			}
			if strings.HasPrefix(line, "nest ") {
				if topKind() == "keyframes" {
					return fail(ln.no, "nest is forbidden inside keyframes")
				}
				childSel, ok := decodeFariCSSString(strings.TrimSpace(strings.TrimPrefix(line, "nest ")))
				if !ok {
					return fail(ln.no, "invalid nest selector string")
				}
				sp := ir.Span{File: sf.Name, Start: ir.Pos{Line: ln.no, Col: 1}}
				flatSel, err := flattenNestedSelector(curRule.selector, childSel, sp)
				if err != nil {
					return nil, err
				}
				res.Rules++
				if res.Rules > MaxCSSRules {
					return nil, ir.NewDiag(ir.ErrLimit, sp, "too many CSS rules")
				}
				curNest = &activeRule{selector: flatSel, seen: map[string]bool{}}
				state = "nest"
				continue
			}
			decl, propKey, err := parseFariCSSDecl(line, ln.no, sf.Name)
			if err != nil {
				return nil, err
			}
			if curRule.seen[propKey] {
				return fail(ln.no, "duplicate CSS property %q", propKey)
			}
			curRule.seen[propKey] = true
			curRule.decls = append(curRule.decls, decl)
			res.Declarations++
			if res.Declarations > MaxCSSDeclarations {
				return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "too many CSS declarations")
			}

		case "nest":
			if line == "end" {
				if len(curNest.decls) == 0 {
					return fail(ln.no, "nested rule requires a declaration")
				}
				pendingNests = append(pendingNests, *curNest)
				curNest = nil
				state = "rule"
				continue
			}
			if strings.HasPrefix(line, "nest ") {
				return fail(ln.no, "nesting depth > 1 is forbidden")
			}
			decl, propKey, err := parseFariCSSDecl(line, ln.no, sf.Name)
			if err != nil {
				return nil, err
			}
			if curNest.seen[propKey] {
				return fail(ln.no, "duplicate CSS property %q", propKey)
			}
			curNest.seen[propKey] = true
			curNest.decls = append(curNest.decls, decl)
			res.Declarations++
			if res.Declarations > MaxCSSDeclarations {
				return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "too many CSS declarations")
			}

		default:
			return fail(ln.no, "unexpected content after stylesheet end")
		}
		if out.Len() > MaxCSSOutputBytes {
			return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "CSS output exceeds size limit")
		}
	}

	if state != "done" || res.Rules == 0 {
		return fail(len(rawLines), "incomplete stylesheet or no rules")
	}

	if opts.ReducedMotionSupport && !strings.Contains(out.String(), "prefers-reduced-motion: reduce") {
		target := "*"
		if scope != "" {
			target = fmt.Sprintf(`[data-fari-scope="%s"], [data-fari-scope="%s"] *`, scope, scope)
		}
		out.WriteString("@media (prefers-reduced-motion: reduce) {\n")
		fmt.Fprintf(&out, "  %s {\n", target)
		out.WriteString("    animation-duration: 0.01ms !important;\n")
		out.WriteString("    transition-duration: 0.01ms !important;\n")
		out.WriteString("    scroll-behavior: auto !important;\n")
		out.WriteString("  }\n")
		out.WriteString("}\n")
		res.Rules++
		res.Declarations += 3
	}

	res.CSS = out.Bytes()
	res.SHA256 = sha256Hex(res.CSS)
	return res, nil
}

func writeExtendedTheme(out *bytes.Buffer, indent, theme, scope string, rules []cssThemeRule) {
	opp := "light"
	if theme == "light" {
		opp = "dark"
	}
	fmt.Fprintf(out, "%s@media (prefers-color-scheme: %s) {\n", indent, theme)
	for _, r := range rules {
		sel := scopeThemeSel(r.selector, theme, opp, true)
		if scope != "" {
			sel = scopeCSSSelector(sel, scope)
		}
		fmt.Fprintf(out, "%s  %s {\n", indent, sel)
		for _, d := range r.decls {
			fmt.Fprintf(out, "%s    %s\n", indent, d)
		}
		fmt.Fprintf(out, "%s  }\n", indent)
	}
	fmt.Fprintf(out, "%s}\n", indent)
	for _, r := range rules {
		sel := scopeThemeSel(r.selector, theme, opp, false)
		if scope != "" {
			sel = scopeCSSSelector(sel, scope)
		}
		fmt.Fprintf(out, "%s%s {\n", indent, sel)
		for _, d := range r.decls {
			fmt.Fprintf(out, "%s  %s\n", indent, d)
		}
		fmt.Fprintf(out, "%s}\n", indent)
	}
}

func scopeThemeSel(selector, theme, opp string, isMedia bool) string {
	items := splitCSSSelectorList(selector)
	out := make([]string, len(items))
	for i, item := range items {
		pref := classifyScopeSelPrefix(item)
		if isMedia {
			switch pref {
			case "PrefixRoot":
				out[i] = fmt.Sprintf(`:root:not([data-theme="%s"])%s`, opp, item[5:])
			case "PrefixHTML":
				out[i] = fmt.Sprintf(`html:not([data-theme="%s"])%s`, opp, item[4:])
			default:
				out[i] = fmt.Sprintf(`:root:not([data-theme="%s"]) %s`, opp, item)
			}
		} else {
			switch pref {
			case "PrefixRoot":
				out[i] = fmt.Sprintf(`:root[data-theme="%s"]%s`, theme, item[5:])
			case "PrefixHTML":
				out[i] = fmt.Sprintf(`html[data-theme="%s"]%s`, theme, item[4:])
			default:
				out[i] = fmt.Sprintf(`[data-theme="%s"] %s`, theme, item)
			}
		}
	}
	return strings.Join(out, ", ")
}

func parseFariCSSDecl(line string, lineNo int, file string) (string, string, error) {
	sp := ir.Span{File: file, Start: ir.Pos{Line: lineNo, Col: 1}}
	isToken := false
	rest := line
	if strings.HasPrefix(rest, "token ") {
		isToken = true
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "token "))
	}
	lhs, rhs, ok := strings.Cut(rest, "=")
	if !ok {
		return "", "", ir.NewDiag(ir.ErrSyntax, sp, "expected CSS declaration 'name = \"value\"'")
	}
	lhs = strings.TrimSpace(lhs)
	rhs = strings.TrimSpace(rhs)
	if !isFariIdent(lhs) {
		return "", "", ir.NewDiag(ir.ErrSyntax, sp, "invalid CSS declaration identifier %q", lhs)
	}
	important := false
	if !isToken && strings.HasSuffix(rhs, " important") {
		important = true
		rhs = strings.TrimSpace(strings.TrimSuffix(rhs, " important"))
	}
	val, ok := decodeFariCSSString(rhs)
	if !ok || !validCSSValue(val) {
		return "", "", ir.NewDiag(ir.ErrSyntax, sp, "invalid or unsafe CSS value in %q", line)
	}
	var propName string
	if isToken {
		propName = "--" + strings.ReplaceAll(lhs, "_", "-")
	} else {
		var okProp bool
		propName, okProp = normalizeCSSProperty(lhs)
		if !okProp {
			return "", "", ir.NewDiag(ir.ErrSyntax, sp, "unsupported CSS property %q", lhs)
		}
	}
	if important {
		return fmt.Sprintf("%s: %s !important;", propName, val), propName, nil
	}
	return fmt.Sprintf("%s: %s;", propName, val), propName, nil
}

// decodeFariCSSString decodes a double-quoted Fari stylesheet string literal,
// supporting direct printable UTF-8 runes as well as \", \uXXXX, and \UXXXXXXXX.
func decodeFariCSSString(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	s := raw[1 : len(raw)-1]
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == '"' || c == '\n' || c == '\r' {
			return "", false
		}
		if c == '\\' {
			if i+1 >= len(s) {
				return "", false
			}
			switch s[i+1] {
			case '"':
				b.WriteByte('"')
				i += 2
			case 'u', 'U':
				digits := 4
				if s[i+1] == 'U' {
					digits = 8
				}
				if i+2+digits > len(s) {
					return "", false
				}
				r, ok := parseCSSHexEscape(s[i+2 : i+2+digits])
				if !ok {
					return "", false
				}
				b.WriteRune(r)
				i += 2 + digits
			default:
				return "", false
			}
			continue
		}
		if c < 0x80 {
			if c < 0x20 || c == 0x7f {
				return "", false
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || !isSafePrintableUTF8(r) {
			return "", false
		}
		b.WriteRune(r)
		i += size
	}
	return b.String(), true
}

func parseCSSHexEscape(s string) (rune, bool) {
	if len(s) == 0 || len(s) > 8 || !utf8.ValidString(s) {
		return 0, false
	}
	res, err := cssw5.TryParseCssHexEscape(s)
	if err != nil || !res.Ok {
		return 0, false
	}
	r := rune(res.Code)
	if !unicode.IsPrint(r) {
		return 0, false
	}
	return r, true
}

func stripLineComment(s string) string {
	if len(s) <= 4096 && utf8.ValidString(s) {
		res, err := cssw5.TryFindCssLineComment(s)
		if err == nil {
			if res.Found {
				return strings.TrimSpace(s[:res.Pos])
			}
			return s
		}
	}
	inStr := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && inStr {
			i++
			continue
		}
		if s[i] == '"' {
			inStr = !inStr
			continue
		}
		if !inStr && s[i] == '#' {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func validCSSLayerName(s string) bool {
	if len(s) == 0 || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssLayerName(s)
	return err == nil && ok
}

func isCSSWideKw(s string) bool {
	if len(s) == 0 || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryIsCssWideKw(s)
	return err == nil && ok
}

func validCSSKeyframeName(s string) bool {
	if len(s) == 0 || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssKeyframeName(s)
	return err == nil && ok
}

func validCSSKeyframeSelector(s string) bool {
	if len(s) == 0 || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	if len(s) <= 1024 {
		ok, err := cssw5.TryValidCssKeyframeSelector(s)
		return err == nil && ok
	}
	parts := strings.Split(s, ",")
	if len(parts) > 32 {
		return false
	}
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if len(part) == 0 || len(part) > 1024 {
			return false
		}
		ok, err := cssw5.TryValidCssKeyframeSelector(part)
		if err != nil || !ok {
			return false
		}
	}
	return true
}

func validCSSPropertySyntax(s string) bool {
	if len(s) == 0 || len(s) > 256 || !utf8.ValidString(s) {
		return false
	}
	ok, err := cssw5.TryValidCssPropertySyntax(s)
	return err == nil && ok
}

func parseExtendedPropertyHeader(rest string) (name, syn string, hasSyn, ok bool) {
	if rest == "" {
		return "", "", false, false
	}
	var tail string
	if rest[0] == '"' {
		end := strings.IndexByte(rest[1:], '"')
		if end < 0 {
			return "", "", false, false
		}
		var decOK bool
		name, decOK = decodeFariCSSString(rest[:end+2])
		if !decOK {
			return "", "", false, false
		}
		tail = strings.TrimSpace(rest[end+2:])
	} else {
		n, t, _ := strings.Cut(rest, " ")
		name = n
		tail = strings.TrimSpace(t)
	}
	if !isCSSCustomProp(name) {
		return "", "", false, false
	}
	if tail == "" {
		return name, "", false, true
	}
	if strings.HasPrefix(tail, "\"") {
		v, decOK := decodeFariCSSString(tail)
		if !decOK || !validCSSPropertySyntax(v) {
			return "", "", false, false
		}
		return name, v, true, true
	}
	if !validCSSPropertySyntax(tail) {
		return "", "", false, false
	}
	return name, tail, true, true
}
