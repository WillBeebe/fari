package file

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/internal/canonical"
)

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

	out := canonical.Text(src)
	if len(out) > MaxFileBytes {
		return nil, "", fmt.Errorf("%w: canonical .fari size %d exceeds max %d bytes", ErrInvalidFormat, len(out), MaxFileBytes)
	}

	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:]), nil
}
