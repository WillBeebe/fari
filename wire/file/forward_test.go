package file_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"testing"
	"time"

	farifile "github.com/WillBeebe/fari/file"
	faricanonical "github.com/WillBeebe/fari/file/canonical"
	wirefile "github.com/WillBeebe/fari/wire/file"
	wirecanonical "github.com/WillBeebe/fari/wire/internal/canonical"
	"github.com/WillBeebe/nexum/v3/nex"
)

func deterministicID(t *testing.T, edStart, xStart byte) (nex.Identity, nex.Public) {
	t.Helper()
	var edSeed, xSeed [32]byte
	for i := range 32 {
		edSeed[i] = edStart + byte(i)
		xSeed[i] = xStart + byte(i)
	}
	xSeed[0] &= 248
	xSeed[31] &= 127
	xSeed[31] |= 64
	edPriv := ed25519.NewKeyFromSeed(edSeed[:])
	xPriv, err := ecdh.X25519().NewPrivateKey(xSeed[:])
	if err != nil {
		t.Fatal(err)
	}
	id := nex.Identity{Signing: []byte(edPriv), Encryption: xPriv.Bytes()}
	pub, err := id.Public()
	if err != nil {
		t.Fatal(err)
	}
	return id, pub
}

type detReader byte

func (r *detReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(*r)
		*r++
	}
	return len(p), nil
}

func TestForwardingWrapperTypeAndSentinelIdentity(t *testing.T) {
	// Type identity: wirefile types pass directly to farifile without conversion.
	bf := wirefile.BinaryFile{
		Flags:         wirefile.FlagFaribHasUTF8,
		CreatedUnixNs: uint64(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixNano()),
		Metadata:      wirefile.Metadata{Schema: wirefile.BinarySchema, ContentType: "text/vnd.fari"},
		Frames:        []wirefile.Frame{{Kind: wirefile.FrameFariUTF8, Payload: []byte("fari 1\na <say> \"hello\"\n")}},
	}
	bWire, err := wirefile.EncodeBinary(bf)
	if err != nil {
		t.Fatal(err)
	}
	bDirect, err := farifile.EncodeBinary(bf)
	if err != nil || !bytes.Equal(bWire, bDirect) {
		t.Fatalf("forwarding EncodeBinary mismatch: err=%v", err)
	}
	decoded, err := farifile.DecodeBinary(bWire)
	if err != nil {
		t.Fatal(err)
	}
	var aliasCheck wirefile.BinaryFile = decoded
	if aliasCheck.FooterSHA256 != "15eb875e55c919cac82646a92728aaf5d897098bfc695fcd9c86a6c89b8a1835" {
		t.Fatalf("unexpected V2 footer: %s", aliasCheck.FooterSHA256)
	}

	// Sentinel identity across wirefile and farifile.
	if _, _, err := wirefile.CanonicalizeFari([]byte{0xff}); !errors.Is(err, wirefile.ErrInvalidFormat) || !errors.Is(err, farifile.ErrInvalidFormat) {
		t.Fatalf("CanonicalizeFari error sentinel mismatch: %v", err)
	}
	if _, err := wirefile.Inspect([]byte{0x00, 0x01}); !errors.Is(err, wirefile.ErrInvalidMagic) || !errors.Is(err, farifile.ErrInvalidMagic) {
		t.Fatalf("Inspect error sentinel mismatch: %v", err)
	}

	// Golden V3 .faris and V4 .farix cross-verification between wirefile and farifile.
	sender, senderPub := deterministicID(t, 1, 0x41)
	r1, r1Pub := deterministicID(t, 33, 0x61)
	_, r2Pub := deterministicID(t, 65, 0x81)
	created := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	midway := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	faris, err := wirefile.Sign(sender, []byte("fari 1\na <say> \"hello\"\n"), wirefile.SignOptions{
		ContentKind:  wirefile.ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention:    &wirefile.RetentionPolicy{Mode: wirefile.RetentionStandard, MaxRetainUntilUTC: "2026-12-30T00:00:00Z"},
		Labels:       map[string]string{"env": "vector"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sf, err := farifile.VerifySigned(faris, senderPub, midway); err != nil || sf.Header.SignerID != senderPub.ID() {
		t.Fatalf("farifile failed verifying wirefile .faris: err=%v", err)
	}
	if _, err := wirefile.VerifySigned(faris, senderPub, expires); !errors.Is(err, farifile.ErrExpired) {
		t.Fatalf("expiry mismatch: %v", err)
	}
	tampered := append([]byte(nil), faris...)
	tampered[len(tampered)-40] ^= 0x01
	if _, err := wirefile.VerifySigned(tampered, senderPub, midway); !errors.Is(err, farifile.ErrSignatureInvalid) && !errors.Is(err, farifile.ErrTampered) {
		t.Fatalf("tampered .faris expected ErrSignatureInvalid or ErrTampered, got: %v", err)
	}

	var rng detReader = 0x10
	var fileID [16]byte
	for i := range fileID {
		fileID[i] = byte(i + 1)
	}
	farix, err := farifile.Encrypt(sender, []nex.Public{r1Pub, r2Pub}, []byte("fari 1\na <say> \"hello\"\n"), farifile.EncryptOptions{
		ContentKind:  farifile.ContentKindFari,
		CreatedAtUTC: created,
		ExpiresAtUTC: expires,
		Retention:    &farifile.RetentionPolicy{Mode: farifile.RetentionStandard, DeleteAfterExpiry: true},
		Labels:       map[string]string{"env": "test", "vector": "v4"},
		Rand:         &rng,
		FixedFileID:  &fileID,
	})
	if err != nil {
		t.Fatal(err)
	}
	v4Sum := sha256.Sum256(farix)
	if hex.EncodeToString(v4Sum[:]) != "dcf29f0e3e0f1c964ef10eebefa5c76a45fc2315a98def3cb81f51c788cd1fad" {
		t.Fatalf("V4 sha256 mismatch: %x", v4Sum)
	}
	if sf, ef, err := wirefile.Decrypt(farix, r1, senderPub, midway); err != nil || len(ef.Header.Recipients) != 2 || len(sf.Payload) == 0 {
		t.Fatalf("wirefile failed decrypting farifile .farix: err=%v", err)
	}
	if _, _, err := wirefile.Decrypt(farix, r1, senderPub, expires); !errors.Is(err, wirefile.ErrExpired) || !errors.Is(err, farifile.ErrExpired) {
		t.Fatalf("wirefile .farix expiry got %v, want ErrExpired", err)
	}

	// Safe file IO forwarding.
	p := filepath.Join(t.TempDir(), "test.fari")
	if err := wirefile.WriteFileSafe(p, []byte("fari 1\n"), 0o644, false); err != nil {
		t.Fatal(err)
	}
	if got, err := farifile.ReadFileSafe(p, wirefile.MaxFileBytes); err != nil || string(got) != "fari 1\n" {
		t.Fatalf("safe IO forwarding mismatch: %q %v", got, err)
	}
}

func normalizedFuncText(t *testing.T, path string) []byte {
	t.Helper()
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, d := range af.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "Text" {
			var buf bytes.Buffer
			if err := printer.Fprint(&buf, fset, fn.Type); err != nil {
				t.Fatal(err)
			}
			buf.WriteByte(' ')
			if err := printer.Fprint(&buf, fset, fn.Body); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes()
		}
	}
	t.Fatalf("func Text missing in %s", path)
	return nil
}

func TestCanonicalTextMirrorParity(t *testing.T) {
	vectors := [][]byte{
		nil,
		{},
		[]byte("\xef\xbb\xbf"),
		[]byte("\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"),
		[]byte("fari 1\ra <say> \"hello\""),
		[]byte("\r\n\r\n"),
		[]byte("fari 5\nexport application a\n"),
		[]byte("caf\xc3\xa9\rline2\r\n\xef\xbb\xbfmid"),
	}
	for i, in := range vectors {
		want := faricanonical.Text(in)
		got := wirecanonical.Text(in)
		if !bytes.Equal(got, want) {
			t.Fatalf("vector %d: wire/internal/canonical.Text(%q) = %q, want %q", i, in, got, want)
		}
		if again := wirecanonical.Text(got); !bytes.Equal(again, want) {
			t.Fatalf("vector %d: wire/internal/canonical.Text not idempotent: %q vs %q", i, again, want)
		}
	}

	wireTextPath := filepath.Join("..", "internal", "canonical", "text.go")
	authTextPath := filepath.Join("..", "..", "file", "canonical", "text.go")
	if _, err := os.Stat(authTextPath); err == nil {
		wireAST := normalizedFuncText(t, wireTextPath)
		authAST := normalizedFuncText(t, authTextPath)
		if !bytes.Equal(wireAST, authAST) {
			t.Fatalf("wire/internal/canonical/text.go AST drifted from authoritative %s", authTextPath)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
