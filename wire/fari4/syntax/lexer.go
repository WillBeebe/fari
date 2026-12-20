package syntax

import (
	"bytes"
	"strconv"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

var keywords = map[string]spec.TokenKind{
	"fari":      spec.TokFari,
	"import":    spec.TokImport,
	"export":    spec.TokExport,
	"type":      spec.TokType,
	"opaque":    spec.TokOpaque,
	"record":    spec.TokRecord,
	"choice":    spec.TokChoice,
	"protocol":  spec.TokProtocol,
	"roles":     spec.TokRoles,
	"terminal":  spec.TokTerminal,
	"deadline":  spec.TokDeadline,
	"refrain":   spec.TokRefrain,
	"decision":  spec.TokDecision,
	"input":     spec.TokInput,
	"derives":   spec.TokDerives,
	"where":     spec.TokWhere,
	"depth":     spec.TokDepth,
	"returns":   spec.TokReturns,
	"end":       spec.TokEnd,
	"exists":    spec.TokExists,
	"fn":        spec.TokFn,
	"once":      spec.TokOnce,
	"match":     spec.TokMatch,
	"if":        spec.TokIf,
	"then":      spec.TokThen,
	"else":      spec.TokElse,
	"return":    spec.TokReturn,
	"break":     spec.TokBreak,
	"repeat":    spec.TokRepeat,
	"encore":    spec.TokEncore,
	"recourse":  spec.TokRecourse,
	"as":        spec.TokAs,
	"using":     spec.TokUsing,
	"scope":     spec.TokScope,
	"by":        spec.TokBy,
	"in":        spec.TokIn,
	"try":       spec.TokTry,
	"pack":      spec.TokPack,
	"open":      spec.TokOpen,
	"let":       spec.TokLet,
	"expect":    spec.TokExpect,
	"serve":     spec.TokServe,
	"grant":     spec.TokGrant,
	"deny":      spec.TokDeny,
	"defer":     spec.TokDefer,
	"escalate":  spec.TokEscalate,
	"because":   spec.TokBecause,
	"prefer":    spec.TokPrefer,
	"rest":      spec.TokRest,
	"true":      spec.TokTrue,
	"false":     spec.TokFalse,
	"and":       spec.TokAnd,
	"or":        spec.TokOr,
	"not":       spec.TokNot,
	"of":        spec.TokOf,
	"contains":  spec.TokContains,
	"set":       spec.TokSet,
	"phrases":   spec.TokPhrases,
	"pool":      spec.TokPool,
	"threads":   spec.TokThreads,
	"actor":     spec.TokActor,
	"spawn":     spec.TokSpawn,
	"when":      spec.TokWhen,
	"host":      spec.TokHost,
	"send":      spec.TokSend,
	"await":     spec.TokAwait,
	"all":       spec.TokAll,
	"any":       spec.TokAny,
	"count":     spec.TokCount,
	"tally":     spec.TokTally,
	"quorum":    spec.TokQuorum,
	"majority":  spec.TokMajority,
	"unanimity": spec.TokUnanimity,
	"veto":      spec.TokVeto,
	"previous":  spec.TokPrevious,
	"remember":  spec.TokRemember,
	"recalled":  spec.TokRecalled,
	"fail":      spec.TokFail,
	"mod":       spec.TokMod,
	"with":      spec.TokWith,
	"move":      spec.TokMove,
}

var frameKinds = map[string]bool{
	"say":     true,
	"part":    true,
	"end":     true,
	"cancel":  true,
	"which":   true,
	"clarify": true,
	"echo":    true,
	"refer":   true,
	"teach":   true,
}

var unitSuffixes = []string{
	"KiB", "MiB", "GiB", "ms",
	"s", "m", "h", "d", "k", "M", "G", "%",
}

type delimFrame struct {
	ch        byte // '(', '{', '['
	isPredArg bool // true for `(` of a named predicate inside `where`, e.g. Data(Vec<Int,N>)
}

type whereFrame struct {
	delimDepth int
	angleDepth int
}

// Lex tokenizes sf under prof, preserving exact Leading trivia on every token
// and trailing trivia on the final TokEOF so FormatLossless reconstructs the
// exact original source bytes.
func Lex(sf *spec.SourceFile, prof spec.Profile) ([]spec.Token, spec.DiagList) {
	var diags spec.DiagList
	if sf == nil {
		return []spec.Token{{Kind: spec.TokEOF}}, diags
	}
	src := sf.Bytes

	// Enforce UTF-8 and no-NUL before scanning.
	if nul := bytes.IndexByte(src, 0); nul >= 0 {
		diags.Add(spec.NewDiag(spec.ErrSyntax, sf.SpanOf(nul, nul+1), "source contains NUL byte"))
		return nil, diags
	}
	if !utf8.Valid(src) {
		diags.Add(spec.NewDiag(spec.ErrSyntax, sf.SpanOf(0, len(src)), "source is not valid UTF-8"))
		return nil, diags
	}

	// Enforce source byte ceiling.
	maxBytes := prof.Wire.SourceBytes
	if maxBytes > 0 && len(src) > maxBytes {
		diags.Add(spec.NewDiag(spec.ErrLimit, sf.SpanOf(maxBytes, len(src)),
			"source size %d exceeds limit %d bytes", len(src), maxBytes))
		return nil, diags
	}

	maxTokens := prof.MaxTokensPerFile
	if maxTokens <= 0 {
		maxTokens = spec.DefaultMaxTokensPerFile
	}

	var tokens []spec.Token
	pos := 0
	n := len(src)

	// Invariant: angleDepth equals the exact count of currently open type/effect
	// argument or parameter delimiters (`<` or `::<`).
	// Comparison `<` / `<=` / `>` / `>=` (including inside `where` predicates)
	// never alter angleDepth.
	angleDepth := 0
	var delimStack []delimFrame
	var whereStack []whereFrame
	var angleCache spacedAngleCache
	var prevKind, prevPrevKind spec.TokenKind
	sawNewline := false

	// inWhereComp reports whether the lexer is positioned inside a `where`
	// clause's arithmetic predicate region (as opposed to inside a named
	// predicate's type-argument parens like `Data(Vec<Int,N>)`).
	inWhereComp := func() bool {
		if len(whereStack) == 0 {
			return false
		}
		top := whereStack[len(whereStack)-1]
		for i := top.delimDepth; i < len(delimStack); i++ {
			if delimStack[i].isPredArg {
				return false
			}
		}
		return true
	}

	popWhereToDepth := func() {
		for len(whereStack) > 0 {
			top := whereStack[len(whereStack)-1]
			if len(delimStack) < top.delimDepth || angleDepth < top.angleDepth {
				whereStack = whereStack[:len(whereStack)-1]
				continue
			}
			break
		}
	}

	directlyInBrace := func() bool {
		return len(delimStack) > 0 && delimStack[len(delimStack)-1].ch == '{'
	}

	emit := func(tok spec.Token) bool {
		if len(tokens) >= maxTokens {
			diags.Add(spec.NewDiag(spec.ErrLimit, tok.Span,
				"token count exceeds limit %d", maxTokens))
			return false
		}
		tokens = append(tokens, tok)
		if tok.Kind == spec.TokNewline {
			sawNewline = true
			// A newline outside matched delimiters and angle brackets ends a
			// trailing refrain/decision `where` clause unless continued by `,`.
			if angleDepth == 0 && len(delimStack) == 0 && prevKind != spec.TokComma {
				whereStack = whereStack[:0]
			}
			return true
		}

		// Update `where` and delimiter stacks based on the emitted token.
		switch tok.Kind {
		case spec.TokWhere:
			whereStack = append(whereStack, whereFrame{
				delimDepth: len(delimStack),
				angleDepth: angleDepth,
			})
		case spec.TokDot:
			if inWhereComp() {
				whereStack = whereStack[:len(whereStack)-1]
			}
		case spec.TokDepth:
			if inWhereComp() {
				whereStack = whereStack[:len(whereStack)-1]
			}
		case spec.TokLParen:
			isPredArg := false
			if len(whereStack) > 0 && inWhereComp() &&
				(prevKind == spec.TokIdentUpper || prevKind == spec.TokIdentLower) {
				isPredArg = true
			}
			delimStack = append(delimStack, delimFrame{ch: '(', isPredArg: isPredArg})
		case spec.TokLBrace:
			delimStack = append(delimStack, delimFrame{ch: '{'})
		case spec.TokLBracket:
			delimStack = append(delimStack, delimFrame{ch: '['})
		case spec.TokRParen, spec.TokRBrace, spec.TokRBracket:
			var want byte = ')'
			if tok.Kind == spec.TokRBrace {
				want = '}'
			} else if tok.Kind == spec.TokRBracket {
				want = ']'
			}
			open := byte('(')
			if want == '}' {
				open = '{'
			} else if want == ']' {
				open = '['
			}
			for i := len(delimStack) - 1; i >= 0; i-- {
				if delimStack[i].ch == open {
					delimStack = delimStack[:i]
					break
				}
			}
			popWhereToDepth()
		}

		prevPrevKind = prevKind
		prevKind = tok.Kind
		sawNewline = false
		return true
	}

	for pos < n {
		triviaStart := pos
		// Consume horizontal whitespace, \r, and `#` comments as Leading trivia.
		for pos < n {
			b := src[pos]
			if b == ' ' || b == '\t' || b == '\r' {
				pos++
				continue
			}
			if b == '#' {
				for pos < n && src[pos] != '\n' {
					pos++
				}
				continue
			}
			break
		}
		leading := string(src[triviaStart:pos])
		if pos >= n {
			// Trailing trivia before EOF.
			tokens = append(tokens, spec.Token{
				Kind:    spec.TokEOF,
				Leading: leading,
				Span:    sf.SpanOf(pos, pos),
			})
			return tokens, diags
		}

		start := pos
		b := src[pos]

		// Newline token.
		if b == '\n' {
			pos++
			if !emit(spec.Token{
				Kind:    spec.TokNewline,
				Raw:     "\n",
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  angleDepth > 0,
			}) {
				return tokens, diags
			}
			continue
		}

		// String literal (double-quoted printable ASCII).
		if b == '"' {
			pos++
			closed := false
			for pos < n {
				c := src[pos]
				if c == '\\' {
					if pos+1 >= n {
						pos++
						break
					}
					pos += 2
					continue
				}
				if c == '"' {
					pos++
					closed = true
					break
				}
				if c == '\n' || c == '\r' {
					break
				}
				if c < 0x20 || c > 0x7e {
					diags.Add(spec.NewDiag(spec.ErrSyntax, sf.SpanOf(pos, pos+1),
						"non-printable or non-ASCII byte 0x%02x in string literal", c))
				}
				pos++
			}
			if !closed {
				diags.Add(spec.NewDiag(spec.ErrSyntax, sf.SpanOf(start, pos), "unterminated string literal"))
			}
			if !emit(spec.Token{
				Kind:    spec.TokString,
				Raw:     string(src[start:pos]),
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  angleDepth > 0,
			}) {
				return tokens, diags
			}
			continue
		}

		// Integer literal with optional unit suffix.
		if isDigit(b) {
			for pos < n && isDigit(src[pos]) {
				pos++
			}
			suffix := ""
			for _, u := range unitSuffixes {
				if pos+len(u) <= n && string(src[pos:pos+len(u)]) == u {
					// For alphabetic suffixes, ensure not followed by another ident char.
					if u == "%" || pos+len(u) == n || !isIdentCont(src[pos+len(u)]) {
						suffix = u
						pos += len(u)
						break
					}
				}
			}
			if !emit(spec.Token{
				Kind:    spec.TokInt,
				Raw:     string(src[start:pos]),
				Leading: leading,
				Suffix:  suffix,
				Span:    sf.SpanOf(start, pos),
				InType:  angleDepth > 0,
			}) {
				return tokens, diags
			}
			continue
		}

		// Identifier or keyword or underscore.
		if isIdentStart(b) {
			for pos < n && isIdentCont(src[pos]) {
				pos++
			}
			raw := string(src[start:pos])
			if len(raw) > spec.DefaultMaxIdentLen {
				diags.Add(spec.NewDiag(spec.ErrLimit, sf.SpanOf(start, pos),
					"identifier %q length %d exceeds limit %d", raw, len(raw), spec.DefaultMaxIdentLen))
			}
			var kind spec.TokenKind
			if raw == "_" {
				kind = spec.TokUnderscore
			} else if kw, ok := keywords[raw]; ok {
				kind = kw
			} else if isUpper(raw[0]) {
				kind = spec.TokIdentUpper
			} else {
				kind = spec.TokIdentLower
			}
			if !emit(spec.Token{
				Kind:    kind,
				Raw:     raw,
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  angleDepth > 0,
			}) {
				return tokens, diags
			}
			continue
		}

		// Turbofish `::<`
		if b == ':' && pos+2 < n && src[pos+1] == ':' && src[pos+2] == '<' {
			pos += 3
			angleDepth++
			if !emit(spec.Token{
				Kind:    spec.TokTurbofish,
				Raw:     "::<",
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  true,
			}) {
				return tokens, diags
			}
			continue
		}

		// Angle bracket `<`: context-aware.
		if b == '<' {
			// `<=` is always the comparison operator, never a type-arg opener.
			if pos+1 < n && src[pos+1] == '=' {
				pos += 2
				if !emit(spec.Token{
					Kind:    spec.TokLtEq,
					Raw:     "<=",
					Leading: leading,
					Span:    sf.SpanOf(start, pos),
					InType:  angleDepth > 0 && !inWhereComp(),
				}) {
					return tokens, diags
				}
				continue
			}

			// Inside a `where` arithmetic comparison region, `<` is always comparison.
			whereComp := inWhereComp()
			enteringTypeArgs := false
			if !whereComp && !sawNewline {
				switch {
				case prevKind == spec.TokIdentUpper:
					// Tight `Text<32>` or already inside a type-arg list `Option<Vec <Int,N>>`.
					// With leading whitespace at angleDepth == 0, confirm it looks like `<...>`
					// so `if Trivial < Complex` is not mislexed as a type-arg opener.
					if len(leading) == 0 || angleDepth > 0 || angleCache.looksLikeSpacedTypeArgs(src, pos) {
						enteringTypeArgs = true
					}
				case prevKind == spec.TokIdentLower && prevPrevKind == spec.TokRefrain:
					// Generic refrain parameters: `refrain map_page<A: Data>`.
					enteringTypeArgs = true
				case directlyInBrace() && isLowerOrKeyword(prevKind) &&
					(prevPrevKind == spec.TokLBrace || prevPrevKind == spec.TokComma):
					// Effect index inside `{send<C>, read<Seat>, record<S>}`.
					enteringTypeArgs = true
				}
			}

			if enteringTypeArgs {
				pos++
				angleDepth++
				if !emit(spec.Token{
					Kind:    spec.TokLAngle,
					Raw:     "<",
					Leading: leading,
					Span:    sf.SpanOf(start, pos),
					InType:  true,
				}) {
					return tokens, diags
				}
				continue
			}

			// Outside type slots and `where` comparisons, check for `<00>`..`<63>` glyph
			// literals and `<say>`..`<teach>` frame kinds.
			if angleDepth == 0 && !whereComp {
				if pos+3 < n && isDigit(src[pos+1]) && isDigit(src[pos+2]) && src[pos+3] == '>' {
					v, err := strconv.Atoi(string(src[pos+1 : pos+3]))
					if err == nil && v >= 0 && v <= 63 {
						pos += 4
						if !emit(spec.Token{
							Kind:     spec.TokGlyph,
							Raw:      string(src[start:pos]),
							Leading:  leading,
							GlyphVal: uint16(v),
							Span:     sf.SpanOf(start, pos),
							InType:   false,
						}) {
							return tokens, diags
						}
						continue
					}
				}
				if fkEnd := matchFrameKind(src, pos); fkEnd > 0 {
					pos = fkEnd
					if !emit(spec.Token{
						Kind:    spec.TokFrameKind,
						Raw:     string(src[start:pos]),
						Leading: leading,
						Span:    sf.SpanOf(start, pos),
						InType:  false,
					}) {
						return tokens, diags
					}
					continue
				}
			}

			pos++
			if !emit(spec.Token{
				Kind:    spec.TokLAngle,
				Raw:     "<",
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  false,
			}) {
				return tokens, diags
			}
			continue
		}

		// Angle bracket `>`:
		// - `>=` is `TokGtEq` whenever outside type args or inside a `where` comparison.
		//   (Outside `where` with angleDepth > 0, e.g. `type Box<T>=Int`, `>` closes `<T>`.)
		// - Inside type args (and not inside a `where` comparison), emit single `>`
		//   so nested `>>` splits cleanly into two `TokRAngle` tokens.
		if b == '>' {
			whereComp := inWhereComp()
			if pos+1 < n && src[pos+1] == '=' && (angleDepth == 0 || whereComp) {
				pos += 2
				if !emit(spec.Token{
					Kind:    spec.TokGtEq,
					Raw:     ">=",
					Leading: leading,
					Span:    sf.SpanOf(start, pos),
					InType:  false,
				}) {
					return tokens, diags
				}
				continue
			}
			if angleDepth > 0 && !whereComp {
				pos++
				angleDepth--
				popWhereToDepth()
				if !emit(spec.Token{
					Kind:    spec.TokRAngle,
					Raw:     ">",
					Leading: leading,
					Span:    sf.SpanOf(start, pos),
					InType:  true,
				}) {
					return tokens, diags
				}
				continue
			}
			pos++
			if !emit(spec.Token{
				Kind:    spec.TokRAngle,
				Raw:     ">",
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  false,
			}) {
				return tokens, diags
			}
			continue
		}

		// Multi-character punctuation.
		if b == '-' && pos+1 < n && src[pos+1] == '>' {
			pos += 2
			if !emit(spec.Token{Kind: spec.TokArrow, Raw: "->", Leading: leading, Span: sf.SpanOf(start, pos), InType: angleDepth > 0}) {
				return tokens, diags
			}
			continue
		}
		if b == '=' && pos+1 < n && src[pos+1] == '=' {
			pos += 2
			if !emit(spec.Token{Kind: spec.TokEqEq, Raw: "==", Leading: leading, Span: sf.SpanOf(start, pos), InType: angleDepth > 0 && !inWhereComp()}) {
				return tokens, diags
			}
			continue
		}
		if b == '!' && pos+1 < n && src[pos+1] == '=' {
			pos += 2
			if !emit(spec.Token{Kind: spec.TokNeq, Raw: "!=", Leading: leading, Span: sf.SpanOf(start, pos), InType: angleDepth > 0 && !inWhereComp()}) {
				return tokens, diags
			}
			continue
		}
		if b == '.' && pos+1 < n && src[pos+1] == '.' {
			pos += 2
			if !emit(spec.Token{Kind: spec.TokDotDot, Raw: "..", Leading: leading, Span: sf.SpanOf(start, pos), InType: angleDepth > 0}) {
				return tokens, diags
			}
			continue
		}

		// Single-character punctuation.
		var single spec.TokenKind
		matched := true
		switch b {
		case '(':
			single = spec.TokLParen
		case ')':
			single = spec.TokRParen
		case '{':
			single = spec.TokLBrace
		case '}':
			single = spec.TokRBrace
		case '[':
			single = spec.TokLBracket
		case ']':
			single = spec.TokRBracket
		case '.':
			single = spec.TokDot
		case ',':
			single = spec.TokComma
		case ':':
			single = spec.TokColon
		case ';':
			single = spec.TokSemi
		case '|':
			single = spec.TokPipe
		case '=':
			single = spec.TokEq
		case '+':
			single = spec.TokPlus
		case '-':
			single = spec.TokMinus
		case '*':
			single = spec.TokStar
		case '/':
			single = spec.TokSlash
		case '%':
			single = spec.TokPercent
		case '!':
			single = spec.TokBang
		case '@':
			single = spec.TokAt
		case '$':
			single = spec.TokDollar
		default:
			matched = false
		}
		if matched {
			pos++
			if !emit(spec.Token{
				Kind:    single,
				Raw:     string(src[start:pos]),
				Leading: leading,
				Span:    sf.SpanOf(start, pos),
				InType:  angleDepth > 0,
			}) {
				return tokens, diags
			}
			continue
		}

		// Unexpected character.
		_, size := utf8.DecodeRune(src[pos:])
		if size <= 0 {
			size = 1
		}
		pos += size
		diags.Add(spec.NewDiag(spec.ErrSyntax, sf.SpanOf(start, pos),
			"unexpected character %q", string(src[start:pos])))
	}

	tokens = append(tokens, spec.Token{
		Kind: spec.TokEOF,
		Span: sf.SpanOf(pos, pos),
	})
	return tokens, diags
}

type openAngleEntry struct {
	pos        int
	delimDepth int
	inWhere    bool
}

// spacedAngleCache lazily scans each source line at most once in O(lineLen)
// using a delimiter-aware angle stack so repeated `<` tokens on one line
// cannot degrade Lex to O(N^2) EOL rescans.
type spacedAngleCache struct {
	valid     bool
	lineStart int
	lineEnd   int
	matched   map[int]bool
}

func (c *spacedAngleCache) looksLikeSpacedTypeArgs(src []byte, pos int) bool {
	if c.valid && pos >= c.lineStart && pos < c.lineEnd {
		return c.matched[pos]
	}
	n := len(src)
	lineEnd := pos
	for lineEnd < n && src[lineEnd] != '\n' {
		lineEnd++
	}
	c.valid = true
	c.lineStart = pos
	c.lineEnd = lineEnd
	if c.matched == nil {
		c.matched = make(map[int]bool)
	} else {
		clear(c.matched)
	}

	var stack []openAngleEntry
	delimD := 0
	i := pos
	for i < lineEnd {
		ch := src[i]
		if ch == '#' {
			break
		}
		if ch == ';' {
			stack = stack[:0]
			delimD = 0
			i++
			continue
		}
		if ch == '"' {
			stack = stack[:0]
			i++
			for i < lineEnd {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '"' {
					i++
					break
				}
				i++
			}
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' {
			i++
			continue
		}
		if isIdentStart(ch) {
			j := i
			for j < lineEnd && isIdentCont(src[j]) {
				j++
			}
			if len(stack) > 0 && stack[len(stack)-1].delimDepth == delimD {
				word := string(src[i:j])
				switch word {
				case "and", "or", "then", "else", "end", "prefer", "contains", "in", "by", "as":
					for len(stack) > 0 && stack[len(stack)-1].delimDepth == delimD {
						stack = stack[:len(stack)-1]
					}
				case "where":
					stack[len(stack)-1].inWhere = true
				}
			}
			i = j
			continue
		}
		switch ch {
		case '(', '{', '[':
			delimD++
		case ')', '}', ']':
			if delimD == 0 {
				stack = stack[:0]
			} else {
				delimD--
				for len(stack) > 0 && stack[len(stack)-1].delimDepth > delimD {
					stack = stack[:len(stack)-1]
				}
			}
		case '.':
			if len(stack) > 0 && stack[len(stack)-1].delimDepth == delimD &&
				stack[len(stack)-1].inWhere && (i+1 >= lineEnd || src[i+1] != '.') {
				stack[len(stack)-1].inWhere = false
			}
		case '>':
			if len(stack) > 0 && stack[len(stack)-1].delimDepth == delimD {
				top := &stack[len(stack)-1]
				if top.inWhere {
					if i+1 < lineEnd && src[i+1] == '=' {
						i++
					}
				} else {
					c.matched[top.pos] = true
					stack = stack[:len(stack)-1]
				}
			}
		case '<':
			if i+1 < lineEnd && src[i+1] == '=' {
				i++
			} else if !(len(stack) > 0 && stack[len(stack)-1].delimDepth == delimD && stack[len(stack)-1].inWhere) {
				stack = append(stack, openAngleEntry{pos: i, delimDepth: delimD})
			}
		}
		i++
	}
	return c.matched[pos]
}

// looksLikeSpacedTypeArgs scans forward from `<` on the current line to distinguish
// spaced type applications (`Text < 32 >`) from comparisons (`if Trivial < Complex`).
func looksLikeSpacedTypeArgs(src []byte, pos int) bool {
	var cache spacedAngleCache
	return cache.looksLikeSpacedTypeArgs(src, pos)
}

func isLowerOrKeyword(k spec.TokenKind) bool {
	return k == spec.TokIdentLower || (k >= spec.TokFari && k <= spec.TokMove)
}

func matchFrameKind(src []byte, pos int) int {
	// pos points to '<'
	i := pos + 1
	for i < len(src) && src[i] >= 'a' && src[i] <= 'z' && i-pos <= 10 {
		i++
	}
	if i < len(src) && src[i] == '>' {
		word := string(src[pos+1 : i])
		if frameKinds[word] {
			return i + 1
		}
	}
	return -1
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isUpper(b byte) bool {
	return b >= 'A' && b <= 'Z'
}

func isLower(b byte) bool {
	return b >= 'a' && b <= 'z'
}

func isIdentStart(b byte) bool {
	return isUpper(b) || isLower(b) || b == '_'
}

func isIdentCont(b byte) bool {
	return isIdentStart(b) || isDigit(b)
}
