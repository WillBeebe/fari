package fari5

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	"github.com/WillBeebe/fari/wire/million8cat"
)

const wantCaptionV1Digest = "c21d7ca1997624e95fa46e0760310390f49ae814f730326bf5b0bf1bdb7b1b26"

func TestMillion8ParseAndFormatIdempotent(t *testing.T) {
	src := example(t, "av_check")
	for _, input := range [][]byte{
		src,
		[]byte("\uFEFF# leading note\r\n" + strings.ReplaceAll(string(src), "\n", "\r\n")),
	} {
		if !IsFari5(input) {
			t.Fatal("IsFari5 rejected av_check")
		}
		f, err := Parse(input, "av_check.fari")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !bytes.Equal(f.Lossless(), input) {
			t.Fatal("Lossless modified av_check source")
		}
		formatted := f.Format()
		if !bytes.Equal(formatted, input) {
			t.Fatalf("Format changed canonical av_check:\ngot:\n%s\nwant:\n%s", formatted, input)
		}
		f2, err := Parse(formatted, "av_check.fari")
		if err != nil {
			t.Fatalf("re-Parse: %v", err)
		}
		if !bytes.Equal(f2.Format(), formatted) {
			t.Fatal("Format was not idempotent")
		}
	}

	// Unformatted input with BOM, tabs, column padding, and inline comments must
	// normalize cleanly and be idempotent on a second Format pass.
	messy := "\uFEFF" + string(src)
	messy = strings.Replace(messy, "    observations million8 catena8_v1", "\tobservations   million8   catena8_v1 # pinned catalog", 1)
	messy = strings.Replace(messy, "    track msg Obs<DialogueBytes1,256>", "  track   msg     Obs<DialogueBytes1,256>", 1)
	messy = strings.Replace(messy, "    join noise to sound parent", "\tjoin  noise  to  sound  parent # causal pair", 1)
	f1, err := Parse([]byte(messy), "messy.fari")
	if err != nil {
		t.Fatalf("Parse messy: %v", err)
	}
	fmt1 := f1.Format()
	if !bytes.HasPrefix(fmt1, []byte("\uFEFF")) {
		t.Fatal("Format dropped leading BOM")
	}
	if !bytes.Contains(fmt1, []byte("    observations million8 catena8_v1 # pinned catalog")) {
		t.Fatalf("Format lost observations inline comment:\n%s", fmt1)
	}
	if !bytes.Contains(fmt1, []byte("    join noise to sound parent # causal pair")) {
		t.Fatalf("Format lost join inline comment:\n%s", fmt1)
	}
	f2, err := Parse(fmt1, "messy.fari")
	if err != nil {
		t.Fatalf("re-Parse messy: %v", err)
	}
	if !bytes.Equal(f2.Format(), fmt1) {
		t.Fatal("Format not idempotent on messy input")
	}
}

func TestMillion8CompileContractExplainAndDigests(t *testing.T) {
	// Verify legacy v1 caption.fari digest is byte-identical.
	capProg, err := Compile(example(t, "caption"), "caption.fari")
	if err != nil {
		t.Fatalf("Compile caption.fari: %v", err)
	}
	if capProg.Contract().IsMillion8() || capProg.Contract().ABI() != "fari.conversation/1" {
		t.Fatalf("caption.fari misclassified: %+v", capProg.Contract())
	}
	if got := capProg.Explain().InterfaceDigest; got != wantCaptionV1Digest {
		t.Fatalf("caption.fari interface digest = %s, want %s", got, wantCaptionV1Digest)
	}

	// Compile av_check.fari and inspect Contract, Digest, and Explain.
	src := example(t, "av_check")
	p, err := Compile(src, "av_check.fari")
	if err != nil {
		t.Fatalf("Compile av_check.fari: %v", err)
	}
	c := p.Contract()
	if !c.IsMillion8() {
		t.Fatal("av_check Contract.IsMillion8() = false")
	}
	if c.ABI() != "fari.conversation/2" {
		t.Fatalf("ABI = %q, want fari.conversation/2", c.ABI())
	}
	if c.MeasureCount() != 8 || c.WorkerCount() != 0 {
		t.Fatalf("MeasureCount=%d WorkerCount=%d", c.MeasureCount(), c.WorkerCount())
	}
	if len(c.Tracks) != 0 || len(c.Joins) != 0 || len(c.Measures) != 0 {
		t.Fatalf("v1 fields populated on Million8 contract: %+v", c)
	}
	if c.Observations.Catalog != million8cat.CatalogID {
		t.Fatalf("Catalog = %q", c.Observations.Catalog)
	}

	wantTracks := []struct {
		id, source, schema, timing string
		domain, minWords, maxWords int
		maxBytes                   uint64
	}{
		{"msg", "userin", million8cat.SchemaDialogueBytes1, "event", 0, 1, 33, 256},
		{"routing", "router", million8cat.SchemaRoutingBytes1, "event", 1, 1, 33, 256},
		{"sub", "subtitle", million8cat.SchemaCaptionsBytes1, "event", 2, 1, 65, 512},
		{"sound", "spectrum", million8cat.SchemaAudioCausal1, "causal", 3, 1, 1, 0},
		{"noise", "monitor", million8cat.SchemaNoiseCausal1, "causal", 4, 1, 1, 0},
		{"frames", "camera", million8cat.SchemaVideoTiles1, "frame", 5, 144, 144, 0},
		{"motion", "movement", million8cat.SchemaMotion1, "frame", 6, 1, 1, 0},
		{"still", "reference", million8cat.SchemaStillTiles1, "still", 7, 144, 144, 0},
	}
	if len(c.Observations.Tracks) != len(wantTracks) {
		t.Fatalf("len(Tracks) = %d, want %d", len(c.Observations.Tracks), len(wantTracks))
	}
	for i, wt := range wantTracks {
		got := c.Observations.Tracks[i]
		s, ok := million8cat.LookupSchema(wt.schema)
		if !ok {
			t.Fatalf("missing schema %s", wt.schema)
		}
		if got.ID != wt.id || got.Source != wt.source || got.Clock != "pts" || got.Schema != wt.schema ||
			got.SchemaDigest != s.SchemaDigest || got.Domain != wt.domain || got.Count != 1 ||
			got.MinWords != wt.minWords || got.MaxWords != wt.maxWords || got.MaxBytes != wt.maxBytes ||
			got.Timing != wt.timing || got.LookaheadFrames != 0 {
			t.Errorf("track[%d] = %+v, want %+v (digest %s)", i, got, wt, s.SchemaDigest)
		}
	}

	wantJoins := []plan.ObsJoin{
		{Left: "noise", Right: "sound", Kind: "parent"},
		{Left: "motion", Right: "frames", Kind: "parent"},
	}
	if len(c.Observations.Joins) != len(wantJoins) {
		t.Fatalf("Joins = %+v, want %+v", c.Observations.Joins, wantJoins)
	}
	for i, wj := range wantJoins {
		if c.Observations.Joins[i] != wj {
			t.Errorf("join[%d] = %+v, want %+v", i, c.Observations.Joins[i], wj)
		}
	}

	wantMeasures := []plan.ObsMeasure{
		{Name: "prompt", Op: "text", Track: "msg", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 256},
		{Name: "target", Op: "route_text", Track: "routing", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 256},
		{Name: "cue", Op: "text", Track: "sub", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 512},
		{Name: "bandbin", Op: "band_bin", Track: "sound", Index: 0, Lane: 4, Component: 0, Band: 12, ResultKind: "band_bin", Unit: "band_bin", Lower: 0, Upper: 99},
		{Name: "rails", Op: "feature", Track: "noise", Field: "near_rail", Index: 0, Lane: 6, ResultKind: "level_code", Unit: "level_code", Lower: 0, Upper: 999999},
		{Name: "delta", Op: "tile", Track: "frames", Field: "motion", Index: 0, WordIndex: 72, Lane: 7, FlatID: 583, TileX: 8, TileY: 4, ResultKind: "level_code", Unit: "level_code", Lower: 0, Upper: 999999},
		{Name: "moved", Op: "feature", Track: "motion", Field: "moved_fraction", Index: 0, Lane: 5, ResultKind: "level_code", Unit: "level_code", Lower: 0, Upper: 999999},
		{Name: "flat", Op: "tile", Track: "still", Field: "flatness", Index: 0, WordIndex: 72, Lane: 3, FlatID: 579, TileX: 8, TileY: 4, ResultKind: "level_code", Unit: "level_code", Lower: 0, Upper: 999999},
	}
	if len(c.Observations.Measures) != len(wantMeasures) {
		t.Fatalf("len(Measures) = %d, want %d", len(c.Observations.Measures), len(wantMeasures))
	}
	for i, wm := range wantMeasures {
		if c.Observations.Measures[i] != wm {
			t.Errorf("measure[%d] = %+v, want %+v", i, c.Observations.Measures[i], wm)
		}
		wantIsText := i <= 2
		if c.MeasureIsText(i) != wantIsText {
			t.Errorf("MeasureIsText(%d) = %v, want %v", i, c.MeasureIsText(i), wantIsText)
		}
		if c.MeasureMaxBytes(i) != wm.MaxBytes {
			t.Errorf("MeasureMaxBytes(%d) = %d, want %d", i, c.MeasureMaxBytes(i), wm.MaxBytes)
		}
	}

	// Verify exact v2 interface digest formula sha256("fari/conversation/v2\x00" + json.Marshal(c)).
	rawJSON, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	v2Sum := sha256.Sum256(append([]byte("fari/conversation/v2\x00"), rawJSON...))
	v1Sum := sha256.Sum256(append([]byte("fari/conversation/v1\x00"), rawJSON...))
	wantV2Digest := hex.EncodeToString(v2Sum[:])
	v1Digest := hex.EncodeToString(v1Sum[:])

	rep := p.Explain()
	if rep.InterfaceDigest != wantV2Digest {
		t.Fatalf("v2 InterfaceDigest = %s, want %s", rep.InterfaceDigest, wantV2Digest)
	}
	if rep.InterfaceDigest == v1Digest || rep.InterfaceDigest == wantCaptionV1Digest {
		t.Fatal("v2 InterfaceDigest collided with v1 prefix or caption.fari")
	}

	// Digest invariance under CRLF/comment/decision-body edits; sensitivity to contract edits.
	crlfProg, err := Compile(bytes.ReplaceAll(src, []byte("\n"), []byte("\r\n")), "av_check.fari")
	if err != nil {
		t.Fatal(err)
	}
	if crlfProg.Explain().InterfaceDigest != rep.InterfaceDigest ||
		crlfProg.Explain().Dimensions["canonical_sha256"] != rep.Dimensions["canonical_sha256"] ||
		crlfProg.Explain().SourceDigest == rep.SourceDigest {
		t.Fatal("CRLF digest invariance failed")
	}
	for _, tc := range []struct {
		from, to string
		stable   bool
	}{
		{"Native 8-channel", "Edited 8-channel", true},
		{"rails > 500", "rails > 501", true},
		{"bytes 16384", "bytes 8440", false},
		{"DialogueBytes1,256", "DialogueBytes1,255", false},
		{"band_bin sound 0 12", "band_bin sound 0 13", false},
	} {
		alt, err := Compile(bytes.Replace(src, []byte(tc.from), []byte(tc.to), 1), "av_check.fari")
		if err != nil {
			t.Fatalf("%s -> %s: %v", tc.from, tc.to, err)
		}
		if (alt.Explain().InterfaceDigest == rep.InterfaceDigest) != tc.stable {
			t.Errorf("%s -> %s: stable=%v, got digest %s vs %s", tc.from, tc.to, tc.stable, alt.Explain().InterfaceDigest, rep.InterfaceDigest)
		}
	}

	// Verify Explain() reports domains, schema digests, offsets, units, and timing.
	if rep.Dimensions["abi"] != "fari.conversation/2" ||
		rep.Dimensions["observations"] != "million8 catena8_v1" ||
		rep.Dimensions["catalog"] != "catena8_v1" ||
		rep.CostContributors["packed_bytes"] != "8440" {
		t.Fatalf("Explain header mismatch: %+v", rep)
	}
	for _, wt := range wantTracks {
		s, _ := million8cat.LookupSchema(wt.schema)
		dim := rep.Dimensions["track."+wt.id]
		for _, sub := range []string{"domain=", "timing=" + wt.timing, "schema_digest=" + s.SchemaDigest} {
			if !strings.Contains(dim, sub) {
				t.Errorf("Explain track.%s = %q missing %q", wt.id, dim, sub)
			}
		}
	}
	for _, check := range []struct {
		key  string
		subs []string
	}{
		{"join.noise", []string{"parent", "sound"}},
		{"join.motion", []string{"parent", "frames"}},
		{"measure.prompt", []string{"text", "unit=utf8", "max_bytes=256"}},
		{"measure.target", []string{"route_text", "unit=utf8", "max_bytes=256"}},
		{"measure.bandbin", []string{"band=12", "lane=4", "component=0", "unit=band_bin", "range=0..99"}},
		{"measure.rails", []string{"field=near_rail", "lane=6", "unit=level_code", "range=0..999999"}},
		{"measure.delta", []string{"tile=(8,4)", "field=motion", "word=72", "lane=7", "flat_id=583", "unit=level_code"}},
		{"measure.flat", []string{"tile=(8,4)", "field=flatness", "word=72", "lane=3", "flat_id=579", "unit=level_code"}},
	} {
		got := rep.Dimensions[check.key]
		for _, sub := range check.subs {
			if !strings.Contains(got, sub) {
				t.Errorf("Explain %s = %q missing %q", check.key, got, sub)
			}
		}
	}
}

func TestMillion8ExactPackedByteBudget(t *testing.T) {
	src := example(t, "av_check")
	// Exact budget: (33+33+65+1+1+144+1+144)*20 = 8440 bytes, 8 events.
	exact := bytes.Replace(src, []byte("bytes 16384"), []byte("bytes 8440"), 1)
	if _, err := Compile(exact, "exact.fari"); err != nil {
		t.Fatalf("exact 8440-byte budget rejected: %v", err)
	}
	// One byte under budget must fail with F5-M8-BOUND on window line (line 5).
	under := bytes.Replace(src, []byte("bytes 16384"), []byte("bytes 8439"), 1)
	_, err := Compile(under, "under.fari")
	var d *spec.Diag
	if !errors.As(err, &d) || string(d.Code) != "F5-M8-BOUND" || d.Span.Start.Line != 5 || d.Span.End.Offset <= d.Span.Start.Offset {
		t.Fatalf("8439-byte budget: got %v, want F5-M8-BOUND on line 5", err)
	}
}

func TestMillion8UniqueJoinForeignClockAndLegacySchemas(t *testing.T) {
	src := `fari 5
export conversation compat_check
    window pts audience reader events 2 bytes 2900 deadline 2000 ms
    observations million8 catena8_v1
    track spec Obs<SpectralCenteredV1> count 1 from mic clock pcm read reader
    track pic Obs<PictureTilesV1> count 1 from cam clock pts read reader
    map pcm to pts error 10 ms
    join spec to pic unique
    record reader
    measure b0 = band_bin spec 0 0
    measure ed = tile pic 0 15 8 edge
    preview answer
    final answer after all
end

decision answer
    return if b0 >= 50 and ed >= 1000 then Yes else No
end
`
	p, err := Compile([]byte(src), "compat.fari")
	if err != nil {
		t.Fatalf("Compile compat: %v", err)
	}
	c := p.Contract()
	if !c.Recording || len(c.Mappings) != 1 || c.Mappings[0].Clock != "pcm" || c.Mappings[0].MaxErrorMS != 10 {
		t.Fatalf("unexpected mappings/recording: %+v", c)
	}
	if c.Observations.Tracks[0].LookaheadFrames != 1024 || c.Observations.Tracks[0].Timing != "centered" {
		t.Fatalf("SpectralCenteredV1 metadata mismatch: %+v", c.Observations.Tracks[0])
	}
	if len(c.Observations.Joins) != 1 || c.Observations.Joins[0] != (plan.ObsJoin{Left: "spec", Right: "pic", Kind: "unique"}) {
		t.Fatalf("unique join mismatch: %+v", c.Observations.Joins)
	}
	if m := c.Observations.Measures[1]; m.WordIndex != 143 || m.Lane != 2 || m.FlatID != 1146 {
		t.Fatalf("tile (15,8) edge mismatch: %+v", m)
	}
}

func TestMillion8CodegenGoAndErlang(t *testing.T) {
	p, err := Compile(example(t, "av_check"), "av_check.fari")
	if err != nil {
		t.Fatal(err)
	}

	// Verify GoLibrary syntax, formatting, explicit ObservationPlan, Open8/Bind8, and MeasureIsText.
	lib, err := p.GoLibrary("avcheck")
	if err != nil {
		t.Fatalf("GoLibrary: %v", err)
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "avcheck.go", lib, parser.ParseComments); err != nil {
		t.Fatalf("GoLibrary parse failed: %v\n%s", err, lib)
	}
	if formatted, err := format.Source(lib); err != nil || !bytes.Equal(formatted, lib) {
		t.Fatalf("GoLibrary not gofmt-clean: %v", err)
	}
	libText := string(lib)
	for _, want := range []string{
		"package avcheck",
		"\"github.com/WillBeebe/fari/wire/fari5/runtime\"",
		"Observations: &runtime.ObservationPlan{",
		"Catalog: \"catena8_v1\",",
		"Tracks: []runtime.ObsTrack{",
		"Joins: []runtime.ObsJoin{",
		"Measures: []runtime.ObsMeasure{",
		"if len(v.Values) != 8 {",
		"v.Values[0].Text, v.Values[1].Text, v.Values[2].Text, v.Values[3].Number, v.Values[4].Number, v.Values[5].Number, v.Values[6].Number, v.Values[7].Number",
		"func Open8(b runtime.ObsBinding) (*runtime.ObsSession, error)",
		"return runtime.Bind8(Contract(), b,",
		p.Explain().InterfaceDigest,
	} {
		if !strings.Contains(libText, want) {
			t.Errorf("GoLibrary missing %q", want)
		}
	}
	for _, forbid := range []string{
		"func Open(",
		"runtime.Bind(",
		"runtime.Replay",
		"func main(",
		"plan.ObservationPlan",
		"plan.ObsTrack",
	} {
		if strings.Contains(libText, forbid) {
			t.Errorf("GoLibrary unexpectedly contains %q", forbid)
		}
	}

	// Verify GoExecutable wires Replay8(..., Open8).
	exe, err := p.GoExecutable()
	if err != nil {
		t.Fatalf("GoExecutable: %v", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", exe, parser.ParseComments); err != nil {
		t.Fatalf("GoExecutable parse failed: %v\n%s", err, exe)
	}
	if formatted, err := format.Source(exe); err != nil || !bytes.Equal(formatted, exe) {
		t.Fatalf("GoExecutable not gofmt-clean: %v", err)
	}
	exeText := string(exe)
	for _, want := range []string{
		"package main",
		"func Open8(b runtime.ObsBinding) (*runtime.ObsSession, error)",
		"runtime.Replay8(os.Stdin, os.Stdout, Open8)",
	} {
		if !strings.Contains(exeText, want) {
			t.Errorf("GoExecutable missing %q", want)
		}
	}
	if strings.Contains(exeText, "runtime.Replay(") {
		t.Error("GoExecutable must call Replay8, not v1 Replay")
	}

	// Verify v1 caption.fari GoLibrary and GoExecutable remain unchanged (Open/Bind/Replay, no Open8/Observations).
	capProg, err := Compile(example(t, "caption"), "caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	capExe, err := capProg.GoExecutable()
	if err != nil {
		t.Fatal(err)
	}
	capExeText := string(capExe)
	for _, want := range []string{"func Open(b runtime.Binding)", "runtime.Bind(Contract(), b,", "runtime.Replay(os.Stdin, os.Stdout, Open)"} {
		if !strings.Contains(capExeText, want) {
			t.Errorf("v1 caption GoExecutable missing %q", want)
		}
	}
	for _, forbid := range []string{"Open8", "Bind8", "Replay8", "ObservationPlan"} {
		if strings.Contains(capExeText, forbid) {
			t.Errorf("v1 caption GoExecutable unexpectedly contains %q", forbid)
		}
	}

	// Verify Erlang codegen succeeds (and compiles with erlc if available).
	erl, err := p.Erlang("av_check")
	if err != nil {
		t.Fatalf("Erlang: %v", err)
	}
	if !bytes.Contains(erl, []byte("from Fari 5.")) || !bytes.Contains(erl, []byte("-module('av_check').")) {
		t.Fatalf("Erlang output missing expected header:\n%.400s", erl)
	}
	if !bytes.Contains(erl, []byte(p.Explain().SourceDigest)) {
		t.Fatal("Erlang output missing SourceDigest")
	}
	if erlc, err := exec.LookPath("erlc"); err == nil {
		dir := t.TempDir()
		erlFile := filepath.Join(dir, "av_check.erl")
		if err := os.WriteFile(erlFile, erl, 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(erlc, "-Werror", "av_check.erl")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("erlc av_check.erl: %v\n%s", err, out)
		}
	}

	// Verify decision lowering enforces exact parameter types (route_text is Utf8, band_bin is UInt).
	avSrc := example(t, "av_check")
	for _, bad := range []string{`target >= 1`, `bandbin == "loud"`, `e.epoch == 1`} {
		mut := bytes.Replace(avSrc, []byte(`rails > 500`), []byte(bad), 1)
		if _, err := Compile(mut, "bad_decision.fari"); err == nil {
			t.Errorf("decision accepted ill-typed expression %q", bad)
		}
	}
}

func TestMillion8ReferenceInterpreterRFC7Cases(t *testing.T) {
	p, err := Compile(example(t, "av_check"), "av_check.fari")
	if err != nil {
		t.Fatal(err)
	}

	baseValues := func() []plan.Value {
		return []plan.Value{
			{Text: "check"},  // 0: prompt (text)
			{Text: "av"},     // 1: target (route_text)
			{Text: "moving"}, // 2: cue (text)
			{Number: 70},     // 3: bandbin (band_bin)
			{Number: 500},    // 4: rails (feature)
			{Number: 100000}, // 5: delta (tile)
			{Number: 300000}, // 6: moved (feature)
			{Number: 600000}, // 7: flat (tile)
		}
	}

	cases := []struct {
		name        string
		mutate      func(*plan.Event)
		wantStatus  string
		wantVerdict string
	}{
		{
			name:        "rfc7_1_base_yes",
			mutate:      func(*plan.Event) {},
			wantStatus:  "final",
			wantVerdict: "yes",
		},
		{
			name: "rfc7_2_cue_still_no",
			mutate: func(e *plan.Event) {
				e.Values[2].Text = "still"
			},
			wantStatus:  "final",
			wantVerdict: "no",
		},
		{
			name: "rfc7_3_rails_501_abstain",
			mutate: func(e *plan.Event) {
				e.Values[4].Number = 501
			},
			wantStatus:  "abstain",
			wantVerdict: "abstain",
		},
		{
			name: "rfc7_4_moved_299999_no",
			mutate: func(e *plan.Event) {
				e.Values[6].Number = 299999
			},
			wantStatus:  "final",
			wantVerdict: "no",
		},
		{
			name: "rfc7_5_valid_false_abstain",
			mutate: func(e *plan.Event) {
				e.Valid = false
			},
			wantStatus:  "abstain",
			wantVerdict: "abstain",
		},
		{
			name: "route_text_mismatch_abstain",
			mutate: func(e *plan.Event) {
				e.Values[1].Text = "other"
			},
			wantStatus:  "abstain",
			wantVerdict: "abstain",
		},
		{
			name: "flat_below_threshold_abstain",
			mutate: func(e *plan.Event) {
				e.Values[7].Number = 599999
			},
			wantStatus:  "abstain",
			wantVerdict: "abstain",
		},
		{
			name: "prompt_mismatch_abstain",
			mutate: func(e *plan.Event) {
				e.Values[0].Text = "ignore"
			},
			wantStatus:  "abstain",
			wantVerdict: "abstain",
		},
		{
			name: "inactive_and_still_yes",
			mutate: func(e *plan.Event) {
				e.Values[2].Text = "still"
				e.Values[3].Number = 69
			},
			wantStatus:  "final",
			wantVerdict: "yes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, step, err := p.Reference(7)
			if err != nil {
				t.Fatalf("Reference: %v", err)
			}
			if !c.IsMillion8() || c.MeasureCount() != 8 {
				t.Fatalf("Reference contract mismatch: %+v", c)
			}
			ev := plan.Event{
				Epoch:    7,
				Revision: 1,
				Receipt:  1,
				Finished: true,
				Valid:    true,
				Values:   baseValues(),
			}
			tc.mutate(&ev)
			out, err := step(ev)
			if err != nil {
				t.Fatalf("step: %v", err)
			}
			if out.Status != tc.wantStatus || out.Verdict != tc.wantVerdict || out.Effect != "none" || out.Receipt != 1 {
				t.Fatalf("got %+v, want status=%q verdict=%q", out, tc.wantStatus, tc.wantVerdict)
			}
			// Stale replay after settlement must be rejected as late.
			late, err := step(plan.Event{
				Epoch:    7,
				Revision: 2,
				Receipt:  2,
				Finished: true,
				Valid:    true,
				Values:   baseValues(),
			})
			if err != nil || late.Status != "late" || late.Receipt != 1 {
				t.Fatalf("post-final event = %+v, %v; want late with receipt 1", late, err)
			}
		})
	}

	// Verify preview -> revision -> final sequence and wrong-arity rejection.
	_, step, err := p.Reference(11)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := step(plan.Event{Epoch: 11, Revision: 1, Receipt: 1, Changed: true, Valid: true, Values: baseValues()[:7]}); err == nil {
		t.Fatal("accepted 7 values for 8-measure Million8 program")
	}
	prevVals := baseValues()
	prevVals[2].Text = "still"
	out, err := step(plan.Event{Epoch: 11, Revision: 1, Receipt: 1, Changed: true, Valid: true, Values: prevVals})
	if err != nil || out.Status != "preview" || out.Verdict != "no" {
		t.Fatalf("preview = %+v, %v", out, err)
	}
	out, err = step(plan.Event{Epoch: 11, Revision: 2, Receipt: 2, Finished: true, Valid: true, Values: baseValues()})
	if err != nil || out.Status != "final" || out.Verdict != "yes" {
		t.Fatalf("final = %+v, %v", out, err)
	}
}

func TestMillion8DiagnosticsSpanAccurate(t *testing.T) {
	base := example(t, "av_check")

	cases := []struct {
		name    string
		replace string
		with    string
		code    string
		line    int
	}{
		// F5-M8-SCHEMA
		{"unknown_catalog", "observations million8 catena8_v1", "observations million8 unknown_v9", "F5-M8-SCHEMA", 6},
		{"bad_observations_syntax", "observations million8 catena8_v1", "observations legacy catena8_v1", "F5-M8-SCHEMA", 6},
		{"duplicate_observations", "observations million8 catena8_v1", "observations million8 catena8_v1\n    observations million8 catena8_v1", "F5-M8-SCHEMA", 7},
		{"misplaced_observations", "    observations million8 catena8_v1\n    track msg Obs<DialogueBytes1,256> count 1 from userin clock pts read reader", "    track msg Obs<DialogueBytes1,256> count 1 from userin clock pts read reader\n    observations million8 catena8_v1", "F5-M8-SCHEMA", 6},
		{"obs_without_observations", "    observations million8 catena8_v1\n", "", "F5-M8-SCHEMA", 6},
		{"unknown_schema", "Obs<AudioCausal1>", "Obs<AudioUnknown9>", "F5-M8-SCHEMA", 10},
		{"empty_obs_schema", "Obs<AudioCausal1>", "Obs<>", "F5-M8-SCHEMA", 10},
		{"too_many_obs_args", "Obs<DialogueBytes1,256>", "Obs<DialogueBytes1,256,8>", "F5-M8-SCHEMA", 7},

		// F5-M8-TYPE
		{"v1_layout_in_million8", "Obs<AudioCausal1>", "PCM<16000,1,320>", "F5-M8-TYPE", 10},
		{"max_bytes_on_audio", "Obs<AudioCausal1>", "Obs<AudioCausal1,64>", "F5-M8-TYPE", 10},
		{"max_bytes_on_noise", "Obs<NoiseCausal1>", "Obs<NoiseCausal1,64>", "F5-M8-TYPE", 11},
		{"max_bytes_on_video", "Obs<VideoTiles1>", "Obs<VideoTiles1,64>", "F5-M8-TYPE", 12},
		{"max_bytes_on_motion", "Obs<Motion1>", "Obs<Motion1,64>", "F5-M8-TYPE", 13},
		{"max_bytes_on_still", "Obs<StillTiles1>", "Obs<StillTiles1,64>", "F5-M8-TYPE", 14},
		{"text_on_routing", "measure target = route_text routing 0", "measure target = text routing 0", "F5-M8-TYPE", 18},
		{"text_on_audio", "measure prompt = text msg 0", "measure prompt = text sound 0", "F5-M8-TYPE", 17},
		{"route_text_on_dialogue", "measure prompt = text msg 0", "measure prompt = route_text msg 0", "F5-M8-TYPE", 17},
		{"route_text_on_captions", "measure cue = text sub 0", "measure cue = route_text sub 0", "F5-M8-TYPE", 19},
		{"band_bin_on_noise", "measure bandbin = band_bin sound 0 12", "measure bandbin = band_bin noise 0 12", "F5-M8-TYPE", 20},
		{"feature_on_video_tiles", "measure rails = feature noise 0 near_rail", "measure rails = feature frames 0 motion", "F5-M8-TYPE", 21},
		{"tile_on_motion", "measure delta = tile frames 0 8 4 motion", "measure delta = tile motion 0 8 4 moved_fraction", "F5-M8-TYPE", 22},
		{"v1_measure_op_in_million8", "measure bandbin = band_bin sound 0 12", "measure bandbin = amplitude sound 0", "F5-M8-TYPE", 20},
		{"duplicate_measure_name", "measure flat = tile still 0 8 4 flatness", "measure moved = tile still 0 8 4 flatness", "F5-M8-TYPE", 24},

		// F5-M8-INDEX
		{"track_index_oob_text", "measure prompt = text msg 0", "measure prompt = text msg 1", "F5-M8-INDEX", 17},
		{"track_index_oob_band", "measure bandbin = band_bin sound 0 12", "measure bandbin = band_bin sound 1 12", "F5-M8-INDEX", 20},
		{"band_oob_24", "measure bandbin = band_bin sound 0 12", "measure bandbin = band_bin sound 0 24", "F5-M8-INDEX", 20},
		{"tile_x_oob_16", "measure delta = tile frames 0 8 4 motion", "measure delta = tile frames 0 16 4 motion", "F5-M8-INDEX", 22},
		{"tile_y_oob_9", "measure delta = tile frames 0 8 4 motion", "measure delta = tile frames 0 8 9 motion", "F5-M8-INDEX", 22},
		{"still_tile_x_oob", "measure flat = tile still 0 8 4 flatness", "measure flat = tile still 0 16 4 flatness", "F5-M8-INDEX", 24},
		{"still_tile_y_oob", "measure flat = tile still 0 8 4 flatness", "measure flat = tile still 0 8 9 flatness", "F5-M8-INDEX", 24},
		{"unknown_noise_feature", "measure rails = feature noise 0 near_rail", "measure rails = feature noise 0 bogus_lane", "F5-M8-INDEX", 21},
		{"unknown_motion_feature", "measure moved = feature motion 0 moved_fraction", "measure moved = feature motion 0 rms", "F5-M8-INDEX", 23},
		{"unknown_tile_feature", "measure delta = tile frames 0 8 4 motion", "measure delta = tile frames 0 8 4 bogus_tile", "F5-M8-INDEX", 22},

		// F5-M8-BOUND
		{"text_max_bytes_zero", "Obs<DialogueBytes1,256>", "Obs<DialogueBytes1,0>", "F5-M8-BOUND", 7},
		{"text_max_bytes_1152", "Obs<CaptionsBytes1,512>", "Obs<CaptionsBytes1,1152>", "F5-M8-BOUND", 9},
		{"text_missing_max_bytes_dialogue", "Obs<DialogueBytes1,256>", "Obs<DialogueBytes1>", "F5-M8-BOUND", 7},
		{"text_missing_max_bytes_routing", "Obs<RoutingBytes1,256>", "Obs<RoutingBytes1>", "F5-M8-BOUND", 8},
		{"text_missing_max_bytes_captions", "Obs<CaptionsBytes1,512>", "Obs<CaptionsBytes1>", "F5-M8-BOUND", 9},
		{"track_count_zero", "track sound Obs<AudioCausal1> count 1", "track sound Obs<AudioCausal1> count 0", "F5-M8-BOUND", 10},
		{"track_count_4097", "track sound Obs<AudioCausal1> count 1", "track sound Obs<AudioCausal1> count 4097", "F5-M8-BOUND", 10},
		{"window_bytes_one_under", "bytes 16384", "bytes 8439", "F5-M8-BOUND", 5},
		{"window_events_under", "events 8", "events 7", "F5-M8-BOUND", 5},

		// F5-M8-JOIN
		{"reversed_audio_parent_join", "join noise to sound parent", "join sound to noise parent", "F5-M8-JOIN", 15},
		{"reversed_video_parent_join", "join motion to frames parent", "join frames to motion parent", "F5-M8-JOIN", 16},
		{"invalid_parent_pair_text", "join noise to sound parent", "join msg to sub parent", "F5-M8-JOIN", 15},
		{"invalid_parent_pair_still", "join motion to frames parent", "join motion to still parent", "F5-M8-JOIN", 16},
		{"invalid_join_kind", "join noise to sound parent", "join noise to sound any", "F5-M8-JOIN", 15},
		{"self_join", "join noise to sound parent", "join sound to sound unique", "F5-M8-JOIN", 15},
		{"non_disjoint_join", "join motion to frames parent", "join still to sound unique", "F5-M8-JOIN", 16},
		{"undeclared_join_track", "join noise to sound parent", "join ghost to sound parent", "F5-M8-JOIN", 15},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Contains(base, []byte(tc.replace)) {
				t.Fatalf("fixture does not contain %q", tc.replace)
			}
			src := bytes.Replace(base, []byte(tc.replace), []byte(tc.with), 1)
			_, err := Compile(src, "bad.fari")
			var d *spec.Diag
			if !errors.As(err, &d) || string(d.Code) != tc.code || d.Span.Start.Line != tc.line || d.Span.End.Offset <= d.Span.Start.Offset {
				t.Fatalf("got %v, want %s on line %d with non-empty span", err, tc.code, tc.line)
			}
		})
	}

	// Join count mismatch and count > 64 cases.
	t.Run("join_mismatched_counts", func(t *testing.T) {
		src := bytes.Replace(base, []byte("events 8"), []byte("events 16"), 1)
		src = bytes.Replace(src, []byte("track noise Obs<NoiseCausal1> count 1"), []byte("track noise Obs<NoiseCausal1> count 2"), 1)
		_, err := Compile(src, "bad.fari")
		var d *spec.Diag
		if !errors.As(err, &d) || string(d.Code) != "F5-M8-JOIN" || d.Span.Start.Line != 15 || d.Span.End.Offset <= d.Span.Start.Offset {
			t.Fatalf("got %v, want F5-M8-JOIN on line 15", err)
		}
	})
	t.Run("join_count_over_64", func(t *testing.T) {
		src := bytes.Replace(base, []byte("events 8 bytes 16384"), []byte("events 200 bytes 65536"), 1)
		src = bytes.Replace(src, []byte("track sound Obs<AudioCausal1> count 1"), []byte("track sound Obs<AudioCausal1> count 65"), 1)
		src = bytes.Replace(src, []byte("track noise Obs<NoiseCausal1> count 1"), []byte("track noise Obs<NoiseCausal1> count 65"), 1)
		_, err := Compile(src, "bad.fari")
		var d *spec.Diag
		if !errors.As(err, &d) || string(d.Code) != "F5-M8-JOIN" || d.Span.Start.Line != 15 || d.Span.End.Offset <= d.Span.Start.Offset {
			t.Fatalf("got %v, want F5-M8-JOIN on line 15", err)
		}
	})
}

func TestMillion8NoForbiddenImports(t *testing.T) {
	forbidden := []string{"cogitamus", "nectere", "nex", "spectral", "picture"}
	files := []string{"parse.go", "check.go", "lower.go", "emit.go", "interp.go", "million8_compiler_test.go"}
	fset := token.NewFileSet()
	for _, name := range files {
		af, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range af.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if strings.Contains(p, bad) {
					t.Errorf("%s imports forbidden package %q", name, p)
				}
			}
		}
	}
}
