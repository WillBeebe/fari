package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func TestCompile(t *testing.T) {
	source := []byte(`# No Go from comments: panic("no")
fari 1
input <09><01>
type = a <say> $input
reply = b <echo><11><02> @type
if reply != type
    q = b <which> @type
    fixed = a <clarify> $type @q
    if fixed == type
        a2 = b <echo> $fixed @fixed
    end
else
    q = a <refer> @reply
end
expect input == type`)
	out, err := Compile(source)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("panic")) {
		t.Fatal("comment escaped")
	}
	for _, want := range []string{fmt.Sprintf("%x", sha256.Sum256(source)), "if !stage.Equal(v_reply.Tokens, v_type.Tokens)", "v_type.Tokens, v_q.ID", "s.Input", "v_fixed.Tokens, v_fixed.ID"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	again, err := Compile(source)
	if err != nil || !bytes.Equal(out, again) {
		t.Fatalf("unstable build %v", err)
	}
}

func TestInvalidSource(t *testing.T) {
	const start = "fari 1\nx = a <say><00>\n"
	for _, tc := range []struct{ src, want string }{
		{"", "fari 1"},
		{"fari 1\n", "at least one"},
		{"fari 1\ninput", "default"},
		{"fari 1\ninput <16>", "symbol"},
		{"fari 1\ninput <02>\nx = b <echo> @input", "unknown receipt"},
		{start + "x = b <say><01>", "duplicate"},
		{start + "t = b <say><03> $x", "choose"},
		{start + "y = b <say><01>;panic()", "symbol"},
		{start + "y = c <say><00>", "line 3"},
		{start + "y = b <say> $no", "unknown payload"},
		{start + "y = b <echo> @no", "unknown receipt"},
		{start + "y = a <which> @x", "peer utterance"},
		{start + "y = b <clarify><03> @x", "pending peer"},
		{start + "p = b <part><01>", "stream"},
		{start + "p = b <part><01>\ny = b <say> $p", "provisional"},
		{start + "p = b <part><01>\nif x == x\nexpect x == x\nend", "finish streams"},
		{start + "if x == x\np = b <part><01>\nend", "finish streams"},
		{start + "if x == x\nexpect x == x", "missing end"},
		{start + "if x == x\nend", "empty branch"},
		{start + "if x == x\ny = b <say><02>\nend\nexpect x == y", "unknown payload"},
		{start + "if x == x\ny = b <say><02>\nelse\ny = b <clarify><02> @x\nend", "pending peer"},
		{start + "q = b <which> @x\nif x == x\ny = a <clarify><03> @q\nend\nz = a <clarify><04> @q", "pending peer"},
		{start + "remember $x $unknown 0.7", "unknown payload"},
		{"fari 1\ninput <01>\nx = a <say> $input\nremember $input $x 1", "nonempty verified"},
		{start + "p = b <part><02>\nremember $x $p 1", "provisional"},
		{start + "q = b <which> @x\nremember $x $q 0.6", "nonempty verified"},
		{start + "remember $x $x 1.01", "line 3"},
		{start + "if recalled $x $x NaN\nexpect x == x\nend", "line 3"},
		{start + "if recalled $x $x 0.7\nexpect x == x", "missing end"},
		{start + "else", "unexpected"},
		{start + "y = a <bogus><01>", "unknown Fari"},
		{start + strings.Repeat("if x == x\nexpect x == x\nend\n", 7), "six if"},
		{start + strings.Repeat("expect x == x\n", 256), "256 instructions"},
		{start + "p = a <part>" + strings.Repeat("<01>", 256) + "\ny = a <end><02> @p\nz = b <echo> $y @y", "invalid frame"},
		{start + string([]byte{255}), "UTF-8"},
		{start + strings.Repeat("#", MaxSource+1), "1 MiB"},
		{strings.Repeat("#", MaxSource+1) + "\n" + start, "1 MiB"},
		{strings.Repeat("#", MaxSource+1), "fari 1"},
		{"fari 5\nx = a <say><00>\n", "F5-SYNTAX"},
		{"fari 6\nx = a <say><00>\n", "fari 3"},
		{"fari 2 extra\nx = a <say><00>\n", "fari 2"},
		{"fari  2\nx = a <say><00>\n", "fari 2"},
		{"fari 2\nx = a <say><00>\n" + strings.Repeat("#", limits.V1.SourceBytes+1), "16 MiB"},
	} {
		if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("wanted %q, got %v in %.90q", tc.want, err, tc.src)
		}
	}
}

func TestInputBoundAcrossStream(t *testing.T) {
	_, err := Compile([]byte("fari 1\ninput <01>\np = a <part> $input\ns = a <end><03> @p\ne = b <echo> $s @s"))
	if err == nil || !strings.Contains(err.Error(), "line 5") {
		t.Fatalf("copy of potentially 257 symbols: %v", err)
	}
}

func TestSharedLifetime(t *testing.T) {
	src := []byte(`fari 1
input <00>
call = a <say><01>
if call == input
    ear = b <echo> $call @call
    expect ear == call
else
    q = b <which> @call
    reply = a <clarify> $call @q
end
next = a <say><07>`)
	files, err := Generate(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code []byte
		drop string
	}{{files.Go, "stage.Release(&v_call)"}, {files.Rust, "drop(v_call);"}} {
		text := string(tc.code)
		if strings.Count(text, tc.drop) != 1 || strings.Index(text, tc.drop) < strings.Index(text, "clarify") || strings.Index(text, tc.drop) > strings.Index(text, "next") {
			t.Fatal("bad branch release", text)
		}
	}
}

func TestHTTPRequiresReceipt(t *testing.T) {
	for _, s := range []string{"input <04><08>\nserve / $input", "x = a <part><01>\nserve / $x", "x = a <say><01>\nserve /../ $x", "x = a <say><01>\nserve / $unknown"} {
		if _, err := Generate([]byte("fari 1\n" + s)); err == nil {
			t.Fatal("permitted", s)
		}
	}
}

func TestQuotedPayload(t *testing.T) {
	out, err := Generate([]byte(`fari 1
g = a <say> "H#<say>" # a literal, never code
heard = b <echo> $g @g
serve / $heard`))
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range [][]byte{out.Rust, out.Go} {
		if !bytes.Contains(code, []byte("4, 8, 2, 3, 3, 12")) || bytes.Contains(code, []byte("H#<say>")) {
			t.Fatal("unexpected interpretation")
		}
	}
	for _, bad := range []string{"☃", strings.Repeat("a", 129), "bad\x00", "a\tb"} {
		if _, err := Generate([]byte("fari 1\nx = a <say> \"" + bad + "\"")); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestFari2HeaderAndLimits(t *testing.T) {
	// Header with leading blank lines, comments, and trailing comment selects V1.
	headerOK := []byte("\n# leading comment\nfari 2 # inline comment\nx = a <say> \"ok\"\n")
	files, err := Generate(headerOK)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range [][]byte{files.Go, files.Rust} {
		if !bytes.Contains(code, []byte("Fari source 2")) {
			t.Fatalf("missing Fari source 2 banner in:\n%s", code)
		}
	}

	// Leading comments past 1 MiB still work under fari 2.
	pad := strings.Repeat("#", limits.V0.SourceBytes+128) + "\n"
	if _, err := Compile([]byte(pad + "fari 2\nx = a <say><00>\n")); err != nil {
		t.Fatalf("fari 2 rejected >1 MiB leading comments: %v", err)
	}

	// SourceBytes boundary: 16 MiB exact passes, 16 MiB + 1 fails.
	prefix := "fari 2\nx = a <say><00>\n"
	exact16 := make([]byte, limits.V1.SourceBytes)
	copy(exact16, prefix)
	for i := len(prefix); i < len(exact16); i++ {
		exact16[i] = '#'
	}
	if _, err := Compile(exact16); err != nil {
		t.Fatalf("exact 16 MiB fari 2 failed: %v", err)
	}
	over16 := append(exact16, '#')
	if _, err := Compile(over16); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("expected 16 MiB error, got %v", err)
	}

	// Instructions boundary: 4096 passes, 4097 fails (header counts as 1).
	const base = "fari 2\nx = a <say><00>\n"
	if _, err := Compile([]byte(base + strings.Repeat("expect x == x\n", limits.V1.Instructions-2))); err != nil {
		t.Fatalf("exact 4096 instructions failed: %v", err)
	}
	if _, err := Compile([]byte(base + strings.Repeat("expect x == x\n", limits.V1.Instructions-1))); err == nil || !strings.Contains(err.Error(), "4096 instructions") {
		t.Fatalf("expected 4096 instructions error, got %v", err)
	}

	// ExpandedWork boundary: 4096 passes, 4097 fails.
	if _, err := Compile([]byte(base + fmt.Sprintf("repeat %d\nexpect x == x\nend\n", limits.V1.ExpandedWork-1))); err != nil {
		t.Fatalf("exact 4096 expanded work failed: %v", err)
	}
	if _, err := Compile([]byte(base + fmt.Sprintf("repeat %d\nexpect x == x\nend\n", limits.V1.ExpandedWork))); err == nil || !strings.Contains(err.Error(), "expanded work exceeds 4096") {
		t.Fatalf("expected 4096 expanded work error, got %v", err)
	}

	// StreamIfs boundary: 96 passes, 97 fails.
	if _, err := Compile([]byte(base + strings.Repeat("if x == x\nexpect x == x\nend\n", limits.V1.StreamIfs))); err != nil {
		t.Fatalf("exact 96 if statements failed: %v", err)
	}
	if _, err := Compile([]byte(base + strings.Repeat("if x == x\nexpect x == x\nend\n", limits.V1.StreamIfs+1))); err == nil || !strings.Contains(err.Error(), "96 if") {
		t.Fatalf("expected 96 if error, got %v", err)
	}

	// LiteralBytes boundary: 2048 passes, 2049 fails.
	if _, err := Compile([]byte("fari 2\nx = a <say> \"" + strings.Repeat("a", limits.V1.LiteralBytes) + "\"")); err != nil {
		t.Fatalf("exact 2048 literal bytes failed: %v", err)
	}
	if _, err := Compile([]byte("fari 2\nx = a <say> \"" + strings.Repeat("a", limits.V1.LiteralBytes+1) + "\"")); err == nil || !strings.Contains(err.Error(), "2048 ASCII bytes") {
		t.Fatalf("expected 2048 ASCII bytes error, got %v", err)
	}

	// InputSymbols boundary: 4096 passes, 4097 fails.
	glyph4096 := strings.Repeat("<01>", limits.V1.InputSymbols)
	if _, err := Compile([]byte("fari 2\ninput " + glyph4096 + "\nx = a <say> $input")); err != nil {
		t.Fatalf("exact 4096 input symbols failed: %v", err)
	}
	if _, err := Compile([]byte("fari 2\ninput " + glyph4096 + "<01>\nx = a <say> $input")); err == nil || !strings.Contains(err.Error(), "4096 symbols") {
		t.Fatalf("expected 4096 input symbols error, got %v", err)
	}

	// FrameSymbols boundary: 4096 passes, 4097 fails (literal and copied assembled stream).
	if _, err := Compile([]byte("fari 2\nx = a <say>" + glyph4096)); err != nil {
		t.Fatalf("exact 4096 frame symbols failed: %v", err)
	}
	if _, err := Compile([]byte("fari 2\nx = a <say>" + glyph4096 + "<01>")); err == nil || !strings.Contains(err.Error(), "4096 symbols") {
		t.Fatalf("expected 4096 frame symbols error, got %v", err)
	}
	if _, err := Compile([]byte("fari 2\ninput <01>\np = a <part> $input\ns = a <end><03> @p\ne = b <echo> $s @s")); err == nil || !strings.Contains(err.Error(), "invalid frame") {
		t.Fatalf("expected invalid frame on 4097-symbol copy, got %v", err)
	}

	// StreamSymbols boundary: 65536 (15*4096 parts + 4096 end) passes, 65537 fails.
	var streamBuf strings.Builder
	streamBuf.WriteString("fari 2\n")
	streamBuf.WriteString("p0 = a <part>" + glyph4096 + "\n")
	for i := 1; i < 15; i++ {
		fmt.Fprintf(&streamBuf, "p%d = a <part>%s @p%d\n", i, glyph4096, i-1)
	}
	okStream := streamBuf.String() + "s = a <end>" + glyph4096 + " @p14\n"
	if _, err := Compile([]byte(okStream)); err != nil {
		t.Fatalf("exact 65536 stream symbols failed: %v", err)
	}
	overStream := streamBuf.String() + "p15 = a <part>" + glyph4096 + " @p14\ns = a <end><01> @p15\n"
	if _, err := Compile([]byte(overStream)); err == nil || !strings.Contains(err.Error(), "exceeds 65536 tokens") {
		t.Fatalf("expected 65536 stream symbols error, got %v", err)
	}

	// Fari 1 keeps V0 boundaries intact.
	glyph256 := strings.Repeat("<01>", limits.V0.FrameSymbols)
	for _, tc := range []struct{ src, want string }{
		{"fari 1\ninput " + glyph256 + "<01>\nx = a <say> $input", "256 symbols"},
		{"fari 1\nx = a <say>" + glyph256 + "<01>", "256 symbols"},
		{"fari 1\np0 = a <part>" + glyph256 + "\n" + func() string {
			var b strings.Builder
			for i := 1; i < 16; i++ {
				fmt.Fprintf(&b, "p%d = a <part>%s @p%d\n", i, glyph256, i-1)
			}
			b.WriteString("s = a <end><01> @p15\n")
			return b.String()
		}(), "exceeds 4096 tokens"},
	} {
		if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("fari 1 bound: wanted %q, got %v", tc.want, err)
		}
	}
}
