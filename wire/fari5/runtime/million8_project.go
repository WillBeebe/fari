package runtime

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func validateObsMeasure(m ObsMeasure, schema *million8cat.Schema) error {
	switch m.Op {
	case "text":
		if schema.ID != million8cat.SchemaDialogueBytes1 && schema.ID != million8cat.SchemaCaptionsBytes1 {
			return fmt.Errorf("op %q invalid for schema %q", m.Op, schema.ID)
		}
		if m.Field != "" && m.Field != "text" {
			return fmt.Errorf("op %q unsupported field %q", m.Op, m.Field)
		}
		if m.ResultKind != "" && m.ResultKind != string(million8cat.ResultText) {
			return fmt.Errorf("op %q incompatible result_kind %q", m.Op, m.ResultKind)
		}
		return nil
	case "route_text":
		if schema.ID != million8cat.SchemaRoutingBytes1 {
			return fmt.Errorf("op %q requires %s, got %q", m.Op, million8cat.SchemaRoutingBytes1, schema.ID)
		}
		if m.Field != "" && m.Field != "route" {
			return fmt.Errorf("op %q unsupported field %q", m.Op, m.Field)
		}
		if m.ResultKind != "" && m.ResultKind != string(million8cat.ResultText) {
			return fmt.Errorf("op %q incompatible result_kind %q", m.Op, m.ResultKind)
		}
		return nil
	case "band_bin":
		if _, _, err := million8cat.ResolveBandBin(schema, m.Band); err != nil {
			return err
		}
		if m.ResultKind != "" && m.ResultKind != string(million8cat.ResultBandBin) {
			return fmt.Errorf("op %q incompatible result_kind %q", m.Op, m.ResultKind)
		}
		return nil
	case "feature":
		if _, _, err := million8cat.ResolveFeature(schema, m.Field); err != nil {
			return err
		}
		if m.ResultKind != "" && m.ResultKind != string(million8cat.ResultLevelCode) {
			return fmt.Errorf("op %q incompatible result_kind %q", m.Op, m.ResultKind)
		}
		return nil
	case "tile":
		if _, _, _, _, err := million8cat.ResolveTile(schema, m.TileX, m.TileY, m.Field); err != nil {
			return err
		}
		if m.ResultKind != "" && m.ResultKind != string(million8cat.ResultLevelCode) {
			return fmt.Errorf("op %q incompatible result_kind %q", m.Op, m.ResultKind)
		}
		return nil
	default:
		return fmt.Errorf("unsupported op %q", m.Op)
	}
}

// project8 maps retained Million8 observations into plan.Event Values using only
// deterministic presentation order and declared joins, independent of arrival
// or goroutine scheduling order.
func project8(c Contract, winClock media.Clock, evidence []obsEntry, out []Value) bool {
	if !c.IsMillion8() {
		return false
	}
	plan := c.Observations
	if len(out) != len(plan.Measures) {
		return false
	}

	byTrack := make(map[string][]int, len(plan.Tracks))
	trackByID := make(map[string]ObsTrack, len(plan.Tracks))
	for _, t := range plan.Tracks {
		trackByID[t.ID] = t
	}
	for i, e := range evidence {
		byTrack[e.track] = append(byTrack[e.track], i)
	}

	parentLeft := make(map[string]bool)
	for _, j := range plan.Joins {
		if j.Kind == "parent" {
			parentLeft[j.Left] = true
		}
	}

	for _, t := range plan.Tracks {
		rows := byTrack[t.ID]
		if uint64(len(rows)) != t.Count {
			return false
		}
		if t.Schema == million8cat.SchemaCaptionsBytes1 {
			// Distinct CueIDs are allowed at the same interval; (Interval.Start, CueID)
			// is a strict arrival-order-invariant total order because CueID is unique per track.
			slices.SortFunc(rows, func(i, j int) int {
				if d := cmp.Compare(evidence[i].interval.Start, evidence[j].interval.Start); d != 0 {
					return d
				}
				return cmp.Compare(evidence[i].cueID, evidence[j].cueID)
			})
			continue
		}
		slices.SortFunc(rows, func(i, j int) int {
			return cmp.Compare(evidence[i].interval.Start, evidence[j].interval.Start)
		})
		if !parentLeft[t.ID] {
			for k := 1; k < len(rows); k++ {
				if evidence[rows[k]].interval.Start == evidence[rows[k-1]].interval.Start {
					return false
				}
			}
		}
	}

	overlap := func(r, l int) (bool, bool, error) {
		return obsOverlap(winClock, evidence, r, l)
	}

	for _, j := range plan.Joins {
		switch j.Kind {
		case "parent":
			lt := trackByID[j.Left]
			rt := trackByID[j.Right]
			if !million8cat.ValidParentJoin(lt.Schema, rt.Schema) {
				return false
			}
			checkSampleIndex := lt.Schema == million8cat.SchemaNoiseCausal1 && rt.Schema == million8cat.SchemaAudioCausal1
			matched, ok := matchParentBijection(byTrack[j.Left], byTrack[j.Right], func(lIdx, rIdx int) bool {
				return matchesObsParent(evidence[lIdx], evidence[rIdx], checkSampleIndex)
			})
			if !ok {
				return false
			}
			byTrack[j.Left] = matched
		case "unique":
			matched, ok := unique(byTrack[j.Left], byTrack[j.Right], overlap)
			if !ok {
				return false
			}
			byTrack[j.Left] = matched
		default:
			return false
		}
	}

	for i, m := range plan.Measures {
		rows := byTrack[m.Track]
		if m.Index >= uint64(len(rows)) {
			return false
		}
		row := evidence[rows[m.Index]]
		switch m.Op {
		case "text":
			if row.schema != million8cat.SchemaDialogueBytes1 && row.schema != million8cat.SchemaCaptionsBytes1 {
				return false
			}
			if m.MaxBytes > 0 && uint64(len(row.text)) > m.MaxBytes {
				return false
			}
			out[i].Text = row.text
		case "route_text":
			if row.schema != million8cat.SchemaRoutingBytes1 {
				return false
			}
			if m.MaxBytes > 0 && uint64(len(row.text)) > m.MaxBytes {
				return false
			}
			out[i].Text = row.text
		case "band_bin":
			if len(row.words) != 1 {
				return false
			}
			v, err := million8cat.ExtractBandBin(row.words[0], int(m.Band))
			if err != nil {
				return false
			}
			out[i].Number = uint64(v)
		case "feature":
			if len(row.words) != 1 {
				return false
			}
			v, err := million8cat.ExtractFeature(row.words[0], row.schema, m.Field)
			if err != nil {
				return false
			}
			out[i].Number = uint64(v)
		case "tile":
			v, err := million8cat.ExtractTile(row.words, row.schema, int(m.TileX), int(m.TileY), m.Field)
			if err != nil {
				return false
			}
			out[i].Number = uint64(v)
		default:
			return false
		}
	}
	return true
}

// matchesObsParent checks the exact parent-join predicate between child l and
// parent r: non-empty identical CaptureID, child HasParentPTS with ParentPTS
// matching parent PTS (parent.ParentPTS when parent.HasParentPTS, else
// parent.interval.Start), plus exact SampleIndex & FrameCount parity for
// NoiseCausal1 -> AudioCausal1 when HasSampleIndex is set on either side.
func matchesObsParent(l, r obsEntry, checkSampleIndex bool) bool {
	if l.captureID == "" || r.captureID == "" || l.captureID != r.captureID {
		return false
	}
	if !l.hasParentPTS {
		return false
	}
	parentPTS := r.interval.Start
	if r.hasParentPTS {
		parentPTS = r.parentPTS
	}
	if l.parentPTS != parentPTS {
		return false
	}
	if checkSampleIndex {
		if l.hasSampleIndex != r.hasSampleIndex {
			return false
		}
		if l.hasSampleIndex && (l.sampleIndex != r.sampleIndex || l.frameCount != r.frameCount) {
			return false
		}
	}
	return true
}

// matchParentBijection accepts iff the match matrix between left and right is an
// exact 1-to-1 permutation (every right matches exactly one distinct left, and
// no left matches two rights). Any missing or ambiguous edge abstains.
func matchParentBijection(left, right []int, matches func(lIdx, rIdx int) bool) ([]int, bool) {
	if len(left) == 0 || len(left) != len(right) {
		return nil, false
	}
	matched := make([]int, len(right))
	used := make([]bool, len(left))
	for i, r := range right {
		found := false
		for j, l := range left {
			if !matches(l, r) {
				continue
			}
			if found || used[j] {
				return nil, false
			}
			matched[i] = l
			used[j] = true
			found = true
		}
		if !found {
			return nil, false
		}
	}
	return matched, true
}

// obsOverlap performs exact rational interval overlap comparison between two
// evidence entries under both extremes of relative clock uncertainty, matching
// media.Update.Overlap.
func obsOverlap(winClock media.Clock, evidence []obsEntry, i, j int) (possible, certain bool, err error) {
	if i < 0 || i >= len(evidence) || j < 0 || j >= len(evidence) {
		return false, false, media.ErrInvalid
	}
	a, b := evidence[i], evidence[j]
	for _, e := range []obsEntry{a, b} {
		var mp *media.Mapping
		if e.clock.ID != winClock.ID {
			m := media.Mapping{Offset: e.offset, Error: e.uncertainty}
			mp = &m
		}
		if _, err := obsMappingAlign(e.clock, winClock, mp); err != nil || e.interval.Start >= e.interval.End {
			return false, false, media.ErrClock
		}
	}
	if a.clock.ID == b.clock.ID {
		if a.clock != b.clock || a.offset != b.offset || a.uncertainty != b.uncertainty {
			return false, false, media.ErrClock
		}
		ov := a.interval.Start < b.interval.End && b.interval.Start < a.interval.End
		return ov, ov, nil
	}
	margin := new(big.Rat).SetInt(new(big.Int).Add(obsBigUint(a.uncertainty), obsBigUint(b.uncertainty)))
	distance := func(x, y obsEntry) *big.Rat {
		end := obsClockPos(x.interval.End, x.clock, winClock, x.offset)
		start := obsClockPos(y.interval.Start, y.clock, winClock, y.offset)
		return end.Sub(end, start)
	}
	d := distance(a, b)
	if other := distance(b, a); other.Cmp(d) < 0 {
		d = other
	}
	return d.Cmp(new(big.Rat).Neg(margin)) > 0, d.Cmp(margin) > 0, nil
}
