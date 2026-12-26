// Package file implements the fari/file/v1 canonical, signed, and encrypted
// file formats (.fari, .farib, .faris, .farix) over Nexum v3 identities as an
// independent sibling Go module (github.com/WillBeebe/fari/file).
//
// Format overview:
//   - .fari:  Canonical UTF-8 text (no NUL bytes, optional BOM stripped, LF
//     line endings, single trailing LF for non-empty content).
//   - .farib: Canonical deterministic binary framing ("FARIB1\x00\x01") with
//     strict JSON metadata, per-frame SHA-256 digests, and whole-file SHA-256
//     footer.
//   - .faris: Ed25519 signed file ("FARIS1\x00\x01") bound to a pinned Nexum
//     identity, supporting embedded and detached signatures, expiry, and
//     retention policies.
//   - .farix: Multi-recipient sign-then-encrypt container ("FARIX1\x00\x01")
//     using X25519 + HKDF-SHA256 + AES-256-GCM over an inner embedded .faris,
//     with authenticated header AAD and an outer sender Ed25519 signature
//     verified before any ECDH or AEAD operation.
//
// Wire encoding and deterministic test vectors V1-V4 are byte-for-byte
// compatible with github.com/WillBeebe/fari/wire/file and
// github.com/WillBeebe/speculum/farifile. This module uses only Go stdlib and
// github.com/WillBeebe/nexum/v3/nex, with zero fari/wire, Comlink, compiler,
// runtime, or os/exec dependencies.
package file
