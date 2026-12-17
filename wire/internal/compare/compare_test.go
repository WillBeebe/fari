package compare

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/link"
)

func sampleTrace(seed string) []byte {
	var out bytes.Buffer
	for i := range 3 {
		id := strings.Repeat(seed[i:i+1], 64)
		f := traceFrame{Line: i + 2, Name: "call", Receipt: link.Receipt{ID: id, Root: id, Seq: i + 1, From: "a", Kind: "say", Tokens: []uint16{4, 8}}}
		if i == 2 {
			f.Name, f.Kind, f.From, f.ReplyTo = "back", "echo", "b", strings.Repeat(seed[:1], 64)
		}
		json.NewEncoder(&out).Encode(f)
	}
	return out.Bytes()
}

func TestCompareTraces(t *testing.T) {
	a, err := decodeTrace(sampleTrace("123"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeTrace(sampleTrace("def"))
	if err != nil {
		t.Fatal(err)
	}
	if err := matchTraces(a, b); err != nil {
		t.Fatal(err)
	}
	b[0].StreamVersion = 1
	if matchTraces(a, b) == nil {
		t.Fatal("accepted different stream versions")
	}
	b[0].StreamVersion = 0
	b[2].parent = 2
	if matchTraces(a, b) == nil {
		t.Fatal("different prior receipt")
	}
	if matchTraces(a, b[:2]) == nil {
		t.Fatal("dropped frame")
	}
	for _, data := range [][]byte{
		bytes.Replace(sampleTrace("def"), []byte("{"), []byte(`{"StreamVersion":1,`), 1),
		sampleTrace("ddf"), sampleTrace("def")[:65],
		bytes.Replace(sampleTrace("def"), []byte(strings.Repeat("d", 64)), []byte(strings.Repeat("a", 64)), 1),
		bytes.Replace(sampleTrace("def"), []byte("\"Seq\":1"), []byte("\"Seq\":2"), 1),
	} {
		if _, err := decodeTrace(data); err == nil {
			t.Fatal("accepted broken trace")
		}
	}
}

type failedOutput struct{}

func (failedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCompareBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	stub := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -eu\n[ \"$1\" = -json ]\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	fixture := func(name, seed, wav string) string {
		return stub(name, "if [ \"$#\" = 6 ]; then\n"+
			" [ \"$2\" = -input ] && [ \"$3\" = '<04>' ] && [ \"$4\" = -plan ] && [ \"$5\" = -wav ] || exit 2\n"+
			" printf '"+wav+"' > \"$6\"\nfi\nprintf '%s' '"+string(sampleTrace(seed))+"'")
	}
	a, b := fixture("a", "123", "same"), fixture("b", "abc", "same")
	var out bytes.Buffer
	compare := func(x, y string, args ...string) error {
		out.Reset()
		return Streams(x, y, args, &out, io.Discard, nil)
	}
	if err := compare(a, b); err != nil || !strings.Contains(out.String(), "3 verified frames  root "+strings.Repeat("3", 64)) {
		t.Fatal(out.String(), err)
	}
	if err := compare(a, b, "-text"); err != nil || strings.TrimSpace(out.String()) == "" || strings.Contains(out.String(), "frames") {
		t.Fatal(out.String(), err)
	}
	if compare(a, b, "-text", "-json") == nil {
		t.Fatal("accepted conflicting formats")
	}
	failed := stub("failure", "echo 'expect failed' >&2\nexit 1")
	if err := compare(failed, failed); err == nil || !strings.Contains(err.Error(), "expect failed") || out.Len() > 0 {
		t.Fatal(err)
	}
	wav := filepath.Join(dir, "score.wav")
	args := []string{"-input=<04>", "-json", "-wav", wav}
	if err := compare(a, fixture("c", "abc", "different"), args...); err == nil || out.Len() > 0 {
		t.Fatal("published mismatched WAV")
	}
	if err := Streams(a, b, args, failedOutput{}, io.Discard, nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected failure after comparison: %v", err)
	}
	if _, err := os.Stat(wav); !os.IsNotExist(err) {
		t.Fatal("failed dual output left a recording", err)
	}
	if err := compare(a, b, args...); err != nil || !bytes.Equal(out.Bytes(), sampleTrace("123")) {
		t.Fatal(out.String(), err)
	}
	if err := compare(a, b, args...); !os.IsExist(err) || out.Len() > 0 {
		t.Fatal("overwrote output", err)
	}
	if data, err := os.ReadFile(wav); err != nil || string(data) != "same" {
		t.Fatal(err)
	}
}
