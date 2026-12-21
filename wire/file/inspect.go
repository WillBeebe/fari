package file

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"time"
	"unicode/utf8"
)

// Inspect performs non-cryptographic format detection and structural inspection
// of any .fari, .farib, .faris, or .farix byte buffer.
//
// For binary formats (.farib, .faris, .farix), Inspect validates magic, size
// bounds, reserved flags, SHA-256 footer integrity, and strict canonical JSON
// headers. It does NOT verify Ed25519 signatures or decrypt ciphertext; use
// VerifySigned, VerifyDetached, or Decrypt for cryptographic verification.
func Inspect(data []byte) (InspectSummary, error) {
	if len(data) > MaxFileBytes {
		return InspectSummary{}, fmt.Errorf("%w: input size %d exceeds max %d", ErrInvalidFormat, len(data), MaxFileBytes)
	}

	if len(data) >= 8 {
		switch string(data[:8]) {
		case MagicFarib:
			bf, err := DecodeBinary(data)
			if err != nil {
				return InspectSummary{}, err
			}
			var totalSize int64
			for _, f := range bf.Frames {
				totalSize += int64(len(f.Payload))
			}
			contentKind := ContentKindFarib
			if bf.Metadata.ContentType != "" {
				contentKind = bf.Metadata.ContentType
			}
			var createdAtUTC string
			if bf.CreatedUnixNs > 0 {
				createdAtUTC = time.Unix(0, int64(bf.CreatedUnixNs)).UTC().Format(time.RFC3339Nano)
			}
			return InspectSummary{
				Format:        "farib",
				Schema:        bf.Metadata.Schema,
				ContentKind:   contentKind,
				ContentSHA256: bf.Metadata.SourceSHA256,
				ContentSize:   totalSize,
				CreatedAtUTC:  createdAtUTC,
				FooterSHA256:  bf.FooterSHA256,
			}, nil

		case MagicFaris:
			raw, _, err := parseSignedRaw(data)
			if err != nil {
				return InspectSummary{}, err
			}
			return InspectSummary{
				Format:        "faris",
				Schema:        raw.header.Schema,
				SignerID:      raw.header.SignerID,
				ContentKind:   raw.header.ContentKind,
				ContentSHA256: raw.header.ContentSHA256,
				ContentSize:   raw.header.ContentSize,
				CreatedAtUTC:  raw.header.CreatedAtUTC,
				ExpiresAtUTC:  raw.header.ExpiresAtUTC,
				Retention:     cloneRetention(raw.header.Retention),
				FooterSHA256:  hex.EncodeToString(raw.footerSum[:]),
			}, nil

		case MagicFarix:
			raw, err := parseEncryptedRaw(data)
			if err != nil {
				return InspectSummary{}, err
			}
			recIDs := make([]string, len(raw.header.Recipients))
			for i, slot := range raw.header.Recipients {
				recIDs[i] = slot.RecipientID
			}
			return InspectSummary{
				Format:       "farix",
				Schema:       raw.header.Schema,
				SignerID:     raw.header.SenderID,
				ContentKind:  raw.header.InnerKind,
				ContentSize:  int64(raw.ciphertextLen),
				CreatedAtUTC: raw.header.CreatedAtUTC,
				ExpiresAtUTC: raw.header.ExpiresAtUTC,
				Retention:    cloneRetention(raw.header.Retention),
				RecipientIDs: recIDs,
				FooterSHA256: hex.EncodeToString(raw.footerSum[:]),
			}, nil
		}
	}

	// Reject binary inputs with invalid Fari magic or non-UTF8 / NUL bytes cleanly.
	if bytes.IndexByte(data, 0x00) >= 0 || !utf8.Valid(data) {
		return InspectSummary{}, fmt.Errorf("%w: unrecognized binary format", ErrInvalidMagic)
	}

	canon, sumHex, err := CanonicalizeFari(data)
	if err != nil {
		return InspectSummary{}, err
	}
	return InspectSummary{
		Format:        "fari",
		Schema:        TextSchema,
		ContentKind:   ContentKindFari,
		ContentSHA256: sumHex,
		ContentSize:   int64(len(canon)),
	}, nil
}
