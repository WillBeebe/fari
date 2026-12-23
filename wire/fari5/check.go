package fari5

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/bits"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/media/modality"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	"github.com/WillBeebe/fari/wire/internal/canonical"
	"github.com/WillBeebe/fari/wire/million8cat"
)

var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var modelID = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
var layout = regexp.MustCompile(`^(PCM|Video|Image|Utf8)<([0-9]+),([0-9]+)(?:,([0-9]+|gray8))?>$`)

func number(s string, hi uint64) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil && n <= hi
}

func addUint64(a, b uint64) (uint64, bool) {
	sum, carry := bits.Add64(a, b, 0)
	return sum, carry == 0
}

func mulUint64(a, b uint64) (uint64, bool) {
	hi, lo := bits.Mul64(a, b)
	return lo, hi == 0
}

func track(l line, audience string) (plan.Track, error) {
	var t plan.Track
	if !l.matches("track _ _ count _ from _ clock _ read _") || l.fields[10] != audience {
		return t, l.fail("AUTH", "expected track name type count n from source clock id read %s", audience)
	}
	v := l.fields
	t.ID, t.Source, t.Clock = v[1], v[6], v[8]
	if !ident.MatchString(t.ID) || !ident.MatchString(t.Source) || !ident.MatchString(t.Clock) {
		return t, l.fail("TRACK", "expected lowercase track, source and clock identifiers")
	}
	n, ok := number(v[4], 4096)
	if !ok || n == 0 {
		return t, l.fail("BOUND", "track count must be 1..4096")
	}
	t.Count = n
	if strings.HasPrefix(v[2], "Obs<") {
		return t, l.fail("M8-SCHEMA", "Obs<...> tracks require 'observations million8 catena8_v1' immediately after window")
	}
	m := layout.FindStringSubmatch(v[2])
	if m == nil {
		return t, l.fail("TYPE", "expected PCM, Image, Video or Utf8 with a concrete layout")
	}
	a, aok := number(m[2], 192000)
	b, bok := number(m[3], 65536)
	if aok && bok {
		switch m[1] {
		case "PCM":
			frames, ok := number(m[4], 65536)
			if ok && frames > 0 && a > 0 && (b == 1 || b == 2) {
				t.Kind, t.Rate, t.Channels, t.Frames = modality.Audio, a, b, frames
				return t, nil
			}
		case "Image", "Video":
			if a > 0 && a <= 16384 && b > 0 && b <= 16384 && m[4] == "gray8" {
				t.Kind, t.Width, t.Height = modality.Image, a, b
				if m[1] == "Video" {
					t.Kind = modality.Video
				}
				return t, nil
			}
		case "Utf8":
			if a == 0 && b > 0 && b <= 4096 && m[4] == "" {
				t.Kind, t.TextBytes = modality.Text, b
				return t, nil
			}
		}
	}
	return t, l.fail("TYPE", "unsupported layout %s", v[2])
}

func measure(l line, tracks map[string]plan.Track) (plan.Measure, error) {
	var m plan.Measure
	if !l.matches("measure _ = _ _ _") && !l.matches("measure _ = distance _ _ _") && !l.matches("measure _ = level _ _ model _ budget _") {
		return m, l.fail("TYPE", "expected a bounded measurement and a track index")
	}
	v := l.fields
	m.Name, m.Op, m.Track = v[1], v[3], v[4]
	if !ident.MatchString(m.Name) {
		return m, l.fail("TYPE", "invalid measurement name")
	}
	t, ok := tracks[m.Track]
	if !ok {
		return m, l.fail("TRACK", "unknown track %q", m.Track)
	}
	m.Index, ok = number(v[5], t.Count-1)
	if !ok {
		return m, l.fail("BOUND", "measurement index outside track count")
	}
	switch m.Op {
	case "amplitude":
		if t.Kind == modality.Audio {
			return m, nil
		}
	case "text":
		if t.Kind == modality.Text {
			return m, nil
		}
	case "brightness":
		if t.Kind == modality.Image || t.Kind == modality.Video {
			return m, nil
		}
	case "distance":
		if len(v) == 7 {
			ref := tracks[v[6]]
			if t.Kind == modality.Video && ref.Kind == modality.Image && ref.Count == 1 && ref.Width == t.Width && ref.Height == t.Height {
				m.Reference = ref.ID
				return m, nil
			}
		}
	case "level":
		if len(v) == 10 && t.Count == 1 && (t.Kind == modality.Image || t.Kind == modality.Video) && modelID.MatchString(v[7]) {
			m.Model = v[7]
			m.Budget, ok = number(v[9], 1<<32)
			if !ok || m.Budget == 0 {
				return m, l.fail("BOUND", "level requires a positive cost limit")
			}
			return m, nil
		}
	}
	return m, l.fail("TYPE", "invalid %s projection on %s", m.Op, m.Track)
}

func obsTrack(l line, audience string, cat *million8cat.Catalog) (plan.ObsTrack, error) {
	var t plan.ObsTrack
	if !l.matches("track _ _ count _ from _ clock _ read _") || l.fields[10] != audience {
		return t, l.fail("AUTH", "expected track name Obs<schema[,max_bytes]> count n from source clock id read %s", audience)
	}
	v := l.fields
	t.ID, t.Source, t.Clock = v[1], v[6], v[8]
	if !ident.MatchString(t.ID) || !ident.MatchString(t.Source) || !ident.MatchString(t.Clock) {
		return t, l.fail("TRACK", "expected lowercase track, source and clock identifiers")
	}
	n, ok := number(v[4], 4096)
	if !ok || n == 0 {
		return t, l.fail("M8-BOUND", "track count must be 1..4096")
	}
	t.Count = n
	rawLayout := v[2]
	if !strings.HasPrefix(rawLayout, "Obs<") || !strings.HasSuffix(rawLayout, ">") {
		return t, l.fail("M8-TYPE", "million8 tracks must use Obs<SCHEMA[,MAX_BYTES]>, got %s", rawLayout)
	}
	inner := rawLayout[len("Obs<") : len(rawLayout)-1]
	parts := strings.Split(inner, ",")
	if len(parts) < 1 || len(parts) > 2 || parts[0] == "" {
		return t, l.fail("M8-SCHEMA", "invalid Obs layout %s", rawLayout)
	}
	schema, ok := cat.Schemas[parts[0]]
	if !ok {
		return t, l.fail("M8-SCHEMA", "unknown million8 schema %q", parts[0])
	}
	t.Schema = schema.ID
	t.SchemaDigest = schema.SchemaDigest
	t.Domain = schema.Domain
	t.Timing = string(schema.Timing)
	t.LookaheadFrames = schema.LookaheadFrames
	if schema.TextSchema {
		if len(parts) != 2 {
			return t, l.fail("M8-BOUND", "text schema %s requires MAX_BYTES in 1..%d", schema.ID, million8cat.MaxTextWindowTokens)
		}
		maxBytes, ok := number(parts[1], million8cat.MaxTextWindowTokens)
		if !ok || maxBytes == 0 {
			return t, l.fail("M8-BOUND", "text schema %s MAX_BYTES must be 1..%d", schema.ID, million8cat.MaxTextWindowTokens)
		}
		maxWords, err := million8cat.PaddedWindowWords(int(maxBytes))
		if err != nil {
			return t, l.fail("M8-BOUND", "%v", err)
		}
		t.MinWords = 1
		t.MaxWords = maxWords
		t.MaxBytes = maxBytes
	} else {
		if len(parts) != 1 {
			return t, l.fail("M8-TYPE", "non-text schema %s forbids MAX_BYTES", schema.ID)
		}
		t.MinWords = schema.MinWords
		t.MaxWords = schema.MaxWords
		t.MaxBytes = 0
	}
	return t, nil
}

func obsMeasure(l line, tracks map[string]plan.ObsTrack, cat *million8cat.Catalog) (plan.ObsMeasure, error) {
	var m plan.ObsMeasure
	v := l.fields
	if len(v) < 6 || v[2] != "=" {
		return m, l.fail("M8-TYPE", "expected a bounded million8 measurement")
	}
	m.Name, m.Op, m.Track = v[1], v[3], v[4]
	if !ident.MatchString(m.Name) {
		return m, l.fail("M8-TYPE", "invalid measurement name")
	}
	switch m.Op {
	case "text", "route_text":
		if !l.matches("measure _ = _ _ _") {
			return m, l.fail("M8-TYPE", "expected measure name = %s track index", m.Op)
		}
	case "band_bin":
		if !l.matches("measure _ = band_bin _ _ _") {
			return m, l.fail("M8-TYPE", "expected measure name = band_bin track index band")
		}
	case "feature":
		if !l.matches("measure _ = feature _ _ _") {
			return m, l.fail("M8-TYPE", "expected measure name = feature track index field")
		}
	case "tile":
		if !l.matches("measure _ = tile _ _ _ _ _") {
			return m, l.fail("M8-TYPE", "expected measure name = tile track index x y field")
		}
	default:
		return m, l.fail("M8-TYPE", "unsupported million8 measurement %q", m.Op)
	}
	t, ok := tracks[m.Track]
	if !ok {
		return m, l.fail("TRACK", "unknown track %q", m.Track)
	}
	s, ok := cat.Schemas[t.Schema]
	if !ok {
		return m, l.fail("M8-SCHEMA", "unknown million8 schema %q", t.Schema)
	}
	switch m.Op {
	case "text":
		if t.Schema != million8cat.SchemaDialogueBytes1 && t.Schema != million8cat.SchemaCaptionsBytes1 {
			return m, l.fail("M8-TYPE", "text requires DialogueBytes1 or CaptionsBytes1, got %s", t.Schema)
		}
	case "route_text":
		if t.Schema != million8cat.SchemaRoutingBytes1 {
			return m, l.fail("M8-TYPE", "route_text requires RoutingBytes1, got %s", t.Schema)
		}
	case "band_bin":
		if s.Family != "spectral" || s.BandCount != 24 || s.MinWords != 1 || s.MaxWords != 1 {
			return m, l.fail("M8-TYPE", "band_bin requires a 24-band spectral schema, got %s", t.Schema)
		}
	case "feature":
		if !s.FixedWords || s.MinWords != 1 || s.MaxWords != 1 || len(s.Features) == 0 {
			return m, l.fail("M8-TYPE", "feature requires a 1-word feature schema, got %s", t.Schema)
		}
	case "tile":
		if s.Family != "tiles" || s.GridCols != 16 || s.GridRows != 9 || s.MinWords != million8cat.MaxWindowWords || s.MaxWords != million8cat.MaxWindowWords || len(s.Features) == 0 {
			return m, l.fail("M8-TYPE", "tile requires a 16x9 tile schema, got %s", t.Schema)
		}
	}
	idx, ok := number(v[5], t.Count-1)
	if !ok {
		return m, l.fail("M8-INDEX", "measurement index %q outside track %s count %d", v[5], t.ID, t.Count)
	}
	m.Index = idx
	switch m.Op {
	case "text", "route_text":
		m.ResultKind = string(million8cat.ResultText)
		m.Unit = "utf8"
		m.MaxBytes = t.MaxBytes
		return m, nil
	case "band_bin":
		band, ok := number(v[6], uint64(s.BandCount-1))
		if !ok {
			return m, l.fail("M8-INDEX", "spectral band %q outside 0..%d", v[6], s.BandCount-1)
		}
		lane, _, err := million8cat.ResolveBandBin(s, band)
		if err != nil {
			return m, l.fail("M8-INDEX", "%v", err)
		}
		m.Band = band
		m.Lane = lane
		m.Component = int(band % 3)
		m.ResultKind = string(million8cat.ResultBandBin)
		m.Unit = string(million8cat.ResultBandBin)
		m.Lower = 0
		m.Upper = 99
		return m, nil
	case "feature":
		lane, fspec, err := million8cat.ResolveFeature(s, v[6])
		if err != nil {
			return m, l.fail("M8-INDEX", "unknown feature %q on %s", v[6], t.Schema)
		}
		m.Field = fspec.Name
		m.Lane = lane
		m.ResultKind = string(million8cat.ResultLevelCode)
		m.Unit = fspec.Unit
		m.Lower = fspec.Lower
		m.Upper = fspec.Upper
		return m, nil
	case "tile":
		x, xok := number(v[6], uint64(s.GridCols-1))
		y, yok := number(v[7], uint64(s.GridRows-1))
		if !xok || !yok {
			return m, l.fail("M8-INDEX", "tile (%s,%s) outside %dx%d grid", v[6], v[7], s.GridCols, s.GridRows)
		}
		wordIdx, lane, flatID, fspec, err := million8cat.ResolveTile(s, x, y, v[8])
		if err != nil {
			return m, l.fail("M8-INDEX", "unknown tile feature %q on %s", v[8], t.Schema)
		}
		m.Field = fspec.Name
		m.TileX = x
		m.TileY = y
		m.WordIndex = wordIdx
		m.Lane = lane
		m.FlatID = flatID
		m.ResultKind = string(million8cat.ResultLevelCode)
		m.Unit = fspec.Unit
		m.Lower = fspec.Lower
		m.Upper = fspec.Upper
		return m, nil
	}
	return m, l.fail("M8-TYPE", "invalid %s projection on %s", m.Op, m.Track)
}

func (f *File) contract() (plan.Contract, error) {
	c := plan.Contract{Name: f.header.fields[2]}
	if !ident.MatchString(c.Name) {
		return c, f.header.fail("SYNTAX", "invalid conversation name")
	}
	if len(f.declarations) == 0 || !f.declarations[0].matches("window _ audience _ events _ bytes _ deadline _ _") {
		return c, f.header.fail("BOUND", "declare a window with clock, audience, events, bytes and deadline")
	}
	w := f.declarations[0]
	v := w.fields
	c.Clock, c.Audience = v[1], v[3]
	if !ident.MatchString(c.Clock) || !ident.MatchString(c.Audience) {
		return c, w.fail("SYNTAX", "invalid window clock or audience")
	}
	if v[10] != "ms" {
		return c, w.fail("UNIT", "expected deadline in ms")
	}
	var ok bool
	if c.Events, ok = number(v[5], 4096); !ok || c.Events == 0 {
		return c, w.fail("BOUND", "expected 1..4096 retained events")
	}
	if c.Bytes, ok = number(v[7], 1<<32); !ok || c.Bytes == 0 {
		return c, w.fail("BOUND", "expected 1..4294967296 retained bytes")
	}
	if c.DeadlineMS, ok = number(v[9], 86400000); !ok || c.DeadlineMS == 0 {
		return c, w.fail("BOUND", "deadline must be 1..86400000 ms")
	}

	start := 1
	var obsCat *million8cat.Catalog
	if len(f.declarations) > 1 && f.declarations[1].fields[0] == "observations" {
		ol := f.declarations[1]
		if !ol.matches("observations million8 _") {
			return c, ol.fail("M8-SCHEMA", "expected observations million8 <catalog>")
		}
		cat, ok := million8cat.LookupCatalog(ol.fields[2])
		if !ok {
			return c, ol.fail("M8-SCHEMA", "unknown million8 catalog %q", ol.fields[2])
		}
		obsCat = cat
		c.Observations = &plan.ObservationPlan{
			Catalog:  cat.ID,
			Tracks:   []plan.ObsTrack{},
			Joins:    []plan.ObsJoin{},
			Measures: []plan.ObsMeasure{},
		}
		start = 2
	}

	tracks := map[string]plan.Track{}
	obsTracks := map[string]plan.ObsTrack{}
	sources := map[string]bool{}
	origins := map[string]line{}
	clocks := map[string]bool{c.Clock: true}
	mapped := map[string]bool{}
	used := map[string]bool{}
	joined := map[string]bool{}
	names := map[string]bool{}
	levels := map[string]bool{}
	var events, charge uint64
	var preview, final bool
	for _, l := range f.declarations[start:] {
		v = l.fields
		if final {
			return c, l.fail("FINAL", "final is the last declaration and can occur only once")
		}
		switch v[0] {
		case "observations":
			return c, l.fail("M8-SCHEMA", "observations must appear at most once immediately after window")
		case "track":
			if c.IsMillion8() {
				t, err := obsTrack(l, c.Audience, obsCat)
				if err != nil {
					return c, err
				}
				if _, exists := obsTracks[t.ID]; exists || len(obsTracks) >= 64 {
					return c, l.fail("TRACK", "duplicate track or more than 64 tracks")
				}
				if sources[t.Source] {
					return c, l.fail("TRACK", "source %s already bound to another track", t.Source)
				}
				nextEvents, okE := addUint64(events, t.Count)
				perObs, okP := mulUint64(uint64(million8cat.WordBytes), uint64(t.MaxWords))
				trackBytes, okB := mulUint64(perObs, t.Count)
				nextCharge, okC := addUint64(charge, trackBytes)
				if !okE || !okP || !okB || !okC {
					return c, l.fail("M8-BOUND", "observation track budget overflow")
				}
				sources[t.Source] = true
				obsTracks[t.ID], origins[t.ID], clocks[t.Clock] = t, l, true
				events, charge = nextEvents, nextCharge
				c.Observations.Tracks = append(c.Observations.Tracks, t)
				continue
			}
			t, err := track(l, c.Audience)
			if err != nil {
				return c, err
			}
			if _, exists := tracks[t.ID]; exists || len(tracks) >= 64 {
				return c, l.fail("TRACK", "duplicate track or more than 64 tracks")
			}
			if sources[t.Source] {
				return c, l.fail("TRACK", "source %s already bound to another track", t.Source)
			}
			sources[t.Source] = true
			tracks[t.ID], origins[t.ID], clocks[t.Clock] = t, l, true
			events += t.Count
			charge += t.Count * (t.Width*t.Height + 2*t.Frames*t.Channels + t.TextBytes)
			c.Tracks = append(c.Tracks, t)
		case "map":
			if !l.matches("map _ to _ error _ _") || v[3] != c.Clock || v[1] == c.Clock || !clocks[v[1]] || mapped[v[1]] {
				return c, l.fail("CLOCK", "expected one mapping per declared foreign clock to %s", c.Clock)
			}
			if v[6] != "ms" {
				return c, l.fail("UNIT", "expected maximum mapping error in ms")
			}
			limit, ok := number(v[5], c.DeadlineMS)
			if !ok {
				return c, l.fail("BOUND", "mapping error exceeds deadline")
			}
			mapped[v[1]] = true
			c.Mappings = append(c.Mappings, plan.Mapping{Clock: v[1], MaxErrorMS: limit})
		case "join":
			if c.IsMillion8() {
				if !l.matches("join _ to _ parent") && !l.matches("join _ to _ unique") {
					return c, l.fail("M8-JOIN", "expected join left to right parent or unique")
				}
				kind := v[4]
				if v[1] == v[3] || joined[v[1]] || joined[v[3]] {
					return c, l.fail("M8-JOIN", "expected disjoint pairs in joins")
				}
				left, lok := obsTracks[v[1]]
				right, rok := obsTracks[v[3]]
				if !lok || !rok || left.Count == 0 || left.Count != right.Count || left.Count > 64 {
					return c, l.fail("M8-JOIN", "join requires two declared tracks with equal counts up to 64")
				}
				if kind == "parent" && !million8cat.ValidParentJoin(left.Schema, right.Schema) {
					return c, l.fail("M8-JOIN", "parent join %s (%s) to %s (%s) is not permitted", left.ID, left.Schema, right.ID, right.Schema)
				}
				joined[v[1]], joined[v[3]] = true, true
				c.Observations.Joins = append(c.Observations.Joins, plan.ObsJoin{Left: v[1], Right: v[3], Kind: kind})
				continue
			}
			if !l.matches("join _ to _ unique") || v[1] == v[3] || joined[v[1]] || joined[v[3]] {
				return c, l.fail("JOIN", "expected disjoint pairs joined by unique overlap")
			}
			left, right := tracks[v[1]], tracks[v[3]]
			if left.Count == 0 || left.Count != right.Count || left.Count > 64 {
				return c, l.fail("JOIN", "join requires two declared tracks with equal counts up to 64")
			}
			joined[v[1]], joined[v[3]] = true, true
			c.Joins = append(c.Joins, plan.Join{Left: v[1], Right: v[3]})
		case "measure":
			if c.IsMillion8() {
				m, err := obsMeasure(l, obsTracks, obsCat)
				if err != nil {
					return c, err
				}
				if names[m.Name] || len(names) >= 64 {
					return c, l.fail("M8-TYPE", "duplicate measurement or more than 64 measurements")
				}
				names[m.Name], used[m.Track] = true, true
				c.Observations.Measures = append(c.Observations.Measures, m)
				continue
			}
			m, err := measure(l, tracks)
			if err != nil {
				return c, err
			}
			if names[m.Name] || len(names) >= 64 {
				return c, l.fail("TYPE", "duplicate measurement or more than 64 measurements")
			}
			if m.Op == "level" {
				key := fmt.Sprintf("%s/%d", m.Track, m.Index)
				if levels[key] {
					return c, l.fail("EFFECT", "duplicate perception request")
				}
				levels[key] = true
			}
			names[m.Name], used[m.Track], used[m.Reference] = true, true, true
			c.Measures = append(c.Measures, m)
		case "record":
			if !l.matches("record _") || v[1] != c.Audience || c.Recording {
				return c, l.fail("AUTH", "recording requires the window audience exactly once")
			}
			c.Recording = true
		case "preview":
			if preview || !l.matches("preview answer") {
				return c, l.fail("FINAL", "expected one revocable preview answer")
			}
			preview = true
		case "final":
			if !preview || !l.matches("final answer after all") {
				return c, l.fail("FINAL", "final answer requires all watermarks and settled work")
			}
			final = true
		default:
			return c, l.fail("SYNTAX", "unexpected second window")
		}
	}
	if !final {
		return c, f.header.fail("FINAL", "missing final answer after all")
	}
	if c.IsMillion8() {
		if len(obsTracks) < 2 || len(names) == 0 {
			return c, f.header.fail("TRACK", "a conversation needs at least two tracks and a measurement")
		}
		if events > c.Events || charge > c.Bytes {
			return c, w.fail("M8-BOUND", "observation tracks require %d events and %d packed bytes", events, charge)
		}
		for _, t := range c.Observations.Tracks {
			if t.Clock != c.Clock && !mapped[t.Clock] {
				return c, origins[t.ID].fail("CLOCK", "missing mapping from %s to %s", t.Clock, c.Clock)
			}
			if !used[t.ID] && !joined[t.ID] {
				return c, origins[t.ID].fail("TRACK", "track has no measurement or join")
			}
		}
		return c, nil
	}
	if len(tracks) < 2 || len(names) == 0 {
		return c, f.header.fail("TRACK", "a conversation needs at least two tracks and a measurement")
	}
	if events > c.Events || charge > c.Bytes {
		return c, w.fail("BOUND", "track layouts require %d events and %d bytes", events, charge)
	}
	for _, t := range c.Tracks {
		if t.Clock != c.Clock && !mapped[t.Clock] {
			return c, origins[t.ID].fail("CLOCK", "missing mapping from %s to %s", t.Clock, c.Clock)
		}
		if !used[t.ID] && !joined[t.ID] {
			return c, origins[t.ID].fail("TRACK", "track has no measurement or join")
		}
	}
	return c, nil
}

// Program is an immutable checked conversation. All entry points use the
// same contract and rechecked transition. There is no unchecked plan loader.
type Program struct {
	contract               plan.Contract
	module                 *spec.ModuleIR
	raw, canonical, public string
}

func Compile(src []byte, name string) (*Program, error) {
	return CompileCached(src, name, nil)
}

// CompileCached reuses only the closed actor. Always validate the complete
// host contract, including edits that leave the actor body unchanged.
func CompileCached(src []byte, name string, cache *core.DeclInterfaceCache) (*Program, error) {
	f, err := Parse(src, name)
	if err != nil {
		return nil, err
	}
	c, err := f.contract()
	if err != nil {
		return nil, err
	}
	mod, err := f.lower(c, cache)
	if err != nil {
		return nil, err
	}
	normalized := sha256.Sum256(canonical.Text(src))
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	prefix := "fari/conversation/v1\x00"
	if c.IsMillion8() {
		prefix = "fari/conversation/v2\x00"
	}
	pin := sha256.Sum256(append([]byte(prefix), data...))
	return &Program{contract: c, module: mod, raw: f.source.SHA256, canonical: hex.EncodeToString(normalized[:]), public: hex.EncodeToString(pin[:])}, nil
}

// Contract returns the checked requirements without sharing mutable data.
func (p *Program) Contract() plan.Contract { return p.contract.Clone() }

func (p *Program) Explain() spec.ExplainReport {
	c := p.contract
	r := spec.ExplainReport{
		Module: c.Name, SourceDigest: p.raw, InterfaceDigest: p.public, ProofCount: len(p.module.Proofs),
		Dimensions:       map[string]string{"edition": "5", "canonical_sha256": p.canonical, "clock": c.Clock, "audience": c.Audience},
		CostContributors: map[string]string{"max_events": fmt.Sprint(c.Events), "max_bytes": fmt.Sprint(c.Bytes), "deadline_ms": fmt.Sprint(c.DeadlineMS)},
		InferredEffects:  map[string]string{"host": "verify sources, formats, audience grants, epochs, signed sequence, mappings, watermarks and revocation", "final": "once after all watermarks and settled work"},
	}
	if c.IsMillion8() {
		r.Dimensions["abi"] = c.ABI()
		r.Dimensions["observations"] = "million8 " + c.Observations.Catalog
		r.Dimensions["catalog"] = c.Observations.Catalog
		var packedBytes uint64
		for _, t := range c.Observations.Tracks {
			tb := uint64(million8cat.WordBytes) * uint64(t.MaxWords) * t.Count
			packedBytes += tb
			r.Dimensions["track."+t.ID] = fmt.Sprintf(
				"%s domain=%d count=%d words=%d..%d packed_bytes=%d from=%s clock=%s timing=%s lookahead=%d schema_digest=%s",
				obsTrackType(t), t.Domain, t.Count, t.MinWords, t.MaxWords, tb, t.Source, t.Clock, t.Timing, t.LookaheadFrames, t.SchemaDigest,
			)
		}
		r.CostContributors["packed_bytes"] = fmt.Sprint(packedBytes)
		for _, m := range c.Mappings {
			r.Dimensions["map."+m.Clock] = fmt.Sprintf("to %s error <= %d ms", c.Clock, m.MaxErrorMS)
		}
		for _, j := range c.Observations.Joins {
			r.Dimensions["join."+j.Left] = fmt.Sprintf("%s join with %s", j.Kind, j.Right)
		}
		if c.Recording {
			r.InferredEffects["record"] = "host grant required on every source"
		}
		for _, m := range c.Observations.Measures {
			r.Dimensions["measure."+m.Name] = explainObsMeasure(m)
		}
		return r
	}
	for _, t := range c.Tracks {
		r.Dimensions["track."+t.ID] = fmt.Sprintf("%s count %d from %s clock %s", trackType(t), t.Count, t.Source, t.Clock)
	}
	for _, m := range c.Mappings {
		r.Dimensions["map."+m.Clock] = fmt.Sprintf("to %s error <= %d ms", c.Clock, m.MaxErrorMS)
	}
	for _, j := range c.Joins {
		r.Dimensions["join."+j.Left] = "unique overlap with " + j.Right
	}
	if c.Recording {
		r.InferredEffects["record"] = "host grant required on every source"
	}
	for _, m := range c.Measures {
		r.Dimensions["measure."+m.Name] = strings.TrimSpace(fmt.Sprintf("%s %s %d %s", m.Op, m.Track, m.Index, m.Reference))
		if m.Op == "level" {
			r.InferredEffects["measure."+m.Name] = fmt.Sprintf("level %s budget %d", m.Model, m.Budget)
		}
	}
	return r
}

func trackType(t plan.Track) string {
	switch t.Kind {
	case modality.Audio:
		return fmt.Sprintf("PCM<%d,%d,%d>", t.Rate, t.Channels, t.Frames)
	case modality.Video:
		return fmt.Sprintf("Video<%d,%d,gray8>", t.Width, t.Height)
	case modality.Image:
		return fmt.Sprintf("Image<%d,%d,gray8>", t.Width, t.Height)
	default:
		return fmt.Sprintf("Utf8<0,%d>", t.TextBytes)
	}
}

func obsTrackType(t plan.ObsTrack) string {
	if t.MaxBytes > 0 {
		return fmt.Sprintf("Obs<%s,%d>", t.Schema, t.MaxBytes)
	}
	return fmt.Sprintf("Obs<%s>", t.Schema)
}

func explainObsMeasure(m plan.ObsMeasure) string {
	switch m.Op {
	case "text", "route_text":
		return fmt.Sprintf("%s %s %d result=%s unit=%s max_bytes=%d", m.Op, m.Track, m.Index, m.ResultKind, m.Unit, m.MaxBytes)
	case "band_bin":
		return fmt.Sprintf("band_bin %s %d band=%d word=%d lane=%d component=%d result=%s unit=%s range=%d..%d", m.Track, m.Index, m.Band, m.WordIndex, m.Lane, m.Component, m.ResultKind, m.Unit, m.Lower, m.Upper)
	case "feature":
		return fmt.Sprintf("feature %s %d field=%s word=%d lane=%d result=%s unit=%s range=%d..%d", m.Track, m.Index, m.Field, m.WordIndex, m.Lane, m.ResultKind, m.Unit, m.Lower, m.Upper)
	case "tile":
		return fmt.Sprintf("tile %s %d tile=(%d,%d) field=%s word=%d lane=%d flat_id=%d result=%s unit=%s range=%d..%d", m.Track, m.Index, m.TileX, m.TileY, m.Field, m.WordIndex, m.Lane, m.FlatID, m.ResultKind, m.Unit, m.Lower, m.Upper)
	default:
		return fmt.Sprintf("%s %s %d result=%s unit=%s", m.Op, m.Track, m.Index, m.ResultKind, m.Unit)
	}
}
