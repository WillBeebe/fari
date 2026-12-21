package file

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	maxLabelKeyBytes   = 128
	maxLabelValueBytes = 1024
	maxMetaTextBytes   = 256
)

func allZeroBytes(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

func ed25519SHA256Hex(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func validatePublicKey(pub nex.Public) error {
	if len(pub.Signing) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: ed25519 public key must be %d bytes, got %d", ErrInvalidFormat, ed25519.PublicKeySize, len(pub.Signing))
	}
	if allZeroBytes(pub.Signing) {
		return fmt.Errorf("%w: ed25519 public key is all zeros", ErrInvalidFormat)
	}
	if err := pub.Validate(); err != nil {
		return fmt.Errorf("%w: invalid nexum public key: %v", ErrInvalidFormat, err)
	}
	return nil
}

func validatePrivateKey(id nex.Identity) (nex.Public, error) {
	if len(id.Signing) != ed25519.PrivateKeySize {
		return nex.Public{}, fmt.Errorf("%w: ed25519 private key must be %d bytes, got %d", ErrInvalidFormat, ed25519.PrivateKeySize, len(id.Signing))
	}
	if len(id.Encryption) != 32 {
		return nex.Public{}, fmt.Errorf("%w: x25519 private key must be 32 bytes, got %d", ErrInvalidFormat, len(id.Encryption))
	}
	pub, err := id.Public()
	if err != nil {
		return nex.Public{}, fmt.Errorf("%w: invalid nexum identity: %v", ErrInvalidFormat, err)
	}
	if err := validatePublicKey(pub); err != nil {
		return nex.Public{}, err
	}
	return pub, nil
}

func publicEqual(a, b nex.Public) bool {
	if len(a.Signing) != len(b.Signing) || len(a.Encryption) != len(b.Encryption) {
		return false
	}
	return subtle.ConstantTimeCompare(a.Signing, b.Signing) == 1 &&
		subtle.ConstantTimeCompare(a.Encryption, b.Encryption) == 1
}

func clonePublic(p nex.Public) nex.Public {
	return nex.Public{
		Signing:    append([]byte(nil), p.Signing...),
		Encryption: append([]byte(nil), p.Encryption...),
	}
}

func cloneRetention(r *RetentionPolicy) *RetentionPolicy {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

func cloneLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func retentionEqual(a, b *RetentionPolicy) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func validateLowerHex(s string, wantLen int) error {
	if len(s) != wantLen {
		return fmt.Errorf("%w: expected %d lowercase hex characters, got %d", ErrInvalidFormat, wantLen, len(s))
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("%w: invalid lowercase hex character at offset %d", ErrInvalidFormat, i)
		}
	}
	return nil
}

func validateSHA256Hex(s string) error {
	return validateLowerHex(s, 64)
}

func parseCanonicalUTC(s string) (time.Time, error) {
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, fmt.Errorf("%w: timestamp %q must be canonical UTC RFC3339Nano ending with 'Z'", ErrInvalidFormat, s)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid RFC3339Nano timestamp %q: %v", ErrInvalidFormat, s, err)
	}
	utc := t.UTC()
	if utc.Format(time.RFC3339Nano) != s {
		return time.Time{}, fmt.Errorf("%w: non-canonical RFC3339Nano timestamp %q", ErrInvalidFormat, s)
	}
	return utc, nil
}

func validateTextField(name, val string, maxLen int, allowEmpty bool) error {
	if val == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%w: %s must not be empty", ErrInvalidFormat, name)
	}
	if len(val) > maxLen {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidFormat, name, maxLen)
	}
	if !utf8.ValidString(val) {
		return fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalidFormat, name)
	}
	if strings.TrimSpace(val) != val {
		return fmt.Errorf("%w: %s must not have leading or trailing whitespace", ErrInvalidFormat, name)
	}
	for _, r := range val {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("%w: %s contains disallowed control characters", ErrInvalidFormat, name)
		}
	}
	return nil
}

func validateLabels(labels map[string]string) error {
	if len(labels) > MaxLabels {
		return fmt.Errorf("%w: labels count %d exceeds max %d", ErrInvalidFormat, len(labels), MaxLabels)
	}
	for k, v := range labels {
		if err := validateTextField("label key", k, maxLabelKeyBytes, false); err != nil {
			return err
		}
		if len(v) > maxLabelValueBytes {
			return fmt.Errorf("%w: label %q value exceeds %d bytes", ErrInvalidFormat, k, maxLabelValueBytes)
		}
		if !utf8.ValidString(v) {
			return fmt.Errorf("%w: label %q value is not valid UTF-8", ErrInvalidFormat, k)
		}
		for _, r := range v {
			if r == 0 || unicode.IsControl(r) {
				return fmt.Errorf("%w: label %q value contains disallowed control characters", ErrInvalidFormat, k)
			}
		}
	}
	return nil
}

func isValidContentKind(kind string) bool {
	switch kind {
	case ContentKindFari, ContentKindFarib, ContentKindRaw, ContentKindSpeculumCapsule, ContentKindAttestation:
		return true
	default:
		return false
	}
}

func isValidRetentionMode(mode string) bool {
	switch mode {
	case RetentionEphemeral, RetentionStandard, RetentionArchival, RetentionPinned:
		return true
	default:
		return false
	}
}

func validateRetention(ret *RetentionPolicy, createdAt, expiresAt time.Time, hasExpiry bool) error {
	if ret == nil {
		return nil
	}
	if !isValidRetentionMode(ret.Mode) {
		return fmt.Errorf("%w: invalid retention mode %q", ErrRetentionViolation, ret.Mode)
	}
	var (
		minRetain    time.Time
		maxRetain    time.Time
		hasMinRetain bool
		hasMaxRetain bool
		err          error
	)
	if ret.MinRetainUntilUTC != "" {
		minRetain, err = parseCanonicalUTC(ret.MinRetainUntilUTC)
		if err != nil {
			return fmt.Errorf("%w: invalid min_retain_until_utc: %v", ErrRetentionViolation, err)
		}
		hasMinRetain = true
	}
	if ret.MaxRetainUntilUTC != "" {
		maxRetain, err = parseCanonicalUTC(ret.MaxRetainUntilUTC)
		if err != nil {
			return fmt.Errorf("%w: invalid max_retain_until_utc: %v", ErrRetentionViolation, err)
		}
		hasMaxRetain = true
	}
	if hasMinRetain && hasMaxRetain && maxRetain.Before(minRetain) {
		return fmt.Errorf("%w: min_retain_until_utc (%s) exceeds max_retain_until_utc (%s)", ErrRetentionViolation, ret.MinRetainUntilUTC, ret.MaxRetainUntilUTC)
	}
	if hasMaxRetain && maxRetain.Before(createdAt) {
		return fmt.Errorf("%w: max_retain_until_utc (%s) precedes created_at_utc (%s)", ErrRetentionViolation, ret.MaxRetainUntilUTC, createdAt.UTC().Format(time.RFC3339Nano))
	}
	if ret.DeleteAfterExpiry && hasExpiry && hasMinRetain && expiresAt.Before(minRetain) {
		return fmt.Errorf("%w: delete_after_expiry conflicts with min_retain_until_utc after expires_at_utc", ErrRetentionViolation)
	}
	return nil
}

func decodeStrictBase64(raw string, wantLen int) ([]byte, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return nil, fmt.Errorf("%w: invalid base64 encoding", ErrInvalidFormat)
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64: %v", ErrInvalidFormat, err)
	}
	if len(decoded) != wantLen {
		return nil, fmt.Errorf("%w: base64 decoded length %d, want %d", ErrInvalidFormat, len(decoded), wantLen)
	}
	if base64.StdEncoding.EncodeToString(decoded) != raw {
		return nil, fmt.Errorf("%w: non-canonical base64 encoding", ErrInvalidFormat)
	}
	return decoded, nil
}

// rejectDuplicateJSONKeys rejects duplicate or case-variant JSON object keys
// at any nesting depth so encoding/json's case-insensitive matching cannot let
// a later key silently override an earlier field.
func rejectDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := walkJSONValue(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: trailing data after JSON value", ErrInvalidFormat)
	}
	return nil
}

func walkJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", ErrInvalidFormat, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]string)
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("%w: invalid JSON object key: %v", ErrInvalidFormat, err)
			}
			key, ok := kTok.(string)
			if !ok {
				return fmt.Errorf("%w: non-string JSON object key", ErrInvalidFormat)
			}
			lower := strings.ToLower(key)
			if prev, exists := seen[lower]; exists {
				return fmt.Errorf("%w: duplicate or case-variant JSON key %q (conflicts with %q)", ErrInvalidFormat, key, prev)
			}
			seen[lower] = key
			if err := walkJSONValue(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("%w: unterminated JSON object: %v", ErrInvalidFormat, err)
		}
	case '[':
		for dec.More() {
			if err := walkJSONValue(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("%w: unterminated JSON array: %v", ErrInvalidFormat, err)
		}
	}
	return nil
}

func decodeStrictCanonicalJSON[T any](data []byte) (T, error) {
	var zero T
	if len(data) == 0 {
		return zero, fmt.Errorf("%w: empty JSON header", ErrInvalidFormat)
	}
	if !utf8.Valid(data) {
		return zero, fmt.Errorf("%w: JSON header is not valid UTF-8", ErrInvalidFormat)
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return zero, err
	}
	var out T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return zero, fmt.Errorf("%w: decode JSON header: %v", ErrInvalidFormat, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return zero, fmt.Errorf("%w: trailing data in JSON header", ErrInvalidFormat)
	}
	canon, err := json.Marshal(out)
	if err != nil {
		return zero, fmt.Errorf("%w: canonicalize JSON header: %v", ErrInvalidFormat, err)
	}
	if !bytes.Equal(data, canon) {
		return zero, fmt.Errorf("%w: JSON header is not canonical compact form", ErrInvalidFormat)
	}
	return out, nil
}

func verifyFooterSHA256(data []byte) ([32]byte, error) {
	if len(data) < 32 {
		return [32]byte{}, fmt.Errorf("%w: file too short for SHA-256 footer", ErrInvalidFormat)
	}
	body := data[:len(data)-32]
	got := data[len(data)-32:]
	want := sha256.Sum256(body)
	if subtle.ConstantTimeCompare(want[:], got) != 1 {
		return [32]byte{}, fmt.Errorf("%w: SHA-256 footer mismatch", ErrTampered)
	}
	return want, nil
}

func newAES256GCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: AES-256-GCM key must be 32 bytes", ErrInvalidFormat)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ReadFileSafe reads a regular local file up to maxBytes (capped at
// MaxFileBytes), rejecting symlinks, non-regular files, TOCTOU replacements
// between lstat and open, and oversized files.
func ReadFileSafe(path string, maxBytes int64) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: file path is required", ErrInvalidFormat)
	}
	limit := maxBytes
	if limit <= 0 || limit > MaxFileBytes {
		limit = MaxFileBytes
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: refusing to follow symlink %q", ErrInvalidFormat, path)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrInvalidFormat, path)
	}
	if linfo.Size() > limit {
		return nil, fmt.Errorf("%w: %q size %d exceeds limit %d bytes", ErrInvalidFormat, path, linfo.Size(), limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: opened %q is not a regular file", ErrInvalidFormat, path)
	}
	if !os.SameFile(linfo, finfo) {
		return nil, fmt.Errorf("%w: %q changed between lstat and open", ErrInvalidFormat, path)
	}
	if finfo.Size() > limit {
		return nil, fmt.Errorf("%w: %q size %d exceeds limit %d bytes", ErrInvalidFormat, path, finfo.Size(), limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %q exceeds limit %d bytes", ErrInvalidFormat, path, limit)
	}
	return data, nil
}

func checkOutputPathSafety(path string, force bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing to write through symlink %q", ErrInvalidFormat, path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: output path %q is not a regular file", ErrInvalidFormat, path)
	}
	if !force {
		return fmt.Errorf("%w: %s", os.ErrExist, path)
	}
	return nil
}

// WriteFileSafe atomically publishes data to path with mode perm. It rejects
// symlinks, non-regular targets, oversized payloads (> MaxFileBytes), and
// existing files unless force is true. Any failure before publication removes
// the temporary staging file and leaves the destination untouched.
func WriteFileSafe(path string, data []byte, perm os.FileMode, force bool) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: output path is required", ErrInvalidFormat)
	}
	if len(data) > MaxFileBytes {
		return fmt.Errorf("%w: output size %d exceeds max %d bytes", ErrInvalidFormat, len(data), MaxFileBytes)
	}
	if err := checkOutputPathSafety(path, force); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".farifile-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if !force {
		if err := os.Link(tmpPath, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%w: %s", os.ErrExist, path)
			}
			// Fall back to exclusive create only when hardlinks are unsupported.
			if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ENOSYS) {
				return writeExclusiveFallback(path, data, perm)
			}
			return err
		}
		// tmpPath is still removed by defer, leaving only the linked target.
		return nil
	}
	if err := checkOutputPathSafety(path, true); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func writeExclusiveFallback(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}
