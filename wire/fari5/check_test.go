package fari5

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func fixture(t *testing.T, name string, to any) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, to); err != nil {
		t.Fatal(err)
	}
}

func TestReject(t *testing.T) {
	var cases []struct {
		Replace, With, Code string
		Line                int
	}
	fixture(t, "reject", &cases)
	for _, tc := range cases {
		src := bytes.Replace(example(t, "caption"), []byte(tc.Replace), []byte(tc.With), 1)
		_, err := Compile(src, "bad.fari")
		var d *spec.Diag
		if !errors.As(err, &d) || string(d.Code) != tc.Code || d.Span.Start.Line != tc.Line || d.Span.End.Offset <= d.Span.Start.Offset {
			t.Errorf("%q => %q: got %v, want %s on line %d", tc.Replace, tc.With, err, tc.Code, tc.Line)
		}
	}
}

func TestCompile(t *testing.T) {
	for _, name := range []string{"caption", "timing"} {
		p, err := Compile(example(t, name), name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.Erlang("example"); err != nil {
			t.Fatal(err)
		}
		r := p.Explain()
		if r.Dimensions["audience"] != "reader" || r.CostContributors["deadline_ms"] != "2000" || r.InferredEffects["host"] == "" {
			t.Fatal(r)
		}
	}
}

func TestDecisionIsolation(t *testing.T) {
	for _, bad := range []string{"cue >= 128", "level >= secret", "e.epoch == 7"} {
		src := bytes.Replace(example(t, "caption"), []byte("level >= 128"), []byte(bad), 1)
		_, err := Compile(src, "bad.fari")
		list, ok := err.(spec.DiagList)
		if !ok || len(list) == 0 || list[0].Span.Start.Line != 17 || list[0].Span.Start.Offset < bytes.Index(src, []byte("let loud")) {
			t.Errorf("bad error %v", err)
		}
	}
	src := append(example(t, "caption"), []byte("\nrecord Extra\n    x : UInt\nend\n")...)
	if _, err := Compile(src, "bad.fari"); err == nil {
		t.Fatal("extra declaration accepted")
	}
}

func TestDigests(t *testing.T) {
	src := example(t, "caption")
	check := func(b []byte) spec.ExplainReport {
		t.Helper()
		p, err := Compile(b, "x")
		if err != nil {
			t.Fatal(err)
		}
		return p.Explain()
	}
	a := check(src)
	crlf := check(bytes.ReplaceAll(src, []byte("\n"), []byte("\r\n")))
	if a.SourceDigest == crlf.SourceDigest || a.Dimensions["canonical_sha256"] != crlf.Dimensions["canonical_sha256"] || a.InterfaceDigest != crlf.InterfaceDigest {
		t.Fatal("canonical identity")
	}
	for _, s := range []struct {
		from, to string
		stable   bool
	}{
		{"One signed", "A signed", true}, {"128", "129", true}, {"error 0", "error 1", false}, {"bytes 1024", "bytes 2048", false}, {"preview answer", "record reader\n    preview answer", false},
	} {
		b := check(bytes.Replace(src, []byte(s.from), []byte(s.to), 1))
		if a.SourceDigest == b.SourceDigest || (a.InterfaceDigest == b.InterfaceDigest) != s.stable {
			t.Fatal(s)
		}
	}
}
