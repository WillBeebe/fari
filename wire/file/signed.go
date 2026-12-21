package file

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	farisFixedHeaderLen = 16 // Magic(8) + Flags(2) + Reserved(2) + HeaderLen(4)
	farisPayloadLenSize = 8
	farisSignatureLen   = ed25519.SignatureSize // 64
	farisFooterLen      = 32
	farisMinLen         = farisFixedHeaderLen + 1 + farisPayloadLenSize + farisSignatureLen + farisFooterLen
	farisSigDomain      = "fari/file/signed/v1\x00"
)

type parsedSignedRaw struct {
	flags       uint16
	headerBytes []byte
	header      SignedHeader
	createdAt   time.Time
	expiresAt   time.Time
	hasExpiry   bool
	payloadLen  uint64
	payload     []byte
	signature   []byte
	footerSum   [32]byte
}

func buildSignedSigInput(flags uint16, headerBytes []byte, contentSize uint64, contentSHA256Raw []byte) []byte {
	buf := make([]byte, 0, len(farisSigDomain)+2+4+len(headerBytes)+8+32)
	buf = append(buf, farisSigDomain...)
	var tmp2 [2]byte
	binary.BigEndian.PutUint16(tmp2[:], flags)
	buf = append(buf, tmp2[:]...)
	var tmp4 [4]byte
	binary.BigEndian.PutUint32(tmp4[:], uint32(len(headerBytes)))
	buf = append(buf, tmp4[:]...)
	buf = append(buf, headerBytes...)
	var tmp8 [8]byte
	binary.BigEndian.PutUint64(tmp8[:], contentSize)
	buf = append(buf, tmp8[:]...)
	buf = append(buf, contentSHA256Raw...)
	return buf
}

func validatePayloadForKind(kind string, payload []byte) error {
	switch kind {
	case ContentKindFari:
		canon, _, err := CanonicalizeFari(payload)
		if err != nil {
			return err
		}
		if !bytes.Equal(canon, payload) {
			return fmt.Errorf("%w: content_kind %q requires canonical .fari payload bytes", ErrInvalidFormat, kind)
		}
	case ContentKindFarib:
		if _, err := DecodeBinary(payload); err != nil {
			return fmt.Errorf("%w: content_kind %q payload failed .farib validation: %v", ErrInvalidFormat, kind, err)
		}
	}
	return nil
}

func validateSignedHeader(hdr SignedHeader) (createdAt, expiresAt time.Time, hasExpiry bool, contentHashRaw []byte, err error) {
	if hdr.Schema != SignedSchema {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: unexpected .faris schema %q", ErrInvalidFormat, hdr.Schema)
	}
	if err := validatePublicKey(hdr.SignerPublic); err != nil {
		return time.Time{}, time.Time{}, false, nil, err
	}
	if err := validateSHA256Hex(hdr.SignerID); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: signer_id: %v", ErrInvalidFormat, err)
	}
	if hdr.SignerID != hdr.SignerPublic.ID() {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: signer_id does not match signer_public", ErrInvalidFormat)
	}
	if err := validateSHA256Hex(hdr.SignerEd25519SHA256); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: signer_ed25519_sha256: %v", ErrInvalidFormat, err)
	}
	if hdr.SignerEd25519SHA256 != ed25519SHA256Hex(hdr.SignerPublic.Signing) {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: signer_ed25519_sha256 does not match signer_public", ErrInvalidFormat)
	}
	if !isValidContentKind(hdr.ContentKind) {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: unsupported content_kind %q", ErrInvalidFormat, hdr.ContentKind)
	}
	if err := validateSHA256Hex(hdr.ContentSHA256); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: content_sha256: %v", ErrInvalidFormat, err)
	}
	contentHashRaw, err = hex.DecodeString(hdr.ContentSHA256)
	if err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: decode content_sha256: %v", ErrInvalidFormat, err)
	}
	if hdr.ContentSize < 0 || hdr.ContentSize > MaxFileBytes {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: content_size %d out of bounds", ErrInvalidFormat, hdr.ContentSize)
	}
	createdAt, err = parseCanonicalUTC(hdr.CreatedAtUTC)
	if err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: created_at_utc: %v", ErrInvalidFormat, err)
	}
	if hdr.ExpiresAtUTC != "" {
		expiresAt, err = parseCanonicalUTC(hdr.ExpiresAtUTC)
		if err != nil {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: expires_at_utc: %v", ErrInvalidFormat, err)
		}
		if !expiresAt.After(createdAt) {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: expires_at_utc must be strictly after created_at_utc", ErrInvalidFormat)
		}
		hasExpiry = true
	}
	if err := validateRetention(hdr.Retention, createdAt, expiresAt, hasExpiry); err != nil {
		return time.Time{}, time.Time{}, false, nil, err
	}
	if err := validateLabels(hdr.Labels); err != nil {
		return time.Time{}, time.Time{}, false, nil, err
	}
	return createdAt, expiresAt, hasExpiry, contentHashRaw, nil
}

func parseSignedRaw(data []byte) (parsedSignedRaw, []byte, error) {
	if len(data) < len(MagicFaris) || string(data[:8]) != MagicFaris {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: expected .faris magic", ErrInvalidMagic)
	}
	if len(data) > MaxFileBytes {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris size %d exceeds max %d", ErrInvalidFormat, len(data), MaxFileBytes)
	}
	if len(data) < farisMinLen {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: truncated .faris file", ErrInvalidFormat)
	}

	footerSum, err := verifyFooterSHA256(data)
	if err != nil {
		return parsedSignedRaw{}, nil, err
	}

	flags := binary.BigEndian.Uint16(data[8:10])
	if flags&^FlagFarisDetached != 0 {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris reserved flags set (0x%04x)", ErrInvalidFormat, flags)
	}
	reserved := binary.BigEndian.Uint16(data[10:12])
	if reserved != 0 {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris reserved field non-zero (0x%04x)", ErrInvalidFormat, reserved)
	}
	headerLen := binary.BigEndian.Uint32(data[12:16])
	if headerLen == 0 || headerLen > MaxSignedHeaderBytes {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris header length %d outside [1, %d]", ErrInvalidFormat, headerLen, MaxSignedHeaderBytes)
	}

	sigOffset := len(data) - farisFooterLen - farisSignatureLen
	pos := farisFixedHeaderLen
	if pos+int(headerLen)+farisPayloadLenSize > sigOffset {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris header length %d exceeds file bounds", ErrInvalidFormat, headerLen)
	}
	headerBytes := data[pos : pos+int(headerLen)]
	pos += int(headerLen)

	payloadLen := binary.BigEndian.Uint64(data[pos : pos+farisPayloadLenSize])
	pos += farisPayloadLenSize
	if payloadLen > MaxFileBytes || uint64(sigOffset-pos) != payloadLen {
		return parsedSignedRaw{}, nil, fmt.Errorf("%w: .faris payload length %d does not match remaining frame bytes %d", ErrInvalidFormat, payloadLen, sigOffset-pos)
	}
	payload := data[pos:sigOffset]
	signature := data[sigOffset : sigOffset+farisSignatureLen]

	hdr, err := decodeStrictCanonicalJSON[SignedHeader](headerBytes)
	if err != nil {
		return parsedSignedRaw{}, nil, err
	}
	createdAt, expiresAt, hasExpiry, contentHashRaw, err := validateSignedHeader(hdr)
	if err != nil {
		return parsedSignedRaw{}, nil, err
	}
	if flags == FlagFarisDetached {
		if payloadLen != 0 {
			return parsedSignedRaw{}, nil, fmt.Errorf("%w: detached .faris must have payload_len=0, got %d", ErrInvalidFormat, payloadLen)
		}
	} else {
		if payloadLen != uint64(hdr.ContentSize) {
			return parsedSignedRaw{}, nil, fmt.Errorf("%w: embedded .faris payload_len %d != content_size %d", ErrInvalidFormat, payloadLen, hdr.ContentSize)
		}
	}

	return parsedSignedRaw{
		flags:       flags,
		headerBytes: headerBytes,
		header:      hdr,
		createdAt:   createdAt,
		expiresAt:   expiresAt,
		hasExpiry:   hasExpiry,
		payloadLen:  payloadLen,
		payload:     payload,
		signature:   signature,
		footerSum:   footerSum,
	}, contentHashRaw, nil
}

// Sign signs payload with signer's Nexum Ed25519 key and produces a canonical
// embedded or detached .faris file ("FARIS1\x00\x01").
func Sign(signer nex.Identity, payload []byte, opts SignOptions) ([]byte, error) {
	signerPub, err := validatePrivateKey(signer)
	if err != nil {
		return nil, err
	}
	if len(payload) > MaxFileBytes {
		return nil, fmt.Errorf("%w: payload size %d exceeds max %d", ErrInvalidFormat, len(payload), MaxFileBytes)
	}

	contentKind := opts.ContentKind
	if contentKind == "" {
		contentKind = ContentKindRaw
	}
	if !isValidContentKind(contentKind) {
		return nil, fmt.Errorf("%w: unsupported content_kind %q", ErrInvalidFormat, contentKind)
	}
	if err := validatePayloadForKind(contentKind, payload); err != nil {
		return nil, err
	}

	createdAt := opts.CreatedAtUTC
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	createdStr := createdAt.Format(time.RFC3339Nano)

	var (
		expiresAt  time.Time
		expiresStr string
		hasExpiry  bool
	)
	if !opts.ExpiresAtUTC.IsZero() {
		expiresAt = opts.ExpiresAtUTC.UTC()
		if !expiresAt.After(createdAt) {
			return nil, fmt.Errorf("%w: expires_at_utc must be strictly after created_at_utc", ErrInvalidFormat)
		}
		expiresStr = expiresAt.Format(time.RFC3339Nano)
		hasExpiry = true
	}

	if err := validateRetention(opts.Retention, createdAt, expiresAt, hasExpiry); err != nil {
		return nil, err
	}
	if err := validateLabels(opts.Labels); err != nil {
		return nil, err
	}

	contentHash := sha256.Sum256(payload)
	hdr := SignedHeader{
		Schema:              SignedSchema,
		SignerID:            signerPub.ID(),
		SignerEd25519SHA256: ed25519SHA256Hex(signerPub.Signing),
		SignerPublic:        clonePublic(signerPub),
		ContentKind:         contentKind,
		ContentSHA256:       hex.EncodeToString(contentHash[:]),
		ContentSize:         int64(len(payload)),
		CreatedAtUTC:        createdStr,
		ExpiresAtUTC:        expiresStr,
		Retention:           cloneRetention(opts.Retention),
		Labels:              cloneLabels(opts.Labels),
	}

	headerBytes, err := json.Marshal(hdr)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal .faris header: %v", ErrInvalidFormat, err)
	}
	if len(headerBytes) == 0 || len(headerBytes) > MaxSignedHeaderBytes {
		return nil, fmt.Errorf("%w: .faris header length %d outside [1, %d]", ErrInvalidFormat, len(headerBytes), MaxSignedHeaderBytes)
	}

	flags := FlagFarisEmbedded
	wirePayload := payload
	if opts.Detached {
		flags = FlagFarisDetached
		wirePayload = nil
	}

	sigInput := buildSignedSigInput(flags, headerBytes, uint64(len(payload)), contentHash[:])
	sig := ed25519.Sign(ed25519.PrivateKey(signer.Signing), sigInput)

	totalLen := uint64(farisFixedHeaderLen) + uint64(len(headerBytes)) + farisPayloadLenSize + uint64(len(wirePayload)) + farisSignatureLen + farisFooterLen
	if totalLen > MaxFileBytes {
		return nil, fmt.Errorf("%w: .faris wire size %d exceeds max %d", ErrInvalidFormat, totalLen, MaxFileBytes)
	}

	out := make([]byte, totalLen)
	copy(out[0:8], MagicFaris)
	binary.BigEndian.PutUint16(out[8:10], flags)
	binary.BigEndian.PutUint16(out[10:12], 0)
	binary.BigEndian.PutUint32(out[12:16], uint32(len(headerBytes)))

	pos := farisFixedHeaderLen
	pos += copy(out[pos:], headerBytes)
	binary.BigEndian.PutUint64(out[pos:pos+farisPayloadLenSize], uint64(len(wirePayload)))
	pos += farisPayloadLenSize
	pos += copy(out[pos:], wirePayload)
	pos += copy(out[pos:], sig)

	footer := sha256.Sum256(out[:pos])
	copy(out[pos:], footer[:])
	return out, nil
}

func verifySignedCommon(raw parsedSignedRaw, contentHashRaw, payload []byte, pinned nex.Public, now time.Time, includePayload bool) (SignedFile, error) {
	if err := validatePublicKey(pinned); err != nil {
		return SignedFile{}, err
	}
	if pinned.ID() != raw.header.SignerID ||
		ed25519SHA256Hex(pinned.Signing) != raw.header.SignerEd25519SHA256 ||
		!publicEqual(raw.header.SignerPublic, pinned) {
		return SignedFile{}, fmt.Errorf("%w: pinned signer public key does not match .faris header", ErrSignatureInvalid)
	}

	sigInput := buildSignedSigInput(raw.flags, raw.headerBytes, uint64(raw.header.ContentSize), contentHashRaw)
	if !ed25519.Verify(ed25519.PublicKey(pinned.Signing), sigInput, raw.signature) {
		return SignedFile{}, fmt.Errorf("%w: .faris Ed25519 signature verification failed", ErrSignatureInvalid)
	}

	if int64(len(payload)) != raw.header.ContentSize {
		return SignedFile{}, fmt.Errorf("%w: payload length %d != header content_size %d", ErrTampered, len(payload), raw.header.ContentSize)
	}
	actualHash := sha256.Sum256(payload)
	if subtle.ConstantTimeCompare(actualHash[:], contentHashRaw) != 1 {
		return SignedFile{}, fmt.Errorf("%w: payload SHA-256 mismatch", ErrTampered)
	}

	if err := validatePayloadForKind(raw.header.ContentKind, payload); err != nil {
		return SignedFile{}, err
	}

	checkNow := now
	if checkNow.IsZero() {
		checkNow = time.Now().UTC()
	} else {
		checkNow = checkNow.UTC()
	}
	if raw.hasExpiry && !checkNow.Before(raw.expiresAt) {
		return SignedFile{}, fmt.Errorf("%w: expired at %s (now=%s)", ErrExpired, raw.header.ExpiresAtUTC, checkNow.Format(time.RFC3339Nano))
	}

	var outPayload []byte
	if includePayload {
		outPayload = append([]byte(nil), payload...)
	}

	return SignedFile{
		Flags:        raw.flags,
		Header:       raw.header,
		Payload:      outPayload,
		Signature:    append([]byte(nil), raw.signature...),
		FooterSHA256: hex.EncodeToString(raw.footerSum[:]),
	}, nil
}

// VerifySigned verifies an embedded .faris file against a caller-pinned Nexum
// public key and evaluates expiry at now (defaulting to time.Now().UTC() when
// now is zero).
func VerifySigned(data []byte, pinned nex.Public, now time.Time) (SignedFile, error) {
	raw, contentHashRaw, err := parseSignedRaw(data)
	if err != nil {
		return SignedFile{}, err
	}
	if raw.flags != FlagFarisEmbedded {
		return SignedFile{}, fmt.Errorf("%w: .faris is detached; use VerifyDetached", ErrInvalidFormat)
	}
	return verifySignedCommon(raw, contentHashRaw, raw.payload, pinned, now, true)
}

// VerifyDetached verifies a detached .faris signature file against external
// payload bytes and a caller-pinned Nexum public key, evaluating expiry at now.
func VerifyDetached(sigData, payload []byte, pinned nex.Public, now time.Time) (SignedFile, error) {
	if len(payload) > MaxFileBytes {
		return SignedFile{}, fmt.Errorf("%w: detached payload size %d exceeds max %d", ErrInvalidFormat, len(payload), MaxFileBytes)
	}
	raw, contentHashRaw, err := parseSignedRaw(sigData)
	if err != nil {
		return SignedFile{}, err
	}
	if raw.flags != FlagFarisDetached {
		return SignedFile{}, fmt.Errorf("%w: .faris is embedded; use VerifySigned", ErrInvalidFormat)
	}
	return verifySignedCommon(raw, contentHashRaw, payload, pinned, now, false)
}
