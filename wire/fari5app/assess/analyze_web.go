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
