// Package spec defines the frozen shared contract for the Fari 4 type system
// and compiler pipeline (docs/fari4/09-compiler.md). It holds source spans,
// diagnostic codes, conformance profiles, kinds, dimensions, affine index
// expressions, labels, effects, exit maps, origins, proof certificates,
// canonical identity tree encoding, types, lossless surface AST, explicit
// checked ANF core IR, and cross-package service interfaces.
//
// All nine Fari 4 implementation packages (A–I) build against this package.
package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

// Pos is a zero-based byte offset with 1-based line and column coordinates.
type Pos struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Col    int `json:"col"`
}

// Span is a half-open byte range [Start, End) in a source file.
type Span struct {
	File  string `json:"file,omitempty"`
	Start Pos    `json:"start"`
	End   Pos    `json:"end"`
}

// IsZero reports whether s carries no position information.
func (s Span) IsZero() bool {
	return s.Start.Line == 0 && s.End.Line == 0 && s.Start.Offset == 0 && s.End.Offset == 0
}

// String renders a concise human-readable location.
func (s Span) String() string {
	if s.Start.Line == 0 {
		if s.File != "" {
			return s.File
		}
		return "<unknown>"
	}
	if s.File != "" {
		return fmt.Sprintf("%s:%d:%d", s.File, s.Start.Line, s.Start.Col)
	}
	return fmt.Sprintf("%d:%d", s.Start.Line, s.Start.Col)
}

// Merge returns the smallest span covering both a and b.
func (s Span) Merge(other Span) Span {
	if s.IsZero() {
		return other
	}
	if other.IsZero() {
		return s
	}
	out := s
	if other.Start.Offset < out.Start.Offset {
		out.Start = other.Start
	}
	if other.End.Offset > out.End.Offset {
		out.End = other.End
	}
	if out.File == "" {
		out.File = other.File
	}
	return out
}

// SourceFile retains the exact immutable source bytes, SHA-256 digest, and line index.
type SourceFile struct {
	Name   string
	Bytes  []byte
	SHA256 string
	lines  []int // byte offset of the start of each 1-based line
}

// NewSourceFile wraps a copy of raw UTF-8 source bytes and computes its digest.
func NewSourceFile(name string, raw []byte) *SourceFile {
	cp := make([]byte, len(raw))
	copy(cp, raw)
	sum := sha256.Sum256(cp)
	lines := []int{0}
	for i, b := range cp {
		if b == '\n' {
			lines = append(lines, i+1)
		}
	}
	return &SourceFile{
		Name:   name,
		Bytes:  cp,
		SHA256: hex.EncodeToString(sum[:]),
		lines:  lines,
	}
}

// PosAt converts a byte offset in [0, len(Bytes)] to a Pos.
func (sf *SourceFile) PosAt(offset int) Pos {
	if sf == nil {
		return Pos{Offset: offset}
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(sf.Bytes) {
		offset = len(sf.Bytes)
	}
	idx := sort.Search(len(sf.lines), func(i int) bool { return sf.lines[i] > offset }) - 1
	if idx < 0 {
		idx = 0
	}
	return Pos{
		Offset: offset,
		Line:   idx + 1,
		Col:    offset - sf.lines[idx] + 1,
	}
}

// SpanOf builds a Span for byte range [start, end).
func (sf *SourceFile) SpanOf(start, end int) Span {
	if sf == nil {
		return Span{}
	}
	return Span{File: sf.Name, Start: sf.PosAt(start), End: sf.PosAt(end)}
}

// Slice returns the exact source substring covered by [start, end).
func (sf *SourceFile) Slice(start, end int) string {
	if sf == nil || start < 0 || end < start || end > len(sf.Bytes) {
		return ""
	}
	return string(sf.Bytes[start:end])
}
