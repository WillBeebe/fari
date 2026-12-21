package file

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	v1RawText      = "\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"
	v1CanonText    = "fari 1\na <say> \"hello\"\n"
	v1ExpectedHash = "0436d91aa10a7bb9471e6b06dce098f05792546fade227aea0745cdf007cd53d"
)

func deterministicIdentity(t *testing.T, edStart, xStart byte) (nex.Identity, nex.Public) {
	t.Helper()
	var edSeed [32]byte
	var xSeed [32]byte
	for i := 0; i < 32; i++ {
		edSeed[i] = edStart + byte(i)
		xSeed[i] = xStart + byte(i)
	}
	// RFC 7748 clamping for deterministic X25519 private key.
	xSeed[0] &= 248
	xSeed[31] &= 127
	xSeed[31] |= 64

	edPriv := ed25519.NewKeyFromSeed(edSeed[:])
	xPriv, err := ecdh.X25519().NewPrivateKey(xSeed[:])
	if err != nil {
		t.Fatalf("new x25519 private key: %v", err)
	}
	id := nex.Identity{
		Signing:    []byte(edPriv),
		Encryption: xPriv.Bytes(),
	}
	pub, err := id.Public()
	if err != nil {
		t.Fatalf("derive public key: %v", err)
	}
	return id, pub
}

type deterministicReader struct {
	counter byte
}

func (r *deterministicReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.counter
		r.counter++
	}
	return len(p), nil
}

func recomputeFooter(b []byte) []byte {
	cp := append([]byte(nil), b...)
	sum := sha256.Sum256(cp[:len(cp)-32])
	copy(cp[len(cp)-32:], sum[:])
	return cp
}

func TestVectorV1CanonicalizeFari(t *testing.T) {
	canon, sum, err := CanonicalizeFari([]byte(v1RawText))
	if err != nil {
		t.Fatalf("CanonicalizeFari(V1): %v", err)
	}
	if string(canon) != v1CanonText {
		t.Fatalf("canonical bytes = %q, want %q", canon, v1CanonText)
	}
	if len(canon) != 23 {
		t.Fatalf("canonical length = %d, want 23", len(canon))
	}
	if sum != v1ExpectedHash {
		t.Fatalf("V1 SHA-256 = %s, want %s", sum, v1ExpectedHash)
	}

	// Idempotence on already canonical text.
	canon2, sum2, err := CanonicalizeFari(canon)
	if err != nil || !bytes.Equal(canon2, canon) || sum2 != sum {
		t.Fatalf("CanonicalizeFari not idempotent: err=%v sum=%s", err, sum2)
	}

	// Bare CR and missing trailing LF.
	bare, _, err := CanonicalizeFari([]byte("fari 1\ra <say> \"hello\""))
	if err != nil || string(bare) != v1CanonText {
		t.Fatalf("bare CR normalization got %q err=%v", bare, err)
	}

	// Empty input stays empty with SHA-256 of empty bytes.
	empty, emptyHash, err := CanonicalizeFari(nil)
	if err != nil || len(empty) != 0 || emptyHash != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("empty canonicalization got len=%d hash=%s err=%v", len(empty), emptyHash, err)
	}

	// Inspect .fari.
	info, err := Inspect([]byte(v1RawText))
	if err != nil {
		t.Fatalf("Inspect(.fari): %v", err)
	}
	if info.Format != "fari" || info.Schema != TextSchema || info.ContentSHA256 != v1ExpectedHash || info.ContentSize != 23 {
		t.Fatalf("unexpected Inspect(.fari): %+v", info)
	}
}

func TestCanonicalizeFariNegative(t *testing.T) {
	if _, _, err := CanonicalizeFari([]byte{0xff, 0xfe, 0xfd}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("invalid UTF-8 err = %v, want ErrInvalidFormat", err)
	}
	if _, _, err := CanonicalizeFari([]byte("fari 1\x00bad\n")); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("NUL byte err = %v, want ErrInvalidFormat", err)
	}
	oversized := bytes.Repeat([]byte{'a'}, MaxFileBytes+1)
	if _, _, err := CanonicalizeFari(oversized); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("oversized .fari err = %v, want ErrInvalidFormat", err)
	}
}

func TestVectorV2BinaryFarib(t *testing.T) {
	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	bf := BinaryFile{
		Flags:         FlagFaribHasUTF8,
		CreatedUnixNs: uint64(created.UnixNano()),
		Metadata: Metadata{
			Schema:      BinarySchema,
			ContentType: "text/vnd.fari",
		},
		Frames: []Frame{
			{
				Kind:    FrameFariUTF8,
				Flags:   0,
				Payload: []byte(v1CanonText),
			},
		},
	}

	wire1, err := EncodeBinary(bf)
	if err != nil {
		t.Fatalf("EncodeBinary(V2): %v", err)
	}
	wire2, err := EncodeBinary(bf)
	if err != nil || !bytes.Equal(wire1, wire2) {
		t.Fatalf("EncodeBinary not deterministic")
	}
	if string(wire1[:8]) != MagicFarib {
		t.Fatalf("magic = %q, want %q", wire1[:8], MagicFarib)
	}
	if got := binary.BigEndian.Uint64(wire1[24:32]); got != 23 {
		t.Fatalf("UncompressedTotalLen = %d, want 23", got)
	}

	decoded, err := DecodeBinary(wire1)
	if err != nil {
		t.Fatalf("DecodeBinary(V2): %v", err)
	}
	if decoded.Flags != FlagFaribHasUTF8 || decoded.CreatedUnixNs != 1797724800000000000 {
		t.Fatalf("decoded header mismatch: %+v", decoded)
	}
	if decoded.Metadata != bf.Metadata {
		t.Fatalf("decoded metadata = %+v, want %+v", decoded.Metadata, bf.Metadata)
	}
	if len(decoded.Frames) != 1 || decoded.Frames[0].PayloadSHA256 != v1ExpectedHash || string(decoded.Frames[0].Payload) != v1CanonText {
		t.Fatalf("decoded frame mismatch: %+v", decoded.Frames)
	}

	// Defaulting empty Metadata.Schema produces byte-identical output.
	bfDefaultSchema := bf
	bfDefaultSchema.Metadata.Schema = ""
	wireDefault, err := EncodeBinary(bfDefaultSchema)
	if err != nil || !bytes.Equal(wireDefault, wire1) {
		t.Fatalf("defaulting empty Metadata.Schema diverged: err=%v", err)
	}

	// Inspect .farib.
	info, err := Inspect(wire1)
	if err != nil {
		t.Fatalf("Inspect(.farib): %v", err)
	}
	if info.Format != "farib" || info.Schema != BinarySchema || info.ContentSize != 23 || info.FooterSHA256 != decoded.FooterSHA256 {
		t.Fatalf("unexpected Inspect(.farib): %+v", info)
	}

	// 1-bit flip at every single byte offset MUST fail.
	for i := range wire1 {
		mut := append([]byte(nil), wire1...)
		mut[i] ^= 0x01
		_, err := DecodeBinary(mut)
		if err == nil {
			t.Fatalf("bit flip at byte %d unexpectedly succeeded", i)
		}
		if i < 8 && !errors.Is(err, ErrInvalidMagic) {
			t.Fatalf("magic bit flip at byte %d got %v, want ErrInvalidMagic", i, err)
		}
		if i >= 8 && !errors.Is(err, ErrTampered) {
			t.Fatalf("body/footer bit flip at byte %d got %v, want ErrTampered", i, err)
		}
	}

	v2Sum := sha256.Sum256(wire1)
	const wantV2SHA = "610a61922baeef7ef7dc81e8e1abf47a2ee3825732f30ccb70c386b8140e0276"
	const wantV2Footer = "15eb875e55c919cac82646a92728aaf5d897098bfc695fcd9c86a6c89b8a1835"
	if got := hex.EncodeToString(v2Sum[:]); got != wantV2SHA {
		t.Fatalf("V2 .farib sha256 = %s, want %s", got, wantV2SHA)
	}
	if decoded.FooterSHA256 != wantV2Footer {
		t.Fatalf("V2 .farib footer = %s, want %s", decoded.FooterSHA256, wantV2Footer)
	}
}

func TestBinaryFaribNegativeSecurity(t *testing.T) {
	valid, err := EncodeBinary(BinaryFile{
		Flags: FlagFaribHasUTF8 | FlagFaribPacked,
		Metadata: Metadata{
			Schema:       BinarySchema,
			ContentType:  "text/vnd.fari",
			SourceSHA256: v1ExpectedHash,
			Profile:      "fari4",
			Codec:        "packed1",
		},
		Frames: []Frame{
			{Kind: FrameFariUTF8, Payload: []byte(v1CanonText)},
			{Kind: FrameFari4Canon, Payload: []byte{1, 2, 3}},
			{Kind: FramePacked1, Payload: []byte{4, 5}},
			{Kind: FrameTimelineGorilla, Payload: []byte{6}},
			{Kind: FrameRawBytes, Payload: []byte{}},
		},
	})
	if err != nil {
		t.Fatalf("EncodeBinary multi-frame: %v", err)
	}
	if _, err := DecodeBinary(valid); err != nil {
		t.Fatalf("DecodeBinary multi-frame: %v", err)
	}

	// Reserved header flags (recomputed footer).
	badFlags := append([]byte(nil), valid...)
	binary.BigEndian.PutUint16(badFlags[8:10], 0x0004)
	if _, err := DecodeBinary(recomputeFooter(badFlags)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("reserved flags got %v, want ErrInvalidFormat", err)
	}

	// Trailing bytes before footer (recomputed footer).
	withTrailing := make([]byte, 0, len(valid)+1)
	withTrailing = append(withTrailing, valid[:len(valid)-32]...)
	withTrailing = append(withTrailing, 0x00)
	withTrailing = append(withTrailing, make([]byte, 32)...)
	if _, err := DecodeBinary(recomputeFooter(withTrailing)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("trailing byte got %v, want ErrInvalidFormat", err)
	}

	// UncompressedTotalLen mismatch (recomputed footer).
	badTotal := append([]byte(nil), valid...)
	binary.BigEndian.PutUint64(badTotal[24:32], 999)
	if _, err := DecodeBinary(recomputeFooter(badTotal)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("uncompressed total mismatch got %v, want ErrInvalidFormat", err)
	}

	// Per-frame SHA-256 mismatch (recomputed footer).
	metaLen := int(binary.BigEndian.Uint16(valid[10:12]))
	badFrameHash := append([]byte(nil), valid...)
	badFrameHash[32+metaLen+8] ^= 0xff
	if _, err := DecodeBinary(recomputeFooter(badFrameHash)); !errors.Is(err, ErrTampered) {
		t.Fatalf("frame SHA-256 mismatch got %v, want ErrTampered", err)
	}

	// Duplicate and case-variant JSON keys in Metadata (recomputed footer).
	for _, badMeta := range []string{
		`{"schema":"fari/file/binary/v1","schema":"fari/file/binary/v1"}`,
		`{"schema":"fari/file/binary/v1","Schema":"fari/file/binary/v1"}`,
		`{"schema":"fari/file/binary/v1","unknown":"x"}`,
		`{ "schema": "fari/file/binary/v1" }`,
	} {
		raw := buildRawFaribWithMeta(t, []byte(badMeta), []byte(v1CanonText))
		if _, err := DecodeBinary(raw); !errors.Is(err, ErrInvalidFormat) {
			t.Fatalf("bad metadata %s got %v, want ErrInvalidFormat", badMeta, err)
		}
	}

	// Oversized input.
	oversized := make([]byte, MaxFileBytes+1)
	copy(oversized[:8], MagicFarib)
	if _, err := DecodeBinary(oversized); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("oversized .farib got %v, want ErrInvalidFormat", err)
	}

	// Forged huge FrameCount OOM guard.
	forgedFrames := append([]byte(nil), valid...)
	binary.BigEndian.PutUint32(forgedFrames[12:16], MaxFrames)
	if _, err := DecodeBinary(recomputeFooter(forgedFrames)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("forged frame count got %v, want ErrInvalidFormat", err)
	}

	// Encode validation errors.
	if _, err := EncodeBinary(BinaryFile{}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("empty frames got %v, want ErrInvalidFormat", err)
	}
	if _, err := EncodeBinary(BinaryFile{Frames: []Frame{{Kind: 99, Payload: []byte("x")}}}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("invalid frame kind got %v, want ErrInvalidFormat", err)
	}
	if _, err := EncodeBinary(BinaryFile{Frames: []Frame{{Kind: FrameRawBytes, Flags: 1, Payload: []byte("x")}}}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("non-zero frame flags got %v, want ErrInvalidFormat", err)
	}
}

func buildRawFaribWithMeta(t *testing.T, metaBytes, payload []byte) []byte {
	t.Helper()
	h := sha256.Sum256(payload)
	total := 32 + len(metaBytes) + 40 + len(payload) + 32
	out := make([]byte, total)
	copy(out[0:8], MagicFarib)
	binary.BigEndian.PutUint16(out[8:10], FlagFaribHasUTF8)
	binary.BigEndian.PutUint16(out[10:12], uint16(len(metaBytes)))
	binary.BigEndian.PutUint32(out[12:16], 1)
	binary.BigEndian.PutUint64(out[16:24], 0)
	binary.BigEndian.PutUint64(out[24:32], uint64(len(payload)))
	pos := 32
	pos += copy(out[pos:], metaBytes)
	binary.BigEndian.PutUint16(out[pos:pos+2], FrameFariUTF8)
	binary.BigEndian.PutUint16(out[pos+2:pos+4], 0)
	binary.BigEndian.PutUint32(out[pos+4:pos+8], uint32(len(payload)))
	copy(out[pos+8:pos+40], h[:])
	pos += 40
	pos += copy(out[pos:], payload)
	footer := sha256.Sum256(out[:pos])
	copy(out[pos:], footer[:])
	return out
}

func TestVectorV3SignedFaris(t *testing.T) {
	sender, senderPub := deterministicIdentity(t, 1, 0x41)
	_, wrongPub := deterministicIdentity(t, 33, 0x61)

	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	midway := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	faris, err := Sign(sender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention: &RetentionPolicy{
			Mode:              RetentionStandard,
			DeleteAfterExpiry: true,
		},
	})
	if err != nil {
		t.Fatalf("Sign(V3): %v", err)
	}

	// Deterministic re-signing produces identical bytes (Ed25519 is deterministic).
	faris2, err := Sign(sender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention: &RetentionPolicy{
			Mode:              RetentionStandard,
			DeleteAfterExpiry: true,
		},
	})
	if err != nil || !bytes.Equal(faris, faris2) {
		t.Fatalf("Sign(V3) not deterministic")
	}

	sf, err := VerifySigned(faris, senderPub, midway)
	if err != nil {
		t.Fatalf("VerifySigned(V3) at midway: %v", err)
	}
	if string(sf.Payload) != v1CanonText || sf.Header.ContentSHA256 != v1ExpectedHash {
		t.Fatalf("verified payload mismatch: %+v", sf.Header)
	}
	if sf.Header.SignerID != senderPub.ID() {
		t.Fatalf("signer_id = %s, want %s", sf.Header.SignerID, senderPub.ID())
	}

	// Exact expiry boundary MUST fail with ErrExpired.
	if _, err := VerifySigned(faris, senderPub, expires); !errors.Is(err, ErrExpired) {
		t.Fatalf("VerifySigned at exact expiry got %v, want ErrExpired", err)
	}
	if _, err := VerifySigned(faris, senderPub, expires.Add(time.Second)); !errors.Is(err, ErrExpired) {
		t.Fatalf("VerifySigned after expiry got %v, want ErrExpired", err)
	}

	// Wrong pinned key MUST fail with ErrSignatureInvalid.
	if _, err := VerifySigned(faris, wrongPub, midway); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("VerifySigned wrong key got %v, want ErrSignatureInvalid", err)
	}

	// Same Ed25519 key paired with wrong X25519 key MUST fail with ErrSignatureInvalid.
	hybridPub := nex.Public{Signing: senderPub.Signing, Encryption: wrongPub.Encryption}
	if _, err := VerifySigned(faris, hybridPub, midway); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("VerifySigned mismatched X25519 key got %v, want ErrSignatureInvalid", err)
	}

	// Inspect .faris.
	info, err := Inspect(faris)
	if err != nil {
		t.Fatalf("Inspect(.faris): %v", err)
	}
	if info.Format != "faris" || info.SignerID != senderPub.ID() || info.ExpiresAtUTC != "2026-12-21T00:00:00Z" {
		t.Fatalf("unexpected Inspect(.faris): %+v", info)
	}

	// Detached mode.
	detached, err := Sign(sender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		Detached:     true,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
	})
	if err != nil {
		t.Fatalf("Sign detached: %v", err)
	}
	if _, err := VerifySigned(detached, senderPub, midway); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("VerifySigned on detached got %v, want ErrInvalidFormat", err)
	}
	if _, err := VerifyDetached(faris, []byte(v1CanonText), senderPub, midway); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("VerifyDetached on embedded got %v, want ErrInvalidFormat", err)
	}
	dsf, err := VerifyDetached(detached, []byte(v1CanonText), senderPub, midway)
	if err != nil {
		t.Fatalf("VerifyDetached: %v", err)
	}
	if dsf.Flags != FlagFarisDetached || len(dsf.Payload) != 0 {
		t.Fatalf("unexpected detached SignedFile: %+v", dsf)
	}
	if _, err := VerifyDetached(detached, []byte("fari 1\ntampered\n"), senderPub, midway); !errors.Is(err, ErrTampered) {
		t.Fatalf("VerifyDetached tampered payload got %v, want ErrTampered", err)
	}

	v3Sum := sha256.Sum256(faris)
	const wantV3SHA = "5096811414ba96eddd83ef78cb7cac240ed2d3832a959feb324abe1dd4d5c526"
	const wantV3Footer = "0779f00cb46ca8b6874b62140b244abc681d69e53898006c8b90d39441961f99"
	if got := hex.EncodeToString(v3Sum[:]); got != wantV3SHA {
		t.Fatalf("V3 .faris sha256 = %s, want %s", got, wantV3SHA)
	}
	if sf.FooterSHA256 != wantV3Footer {
		t.Fatalf("V3 .faris footer = %s, want %s", sf.FooterSHA256, wantV3Footer)
	}
}

func TestSignedFarisNegativeSecurity(t *testing.T) {
	sender, senderPub := deterministicIdentity(t, 1, 0x41)
	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

	// Non-canonical .fari rejected when content_kind="fari".
	if _, err := Sign(sender, []byte(v1RawText), SignOptions{ContentKind: ContentKindFari, CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("non-canonical .fari Sign got %v, want ErrInvalidFormat", err)
	}

	// Corrupt .farib rejected when content_kind="farib".
	if _, err := Sign(sender, []byte("not-farib"), SignOptions{ContentKind: ContentKindFarib, CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("invalid .farib Sign got %v, want ErrInvalidFormat", err)
	}

	// Retention violations.
	badRetentions := []*RetentionPolicy{
		{Mode: "bogus"},
		{Mode: RetentionStandard, MinRetainUntilUTC: "2026-12-25T00:00:00Z", MaxRetainUntilUTC: "2026-12-22T00:00:00Z"},
		{Mode: RetentionStandard, MaxRetainUntilUTC: "2026-12-19T00:00:00Z"},
		{Mode: RetentionStandard, MinRetainUntilUTC: "2026-12-25T00:00:00Z", DeleteAfterExpiry: true},
	}
	for i, ret := range badRetentions {
		if _, err := Sign(sender, []byte("hello"), SignOptions{
			ContentKind:  ContentKindRaw,
			CreatedAtUTC: created,
			ExpiresAtUTC: expires,
			Retention:    ret,
		}); !errors.Is(err, ErrRetentionViolation) {
			t.Fatalf("bad retention[%d] got %v, want ErrRetentionViolation", i, err)
		}
	}

	// Duplicate / case-variant JSON keys inside .faris header (with recomputed footer).
	validFaris, err := Sign(sender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
	})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	origHdrLen := int(binary.BigEndian.Uint32(validFaris[12:16]))
	origHdr := string(validFaris[16 : 16+origHdrLen])
	dupHdr := strings.Replace(origHdr, `"schema":"fari/file/signed/v1"`, `"schema":"fari/file/signed/v1","Schema":"fari/file/signed/v1"`, 1)
	tampered := rebuildFarisHeader(validFaris, []byte(dupHdr))
	if _, err := VerifySigned(tampered, senderPub, created.Add(time.Hour)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("duplicate JSON key in .faris header got %v, want ErrInvalidFormat", err)
	}

	// Tampered signature with recomputed footer -> ErrSignatureInvalid.
	badSig := append([]byte(nil), validFaris...)
	badSig[len(badSig)-32-1] ^= 0x80
	if _, err := VerifySigned(recomputeFooter(badSig), senderPub, created.Add(time.Hour)); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("tampered signature got %v, want ErrSignatureInvalid", err)
	}

	// Tampered flags (embedded->detached) with recomputed footer -> ErrInvalidFormat or ErrSignatureInvalid.
	flippedFlags := append([]byte(nil), validFaris...)
	binary.BigEndian.PutUint16(flippedFlags[8:10], FlagFarisDetached)
	if _, err := VerifySigned(recomputeFooter(flippedFlags), senderPub, created.Add(time.Hour)); err == nil {
		t.Fatalf("flipped embedded->detached flag unexpectedly passed")
	}

	// Oversized .faris.
	oversized := make([]byte, MaxFileBytes+1)
	copy(oversized[:8], MagicFaris)
	if _, err := VerifySigned(oversized, senderPub, created); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("oversized .faris got %v, want ErrInvalidFormat", err)
	}
}

func rebuildFarisHeader(orig, newHeader []byte) []byte {
	oldLen := int(binary.BigEndian.Uint32(orig[12:16]))
	rest := orig[16+oldLen : len(orig)-32]
	out := make([]byte, 0, 16+len(newHeader)+len(rest)+32)
	out = append(out, orig[:12]...)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(newHeader)))
	out = append(out, lenBuf[:]...)
	out = append(out, newHeader...)
	out = append(out, rest...)
	sum := sha256.Sum256(out)
	out = append(out, sum[:]...)
	return out
}

func TestVectorV4EncryptedFarix(t *testing.T) {
	sender, senderPub := deterministicIdentity(t, 1, 0x41)
	r1, r1Pub := deterministicIdentity(t, 33, 0x61)
	r2, r2Pub := deterministicIdentity(t, 65, 0x81)
	r3, _ := deterministicIdentity(t, 97, 0xa1)

	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	midway := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fixedID := [16]byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}

	makeOpts := func() EncryptOptions {
		return EncryptOptions{
			ContentKind:  ContentKindFari,
			CreatedAtUTC: created,
			ExpiresAtUTC: expires,
			Retention: &RetentionPolicy{
				Mode:              RetentionStandard,
				DeleteAfterExpiry: true,
			},
			Labels:      map[string]string{"env": "test", "vector": "v4"},
			Rand:        &deterministicReader{counter: 0x10},
			FixedFileID: &fixedID,
		}
	}

	// Recipient input order MUST NOT affect canonical wire bytes.
	farix1, err := Encrypt(sender, []nex.Public{r1Pub, r2Pub}, []byte(v1CanonText), makeOpts())
	if err != nil {
		t.Fatalf("Encrypt(V4, [R1,R2]): %v", err)
	}
	farix2, err := Encrypt(sender, []nex.Public{r2Pub, r1Pub}, []byte(v1CanonText), makeOpts())
	if err != nil {
		t.Fatalf("Encrypt(V4, [R2,R1]): %v", err)
	}
	if !bytes.Equal(farix1, farix2) {
		t.Fatalf("Encrypt(V4) not deterministic across recipient input ordering")
	}

	// Both R1 and R2 decrypt to exact V1 canonical bytes.
	for name, rec := range map[string]nex.Identity{"R1": r1, "R2": r2} {
		sf, ef, err := Decrypt(farix1, rec, senderPub, midway)
		if err != nil {
			t.Fatalf("Decrypt(V4, %s): %v", name, err)
		}
		if string(sf.Payload) != v1CanonText || sf.Header.ContentSHA256 != v1ExpectedHash {
			t.Fatalf("Decrypt(%s) payload mismatch: %q", name, sf.Payload)
		}
		if ef.Header.FileID != hex.EncodeToString(fixedID[:]) || len(ef.Header.Recipients) != 2 {
			t.Fatalf("Decrypt(%s) outer header mismatch: %+v", name, ef.Header)
		}
	}

	// Non-recipient R3 fails with ErrRecipientNotFound.
	if _, _, err := Decrypt(farix1, r3, senderPub, midway); !errors.Is(err, ErrRecipientNotFound) {
		t.Fatalf("Decrypt(R3) got %v, want ErrRecipientNotFound", err)
	}

	// Exact expiry boundary fails with ErrExpired (even for R3 before ECDH).
	if _, _, err := Decrypt(farix1, r1, senderPub, expires); !errors.Is(err, ErrExpired) {
		t.Fatalf("Decrypt(R1) at expiry got %v, want ErrExpired", err)
	}
	if _, _, err := Decrypt(farix1, r3, senderPub, expires); !errors.Is(err, ErrExpired) {
		t.Fatalf("Decrypt(R3) at expiry got %v, want ErrExpired", err)
	}

	// Wrong pinned sender fails ErrSignatureInvalid BEFORE recipient lookup / ECDH.
	if _, _, err := Decrypt(farix1, r3, r1Pub, midway); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("Decrypt wrong pinned sender for R3 got %v, want ErrSignatureInvalid", err)
	}

	// Inspect .farix.
	info, err := Inspect(farix1)
	if err != nil {
		t.Fatalf("Inspect(.farix): %v", err)
	}
	if info.Format != "farix" || info.Schema != EncryptedSchema || info.SignerID != senderPub.ID() || len(info.RecipientIDs) != 2 {
		t.Fatalf("unexpected Inspect(.farix): %+v", info)
	}

	// Production CSPRNG path (Rand == nil) produces unique ciphertexts that decrypt cleanly.
	prod1, err := Encrypt(sender, []nex.Public{r1Pub}, []byte(v1CanonText), EncryptOptions{ContentKind: ContentKindFari, CreatedAtUTC: created})
	if err != nil {
		t.Fatalf("Encrypt prod1: %v", err)
	}
	prod2, err := Encrypt(sender, []nex.Public{r1Pub}, []byte(v1CanonText), EncryptOptions{ContentKind: ContentKindFari, CreatedAtUTC: created})
	if err != nil {
		t.Fatalf("Encrypt prod2: %v", err)
	}
	if bytes.Equal(prod1, prod2) {
		t.Fatalf("production CSPRNG Encrypt produced identical ciphertexts")
	}
	if sf, _, err := Decrypt(prod1, r1, senderPub, midway); err != nil || string(sf.Payload) != v1CanonText {
		t.Fatalf("Decrypt prod1: err=%v payload=%q", err, sf.Payload)
	}

	v4Sum := sha256.Sum256(farix1)
	const wantV4SHA = "dcf29f0e3e0f1c964ef10eebefa5c76a45fc2315a98def3cb81f51c788cd1fad"
	const wantV4Footer = "42402b9c04bbc6957a74ac705e34518d9a296daca6992582b8114df1d1a90342"
	if got := hex.EncodeToString(v4Sum[:]); got != wantV4SHA {
		t.Fatalf("V4 .farix sha256 = %s, want %s", got, wantV4SHA)
	}
	if info.FooterSHA256 != wantV4Footer {
		t.Fatalf("V4 .farix footer = %s, want %s", info.FooterSHA256, wantV4Footer)
	}
}

func TestEncryptedFarixNegativeSecurity(t *testing.T) {
	sender, senderPub := deterministicIdentity(t, 1, 0x41)
	otherSender, _ := deterministicIdentity(t, 129, 0xc1)
	r1, r1Pub := deterministicIdentity(t, 33, 0x61)
	r2, r2Pub := deterministicIdentity(t, 65, 0x81)
	r3, _ := deterministicIdentity(t, 97, 0xa1)

	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	midway := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// 1. Duplicate recipient ID rejected at Encrypt.
	if _, err := Encrypt(sender, []nex.Public{r1Pub, r1Pub}, []byte(v1CanonText), EncryptOptions{CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("duplicate recipient ID got %v, want ErrInvalidFormat", err)
	}

	// 2. Duplicate X25519 encryption key with distinct Ed25519 key rejected at Encrypt.
	dupEncPub := nex.Public{Signing: r2Pub.Signing, Encryption: r1Pub.Encryption}
	if _, err := Encrypt(sender, []nex.Public{r1Pub, dupEncPub}, []byte(v1CanonText), EncryptOptions{CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("duplicate recipient X25519 key got %v, want ErrInvalidFormat", err)
	}

	// 3. Low-order X25519 public key rejected at Encrypt.
	lowOrder := nex.Public{Signing: r1Pub.Signing, Encryption: make([]byte, 32)}
	if _, err := Encrypt(sender, []nex.Public{lowOrder}, []byte(v1CanonText), EncryptOptions{CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("all-zero X25519 key got %v, want ErrInvalidFormat", err)
	}
	smallOrderPoint := []byte{0xe0, 0xeb, 0x7a, 0x7c, 0x3b, 0x41, 0xb8, 0xae, 0x16, 0x56, 0xe3, 0xfa, 0xf1, 0x9f, 0xc4, 0x6a, 0xda, 0x09, 0x8d, 0xeb, 0x9c, 0x32, 0xb1, 0xfd, 0x86, 0x62, 0x05, 0x16, 0x5f, 0x49, 0xb8, 0x00}
	smallOrderPub := nex.Public{Signing: r1Pub.Signing, Encryption: smallOrderPoint}
	if _, err := Encrypt(sender, []nex.Public{smallOrderPub}, []byte(v1CanonText), EncryptOptions{CreatedAtUTC: created}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("small-order X25519 key got %v, want ErrInvalidFormat", err)
	}

	validFarix, err := Encrypt(sender, []nex.Public{r1Pub, r2Pub}, []byte(v1CanonText), EncryptOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Rand:         &deterministicReader{counter: 0x20},
	})
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	// 4. Raw 1-bit flip in header without recomputing footer -> ErrTampered.
	bitFlipped := append([]byte(nil), validFarix...)
	bitFlipped[20] ^= 0x01
	if _, _, err := Decrypt(bitFlipped, r1, senderPub, midway); !errors.Is(err, ErrTampered) {
		t.Fatalf("bit flip without footer update got %v, want ErrTampered", err)
	}

	// 5. Outer header tamper WITH recomputed footer -> ErrSignatureInvalid BEFORE ECDH (even for R3).
	raw, err := parseEncryptedRaw(validFarix)
	if err != nil {
		t.Fatalf("parseEncryptedRaw: %v", err)
	}
	tamperedHdr := raw.header
	tamperedHdr.ExpiresAtUTC = "2026-12-22T00:00:00Z"
	tamperedHdrBytes, _ := json.Marshal(tamperedHdr)
	rebuiltNoResign := assembleFarixWire(tamperedHdrBytes, raw.payloadNonce, raw.ciphertext, raw.outerSig)
	if _, _, err := Decrypt(rebuiltNoResign, r3, senderPub, midway); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("outer header tamper (no resign) for R3 got %v, want ErrSignatureInvalid", err)
	}

	// 6. Tampered wrapAAD / payloadAAD EVEN IF outer signature is re-signed by sender!
	// Modifying ExpiresAtUTC breaks BOTH wrapAAD (CEK unwrap) and payloadAAD (headerDigest).
	ctHash := sha256.Sum256(raw.ciphertext)
	resignedSig := ed25519.Sign(ed25519.PrivateKey(sender.Signing), buildEncryptedSigInput(0, tamperedHdrBytes, raw.payloadNonce, uint64(len(raw.ciphertext)), ctHash[:]))
	resignedTamperedAAD := assembleFarixWire(tamperedHdrBytes, raw.payloadNonce, raw.ciphertext, resignedSig)
	if _, _, err := Decrypt(resignedTamperedAAD, r1, senderPub, midway); !errors.Is(err, ErrTampered) {
		t.Fatalf("tampered wrapAAD/payloadAAD (resigned) got %v, want ErrTampered", err)
	}

	// 7. Tampered payloadAAD alone (header mutated by dropping R2 slot while keeping R1 slot intact and re-signing).
	// R1's wrapAAD still passes (CEK unwraps!), proving payloadAAD catches headerDigest mutation!
	var r1OnlySlot []RecipientSlot
	for _, s := range raw.header.Recipients {
		if s.RecipientID == r1Pub.ID() {
			r1OnlySlot = append(r1OnlySlot, s)
		}
	}
	droppedRecHdr := raw.header
	droppedRecHdr.Recipients = r1OnlySlot
	droppedHdrBytes, _ := json.Marshal(droppedRecHdr)
	droppedSig := ed25519.Sign(ed25519.PrivateKey(sender.Signing), buildEncryptedSigInput(0, droppedHdrBytes, raw.payloadNonce, uint64(len(raw.ciphertext)), ctHash[:]))
	droppedFarix := assembleFarixWire(droppedHdrBytes, raw.payloadNonce, raw.ciphertext, droppedSig)
	if _, _, err := Decrypt(droppedFarix, r1, senderPub, midway); !errors.Is(err, ErrTampered) {
		t.Fatalf("tampered payloadAAD (recipient stripped + resigned) got %v, want ErrTampered", err)
	}

	// 7b. Cross-recipient WrappedCEK swap (replace R2's WrappedCEK with R1's WrappedCEK and re-sign).
	swappedSlotHdr := raw.header
	swappedSlots := append([]RecipientSlot(nil), raw.header.Recipients...)
	var r1SlotIdx, r2SlotIdx int
	for i, s := range swappedSlots {
		if s.RecipientID == r1Pub.ID() {
			r1SlotIdx = i
		}
		if s.RecipientID == r2Pub.ID() {
			r2SlotIdx = i
		}
	}
	swappedSlots[r2SlotIdx].EphemeralX25519 = swappedSlots[r1SlotIdx].EphemeralX25519
	swappedSlots[r2SlotIdx].WrapNonce = swappedSlots[r1SlotIdx].WrapNonce
	swappedSlots[r2SlotIdx].WrappedCEK = swappedSlots[r1SlotIdx].WrappedCEK
	swappedSlotHdr.Recipients = swappedSlots
	swappedSlotHdrBytes, _ := json.Marshal(swappedSlotHdr)
	swappedSlotSig := ed25519.Sign(ed25519.PrivateKey(sender.Signing), buildEncryptedSigInput(0, swappedSlotHdrBytes, raw.payloadNonce, uint64(len(raw.ciphertext)), ctHash[:]))
	swappedSlotFarix := assembleFarixWire(swappedSlotHdrBytes, raw.payloadNonce, raw.ciphertext, swappedSlotSig)
	if _, _, err := Decrypt(swappedSlotFarix, r2, senderPub, midway); !errors.Is(err, ErrTampered) {
		t.Fatalf("cross-recipient slot splice got %v, want ErrTampered", err)
	}

	// 8. Inner signer swap: inner .faris signed by otherSender, sealed & outer-signed by sender -> ErrSignerMismatch.
	swappedInner, err := Sign(otherSender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
	})
	if err != nil {
		t.Fatalf("Sign(otherSender): %v", err)
	}
	swappedFarix := sealArbitraryInnerForTest(t, sender, r1Pub, swappedInner, created, expires, nil)
	if _, _, err := Decrypt(swappedFarix, r1, senderPub, midway); !errors.Is(err, ErrSignerMismatch) {
		t.Fatalf("inner signer swap got %v, want ErrSignerMismatch", err)
	}

	// 9. Inner/outer expiry mismatch -> ErrSignerMismatch (and ErrTampered).
	mismatchedInner, err := Sign(sender, []byte(v1CanonText), SignOptions{
		ContentKind:  ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Sign(mismatched expiry): %v", err)
	}
	mismatchedFarix := sealArbitraryInnerForTest(t, sender, r1Pub, mismatchedInner, created, expires, nil)
	if _, _, err := Decrypt(mismatchedFarix, r1, senderPub, midway); !errors.Is(err, ErrSignerMismatch) {
		t.Fatalf("inner/outer expiry mismatch got %v, want ErrSignerMismatch", err)
	}

	// 10. Duplicate / case-variant JSON key in EncryptedHeader -> ErrInvalidFormat.
	dupHdrBytes := []byte(strings.Replace(string(raw.headerBytes), `"inner_kind":"faris"`, `"inner_kind":"faris","Inner_Kind":"faris"`, 1))
	dupFarix := assembleFarixWire(dupHdrBytes, raw.payloadNonce, raw.ciphertext, raw.outerSig)
	if _, _, err := Decrypt(dupFarix, r1, senderPub, midway); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("duplicate JSON key in .farix header got %v, want ErrInvalidFormat", err)
	}

	// 11. Oversized .farix -> ErrInvalidFormat.
	oversized := make([]byte, MaxFileBytes+1)
	copy(oversized[:8], MagicFarix)
	if _, _, err := Decrypt(oversized, r1, senderPub, midway); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("oversized .farix got %v, want ErrInvalidFormat", err)
	}
}

func assembleFarixWire(headerBytes, payloadNonce, ciphertext, outerSig []byte) []byte {
	total := farixFixedHeaderLen + len(headerBytes) + len(payloadNonce) + farixCiphertextLenPos + len(ciphertext) + farixOuterSigLen + farixFooterLen
	out := make([]byte, total)
	copy(out[0:8], MagicFarix)
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], 0)
	binary.BigEndian.PutUint32(out[12:16], uint32(len(headerBytes)))
	pos := farixFixedHeaderLen
	pos += copy(out[pos:], headerBytes)
	pos += copy(out[pos:], payloadNonce)
	binary.BigEndian.PutUint64(out[pos:pos+8], uint64(len(ciphertext)))
	pos += 8
	pos += copy(out[pos:], ciphertext)
	pos += copy(out[pos:], outerSig)
	sum := sha256.Sum256(out[:pos])
	copy(out[pos:], sum[:])
	return out
}

func sealArbitraryInnerForTest(t *testing.T, sender nex.Identity, recPub nex.Public, inner []byte, created, expires time.Time, ret *RetentionPolicy) []byte {
	t.Helper()
	senderPub, err := sender.Public()
	if err != nil {
		t.Fatal(err)
	}
	fileID := "00112233445566778899aabbccddeeff"
	cek := bytes.Repeat([]byte{0x42}, 32)
	payloadNonce := bytes.Repeat([]byte{0x11}, 12)
	wrapNonce := bytes.Repeat([]byte{0x22}, 12)
	ephRaw := bytes.Repeat([]byte{0x33}, 32)
	ephPriv, err := ecdh.X25519().NewPrivateKey(ephRaw)
	if err != nil {
		t.Fatal(err)
	}
	recECDH, err := ecdh.X25519().NewPublicKey(recPub.Encryption)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := ephPriv.ECDH(recECDH)
	if err != nil {
		t.Fatal(err)
	}
	ephPubBytes := ephPriv.PublicKey().Bytes()
	salt := append(append([]byte(nil), ephPubBytes...), recPub.Encryption...)
	kek, err := hkdf.Key(sha256.New, ss, salt, buildWrapInfo(fileID, senderPub.ID(), recPub.ID()), 32)
	if err != nil {
		t.Fatal(err)
	}
	createdStr := created.UTC().Format(time.RFC3339Nano)
	expiresStr := expires.UTC().Format(time.RFC3339Nano)
	wrapGCM, _ := newAES256GCM(kek)
	wrappedCEK := wrapGCM.Seal(nil, wrapNonce, cek, buildWrapAAD(fileID, senderPub.ID(), recPub.ID(), createdStr, expiresStr))

	hdr := EncryptedHeader{
		Schema:              EncryptedSchema,
		FileID:              fileID,
		SenderID:            senderPub.ID(),
		SenderEd25519SHA256: ed25519SHA256Hex(senderPub.Signing),
		SenderPublic:        senderPub,
		CipherSuite:         CipherSuite,
		InnerKind:           "faris",
		CreatedAtUTC:        createdStr,
		ExpiresAtUTC:        expiresStr,
		Retention:           ret,
		Recipients: []RecipientSlot{
			{
				RecipientID:     recPub.ID(),
				EphemeralX25519: base64.StdEncoding.EncodeToString(ephPubBytes),
				WrapNonce:       base64.StdEncoding.EncodeToString(wrapNonce),
				WrappedCEK:      base64.StdEncoding.EncodeToString(wrappedCEK),
			},
		},
	}
	hdrBytes, _ := json.Marshal(hdr)
	hdrDigest := sha256.Sum256(hdrBytes)
	payloadKey, err := hkdf.Key(sha256.New, cek, payloadNonce, buildPayloadInfo(fileID, senderPub.ID()), 32)
	if err != nil {
		t.Fatal(err)
	}
	payloadGCM, _ := newAES256GCM(payloadKey)
	ciphertext := payloadGCM.Seal(nil, payloadNonce, inner, buildPayloadAAD(hdrDigest[:], payloadNonce))
	ctHash := sha256.Sum256(ciphertext)
	outerSig := ed25519.Sign(ed25519.PrivateKey(sender.Signing), buildEncryptedSigInput(0, hdrBytes, payloadNonce, uint64(len(ciphertext)), ctHash[:]))
	return assembleFarixWire(hdrBytes, payloadNonce, ciphertext, outerSig)
}

func TestSafeFileIOSymlinkOversizedAndAtomicVisibility(t *testing.T) {
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.fari")
	if err := WriteFileSafe(realFile, []byte(v1CanonText), 0o644, false); err != nil {
		t.Fatalf("WriteFileSafe initial: %v", err)
	}

	// Refuses overwrite without force and leaves original intact with no stray tmp files.
	if err := WriteFileSafe(realFile, []byte("new\n"), 0o644, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("WriteFileSafe existing without force got %v, want os.ErrExist", err)
	}
	got, err := ReadFileSafe(realFile, MaxFileBytes)
	if err != nil || string(got) != v1CanonText {
		t.Fatalf("original file altered after refused write: got=%q err=%v", got, err)
	}
	assertNoTempFiles(t, dir)

	// Atomic overwrite with force=true succeeds and leaves no stray tmp files.
	if err := WriteFileSafe(realFile, []byte("fari 1\na <say> \"updated\"\n"), 0o644, true); err != nil {
		t.Fatalf("WriteFileSafe force=true: %v", err)
	}
	got, err = ReadFileSafe(realFile, MaxFileBytes)
	if err != nil || string(got) != "fari 1\na <say> \"updated\"\n" {
		t.Fatalf("updated file mismatch: got=%q err=%v", got, err)
	}
	assertNoTempFiles(t, dir)

	// Symlink read and write MUST be rejected.
	linkPath := filepath.Join(dir, "link.fari")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}
	if _, err := ReadFileSafe(linkPath, MaxFileBytes); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("ReadFileSafe symlink got %v, want ErrInvalidFormat", err)
	}
	if err := WriteFileSafe(linkPath, []byte("evil\n"), 0o644, true); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("WriteFileSafe symlink got %v, want ErrInvalidFormat", err)
	}
	assertNoTempFiles(t, dir)

	// Directory read and write MUST be rejected.
	if _, err := ReadFileSafe(dir, MaxFileBytes); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("ReadFileSafe dir got %v, want ErrInvalidFormat", err)
	}
	if err := WriteFileSafe(dir, []byte("evil\n"), 0o644, true); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("WriteFileSafe dir got %v, want ErrInvalidFormat", err)
	}

	// Oversized read rejected against caller limit.
	if _, err := ReadFileSafe(realFile, 4); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("ReadFileSafe oversized got %v, want ErrInvalidFormat", err)
	}

	// Oversized write fails before modifying destination.
	if err := WriteFileSafe(realFile, make([]byte, MaxFileBytes+1), 0o644, true); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("WriteFileSafe oversized got %v, want ErrInvalidFormat", err)
	}
	got, err = ReadFileSafe(realFile, MaxFileBytes)
	if err != nil || string(got) != "fari 1\na <say> \"updated\"\n" {
		t.Fatalf("file modified after rejected oversized write: got=%q err=%v", got, err)
	}
	assertNoTempFiles(t, dir)
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".farifile-tmp-") {
			t.Fatalf("stray temporary staging file left behind: %s", e.Name())
		}
	}
}

func TestInspectNegative(t *testing.T) {
	// Invalid Fari binary magic version byte.
	if _, err := Inspect([]byte("FARIB1\x00\x02payload")); !errors.Is(err, ErrInvalidMagic) {
		t.Fatalf("Inspect bad magic version got %v, want ErrInvalidMagic", err)
	}
	// Arbitrary binary garbage with NUL.
	if _, err := Inspect([]byte{0x00, 0x01, 0x02, 0x03}); !errors.Is(err, ErrInvalidMagic) {
		t.Fatalf("Inspect binary garbage got %v, want ErrInvalidMagic", err)
	}
	// Oversized input.
	if _, err := Inspect(make([]byte, MaxFileBytes+1)); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("Inspect oversized got %v, want ErrInvalidFormat", err)
	}
}
