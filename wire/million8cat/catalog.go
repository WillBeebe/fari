package million8cat

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// ResultKind names the semantic projection type of a Million8 measurement.
type ResultKind string

const (
	ResultText      ResultKind = "text"
	ResultBandBin   ResultKind = "band_bin"
	ResultLevelCode ResultKind = "level_code"
	ResultUInt      ResultKind = "uint"
)

// TimingKind names the temporal alignment semantics of an observation schema.
type TimingKind string

const (
	TimingEvent    TimingKind = "event"
	TimingCausal   TimingKind = "causal"
	TimingCentered TimingKind = "centered"
	TimingFrame    TimingKind = "frame"
	TimingStill    TimingKind = "still"
)

// RoundingKind names the scalar quantization rounding rule of a schema or feature.
type RoundingKind string

const (
	RoundingNone     RoundingKind = "none"
	RoundingHalfEven RoundingKind = "half_even"
	RoundingHalfUp   RoundingKind = "half_up"
)

// Canonical schema IDs registered in catena8_v1.
const (
	SchemaRaw                = "Raw"
	SchemaDialogueBytes1     = "DialogueBytes1"
	SchemaRoutingBytes1      = "RoutingBytes1"
	SchemaCaptionsBytes1     = "CaptionsBytes1"
	SchemaAudioCausal1       = "AudioCausal1"
	SchemaNoiseCausal1       = "NoiseCausal1"
	SchemaVideoTiles1        = "VideoTiles1"
	SchemaMotion1            = "Motion1"
	SchemaStillTiles1        = "StillTiles1"
	SchemaSpectralCenteredV1 = "SpectralCenteredV1"
	SchemaPictureTilesV1     = "PictureTilesV1"
)

// FeatureSpec defines one named lane within a feature or tile schema.
type FeatureSpec struct {
	Name     string
	Lane     int
	Unit     string
	Lower    uint64
	Upper    uint64
	Rounding RoundingKind
}

// Schema describes one immutable Million8 observation schema in catena8_v1.
type Schema struct {
	ID              string
	Domain          int
	Family          string
	MinWords        int
	MaxWords        int
	FixedWords      bool
	TextSchema      bool
	GridCols        int
	GridRows        int
	BandCount       int
	Features        []FeatureSpec
	Timing          TimingKind
	Rounding        RoundingKind
	LookaheadFrames int
	ResetPolicy     string
	CanonicalJSON   string
	SchemaDigest    string
	BundleDigest    string
}

// Clone returns a deep copy of s, or nil if s is nil.
func (s *Schema) Clone() *Schema {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Features = slices.Clone(s.Features)
	return &cp
}

// Catalog groups an ordered set of immutable Million8 schemas.
type Catalog struct {
	ID      string
	Profile string
	Schemas map[string]*Schema
	Order   []string
}

// Clone returns a deep copy of c, or nil if c is nil.
func (c *Catalog) Clone() *Catalog {
	if c == nil {
		return nil
	}
	cp := &Catalog{
		ID:      c.ID,
		Profile: c.Profile,
		Schemas: make(map[string]*Schema, len(c.Schemas)),
		Order:   slices.Clone(c.Order),
	}
	for k, v := range c.Schemas {
		cp.Schemas[k] = v.Clone()
	}
	return cp
}

// Exact verbatim legacy schema JSON payloads (including terminal newline)
// copied from wire/spectral/spectral-v1.json and wire/picture/picture-v1.json.
const (
	legacySpectralV1JSON = "{\n" +
		"  \"schema\": \"cogitamus/spectral-24-million/v1\",\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"input\": \"stereo 44100 Hz float32\",\n" +
		"  \"padding_samples\": [1024, 1025],\n" +
		"  \"window\": \"2048-point symmetric Hann\",\n" +
		"  \"hop_samples\": 512,\n" +
		"  \"count\": \"floor(unpadded_stereo_frame_count/512) + 1\",\n" +
		"  \"spectrum\": \"mean of the two channel power spectra from a real FFT\",\n" +
		"  \"edges_hz\": \"26 geometrically spaced values from 780 to 12700 inclusive, subtract 700 from each\",\n" +
		"  \"bands\": \"24 overlapping triangular filters in ascending order, each built using 3 consecutive edges, normalized to unit sum over FFT bins\",\n" +
		"  \"relative_db\": \"10 log10 of each filtered power divided by max(1e-24, peak filtered power in the frame), with ratio clipped to [1e-6,1]\",\n" +
		"  \"positions\": \"ascending groups of 3 consecutive bands, lowest frequency first\",\n" +
		"  \"quantization\": \"for band j in a group, round ties to even after multiplying (dB + 60) by ((levels[j] - 1) / 60)\",\n" +
		"  \"levels\": [100, 100, 100],\n" +
		"  \"id\": \"10000 * first + 100 * second + third\",\n" +
		"  \"model\": \"none, describes input observations only\"\n" +
		"}\n"

	legacyPictureV1JSON = "{\n" +
		"  \"schema\": \"cogitamus/picture-tiles/v1\",\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"input\": \"1280x720, planar 8-bit YUV 4:2:0, limited-range BT.709, progressive\",\n" +
		"  \"state\": \"one chronological stream from its first decoded frame, with an independently agreed Cogitamus Base lesson and a reset on source change\",\n" +
		"  \"grid\": \"16 columns by 9 rows of 80x80 luma pixels, row-major, top left first\",\n" +
		"  \"sample\": \"20 by 20 per tile, both coordinates start at 2 and advance by 4 luma pixels\",\n" +
		"  \"lanes\": [\"shadow\", \"highlight\", \"edge\", \"flatness\", \"texture\", \"isolated detail\", \"chroma\", \"motion\"],\n" +
		"  \"units\": \"normalized local control values in [0,1], including Base forecasts, not pixel samples or probabilities\",\n" +
		"  \"quantization\": \"round to nearest integer after multiplying by 999999, with exact ties rounded up\",\n" +
		"  \"transport\": \"one complete frame is two ordered unreferenced say turns of 72 words each, 40 high-first nibbles per word, first tiles 0 through 71 then 72 through 143, verify both before delivery\",\n" +
		"  \"segment\": \"up to 64 complete frames, never split a frame across segments, agree on fresh call ID and start frame independently\"\n" +
		"}\n"
)

const (
	rawCanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"Raw\",\n" +
		"  \"domain\": -1,\n" +
		"  \"family\": \"raw\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 1,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"timing\": \"event\",\n" +
		"  \"rounding\": \"none\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"none\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	dialogueBytes1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"DialogueBytes1\",\n" +
		"  \"domain\": 0,\n" +
		"  \"family\": \"text\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 144,\n" +
		"  \"fixed_words\": false,\n" +
		"  \"text_schema\": true,\n" +
		"  \"byte_codec\": \"cogitamus-byte-codec/v1\",\n" +
		"  \"byte_codec_pin\": \"9cedcd456e6f5a64f041d2fd2b0cb8789a06f5ee222969ca37fe7a1bacefb612\",\n" +
		"  \"max_text_tokens\": 1151,\n" +
		"  \"timing\": \"event\",\n" +
		"  \"rounding\": \"none\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"reliable\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	routingBytes1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"RoutingBytes1\",\n" +
		"  \"domain\": 1,\n" +
		"  \"family\": \"text\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 144,\n" +
		"  \"fixed_words\": false,\n" +
		"  \"text_schema\": true,\n" +
		"  \"byte_codec\": \"cogitamus-byte-codec/v1\",\n" +
		"  \"byte_codec_pin\": \"9cedcd456e6f5a64f041d2fd2b0cb8789a06f5ee222969ca37fe7a1bacefb612\",\n" +
		"  \"max_text_tokens\": 1151,\n" +
		"  \"timing\": \"event\",\n" +
		"  \"rounding\": \"none\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"reliable\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	captionsBytes1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"CaptionsBytes1\",\n" +
		"  \"domain\": 2,\n" +
		"  \"family\": \"text\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 144,\n" +
		"  \"fixed_words\": false,\n" +
		"  \"text_schema\": true,\n" +
		"  \"byte_codec\": \"cogitamus-byte-codec/v1\",\n" +
		"  \"byte_codec_pin\": \"9cedcd456e6f5a64f041d2fd2b0cb8789a06f5ee222969ca37fe7a1bacefb612\",\n" +
		"  \"max_text_tokens\": 1151,\n" +
		"  \"timing\": \"event\",\n" +
		"  \"rounding\": \"none\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"cue_revision\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	audioCausal1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"AudioCausal1\",\n" +
		"  \"domain\": 3,\n" +
		"  \"family\": \"spectral\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 1,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"bands\": 24,\n" +
		"  \"levels\": [100, 100, 100],\n" +
		"  \"id\": \"10000 * first + 100 * second + third\",\n" +
		"  \"timing\": \"causal\",\n" +
		"  \"rounding\": \"half_even\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"sample_clock_gap\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	noiseCausal1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"NoiseCausal1\",\n" +
		"  \"domain\": 4,\n" +
		"  \"family\": \"noise\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 1,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"features\": [\"rms\", \"peak\", \"stereo_side\", \"first_diff\", \"second_diff\", \"sign_change\", \"near_rail\", \"quiet_floor\"],\n" +
		"  \"unit\": \"level_code\",\n" +
		"  \"range\": [0, 999999],\n" +
		"  \"timing\": \"causal\",\n" +
		"  \"rounding\": \"half_up\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"sample_clock_gap\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	videoTiles1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"VideoTiles1\",\n" +
		"  \"domain\": 5,\n" +
		"  \"family\": \"tiles\",\n" +
		"  \"min_words\": 144,\n" +
		"  \"max_words\": 144,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"grid\": {\"cols\": 16, \"rows\": 9},\n" +
		"  \"features\": [\"shadow\", \"highlight\", \"edge\", \"flatness\", \"texture\", \"isolated_detail\", \"chroma\", \"motion\"],\n" +
		"  \"unit\": \"level_code\",\n" +
		"  \"range\": [0, 999999],\n" +
		"  \"timing\": \"frame\",\n" +
		"  \"rounding\": \"half_up\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"source_change_or_scene_cut\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	motion1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"Motion1\",\n" +
		"  \"domain\": 6,\n" +
		"  \"family\": \"motion\",\n" +
		"  \"min_words\": 1,\n" +
		"  \"max_words\": 1,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"features\": [\"mean_luma\", \"luma_std2\", \"dark_fraction\", \"highlight_fraction\", \"mean_abs_diff\", \"moved_fraction\", \"positive_diff\", \"negative_diff\"],\n" +
		"  \"unit\": \"level_code\",\n" +
		"  \"range\": [0, 999999],\n" +
		"  \"timing\": \"frame\",\n" +
		"  \"rounding\": \"half_up\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"source_change_or_scene_cut\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"

	stillTiles1CanonicalJSON = "{\n" +
		"  \"profile\": \"fari/million8/v1\",\n" +
		"  \"catalog\": \"catena8_v1\",\n" +
		"  \"schema\": \"StillTiles1\",\n" +
		"  \"domain\": 7,\n" +
		"  \"family\": \"tiles\",\n" +
		"  \"min_words\": 144,\n" +
		"  \"max_words\": 144,\n" +
		"  \"fixed_words\": true,\n" +
		"  \"grid\": {\"cols\": 16, \"rows\": 9},\n" +
		"  \"features\": [\"shadow\", \"highlight\", \"edge\", \"flatness\", \"texture\", \"isolated_detail\", \"chroma\", \"motion\"],\n" +
		"  \"unit\": \"level_code\",\n" +
		"  \"range\": [0, 999999],\n" +
		"  \"timing\": \"still\",\n" +
		"  \"rounding\": \"half_up\",\n" +
		"  \"lookahead_frames\": 0,\n" +
		"  \"reset_policy\": \"fresh_per_image\",\n" +
		"  \"observation_only\": true\n" +
		"}\n"
)

var catena8Catalog *Catalog

func levelCodeFeatures(names ...string) []FeatureSpec {
	out := make([]FeatureSpec, len(names))
	for i, name := range names {
		out[i] = FeatureSpec{
			Name:     name,
			Lane:     i,
			Unit:     string(ResultLevelCode),
			Lower:    0,
			Upper:    MaxID,
			Rounding: RoundingHalfUp,
		}
	}
	return out
}

func finalizeSchema(s *Schema) *Schema {
	raw := sha256.Sum256([]byte(s.CanonicalJSON))
	s.SchemaDigest = hex.EncodeToString(raw[:])
	s.BundleDigest = bundleDigestFromRaw(raw)
	return s
}

func init() {
	tileFeatures := func() []FeatureSpec {
		return levelCodeFeatures(
			"shadow",
			"highlight",
			"edge",
			"flatness",
			"texture",
			"isolated_detail",
			"chroma",
			"motion",
		)
	}

	defs := []*Schema{
		finalizeSchema(&Schema{
			ID:            SchemaRaw,
			Domain:        -1,
			Family:        "raw",
			MinWords:      1,
			MaxWords:      1,
			FixedWords:    true,
			Timing:        TimingEvent,
			Rounding:      RoundingNone,
			ResetPolicy:   "none",
			CanonicalJSON: rawCanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:            SchemaDialogueBytes1,
			Domain:        0,
			Family:        "text",
			MinWords:      1,
			MaxWords:      MaxWindowWords,
			FixedWords:    false,
			TextSchema:    true,
			Timing:        TimingEvent,
			Rounding:      RoundingNone,
			ResetPolicy:   "reliable",
			CanonicalJSON: dialogueBytes1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:            SchemaRoutingBytes1,
			Domain:        1,
			Family:        "text",
			MinWords:      1,
			MaxWords:      MaxWindowWords,
			FixedWords:    false,
			TextSchema:    true,
			Timing:        TimingEvent,
			Rounding:      RoundingNone,
			ResetPolicy:   "reliable",
			CanonicalJSON: routingBytes1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:            SchemaCaptionsBytes1,
			Domain:        2,
			Family:        "text",
			MinWords:      1,
			MaxWords:      MaxWindowWords,
			FixedWords:    false,
			TextSchema:    true,
			Timing:        TimingEvent,
			Rounding:      RoundingNone,
			ResetPolicy:   "cue_revision",
			CanonicalJSON: captionsBytes1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaAudioCausal1,
			Domain:          3,
			Family:          "spectral",
			MinWords:        1,
			MaxWords:        1,
			FixedWords:      true,
			BandCount:       24,
			Timing:          TimingCausal,
			Rounding:        RoundingHalfEven,
			LookaheadFrames: 0,
			ResetPolicy:     "sample_clock_gap",
			CanonicalJSON:   audioCausal1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaNoiseCausal1,
			Domain:          4,
			Family:          "noise",
			MinWords:        1,
			MaxWords:        1,
			FixedWords:      true,
			Features:        levelCodeFeatures("rms", "peak", "stereo_side", "first_diff", "second_diff", "sign_change", "near_rail", "quiet_floor"),
			Timing:          TimingCausal,
			Rounding:        RoundingHalfUp,
			LookaheadFrames: 0,
			ResetPolicy:     "sample_clock_gap",
			CanonicalJSON:   noiseCausal1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaVideoTiles1,
			Domain:          5,
			Family:          "tiles",
			MinWords:        MaxWindowWords,
			MaxWords:        MaxWindowWords,
			FixedWords:      true,
			GridCols:        16,
			GridRows:        9,
			Features:        tileFeatures(),
			Timing:          TimingFrame,
			Rounding:        RoundingHalfUp,
			LookaheadFrames: 0,
			ResetPolicy:     "source_change_or_scene_cut",
			CanonicalJSON:   videoTiles1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaMotion1,
			Domain:          6,
			Family:          "motion",
			MinWords:        1,
			MaxWords:        1,
			FixedWords:      true,
			Features:        levelCodeFeatures("mean_luma", "luma_std2", "dark_fraction", "highlight_fraction", "mean_abs_diff", "moved_fraction", "positive_diff", "negative_diff"),
			Timing:          TimingFrame,
			Rounding:        RoundingHalfUp,
			LookaheadFrames: 0,
			ResetPolicy:     "source_change_or_scene_cut",
			CanonicalJSON:   motion1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaStillTiles1,
			Domain:          7,
			Family:          "tiles",
			MinWords:        MaxWindowWords,
			MaxWords:        MaxWindowWords,
			FixedWords:      true,
			GridCols:        16,
			GridRows:        9,
			Features:        tileFeatures(),
			Timing:          TimingStill,
			Rounding:        RoundingHalfUp,
			LookaheadFrames: 0,
			ResetPolicy:     "fresh_per_image",
			CanonicalJSON:   stillTiles1CanonicalJSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaSpectralCenteredV1,
			Domain:          3,
			Family:          "spectral",
			MinWords:        1,
			MaxWords:        1,
			FixedWords:      true,
			BandCount:       24,
			Timing:          TimingCentered,
			Rounding:        RoundingHalfEven,
			LookaheadFrames: 1024,
			ResetPolicy:     "sample_clock_gap",
			CanonicalJSON:   legacySpectralV1JSON,
		}),
		finalizeSchema(&Schema{
			ID:              SchemaPictureTilesV1,
			Domain:          5,
			Family:          "tiles",
			MinWords:        MaxWindowWords,
			MaxWords:        MaxWindowWords,
			FixedWords:      true,
			GridCols:        16,
			GridRows:        9,
			Features:        tileFeatures(),
			Timing:          TimingFrame,
			Rounding:        RoundingHalfUp,
			LookaheadFrames: 0,
			ResetPolicy:     "source_change",
			CanonicalJSON:   legacyPictureV1JSON,
		}),
	}

	schemas := make(map[string]*Schema, len(defs))
	order := make([]string, 0, len(defs))
	for _, s := range defs {
		schemas[s.ID] = s
		order = append(order, s.ID)
	}
	catena8Catalog = &Catalog{
		ID:      CatalogID,
		Profile: Profile,
		Schemas: schemas,
		Order:   order,
	}
}

// LookupCatalog returns a detached clone of the named Million8 catalog.
func LookupCatalog(id string) (*Catalog, bool) {
	if id != CatalogID {
		return nil, false
	}
	return catena8Catalog.Clone(), true
}

// LookupSchema returns a detached clone of the named schema in catena8_v1.
func LookupSchema(id string) (*Schema, bool) {
	s, ok := catena8Catalog.Schemas[id]
	if !ok {
		return nil, false
	}
	return s.Clone(), true
}

// ValidParentJoin reports whether leftSchema may declare a directed parent join
// onto rightSchema. Only (NoiseCausal1 -> AudioCausal1) and
// (Motion1 -> VideoTiles1) are permitted.
func ValidParentJoin(leftSchema, rightSchema string) bool {
	return (leftSchema == SchemaNoiseCausal1 && rightSchema == SchemaAudioCausal1) ||
		(leftSchema == SchemaMotion1 && rightSchema == SchemaVideoTiles1)
}
