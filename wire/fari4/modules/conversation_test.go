package modules

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari5"
)

const wantCaptionV1InterfaceDigest = "c21d7ca1997624e95fa46e0760310390f49ae814f730326bf5b0bf1bdb7b1b26"

func TestConversationPinsAndCache(t *testing.T) {
	const id = "example.org/media/caption"
	src, err := os.ReadFile("../../../examples/fari5/caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	p, err := fari5.Compile(src, id+".fari")
	if err != nil {
		t.Fatal(err)
	}
	iface, err := DescribeConversation(id, p)
	if err != nil {
		t.Fatal(err)
	}
	if iface.ABI != ConversationABIV1 || iface.Pin.Digest != wantCaptionV1InterfaceDigest {
		t.Fatalf("unexpected v1 caption descriptor: abi=%q digest=%q", iface.ABI, iface.Pin.Digest)
	}
	data, err := json.Marshal(iface)
	if err != nil {
		t.Fatal(err)
	}
	root := fstest.MapFS{id + ".json": {Data: data}, id + ".fari": {Data: src}}
	cache := core.NewDeclInterfaceCache()
	load := func() (*fari5.Program, error) { return LoadConversation(root, "example.org/client", iface.Pin, cache) }
	for range 2 {
		got, err := load()
		if err != nil || !reflect.DeepEqual(got.Explain(), p.Explain()) {
			t.Fatal("cold/warm mismatch", err)
		}
	}
	if cache.Stats().Hits == 0 {
		t.Fatal("missed warm cache")
	}
	for _, edit := range []struct {
		from, to string
		stable   bool
	}{
		{"One signed", "One verified", true}, {"128", "129", true},
		{"bytes 1024", "bytes 2048", false}, {"preview answer", "record reader\n    preview answer", false}, {"error 0", "error 1", false},
	} {
		code := bytes.Replace(src, []byte(edit.from), []byte(edit.to), 1)
		root[id+".fari"].Data = code
		got, err := load()
		if edit.stable {
			if err != nil || got.Explain().SourceDigest == iface.SourceDigest {
				t.Fatal(edit, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "changed conversation interface") {
			t.Fatal(edit, err)
		}
	}
	for _, bad := range []string{"missing", "cue"} {
		code := bytes.Replace(src, []byte("level >="), []byte(bad+" >="), 1)
		root[id+".fari"].Data = code
		_, cold := fari5.Compile(code, id+".fari")
		_, warm := load()
		if cold == nil || warm == nil || warm.Error() != cold.Error() {
			t.Fatal(cold, warm)
		}
	}
	root[id+".fari"].Data = src
	root[id+".json"].Data = bytes.Replace(data, []byte("reader"), []byte("public"), 1)
	if _, err := load(); err == nil {
		t.Fatal("accepted modified descriptor")
	}
}

func TestConversationV2PinsAndWarmCacheDrift(t *testing.T) {
	const id = "example.org/media/av_check"
	src, err := os.ReadFile("../../../examples/fari5/av_check.fari")
	if err != nil {
		t.Fatal(err)
	}
	p, err := fari5.Compile(src, id+".fari")
	if err != nil {
		t.Fatal(err)
	}
	iface, err := DescribeConversation(id, p)
	if err != nil {
		t.Fatal(err)
	}
	if iface.ABI != ConversationABIV2 || !iface.Contract.IsMillion8() {
		t.Fatalf("expected fari.conversation/2 descriptor, got abi=%q m8=%v", iface.ABI, iface.Contract.IsMillion8())
	}
	data, err := json.Marshal(iface)
	if err != nil {
		t.Fatal(err)
	}

	root := fstest.MapFS{id + ".json": {Data: data}, id + ".fari": {Data: src}}
	cache := core.NewDeclInterfaceCache()
	load := func() (*fari5.Program, error) { return LoadConversation(root, "example.org/client", iface.Pin, cache) }

	// Cold + warm cache load must agree on Explain & Contract.
	for range 2 {
		got, err := load()
		if err != nil || !reflect.DeepEqual(got.Explain(), p.Explain()) || !reflect.DeepEqual(got.Contract(), p.Contract()) {
			t.Fatalf("cold/warm v2 mismatch: err=%v", err)
		}
	}
	if cache.Stats().Hits == 0 {
		t.Fatal("expected warm DeclInterfaceCache hit for v2")
	}

	// Comment and body-only threshold edits keep the conversation interface pinned on warm cache.
	for _, tc := range []struct {
		name, from, to string
	}{
		{"comment", "Native 8-channel", "Verified 8-channel"},
		{"body_threshold", "rails > 500", "rails > 501"},
	} {
		t.Run("stable_"+tc.name, func(t *testing.T) {
			root[id+".fari"].Data = bytes.Replace(src, []byte(tc.from), []byte(tc.to), 1)
			got, err := load()
			if err != nil {
				t.Fatalf("%s unexpectedly failed: %v", tc.name, err)
			}
			if got.Explain().SourceDigest == iface.SourceDigest || got.Explain().InterfaceDigest != iface.Pin.Digest {
				t.Fatalf("%s digest mismatch: src=%s iface=%s", tc.name, got.Explain().SourceDigest, got.Explain().InterfaceDigest)
			}
		})
	}

	// Timing, lookahead, schema, lane, selector, join, and bound drift MUST be rejected
	// even when the lowered Fari 4 actor text hits the warm DeclInterfaceCache.
	// Reset root to untouched av_check.fari and re-warm cache for exact RawSourceDigest.
	root[id+".fari"].Data = src
	if _, err := load(); err != nil {
		t.Fatalf("rewarm failed: %v", err)
	}
	for _, tc := range []struct {
		name, from, to string
		expectCacheHit bool
	}{
		{"band_lane_drift", "band_bin sound 0 12", "band_bin sound 0 13", true},
		{"feature_lane_drift", "feature noise 0 near_rail", "feature noise 0 rms", true},
		{"tile_offset_drift", "tile frames 0 8 4 motion", "tile frames 0 9 4 motion", true},
		{"packed_byte_bound_drift", "bytes 16384", "bytes 8440", true},
		{"deadline_bound_drift", "deadline 2000 ms", "deadline 2500 ms", true},
		{"join_kind_drift", "join motion to frames parent", "join motion to frames unique", true},
		{"text_bound_drift", "Obs<DialogueBytes1,256>", "Obs<DialogueBytes1,255>", false},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			beforeHits := cache.Stats().Hits
			code := bytes.Replace(src, []byte(tc.from), []byte(tc.to), 1)
			if bytes.Equal(code, src) {
				t.Fatalf("failed to mutate fixture for %s", tc.name)
			}
			root[id+".fari"].Data = code
			_, err := load()
			if err == nil || !strings.Contains(err.Error(), "changed conversation interface") {
				t.Fatalf("%s: expected changed conversation interface error, got %v", tc.name, err)
			}
			if tc.expectCacheHit && cache.Stats().Hits <= beforeHits {
				t.Fatalf("%s: expected warm DeclInterfaceCache hit (before=%d, after=%d) to prove descriptor revalidation", tc.name, beforeHits, cache.Stats().Hits)
			}
		})
	}

	// Verify timing, lookahead, and schema drift on warm DeclInterfaceCache hits using a unique-joined v2 module.
	t.Run("reject_warm_timing_lookahead_schema_drift", func(t *testing.T) {
		const compatID = "example.org/media/compat_timing"
		compatSrc := []byte(`fari 5
export conversation compat_timing
    window pts audience reader events 2 bytes 2900 deadline 2000 ms
    observations million8 catena8_v1
    track spec Obs<AudioCausal1> count 1 from mic clock pts read reader
    track pic Obs<VideoTiles1> count 1 from cam clock pts read reader
    join spec to pic unique
    measure b0 = band_bin spec 0 12
    measure ed = tile pic 0 15 8 edge
    preview answer
    final answer after all
end

decision answer
    return if b0 >= 50 and ed >= 1000 then Yes else No
end
`)
		cp, err := fari5.Compile(compatSrc, compatID+".fari")
		if err != nil {
			t.Fatal(err)
		}
		cIface, err := DescribeConversation(compatID, cp)
		if err != nil {
			t.Fatal(err)
		}
		cData, _ := json.Marshal(cIface)
		cRoot := fstest.MapFS{
			compatID + ".json": {Data: cData},
			compatID + ".fari": {Data: compatSrc},
		}
		cCache := core.NewDeclInterfaceCache()
		if _, err := LoadConversation(cRoot, "example.org/client", cIface.Pin, cCache); err != nil {
			t.Fatal(err)
		}
		for _, mut := range []struct {
			name, from, to string
		}{
			{"audio_timing_lookahead_schema", "Obs<AudioCausal1>", "Obs<SpectralCenteredV1>"},
			{"video_schema", "Obs<VideoTiles1>", "Obs<PictureTilesV1>"},
		} {
			beforeHits := cCache.Stats().Hits
			cRoot[compatID+".fari"].Data = bytes.Replace(compatSrc, []byte(mut.from), []byte(mut.to), 1)
			_, err := LoadConversation(cRoot, "example.org/client", cIface.Pin, cCache)
			if err == nil || !strings.Contains(err.Error(), "changed conversation interface") {
				t.Fatalf("%s: expected changed conversation interface error, got %v", mut.name, err)
			}
			if cCache.Stats().Hits <= beforeHits {
				t.Fatalf("%s: expected warm DeclInterfaceCache hit (before=%d, after=%d)", mut.name, beforeHits, cCache.Stats().Hits)
			}
		}
	})

	// Tampered descriptor JSON (ABI spoofing, timing/lane/bound/schema tampering) MUST fail
	// both with original pin and even with a re-hashed forged pin.
	root[id+".fari"].Data = src
	rehashV2Pin := func(c planMutator) (Pin, []byte) {
		var tampered ConversationInterface
		if err := json.Unmarshal(data, &tampered); err != nil {
			t.Fatal(err)
		}
		c(&tampered)
		rawContract, _ := json.Marshal(tampered.Contract)
		sum := sha256.Sum256(append([]byte("fari/conversation/v2\x00"), rawContract...))
		tampered.Pin.Digest = hex.EncodeToString(sum[:])
		out, _ := json.Marshal(tampered)
		return tampered.Pin, out
	}

	for _, tc := range []struct {
		name   string
		mutate func(*ConversationInterface)
	}{
		{"wrong_abi_v1_on_v2", func(ci *ConversationInterface) { ci.ABI = ConversationABIV1 }},
		{"wrong_abi_v3", func(ci *ConversationInterface) { ci.ABI = "fari.conversation/3" }},
		{"tamper_timing", func(ci *ConversationInterface) { ci.Contract.Observations.Tracks[3].Timing = "centered" }},
		{"tamper_lookahead", func(ci *ConversationInterface) { ci.Contract.Observations.Tracks[3].LookaheadFrames = 1024 }},
		{"tamper_schema_digest", func(ci *ConversationInterface) { ci.Contract.Observations.Tracks[3].SchemaDigest = strings.Repeat("0", 64) }},
		{"tamper_lane", func(ci *ConversationInterface) { ci.Contract.Observations.Measures[3].Lane = 5 }},
		{"tamper_bound_max_bytes", func(ci *ConversationInterface) { ci.Contract.Observations.Tracks[0].MaxBytes = 255 }},
		{"tamper_word_index", func(ci *ConversationInterface) { ci.Contract.Observations.Measures[5].WordIndex = 71 }},
	} {
		t.Run("tamper_"+tc.name, func(t *testing.T) {
			var tampered ConversationInterface
			_ = json.Unmarshal(data, &tampered)
			tc.mutate(&tampered)
			rawTampered, _ := json.Marshal(tampered)
			root[id+".json"].Data = rawTampered
			if _, err := load(); err == nil {
				t.Fatalf("accepted un-rehashed tampered descriptor %s", tc.name)
			}
			forgedPin, forgedJSON := rehashV2Pin(tc.mutate)
			root[id+".json"].Data = forgedJSON
			if _, err := LoadConversation(root, "example.org/client", forgedPin, cache); err == nil {
				t.Fatalf("accepted forged tampered descriptor %s", tc.name)
			}
		})
	}

	// Cross-ABI substitution: v1 pin against v2 source, and v2 pin against v1 source.
	v1Src, err := os.ReadFile("../../../examples/fari5/caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	v1Prog, err := fari5.Compile(v1Src, "caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	v1Iface, err := DescribeConversation("example.org/media/caption", v1Prog)
	if err != nil {
		t.Fatal(err)
	}
	v1JSON, _ := json.Marshal(v1Iface)
	crossFS := fstest.MapFS{
		id + ".json":                        {Data: data},
		id + ".fari":                        {Data: v1Src},
		"example.org/media/caption.json":    {Data: v1JSON},
		"example.org/media/caption.fari":    {Data: src},
	}
	if _, err := LoadConversation(crossFS, "example.org/client", iface.Pin, core.NewDeclInterfaceCache()); err == nil {
		t.Fatal("accepted v1 source under v2 descriptor")
	}
	if _, err := LoadConversation(crossFS, "example.org/client", v1Iface.Pin, core.NewDeclInterfaceCache()); err == nil {
		t.Fatal("accepted v2 source under v1 descriptor")
	}
}

type planMutator func(*ConversationInterface)
