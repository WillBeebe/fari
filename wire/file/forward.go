package file

import (
	"os"
	"time"

	farifile "github.com/WillBeebe/fari/file"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	// Wire magic headers (8 bytes each).
	MagicFarib = farifile.MagicFarib
	MagicFaris = farifile.MagicFaris
	MagicFarix = farifile.MagicFarix

	// Canonical format schemas.
	TextSchema      = farifile.TextSchema
	BinarySchema    = farifile.BinarySchema
	SignedSchema    = farifile.SignedSchema
	EncryptedSchema = farifile.EncryptedSchema

	// CipherSuite identifies the .farix multi-recipient AEAD key-wrap and
	// payload encryption suite.
	CipherSuite = farifile.CipherSuite

	// Format and parser safety limits.
	MaxFileBytes            = farifile.MaxFileBytes
	MaxFrameBytes           = farifile.MaxFrameBytes
	MaxFrames               = farifile.MaxFrames
	MaxBinaryMetaBytes      = farifile.MaxBinaryMetaBytes
	MaxSignedHeaderBytes    = farifile.MaxSignedHeaderBytes
	MaxEncryptedHeaderBytes = farifile.MaxEncryptedHeaderBytes
	MaxRecipients           = farifile.MaxRecipients
	MaxLabels               = farifile.MaxLabels

	// .farib header flags (bits 2..15 are reserved and must be 0).
	FlagFaribHasUTF8 = farifile.FlagFaribHasUTF8
	FlagFaribPacked  = farifile.FlagFaribPacked

	// .faris header flags (bits 1..15 are reserved and must be 0).
	FlagFarisEmbedded = farifile.FlagFarisEmbedded
	FlagFarisDetached = farifile.FlagFarisDetached

	// .farib frame kinds.
	FrameFariUTF8        = farifile.FrameFariUTF8
	FrameFari4Canon      = farifile.FrameFari4Canon
	FramePacked1         = farifile.FramePacked1
	FrameTimelineGorilla = farifile.FrameTimelineGorilla
	FrameRawBytes        = farifile.FrameRawBytes

	// .faris content kinds.
	ContentKindFari            = farifile.ContentKindFari
	ContentKindFarib           = farifile.ContentKindFarib
	ContentKindRaw             = farifile.ContentKindRaw
	ContentKindSpeculumCapsule = farifile.ContentKindSpeculumCapsule
	ContentKindAttestation     = farifile.ContentKindAttestation

	// Retention policy modes.
	RetentionEphemeral = farifile.RetentionEphemeral
	RetentionStandard  = farifile.RetentionStandard
	RetentionArchival  = farifile.RetentionArchival
	RetentionPinned    = farifile.RetentionPinned
)

var (
	// ErrInvalidMagic reports an unrecognized or mismatched 8-byte wire magic.
	ErrInvalidMagic = farifile.ErrInvalidMagic

	// ErrInvalidFormat reports malformed framing, out-of-range bounds, bad
	// timestamps/keys, duplicate recipients, or non-canonical/duplicate JSON.
	ErrInvalidFormat = farifile.ErrInvalidFormat

	// ErrTampered reports a SHA-256 footer/frame/content digest mismatch or
	// AES-GCM authentication tag failure.
	ErrTampered = farifile.ErrTampered

	// ErrSignatureInvalid reports an Ed25519 signature verification failure or
	// pinned signer mismatch during .faris or outer .farix verification.
	ErrSignatureInvalid = farifile.ErrSignatureInvalid

	// ErrExpired reports that the file's expires_at_utc timestamp has been
	// reached or passed at verification/decryption time.
	ErrExpired = farifile.ErrExpired

	// ErrRecipientNotFound reports that the recipient identity does not have a
	// matching RecipientSlot in an encrypted .farix header.
	ErrRecipientNotFound = farifile.ErrRecipientNotFound

	// ErrRetentionViolation reports an invalid or contradictory RetentionPolicy.
	ErrRetentionViolation = farifile.ErrRetentionViolation

	// ErrSignerMismatch reports that the inner .faris signer, expiry, or
	// retention metadata inside a .farix container does not match the outer
	// authenticated header.
	ErrSignerMismatch = farifile.ErrSignerMismatch
)

// Type aliases preserve exact Go type identity with github.com/WillBeebe/fari/file.
type (
	Metadata        = farifile.Metadata
	Frame           = farifile.Frame
	BinaryFile      = farifile.BinaryFile
	RetentionPolicy = farifile.RetentionPolicy
	SignedHeader    = farifile.SignedHeader
	SignOptions     = farifile.SignOptions
	SignedFile      = farifile.SignedFile
	RecipientSlot   = farifile.RecipientSlot
	EncryptedHeader = farifile.EncryptedHeader
	EncryptOptions  = farifile.EncryptOptions
	EncryptedFile   = farifile.EncryptedFile
	InspectSummary  = farifile.InspectSummary
)

// CanonicalizeFari validates and canonicalizes a UTF-8 .fari text source.
func CanonicalizeFari(src []byte) ([]byte, string, error) {
	return farifile.CanonicalizeFari(src)
}

// EncodeBinary deterministically encodes bf into the canonical .farib wire format.
func EncodeBinary(bf BinaryFile) ([]byte, error) {
	return farifile.EncodeBinary(bf)
}

// DecodeBinary strictly parses and verifies a canonical .farib file.
func DecodeBinary(data []byte) (BinaryFile, error) {
	return farifile.DecodeBinary(data)
}

// Sign signs payload with signer's Nexum Ed25519 key into a .faris container.
func Sign(signer nex.Identity, payload []byte, opts SignOptions) ([]byte, error) {
	return farifile.Sign(signer, payload, opts)
}

// VerifySigned verifies an embedded .faris file against pinned and now.
func VerifySigned(data []byte, pinned nex.Public, now time.Time) (SignedFile, error) {
	return farifile.VerifySigned(data, pinned, now)
}

// VerifyDetached verifies a detached .faris signature against external payload.
func VerifyDetached(sigData, payload []byte, pinned nex.Public, now time.Time) (SignedFile, error) {
	return farifile.VerifyDetached(sigData, payload, pinned, now)
}

// Encrypt signs and encrypts payload into a multi-recipient .farix file.
func Encrypt(sender nex.Identity, recipients []nex.Public, payload []byte, opts EncryptOptions) ([]byte, error) {
	return farifile.Encrypt(sender, recipients, payload, opts)
}

// Decrypt verifies and decrypts a .farix file fail-closed.
func Decrypt(data []byte, recipient nex.Identity, pinnedSender nex.Public, now time.Time) (SignedFile, EncryptedFile, error) {
	return farifile.Decrypt(data, recipient, pinnedSender, now)
}

// Inspect performs non-cryptographic format detection and structural inspection.
func Inspect(data []byte) (InspectSummary, error) {
	return farifile.Inspect(data)
}

// ReadFileSafe reads a regular local file up to maxBytes safely.
func ReadFileSafe(path string, maxBytes int64) ([]byte, error) {
	return farifile.ReadFileSafe(path, maxBytes)
}

// WriteFileSafe atomically publishes data to path safely.
func WriteFileSafe(path string, data []byte, perm os.FileMode, force bool) error {
	return farifile.WriteFileSafe(path, data, perm, force)
}
