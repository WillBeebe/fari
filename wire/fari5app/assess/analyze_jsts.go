package assess

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

var (
	jsFuncDeclRe    = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:(async)\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	jsClassDeclRe   = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	jsConstHeaderRe = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	jsConstFnRe     = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:(async)\s+)?function\b`)
	jsTSInterfaceRe = regexp.MustCompile(`^(?:export\s+)?(?:interface|type|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	jsRawArithRe    = regexp.MustCompile(`(?:[A-Za-z0-9_$\])]\s*(?:\+|-|\*|%)\s*[A-Za-z0-9_$([+-])|(?:\+=|-=|\*=|/=|%=)`)
	jsFloatLitRe    = regexp.MustCompile(`\b[0-9]+\.[0-9]+\b`)
	jsTryCatchRe    = regexp.MustCompile(`\b(?:try\s*\{|catch\s*\(|throw\b)`)
	jsExtendsRe     = regexp.MustCompile(`\bclass\s+[A-Za-z_$][A-Za-z0-9_$]*\s+extends\b`)
)

type jsImportedBinding struct {
	ident string
	pkg   string
}

// --- JS / TS Analyzer ---

func analyzeJSOrTSFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	lines := f.lines
	if len(lines) == 0 {
		finalizeFileFromSymbols(&fa)
		return fa
	}

	codeLines, importedPkgs, importedBindings, inlineReqs := stripJSCommentsStringsAndCollectImports(lines)

	type jsBlock struct {
		name        string
		kind        string
		startLine   int
		endLine     int
		isAsync     bool
		isGenerated bool
	}
	extractBlocks := func(startLine, endLine int, fallbackName, fallbackKind string, isGen bool) []jsBlock {
		var out []jsBlock
		if startLine < 1 {
			startLine = 1
		}
		if endLine > len(lines) {
			endLine = len(lines)
		}
		if startLine > endLine {
			return nil
		}
		clampEnd := func(ln int) int {
			if ln > endLine {
				return endLine
			}
			return ln
		}
		depth := 0
		for i := startLine - 1; i < endLine; i++ {
			code := codeLines[i]
			trim := strings.TrimSpace(code)
			if depth == 0 && trim != "" {
				ln := i + 1
				if m := jsFuncDeclRe.FindStringSubmatch(trim); m != nil {
					endLn := clampEnd(findJSFuncBlockEnd(codeLines, i))
					out = append(out, jsBlock{
						name: m[2], kind: "func", startLine: ln, endLine: endLn, isAsync: m[1] == "async", isGenerated: isGen,
					})
					i = endLn - 1
					continue
				}
				if m := jsClassDeclRe.FindStringSubmatch(trim); m != nil {
					endLn := clampEnd(findJSBraceBlockEnd(codeLines, i))
					out = append(out, jsBlock{
						name: m[1], kind: "class", startLine: ln, endLine: endLn, isGenerated: isGen,
					})
					i = endLn - 1
					continue
				}
				if name, isAsync, arrowPos, ok := matchJSConstArrow(code); ok {
					endLn := clampEnd(findJSArrowBlockEnd(codeLines, i, arrowPos))
					out = append(out, jsBlock{
						name: name, kind: "func", startLine: ln, endLine: endLn, isAsync: isAsync, isGenerated: isGen,
					})
					i = endLn - 1
					continue
				}
				if m := jsConstFnRe.FindStringSubmatch(trim); m != nil {
					endLn := clampEnd(findJSFuncBlockEnd(codeLines, i))
					out = append(out, jsBlock{
						name: m[1], kind: "func", startLine: ln, endLine: endLn, isAsync: m[2] == "async", isGenerated: isGen,
					})
					i = endLn - 1
					continue
				}
				if m := jsTSInterfaceRe.FindStringSubmatch(trim); m != nil {
					endLn := ln
					if strings.Contains(trim, "{") {
						endLn = clampEnd(findJSBraceBlockEnd(codeLines, i))
					}
					out = append(out, jsBlock{
						name: m[1], kind: "type", startLine: ln, endLine: endLn, isGenerated: isGen,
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
		if len(out) == 0 {
			out = append(out, jsBlock{
				name: fallbackName, kind: fallbackKind, startLine: startLine, endLine: endLine, isGenerated: isGen,
			})
		}
		return out
	}

	var blocks []jsBlock
	if f.hasMixed && len(f.mixedRegs) > 0 {
		for _, reg := range f.mixedRegs {
			if reg.Kind == "generated" {
				blocks = append(blocks, extractBlocks(reg.StartLine, reg.EndLine, "<generated>", "module", true)...)
			} else {
				blocks = append(blocks, extractBlocks(reg.StartLine, reg.EndLine, "<module>", "module", false)...)
			}
		}
	} else {
		blocks = extractBlocks(1, len(lines), "<module>", "module", false)
	}

	isJSX := f.ext == ".jsx" || f.ext == ".tsx" || importedPkgs["react"] || importedPkgs["preact"] || importedPkgs["lit"]
	skipJSBlockers := shouldSkipBlockerScan(f)

	for _, b := range blocks {
		sym := SymbolAssessment{
			Name: b.name, Kind: b.kind,
			StartLine: b.startLine, EndLine: b.endLine,
			Lines: b.endLine - b.startLine + 1,
		}
		if !skipJSBlockers && !b.isGenerated {
			scanJSLineRange(lines, codeLines, b.startLine, b.endLine, b.isAsync, isJSX, importedPkgs, importedBindings, inlineReqs, &sym.BlockerSpans)
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = append(fa.Symbols, sym)
	}
	finalizeFileFromSymbols(&fa)
	return fa
}

func findJSBraceBlockEnd(codeLines []string, startIdx int) int {
	return findJSBraceBlockEndFrom(codeLines, startIdx, 0)
}

func findJSBraceBlockEndFrom(codeLines []string, startIdx, startCol int) int {
	depth := 0
	seenBrace := false
	for j := startIdx; j < len(codeLines); j++ {
		c := codeLines[j]
		col := 0
		if j == startIdx {
			col = startCol
		}
		for k := col; k < len(c); k++ {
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
		if !seenBrace && strings.HasSuffix(strings.TrimSpace(c[col:]), ";") {
			return j + 1
		}
	}
	return len(codeLines)
}

// findJSFuncBlockEnd locates the end line of a JS/TS function declaration or
// expression, skipping balanced parameter lists (...) (including destructured
// object parameters such as `function compile(model, {keep = 850} = {}) {`)
// and optional inline TypeScript object return types before matching the body.
func findJSFuncBlockEnd(codeLines []string, startIdx int) int {
	parenDepth := 0
	seenParen := false
	paramsLine := startIdx
	paramsCol := 0
	for j := startIdx; j < len(codeLines); j++ {
		c := codeLines[j]
		for k := 0; k < len(c); k++ {
			switch c[k] {
			case '(':
				parenDepth++
				seenParen = true
			case ')':
				if parenDepth > 0 {
					parenDepth--
					if seenParen && parenDepth == 0 {
						paramsLine = j
						paramsCol = k + 1
						goto foundParamsEnd
					}
				}
			}
		}
	}
	return findJSBraceBlockEnd(codeLines, startIdx)

foundParamsEnd:
	sawColon := false
	for j := paramsLine; j < len(codeLines); j++ {
		c := codeLines[j]
		col := 0
		if j == paramsLine {
			col = paramsCol
		}
		for k := col; k < len(c); k++ {
			ch := c[k]
			if ch == ' ' || ch == '\t' {
				continue
			}
			if ch == ';' {
				return j + 1
			}
			if ch == ':' {
				sawColon = true
				continue
			}
			if ch == '{' {
				if sawColon {
					endL, endC, closed := skipBalancedJSDelims(codeLines, j, k, '{', '}')
					if closed {
						if nextCh, nl, nc, ok := nextNonSpaceJSChar(codeLines, endL, endC); ok && nextCh == '{' {
							return findJSBraceBlockEndFrom(codeLines, nl, nc)
						}
					}
				}
				return findJSBraceBlockEndFrom(codeLines, j, k)
			}
		}
	}
	return findJSBraceBlockEndFrom(codeLines, paramsLine, paramsCol)
}

func skipBalancedJSDelims(codeLines []string, startLine, startCol int, openCh, closeCh byte) (int, int, bool) {
	depth := 0
	for j := startLine; j < len(codeLines); j++ {
		c := codeLines[j]
		col := 0
		if j == startLine {
			col = startCol
		}
		for k := col; k < len(c); k++ {
			if c[k] == openCh {
				depth++
			} else if c[k] == closeCh {
				depth--
				if depth == 0 {
					return j, k + 1, true
				}
			}
		}
	}
	return len(codeLines) - 1, len(codeLines[len(codeLines)-1]), false
}

func nextNonSpaceJSChar(codeLines []string, startLine, startCol int) (byte, int, int, bool) {
	for j := startLine; j < len(codeLines); j++ {
		c := codeLines[j]
		col := 0
		if j == startLine {
			col = startCol
		}
		for k := col; k < len(c); k++ {
			if c[k] != ' ' && c[k] != '\t' && c[k] != '\r' {
				return c[k], j, k, true
			}
		}
	}
	return 0, 0, 0, false
}

// matchJSConstArrow detects `const/let/var name [: Type] = [async] (params) [: Ret] => ...`
// or `const/let/var name = [async] ident => ...`, handling destructured parameters
// and nested parens/braces cleanly, returning the byte index immediately after `=>`.
func matchJSConstArrow(code string) (name string, isAsync bool, afterArrow int, ok bool) {
	trim := strings.TrimSpace(code)
	lead := len(code) - len(strings.TrimLeft(code, " \t"))
	m := jsConstHeaderRe.FindStringSubmatchIndex(trim)
	if m == nil {
		return "", false, 0, false
	}
	name = trim[m[2]:m[3]]
	pos := m[1]
	pDepth, bDepth, aDepth := 0, 0, 0
	eqPos := -1
	for pos < len(trim) {
		ch := trim[pos]
		switch ch {
		case '(':
			pDepth++
		case ')':
			if pDepth > 0 {
				pDepth--
			}
		case '{':
			bDepth++
		case '}':
			if bDepth > 0 {
				bDepth--
			}
		case '<':
			aDepth++
		case '>':
			if aDepth > 0 {
				aDepth--
			}
		case '=':
			if pDepth == 0 && bDepth == 0 && aDepth == 0 {
				if pos+1 < len(trim) && (trim[pos+1] == '=' || trim[pos+1] == '>') {
					pos += 2
					continue
				}
				eqPos = pos
			}
		}
		if eqPos >= 0 {
			break
		}
		pos++
	}
	if eqPos < 0 {
		return "", false, 0, false
	}
	i := eqPos + 1
	for i < len(trim) && (trim[i] == ' ' || trim[i] == '\t') {
		i++
	}
	if strings.HasPrefix(trim[i:], "async") && i+5 < len(trim) && !isIdentChar(trim[i+5]) {
		isAsync = true
		i += 5
		for i < len(trim) && (trim[i] == ' ' || trim[i] == '\t') {
			i++
		}
	}
	if i >= len(trim) {
		return "", false, 0, false
	}
	if trim[i] == '(' {
		depth := 0
		for i < len(trim) {
			if trim[i] == '(' {
				depth++
			} else if trim[i] == ')' {
				depth--
				if depth == 0 {
					i++
					break
				}
			}
			i++
		}
		if depth != 0 {
			return "", false, 0, false
		}
	} else if isIdentChar(trim[i]) && !(trim[i] >= '0' && trim[i] <= '9') {
		for i < len(trim) && isIdentChar(trim[i]) {
			i++
		}
	} else {
		return "", false, 0, false
	}
	for i < len(trim) && (trim[i] == ' ' || trim[i] == '\t') {
		i++
	}
	if i < len(trim) && trim[i] == ':' {
		i++
		pd, bd, ad := 0, 0, 0
		for i < len(trim) {
			if pd == 0 && bd == 0 && ad == 0 && i+1 < len(trim) && trim[i] == '=' && trim[i+1] == '>' {
				break
			}
			switch trim[i] {
			case '(':
				pd++
			case ')':
				if pd > 0 {
					pd--
				}
			case '{':
				bd++
			case '}':
				if bd > 0 {
					bd--
				}
			case '<':
				ad++
			case '>':
				if ad > 0 {
					ad--
				}
			}
			i++
		}
	}
	for i < len(trim) && (trim[i] == ' ' || trim[i] == '\t') {
		i++
	}
	if i+1 < len(trim) && trim[i] == '=' && trim[i+1] == '>' {
		return name, isAsync, lead + i + 2, true
	}
	return "", false, 0, false
}

func findJSArrowBlockEnd(codeLines []string, startIdx, afterArrowCol int) int {
	ch, nl, nc, ok := nextNonSpaceJSChar(codeLines, startIdx, afterArrowCol)
	if !ok {
		return startIdx + 1
	}
	if ch == '{' {
		return findJSBraceBlockEndFrom(codeLines, nl, nc)
	}
	c := codeLines[startIdx]
	pDepth, brkDepth, bDepth := 0, 0, 0
	for k := afterArrowCol; k < len(c); k++ {
		switch c[k] {
		case '(':
			pDepth++
		case ')':
			if pDepth > 0 {
				pDepth--
			}
		case '[':
			brkDepth++
		case ']':
			if brkDepth > 0 {
				brkDepth--
			}
		case '{':
			bDepth++
		case '}':
			if bDepth > 0 {
				bDepth--
			}
		}
	}
	if pDepth == 0 && brkDepth == 0 && bDepth == 0 {
		return startIdx + 1
	}
	for j := startIdx + 1; j < len(codeLines); j++ {
		line := codeLines[j]
		for k := 0; k < len(line); k++ {
			switch line[k] {
			case '(':
				pDepth++
			case ')':
				if pDepth > 0 {
					pDepth--
				}
			case '[':
				brkDepth++
			case ']':
				if brkDepth > 0 {
					brkDepth--
				}
			case '{':
				bDepth++
			case '}':
				if bDepth > 0 {
					bDepth--
				}
			}
		}
		if pDepth == 0 && brkDepth == 0 && bDepth == 0 {
			return j + 1
		}
	}
	return len(codeLines)
}

type jsTokKind uint8

const (
	jsTokIdent jsTokKind = iota
	jsTokString
	jsTokPunct
)

type jsTok struct {
	kind jsTokKind
	text string
	line int // 1-based
}

func stripJSCommentsStringsAndCollectImports(lines []string) ([]string, map[string]bool, []jsImportedBinding, map[int][]string) {
	codeLines := make([]string, len(lines))
	imported := make(map[string]bool)
	importedSyms := make(map[string]string)
	inlineReqs := make(map[int][]string)

	var toks []jsTok
	inBlockComment := false
	inTemplate := false
	for i, line := range lines {
		ln := i + 1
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
				startStr := j
				for j < len(line) {
					if line[j] == '\\' && j+1 < len(line) {
						j += 2
						continue
					}
					if line[j] == q {
						toks = append(toks, jsTok{kind: jsTokString, text: line[startStr:j], line: ln})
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
				toks = append(toks, jsTok{kind: jsTokPunct, text: "`", line: ln})
				continue
			}
			out.WriteByte(ch)
			if isIdentChar(ch) && !(ch >= '0' && ch <= '9') {
				startID := j
				for j+1 < len(line) && isIdentChar(line[j+1]) {
					j++
					out.WriteByte(line[j])
				}
				toks = append(toks, jsTok{kind: jsTokIdent, text: line[startID : j+1], line: ln})
				continue
			}
			if ch != ' ' && ch != '\t' && ch != '\r' {
				toks = append(toks, jsTok{kind: jsTokPunct, text: string(ch), line: ln})
			}
		}
		codeLines[i] = out.String()
	}

	collectJSImportsFromTokens(toks, imported, importedSyms, inlineReqs)
	bindings := make([]jsImportedBinding, 0, len(importedSyms))
	for ident, pkg := range importedSyms {
		bindings = append(bindings, jsImportedBinding{ident: ident, pkg: pkg})
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].ident != bindings[j].ident {
			return bindings[i].ident < bindings[j].ident
		}
		return bindings[i].pkg < bindings[j].pkg
	})
	return codeLines, imported, bindings, inlineReqs
}

func collectJSImportsFromTokens(toks []jsTok, imported map[string]bool, importedSyms map[string]string, inlineReqs map[int][]string) {
	n := len(toks)
	for i := 0; i < n; i++ {
		t := toks[i]
		if t.kind == jsTokIdent && t.text == "import" {
			if i+1 < n && toks[i+1].kind == jsTokPunct && toks[i+1].text == "(" {
				if i+3 < n && toks[i+2].kind == jsTokString && toks[i+3].kind == jsTokPunct && toks[i+3].text == ")" {
					pkg := toks[i+2].text
					imported[pkg] = true
					inlineReqs[t.line] = append(inlineReqs[t.line], pkg)
				}
				continue
			}
			j := i + 1
			if j < n && toks[j].kind == jsTokIdent && toks[j].text == "type" {
				j++
			}
			if j < n && toks[j].kind == jsTokString {
				imported[toks[j].text] = true
				i = j
				continue
			}
			fromIdx := -1
			for k := j; k < n && k < j+256; k++ {
				if toks[k].kind == jsTokIdent && toks[k].text == "from" && k+1 < n && toks[k+1].kind == jsTokString {
					fromIdx = k
					break
				}
				if toks[k].kind == jsTokPunct && toks[k].text == ";" {
					break
				}
			}
			if fromIdx > 0 {
				pkg := toks[fromIdx+1].text
				imported[pkg] = true
				for _, sym := range parseESMBindingTokens(toks[j:fromIdx]) {
					importedSyms[sym] = pkg
				}
				i = fromIdx + 1
				continue
			}
		}

		if t.kind == jsTokIdent && t.text == "from" && i+1 < n && toks[i+1].kind == jsTokString {
			imported[toks[i+1].text] = true
		}

		if t.kind == jsTokIdent && t.text == "require" &&
			i+3 < n && toks[i+1].kind == jsTokPunct && toks[i+1].text == "(" &&
			toks[i+2].kind == jsTokString &&
			toks[i+3].kind == jsTokPunct && toks[i+3].text == ")" {
			pkg := toks[i+2].text
			imported[pkg] = true

			bound := false
			if i >= 2 && toks[i-1].kind == jsTokPunct && toks[i-1].text == "=" {
				if !(toks[i-2].kind == jsTokPunct && (toks[i-2].text == "=" || toks[i-2].text == "!" || toks[i-2].text == "<" || toks[i-2].text == ">")) {
					lhs := extractCJSRequireLHSBindings(toks, i-2)
					if len(lhs) > 0 {
						bound = true
						for _, sym := range lhs {
							importedSyms[sym] = pkg
						}
					}
				}
			}
			hasDirectCall := i+4 < n && toks[i+4].kind == jsTokPunct && toks[i+4].text == "("
			hasChainedCall := i+6 < n &&
				toks[i+4].kind == jsTokPunct && toks[i+4].text == "." &&
				toks[i+5].kind == jsTokIdent &&
				toks[i+6].kind == jsTokPunct && toks[i+6].text == "("
			if !bound || hasDirectCall || hasChainedCall {
				inlineReqs[t.line] = append(inlineReqs[t.line], pkg)
			}
			i += 3
		}
	}
}

func parseESMBindingTokens(slice []jsTok) []string {
	var out []string
	for i := 0; i < len(slice); i++ {
		t := slice[i]
		if t.kind == jsTokPunct && t.text == "*" {
			if i+2 < len(slice) && slice[i+1].kind == jsTokIdent && slice[i+1].text == "as" && slice[i+2].kind == jsTokIdent {
				out = append(out, slice[i+2].text)
				i += 2
			}
			continue
		}
		if t.kind == jsTokPunct && t.text == "{" {
			end := i + 1
			for end < len(slice) && !(slice[end].kind == jsTokPunct && slice[end].text == "}") {
				end++
			}
			out = append(out, parseESMNamedList(slice[i+1:end])...)
			i = end
			continue
		}
		if t.kind == jsTokIdent && t.text != "type" {
			out = append(out, t.text)
		}
	}
	return out
}

func parseESMNamedList(slice []jsTok) []string {
	var out []string
	i := 0
	for i < len(slice) {
		if slice[i].kind == jsTokPunct && slice[i].text == "," {
			i++
			continue
		}
		if slice[i].kind == jsTokIdent && slice[i].text == "type" && i+1 < len(slice) && slice[i+1].kind == jsTokIdent {
			i++
		}
		if slice[i].kind == jsTokIdent {
			local := slice[i].text
			if i+2 < len(slice) && slice[i+1].kind == jsTokIdent && slice[i+1].text == "as" && slice[i+2].kind == jsTokIdent {
				local = slice[i+2].text
				i += 3
			} else {
				i++
			}
			out = append(out, local)
			continue
		}
		i++
	}
	return out
}

func extractCJSRequireLHSBindings(toks []jsTok, endIdx int) []string {
	if endIdx < 0 {
		return nil
	}
	last := toks[endIdx]
	if last.kind == jsTokIdent {
		return []string{last.text}
	}
	if last.kind == jsTokPunct && (last.text == "}" || last.text == "]") {
		openCh := "{"
		if last.text == "]" {
			openCh = "["
		}
		depth := 0
		startIdx := -1
		for k := endIdx; k >= 0; k-- {
			if toks[k].kind == jsTokPunct {
				if toks[k].text == last.text {
					depth++
				} else if toks[k].text == openCh {
					depth--
					if depth == 0 {
						startIdx = k
						break
					}
				}
			}
		}
		if startIdx >= 0 {
			if openCh == "{" {
				return parseJSObjectPatternBindings(toks[startIdx+1 : endIdx])
			}
			return parseJSArrayPatternBindings(toks[startIdx+1 : endIdx])
		}
	}
	return nil
}

func parseJSObjectPatternBindings(slice []jsTok) []string {
	var out []string
	i := 0
	for i < len(slice) {
		if slice[i].kind == jsTokPunct && slice[i].text == "," {
			i++
			continue
		}
		if i+3 < len(slice) && slice[i].kind == jsTokPunct && slice[i].text == "." &&
			slice[i+1].kind == jsTokPunct && slice[i+1].text == "." &&
			slice[i+2].kind == jsTokPunct && slice[i+2].text == "." &&
			slice[i+3].kind == jsTokIdent {
			out = append(out, slice[i+3].text)
			i += 4
			continue
		}
		if slice[i].kind != jsTokIdent && slice[i].kind != jsTokString {
			i++
			continue
		}
		keyTok := slice[i]
		i++
		if i < len(slice) && slice[i].kind == jsTokPunct && slice[i].text == ":" {
			i++
			if i < len(slice) {
				if slice[i].kind == jsTokIdent {
					out = append(out, slice[i].text)
					i++
				} else if slice[i].kind == jsTokPunct && (slice[i].text == "{" || slice[i].text == "[") {
					end := findMatchingJSTok(slice, i)
					if slice[i].text == "{" {
						out = append(out, parseJSObjectPatternBindings(slice[i+1:end])...)
					} else {
						out = append(out, parseJSArrayPatternBindings(slice[i+1:end])...)
					}
					i = end + 1
				}
			}
		} else if keyTok.kind == jsTokIdent {
			out = append(out, keyTok.text)
		}
		i = skipJSDefaultInitializer(slice, i)
	}
	return out
}

func parseJSArrayPatternBindings(slice []jsTok) []string {
	var out []string
	i := 0
	for i < len(slice) {
		if slice[i].kind == jsTokPunct && slice[i].text == "," {
			i++
			continue
		}
		if slice[i].kind == jsTokIdent {
			out = append(out, slice[i].text)
			i++
		} else if slice[i].kind == jsTokPunct && (slice[i].text == "{" || slice[i].text == "[") {
			end := findMatchingJSTok(slice, i)
			if slice[i].text == "{" {
				out = append(out, parseJSObjectPatternBindings(slice[i+1:end])...)
			} else {
				out = append(out, parseJSArrayPatternBindings(slice[i+1:end])...)
			}
			i = end + 1
		} else {
			i++
			continue
		}
		i = skipJSDefaultInitializer(slice, i)
	}
	return out
}

func skipJSDefaultInitializer(slice []jsTok, i int) int {
	if i >= len(slice) || slice[i].kind != jsTokPunct || slice[i].text != "=" {
		return i
	}
	i++
	depth := 0
	for i < len(slice) {
		if slice[i].kind == jsTokPunct {
			switch slice[i].text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ",":
				if depth == 0 {
					return i
				}
			}
		}
		i++
	}
	return i
}

func findMatchingJSTok(slice []jsTok, openIdx int) int {
	openCh := slice[openIdx].text
	closeCh := "}"
	if openCh == "[" {
		closeCh = "]"
	}
	depth := 0
	for k := openIdx; k < len(slice); k++ {
		if slice[k].kind == jsTokPunct {
			if slice[k].text == openCh {
				depth++
			} else if slice[k].text == closeCh {
				depth--
				if depth == 0 {
					return k
				}
			}
		}
	}
	return len(slice) - 1
}

func classifyJSImportedPackage(pkg string, ln int) (BlockerSpan, bool) {
	if len(pkg) > 512 || !utf8.ValidString(pkg) {
		if strings.HasPrefix(pkg, "./") || strings.HasPrefix(pkg, "../") {
			return BlockerSpan{}, false
		}
		isNode := strings.HasPrefix(pkg, "node:")
		core := strings.TrimPrefix(pkg, "node:")
		root := strings.Split(core, "/")[0]
		if root != "" && len(root) <= 64 && utf8.ValidString(root) && (isNode || (root != "react" && root != "preact" && root != "lit")) {
			probe := root
			if isNode {
				probe = "node:" + root
			}
			res, err := assessw5.TryClassifyJsImportedPackage(probe)
			if err != nil {
				panic(fmt.Sprintf("assessw5.TryClassifyJsImportedPackage: %v", err))
			}
			if res.Ok {
				return jsImportOutToSpan(res.Val, pkg, ln)
			}
		}
		detail := "unassessed JS/TS package import: " + pkg
		if isNode {
			detail = "unmodeled Node built-in import: " + pkg
		}
		return BlockerSpan{Tag: "unknown_external_dep", StartLine: ln, EndLine: ln, Phase: PhaseUnknown, Unknown: true, Detail: detail}, true
	}
	res, err := assessw5.TryClassifyJsImportedPackage(pkg)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryClassifyJsImportedPackage: %v", err))
	}
	if !res.Ok {
		panic("assessw5.TryClassifyJsImportedPackage returned Err")
	}
	return jsImportOutToSpan(res.Val, pkg, ln)
}

var jsDetailTmpl = map[string][2]string{
	"js_assert":       {"node:assert throws AssertionError; requires Result conversion (", ")"},
	"js_crypto":       {"Node crypto host API: ", ""},
	"js_fs":           {"Node filesystem host API: ", ""},
	"js_net":          {"Node network/HTTP host API: ", ""},
	"js_proc":         {"Node OS/process/worker host API: ", ""},
	"js_test":         {"Node test harness: ", ""},
	"js_node_unknown": {"unmodeled Node built-in import: ", ""},
}

func jsImportOutToSpan(out assessw5.ImportClassOut, pkg string, ln int) (BlockerSpan, bool) {
	if !out.Matched {
		return BlockerSpan{}, false
	}
	detail := "unassessed JS/TS package import: " + pkg
	if tmpl, ok := jsDetailTmpl[out.DetailKind]; ok {
		detail = tmpl[0] + pkg + tmpl[1]
	}
	return BlockerSpan{
		Tag: out.Tag, StartLine: ln, EndLine: ln, Phase: Phase(out.Phase),
		NativeHost: out.NativeHost, BlockedInApp: out.BlockedInApp, Unknown: out.Unknown, Detail: detail,
	}, true
}

func scanJSLineRange(
	lines, codeLines []string,
	startLine, endLine int,
	isAsync, isJSX bool,
	imported map[string]bool,
	importedBindings []jsImportedBinding,
	inlineReqs map[int][]string,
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

		if containsAny(c, ".innerHTML", ".outerHTML", "document.write(", "eval(", "new Function(", "customElements.define(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_dom_unsafe", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "direct unsafe DOM mutation / eval",
			})
		} else if containsAny(c, "window.", "document.", "localStorage", "sessionStorage", "navigator.") {
			*out = append(*out, BlockerSpan{
				Tag: "host_dom_browser", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "browser DOM/storage host API",
			})
		}
		if jsTryCatchRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_exceptions", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "try/catch/throw requires Result conversion",
			})
		}
		if jsExtendsRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_inheritance", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "JS/TS class inheritance",
			})
		}
		matchedImportHost := false
		for _, b := range importedBindings {
			if hasIdentCallOrAttr(c, b.ident) {
				if span, matched := classifyJSImportedPackage(b.pkg, ln); matched {
					*out = append(*out, span)
					if span.NativeHost {
						matchedImportHost = true
					}
				}
			}
		}
		for _, pkg := range inlineReqs[ln] {
			if span, matched := classifyJSImportedPackage(pkg, ln); matched {
				*out = append(*out, span)
				if span.NativeHost {
					matchedImportHost = true
				}
			}
		}
		if !matchedImportHost && (containsAny(c, "process.env", "process.exit(", "child_process", "fs.", "Deno.", "Bun.") ||
			imported["fs"] || imported["node:fs"] || imported["node:child_process"] || imported["child_process"] || imported["node:http"]) {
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
