package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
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
		{strings.Repeat("#", MaxSource+1), "1 MiB"},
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
