# Fari File Formats (`fari/file/v1`)

`fari/file/v1` defines four canonical, interoperable file formats for storing, signing, and encrypting Fari programs, binary frames, and Speculum artifacts over Nexum v3 identities:

| Extension | Format | Magic (8 bytes) | Purpose |
| :--- | :--- | :--- | :--- |
| `.fari` | Canonical UTF-8 text | *(none — UTF-8 text)* | Deterministic source text with normalized LF endings and SHA-256 digesting |
| `.farib` | Canonical binary | `FARIB1\x00\x01` (`46 41 52 49 42 31 00 01`) | Deterministic typed framing with strict JSON metadata, per-frame SHA-256, and whole-file SHA-256 footer |
| `.faris` | Signed file | `FARIS1\x00\x01` (`46 41 52 49 53 31 00 01`) | Embedded or detached Ed25519 signature bound to a pinned Nexum identity with expiry and retention metadata |
| `.farix` | Encrypted file | `FARIX1\x00\x01` (`46 41 52 49 58 31 00 01`) | Multi-recipient sign-then-encrypt (`X25519-HKDF-SHA256-AES-256-GCM`) wrapping an embedded `.faris` under an outer Ed25519 signature |

The wire encoding is implemented byte-for-byte identically in:

- `github.com/WillBeebe/fari/file` (`fari/file/`, independent `fari/file/v1` library) and forwarding wrapper `github.com/WillBeebe/fari/wire/file` (`fari/wire/file/`) + CLI `fari/wire/cmd/farifile`
- `github.com/WillBeebe/speculum/farifile` (`speculum/farifile/`)

---

## 1. Constants and Bounds

| Constant | Value | Meaning |
| :--- | ---: | :--- |
| `TextSchema` | `"fari/file/text/v1"` | `.fari` logical inspection schema |
| `BinarySchema` | `"fari/file/binary/v1"` | `.farib` metadata schema |
| `SignedSchema` | `"fari/file/signed/v1"` | `.faris` header schema |
| `EncryptedSchema` | `"fari/file/encrypted/v1"` | `.farix` header schema |
| `CipherSuite` | `"X25519-HKDF-SHA256-AES-256-GCM"` | `.farix` AEAD key-wrap and payload suite |
| `MaxFileBytes` | `64 MiB` (`67,108,864`) | Maximum total file or uncompressed payload bytes |
| `MaxFrameBytes` | `16 MiB` (`16,777,216`) | Maximum single `.farib` frame payload |
| `MaxFrames` | `65,536` | Maximum frames in a `.farib` file |
| `MaxBinaryMetaBytes` | `16,384` | Maximum `.farib` JSON metadata length |
| `MaxSignedHeaderBytes` | `65,536` | Maximum `.faris` JSON header length |
| `MaxEncryptedHeaderBytes` | `1 MiB` (`1,048,576`) | Maximum `.farix` JSON header length |
| `MaxRecipients` | `256` | Maximum recipient slots in `.farix` |
| `MaxLabels` | `32` | Maximum user labels in `.faris` |

All multi-byte integer fields in `.farib`, `.faris`, and `.farix` are **unsigned big-endian** (`uint16`, `uint32`, `uint64`). All timestamps use canonical UTC `RFC3339Nano` ending with `'Z'` (for example, `2026-12-20T00:00:00Z`). All JSON headers are **compact canonical JSON** produced by Go `encoding/json.Marshal` struct-field order; decoders reject duplicate or case-variant JSON keys, unknown fields, trailing tokens, and any non-canonical formatting.

---

## 2. `.fari` Canonical UTF-8 Text Format

`CanonicalizeFari(src []byte) (canon []byte, sha256Hex string, err error)`:

1. Reject inputs larger than `MaxFileBytes`, invalid UTF-8 (`!utf8.Valid(src)`), or containing any NUL (`0x00`) byte (`ErrInvalidFormat`).
2. Strip a single optional leading UTF-8 BOM (`0xEF 0xBB 0xBF`).
3. Normalize every `\r\n` and bare `\r` to `\n`.
4. If the resulting output is non-empty and does not end with `\n`, append a single `\n`.
5. Compute the lowercase 64-character hex `SHA-256` digest of the canonical bytes.

---

## 3. `.farib` Canonical Binary Format

### 3.1 Wire Layout

```text
[0..8]     Magic: "FARIB1\x00\x01"
[8..10]    Flags: uint16BE (FlagFaribHasUTF8=0x0001, FlagFaribPacked=0x0002; bits 2..15 MUST be 0)
[10..12]   MetaLen: uint16BE (1..16384)
[12..16]   FrameCount: uint32BE (1..65536)
[16..24]   CreatedUnixNs: uint64BE (0 when omitted; UTC nanoseconds)
[24..32]   UncompressedTotalLen: uint64BE (== sum of Frame.PayloadLen, <= 64 MiB)
[32..]     MetaBytes: [MetaLen]byte (strict canonical JSON Metadata)
[next..]   Frames (0..FrameCount-1), each:
             Kind:          uint16BE (1..5)
             Flags:         uint16BE (MUST be 0)
             PayloadLen:    uint32BE (<= 16 MiB)
             PayloadSHA256: [32]byte (raw SHA-256 of Payload)
             Payload:       [PayloadLen]byte
[last 32]  FooterSHA256: [32]byte = SHA-256(fileBytes[0 : len-32])
```

### 3.2 Frame Kinds and Metadata

- `FrameFariUTF8 = 1`
- `FrameFari4Canon = 2`
- `FramePacked1 = 3`
- `FrameTimelineGorilla = 4`
- `FrameRawBytes = 5`

`Metadata` canonical JSON fields:

```json
{
  "schema": "fari/file/binary/v1",
  "content_type": "text/vnd.fari",
  "source_sha256": "<64 lowercase hex>",
  "profile": "<optional>",
  "codec": "<optional>"
}
```

### 3.3 Decoder Invariants

`DecodeBinary` verifies magic (`ErrInvalidMagic`), total size bounds (`ErrInvalidFormat`), constant-time `FooterSHA256` (`ErrTampered`), zero reserved flags, `1 <= MetaLen <= 16384`, `1 <= FrameCount <= 65536`, strict canonical `Metadata` with `schema == "fari/file/binary/v1"`, valid frame kinds and zero frame flags, per-frame constant-time `PayloadSHA256` (`ErrTampered`), exact `UncompressedTotalLen` match, and zero trailing bytes.

---

## 4. `.faris` Ed25519 Signed File Format

### 4.1 Wire Layout

```text
[0..8]     Magic: "FARIS1\x00\x01"
[8..10]    Flags: uint16BE (0=embedded, 1=detached; bits 1..15 MUST be 0)
[10..12]   Reserved: uint16BE (MUST be 0)
[12..16]   HeaderLen: uint32BE (1..65536)
[16..]     HeaderBytes: [HeaderLen]byte (strict canonical JSON SignedHeader)
[next 8]   PayloadLen: uint64BE (0 when detached; else == SignedHeader.ContentSize)
[next..]   Payload: [PayloadLen]byte
[next 64]  Signature: [64]byte (raw Ed25519 signature)
[last 32]  FooterSHA256: [32]byte = SHA-256(fileBytes[0 : len-32])
```

### 4.2 `SignedHeader` and `RetentionPolicy`

```json
{
  "schema": "fari/file/signed/v1",
  "signer_id": "<64-hex nex.Public.ID()>",
  "signer_ed25519_sha256": "<64-hex sha256(pub.Signing)>",
  "signer_public": {
    "signing_key": "<base64 32B Ed25519>",
    "encryption_key": "<base64 32B X25519>"
  },
  "content_kind": "fari|farib|raw|speculum-capsule|attestation",
  "content_sha256": "<64-hex sha256(payload)>",
  "content_size": 23,
  "created_at_utc": "2026-12-20T00:00:00Z",
  "expires_at_utc": "2026-12-21T00:00:00Z",
  "retention": {
    "mode": "ephemeral|standard|archival|pinned",
    "min_retain_until_utc": "<optional RFC3339NanoZ>",
    "max_retain_until_utc": "<optional RFC3339NanoZ>",
    "delete_after_expiry": true
  },
  "labels": {"env": "ci"}
}
```

### 4.3 Signing Input and Verification Order

Domain-separated Ed25519 signing input:

```text
sigInput = "fari/file/signed/v1\x00"
        || uint16BE(Flags)
        || uint32BE(HeaderLen)
        || HeaderBytes
        || uint64BE(uint64(ContentSize))
        || raw32(ContentSHA256)
```

Because `Flags` is signed, embedded and detached `.faris` files are not interchangeable. Verification (`VerifySigned` / `VerifyDetached`) is fail-closed:

1. Verify `MagicFaris`, total bounds, constant-time `FooterSHA256`, flags/reserved zero bits, and exact payload length.
2. Decode `HeaderBytes` strictly (no duplicate/case-variant keys, no unknown fields, exact canonical re-marshal match) and validate timestamps, retention window (`MinRetain <= MaxRetain`, `MaxRetain >= CreatedAt`, no `DeleteAfterExpiry` conflict with `MinRetain`), and labels.
3. Require a caller-pinned `nex.Public` passing `Validate()`. Assert `pinned.ID() == Header.SignerID`, `sha256Hex(pinned.Signing) == Header.SignerEd25519SHA256`, and constant-time equality of both Ed25519 and X25519 keys with `Header.SignerPublic` (else `ErrSignatureInvalid`).
4. Verify `ed25519.Verify(pinned.Signing, sigInput, Signature)` (else `ErrSignatureInvalid`).
5. Verify payload size and constant-time `SHA-256(payload) == ContentSHA256` (else `ErrTampered`). Validate canonical `.fari` when `content_kind == "fari"` and `DecodeBinary` when `content_kind == "farib"`.
6. Enforce expiry at `now` (UTC, defaulting to `time.Now().UTC()`): if `ExpiresAtUTC != ""` and `!now.Before(expiresAt)` return `ErrExpired`.

---

## 5. `.farix` Multi-Recipient Sign-Then-Encrypt Format

`.farix` applies **sign-then-encrypt with an outer sender signature**: the plaintext is first signed as a complete embedded `.faris` (`Flags = 0`), then encrypted under a random 256-bit Content Encryption Key (CEK) wrapped independently for 1..256 recipients using X25519 + HKDF-SHA256 + AES-256-GCM, and finally wrapped with an outer Ed25519 signature from the same sender.

### 5.1 Wire Layout

```text
[0..8]     Magic: "FARIX1\x00\x01"
[8..10]    Flags: uint16BE (MUST be 0)
[10..12]   Reserved: uint16BE (MUST be 0)
[12..16]   HeaderLen: uint32BE (1..1048576)
[16..]     HeaderBytes: [HeaderLen]byte (strict canonical JSON EncryptedHeader)
[next 12]  PayloadNonce: [12]byte
[next 8]   CiphertextLen: uint64BE (16..64 MiB + 65536)
[next..]   Ciphertext: [CiphertextLen]byte (AES-256-GCM ciphertext + 16B tag)
[next 64]  OuterSignature: [64]byte (raw Ed25519 signature)
[last 32]  FooterSHA256: [32]byte = SHA-256(fileBytes[0 : len-32])
```

### 5.2 Key Derivation, AAD, and Outer Signature

- **Duplicate Recipient Rejection**: `Encrypt` rejects any duplicate `Recipient.ID()` or duplicate 32-byte X25519 `Recipient.Encryption` key with `ErrInvalidFormat` (never silently deduplicates). Recipients are sorted strictly ascending by `Recipient.ID()`.
- **Per-Recipient Key Wrap**:
  - Generate fresh ephemeral X25519 keypair `(ephPriv, ephPub)` and 12-byte `wrapNonce`.
  - `ss = ephPriv.ECDH(recipient.Encryption)` (reject errors and all-zero outputs).
  - `salt = ephPub || recipient.Encryption` (64 bytes).
  - `info = "fari/file/v1/cek-wrap\x00" || fileID || "\x00" || senderID || "\x00" || recipientID`.
  - `KEK = HKDF-SHA256(secret=ss, salt=salt, info=info, len=32)`.
  - `wrapAAD = "fari/file/v1/wrap-aad\x00" || fileID || "\x00" || senderID || "\x00" || recipientID || "\x00" || "X25519-HKDF-SHA256-AES-256-GCM" || "\x00" || createdAtUTC || "\x00" || expiresAtUTC`.
  - `wrappedCEK = AES-256-GCM(KEK).Seal(nil, wrapNonce, CEK, wrapAAD)` (48 bytes).
  - Zero `ss` and `KEK` via `clear(...)`.
- **Payload Encryption**:
  - Marshal canonical `HeaderBytes = json.Marshal(EncryptedHeader)`; compute `headerDigest = SHA-256(HeaderBytes)`.
  - `PayloadKey = HKDF-SHA256(secret=CEK, salt=PayloadNonce, info="fari/file/v1/payload-key\x00" || fileID || "\x00" || senderID, len=32)`.
  - `payloadAAD = "fari/file/v1/payload-aad\x00" || headerDigest[32] || PayloadNonce[12]`.
  - `Ciphertext = AES-256-GCM(PayloadKey).Seal(nil, PayloadNonce, innerFaris, payloadAAD)`.
  - Zero `CEK` and `PayloadKey` via `clear(...)`.
- **Outer Ed25519 Signature**:
  ```text
  outerSigInput = "fari/file/encrypted/v1\x00"
               || uint16BE(Flags)
               || uint32BE(HeaderLen)
               || HeaderBytes
               || PayloadNonce[12]
               || uint64BE(CiphertextLen)
               || raw32(SHA-256(Ciphertext))
  ```

### 5.3 Fail-Closed Decryption Order (`Decrypt`)

1. Validate magic, total bounds, constant-time `FooterSHA256`, zero flags/reserved, and exact EOF.
2. Strictly decode canonical `EncryptedHeader`; verify `cipher_suite`, `inner_kind == "faris"`, valid sender keys, and strictly ascending unique `recipients` with canonical base64 fields (`32B`, `12B`, `48B`).
3. Enforce expiry at `now` (`!now.Before(expiresAt) -> ErrExpired`) **before** ECDH or key unwrap.
4. Verify pinned `senderPub` and `OuterSignature` **before** any ECDH or AES-GCM operation (`ErrSignatureInvalid`), preventing chosen-ciphertext oracle probing.
5. Locate recipient slot by `recipientPub.ID()` (`ErrRecipientNotFound`).
6. Derive `ss -> KEK` and unwrap `CEK` with `wrapAAD` (`ErrTampered` on GCM tag failure).
7. Derive `PayloadKey` and decrypt `Ciphertext` with `payloadAAD` (`ErrTampered` on GCM tag failure).
8. Parse inner `.faris` and verify `inner.SignerID == outer.SenderID`, `inner.SignerEd25519SHA256 == outer.SenderEd25519SHA256`, and `inner.SignerPublic == outer.SenderPublic` (`ErrSignerMismatch`).
9. Run full `VerifySigned(innerFaris, pinnedSender, now)` and assert identical `CreatedAtUTC`, `ExpiresAtUTC`, and `Retention` between inner and outer headers (`ErrSignerMismatch` / `ErrTampered`).

---

## 6. Security Invariants

- **Pinned identities**: Embedded `signer_public` / `sender_public` fields are advisory; verification and decryption always require a caller-pinned `nex.Public`.
- **Strict JSON parsing**: Duplicate keys, case-variant keys (`"schema"` vs `"Schema"`), unknown fields, and non-canonical whitespace are rejected at every nesting depth.
- **Bounded parsing & safe file I/O**: `ReadFileSafe` and `WriteFileSafe` reject symlinks, non-regular files, TOCTOU file swaps (`os.SameFile`), and files exceeding `MaxFileBytes` (`64 MiB`), and publish outputs atomically without leaving partial files on error.
- **Secret hygiene**: Shared secrets (`ss`), `KEK`, `CEK`, `PayloadKey`, and deterministic ephemeral scalar buffers are explicitly zeroed with `clear(...)`.
- **No process execution**: `fari/file`, `fari/wire/file`, and `fari/wire/cmd/farifile` never import `os/exec`.

---

## 7. Deterministic Test Vectors (V1–V4)

All four vectors are verified in `fari/file/file_test.go` (and forwarding wrapper checks in `fari/wire/file/forward_test.go` and produce byte-for-byte identical outputs across `github.com/WillBeebe/fari/wire/file` and `github.com/WillBeebe/speculum/farifile`:

| Vector | Format | Inputs | Wire Length | Whole-File SHA-256 | Footer SHA-256 |
| :--- | :--- | :--- | ---: | :--- | :--- |
| **V1** | `.fari` | `"\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"` -> `"fari 1\na <say> \"hello\"\n"` | `23` B | `0436d91aa10a7bb9471e6b06dce098f05792546fade227aea0745cdf007cd53d` | *(n/a)* |
| **V2** | `.farib` | `Flags=0x0001`, `CreatedUnixNs=1797724800000000000`, `Metadata={Schema:"fari/file/binary/v1", ContentType:"text/vnd.fari"}`, single `FrameFariUTF8` carrying V1 | `190` B | `610a61922baeef7ef7dc81e8e1abf47a2ee3825732f30ccb70c386b8140e0276` | `15eb875e55c919cac82646a92728aaf5d897098bfc695fcd9c86a6c89b8a1835` |
| **V3** | `.faris` | Sender Ed25519 seed `1..32` + RFC 7748-clamped X25519 `0x41..0x60`, `CreatedAtUTC=2026-12-20T00:00:00Z`, `ExpiresAtUTC=2026-12-21T00:00:00Z`, `Retention={Mode:"standard", DeleteAfterExpiry:true}`, `ContentKind="fari"`, Payload=V1 | `751` B | `5096811414ba96eddd83ef78cb7cac240ed2d3832a959feb324abe1dd4d5c526` | `0779f00cb46ca8b6874b62140b244abc681d69e53898006c8b90d39441961f99` |
| **V4** | `.farix` | Sender `S`, Recipients `[R1, R2]` (`edSeed=33..64, xSeed=0x61..0x80` and `edSeed=65..96, xSeed=0x81..0xa0`), `FixedFileID=01..10`, incrementing deterministic `Rand` starting at `0x10`, `Labels={"env":"test","vector":"v4"}`, Payload=V1 | `2,103` B | `dcf29f0e3e0f1c964ef10eebefa5c76a45fc2315a98def3cb81f51c788cd1fad` | `42402b9c04bbc6957a74ac705e34518d9a296daca6992582b8114df1d1a90342` |

---

## 8. `farifile` CLI Reference

Build or run from `fari/wire/`:

```sh
cd fari/wire
go run ./cmd/farifile demo --pretty
```

All commands emit `agent-report/v1` JSON (`project: "farifile"`) to stdout (exit `0` on success, `1` on error/verification failure):

| Command | Aliases | Description |
| :--- | :--- | :--- |
| `encode` | `pack` | Canonicalize `.fari` (`--format fari`) or encode `.farib` binary (`--format farib`) |
| `decode` | `unpack` | Validate and extract frame payload from `.farib` (or canonical `.fari`) |
| `sign` | — | Sign embedded or `--detached` `.faris` with optional expiry, retention, and `--label k=v` |
| `verify` | — | Verify `.faris` (or detached `--payload`) against pinned `--key <pub.json>` |
| `seal` | `encrypt` | Sign-then-encrypt `.farix` for 1+ `--recipient <pub.json>` keys |
| `open` | `decrypt` | Verify outer/inner signatures and decrypt `.farix` using `--key <rec-priv.json>` and `--sender-key <sender-pub.json>` |
| `inspect` | — | Unverified structural inspection of `.fari`, `.farib`, `.faris`, or `.farix` |
| `keygen` | — | Generate a `speculum/private-key/v1` (`0600`) and `speculum/public-key/v1` (`0644`) Nexum keypair |
| `demo` | — | Run offline V1–V4 and negative security self-test |

Key files accept both `speculum/private-key/v1` / `speculum/public-key/v1` envelopes and raw `nex.Identity` / `nex.Public` JSON objects.

### Verification Commands

```sh
cd fari/wire
GOWORK=off go test -race -count=1 ./...
GOWORK=off go vet ./...
```
