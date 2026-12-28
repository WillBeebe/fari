package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/million8cat"
)

type testClock struct {
	ID  string `json:"ID"`
	Num int64  `json:"Num"`
	Den int64  `json:"Den"`
}

type testInterval struct {
	Start int64 `json:"Start"`
	End   int64 `json:"End"`
}

type testTrackGrant struct {
	ID           string    `json:"ID"`
	Source       string    `json:"Source"`
	Schema       string    `json:"Schema"`
	SchemaDigest string    `json:"SchemaDigest"`
	Timing       string    `json:"Timing"`
	TextCodecPin string    `json:"TextCodecPin,omitempty"`
	Recordable   bool      `json:"Recordable"`
	Clock        testClock `json:"Clock"`
}

type testObsBinding struct {
	Scope    string                    `json:"Scope"`
	Audience string                    `json:"Audience"`
	Epoch    uint64                    `json:"Epoch"`
	Clock    testClock                 `json:"Clock"`
	Interval testInterval              `json:"Interval"`
	Sources  map[string]testTrackGrant `json:"Sources"`
}

type testObsSample struct {
	Epoch          uint64       `json:"Epoch"`
	Seq            uint64       `json:"Seq"`
	Interval       testInterval `json:"Interval"`
	CaptureID      string       `json:"CaptureID,omitempty"`
	ParentPTS      int64        `json:"ParentPTS,omitempty"`
	HasParentPTS   bool         `json:"HasParentPTS,omitempty"`
	SampleIndex    uint64       `json:"SampleIndex,omitempty"`
	HasSampleIndex bool         `json:"HasSampleIndex,omitempty"`
	FrameCount     uint64       `json:"FrameCount,omitempty"`
	CueID          string       `json:"CueID,omitempty"`
	Revision       uint64       `json:"Revision,omitempty"`
	Final          bool         `json:"Final,omitempty"`
	PackedWords    []byte       `json:"PackedWords"`
}

type testReplay8Event struct {
	Op        string         `json:"Op"`
	Track     string         `json:"Track,omitempty"`
	Epoch     uint64         `json:"Epoch,omitempty"`
	Through   int64          `json:"Through,omitempty"`
	Sample    *testObsSample `json:"Sample,omitempty"`
	ElapsedMS uint64         `json:"ElapsedMS,omitempty"`
}

type testReplay8Trace struct {
	Binding testObsBinding     `json:"Binding"`
	Events  []testReplay8Event `json:"Events"`
}

func mustPackWords(t *testing.T, words []million8cat.Word) []byte {
	t.Helper()
	b, err := million8cat.PackWords(words)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustPackByteWindow(t *testing.T, payload []byte) []byte {
	t.Helper()
	words, err := million8cat.EncodeByteWindow(payload)
	if err != nil {
		t.Fatal(err)
	}
	return mustPackWords(t, words)
}

func mustPackCaption(t *testing.T, cue string) []byte {
	t.Helper()
	raw, err := million8cat.EncodeCaptionRecord(million8cat.CaptionRecord{
		CueID:      "cue-1",
		StartPTSNS: 10_000_000,
		EndPTSNS:   40_000_000,
		Revision:   1,
		Final:      true,
		Text:       cue,
	})
	if err != nil {
		t.Fatal(err)
	}
	return mustPackByteWindow(t, raw)
}

func buildAVCheckReplay8Trace(t *testing.T, cue string, band12, rails, delta, moved, flat uint32) []byte {
	t.Helper()
	pts := testClock{ID: "pts", Num: 1, Den: 1000}
	mustGrant := func(id, source, schemaID string) testTrackGrant {
		s, ok := million8cat.LookupSchema(schemaID)
		if !ok {
			t.Fatalf("missing catalog schema %q", schemaID)
		}
		pin := ""
		if s.TextSchema {
			pin = million8cat.ByteCodecPin()
		}
		return testTrackGrant{
			ID:           id,
			Source:       source,
			Schema:       s.ID,
			SchemaDigest: s.SchemaDigest,
			Timing:       string(s.Timing),
			TextCodecPin: pin,
			Recordable:   false,
			Clock:        pts,
		}
	}

	binding := testObsBinding{
		Scope:    "av_check",
		Audience: "reader",
		Epoch:    1,
		Clock:    pts,
		Interval: testInterval{Start: 0, End: 1000},
		Sources: map[string]testTrackGrant{
			"userin":    mustGrant("msg", "userin", "DialogueBytes1"),
			"router":    mustGrant("routing", "router", "RoutingBytes1"),
			"subtitle":  mustGrant("sub", "subtitle", "CaptionsBytes1"),
			"spectrum":  mustGrant("sound", "spectrum", "AudioCausal1"),
			"monitor":   mustGrant("noise", "monitor", "NoiseCausal1"),
			"camera":    mustGrant("frames", "camera", "VideoTiles1"),
			"movement":  mustGrant("motion", "movement", "Motion1"),
			"reference": mustGrant("still", "reference", "StillTiles1"),
		},
	}

	var soundWord million8cat.Word
	soundWord[4] = million8cat.ID(band12 * 10000)

	var noiseWord million8cat.Word
	noiseWord[6] = million8cat.ID(rails)

	frameWords := make([]million8cat.Word, 144)
	frameWords[72][7] = million8cat.ID(delta)

	var motionWord million8cat.Word
	motionWord[5] = million8cat.ID(moved)

	stillWords := make([]million8cat.Word, 144)
	stillWords[72][3] = million8cat.ID(flat)

	events := []testReplay8Event{
		{Op: "observe8", Track: "msg", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 10, End: 20},
			PackedWords: mustPackByteWindow(t, []byte("check")),
		}},
		{Op: "observe8", Track: "routing", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 10, End: 20},
			PackedWords: mustPackByteWindow(t, []byte(`{"route":"av","observation_only":true}`)),
		}},
		{Op: "observe8", Track: "sub", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 10, End: 40},
			CueID: "cue-1", Revision: 1, Final: true,
			PackedWords: mustPackCaption(t, cue),
		}},
		{Op: "observe8", Track: "sound", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 160, End: 480},
			CaptureID: "mic", SampleIndex: 160, HasSampleIndex: true, FrameCount: 320,
			PackedWords: mustPackWords(t, []million8cat.Word{soundWord}),
		}},
		{Op: "observe8", Track: "noise", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 160, End: 480},
			CaptureID: "mic", ParentPTS: 160, HasParentPTS: true, SampleIndex: 160, HasSampleIndex: true, FrameCount: 320,
			PackedWords: mustPackWords(t, []million8cat.Word{noiseWord}),
		}},
		{Op: "observe8", Track: "frames", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 10, End: 40},
			CaptureID: "cam",
			PackedWords: mustPackWords(t, frameWords),
		}},
		{Op: "observe8", Track: "motion", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 10, End: 40},
			CaptureID: "cam", ParentPTS: 10, HasParentPTS: true,
			PackedWords: mustPackWords(t, []million8cat.Word{motionWord}),
		}},
		{Op: "observe8", Track: "still", Sample: &testObsSample{
			Epoch: 1, Seq: 1, Interval: testInterval{Start: 5, End: 6},
			PackedWords: mustPackWords(t, stillWords),
		}},
	}
	for _, tr := range []string{"msg", "routing", "sub", "sound", "noise", "frames", "motion", "still"} {
		events = append(events, testReplay8Event{Op: "advance", Track: tr, Epoch: 1, Through: 1000})
	}
	raw, err := json.Marshal(testReplay8Trace{Binding: binding, Events: events})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMillion8ConversationCLI(t *testing.T) {
	avPath := filepath.Join("..", "..", "..", "examples", "fari5", "av_check.fari")
	dir := t.TempDir()

	// 1. check
	checkOut, err := captureCommandStdout(t, []string{"check", avPath})
	if err != nil {
		t.Fatalf("faric check failed: %v", err)
	}
	if !strings.Contains(checkOut, "OK") {
		t.Fatalf("unexpected faric check output: %q", checkOut)
	}

	// 2. fmt (and idempotency + check of formatted source)
	fmtOut1, err := captureCommandStdout(t, []string{"fmt", avPath})
	if err != nil {
		t.Fatalf("faric fmt failed: %v", err)
	}
	fmtFile := filepath.Join(dir, "av_check.fmt.fari")
	if err := os.WriteFile(fmtFile, []byte(fmtOut1), 0o600); err != nil {
		t.Fatal(err)
	}
	fmtOut2, err := captureCommandStdout(t, []string{"fmt", fmtFile})
	if err != nil {
		t.Fatalf("faric fmt (second pass) failed: %v", err)
	}
	if fmtOut1 != fmtOut2 {
		t.Fatalf("faric fmt is not idempotent")
	}
	if _, err := captureCommandStdout(t, []string{"check", fmtFile}); err != nil {
		t.Fatalf("faric check on formatted av_check failed: %v", err)
	}

	// 3. explain (text and -json)
	explainText, err := captureCommandStdout(t, []string{"explain", avPath})
	if err != nil {
		t.Fatalf("faric explain failed: %v", err)
	}
	for _, want := range []string{"abi: fari.conversation/2", "required_domains: 0,1,2,3,4,5,6,7", "finality:", "backend_support:"} {
		if !strings.Contains(explainText, want) {
			t.Fatalf("explain output missing %q:\n%s", want, explainText)
		}
	}

	explainJSONRaw, err := captureCommandStdout(t, []string{"explain", "-json", avPath})
	if err != nil {
		t.Fatalf("faric explain -json failed: %v", err)
	}
	for _, forbidden := range []string{"packed_words", "sample_index", "capture_id", "observation_only", "<000"} {
		if strings.Contains(explainJSONRaw, forbidden) {
			t.Fatalf("explain -json leaked raw observation marker %q", forbidden)
		}
	}
	var explained struct {
		Module          string `json:"module"`
		SourceDigest    string `json:"source_digest"`
		InterfaceDigest string `json:"interface_digest"`
		ABI             string `json:"abi"`
		Million8        struct {
			Catalog         string   `json:"catalog"`
			CatalogProfile  string   `json:"catalog_profile"`
			Clock           string   `json:"clock"`
			Audience        string   `json:"audience"`
			RequiredDomains []int    `json:"required_domains"`
			Tracks          []struct {
				ID              string `json:"id"`
				Domain          int    `json:"domain"`
				Schema          string `json:"schema"`
				SchemaDigest    string `json:"schema_digest"`
				BundleDigest    string `json:"bundle_digest"`
				WordBytes       int    `json:"word_bytes"`
				PackedBytes     uint64 `json:"packed_bytes"`
				Timing          string `json:"timing"`
				LookaheadFrames int    `json:"lookahead_frames"`
				Rounding        string `json:"rounding"`
				ResetPolicy     string `json:"reset_policy"`
			} `json:"tracks"`
			Joins []struct {
				Left  string `json:"left"`
				Right string `json:"right"`
				Kind  string `json:"kind"`
			} `json:"joins"`
			Measures []struct {
				Name     string `json:"name"`
				Op       string `json:"op"`
				Track    string `json:"track"`
				WordIndex int   `json:"word_index"`
				Lane     int    `json:"lane"`
				FlatID   int    `json:"flat_id"`
				Unit     string `json:"unit"`
				Rounding string `json:"rounding"`
				Selector struct {
					Band  *uint64 `json:"band"`
					Field string  `json:"field"`
					TileX *uint64 `json:"tile_x"`
					TileY *uint64 `json:"tile_y"`
				} `json:"selector"`
			} `json:"measures"`
			Maxima struct {
				MaxEvents      uint64 `json:"max_events"`
				MaxBytes       uint64 `json:"max_bytes"`
				PackedBytes    uint64 `json:"packed_bytes"`
				DeadlineMS     uint64 `json:"deadline_ms"`
				WordBytes      int    `json:"word_bytes"`
				MaxWindowWords int    `json:"max_window_words"`
			} `json:"maxima"`
			Finality struct {
				PreviewRevocable bool   `json:"preview_revocable"`
				Final            string `json:"final"`
				DeadlineMS       uint64 `json:"deadline_ms"`
				Recording        bool   `json:"recording"`
			} `json:"finality"`
			BackendSupport struct {
				Supported   []string `json:"supported"`
				Unsupported []string `json:"unsupported"`
			} `json:"backend_support"`
		} `json:"million8"`
	}
	if err := json.Unmarshal([]byte(explainJSONRaw), &explained); err != nil {
		t.Fatalf("explain -json invalid JSON: %v\n%s", err, explainJSONRaw)
	}
	if explained.ABI != "fari.conversation/2" || len(explained.InterfaceDigest) != 64 {
		t.Fatalf("unexpected explain header: abi=%q digest=%q", explained.ABI, explained.InterfaceDigest)
	}
	if !slices.Equal(explained.Million8.RequiredDomains, []int{0, 1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("required_domains = %v, want [0..7]", explained.Million8.RequiredDomains)
	}
	if len(explained.Million8.Tracks) != 8 || len(explained.Million8.Joins) != 2 || len(explained.Million8.Measures) != 8 {
		t.Fatalf("unexpected counts: tracks=%d joins=%d measures=%d",
			len(explained.Million8.Tracks), len(explained.Million8.Joins), len(explained.Million8.Measures))
	}
	for _, tr := range explained.Million8.Tracks {
		if len(tr.SchemaDigest) != 64 || len(tr.BundleDigest) != 64 || tr.WordBytes != 20 || tr.PackedBytes == 0 || tr.Rounding == "" || tr.Timing == "" || tr.ResetPolicy == "" {
			t.Fatalf("incomplete track explain entry: %+v", tr)
		}
	}
	if explained.Million8.Maxima.MaxEvents != 8 || explained.Million8.Maxima.MaxBytes != 16384 || explained.Million8.Maxima.PackedBytes != 8440 || explained.Million8.Maxima.DeadlineMS != 2000 || explained.Million8.Maxima.WordBytes != 20 || explained.Million8.Maxima.MaxWindowWords != 144 {
		t.Fatalf("unexpected maxima: %+v", explained.Million8.Maxima)
	}
	if !explained.Million8.Finality.PreviewRevocable || explained.Million8.Finality.Final == "" || explained.Million8.Finality.DeadlineMS != 2000 {
		t.Fatalf("unexpected finality: %+v", explained.Million8.Finality)
	}
	if !slices.Equal(explained.Million8.BackendSupport.Supported, []string{"go", "erlang"}) || !slices.Contains(explained.Million8.BackendSupport.Unsupported, "js") {
		t.Fatalf("unexpected backend_support: %+v", explained.Million8.BackendSupport)
	}
	foundDelta := false
	for _, m := range explained.Million8.Measures {
		if m.Name == "delta" {
			foundDelta = true
			if m.WordIndex != 72 || m.Lane != 7 || m.FlatID != 583 || m.Unit != "level_code" || m.Rounding != "half_up" || m.Selector.Field != "motion" || m.Selector.TileX == nil || *m.Selector.TileX != 8 || m.Selector.TileY == nil || *m.Selector.TileY != 4 {
				t.Fatalf("unexpected delta measure explain: %+v", m)
			}
		}
	}
	if !foundDelta {
		t.Fatalf("missing delta measure in explain -json")
	}

	// 4. interface
	ifaceRaw, err := captureCommandStdout(t, []string{"interface", "-module", "example.com/av_check", avPath})
	if err != nil {
		t.Fatalf("faric interface failed: %v", err)
	}
	var iface struct {
		ABI             string `json:"abi"`
		Module          string `json:"module"`
		InterfaceDigest string `json:"interface_digest"`
	}
	if err := json.Unmarshal([]byte(ifaceRaw), &iface); err != nil {
		t.Fatalf("faric interface invalid JSON: %v", err)
	}
	if iface.ABI != "fari.conversation/2" || iface.InterfaceDigest != explained.InterfaceDigest {
		t.Fatalf("interface mismatch: %+v vs digest %s", iface, explained.InterfaceDigest)
	}

	// 5. go & erlang codegen
	goOut, err := captureCommandStdout(t, []string{"go", avPath})
	if err != nil {
		t.Fatalf("faric go failed: %v", err)
	}
	for _, want := range []string{"package main", "func Open8(", "runtime.Replay8", "func Answer(", "func NextTurn("} {
		if !strings.Contains(goOut, want) {
			t.Fatalf("faric go missing %q", want)
		}
	}
	goPkgOut, err := captureCommandStdout(t, []string{"go", "-package", "avcheck", avPath})
	if err != nil || !strings.Contains(goPkgOut, "package avcheck") {
		t.Fatalf("faric go -package failed: %v", err)
	}
	erlOut, err := captureCommandStdout(t, []string{"erlang", avPath})
	if err != nil {
		t.Fatalf("faric erlang failed: %v", err)
	}
	if !strings.Contains(erlOut, "-module('fari_actors').") || !strings.Contains(erlOut, "source_sha256()") {
		t.Fatalf("unexpected faric erlang output")
	}

	// 6. standalone build & run across yes / no / abstain Replay8 traces
	bin := standaloneCompiler(t)
	wireAbs, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	builtBin := filepath.Join(dir, "av_check_bin")
	buildCmd := exec.Command(bin, "build", "-o", builtBin, avPath)
	buildCmd.Env = append(os.Environ(), "FARI_WIRE="+wireAbs, "GOWORK=off", "GOPROXY=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("faric build failed: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name        string
		trace       []byte
		wantReply   string
	}{
		{
			name:      "yes",
			trace:     buildAVCheckReplay8Trace(t, "moving", 75, 100, 150000, 350000, 700000),
			wantReply: `"Status":"final","Verdict":"yes"`,
		},
		{
			name:      "no",
			trace:     buildAVCheckReplay8Trace(t, "still", 75, 100, 150000, 350000, 700000),
			wantReply: `"Status":"final","Verdict":"no"`,
		},
		{
			name:      "abstain_rails",
			trace:     buildAVCheckReplay8Trace(t, "moving", 75, 600, 150000, 350000, 700000),
			wantReply: `"Status":"abstain","Verdict":"abstain"`,
		},
	} {
		cmd := exec.Command(builtBin)
		cmd.Stdin = bytes.NewReader(tc.trace)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("built binary (%s) failed: %v\n%s", tc.name, err, out)
		}
		if !bytes.Contains(out, []byte(tc.wantReply)) {
			t.Fatalf("built binary (%s) missing %q in:\n%s", tc.name, tc.wantReply, out)
		}
	}

	runCmd := exec.Command(bin, "run", avPath)
	runCmd.Env = append(os.Environ(), "FARI_WIRE="+wireAbs, "GOWORK=off", "GOPROXY=off")
	runCmd.Stdin = bytes.NewReader(buildAVCheckReplay8Trace(t, "moving", 75, 100, 150000, 350000, 700000))
	runOut, err := runCmd.CombinedOutput()
	if err != nil || !bytes.Contains(runOut, []byte(`"Status":"final","Verdict":"yes"`)) {
		t.Fatalf("faric run failed: %v\n%s", err, runOut)
	}
}

func TestMillion8WordToolsAppCLI(t *testing.T) {
	wtPath := filepath.Join("..", "..", "fari5app", "examples", "word_tools.fari")
	dir := t.TempDir()

	// 1. Gated without -experimental-app.
	if _, err := captureCommandStdout(t, []string{"check", wtPath}); err == nil {
		t.Fatalf("expected faric check on application without -experimental-app to fail")
	}

	// 2. check & fmt
	checkOut, err := captureCommandStdout(t, []string{"check", "-experimental-app", wtPath})
	if err != nil || !strings.Contains(checkOut, "OK") {
		t.Fatalf("faric check -experimental-app failed: %v %q", err, checkOut)
	}
	fmtOut1, err := captureCommandStdout(t, []string{"fmt", "-experimental-app", wtPath})
	if err != nil {
		t.Fatalf("faric fmt -experimental-app failed: %v", err)
	}
	fmtFile := filepath.Join(dir, "word_tools.fmt.fari")
	if err := os.WriteFile(fmtFile, []byte(fmtOut1), 0o600); err != nil {
		t.Fatal(err)
	}
	fmtOut2, err := captureCommandStdout(t, []string{"fmt", "-experimental-app", fmtFile})
	if err != nil || fmtOut1 != fmtOut2 {
		t.Fatalf("app fmt idempotency failed: err=%v equal=%t", err, fmtOut1 == fmtOut2)
	}

	// 3. explain (text & -json)
	explainText, err := captureCommandStdout(t, []string{"explain", "-experimental-app", wtPath})
	if err != nil {
		t.Fatalf("app explain failed: %v", err)
	}
	for _, want := range []string{"abi: fari.application/2", "uses_million8: true", "AudioCausal1:", "Raw:", "backend_support:"} {
		if !strings.Contains(explainText, want) {
			t.Fatalf("app explain text missing %q:\n%s", want, explainText)
		}
	}

	explainJSONRaw, err := captureCommandStdout(t, []string{"explain", "-experimental-app", "-json", wtPath})
	if err != nil {
		t.Fatalf("app explain -json failed: %v", err)
	}
	var explained struct {
		ABI             string   `json:"abi"`
		InterfaceDigest string   `json:"interface_digest"`
		Million8Schemas []string `json:"million8_schemas"`
		Work            struct {
			UsesMillion8 bool `json:"uses_million8"`
		} `json:"work"`
		Million8 struct {
			UsesMillion8 bool `json:"uses_million8"`
			WordBytes    int  `json:"word_bytes"`
			MaxID        int  `json:"max_id"`
			Schemas      []struct {
				ID           string `json:"id"`
				SchemaDigest string `json:"schema_digest"`
				BundleDigest string `json:"bundle_digest"`
			} `json:"schemas"`
			BackendSupport struct {
				Supported   []string `json:"supported"`
				Unsupported []string `json:"unsupported"`
			} `json:"backend_support"`
		} `json:"million8"`
	}
	if err := json.Unmarshal([]byte(explainJSONRaw), &explained); err != nil {
		t.Fatalf("app explain -json invalid JSON: %v", err)
	}
	if explained.ABI != "fari.application/2" || !explained.Work.UsesMillion8 || !explained.Million8.UsesMillion8 {
		t.Fatalf("unexpected app explain header: %+v", explained)
	}
	if !slices.Equal(explained.Million8Schemas, []string{"AudioCausal1", "Raw"}) || len(explained.Million8.Schemas) != 2 {
		t.Fatalf("unexpected million8 schemas: %v / %+v", explained.Million8Schemas, explained.Million8.Schemas)
	}
	if !slices.Contains(explained.Million8.BackendSupport.Supported, "go_app") || !slices.Contains(explained.Million8.BackendSupport.Unsupported, "erlang_otp") {
		t.Fatalf("unexpected app backend_support: %+v", explained.Million8.BackendSupport)
	}

	// 4. interface
	ifaceRaw, err := captureCommandStdout(t, []string{"interface", "-experimental-app", "-module", "example.com/word_tools", wtPath})
	if err != nil {
		t.Fatalf("app interface failed: %v", err)
	}
	var iface struct {
		ABI             string `json:"abi"`
		InterfaceDigest string `json:"interface_digest"`
	}
	if err := json.Unmarshal([]byte(ifaceRaw), &iface); err != nil {
		t.Fatalf("app interface invalid JSON: %v", err)
	}
	if iface.ABI != "fari.application/2" || iface.InterfaceDigest != explained.InterfaceDigest {
		t.Fatalf("app interface mismatch: %+v vs %s", iface, explained.InterfaceDigest)
	}

	// 5. app -profile go (emit + compile/run via go test)
	outGo := filepath.Join(dir, "word_tools_gen.go")
	if _, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", "go", "-o", outGo, wtPath}); err != nil {
		t.Fatalf("faric app -profile go failed: %v", err)
	}
	goSrc, err := os.ReadFile(outGo)
	if err != nil || !bytes.Contains(goSrc, []byte("func Example(")) {
		t.Fatalf("emitted Go invalid: err=%v", err)
	}
	modDir := filepath.Join(dir, "mod")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/wtcheck\n\ngo 1.24.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "word_tools_gen.go"), goSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "word_tools_gen_test.go"), []byte("package word_tools\n\nimport \"testing\"\n\nfunc TestGeneratedWordTools(t *testing.T) {\n\tw := Example()\n\tgot := RoundtripWord(w)\n\tif !got.Ok || got.Val != w {\n\t\tt.Fatalf(\"unexpected roundtrip result: %+v vs %+v\", got, w)\n\t}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	goTestCmd := exec.Command("go", "test", "-mod=readonly", "-count=1", ".")
	goTestCmd.Dir = modDir
	goTestCmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := goTestCmd.CombinedOutput(); err != nil {
		t.Fatalf("go test on emitted word_tools Go failed: %v\n%s", err, out)
	}

	// 6. Fail closed with F5-TARGET on unsupported profiles (with and without -o) and write no partial output.
	for _, tc := range []struct {
		prof string
		ext  string
	}{
		{prof: "js", ext: ".mjs"},
		{prof: "python", ext: ".py"},
		{prof: "otp", ext: ".erl"},
	} {
		if _, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", tc.prof, wtPath}); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
			t.Fatalf("profile %q (stdout) expected F5-TARGET error, got: %v", tc.prof, err)
		}
		badOut := filepath.Join(dir, "out_"+tc.prof+tc.ext)
		_, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", tc.prof, "-o", badOut, wtPath})
		if err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
			t.Fatalf("profile %q (-o) expected F5-TARGET error, got: %v", tc.prof, err)
		}
		if _, statErr := os.Stat(badOut); !os.IsNotExist(statErr) {
			t.Fatalf("profile %q left partial output %s", tc.prof, badOut)
		}
	}
	for _, prof := range []string{"ui", "swift"} {
		if _, err := captureCommandStdout(t, []string{"app", "-experimental-app", "-profile", prof, wtPath}); err == nil || (!strings.Contains(err.Error(), "F5-SCOPE") && !strings.Contains(err.Error(), "F5-TARGET")) {
			t.Fatalf("profile %q expected F5-SCOPE or F5-TARGET fail-closed error, got: %v", prof, err)
		}
	}
}
