package assess

import (
	"regexp"
	"strings"
)

// Exact 204 standard + 5 vendor CSS properties from wire/fari4/stylesheet/compile.go.
var faricCSSAllowedProps = func() map[string]bool {
	m := make(map[string]bool, 215)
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
		-webkit-appearance -webkit-backdrop-filter -webkit-box-orient -webkit-font-smoothing -webkit-line-clamp
	`) {
		m[s] = true
	}
	return m
}()

var (
	cssPropDeclRe     = regexp.MustCompile(`^\s*([a-zA-Z_-][a-zA-Z0-9_-]*)\s*:`)
	cssURLRe          = regexp.MustCompile(`(?i)url\(\s*(['"]?)([^'")]+)['"]?\s*\)`)
	cssAttrCaseRe     = regexp.MustCompile(`\[[^\]]+\s+[iIsS]\]`)
	cssNthOfRe        = regexp.MustCompile(`:nth-(?:last-)?(?:child|of-type)\([^)]*\bof\b`)
	cssShadowPseudoRe = regexp.MustCompile(`:(?:host|slotted|part)\b`)

	htmlOnEventRe   = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	htmlTagOpenRe   = regexp.MustCompile(`(?i)<(script|style|form|table|dialog|svg|iframe|textarea|canvas|template)\b`)
	htmlGoTmplDefRe = regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"`)

	jsFuncDeclRe    = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:(async)\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	jsClassDeclRe   = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	jsConstArrowRe  = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:(async)\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`)
	jsConstFnRe     = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:(async)\s+)?function\b`)
	jsTSInterfaceRe = regexp.MustCompile(`^(?:export\s+)?(?:interface|type|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	jsRawArithRe    = regexp.MustCompile(`(?:[A-Za-z0-9_$\])]\s*(?:\+|-|\*|%)\s*[A-Za-z0-9_$([+-])|(?:\+=|-=|\*=|/=|%=)`)
	jsFloatLitRe    = regexp.MustCompile(`\b[0-9]+\.[0-9]+\b`)
	jsImportFromRe  = regexp.MustCompile(`\bfrom\s+['"]([^'"]+)['"]`)
	jsRequireRe     = regexp.MustCompile(`\brequire\(\s*['"]([^'"]+)['"]\s*\)`)
)

// --- CSS Analyzer ---

func analyzeCSSFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	lines := f.lines
	if len(lines) == 0 {
		finalizeFileFromSymbols(&fa)
		return fa
	}

	type cssBlock struct {
		name      string
		kind      string
		startLine int
		endLine   int
		isAtRule  bool
	}

	var blocks []cssBlock
	depth := 0
	inComment := false
	inQuote := byte(0)
	curStart := 0
	curHeader := ""
	ruleCount := 0
	declCount := 0

	for i, raw := range lines {
		ln := i + 1
		var clean strings.Builder
		for j := 0; j < len(raw); j++ {
			ch := raw[j]
			if inComment {
				if ch == '*' && j+1 < len(raw) && raw[j+1] == '/' {
					inComment = false
					j++
				}
				continue
			}
			if inQuote != 0 {
				clean.WriteByte(ch)
				if ch == '\\' && j+1 < len(raw) {
					j++
					if j < len(raw) {
						clean.WriteByte(raw[j])
					}
					continue
				}
				if ch == inQuote {
					inQuote = 0
				}
				continue
			}
			if ch == '/' && j+1 < len(raw) && raw[j+1] == '*' {
				inComment = true
				j++
				continue
			}
			if ch == '"' || ch == '\'' {
				inQuote = ch
				clean.WriteByte(ch)
				continue
			}
			clean.WriteByte(ch)
		}
		c := clean.String()
		trim := strings.TrimSpace(c)
		if trim == "" {
			continue
		}

		// Top-level statement like @import ...;
		if depth == 0 && strings.HasPrefix(trim, "@") && strings.HasSuffix(trim, ";") && !strings.Contains(trim, "{") {
			blocks = append(blocks, cssBlock{
				name: truncateString(trim, 64), kind: "at_rule",
				startLine: ln, endLine: ln, isAtRule: true,
			})
			continue
		}

		if depth == 0 && curStart == 0 {
			curStart = ln
			curHeader = trim
		} else if depth == 0 && curStart > 0 && curHeader == "" {
			curHeader = trim
		}

		prevDepth := depth
		for j := 0; j < len(c); j++ {
			switch c[j] {
			case '{':
				if depth == 0 {
					ruleCount++
					if curStart == 0 {
						curStart = ln
					}
				}
				depth++
			case '}':
				if depth > 0 {
					depth--
				}
				if depth == 0 && curStart > 0 {
					name := strings.TrimSpace(strings.Split(curHeader, "{")[0])
					if name == "" {
						name = "<rule>"
					}
					kind := "rule"
					isAt := false
					if strings.HasPrefix(name, "@") {
						kind = "at_rule"
						isAt = true
					}
					blocks = append(blocks, cssBlock{
						name: truncateString(name, 64), kind: kind,
						startLine: curStart, endLine: ln, isAtRule: isAt,
					})
					curStart = 0
					curHeader = ""
				}
			case ';':
				if depth > 0 {
					declCount++
				}
			}
		}
		if prevDepth == 0 && depth > 0 && curHeader == "" {
			curHeader = trim
		}
	}
	if curStart > 0 {
		name := strings.TrimSpace(strings.Split(curHeader, "{")[0])
		if name == "" {
			name = "<rule>"
		}
		blocks = append(blocks, cssBlock{
			name: truncateString(name, 64), kind: "rule",
			startLine: curStart, endLine: len(lines),
		})
	}

	if len(blocks) == 0 {
		blocks = append(blocks, cssBlock{
			name: "<stylesheet>", kind: "module",
			startLine: 1, endLine: len(lines),
		})
	}

	overLimit := len(f.data) > (1<<20) || ruleCount > 4096 || declCount > 32768
	skipBlockers := shouldSkipBlockerScan(f)

	for idx, b := range blocks {
		sym := SymbolAssessment{
			Name: b.name, Kind: b.kind,
			StartLine: b.startLine, EndLine: b.endLine,
			Lines: b.endLine - b.startLine + 1,
		}
		if !skipBlockers {
			scanCSSLineRange(lines, b.startLine, b.endLine, b.isAtRule, &sym.BlockerSpans)
			if idx == 0 && overLimit {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag: "f5_0_stylesheet_limit", StartLine: b.startLine, EndLine: b.endLine,
					Phase: PhaseP5, Detail: "exceeds faric css 1MiB / 4096 rules / 32768 decls cap",
				})
			}
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = append(fa.Symbols, sym)
	}
	finalizeFileFromSymbols(&fa)
	return fa
}

func scanCSSLineRange(lines []string, startLine, endLine int, isAtRule bool, out *[]BlockerSpan) {
	braceDepth := 0
	for ln := startLine; ln <= endLine && ln <= len(lines); ln++ {
		raw := lines[ln-1]
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "/*") {
			continue
		}
		if strings.HasPrefix(trim, "@import") {
			*out = append(*out, BlockerSpan{
				Tag: "host_external_css", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "@import external stylesheet dependency",
			})
		} else if strings.HasPrefix(trim, "@font-face") {
			*out = append(*out, BlockerSpan{
				Tag: "host_external_css", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "@font-face custom font asset",
			})
		} else if strings.HasPrefix(trim, "@supports") {
			*out = append(*out, BlockerSpan{
				Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "@supports conditional rule requires P5 extended CSS",
			})
		}

		if cssShadowPseudoRe.MatchString(trim) {
			*out = append(*out, BlockerSpan{
				Tag: "host_shadow_dom", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Shadow DOM selector (:host/::slotted/::part)",
			})
		}
		if cssAttrCaseRe.MatchString(trim) || cssNthOfRe.MatchString(trim) {
			*out = append(*out, BlockerSpan{
				Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "extended CSS selector requires P5",
			})
		}
		if braceDepth > 0 && (strings.Contains(trim, "&") || (!isAtRule && braceDepth >= 2 && strings.Contains(trim, "{"))) {
			*out = append(*out, BlockerSpan{
				Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "CSS nesting requires P5 extended CSS",
			})
		}
		for _, m := range cssURLRe.FindAllStringSubmatch(trim, -1) {
			u := strings.TrimSpace(m[2])
			low := strings.ToLower(u)
			if strings.HasPrefix(low, "data:image/svg+xml") {
				*out = append(*out, BlockerSpan{
					Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
					Phase: PhaseP5, Detail: "inline SVG data URI requires P5 or asset extraction",
				})
			} else if strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "http:") || strings.HasPrefix(low, "https:") {
				*out = append(*out, BlockerSpan{
					Tag: "host_external_css", StartLine: ln, EndLine: ln,
					Phase: PhaseNativeHost, NativeHost: true,
					Detail: "external or binary data: URL in CSS",
				})
			}
		}

		// Property check inside rule declarations.
		if braceDepth > 0 {
			if pm := cssPropDeclRe.FindStringSubmatch(trim); pm != nil {
				prop := strings.ToLower(pm[1])
				if !strings.HasPrefix(prop, "--") && !faricCSSAllowedProps[prop] {
					*out = append(*out, BlockerSpan{
						Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
						Phase: PhaseP5, Detail: "CSS property " + prop + " outside Fari 5.0 allowlist",
					})
				}
			}
		}

		if hasNonASCIIInQuotes(trim) {
			*out = append(*out, BlockerSpan{
				Tag: "p5_extended_css", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "non-ASCII inside CSS quoted string",
			})
		}

		for j := 0; j < len(raw); j++ {
			if raw[j] == '{' {
				braceDepth++
			} else if raw[j] == '}' && braceDepth > 0 {
				braceDepth--
			}
		}
	}
}

func hasNonASCIIInQuotes(s string) bool {
	inQ := byte(0)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQ == 0 {
			if ch == '"' || ch == '\'' {
				inQ = ch
			}
			continue
		}
		if ch == '\\' {
			i++
			continue
		}
		if ch == inQ {
			inQ = 0
			continue
		}
		if ch >= 0x80 {
			return true
		}
	}
	return false
}

// --- HTML Analyzer ---

func analyzeHTMLFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	lines := f.lines
	if len(lines) == 0 {
		finalizeFileFromSymbols(&fa)
		return fa
	}

	type htmlBlock struct {
		name      string
		kind      string
		startLine int
		endLine   int
	}
	var blocks []htmlBlock

	for i := 0; i < len(lines); i++ {
		ln := i + 1
		trim := strings.TrimSpace(lines[i])
		if trim == "" {
			continue
		}
		if gm := htmlGoTmplDefRe.FindStringSubmatch(trim); gm != nil {
			endLn := findHTMLTemplateEnd(lines, i)
			blocks = append(blocks, htmlBlock{
				name: gm[1], kind: "template", startLine: ln, endLine: endLn,
			})
			i = endLn - 1
			continue
		}
		if tm := htmlTagOpenRe.FindStringSubmatch(trim); tm != nil {
			tag := strings.ToLower(tm[1])
			endLn := findHTMLTagEnd(lines, i, tag)
			blocks = append(blocks, htmlBlock{
				name: "<" + tag + ">", kind: "element", startLine: ln, endLine: endLn,
			})
			i = endLn - 1
		}
	}

	if len(blocks) == 0 {
		blocks = append(blocks, htmlBlock{
			name: "<document>", kind: "module", startLine: 1, endLine: len(lines),
		})
	}

	skipHTMLBlockers := shouldSkipBlockerScan(f)
	for _, b := range blocks {
		sym := SymbolAssessment{
			Name: b.name, Kind: b.kind,
			StartLine: b.startLine, EndLine: b.endLine,
			Lines: b.endLine - b.startLine + 1,
		}
		if !skipHTMLBlockers {
			scanHTMLLineRange(lines, b.startLine, b.endLine, b.name, &sym.BlockerSpans)
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = append(fa.Symbols, sym)
	}
	finalizeFileFromSymbols(&fa)
	return fa
}

func findHTMLTemplateEnd(lines []string, startIdx int) int {
	depth := 0
	for j := startIdx; j < len(lines); j++ {
		s := lines[j]
		if strings.Contains(s, "{{define") || strings.Contains(s, "{{- define") ||
			strings.Contains(s, "{{if") || strings.Contains(s, "{{- if") ||
			strings.Contains(s, "{{range") || strings.Contains(s, "{{- range") ||
			strings.Contains(s, "{{with") || strings.Contains(s, "{{- with") {
			depth++
		}
		if strings.Contains(s, "{{end") || strings.Contains(s, "{{- end") {
			depth--
			if depth <= 0 {
				return j + 1
			}
		}
	}
	return len(lines)
}

func findHTMLTagEnd(lines []string, startIdx int, tag string) int {
	openTok := "<" + tag
	closeTok := "</" + tag + ">"
	depth := 0
	for j := startIdx; j < len(lines); j++ {
		low := strings.ToLower(lines[j])
		depth += strings.Count(low, openTok)
		depth -= strings.Count(low, closeTok)
		if depth <= 0 {
			return j + 1
		}
	}
	return len(lines)
}

func scanHTMLLineRange(lines []string, startLine, endLine int, blockName string, out *[]BlockerSpan) {
	inScript := strings.EqualFold(blockName, "<script>")
	for ln := startLine; ln <= endLine && ln <= len(lines); ln++ {
		raw := lines[ln-1]
		low := strings.ToLower(raw)
		if strings.Contains(low, "<script") {
			inScript = true
			if strings.Contains(low, `id="__fari_state"`) || strings.Contains(low, `type="application/json"`) {
				// Serialized JSON state script generated by faric hydrate.
			} else if strings.Contains(low, "src=") {
				*out = append(*out, BlockerSpan{
					Tag: "host_inline_script", StartLine: ln, EndLine: ln,
					Phase: PhaseNativeHost, NativeHost: true,
					Detail: "external <script src=...> asset",
				})
			} else {
				*out = append(*out, BlockerSpan{
					Tag: "host_inline_script", StartLine: ln, EndLine: ln,
					Phase: PhaseNativeHost, NativeHost: true,
					Detail: "inline <script> violates strict script-src 'none'",
				})
			}
		}
		if strings.Contains(low, "</script>") {
			inScript = false
		}
		if htmlOnEventRe.MatchString(raw) {
			*out = append(*out, BlockerSpan{
				Tag: "p5_reactive_ui", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "inline DOM event handler requires P5 interactive event dispatch",
			})
		}
		if strings.Contains(low, "<iframe") {
			*out = append(*out, BlockerSpan{
				Tag: "host_external_embed", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "<iframe> external embed",
			})
		}
		if strings.Contains(low, "<table") || strings.Contains(low, "<dialog") || strings.Contains(low, "<textarea") {
			*out = append(*out, BlockerSpan{
				Tag: "p5_table_dialog_forms", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "table/dialog/textarea unified in P5 full-stack UI",
			})
		}
		if strings.Contains(low, "<canvas") {
			*out = append(*out, BlockerSpan{
				Tag: "p5_svg_canvas", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "interactive canvas surface in P5",
			})
		}
		if inScript && (strings.Contains(raw, "EventSource") || strings.Contains(raw, "WebSocket")) {
			*out = append(*out, BlockerSpan{
				Tag: "p5_stream_channel", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "SSE/WebSocket stream channel modeled in P5",
			})
		}
	}
}

// --- JS / TS Analyzer ---

func analyzeJSOrTSFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	lines := f.lines
	if len(lines) == 0 {
		finalizeFileFromSymbols(&fa)
		return fa
	}

	codeLines, importedPkgs := stripJSCommentsStringsAndCollectImports(lines)

	type jsBlock struct {
		name      string
		kind      string
		startLine int
		endLine   int
		isAsync   bool
	}
	var blocks []jsBlock
	depth := 0
	for i := 0; i < len(lines); i++ {
		code := codeLines[i]
		trim := strings.TrimSpace(code)
		if depth == 0 && trim != "" {
			ln := i + 1
			if m := jsFuncDeclRe.FindStringSubmatch(trim); m != nil {
				endLn := findJSBraceBlockEnd(codeLines, i)
				blocks = append(blocks, jsBlock{
					name: m[2], kind: "func", startLine: ln, endLine: endLn, isAsync: m[1] == "async",
				})
				i = endLn - 1
				continue
			}
			if m := jsClassDeclRe.FindStringSubmatch(trim); m != nil {
				endLn := findJSBraceBlockEnd(codeLines, i)
				blocks = append(blocks, jsBlock{
					name: m[1], kind: "class", startLine: ln, endLine: endLn,
				})
				i = endLn - 1
				continue
			}
			if m := jsConstArrowRe.FindStringSubmatch(trim); m != nil {
				endLn := ln
				if strings.Contains(trim, "{") {
					endLn = findJSBraceBlockEnd(codeLines, i)
				}
				blocks = append(blocks, jsBlock{
					name: m[1], kind: "func", startLine: ln, endLine: endLn, isAsync: m[2] == "async",
				})
				i = endLn - 1
				continue
			}
			if m := jsConstFnRe.FindStringSubmatch(trim); m != nil {
				endLn := findJSBraceBlockEnd(codeLines, i)
				blocks = append(blocks, jsBlock{
					name: m[1], kind: "func", startLine: ln, endLine: endLn, isAsync: m[2] == "async",
				})
				i = endLn - 1
				continue
			}
			if m := jsTSInterfaceRe.FindStringSubmatch(trim); m != nil {
				endLn := ln
				if strings.Contains(trim, "{") {
					endLn = findJSBraceBlockEnd(codeLines, i)
				}
				blocks = append(blocks, jsBlock{
					name: m[1], kind: "type", startLine: ln, endLine: endLn,
				})
				i = endLn - 1
				continue
			}
		}
		for j := 0; j < len(code); j++ {
			if code[j] == '{' {
				depth++
			} else if code[j] == '}' && depth > 0 {
				depth--
			}
		}
	}

	if len(blocks) == 0 {
		blocks = append(blocks, jsBlock{
			name: "<module>", kind: "module", startLine: 1, endLine: len(lines),
		})
	}

	isJSX := f.ext == ".jsx" || f.ext == ".tsx" || importedPkgs["react"] || importedPkgs["preact"] || importedPkgs["lit"]
	skipJSBlockers := shouldSkipBlockerScan(f)

	for _, b := range blocks {
		sym := SymbolAssessment{
			Name: b.name, Kind: b.kind,
			StartLine: b.startLine, EndLine: b.endLine,
			Lines: b.endLine - b.startLine + 1,
		}
		if !skipJSBlockers {
			scanJSLineRange(lines, codeLines, b.startLine, b.endLine, b.isAsync, isJSX, importedPkgs, &sym.BlockerSpans)
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = append(fa.Symbols, sym)
	}
	finalizeFileFromSymbols(&fa)
	return fa
}

func findJSBraceBlockEnd(codeLines []string, startIdx int) int {
	depth := 0
	seenBrace := false
	for j := startIdx; j < len(codeLines); j++ {
		c := codeLines[j]
		for k := 0; k < len(c); k++ {
			if c[k] == '{' {
				depth++
				seenBrace = true
			} else if c[k] == '}' && depth > 0 {
				depth--
				if seenBrace && depth == 0 {
					return j + 1
				}
			}
		}
		if !seenBrace && strings.HasSuffix(strings.TrimSpace(c), ";") {
			return j + 1
		}
	}
	return len(codeLines)
}

func stripJSCommentsStringsAndCollectImports(lines []string) ([]string, map[string]bool) {
	codeLines := make([]string, len(lines))
	imported := make(map[string]bool)

	inBlockComment := false
	inTemplate := false
	for i, line := range lines {
		for _, m := range jsImportFromRe.FindAllStringSubmatch(line, -1) {
			imported[m[1]] = true
		}
		for _, m := range jsRequireRe.FindAllStringSubmatch(line, -1) {
			imported[m[1]] = true
		}

		var out strings.Builder
		for j := 0; j < len(line); j++ {
			ch := line[j]
			if inBlockComment {
				if ch == '*' && j+1 < len(line) && line[j+1] == '/' {
					inBlockComment = false
					j++
				}
				continue
			}
			if inTemplate {
				if ch == '\\' && j+1 < len(line) {
					j++
					continue
				}
				if ch == '`' {
					inTemplate = false
					out.WriteByte('`')
				}
				continue
			}
			if ch == '/' && j+1 < len(line) {
				if line[j+1] == '/' {
					break
				}
				if line[j+1] == '*' {
					inBlockComment = true
					j++
					continue
				}
			}
			if ch == '"' || ch == '\'' {
				q := ch
				out.WriteByte(q)
				j++
				for j < len(line) {
					if line[j] == '\\' && j+1 < len(line) {
						j += 2
						continue
					}
					if line[j] == q {
						out.WriteByte(q)
						break
					}
					j++
				}
				continue
			}
			if ch == '`' {
				inTemplate = true
				out.WriteByte('`')
				continue
			}
			out.WriteByte(ch)
		}
		codeLines[i] = out.String()
	}
	return codeLines, imported
}

func scanJSLineRange(
	lines, codeLines []string,
	startLine, endLine int,
	isAsync, isJSX bool,
	imported map[string]bool,
	out *[]BlockerSpan,
) {
	if isAsync {
		*out = append(*out, BlockerSpan{
			Tag: "f5_0_async_effects", StartLine: startLine, EndLine: endLine,
			Phase: PhaseP2, Detail: "async function requires P2 effect continuation",
		})
	}
	if isJSX && (imported["react"] || imported["preact"] || imported["lit"]) {
		*out = append(*out, BlockerSpan{
			Tag: "host_framework_ui", StartLine: startLine, EndLine: endLine,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: "React/Preact/Lit framework UI",
		})
	}

	for ln := startLine; ln <= endLine && ln <= len(codeLines); ln++ {
		c := codeLines[ln-1]
		trim := strings.TrimSpace(c)
		if trim == "" || strings.HasPrefix(trim, "import ") || strings.HasPrefix(trim, "export ") && strings.Contains(trim, " from ") {
			continue
		}

		// Native Host Responsibilities
		if containsAny(c, ".innerHTML", ".outerHTML", "document.write(", "eval(", "new Function(", "customElements.define(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_dom_unsafe", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "direct unsafe DOM mutation / eval",
			})
		}
		if containsAny(c, "process.env", "process.exit(", "child_process", "fs.", "Deno.", "Bun.") ||
			imported["fs"] || imported["node:fs"] || imported["node:child_process"] || imported["child_process"] || imported["node:http"] {
			if containsAny(c, "fs.", "readFile", "writeFile", "spawn(", "execSync(", "process.env", "process.exit", "createServer(") {
				*out = append(*out, BlockerSpan{
					Tag: "host_node_io", StartLine: ln, EndLine: ln,
					Phase: PhaseNativeHost, NativeHost: true,
					Detail: "Node/Deno/Bun filesystem or process IO",
				})
			}
		}
		if containsAny(c, "AudioContext", "webkitAudioContext", "SharedArrayBuffer", "getContext(\"webgl", "getContext('webgl") {
			*out = append(*out, BlockerSpan{
				Tag: "host_webgl_audio", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "WebGL / WebAudio / SharedArrayBuffer host API",
			})
		}
		if containsAny(c, "Date.now(", "performance.now(", "Math.random(", "crypto.getRandomValues(", "setInterval(", "setTimeout(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_clock_rng", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "live browser/runtime clock, timer, or RNG",
			})
		}
		if imported["node:test"] && containsAny(c, "describe(", "it(", "test(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_test_harness", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "JS test harness",
			})
		}

		// P1-P5 Unlockable Features
		if jsRawArithRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "f5_0_raw_arith", StartLine: ln, EndLine: ln,
				Phase: PhaseP1, Detail: "raw JS arithmetic (+,-,*,%) rejected by F4 faric js",
			})
		}
		if containsAny(c, ".map(", ".filter(", ".reduce(", "Array.from(", "new Map(", "new Set(") {
			*out = append(*out, BlockerSpan{
				Tag: "f5_0_map_filter_zip", StartLine: ln, EndLine: ln,
				Phase: PhaseP1, Detail: "collection transform or runtime Map/Set requires P1",
			})
		}
		if jsFloatLitRe.MatchString(c) || strings.Contains(c, "Math.") {
			*out = append(*out, BlockerSpan{
				Tag: "f5_0_floats", StartLine: ln, EndLine: ln,
				Phase: PhaseP1, Detail: "floating-point arithmetic/Math requires P1 float profile",
			})
		}
		if containsAny(c, "new RegExp(", ".match(/", ".replace(/") {
			*out = append(*out, BlockerSpan{
				Tag: "f5_0_regex", StartLine: ln, EndLine: ln,
				Phase: PhaseP1, Detail: "regex requires P1 bounded pattern matching",
			})
		}
		if containsAny(c, "await ", "new Promise(") {
			*out = append(*out, BlockerSpan{
				Tag: "f5_0_async_effects", StartLine: ln, EndLine: ln,
				Phase: PhaseP2, Detail: "await/Promise continuation requires P2 typed effects",
			})
		}
		if containsAny(c, "EventSource", "new WebSocket(", "fetch(") {
			*out = append(*out, BlockerSpan{
				Tag: "p5_stream_channel", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "SSE/WebSocket/channel transport modeled in P5",
			})
		}
		if containsAny(c, "getContext('2d')", `getContext("2d")`, ".fillRect(", ".strokeRect(", ".beginPath(", ".lineTo(") {
			*out = append(*out, BlockerSpan{
				Tag: "p5_svg_canvas", StartLine: ln, EndLine: ln,
				Phase: PhaseP5, Detail: "2D canvas rendering modeled in P5",
			})
		}
	}
}
