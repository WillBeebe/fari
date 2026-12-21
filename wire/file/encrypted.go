package file

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	farixFixedHeaderLen   = 16 // Magic(8) + Flags(2) + Reserved(2) + HeaderLen(4)
	farixPayloadNonceLen  = 12
	farixCiphertextLenPos = 8
	farixOuterSigLen      = ed25519.SignatureSize // 64
	farixFooterLen        = 32
	farixMinCiphertextLen = 16 // AES-256-GCM tag overhead
	farixMaxCiphertextLen = uint64(MaxFileBytes) + 65536
	farixMinLen           = farixFixedHeaderLen + 1 + farixPayloadNonceLen + farixCiphertextLenPos + farixMinCiphertextLen + farixOuterSigLen + farixFooterLen

	farixWrapInfoPrefix    = "fari/file/v1/cek-wrap\x00"
	farixWrapAADPrefix     = "fari/file/v1/wrap-aad\x00"
	farixPayloadInfoPrefix = "fari/file/v1/payload-key\x00"
	farixPayloadAADPrefix  = "fari/file/v1/payload-aad\x00"
	farixOuterSigDomain    = "fari/file/encrypted/v1\x00"
)

type parsedRecipientSlot struct {
	slot       RecipientSlot
	ephPub     []byte
	wrapNonce  []byte
	wrappedCEK []byte
}

type parsedEncryptedRaw struct {
	flags         uint16
	headerBytes   []byte
	header        EncryptedHeader
	slots         []parsedRecipientSlot
	createdAt     time.Time
	expiresAt     time.Time
	hasExpiry     bool
	payloadNonce  []byte
	ciphertextLen uint64
	ciphertext    []byte
	outerSig      []byte
	footerSum     [32]byte
}

func buildWrapInfo(fileID, senderID, recipientID string) string {
	return farixWrapInfoPrefix + fileID + "\x00" + senderID + "\x00" + recipientID
}

func buildWrapAAD(fileID, senderID, recipientID, createdAtUTC, expiresAtUTC string) []byte {
	return []byte(farixWrapAADPrefix + fileID + "\x00" + senderID + "\x00" + recipientID + "\x00" + CipherSuite + "\x00" + createdAtUTC + "\x00" + expiresAtUTC)
}

func buildPayloadInfo(fileID, senderID string) string {
	return farixPayloadInfoPrefix + fileID + "\x00" + senderID
}

func buildPayloadAAD(headerDigest, payloadNonce []byte) []byte {
	buf := make([]byte, 0, len(farixPayloadAADPrefix)+len(headerDigest)+len(payloadNonce))
	buf = append(buf, farixPayloadAADPrefix...)
	buf = append(buf, headerDigest...)
	buf = append(buf, payloadNonce...)
	return buf
}

func buildEncryptedSigInput(flags uint16, headerBytes, payloadNonce []byte, ciphertextLen uint64, ciphertextSHA256Raw []byte) []byte {
	buf := make([]byte, 0, len(farixOuterSigDomain)+2+4+len(headerBytes)+len(payloadNonce)+8+32)
	buf = append(buf, farixOuterSigDomain...)
	var tmp2 [2]byte
	binary.BigEndian.PutUint16(tmp2[:], flags)
	buf = append(buf, tmp2[:]...)
	var tmp4 [4]byte
	binary.BigEndian.PutUint32(tmp4[:], uint32(len(headerBytes)))
	buf = append(buf, tmp4[:]...)
	buf = append(buf, headerBytes...)
	buf = append(buf, payloadNonce...)
	var tmp8 [8]byte
	binary.BigEndian.PutUint64(tmp8[:], ciphertextLen)
	buf = append(buf, tmp8[:]...)
	buf = append(buf, ciphertextSHA256Raw...)
	return buf
}

func validateEncryptedHeader(hdr EncryptedHeader) (createdAt, expiresAt time.Time, hasExpiry bool, slots []parsedRecipientSlot, err error) {
	if hdr.Schema != EncryptedSchema {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: unexpected .farix schema %q", ErrInvalidFormat, hdr.Schema)
	}
	if err := validateLowerHex(hdr.FileID, 32); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: file_id: %v", ErrInvalidFormat, err)
	}
	if err := validatePublicKey(hdr.SenderPublic); err != nil {
		return time.Time{}, time.Time{}, false, nil, err
	}
	if err := validateSHA256Hex(hdr.SenderID); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: sender_id: %v", ErrInvalidFormat, err)
	}
	if hdr.SenderID != hdr.SenderPublic.ID() {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: sender_id does not match sender_public", ErrInvalidFormat)
	}
	if err := validateSHA256Hex(hdr.SenderEd25519SHA256); err != nil {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: sender_ed25519_sha256: %v", ErrInvalidFormat, err)
	}
	if hdr.SenderEd25519SHA256 != ed25519SHA256Hex(hdr.SenderPublic.Signing) {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: sender_ed25519_sha256 does not match sender_public", ErrInvalidFormat)
	}
	if hdr.CipherSuite != CipherSuite {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: unsupported cipher_suite %q", ErrInvalidFormat, hdr.CipherSuite)
	}
	if hdr.InnerKind != "faris" {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: unsupported inner_kind %q", ErrInvalidFormat, hdr.InnerKind)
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
	if len(hdr.Recipients) == 0 || len(hdr.Recipients) > MaxRecipients {
		return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipient count %d outside [1, %d]", ErrInvalidFormat, len(hdr.Recipients), MaxRecipients)
	}

	slots = make([]parsedRecipientSlot, len(hdr.Recipients))
	for i, slot := range hdr.Recipients {
		if err := validateSHA256Hex(slot.RecipientID); err != nil {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipient[%d].recipient_id: %v", ErrInvalidFormat, i, err)
		}
		if i > 0 && slot.RecipientID <= hdr.Recipients[i-1].RecipientID {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipients must be strictly sorted ascending and unique", ErrInvalidFormat)
		}
		ephPub, err := decodeStrictBase64(slot.EphemeralX25519, 32)
		if err != nil {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipient[%d].ephemeral_x25519_b64: %v", ErrInvalidFormat, i, err)
		}
		wrapNonce, err := decodeStrictBase64(slot.WrapNonce, 12)
		if err != nil {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipient[%d].wrap_nonce_b64: %v", ErrInvalidFormat, i, err)
		}
		wrappedCEK, err := decodeStrictBase64(slot.WrappedCEK, 48)
		if err != nil {
			return time.Time{}, time.Time{}, false, nil, fmt.Errorf("%w: recipient[%d].wrapped_cek_b64: %v", ErrInvalidFormat, i, err)
		}
		slots[i] = parsedRecipientSlot{
			slot:       slot,
			ephPub:     ephPub,
			wrapNonce:  wrapNonce,
			wrappedCEK: wrappedCEK,
		}
	}

	return createdAt, expiresAt, hasExpiry, slots, nil
}

func parseEncryptedRaw(data []byte) (parsedEncryptedRaw, error) {
	if len(data) < len(MagicFarix) || string(data[:8]) != MagicFarix {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: expected .farix magic", ErrInvalidMagic)
	}
	if len(data) > MaxFileBytes {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix size %d exceeds max %d", ErrInvalidFormat, len(data), MaxFileBytes)
	}
	if len(data) < farixMinLen {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: truncated .farix file", ErrInvalidFormat)
	}

	footerSum, err := verifyFooterSHA256(data)
	if err != nil {
		return parsedEncryptedRaw{}, err
	}

	flags := binary.BigEndian.Uint16(data[8:10])
	if flags != 0 {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix flags must be 0, got 0x%04x", ErrInvalidFormat, flags)
	}
	reserved := binary.BigEndian.Uint16(data[10:12])
	if reserved != 0 {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix reserved field must be 0, got 0x%04x", ErrInvalidFormat, reserved)
	}
	headerLen := binary.BigEndian.Uint32(data[12:16])
	if headerLen == 0 || headerLen > MaxEncryptedHeaderBytes {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix header length %d outside [1, %d]", ErrInvalidFormat, headerLen, MaxEncryptedHeaderBytes)
	}

	sigOffset := len(data) - farixFooterLen - farixOuterSigLen
	pos := farixFixedHeaderLen
	if pos+int(headerLen)+farixPayloadNonceLen+farixCiphertextLenPos > sigOffset {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix header length %d exceeds file bounds", ErrInvalidFormat, headerLen)
	}
	headerBytes := data[pos : pos+int(headerLen)]
	pos += int(headerLen)

	payloadNonce := data[pos : pos+farixPayloadNonceLen]
	pos += farixPayloadNonceLen

	ciphertextLen := binary.BigEndian.Uint64(data[pos : pos+farixCiphertextLenPos])
	pos += farixCiphertextLenPos
	if ciphertextLen < farixMinCiphertextLen || ciphertextLen > farixMaxCiphertextLen {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix ciphertext length %d outside [%d, %d]", ErrInvalidFormat, ciphertextLen, farixMinCiphertextLen, farixMaxCiphertextLen)
	}
	if uint64(sigOffset-pos) != ciphertextLen {
		return parsedEncryptedRaw{}, fmt.Errorf("%w: .farix ciphertext length %d does not match remaining frame bytes %d", ErrInvalidFormat, ciphertextLen, sigOffset-pos)
	}

	ciphertext := data[pos:sigOffset]
	outerSig := data[sigOffset : sigOffset+farixOuterSigLen]

	hdr, err := decodeStrictCanonicalJSON[EncryptedHeader](headerBytes)
	if err != nil {
		return parsedEncryptedRaw{}, err
	}
	createdAt, expiresAt, hasExpiry, slots, err := validateEncryptedHeader(hdr)
	if err != nil {
		return parsedEncryptedRaw{}, err
	}

	return parsedEncryptedRaw{
		flags:         flags,
		headerBytes:   headerBytes,
		header:        hdr,
		slots:         slots,
		createdAt:     createdAt,
		expiresAt:     expiresAt,
		hasExpiry:     hasExpiry,
		payloadNonce:  payloadNonce,
		ciphertextLen: ciphertextLen,
		ciphertext:    ciphertext,
		outerSig:      outerSig,
		footerSum:     footerSum,
	}, nil
}

// Encrypt signs payload into an inner embedded .faris using sender and encrypts
// it into a multi-recipient .farix file ("FARIX1\x00\x01") using X25519 +
// HKDF-SHA256 + AES-256-GCM with an outer sender Ed25519 signature.
// Duplicate recipient IDs or duplicate X25519 encryption keys are rejected with
// ErrInvalidFormat.
func Encrypt(sender nex.Identity, recipients []nex.Public, payload []byte, opts EncryptOptions) ([]byte, error) {
	senderPub, err := validatePrivateKey(sender)
	if err != nil {
		return nil, err
	}
	if len(recipients) == 0 || len(recipients) > MaxRecipients {
		return nil, fmt.Errorf("%w: recipient count %d outside [1, %d]", ErrInvalidFormat, len(recipients), MaxRecipients)
	}

	type sortedRecipient struct {
		id  string
		pub nex.Public
	}
	seenID := make(map[string]struct{}, len(recipients))
	seenEnc := make(map[[32]byte]struct{}, len(recipients))
	ordered := make([]sortedRecipient, 0, len(recipients))
	for i, r := range recipients {
		if err := validatePublicKey(r); err != nil {
			return nil, fmt.Errorf("%w: recipient %d: %v", ErrInvalidFormat, i, err)
		}
		rid := r.ID()
		if _, dup := seenID[rid]; dup {
			return nil, fmt.Errorf("%w: duplicate recipient ID %s", ErrInvalidFormat, rid)
		}
		var encKey [32]byte
		copy(encKey[:], r.Encryption)
		if _, dup := seenEnc[encKey]; dup {
			return nil, fmt.Errorf("%w: duplicate recipient X25519 encryption key for %s", ErrInvalidFormat, rid)
		}
		seenID[rid] = struct{}{}
		seenEnc[encKey] = struct{}{}
		ordered = append(ordered, sortedRecipient{id: rid, pub: clonePublic(r)})
	}
	slices.SortFunc(ordered, func(a, b sortedRecipient) int {
		return strings.Compare(a.id, b.id)
	})

	createdAt := opts.CreatedAtUTC
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	createdAtUTC := createdAt.Format(time.RFC3339Nano)

	var expiresAtUTC string
	if !opts.ExpiresAtUTC.IsZero() {
		exp := opts.ExpiresAtUTC.UTC()
		if !exp.After(createdAt) {
			return nil, fmt.Errorf("%w: expires_at_utc must be strictly after created_at_utc", ErrInvalidFormat)
		}
		expiresAtUTC = exp.Format(time.RFC3339Nano)
	}

	// Step 1: Sign inner embedded .faris with identical timestamps and retention.
	innerFaris, err := Sign(sender, payload, SignOptions{
		ContentKind:  opts.ContentKind,
		Detached:     false,
		CreatedAtUTC: createdAt,
		ExpiresAtUTC: opts.ExpiresAtUTC,
		Retention:    opts.Retention,
		Labels:       opts.Labels,
	})
	if err != nil {
		return nil, err
	}

	rng := opts.Rand
	if rng == nil {
		rng = rand.Reader
	}

	// Step 2: Deterministic RNG draw order: FileID (unless FixedFileID with Rand!=nil) -> CEK -> PayloadNonce.
	var fileIDBytes [16]byte
	if opts.Rand != nil && opts.FixedFileID != nil {
		fileIDBytes = *opts.FixedFileID
	} else {
		if _, err := io.ReadFull(rng, fileIDBytes[:]); err != nil {
			return nil, fmt.Errorf("%w: read file_id randomness: %v", ErrInvalidFormat, err)
		}
	}
	fileID := hex.EncodeToString(fileIDBytes[:])

	cek := make([]byte, 32)
	defer clear(cek)
	if _, err := io.ReadFull(rng, cek); err != nil {
		return nil, fmt.Errorf("%w: read CEK randomness: %v", ErrInvalidFormat, err)
	}

	payloadNonce := make([]byte, farixPayloadNonceLen)
	if _, err := io.ReadFull(rng, payloadNonce); err != nil {
		return nil, fmt.Errorf("%w: read payload nonce randomness: %v", ErrInvalidFormat, err)
	}

	senderID := senderPub.ID()
	recipientSlots := make([]RecipientSlot, 0, len(ordered))
	for _, rec := range ordered {
		var ephPriv *ecdh.PrivateKey
		if opts.Rand != nil {
			var ephRaw [32]byte
			if _, err := io.ReadFull(rng, ephRaw[:]); err != nil {
				clear(ephRaw[:])
				return nil, fmt.Errorf("%w: read ephemeral X25519 randomness: %v", ErrInvalidFormat, err)
			}
			ephPriv, err = ecdh.X25519().NewPrivateKey(ephRaw[:])
			clear(ephRaw[:])
		} else {
			ephPriv, err = ecdh.X25519().GenerateKey(rand.Reader)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: generate ephemeral X25519 key: %v", ErrInvalidFormat, err)
		}
		ephPubBytes := ephPriv.PublicKey().Bytes()

		wrapNonce := make([]byte, 12)
		if _, err := io.ReadFull(rng, wrapNonce); err != nil {
			return nil, fmt.Errorf("%w: read wrap nonce randomness: %v", ErrInvalidFormat, err)
		}

		recECDHPub, err := ecdh.X25519().NewPublicKey(rec.pub.Encryption)
		if err != nil {
			return nil, fmt.Errorf("%w: recipient X25519 key: %v", ErrInvalidFormat, err)
		}
		ss, err := ephPriv.ECDH(recECDHPub)
		if err != nil || allZeroBytes(ss) {
			clear(ss)
			return nil, fmt.Errorf("%w: X25519 ECDH failed for recipient %s", ErrInvalidFormat, rec.id)
		}

		salt := make([]byte, 0, len(ephPubBytes)+len(rec.pub.Encryption))
		salt = append(salt, ephPubBytes...)
		salt = append(salt, rec.pub.Encryption...)

		kek, err := hkdf.Key(sha256.New, ss, salt, buildWrapInfo(fileID, senderID, rec.id), 32)
		clear(ss)
		if err != nil {
			clear(kek)
			return nil, fmt.Errorf("%w: derive KEK: %v", ErrInvalidFormat, err)
		}

		gcm, err := newAES256GCM(kek)
		if err != nil {
			clear(kek)
			return nil, err
		}
		wrapAAD := buildWrapAAD(fileID, senderID, rec.id, createdAtUTC, expiresAtUTC)
		wrappedCEK := gcm.Seal(nil, wrapNonce, cek, wrapAAD)
		clear(kek)

		recipientSlots = append(recipientSlots, RecipientSlot{
			RecipientID:     rec.id,
			EphemeralX25519: base64.StdEncoding.EncodeToString(ephPubBytes),
			WrapNonce:       base64.StdEncoding.EncodeToString(wrapNonce),
			WrappedCEK:      base64.StdEncoding.EncodeToString(wrappedCEK),
		})
	}

	hdr := EncryptedHeader{
		Schema:              EncryptedSchema,
		FileID:              fileID,
		SenderID:            senderID,
		SenderEd25519SHA256: ed25519SHA256Hex(senderPub.Signing),
		SenderPublic:        clonePublic(senderPub),
		CipherSuite:         CipherSuite,
		InnerKind:           "faris",
		CreatedAtUTC:        createdAtUTC,
		ExpiresAtUTC:        expiresAtUTC,
		Retention:           cloneRetention(opts.Retention),
		Recipients:          recipientSlots,
	}
	headerBytes, err := json.Marshal(hdr)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal .farix header: %v", ErrInvalidFormat, err)
	}
	if len(headerBytes) == 0 || len(headerBytes) > MaxEncryptedHeaderBytes {
		return nil, fmt.Errorf("%w: .farix header length %d outside [1, %d]", ErrInvalidFormat, len(headerBytes), MaxEncryptedHeaderBytes)
	}

	headerDigest := sha256.Sum256(headerBytes)
	payloadKey, err := hkdf.Key(sha256.New, cek, payloadNonce, buildPayloadInfo(fileID, senderID), 32)
	clear(cek)
	if err != nil {
		clear(payloadKey)
		return nil, fmt.Errorf("%w: derive payload key: %v", ErrInvalidFormat, err)
	}
	defer clear(payloadKey)

	payloadGCM, err := newAES256GCM(payloadKey)
	if err != nil {
		return nil, err
	}
	payloadAAD := buildPayloadAAD(headerDigest[:], payloadNonce)
	ciphertext := payloadGCM.Seal(nil, payloadNonce, innerFaris, payloadAAD)
	clear(payloadKey)

	if uint64(len(ciphertext)) > farixMaxCiphertextLen {
		return nil, fmt.Errorf("%w: .farix ciphertext size %d exceeds max %d", ErrInvalidFormat, len(ciphertext), farixMaxCiphertextLen)
	}
	ctHash := sha256.Sum256(ciphertext)
	outerSigInput := buildEncryptedSigInput(0, headerBytes, payloadNonce, uint64(len(ciphertext)), ctHash[:])
	outerSig := ed25519.Sign(ed25519.PrivateKey(sender.Signing), outerSigInput)

	totalLen := uint64(farixFixedHeaderLen) + uint64(len(headerBytes)) + farixPayloadNonceLen + farixCiphertextLenPos + uint64(len(ciphertext)) + farixOuterSigLen + farixFooterLen
	if totalLen > MaxFileBytes {
		return nil, fmt.Errorf("%w: .farix wire size %d exceeds max %d", ErrInvalidFormat, totalLen, MaxFileBytes)
	}

	out := make([]byte, totalLen)
	copy(out[0:8], MagicFarix)
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], 0)
	binary.BigEndian.PutUint32(out[12:16], uint32(len(headerBytes)))

	pos := farixFixedHeaderLen
	pos += copy(out[pos:], headerBytes)
	pos += copy(out[pos:], payloadNonce)
	binary.BigEndian.PutUint64(out[pos:pos+farixCiphertextLenPos], uint64(len(ciphertext)))
	pos += farixCiphertextLenPos
	pos += copy(out[pos:], ciphertext)
	pos += copy(out[pos:], outerSig)

	footer := sha256.Sum256(out[:pos])
	copy(out[pos:], footer[:])
	return out, nil
}

// Decrypt verifies and decrypts a .farix file fail-closed:
//  1. Validates framing, bounds, footer SHA-256, and strict canonical header.
//  2. Enforces expiry at now (before ECDH/GCM).
//  3. Verifies the outer Ed25519 signature against pinnedSender BEFORE ECDH/GCM.
//  4. Locates recipient's slot, unwraps the CEK, and decrypts the inner .faris.
//  5. Verifies the inner .faris against pinnedSender and enforces identical
//     signer, timestamps, and retention policy between inner and outer headers.
func Decrypt(data []byte, recipient nex.Identity, pinnedSender nex.Public, now time.Time) (SignedFile, EncryptedFile, error) {
	recipientPub, err := validatePrivateKey(recipient)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}
	if err := validatePublicKey(pinnedSender); err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}

	raw, err := parseEncryptedRaw(data)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}

	checkNow := now
	if checkNow.IsZero() {
		checkNow = time.Now().UTC()
	} else {
		checkNow = checkNow.UTC()
	}

	// Enforce expiry BEFORE key unwrap or ECDH.
	if raw.hasExpiry && !checkNow.Before(raw.expiresAt) {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: expired at %s (now=%s)", ErrExpired, raw.header.ExpiresAtUTC, checkNow.Format(time.RFC3339Nano))
	}

	// Verify pinned sender and outer Ed25519 signature BEFORE any ECDH/GCM.
	if pinnedSender.ID() != raw.header.SenderID ||
		ed25519SHA256Hex(pinnedSender.Signing) != raw.header.SenderEd25519SHA256 ||
		!publicEqual(raw.header.SenderPublic, pinnedSender) {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: pinned sender public key does not match .farix header", ErrSignatureInvalid)
	}
	ctHash := sha256.Sum256(raw.ciphertext)
	outerSigInput := buildEncryptedSigInput(raw.flags, raw.headerBytes, raw.payloadNonce, raw.ciphertextLen, ctHash[:])
	if !ed25519.Verify(ed25519.PublicKey(pinnedSender.Signing), outerSigInput, raw.outerSig) {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: .farix outer Ed25519 signature verification failed", ErrSignatureInvalid)
	}

	// Locate recipient slot.
	recipientID := recipientPub.ID()
	var matched *parsedRecipientSlot
	for i := range raw.slots {
		if raw.slots[i].slot.RecipientID == recipientID {
			matched = &raw.slots[i]
			break
		}
	}
	if matched == nil {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: recipient %s not present in .farix header", ErrRecipientNotFound, recipientID)
	}

	// Unwrap CEK with X25519 + HKDF-SHA256 + AES-256-GCM.
	recECDHPriv, err := ecdh.X25519().NewPrivateKey(recipient.Encryption)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: recipient X25519 private key: %v", ErrInvalidFormat, err)
	}
	ephPub, err := ecdh.X25519().NewPublicKey(matched.ephPub)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: ephemeral X25519 key: %v", ErrTampered, err)
	}
	ss, err := recECDHPriv.ECDH(ephPub)
	if err != nil || allZeroBytes(ss) {
		clear(ss)
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: X25519 ECDH failed", ErrTampered)
	}
	defer clear(ss)

	salt := make([]byte, 0, len(matched.ephPub)+len(recipientPub.Encryption))
	salt = append(salt, matched.ephPub...)
	salt = append(salt, recipientPub.Encryption...)

	kek, err := hkdf.Key(sha256.New, ss, salt, buildWrapInfo(raw.header.FileID, raw.header.SenderID, recipientID), 32)
	clear(ss)
	if err != nil {
		clear(kek)
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: derive KEK: %v", ErrTampered, err)
	}
	defer clear(kek)

	wrapGCM, err := newAES256GCM(kek)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}
	wrapAAD := buildWrapAAD(raw.header.FileID, raw.header.SenderID, recipientID, raw.header.CreatedAtUTC, raw.header.ExpiresAtUTC)
	cek, err := wrapGCM.Open(nil, matched.wrapNonce, matched.wrappedCEK, wrapAAD)
	clear(kek)
	if err != nil || len(cek) != 32 {
		clear(cek)
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: failed to unwrap CEK", ErrTampered)
	}
	defer clear(cek)

	// Decrypt inner .faris payload with header-bound AAD.
	headerDigest := sha256.Sum256(raw.headerBytes)
	payloadKey, err := hkdf.Key(sha256.New, cek, raw.payloadNonce, buildPayloadInfo(raw.header.FileID, raw.header.SenderID), 32)
	clear(cek)
	if err != nil {
		clear(payloadKey)
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: derive payload key: %v", ErrTampered, err)
	}
	defer clear(payloadKey)

	payloadGCM, err := newAES256GCM(payloadKey)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}
	payloadAAD := buildPayloadAAD(headerDigest[:], raw.payloadNonce)
	innerFaris, err := payloadGCM.Open(nil, raw.payloadNonce, raw.ciphertext, payloadAAD)
	clear(payloadKey)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: failed to decrypt .farix ciphertext", ErrTampered)
	}

	// Parse inner .faris first so an inner signer swap reports ErrSignerMismatch
	// distinctly from an unauthenticated signature failure.
	innerRaw, contentHashRaw, err := parseSignedRaw(innerFaris)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}
	if innerRaw.flags != FlagFarisEmbedded {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: inner .faris must be embedded (flags=0)", ErrInvalidFormat)
	}
	if innerRaw.header.SignerID != raw.header.SenderID ||
		innerRaw.header.SignerEd25519SHA256 != raw.header.SenderEd25519SHA256 ||
		!publicEqual(innerRaw.header.SignerPublic, raw.header.SenderPublic) {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: inner .faris signer (%s) != outer .farix sender (%s)", ErrSignerMismatch, innerRaw.header.SignerID, raw.header.SenderID)
	}

	sf, err := verifySignedCommon(innerRaw, contentHashRaw, innerRaw.payload, pinnedSender, checkNow, true)
	if err != nil {
		return SignedFile{}, EncryptedFile{}, err
	}

	if sf.Header.CreatedAtUTC != raw.header.CreatedAtUTC ||
		sf.Header.ExpiresAtUTC != raw.header.ExpiresAtUTC ||
		!retentionEqual(sf.Header.Retention, raw.header.Retention) {
		return SignedFile{}, EncryptedFile{}, fmt.Errorf("%w: %w: inner .faris timestamps or retention policy differ from outer .farix header", ErrSignerMismatch, ErrTampered)
	}

	ef := EncryptedFile{
		Header:         raw.header,
		PayloadNonce:   append([]byte(nil), raw.payloadNonce...),
		CiphertextLen:  raw.ciphertextLen,
		OuterSignature: append([]byte(nil), raw.outerSig...),
		FooterSHA256:   hex.EncodeToString(raw.footerSum[:]),
	}
	return sf, ef, nil
}
