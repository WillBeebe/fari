package file

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"unicode/utf8"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// CanonicalizeFari validates and canonicalizes a UTF-8 .fari text source:
//  1. Rejects inputs exceeding MaxFileBytes, invalid UTF-8, or any NUL (0x00) byte.
//  2. Strips an optional leading UTF-8 BOM (0xEF 0xBB 0xBF).
//  3. Normalizes CRLF ("\r\n") and bare CR ("\r") to LF ("\n").
//  4. Ensures non-empty output ends with a single LF ("\n").
//  5. Computes the lowercase hex SHA-256 digest of the canonical bytes.
func CanonicalizeFari(src []byte) ([]byte, string, error) {
	if len(src) > MaxFileBytes {
		return nil, "", fmt.Errorf("%w: .fari size %d exceeds max %d bytes", ErrInvalidFormat, len(src), MaxFileBytes)
	}
	if !utf8.Valid(src) {
		return nil, "", fmt.Errorf("%w: .fari input is not valid UTF-8", ErrInvalidFormat)
	}
	if bytes.IndexByte(src, 0x00) >= 0 {
		return nil, "", fmt.Errorf("%w: .fari input contains NUL byte", ErrInvalidFormat)
	}

	trimmed := bytes.TrimPrefix(src, utf8BOM)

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
	if len(out) > MaxFileBytes {
		return nil, "", fmt.Errorf("%w: canonical .fari size %d exceeds max %d bytes", ErrInvalidFormat, len(out), MaxFileBytes)
	}

	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:]), nil
}
