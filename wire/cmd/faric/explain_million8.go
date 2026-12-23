package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

type million8BackendSupport struct {
	Supported   []string `json:"supported"`
	Unsupported []string `json:"unsupported"`
}

type million8ExplainTrack struct {
	ID              string `json:"id"`
	Source          string `json:"source"`
	Clock           string `json:"clock"`
	Domain          int    `json:"domain"`
	Schema          string `json:"schema"`
	SchemaDigest    string `json:"schema_digest"`
	BundleDigest    string `json:"bundle_digest,omitempty"`
	Count           uint64 `json:"count"`
	MinWords        int    `json:"min_words"`
	MaxWords        int    `json:"max_words"`
	WordBytes       int    `json:"word_bytes"`
	PackedBytes     uint64 `json:"packed_bytes"`
	MaxBytes        uint64 `json:"max_bytes,omitempty"`
	Timing          string `json:"timing"`
	LookaheadFrames int    `json:"lookahead_frames"`
	Rounding        string `json:"rounding"`
	ResetPolicy     string `json:"reset_policy,omitempty"`
}

type million8ExplainMapping struct {
	Clock      string `json:"clock"`
	MaxErrorMS uint64 `json:"max_error_ms"`
}

type million8ExplainJoin struct {
	Left  string `json:"left"`
	Right string `json:"right"`
	Kind  string `json:"kind"`
}

type million8ExplainSelector struct {
	Band  *uint64 `json:"band,omitempty"`
	Field string  `json:"field,omitempty"`
	TileX *uint64 `json:"tile_x,omitempty"`
	TileY *uint64 `json:"tile_y,omitempty"`
}

type million8ExplainMeasure struct {
	Name       string                  `json:"name"`
	Op         string                  `json:"op"`
	Track      string                  `json:"track"`
	Index      uint64                  `json:"index"`
	Selector   million8ExplainSelector `json:"selector"`
	WordIndex  int                     `json:"word_index"`
	Lane       int                     `json:"lane"`
	FlatID     int                     `json:"flat_id,omitempty"`
	Component  int                     `json:"component,omitempty"`
	ResultKind string                  `json:"result_kind"`
	Unit       string                  `json:"unit"`
	Rounding   string                  `json:"rounding"`
	Lower      uint64                  `json:"lower"`
	Upper      uint64                  `json:"upper"`
	MaxBytes   uint64                  `json:"max_bytes,omitempty"`
}

type million8ExplainMaxima struct {
	MaxEvents      uint64 `json:"max_events"`
	MaxBytes       uint64 `json:"max_bytes"`
	PackedBytes    uint64 `json:"packed_bytes"`
	DeadlineMS     uint64 `json:"deadline_ms"`
	WordBytes      int    `json:"word_bytes"`
	MaxWindowWords int    `json:"max_window_words"`
}

type million8ExplainFinality struct {
	PreviewRevocable bool   `json:"preview_revocable"`
	Final            string `json:"final"`
	DeadlineMS       uint64 `json:"deadline_ms"`
	Recording        bool   `json:"recording"`
}

type million8ConversationExplain struct {
	Catalog         string                   `json:"catalog"`
	CatalogProfile  string                   `json:"catalog_profile"`
	Clock           string                   `json:"clock"`
	Audience        string                   `json:"audience"`
	RequiredDomains []int                    `json:"required_domains"`
	Tracks          []million8ExplainTrack   `json:"tracks"`
	Mappings        []million8ExplainMapping `json:"mappings,omitempty"`
	Joins           []million8ExplainJoin    `json:"joins,omitempty"`
	Measures        []million8ExplainMeasure `json:"measures"`
	Maxima          million8ExplainMaxima    `json:"maxima"`
	Finality        million8ExplainFinality  `json:"finality"`
	BackendSupport  million8BackendSupport   `json:"backend_support"`
}

type conversationExplainJSON struct {
	spec.ExplainReport
	ABI      string                       `json:"abi"`
	Million8 *million8ConversationExplain `json:"million8"`
}

var (
	convSupportedBackends   = []string{"go", "erlang"}
	convUnsupportedBackends = []string{"rust", "js", "python", "wasm", "cabi", "swift", "web", "css", "table", "score", "game", "canvas", "animation"}
	appSupportedBackends    = []string{"go_app", "go_lib", "test_runner"}
	appUnsupportedBackends  = []string{"js_esm", "python", "erlang_otp", "web_ui", "swift_ui"}
)

func buildMillion8ConversationExplain(p *fari5.Program) *million8ConversationExplain {
	c := p.Contract()
	obs := c.Observations
	cat, _ := million8cat.LookupCatalog(obs.Catalog)
	catProfile := million8cat.Profile
	if cat != nil && cat.Profile != "" {
		catProfile = cat.Profile
	}

	domainSeen := make(map[int]bool, len(obs.Tracks))
	domains := make([]int, 0, len(obs.Tracks))
	trackMap := make(map[string]million8cat.Schema, len(obs.Tracks))
	tracks := make([]million8ExplainTrack, 0, len(obs.Tracks))
	var packedBytes uint64

	for _, t := range obs.Tracks {
		if !domainSeen[t.Domain] {
			domainSeen[t.Domain] = true
			domains = append(domains, t.Domain)
		}
		tb := uint64(million8cat.WordBytes) * uint64(t.MaxWords) * t.Count
		packedBytes += tb
		var bundleDigest, rounding, resetPolicy string
		if s, ok := million8cat.LookupSchema(t.Schema); ok && s != nil {
			bundleDigest = s.BundleDigest
			rounding = string(s.Rounding)
			resetPolicy = s.ResetPolicy
			trackMap[t.ID] = *s
		}
		if rounding == "" {
			rounding = string(million8cat.RoundingNone)
		}
		tracks = append(tracks, million8ExplainTrack{
			ID:              t.ID,
			Source:          t.Source,
			Clock:           t.Clock,
			Domain:          t.Domain,
			Schema:          t.Schema,
			SchemaDigest:    t.SchemaDigest,
			BundleDigest:    bundleDigest,
			Count:           t.Count,
			MinWords:        t.MinWords,
			MaxWords:        t.MaxWords,
			WordBytes:       million8cat.WordBytes,
			PackedBytes:     tb,
			MaxBytes:        t.MaxBytes,
			Timing:          t.Timing,
			LookaheadFrames: t.LookaheadFrames,
			Rounding:        rounding,
			ResetPolicy:     resetPolicy,
		})
	}
	slices.Sort(domains)

	mappings := make([]million8ExplainMapping, 0, len(c.Mappings))
	for _, m := range c.Mappings {
		mappings = append(mappings, million8ExplainMapping{Clock: m.Clock, MaxErrorMS: m.MaxErrorMS})
	}

	joins := make([]million8ExplainJoin, 0, len(obs.Joins))
	for _, j := range obs.Joins {
		joins = append(joins, million8ExplainJoin{Left: j.Left, Right: j.Right, Kind: j.Kind})
	}

	measures := make([]million8ExplainMeasure, 0, len(obs.Measures))
	for _, m := range obs.Measures {
		rounding := string(million8cat.RoundingNone)
		if s, ok := trackMap[m.Track]; ok {
			if s.Rounding != "" {
				rounding = string(s.Rounding)
			}
			switch m.Op {
			case "feature":
				if _, fspec, err := million8cat.ResolveFeature(&s, m.Field); err == nil && fspec.Rounding != "" {
					rounding = string(fspec.Rounding)
				}
			case "tile":
				if _, _, _, fspec, err := million8cat.ResolveTile(&s, m.TileX, m.TileY, m.Field); err == nil && fspec.Rounding != "" {
					rounding = string(fspec.Rounding)
				}
			}
		}
		var sel million8ExplainSelector
		switch m.Op {
		case "band_bin":
			b := m.Band
			sel.Band = &b
		case "feature":
			sel.Field = m.Field
		case "tile":
			x, y := m.TileX, m.TileY
			sel.TileX = &x
			sel.TileY = &y
			sel.Field = m.Field
		}
		measures = append(measures, million8ExplainMeasure{
			Name:       m.Name,
			Op:         m.Op,
			Track:      m.Track,
			Index:      m.Index,
			Selector:   sel,
			WordIndex:  m.WordIndex,
			Lane:       m.Lane,
			FlatID:     m.FlatID,
			Component:  m.Component,
			ResultKind: m.ResultKind,
			Unit:       m.Unit,
			Rounding:   rounding,
			Lower:      m.Lower,
			Upper:      m.Upper,
			MaxBytes:   m.MaxBytes,
		})
	}

	return &million8ConversationExplain{
		Catalog:         obs.Catalog,
		CatalogProfile:  catProfile,
		Clock:           c.Clock,
		Audience:        c.Audience,
		RequiredDomains: domains,
		Tracks:          tracks,
		Mappings:        mappings,
		Joins:           joins,
		Measures:        measures,
		Maxima: million8ExplainMaxima{
			MaxEvents:      c.Events,
			MaxBytes:       c.Bytes,
			PackedBytes:    packedBytes,
			DeadlineMS:     c.DeadlineMS,
			WordBytes:      million8cat.WordBytes,
			MaxWindowWords: million8cat.MaxWindowWords,
		},
		Finality: million8ExplainFinality{
			PreviewRevocable: true,
			Final:            "once after all watermarks and settled work",
			DeadlineMS:       c.DeadlineMS,
			Recording:        c.Recording,
		},
		BackendSupport: million8BackendSupport{
			Supported:   slices.Clone(convSupportedBackends),
			Unsupported: slices.Clone(convUnsupportedBackends),
		},
	}
}

func enrichMillion8ConversationExplain(p *fari5.Program, rep *spec.ExplainReport) {
	if p == nil || rep == nil || !p.Contract().IsMillion8() {
		return
	}
	if rep.Dimensions == nil {
		rep.Dimensions = make(map[string]string)
	}
	m8 := buildMillion8ConversationExplain(p)
	domainStrs := make([]string, len(m8.RequiredDomains))
	for i, d := range m8.RequiredDomains {
		domainStrs[i] = strconv.Itoa(d)
	}
	rep.Dimensions["required_domains"] = strings.Join(domainStrs, ",")
	rep.Dimensions["finality"] = fmt.Sprintf("preview=revocable; final=%s; deadline_ms=%d; recording=%t", m8.Finality.Final, m8.Finality.DeadlineMS, m8.Finality.Recording)
	rep.Dimensions["backend_support"] = fmt.Sprintf("supported=%s unsupported=%s", strings.Join(m8.BackendSupport.Supported, ","), strings.Join(m8.BackendSupport.Unsupported, ","))
	for _, t := range m8.Tracks {
		rep.Dimensions["pin."+t.ID] = fmt.Sprintf("schema=%s schema_digest=%s bundle_digest=%s rounding=%s reset_policy=%s", t.Schema, t.SchemaDigest, t.BundleDigest, t.Rounding, t.ResetPolicy)
	}
	for _, m := range m8.Measures {
		rep.Dimensions["rounding."+m.Name] = fmt.Sprintf("unit=%s rounding=%s", m.Unit, m.Rounding)
	}
}

func formatMillion8ConversationExplainJSON(p *fari5.Program, rep spec.ExplainReport) ([]byte, error) {
	enrichMillion8ConversationExplain(p, &rep)
	payload := conversationExplainJSON{
		ExplainReport: rep,
		ABI:           p.Contract().ABI(),
		Million8:      buildMillion8ConversationExplain(p),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

type appMillion8SchemaPin struct {
	ID              string `json:"id"`
	Domain          int    `json:"domain"`
	Family          string `json:"family"`
	SchemaDigest    string `json:"schema_digest"`
	BundleDigest    string `json:"bundle_digest"`
	MinWords        int    `json:"min_words"`
	MaxWords        int    `json:"max_words"`
	Timing          string `json:"timing"`
	LookaheadFrames int    `json:"lookahead_frames"`
	Rounding        string `json:"rounding"`
}

type appMillion8Explain struct {
	UsesMillion8   bool                   `json:"uses_million8"`
	WordBytes      int                    `json:"word_bytes"`
	MaxID          uint32                 `json:"max_id"`
	Schemas        []appMillion8SchemaPin `json:"schemas,omitempty"`
	BackendSupport million8BackendSupport `json:"backend_support"`
}

type appExplainJSON struct {
	*ir.ExplainReport
	Million8 *appMillion8Explain `json:"million8,omitempty"`
}

func buildAppMillion8Explain(rep *ir.ExplainReport) *appMillion8Explain {
	if rep == nil || !rep.Work.UsesMillion8 {
		return nil
	}
	schemas := make([]appMillion8SchemaPin, 0, len(rep.Million8Schemas))
	for _, id := range rep.Million8Schemas {
		s, ok := million8cat.LookupSchema(id)
		if !ok || s == nil {
			continue
		}
		schemas = append(schemas, appMillion8SchemaPin{
			ID:              s.ID,
			Domain:          s.Domain,
			Family:          s.Family,
			SchemaDigest:    s.SchemaDigest,
			BundleDigest:    s.BundleDigest,
			MinWords:        s.MinWords,
			MaxWords:        s.MaxWords,
			Timing:          string(s.Timing),
			LookaheadFrames: s.LookaheadFrames,
			Rounding:        string(s.Rounding),
		})
	}
	return &appMillion8Explain{
		UsesMillion8: true,
		WordBytes:    million8cat.WordBytes,
		MaxID:        million8cat.MaxID,
		Schemas:      schemas,
		BackendSupport: million8BackendSupport{
			Supported:   slices.Clone(appSupportedBackends),
			Unsupported: slices.Clone(appUnsupportedBackends),
		},
	}
}

func formatMillion8AppExplainJSON(rep *ir.ExplainReport) ([]byte, error) {
	payload := appExplainJSON{
		ExplainReport: rep,
		Million8:      buildAppMillion8Explain(rep),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
