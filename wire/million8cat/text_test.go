package million8cat_test

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/million8cat"
)

func TestPaddedWindowWords(t *testing.T) {
	cases := []struct {
		tokens int
		want   int
	}{
		{0, 1},
		{1, 1},
		{7, 1},
		{8, 2},
		{15, 2},
		{16, 3},
		{1143, 143},
		{1144, 144},
		{1151, 144},
	}
	for _, tc := range cases {
		got, err := million8cat.PaddedWindowWords(tc.tokens)
		if err != nil || got != tc.want {
			t.Fatalf("PaddedWindowWords(%d) = %d, %v; want %d", tc.tokens, got, err, tc.want)
		}
	}
	for _, bad := range []int{-100, -1, 1152, 1153, 1_000_000} {
		if got, err := million8cat.PaddedWindowWords(bad); err == nil {
			t.Errorf("PaddedWindowWords(%d) = %d, want error", bad, got)
		}
	}
}

func TestByteWindowFramingAndTrailingZeros(t *testing.T) {
	lengths := []int{0, 1, 2, 7, 8, 9, 15, 16, 1150, 1151}
	for _, n := range lengths {
		// Pattern ending with multiple 0x00 bytes to verify trailing zero preservation.
		payload := make([]byte, n)
		for i := range payload {
			payload[i] = byte((i*37 + 13) & 0xff)
		}
		if n > 0 {
			payload[n-1] = 0x00
		}
		if n > 2 {
			payload[n-2] = 0x00
		}

		words, err := million8cat.EncodeByteWindow(payload)
		if err != nil {
			t.Fatalf("EncodeByteWindow(len=%d): %v", n, err)
		}
		wantWords, _ := million8cat.PaddedWindowWords(n)
		if len(words) != wantWords {
			t.Fatalf("len=%d produced %d words, want %d", n, len(words), wantWords)
		}
		if words[0][0] != million8cat.ID(n) {
			t.Fatalf("len=%d prefix lane0 = %d", n, words[0][0])
		}
		decoded, err := million8cat.DecodeByteWindow(words)
		if err != nil {
			t.Fatalf("DecodeByteWindow(len=%d): %v", n, err)
		}
		if !bytes.Equal(decoded, payload) {
			t.Fatalf("len=%d round-trip mismatch", n)
		}
	}

	// Explicitly test pure-zero slices of critical boundary sizes.
	for _, n := range []int{0, 1, 7, 8, 1151} {
		zeros := make([]byte, n)
		words, err := million8cat.EncodeByteWindow(zeros)
		if err != nil {
			t.Fatalf("EncodeByteWindow(zeros %d): %v", n, err)
		}
		decoded, err := million8cat.DecodeByteWindow(words)
		if err != nil || len(decoded) != n || !bytes.Equal(decoded, zeros) {
			t.Fatalf("DecodeByteWindow(zeros %d) = len %d, %v", n, len(decoded), err)
		}
	}

	// Reject 1152 bytes.
	if _, err := million8cat.EncodeByteWindow(make([]byte, 1152)); err == nil {
		t.Fatal("EncodeByteWindow accepted 1152 bytes")
	}
}

func TestDecodeByteWindowRejectsInvalidWindows(t *testing.T) {
	// Empty and > 144 words.
	if _, err := million8cat.DecodeByteWindow(nil); err == nil {
		t.Error("accepted nil words")
	}
	if _, err := million8cat.DecodeByteWindow(make([]million8cat.Word, 145)); err == nil {
		t.Error("accepted 145 words")
	}

	// Length prefix > 1151.
	for _, badCount := range []million8cat.ID{1152, 999999, 1000000} {
		w := make([]million8cat.Word, 144)
		w[0][0] = badCount
		if _, err := million8cat.DecodeByteWindow(w); err == nil {
			t.Errorf("accepted length prefix %d", badCount)
		}
	}

	// Over-padded and under-padded word counts.
	if _, err := million8cat.DecodeByteWindow([]million8cat.Word{{0}, {0}}); err == nil {
		t.Error("accepted over-padded 0-byte window")
	}
	if _, err := million8cat.DecodeByteWindow([]million8cat.Word{{7, 1, 2, 3, 4, 5, 6, 7}, {0}}); err == nil {
		t.Error("accepted over-padded 7-byte window")
	}
	if _, err := million8cat.DecodeByteWindow([]million8cat.Word{{8, 1, 2, 3, 4, 5, 6, 7}}); err == nil {
		t.Error("accepted under-padded 8-byte window")
	}

	// Non-zero trailing padding lane in every possible pad position.
	for _, count := range []int{0, 1, 6, 8} {
		words, err := million8cat.EncodeByteWindow(bytes.Repeat([]byte{'a'}, count))
		if err != nil {
			t.Fatal(err)
		}
		for padFlat := count + 1; padFlat < len(words)*million8cat.Lanes; padFlat++ {
			bad := append([]million8cat.Word(nil), words...)
			bad[padFlat/8][padFlat%8] = 1
			if _, err := million8cat.DecodeByteWindow(bad); err == nil {
				t.Errorf("accepted non-zero pad lane %d for count=%d", padFlat, count)
			}
			bad[padFlat/8][padFlat%8] = million8cat.Count
			if _, err := million8cat.DecodeByteWindow(bad); err == nil {
				t.Errorf("accepted reserved ID in pad lane %d for count=%d", padFlat, count)
			}
		}
	}

	// Payload ID > 255.
	for _, badID := range []million8cat.ID{256, 999999, 1000000} {
		if _, err := million8cat.DecodeByteWindow([]million8cat.Word{{1, badID}}); err == nil {
			t.Errorf("accepted payload ID %d > 255", badID)
		}
	}
}

func TestParseRoutingRouteText(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{`{"route":"primary"}`, "primary"},
		{`{"route":"","observation_only":true}`, ""},
		{`  {"priority":2,"model":"v1","route":"escalate/tier2","meta":{"tags":["a","b"],"nested":{"k":1}},"observation_only":true}  `, "escalate/tier2"},
		{`{"route":"日本語<tag>&1"}`, "日本語<tag>&1"},
	}
	for _, tc := range valid {
		got, err := million8cat.ParseRoutingRouteText([]byte(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("ParseRoutingRouteText(%s) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}

	deepNested := `{"route":"ok","x":` + strings.Repeat(`[`, 70) + strings.Repeat(`]`, 70) + `}`
	invalid := []struct {
		name string
		raw  []byte
	}{
		{"invalid_utf8", []byte("{\"route\":\"\xff\"}")},
		{"empty", []byte("")},
		{"array", []byte(`["route"]`)},
		{"null", []byte(`null`)},
		{"missing_route", []byte(`{"observation_only":true,"priority":1}`)},
		{"case_mismatch", []byte(`{"Route":"primary"}`)},
		{"route_null", []byte(`{"route":null}`)},
		{"route_int", []byte(`{"route":42}`)},
		{"route_bool", []byte(`{"route":true}`)},
		{"route_array", []byte(`{"route":["a"]}`)},
		{"route_object", []byte(`{"route":{"a":"b"}}`)},
		{"duplicate_route", []byte(`{"route":"a","route":"b"}`)},
		{"duplicate_extra", []byte(`{"route":"a","k":1,"k":2}`)},
		{"duplicate_nested", []byte(`{"route":"a","meta":{"k":1,"k":2}}`)},
		{"obs_only_false", []byte(`{"route":"a","observation_only":false}`)},
		{"obs_only_null", []byte(`{"route":"a","observation_only":null}`)},
		{"obs_only_string", []byte(`{"route":"a","observation_only":"true"}`)},
		{"obs_only_int", []byte(`{"route":"a","observation_only":1}`)},
		{"trailing_object", []byte(`{"route":"a"}{}`)},
		{"trailing_number", []byte(`{"route":"a"} 123`)},
		{"trailing_garbage", []byte(`{"route":"a"} xyz`)},
		{"deep_nesting", []byte(deepNested)},
	}
	for _, tc := range invalid {
		if got, err := million8cat.ParseRoutingRouteText(tc.raw); err == nil {
			t.Errorf("%s: accepted invalid routing JSON, got %q", tc.name, got)
		}
	}
}

func TestCaptionRecordEncodeAndParse(t *testing.T) {
	rec := million8cat.CaptionRecord{
		CueID:      "cue-42",
		StartPTSNS: 1_000_000,
		EndPTSNS:   2_500_000,
		Revision:   3,
		Final:      true,
		Text:       "hello <world> & 日本語",
	}
	encoded, err := million8cat.EncodeCaptionRecord(rec)
	if err != nil {
		t.Fatalf("EncodeCaptionRecord: %v", err)
	}
	wantJSON := `{"cue_id":"cue-42","start_pts_ns":1000000,"end_pts_ns":2500000,"revision":3,"final":true,"text":"hello <world> & 日本語","observation_only":true}`
	if string(encoded) != wantJSON {
		t.Fatalf("EncodeCaptionRecord =\n  %s\nwant\n  %s", encoded, wantJSON)
	}
	if bytes.HasSuffix(encoded, []byte("\n")) {
		t.Fatal("EncodeCaptionRecord emitted trailing newline")
	}
	parsed, err := million8cat.ParseCaptionRecord(encoded)
	if err != nil || parsed != rec {
		t.Fatalf("ParseCaptionRecord round-trip = %+v, %v; want %+v", parsed, err, rec)
	}

	// Also valid without observation_only and at extreme boundaries.
	boundary := million8cat.CaptionRecord{
		CueID:      "c0",
		StartPTSNS: 0,
		EndPTSNS:   math.MaxInt64,
		Revision:   math.MaxUint64,
		Final:      false,
		Text:       "",
	}
	bEnc, err := million8cat.EncodeCaptionRecord(boundary)
	if err != nil {
		t.Fatal(err)
	}
	bGot, err := million8cat.ParseCaptionRecord(bEnc)
	if err != nil || bGot != boundary {
		t.Fatalf("boundary round-trip = %+v, %v", bGot, err)
	}
	noObsRaw := []byte(`{"cue_id":"c1","start_pts_ns":0,"end_pts_ns":0,"revision":0,"final":false,"text":"ok"}`)
	if got, err := million8cat.ParseCaptionRecord(noObsRaw); err != nil || got.CueID != "c1" || got.Text != "ok" {
		t.Fatalf("ParseCaptionRecord without observation_only = %+v, %v", got, err)
	}

	// Reject invalid JSON inputs.
	invalidRaw := []struct {
		name string
		raw  []byte
	}{
		{"invalid_utf8", []byte("{\"cue_id\":\"c1\",\"text\":\"\xff\"}")},
		{"empty", []byte("")},
		{"array", []byte(`[]`)},
		{"empty_cue_id", []byte(`{"cue_id":"","start_pts_ns":0,"end_pts_ns":1,"revision":1,"final":true,"text":"hi"}`)},
		{"whitespace_cue_id", []byte(`{"cue_id":" \t\n ","start_pts_ns":0,"end_pts_ns":1,"revision":1,"final":true,"text":"hi"}`)},
		{"missing_cue_id", []byte(`{"start_pts_ns":0,"end_pts_ns":1,"revision":1,"final":true,"text":"hi"}`)},
		{"unknown_field", []byte(`{"cue_id":"c1","start_pts_ns":0,"end_pts_ns":1,"extra":true}`)},
		{"case_mismatch", []byte(`{"Cue_ID":"c1","start_pts_ns":0,"end_pts_ns":1}`)},
		{"duplicate_key", []byte(`{"cue_id":"c1","cue_id":"c2","start_pts_ns":0,"end_pts_ns":1}`)},
		{"duplicate_obs", []byte(`{"cue_id":"c1","observation_only":true,"observation_only":true}`)},
		{"obs_false", []byte(`{"cue_id":"c1","observation_only":false}`)},
		{"obs_string", []byte(`{"cue_id":"c1","observation_only":"true"}`)},
		{"obs_null", []byte(`{"cue_id":"c1","observation_only":null}`)},
		{"neg_start", []byte(`{"cue_id":"c1","start_pts_ns":-1,"end_pts_ns":10}`)},
		{"end_before_start", []byte(`{"cue_id":"c1","start_pts_ns":10,"end_pts_ns":9}`)},
		{"neg_revision", []byte(`{"cue_id":"c1","revision":-1}`)},
		{"float_start", []byte(`{"cue_id":"c1","start_pts_ns":1.5,"end_pts_ns":2}`)},
		{"sci_end", []byte(`{"cue_id":"c1","start_pts_ns":0,"end_pts_ns":1e3}`)},
		{"string_rev", []byte(`{"cue_id":"c1","revision":"1"}`)},
		{"int_final", []byte(`{"cue_id":"c1","final":1}`)},
		{"null_text", []byte(`{"cue_id":"c1","text":null}`)},
		{"trailing_token", []byte(`{"cue_id":"c1","start_pts_ns":0,"end_pts_ns":1} {}`)},
	}
	for _, tc := range invalidRaw {
		if got, err := million8cat.ParseCaptionRecord(tc.raw); err == nil {
			t.Errorf("%s: accepted invalid caption JSON: %+v", tc.name, got)
		}
	}

	// Reject invalid records in EncodeCaptionRecord.
	invalidRecs := []million8cat.CaptionRecord{
		{CueID: "", StartPTSNS: 0, EndPTSNS: 1},
		{CueID: "   ", StartPTSNS: 0, EndPTSNS: 1},
		{CueID: "\xff", StartPTSNS: 0, EndPTSNS: 1},
		{CueID: "c1", StartPTSNS: 0, EndPTSNS: 1, Text: "\xff"},
		{CueID: "c1", StartPTSNS: -1, EndPTSNS: 1},
		{CueID: "c1", StartPTSNS: 5, EndPTSNS: 4},
	}
	for i, bad := range invalidRecs {
		if _, err := million8cat.EncodeCaptionRecord(bad); err == nil {
			t.Errorf("EncodeCaptionRecord accepted invalid record #%d: %+v", i, bad)
		}
	}
}
