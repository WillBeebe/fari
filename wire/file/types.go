package file

import (
	"errors"
	"io"
	"time"

	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	// Wire magic headers (8 bytes each).
	MagicFarib = "FARIB1\x00\x01"
	MagicFaris = "FARIS1\x00\x01"
	MagicFarix = "FARIX1\x00\x01"

	// Canonical format schemas.
	TextSchema      = "fari/file/text/v1"
	BinarySchema    = "fari/file/binary/v1"
	SignedSchema    = "fari/file/signed/v1"
	EncryptedSchema = "fari/file/encrypted/v1"

	// CipherSuite identifies the .farix multi-recipient AEAD key-wrap and
	// payload encryption suite.
	CipherSuite = "X25519-HKDF-SHA256-AES-256-GCM"

	// Format and parser safety limits.
	MaxFileBytes            = 64 << 20 // 64 MiB
	MaxFrameBytes           = 16 << 20 // 16 MiB
	MaxFrames               = 65536
	MaxBinaryMetaBytes      = 16384
	MaxSignedHeaderBytes    = 65536
	MaxEncryptedHeaderBytes = 1 << 20 // 1 MiB
	MaxRecipients           = 256
	MaxLabels               = 32

	// .farib header flags (bits 2..15 are reserved and must be 0).
	FlagFaribHasUTF8 uint16 = 0x0001
	FlagFaribPacked  uint16 = 0x0002

	// .faris header flags (bits 1..15 are reserved and must be 0).
	FlagFarisEmbedded uint16 = 0x0000
	FlagFarisDetached uint16 = 0x0001

	// .farib frame kinds.
	FrameFariUTF8        uint16 = 1
	FrameFari4Canon      uint16 = 2
	FramePacked1         uint16 = 3
	FrameTimelineGorilla uint16 = 4
	FrameRawBytes        uint16 = 5

	// .faris content kinds.
	ContentKindFari            = "fari"
	ContentKindFarib           = "farib"
	ContentKindRaw             = "raw"
	ContentKindSpeculumCapsule = "speculum-capsule"
	ContentKindAttestation     = "attestation"

	// Retention policy modes.
	RetentionEphemeral = "ephemeral"
	RetentionStandard  = "standard"
	RetentionArchival  = "archival"
	RetentionPinned    = "pinned"
)

var (
	// ErrInvalidMagic reports an unrecognized or mismatched 8-byte wire magic.
	ErrInvalidMagic = errors.New("farifile: invalid magic")

	// ErrInvalidFormat reports malformed framing, out-of-range bounds, bad
	// timestamps/keys, duplicate recipients, or non-canonical/duplicate JSON.
	ErrInvalidFormat = errors.New("farifile: invalid format")

	// ErrTampered reports a SHA-256 footer/frame/content digest mismatch or
	// AES-GCM authentication tag failure.
	ErrTampered = errors.New("farifile: tampered data")

	// ErrSignatureInvalid reports an Ed25519 signature verification failure or
	// pinned signer mismatch during .faris or outer .farix verification.
	ErrSignatureInvalid = errors.New("farifile: signature invalid")

	// ErrExpired reports that the file's expires_at_utc timestamp has been
	// reached or passed at verification/decryption time.
	ErrExpired = errors.New("farifile: file expired")

	// ErrRecipientNotFound reports that the recipient identity does not have a
	// matching RecipientSlot in an encrypted .farix header.
	ErrRecipientNotFound = errors.New("farifile: recipient not found")

	// ErrRetentionViolation reports an invalid or contradictory RetentionPolicy.
	ErrRetentionViolation = errors.New("farifile: retention policy violation")

	// ErrSignerMismatch reports that the inner .faris signer, expiry, or
	// retention metadata inside a .farix container does not match the outer
	// authenticated header.
	ErrSignerMismatch = errors.New("farifile: signer mismatch")
)

// Metadata holds the canonical compact JSON header of a .farib binary file.
type Metadata struct {
	Schema       string `json:"schema"` // "fari/file/binary/v1"
	ContentType  string `json:"content_type,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Codec        string `json:"codec,omitempty"`
}

// Frame represents one typed, SHA-256-verified payload frame inside a .farib file.
type Frame struct {
	Kind          uint16 `json:"kind"`
	Flags         uint16 `json:"flags"`
	PayloadSHA256 string `json:"payload_sha256"`
	Payload       []byte `json:"payload"`
}

// BinaryFile is the decoded representation of a canonical .farib file.
type BinaryFile struct {
	Flags         uint16   `json:"flags"`
	CreatedUnixNs uint64   `json:"created_unix_ns"`
	Metadata      Metadata `json:"metadata"`
	Frames        []Frame  `json:"frames"`
	FooterSHA256  string   `json:"footer_sha256"`
}

// RetentionPolicy governs advisory and enforced lifecycle bounds on signed and
// encrypted Fari files.
type RetentionPolicy struct {
	Mode              string `json:"mode"`
	MinRetainUntilUTC string `json:"min_retain_until_utc,omitempty"`
	MaxRetainUntilUTC string `json:"max_retain_until_utc,omitempty"`
	DeleteAfterExpiry bool   `json:"delete_after_expiry,omitempty"`
}

// SignedHeader is the canonical compact JSON metadata committed by a .faris
// Ed25519 signature.
type SignedHeader struct {
	Schema              string            `json:"schema"` // "fari/file/signed/v1"
	SignerID            string            `json:"signer_id"`
	SignerEd25519SHA256 string            `json:"signer_ed25519_sha256"`
	SignerPublic        nex.Public        `json:"signer_public"`
	ContentKind         string            `json:"content_kind"` // fari|farib|raw|speculum-capsule|attestation
	ContentSHA256       string            `json:"content_sha256"`
	ContentSize         int64             `json:"content_size"`
	CreatedAtUTC        string            `json:"created_at_utc"`
	ExpiresAtUTC        string            `json:"expires_at_utc,omitempty"`
	Retention           *RetentionPolicy  `json:"retention,omitempty"`
	Labels              map[string]string `json:"labels,omitempty"`
}

// SignOptions configures Sign when producing a .faris file.
type SignOptions struct {
	ContentKind  string
	Detached     bool
	CreatedAtUTC time.Time
	ExpiresAtUTC time.Time
	Retention    *RetentionPolicy
	Labels       map[string]string
}

// SignedFile is the verified representation of a .faris file.
type SignedFile struct {
	Flags        uint16       `json:"flags"`
	Header       SignedHeader `json:"header"`
	Payload      []byte       `json:"payload,omitempty"`
	Signature    []byte       `json:"signature"`
	FooterSHA256 string       `json:"footer_sha256"`
}

// RecipientSlot holds one recipient's X25519 ephemeral key and AES-256-GCM
// wrapped Content Encryption Key (CEK).
type RecipientSlot struct {
	RecipientID     string `json:"recipient_id"`
	EphemeralX25519 string `json:"ephemeral_x25519_b64"`
	WrapNonce       string `json:"wrap_nonce_b64"`
	WrappedCEK      string `json:"wrapped_cek_b64"`
}

// EncryptedHeader is the canonical compact JSON metadata authenticated as AAD
// and signed by the sender's outer Ed25519 signature in a .farix file.
type EncryptedHeader struct {
	Schema              string           `json:"schema"` // "fari/file/encrypted/v1"
	FileID              string           `json:"file_id"`
	SenderID            string           `json:"sender_id"`
	SenderEd25519SHA256 string           `json:"sender_ed25519_sha256"`
	SenderPublic        nex.Public       `json:"sender_public"`
	CipherSuite         string           `json:"cipher_suite"` // "X25519-HKDF-SHA256-AES-256-GCM"
	InnerKind           string           `json:"inner_kind"`   // "faris"
	CreatedAtUTC        string           `json:"created_at_utc"`
	ExpiresAtUTC        string           `json:"expires_at_utc,omitempty"`
	Retention           *RetentionPolicy `json:"retention,omitempty"`
	Recipients          []RecipientSlot  `json:"recipients"` // 1..256 sorted strictly asc by RecipientID
}

// EncryptOptions configures Encrypt when producing a .farix file.
type EncryptOptions struct {
	ContentKind  string
	CreatedAtUTC time.Time
	ExpiresAtUTC time.Time
	Retention    *RetentionPolicy
	Labels       map[string]string
	Rand         io.Reader // nil defaults to crypto/rand.Reader; allows deterministic vector tests
	FixedFileID  *[16]byte // test-only override when Rand != nil
}

// EncryptedFile holds the verified outer envelope metadata of a .farix file.
type EncryptedFile struct {
	Header         EncryptedHeader `json:"header"`
	PayloadNonce   []byte          `json:"payload_nonce"`
	CiphertextLen  uint64          `json:"ciphertext_len"`
	OuterSignature []byte          `json:"outer_signature"`
	FooterSHA256   string          `json:"footer_sha256"`
}

// InspectSummary describes the unverified structural metadata of any Fari file
// (.fari, .farib, .faris, or .farix).
type InspectSummary struct {
	Format        string           `json:"format"` // fari|farib|faris|farix
	Schema        string           `json:"schema"`
	SignerID      string           `json:"signer_id,omitempty"`
	ContentKind   string           `json:"content_kind,omitempty"`
	ContentSHA256 string           `json:"content_sha256,omitempty"`
	ContentSize   int64            `json:"content_size,omitempty"`
	CreatedAtUTC  string           `json:"created_at_utc,omitempty"`
	ExpiresAtUTC  string           `json:"expires_at_utc,omitempty"`
	Retention     *RetentionPolicy `json:"retention,omitempty"`
	RecipientIDs  []string         `json:"recipient_ids,omitempty"`
	FooterSHA256  string           `json:"footer_sha256,omitempty"`
}
