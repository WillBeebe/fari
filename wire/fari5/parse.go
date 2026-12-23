// Package fari5 checks bounded multimodal conversations and lowers their
// decisions to the shared Fari actor IR.
package fari5

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const MaxSource = 1 << 20

// IsFari5 recognizes only the exact first instruction. Keep the edition
// dispatch independent of the legacy and Fari 4 header parsers.
func IsFari5(src []byte) bool {
	src = bytes.TrimPrefix(src, []byte("\uFEFF"))
	for len(src) > 0 {
		line, rest, _ := bytes.Cut(src, []byte{'\n'})
		code, _, _ := bytes.Cut(line, []byte{'#'})
		if code = bytes.Trim(code, " \t\r"); len(code) > 0 {
			return string(code) == "fari 5"
		}
		src = rest
	}
	return false
}

type line struct {
	fields []string
	span   spec.Span
}

func (l line) fail(code, msg string, args ...any) error {
	return spec.NewDiag(spec.DiagCode("F5-"+code), l.span, msg, args...)
}

// File retains source bytes and declaration spans. The decision body is
// parsed by the expression frontend after its parameter types are known.
type File struct {
	source           *spec.SourceFile
	header, decision line
	declarations     []line
	body             int
}

func (f *File) Lossless() []byte { return bytes.Clone(f.source.Bytes) }

// Format normalizes declaration spacing. Comments and the decision body
// retain their original spelling, including string literals containing '#'.
func (f *File) Format() []byte {
	var b bytes.Buffer
	offset := 0
	for _, l := range f.declarations {
		begin := l.span.Start.Offset - l.span.Start.Col + 1
		b.Write(f.source.Bytes[offset:begin])
		b.WriteString("    " + strings.Join(l.fields, " "))
		offset = l.span.End.Offset
	}
	b.Write(f.source.Bytes[offset:])
	return b.Bytes()
}

func Parse(src []byte, name string) (*File, error) {
	if len(src) > MaxSource || !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return nil, spec.NewDiag("F5-SYNTAX", spec.Span{File: name}, "expected UTF-8 source without NUL up to %d bytes", MaxSource)
	}
	f := &File{source: spec.NewSourceFile(name, src)}
	// Ignore only a leading BOM. Offsets always refer to the original file.
	pos := len(src) - len(bytes.TrimPrefix(src, []byte("\uFEFF")))
	const (
		edition = iota
		conversation
		declarations
		decision
	)
	state := edition
	for pos < len(src) {
		raw, _, newline := bytes.Cut(src[pos:], []byte{'\n'})
		start := pos
		pos += len(raw)
		if newline {
			pos++
		}
		code, _, _ := bytes.Cut(raw, []byte{'#'})
		code = bytes.Trim(code, " \t\r")
		if len(code) == 0 {
			continue
		}
		first := start + bytes.Index(raw, code)
		l := line{span: f.source.SpanOf(first, first+len(code))}
		if len(code) > 4096 {
			return nil, l.fail("LIMIT", "declaration exceeds 4096 bytes")
		}
		l.fields = strings.Fields(string(code))
		if len(l.fields) == 0 {
			return nil, l.fail("SYNTAX", "unexpected whitespace")
		}
		switch state {
		case edition:
			if string(code) != "fari 5" {
				return nil, l.fail("SYNTAX", "expected exact 'fari 5' header")
			}
			state = conversation
		case conversation:
			if !l.matches("export conversation _") {
				return nil, l.fail("SYNTAX", "expected export conversation followed by a name")
			}
			f.header = l
			state = declarations
		case declarations:
			if l.matches("end") {
				state = decision
				continue
			}
			if len(f.declarations) >= 256 {
				return nil, l.fail("LIMIT", "more than 256 conversation declarations")
			}
			switch l.fields[0] {
			case "window", "observations", "track", "map", "join", "measure", "preview", "final", "record":
				f.declarations = append(f.declarations, l)
			default:
				return nil, l.fail("SYNTAX", "unknown conversation declaration %q", l.fields[0])
			}
		case decision:
			if !l.matches("decision answer") {
				return nil, l.fail("SYNTAX", "expected decision answer")
			}
			f.decision = l
			f.body = pos
			return f, nil
		}
	}
	return nil, spec.NewDiag("F5-SYNTAX", f.source.SpanOf(len(src), len(src)), "incomplete conversation or missing decision answer")
}

// A single underscore stands for one token in a declaration.
func (l line) matches(pattern string) bool {
	parts := strings.Fields(pattern)
	if len(parts) != len(l.fields) {
		return false
	}
	for i, p := range parts {
		if p != "_" && p != l.fields[i] {
			return false
		}
	}
	return true
}
