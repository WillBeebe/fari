package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/file"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	privateKeyFileSchema = "speculum/private-key/v1"
	publicKeyFileSchema  = "speculum/public-key/v1"
	maxKeyFileBytes      = 1 << 20 // 1 MiB
)

type privateKeyFile struct {
	Schema        string       `json:"schema"`
	Label         string       `json:"label,omitempty"`
	PublicID      string       `json:"public_id"`
	Ed25519SHA256 string       `json:"ed25519_sha256"`
	CreatedAtUTC  string       `json:"created_at_utc"`
	Identity      nex.Identity `json:"identity"`
	Public        nex.Public   `json:"public"`
}

type publicKeyFile struct {
	Schema        string     `json:"schema"`
	Label         string     `json:"label,omitempty"`
	PublicID      string     `json:"public_id"`
	Ed25519SHA256 string     `json:"ed25519_sha256"`
	CreatedAtUTC  string     `json:"created_at_utc"`
	Public        nex.Public `json:"public"`
}

func ed25519Fingerprint(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func generateKeyFiles(label string, now time.Time) (privateKeyFile, publicKeyFile, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC().Format(time.RFC3339Nano)
	id, err := nex.NewIdentity()
	if err != nil {
		return privateKeyFile{}, publicKeyFile{}, fmt.Errorf("generate nexum identity: %w", err)
	}
	pub, err := id.Public()
	if err != nil {
		return privateKeyFile{}, publicKeyFile{}, fmt.Errorf("derive public key: %w", err)
	}
	if err := pub.Validate(); err != nil {
		return privateKeyFile{}, publicKeyFile{}, fmt.Errorf("validate generated public key: %w", err)
	}
	pubID := pub.ID()
	edHash := ed25519Fingerprint(pub.Signing)

	priv := privateKeyFile{
		Schema:        privateKeyFileSchema,
		Label:         label,
		PublicID:      pubID,
		Ed25519SHA256: edHash,
		CreatedAtUTC:  nowUTC,
		Identity:      id,
		Public:        pub,
	}
	pubf := publicKeyFile{
		Schema:        publicKeyFileSchema,
		Label:         label,
		PublicID:      pubID,
		Ed25519SHA256: edHash,
		CreatedAtUTC:  nowUTC,
		Public:        pub,
	}
	return priv, pubf, nil
}

func writeKeyFiles(privPath, pubPath string, priv privateKeyFile, pub publicKeyFile, force bool) error {
	absPriv, err := filepath.Abs(privPath)
	if err != nil {
		return fmt.Errorf("resolve private key path: %w", err)
	}
	absPub, err := filepath.Abs(pubPath)
	if err != nil {
		return fmt.Errorf("resolve public key path: %w", err)
	}
	if absPriv == absPub {
		return fmt.Errorf("private and public key paths must be distinct")
	}

	privBytes, err := json.MarshalIndent(priv, "", "  ")
	if err != nil {
		return err
	}
	privBytes = append(privBytes, '\n')

	pubBytes, err := json.MarshalIndent(pub, "", "  ")
	if err != nil {
		return err
	}
	pubBytes = append(pubBytes, '\n')

	if err := file.WriteFileSafe(privPath, privBytes, 0o600, force); err != nil {
		return err
	}
	if err := file.WriteFileSafe(pubPath, pubBytes, 0o644, force); err != nil {
		return err
	}
	return nil
}

// loadPrivateKey loads either a speculum/private-key/v1 key file or a raw
// nex.Identity JSON file, rejecting symlinks, oversized files, and duplicate or
// unknown JSON fields.
func loadPrivateKey(path string) (nex.Identity, nex.Public, error) {
	data, err := file.ReadFileSafe(path, maxKeyFileBytes)
	if err != nil {
		return nex.Identity{}, nex.Public{}, err
	}
	if err := rejectDupKeys(data); err != nil {
		return nex.Identity{}, nex.Public{}, err
	}

	var envelope struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nex.Identity{}, nex.Public{}, fmt.Errorf("invalid key JSON: %w", err)
	}

	if envelope.Schema != "" {
		var kf privateKeyFile
		if err := decodeStrictJSON(data, &kf); err != nil {
			return nex.Identity{}, nex.Public{}, err
		}
		if kf.Schema != privateKeyFileSchema {
			return nex.Identity{}, nex.Public{}, fmt.Errorf("unexpected private key schema %q", kf.Schema)
		}
		pub, err := validateIdentity(kf.Identity)
		if err != nil {
			return nex.Identity{}, nex.Public{}, err
		}
		if err := kf.Public.Validate(); err != nil {
			return nex.Identity{}, nex.Public{}, fmt.Errorf("invalid embedded public key: %w", err)
		}
		if pub.ID() != kf.Public.ID() ||
			subtle.ConstantTimeCompare(pub.Signing, kf.Public.Signing) != 1 ||
			subtle.ConstantTimeCompare(pub.Encryption, kf.Public.Encryption) != 1 {
			return nex.Identity{}, nex.Public{}, errors.New("private key does not match embedded public key")
		}
		if kf.PublicID != pub.ID() {
			return nex.Identity{}, nex.Public{}, errors.New("public_id mismatch in private key file")
		}
		if kf.Ed25519SHA256 != ed25519Fingerprint(pub.Signing) {
			return nex.Identity{}, nex.Public{}, errors.New("ed25519_sha256 mismatch in private key file")
		}
		return kf.Identity, pub, nil
	}

	var raw nex.Identity
	if err := decodeStrictJSON(data, &raw); err != nil {
		return nex.Identity{}, nex.Public{}, err
	}
	pub, err := validateIdentity(raw)
	if err != nil {
		return nex.Identity{}, nex.Public{}, err
	}
	return raw, pub, nil
}

// loadPublicKey loads either a speculum/public-key/v1 key file or a raw
// nex.Public JSON file, rejecting symlinks, oversized files, and duplicate or
// unknown JSON fields.
func loadPublicKey(path string) (nex.Public, error) {
	data, err := file.ReadFileSafe(path, maxKeyFileBytes)
	if err != nil {
		return nex.Public{}, err
	}
	if err := rejectDupKeys(data); err != nil {
		return nex.Public{}, err
	}

	var envelope struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nex.Public{}, fmt.Errorf("invalid public key JSON: %w", err)
	}

	if envelope.Schema != "" {
		var pf publicKeyFile
		if err := decodeStrictJSON(data, &pf); err != nil {
			return nex.Public{}, err
		}
		if pf.Schema != publicKeyFileSchema {
			return nex.Public{}, fmt.Errorf("unexpected public key schema %q", pf.Schema)
		}
		if err := pf.Public.Validate(); err != nil {
			return nex.Public{}, fmt.Errorf("invalid public key: %w", err)
		}
		if pf.PublicID != pf.Public.ID() {
			return nex.Public{}, errors.New("public_id mismatch in public key file")
		}
		if pf.Ed25519SHA256 != ed25519Fingerprint(pf.Public.Signing) {
			return nex.Public{}, errors.New("ed25519_sha256 mismatch in public key file")
		}
		return pf.Public, nil
	}

	var raw nex.Public
	if err := decodeStrictJSON(data, &raw); err != nil {
		return nex.Public{}, err
	}
	if err := raw.Validate(); err != nil {
		return nex.Public{}, fmt.Errorf("invalid public key: %w", err)
	}
	return raw, nil
}

func validateIdentity(id nex.Identity) (nex.Public, error) {
	if len(id.Signing) != ed25519.PrivateKeySize {
		return nex.Public{}, fmt.Errorf("ed25519 private key must be %d bytes, got %d", ed25519.PrivateKeySize, len(id.Signing))
	}
	pub, err := id.Public()
	if err != nil {
		return nex.Public{}, fmt.Errorf("invalid nexum private key: %w", err)
	}
	if err := pub.Validate(); err != nil {
		return nex.Public{}, fmt.Errorf("invalid derived public key: %w", err)
	}
	return pub, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("trailing data after JSON object")
	}
	return nil
}

func rejectDupKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := walkJSON(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after JSON value")
	}
	return nil
}

func walkJSON(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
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
				return err
			}
			k, ok := kTok.(string)
			if !ok {
				return errors.New("non-string JSON key")
			}
			low := strings.ToLower(k)
			if prev, exists := seen[low]; exists {
				return fmt.Errorf("duplicate or case-variant JSON key %q (conflicts with %q)", k, prev)
			}
			seen[low] = k
			if err := walkJSON(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	case '[':
		for dec.More() {
			if err := walkJSON(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	return nil
}
