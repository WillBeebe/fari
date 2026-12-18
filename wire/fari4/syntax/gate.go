// Package syntax implements Package A of the Fari 4 compiler pipeline:
// the opt-in `fari 4` edition gate, lossless context-aware lexer, bounded
// recursive-descent parser targeting wire/fari4/spec AST, and lossless/canonical
// pretty printers.
package syntax

import (
	"bytes"
	"unicode/utf8"
)

// IsFari4 reports whether src opts into the Fari 4 edition.
// It ignores leading blank lines and `#` comment lines, and returns true
// if and only if the first non-empty instruction line is exact `fari 4`
// (allowing optional leading/trailing horizontal whitespace and an optional
// trailing `#` comment). It never alters or matches Fari 1–3 sources.
func IsFari4(src []byte) bool {
	if len(src) == 0 || bytes.IndexByte(src, 0) >= 0 || !utf8.Valid(src) {
		return false
	}
	rest := src
	for len(rest) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = nil
		}
		// Strip trailing \r if CRLF.
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		// Strip trailing `#` comment.
		if hash := bytes.IndexByte(line, '#'); hash >= 0 {
			line = line[:hash]
		}
		// Trim horizontal whitespace (space and tab).
		line = trimHorizontal(line)
		if len(line) == 0 {
			continue
		}
		return bytes.Equal(line, []byte("fari 4"))
	}
	return false
}

func trimHorizontal(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t') {
		end--
	}
	return b[start:end]
}
