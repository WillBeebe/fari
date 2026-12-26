// Package canonical keeps source normalization independent of file containers.
//
// Authoritative source: file/canonical/text.go in github.com/WillBeebe/fari/file.
// Narrow parity-pinned waiver (bb-3-21a6f692 / Option 2): this stdlib-only
// mirror is retained in wire/internal/canonical so wire/cmd/faric builds offline
// with an empty GOMODCACHE and GOPROXY=off. Keep Text byte-identical to
// file/canonical/text.go; drift fails wire/internal/canonical/text_test.go and
// wire/file/forward_test.go.
package canonical

import "bytes"

// Text returns a copy of validated source with no leading BOM, LF line
// endings and a trailing newline on nonempty input.
func Text(src []byte) []byte {
	trimmed := bytes.TrimPrefix(src, []byte{0xef, 0xbb, 0xbf})

	out := make([]byte, 0, len(trimmed)+1)
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b == '\r' {
			out = append(out, '\n')
			if i+1 < len(trimmed) && trimmed[i+1] == '\n' {
				i++
			}
			continue
		}
		out = append(out, b)
	}

	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out
}
