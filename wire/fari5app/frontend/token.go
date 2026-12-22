package frontend

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// TokenKind identifies lexical tokens of the Fari 5 Application Profile.
type TokenKind int

const (
	TokEOF TokenKind = iota
	TokNewline
	TokIdent
	TokInt
	TokFloat
	TokString
	TokBytes

	// Delimiters and punctuation.
	TokLParen    // (
	TokRParen    // )
	TokLBracket  // [
	TokRBracket  // ]
	TokLBrace    // {
	TokRBrace    // }
	TokComma     // ,
	TokColon     // :
	TokSemi      // ;
	TokDot       // .
	TokDotDot    // ..
	TokQuestion  // ?
	TokPipe      // |
	TokArrow     // ->
	TokFatArrow  // =>
	TokAt        // @

	// Operators.
	TokAssign    // =
	TokPlus      // +
	TokMinus     // -
	TokStar      // *
	TokSlash     // /
	TokPercent   // %
	TokBang      // !
	TokTilde     // ~
	TokAmp       // &
	TokCaret     // ^
	TokEq        // ==
	TokNe        // !=
	TokLt        // <
	TokLe        // <=
	TokGt        // >
	TokGe        // >=
	TokAndAnd    // &&
	TokOrOr      // ||
	TokShl       // <<
	TokShr       // >>

	// Core keywords (only hard structural keywords; contextual spec words remain TokIdent).
	KwFari
	KwExport
	KwApplication
	KwOpaque
	KwPure
	KwType
	KwRecord
	KwChoice
	KwArena
	KwFn
	KwDecision
	KwEffect
	KwStateMachine
	KwActor
	KwSupervisor
	KwService
	KwWorkflow
	KwStore
	KwProtocol
	KwCLI
	KwClient
	KwUI
	KwGenerator
	KwProperty
	KwScenario
	KwProfile
	KwImport
	KwEnd
	KwLet
	KwMut
	KwReturn
	KwIf
	KwThen
	KwElse
	KwMatch
	KwWhen
	KwFold
	KwRepeat
	KwBreak
	KwContinue
	KwDefer
	KwCompensate
	KwTrue
	KwFalse
	KwAs
	KwAnd
	KwOr
	KwNot
	KwOnce
	KwRequires
	KwAwait
	KwPerform
	KwRequest
	KwSpawn
	KwSelect
	KwRace
	KwJoin
	KwQuorum
	KwDeadline
	KwRetry
	KwDo
	KwCheckpoint
	KwRestore
	KwReconcile
	KwCancel
)

var keywords = map[string]TokenKind{
	"fari":          KwFari,
	"export":        KwExport,
	"application":   KwApplication,
	"opaque":        KwOpaque,
	"pure":          KwPure,
	"type":          KwType,
	"record":        KwRecord,
	"choice":        KwChoice,
	"arena":         KwArena,
	"fn":            KwFn,
	"decision":      KwDecision,
	"effect":        KwEffect,
	"state_machine": KwStateMachine,
	"actor":         KwActor,
	"supervisor":    KwSupervisor,
	"supervise":     KwSupervisor,
	"service":       KwService,
	"workflow":      KwWorkflow,
	"store":         KwStore,
	"protocol":      KwProtocol,
	"cli":           KwCLI,
	"client":        KwClient,
	"ui":            KwUI,
	"generator":     KwGenerator,
	"property":      KwProperty,
	"scenario":      KwScenario,
	"profile":       KwProfile,
	"import":        KwImport,
	"end":           KwEnd,
	"let":           KwLet,
	"mut":           KwMut,
	"return":        KwReturn,
	"if":            KwIf,
	"then":          KwThen,
	"else":          KwElse,
	"match":         KwMatch,
	"when":          KwWhen,
	"fold":          KwFold,
	"repeat":        KwRepeat,
	"break":         KwBreak,
	"continue":      KwContinue,
	"defer":         KwDefer,
	"compensate":    KwCompensate,
	"true":          KwTrue,
	"false":         KwFalse,
	"as":            KwAs,
	"and":           KwAnd,
	"or":            KwOr,
	"not":           KwNot,
	"once":          KwOnce,
	"requires":      KwRequires,
	"await":         KwAwait,
	"perform":       KwPerform,
	"request":       KwRequest,
	"spawn":         KwSpawn,
	"select":        KwSelect,
	"race":          KwRace,
	"join":          KwJoin,
	"quorum":        KwQuorum,
	"deadline":      KwDeadline,
	"retry":         KwRetry,
	"do":            KwDo,
	"checkpoint":    KwCheckpoint,
	"restore":       KwRestore,
	"reconcile":     KwReconcile,
	"cancel":        KwCancel,
}

// Token represents one lexed token with exact byte offsets and line:col span.
type Token struct {
	Kind   TokenKind
	Lexeme string
	StrVal string
	Bytes  []byte
	Suffix string // optional integer type suffix (i8, i16, i32, i64, u8, u16, u32, u64)
	Span   ir.Span
}

// String renders a readable diagnostic label for a token.
func (t Token) String() string {
	switch t.Kind {
	case TokEOF:
		return "EOF"
	case TokNewline:
		return "newline"
	default:
		if t.Lexeme != "" {
			return fmt.Sprintf("%q", t.Lexeme)
		}
		return fmt.Sprintf("token(%d)", int(t.Kind))
	}
}

// Tokenize lexes a Fari 5 application source file into tokens with exact source spans.
func Tokenize(name string, src []byte) ([]Token, *ir.SourceFile, ir.DiagList) {
	var diags ir.DiagList
	if len(src) > MaxSource {
		diags.Add(ir.NewDiag(ir.ErrLimit, ir.Span{File: name}, "source file size %d exceeds limit %d bytes", len(src), MaxSource))
		return nil, nil, diags
	}
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{File: name}, "source must be valid UTF-8 without NUL bytes"))
		return nil, nil, diags
	}
	sf := ir.NewSourceFile(name, src)
	pos := 0
	if bytes.HasPrefix(src, []byte("\uFEFF")) {
		pos = len("\uFEFF")
	}

	var toks []Token
	n := len(src)
	for pos < n {
		b := src[pos]
		// Horizontal whitespace.
		if b == ' ' || b == '\t' || b == '\r' {
			pos++
			continue
		}
		// Newline.
		if b == '\n' {
			start := pos
			pos++
			toks = append(toks, Token{Kind: TokNewline, Lexeme: "\n", Span: sf.SpanOf(start, pos)})
			continue
		}
		// Line comment `# ...`.
		if b == '#' {
			for pos < n && src[pos] != '\n' {
				pos++
			}
			continue
		}
		// Byte string literal b"..."
		if b == 'b' && pos+1 < n && src[pos+1] == '"' {
			start := pos
			pos += 2
			raw, ok := scanStringBody(src, &pos, sf, start, &diags)
			if ok {
				toks = append(toks, Token{
					Kind:   TokBytes,
					Lexeme: string(src[start:pos]),
					Bytes:  []byte(raw),
					Span:   sf.SpanOf(start, pos),
				})
			}
			continue
		}
		// UTF-8 string literal "..."
		if b == '"' {
			start := pos
			pos++
			val, ok := scanStringBody(src, &pos, sf, start, &diags)
			if ok {
				toks = append(toks, Token{
					Kind:   TokString,
					Lexeme: string(src[start:pos]),
					StrVal: val,
					Span:   sf.SpanOf(start, pos),
				})
			}
			continue
		}
		// Numeric literal (int, hex/bin int, float, optional int suffix).
		if b >= '0' && b <= '9' {
			start := pos
			isFloat := false
			if b == '0' && pos+1 < n && (src[pos+1] == 'x' || src[pos+1] == 'X') {
				pos += 2
				digits := 0
				for pos < n && (isHexDigit(src[pos]) || src[pos] == '_') {
					if src[pos] != '_' {
						digits++
					}
					pos++
				}
				if digits == 0 {
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, pos), "invalid hexadecimal literal"))
					continue
				}
			} else {
				for pos < n && ((src[pos] >= '0' && src[pos] <= '9') || src[pos] == '_') {
					pos++
				}
				if pos+1 < n && src[pos] == '.' && src[pos+1] >= '0' && src[pos+1] <= '9' {
					isFloat = true
					pos++
					for pos < n && ((src[pos] >= '0' && src[pos] <= '9') || src[pos] == '_') {
						pos++
					}
				}
				if pos < n && (src[pos] == 'e' || src[pos] == 'E') {
					isFloat = true
					pos++
					if pos < n && (src[pos] == '+' || src[pos] == '-') {
						pos++
					}
					expDigits := 0
					for pos < n && ((src[pos] >= '0' && src[pos] <= '9') || src[pos] == '_') {
						if src[pos] != '_' {
							expDigits++
						}
						pos++
					}
					if expDigits == 0 {
						diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, pos), "invalid exponent in float literal"))
						continue
					}
				}
			}
			numEnd := pos
			suffix := ""
			if !isFloat && pos < n && (src[pos] == 'i' || src[pos] == 'u') {
				sufStart := pos
				pos++
				for pos < n && src[pos] >= '0' && src[pos] <= '9' {
					pos++
				}
				suffix = string(src[sufStart:pos])
				switch suffix {
				case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
				default:
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(sufStart, pos), "invalid integer type suffix %q", suffix))
					continue
				}
			}
			tokKind := TokInt
			if isFloat {
				tokKind = TokFloat
			}
			toks = append(toks, Token{
				Kind:   tokKind,
				Lexeme: string(src[start:numEnd]),
				Suffix: suffix,
				Span:   sf.SpanOf(start, pos),
			})
			continue
		}
		// Identifiers and keywords.
		r, size := utf8.DecodeRune(src[pos:])
		if r == '_' || unicode.IsLetter(r) {
			start := pos
			pos += size
			for pos < n {
				nr, nsz := utf8.DecodeRune(src[pos:])
				if nr == '_' || unicode.IsLetter(nr) || unicode.IsDigit(nr) {
					pos += nsz
					continue
				}
				break
			}
			lex := string(src[start:pos])
			kind := TokIdent
			if kw, ok := keywords[lex]; ok {
				kind = kw
			}
			toks = append(toks, Token{Kind: kind, Lexeme: lex, Span: sf.SpanOf(start, pos)})
			continue
		}
		// Two-character punctuation/operators.
		start := pos
		if pos+1 < n {
			two := string(src[pos : pos+2])
			var tk TokenKind
			switch two {
			case "->":
				tk = TokArrow
			case "=>":
				tk = TokFatArrow
			case "..":
				tk = TokDotDot
			case "==":
				tk = TokEq
			case "!=":
				tk = TokNe
			case "<=":
				tk = TokLe
			case ">=":
				tk = TokGe
			case "&&":
				tk = TokAndAnd
			case "||":
				tk = TokOrOr
			case "<<":
				tk = TokShl
			case ">>":
				tk = TokShr
			}
			if tk != 0 {
				pos += 2
				toks = append(toks, Token{Kind: tk, Lexeme: two, Span: sf.SpanOf(start, pos)})
				continue
			}
		}
		// Single-character punctuation/operators.
		var tk TokenKind
		switch b {
		case '(':
			tk = TokLParen
		case ')':
			tk = TokRParen
		case '[':
			tk = TokLBracket
		case ']':
			tk = TokRBracket
		case '{':
			tk = TokLBrace
		case '}':
			tk = TokRBrace
		case ',':
			tk = TokComma
		case ':':
			tk = TokColon
		case ';':
			tk = TokSemi
		case '.':
			tk = TokDot
		case '?':
			tk = TokQuestion
		case '|':
			tk = TokPipe
		case '@':
			tk = TokAt
		case '=':
			tk = TokAssign
		case '+':
			tk = TokPlus
		case '-':
			tk = TokMinus
		case '*':
			tk = TokStar
		case '/':
			tk = TokSlash
		case '%':
			tk = TokPercent
		case '!':
			tk = TokBang
		case '~':
			tk = TokTilde
		case '&':
			tk = TokAmp
		case '^':
			tk = TokCaret
		case '<':
			tk = TokLt
		case '>':
			tk = TokGt
		}
		if tk != 0 {
			pos++
			toks = append(toks, Token{Kind: tk, Lexeme: string(b), Span: sf.SpanOf(start, pos)})
			continue
		}
		pos += size
		diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, pos), "unexpected character %q", r))
	}

	toks = append(toks, Token{Kind: TokEOF, Span: sf.SpanOf(n, n)})
	return toks, sf, diags
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func scanStringBody(src []byte, pos *int, sf *ir.SourceFile, start int, diags *ir.DiagList) (string, bool) {
	var out strings.Builder
	n := len(src)
	for *pos < n {
		c := src[*pos]
		if c == '"' {
			*pos++
			return out.String(), true
		}
		if c == '\n' {
			diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, *pos), "unterminated string literal"))
			return "", false
		}
		if c == '\\' {
			*pos++
			if *pos >= n {
				diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, *pos), "unterminated escape sequence"))
				return "", false
			}
			esc := src[*pos]
			*pos++
			switch esc {
			case '"':
				out.WriteByte('"')
			case '\\':
				out.WriteByte('\\')
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			case '0':
				out.WriteByte(0)
			case 'x':
				if *pos+2 > n {
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, *pos), "invalid \\x escape sequence"))
					return "", false
				}
				v, err := strconv.ParseUint(string(src[*pos:*pos+2]), 16, 8)
				if err != nil {
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(*pos-2, *pos+2), "invalid hex escape \\x%s", string(src[*pos:*pos+2])))
					return "", false
				}
				out.WriteByte(byte(v))
				*pos += 2
			case 'u':
				if *pos+4 > n {
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, *pos), "invalid \\u escape sequence"))
					return "", false
				}
				v, err := strconv.ParseUint(string(src[*pos:*pos+4]), 16, 32)
				if err != nil {
					diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(*pos-2, *pos+4), "invalid unicode escape \\u%s", string(src[*pos:*pos+4])))
					return "", false
				}
				out.WriteRune(rune(v))
				*pos += 4
			default:
				diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(*pos-2, *pos), "unknown string escape \\%c", esc))
				return "", false
			}
			continue
		}
		r, sz := utf8.DecodeRune(src[*pos:])
		out.WriteRune(r)
		*pos += sz
	}
	diags.Add(ir.NewDiag(ir.ErrSyntax, sf.SpanOf(start, *pos), "unterminated string literal"))
	return "", false
}
