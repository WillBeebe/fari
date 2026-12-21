package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/file"
	"github.com/WillBeebe/nexum/v3/nex"
)

func runCLI(t *testing.T, args ...string) (int, agentReport, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	out := stdout.String()
	var rep agentReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		return code, agentReport{}, out
	}
	return code, rep, out
}

func TestCLIHelpAndDemo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"help"}, &stdout, &stderr); code != exitOK || !strings.Contains(stdout.String(), "farifile") {
		t.Fatalf("help failed: code=%d out=%q", code, stdout.String())
	}

	code, rep, raw := runCLI(t, "demo", "--pretty")
	if code != exitOK {
		t.Fatalf("demo failed (code=%d): %s", code, raw)
	}
	if rep.Schema != agentReportSchema || rep.Project != projectName || rep.Status != statusOK {
		t.Fatalf("unexpected demo report envelope: %+v", rep)
	}
}

func TestCLIEndToEndWorkflowAndAliases(t *testing.T) {
	dir := t.TempDir()

	// 1. Keygen for sender, recipient1, recipient2, outsider.
	senderPriv := filepath.Join(dir, "sender.priv.json")
	senderPub := filepath.Join(dir, "sender.pub.json")
	rec1Priv := filepath.Join(dir, "rec1.priv.json")
	rec1Pub := filepath.Join(dir, "rec1.pub.json")
	rec2Priv := filepath.Join(dir, "rec2.priv.json")
	rec2Pub := filepath.Join(dir, "rec2.pub.json")
	outsiderPriv := filepath.Join(dir, "outsider.priv.json")
	outsiderPub := filepath.Join(dir, "outsider.pub.json")

	for _, pair := range [][3]string{
		{senderPriv, senderPub, "sender"},
		{rec1Priv, rec1Pub, "rec1"},
		{rec2Priv, rec2Pub, "rec2"},
		{outsiderPriv, outsiderPub, "outsider"},
	} {
		code, rep, raw := runCLI(t, "keygen", "--out-private", pair[0], "--out-public", pair[1], "--label", pair[2])
		if code != exitOK || rep.Status != statusOK {
			t.Fatalf("keygen(%s) failed: code=%d raw=%s", pair[2], code, raw)
		}
		info, err := os.Stat(pair[0])
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("private key %s mode = %v, want 0600 (err=%v)", pair[0], info.Mode().Perm(), err)
		}
	}

	// Refuse keygen overwrite without --force.
	if code, _, _ := runCLI(t, "keygen", "--out-private", senderPriv, "--out-public", senderPub); code != exitError {
		t.Fatalf("expected overwrite refusal without --force")
	}

	// 2. Encode .fari canonical text + encode/pack .farib binary + decode/unpack.
	rawIn := filepath.Join(dir, "raw.fari")
	if err := os.WriteFile(rawIn, []byte("\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	canonOut := filepath.Join(dir, "canon.fari")
	code, rep, raw := runCLI(t, "encode", "--in", rawIn, "--out", canonOut, "--format", "fari")
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("encode .fari failed: %s", raw)
	}
	gotCanon, err := os.ReadFile(canonOut)
	if err != nil || string(gotCanon) != "fari 1\na <say> \"hello\"\n" {
		t.Fatalf("canonical .fari mismatch: %q err=%v", gotCanon, err)
	}

	faribOut := filepath.Join(dir, "doc.farib")
	code, rep, raw = runCLI(t, "pack", "--in", rawIn, "--out", faribOut, "--created-unix-ns", "1797724800000000000")
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("pack .farib failed: %s", raw)
	}

	unpackedOut := filepath.Join(dir, "unpacked.fari")
	code, rep, raw = runCLI(t, "unpack", "--in", faribOut, "--out", unpackedOut)
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("unpack .farib failed: %s", raw)
	}
	gotUnpacked, err := os.ReadFile(unpackedOut)
	if err != nil || !bytes.Equal(gotUnpacked, gotCanon) {
		t.Fatalf("unpacked payload mismatch: %q", gotUnpacked)
	}

	// 3. Sign embedded & detached .faris, verify valid, expired, and wrong key.
	farisOut := filepath.Join(dir, "doc.faris")
	code, rep, raw = runCLI(t, "sign",
		"--in", canonOut,
		"--key", senderPriv,
		"--out", farisOut,
		"--content-kind", "fari",
		"--created-at", "2026-12-20T00:00:00Z",
		"--expires-at", "2026-12-21T00:00:00Z",
		"--retention-mode", "standard",
		"--delete-after-expiry",
		"--label", "env=ci",
	)
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("sign failed: %s", raw)
	}

	verifiedOut := filepath.Join(dir, "verified.fari")
	code, rep, raw = runCLI(t, "verify",
		"--in", farisOut,
		"--key", senderPub,
		"--out", verifiedOut,
		"--now", "2026-12-20T12:00:00Z",
	)
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("verify failed: %s", raw)
	}
	gotVerified, _ := os.ReadFile(verifiedOut)
	if !bytes.Equal(gotVerified, gotCanon) {
		t.Fatalf("verified extracted payload mismatch: %q", gotVerified)
	}

	// Verify expired fails with error_code=expired.
	code, rep, raw = runCLI(t, "verify", "--in", farisOut, "--key", senderPub, "--now", "2026-12-21T00:00:00Z")
	if code != exitError || !strings.Contains(raw, `"error_code":"expired"`) {
		t.Fatalf("expected expired error, got code=%d raw=%s", code, raw)
	}

	// Verify wrong pinned key fails with error_code=signature_invalid.
	code, rep, raw = runCLI(t, "verify", "--in", farisOut, "--key", rec1Pub, "--now", "2026-12-20T12:00:00Z")
	if code != exitError || !strings.Contains(raw, `"error_code":"signature_invalid"`) {
		t.Fatalf("expected signature_invalid error, got code=%d raw=%s", code, raw)
	}

	// Detached sign & verify.
	detSig := filepath.Join(dir, "doc.detached.faris")
	code, _, raw = runCLI(t, "sign", "--in", canonOut, "--key", senderPriv, "--out", detSig, "--content-kind", "fari", "--detached", "--created-at", "2026-12-20T00:00:00Z")
	if code != exitOK {
		t.Fatalf("detached sign failed: %s", raw)
	}
	code, _, raw = runCLI(t, "verify", "--in", detSig, "--payload", canonOut, "--key", senderPub, "--now", "2026-12-20T12:00:00Z")
	if code != exitOK {
		t.Fatalf("detached verify failed: %s", raw)
	}

	// 4. Seal/encrypt & open/decrypt multi-recipient .farix.
	farixOut := filepath.Join(dir, "doc.farix")
	code, rep, raw = runCLI(t, "seal",
		"--in", canonOut,
		"--key", senderPriv,
		"--recipient", rec1Pub,
		"--recipient", rec2Pub,
		"--out", farixOut,
		"--content-kind", "fari",
		"--created-at", "2026-12-20T00:00:00Z",
		"--expires-in", "24h",
		"--retention-mode", "standard",
	)
	if code != exitOK || rep.Status != statusOK {
		t.Fatalf("seal failed: %s", raw)
	}

	// Open with rec1 ("open") and rec2 ("decrypt" alias).
	opened1 := filepath.Join(dir, "opened1.fari")
	code, _, raw = runCLI(t, "open", "--in", farixOut, "--key", rec1Priv, "--sender-key", senderPub, "--out", opened1, "--now", "2026-12-20T12:00:00Z")
	if code != exitOK {
		t.Fatalf("open(rec1) failed: %s", raw)
	}
	opened2 := filepath.Join(dir, "opened2.fari")
	code, _, raw = runCLI(t, "decrypt", "--in", farixOut, "--key", rec2Priv, "--sender-key", senderPub, "--out", opened2, "--now", "2026-12-20T12:00:00Z")
	if code != exitOK {
		t.Fatalf("decrypt(rec2) failed: %s", raw)
	}
	b1, _ := os.ReadFile(opened1)
	b2, _ := os.ReadFile(opened2)
	if !bytes.Equal(b1, gotCanon) || !bytes.Equal(b2, gotCanon) {
		t.Fatalf("decrypted payloads mismatch: b1=%q b2=%q", b1, b2)
	}

	// Outsider fails recipient_not_found.
	code, _, raw = runCLI(t, "open", "--in", farixOut, "--key", outsiderPriv, "--sender-key", senderPub, "--now", "2026-12-20T12:00:00Z")
	if code != exitError || !strings.Contains(raw, `"error_code":"recipient_not_found"`) {
		t.Fatalf("expected recipient_not_found, got code=%d raw=%s", code, raw)
	}

	// Wrong pinned sender fails signature_invalid.
	code, _, raw = runCLI(t, "open", "--in", farixOut, "--key", rec1Priv, "--sender-key", rec2Pub, "--now", "2026-12-20T12:00:00Z")
	if code != exitError || !strings.Contains(raw, `"error_code":"signature_invalid"`) {
		t.Fatalf("expected signature_invalid, got code=%d raw=%s", code, raw)
	}

	// Duplicate recipient rejected at seal/encrypt.
	dupOut := filepath.Join(dir, "dup.farix")
	code, _, raw = runCLI(t, "encrypt", "--in", canonOut, "--key", senderPriv, "--recipient", rec1Pub, "--recipient", rec1Pub, "--out", dupOut)
	if code != exitError || !strings.Contains(raw, `"error_code":"invalid_format"`) {
		t.Fatalf("expected duplicate recipient invalid_format, got code=%d raw=%s", code, raw)
	}

	// 5. Inspect all four formats.
	for _, tc := range []struct {
		path string
		fmt  string
	}{
		{canonOut, "fari"},
		{faribOut, "farib"},
		{farisOut, "faris"},
		{farixOut, "farix"},
	} {
		code, rep, raw = runCLI(t, "inspect", "--in", tc.path)
		if code != exitOK || rep.Status != statusOK || !strings.Contains(raw, `"format":"`+tc.fmt+`"`) {
			t.Fatalf("inspect(%s) failed: code=%d raw=%s", tc.fmt, code, raw)
		}
	}

	// Inspect positional argument form.
	if code, _, raw := runCLI(t, "inspect", farixOut); code != exitOK {
		t.Fatalf("inspect positional failed: %s", raw)
	}
}

func TestCLISecurityNegativesAndRawNexumKeys(t *testing.T) {
	dir := t.TempDir()

	// Raw nex.Identity / nex.Public JSON compatibility.
	id, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := id.Public()
	if err != nil {
		t.Fatal(err)
	}
	rawPrivPath := filepath.Join(dir, "raw.priv.json")
	rawPubPath := filepath.Join(dir, "raw.pub.json")
	privJSON, _ := json.Marshal(id)
	pubJSON, _ := json.Marshal(pub)
	if err := os.WriteFile(rawPrivPath, privJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawPubPath, pubJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	payloadPath := filepath.Join(dir, "msg.txt")
	if err := os.WriteFile(payloadPath, []byte("hello raw keys"), 0o644); err != nil {
		t.Fatal(err)
	}
	sigPath := filepath.Join(dir, "msg.faris")
	if code, _, raw := runCLI(t, "sign", "--in", payloadPath, "--key", rawPrivPath, "--out", sigPath); code != exitOK {
		t.Fatalf("sign with raw nex.Identity failed: %s", raw)
	}
	if code, _, raw := runCLI(t, "verify", "--in", sigPath, "--key", rawPubPath); code != exitOK {
		t.Fatalf("verify with raw nex.Public failed: %s", raw)
	}

	// Symlink input rejected.
	symIn := filepath.Join(dir, "sym-in.faris")
	if err := os.Symlink(sigPath, symIn); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := runCLI(t, "inspect", "--in", symIn); code != exitError || !strings.Contains(raw, `"error_code":"invalid_format"`) {
		t.Fatalf("symlink inspect should fail invalid_format, got code=%d raw=%s", code, raw)
	}

	// Symlink output rejected.
	symOut := filepath.Join(dir, "sym-out.farib")
	targetOut := filepath.Join(dir, "real-out.farib")
	if err := os.WriteFile(targetOut, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetOut, symOut); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := runCLI(t, "encode", "--in", payloadPath, "--out", symOut, "--force"); code != exitError {
		t.Fatalf("symlink output encode should fail, got code=%d raw=%s", code, raw)
	}
	stillKeep, _ := os.ReadFile(targetOut)
	if string(stillKeep) != "keep" {
		t.Fatalf("symlink target was modified: %q", stillKeep)
	}

	// Duplicate JSON key in public key file rejected.
	dupPubPath := filepath.Join(dir, "dup.pub.json")
	dupPub := strings.Replace(string(pubJSON), `"signing_key"`, `"signing_key":"AAAA","Signing_Key"`, 1)
	if err := os.WriteFile(dupPubPath, []byte(dupPub), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI(t, "verify", "--in", sigPath, "--key", dupPubPath); code != exitError {
		t.Fatalf("duplicate JSON key in pubkey file should fail")
	}

	// Unknown command & missing args.
	if code, _, _ := runCLI(t); code != exitError {
		t.Fatalf("empty args should exit 1")
	}
	if code, _, _ := runCLI(t, "bogus"); code != exitError {
		t.Fatalf("unknown subcommand should exit 1")
	}

	// Sanity check file constants remain consistent.
	if file.MaxFileBytes != 64<<20 {
		t.Fatalf("unexpected MaxFileBytes: %d", file.MaxFileBytes)
	}
}
