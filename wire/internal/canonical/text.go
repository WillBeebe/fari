// Package canonical keeps source normalization independent of file containers.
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
