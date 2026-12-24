package codegen

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestVLQRoundTrip(t *testing.T) {
	vals := []int{0, 1, -1, 15, -15, 16, -16, 31, -31, 32, -32, 1024, -1024, 1 << 20, -(1 << 20), 1<<30 - 1}
	for _, v := range vals {
		var b strings.Builder
		encodeVLQ(&b, v)
		got, next, err := decodeVLQ(b.String(), 0)
		if err != nil {
			t.Fatalf("decodeVLQ(%d -> %q): %v", v, b.String(), err)
		}
		if got != v || next != b.Len() {
			t.Fatalf("VLQ round-trip(%d): got=%d next=%d len=%d enc=%q", v, got, next, b.Len(), b.String())
		}
	}
	if _, _, err := decodeVLQ("!", 0); err == nil {
		t.Fatal("expected error for invalid base64 VLQ char")
	}
	if _, _, err := decodeVLQ("g", 0); err == nil {
		t.Fatal("expected error for truncated continuation VLQ")
	}
}

func TestSourceMapBuilderSpanRoundTrip(t *testing.T) {
	smb := NewSourceMapBuilder("alpha.fari")
	smb.SetFile("alpha.mjs")
	smb.SetSourceRoot("src/")
	smb.AddSourceContent("alpha.fari", "line1\nline2\n")

	// Unnamed and named colliding entry on same coordinates: named entry must win.
	smb.AddSpan(2, 4, spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 5, Col: 3}}, "")
	smb.AddSpan(2, 4, spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 5, Col: 3}}, "checkFrame")
	// Second segment on same generated line (tests genCol running delta reset per ';').
	smb.AddSpan(2, 18, spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 7, Col: 10}}, "outcome")
	// Secondary source file at a later generated line with backwards srcLine delta.
	smb.AddSpan(5, 0, spec.Span{File: "beta.fari", Start: spec.Pos{Line: 2, Col: 1}}, "helper")
	// Zero-line span must be ignored.
	smb.AddSpan(6, 0, spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 0, Col: 1}}, "ignored")

	raw1 := smb.BuildJSON(3)
	raw2 := smb.BuildJSON(3)
	if !bytes.Equal(raw1, raw2) {
		t.Fatal("SourceMapBuilder output is not deterministic")
	}

	var decoded SourceMapV3
	if err := json.Unmarshal(raw1, &decoded); err != nil {
		t.Fatalf("unmarshal source map: %v", err)
	}
	if decoded.Version != 3 || decoded.File != "alpha.mjs" || decoded.SourceRoot != "src/" {
		t.Fatalf("unexpected header: %+v", decoded)
	}
	if len(decoded.Sources) != 2 || decoded.Sources[0] != "alpha.fari" || decoded.Sources[1] != "beta.fari" {
		t.Fatalf("unexpected sources: %+v", decoded.Sources)
	}
	if len(decoded.SourcesContent) != 2 || decoded.SourcesContent[0] != "line1\nline2\n" {
		t.Fatalf("unexpected sourcesContent: %+v", decoded.SourcesContent)
	}

	segs, err := decoded.DecodeMappings()
	if err != nil {
		t.Fatalf("DecodeMappings failed: %v", err)
	}
	if len(segs) != 3 {
		t.Fatalf("got %d decoded segments, want 3: %+v", len(segs), segs)
	}

	want := []SourceMapping{
		{GenLine: 5, GenCol: 4, Source: "alpha.fari", Span: spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 5, Col: 3}}, Name: "checkFrame"},
		{GenLine: 5, GenCol: 18, Source: "alpha.fari", Span: spec.Span{File: "alpha.fari", Start: spec.Pos{Line: 7, Col: 10}}, Name: "outcome"},
		{GenLine: 8, GenCol: 0, Source: "beta.fari", Span: spec.Span{File: "beta.fari", Start: spec.Pos{Line: 2, Col: 1}}, Name: "helper"},
	}
	for i, w := range want {
		if segs[i] != w {
			t.Errorf("segment[%d]:\n got: %+v\nwant: %+v", i, segs[i], w)
		}
	}
}
