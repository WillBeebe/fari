// Package stylesheet compiles the checked Fari 4 stylesheet subset to CSS.
package stylesheet

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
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
var widthMedia = regexp.MustCompile(`^\((min|max)-width: [0-9]{1,5}px\)$`)
var unsafeFunction = regexp.MustCompile(`(?i)(^|[^a-z0-9_-])(url|expression)\s*\(`)
var nth = regexp.MustCompile(`^(?:odd|even|[+-]?[0-9]+|[+-]?[0-9]*n(?: *[+-] *[0-9]+)?)$`)
var attr = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*(?:[~|^$*]?=[a-zA-Z0-9_-]+)?$`)

var properties = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields(`
		align-content align-items align-self animation animation-delay animation-direction animation-duration
		animation-fill-mode animation-iteration-count animation-name animation-play-state
		animation-timing-function appearance aspect-ratio backdrop-filter background background-color
		background-image background-position background-repeat background-size border border-bottom
		border-bottom-color border-bottom-left-radius border-bottom-right-radius border-bottom-style
		border-bottom-width border-color border-left border-left-color border-left-style border-left-width
		border-radius border-right border-right-color border-right-style border-right-width border-style
		border-top border-top-color border-top-left-radius border-top-right-radius border-top-style
		border-top-width border-width bottom box-shadow box-sizing caret-color clear clip-path color
		color-scheme column-gap content cursor display fill fill-opacity filter flex flex-basis flex-direction
		flex-flow flex-grow flex-shrink flex-wrap float font font-family font-size font-style font-weight gap
		grid grid-area grid-auto-columns grid-auto-flow grid-auto-rows grid-column grid-column-end
		grid-column-start grid-row grid-row-end grid-row-start grid-template grid-template-areas
		grid-template-columns grid-template-rows height inset justify-content justify-items justify-self left
		letter-spacing line-height list-style margin margin-bottom margin-left margin-right margin-top
		max-height max-width min-height min-width object-fit opacity order outline outline-color outline-offset
		outline-style outline-width overflow overflow-x overflow-y padding padding-bottom padding-left
		padding-right padding-top pointer-events position right rotate row-gap rx ry scale shape-rendering
		stop-color stop-opacity stroke stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin
		stroke-opacity stroke-width text-align text-decoration text-overflow text-shadow text-transform top
		transform transform-origin transition transition-delay transition-duration transition-property
		transition-timing-function user-select vertical-align visibility white-space width word-break
		word-spacing z-index
	`) {
		m[s] = true
	}
	return m
}()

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
	media := false
	mediaRules := 0
	var out bytes.Buffer
	var seen map[string]bool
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
				if media {
					if mediaRules == 0 {
						return fail(span, "media block requires a rule")
					}
					out.WriteString("}\n")
					media = false
				} else {
					state = "done"
				}
				continue
			}
			if len(line) == 2 && t.Raw == "media" && !media {
				v, ok := literal(line[1])
				if !ok || (v != "(prefers-reduced-motion: reduce)" && !widthMedia.MatchString(v)) {
					return fail(span, "unsupported media condition")
				}
				fmt.Fprintf(&out, "@media %s {\n", v)
				media = true
				mediaRules = 0
				continue
			}
			if len(line) != 2 || t.Raw != "rule" {
				return fail(span, "expected rule, media, or end")
			}
			selector, ok := literal(line[1])
			if !ok || !validSelector(selector) {
				return fail(line[1].Span, "invalid CSS selector")
			}
			p.Rules++
			if p.Rules > maxRules {
				return nil, spec.NewDiag(spec.ErrLimit, span, "too many rules")
			}
			if media {
				mediaRules++
				out.WriteString("  ")
			}
			fmt.Fprintf(&out, "%s {\n", selector)
			seen = map[string]bool{}
			state = "rule"
		case "rule":
			if len(line) == 1 && t.Raw == "end" {
				if len(seen) == 0 {
					return fail(span, "rule requires a declaration")
				}
				if media {
					out.WriteString("  ")
				}
				out.WriteString("}\n")
				state = "body"
				continue
			}
			token := false
			at := 0
			if t.Raw == "token" {
				token = true
				at = 1
			}
			if len(line) != at+3 || !ident.MatchString(line[at].Raw) || line[at+1].Kind != spec.TokEq {
				return fail(span, "expected a declaration")
			}
			name := strings.ReplaceAll(line[at].Raw, "_", "-")
			if token {
				name = "--" + name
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
			if media {
				out.WriteString("  ")
			}
			fmt.Fprintf(&out, "  %s: %s;\n", name, value)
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

func literal(t spec.Token) (string, bool) {
	if t.Kind != spec.TokString || len(t.Raw) < 2 {
		return "", false
	}
	s := t.Raw[1 : len(t.Raw)-1]
	return s, !strings.ContainsAny(s, "\\\"\n\r")
}

func validValue(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return false
	}
	depth := 0
	for _, c := range s {
		switch {
		case c == '(':
			depth++
			if depth > 32 {
				return false
			}
		case c == ')':
			depth--
			if depth < 0 {
				return false
			}
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.ContainsRune(" #.,%+-*/_", c):
		default:
			return false
		}
	}
	if depth != 0 {
		return false
	}
	return !unsafeFunction.MatchString(s)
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
						for i < len(s) && level > 0 {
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
