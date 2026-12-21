package fari5

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/media/modality"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	"github.com/WillBeebe/fari/wire/internal/canonical"
)

var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var modelID = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
var layout = regexp.MustCompile(`^(PCM|Video|Image|Utf8)<([0-9]+),([0-9]+)(?:,([0-9]+|gray8))?>$`)

func number(s string, hi uint64) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil && n <= hi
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

	tracks := map[string]plan.Track{}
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
	for _, l := range f.declarations[1:] {
		v = l.fields
		if final {
			return c, l.fail("FINAL", "final is the last declaration and can occur only once")
		}
		switch v[0] {
		case "track":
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
	pin := sha256.Sum256(append([]byte("fari/conversation/v1\x00"), data...))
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
