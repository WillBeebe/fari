package runtime

import (
	"cmp"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

// project uses only the evidence retained by the window. Reject ambiguous
// ties in presentation order, regardless of arrival order or decode order.
func project(c Contract, u media.Update, out []Value) bool {
	byTrack := make(map[string][]int, len(c.Tracks))
	for i, m := range u.Evidence {
		byTrack[m.Track] = append(byTrack[m.Track], i)
	}
	for _, t := range c.Tracks {
		rows := byTrack[t.ID]
		if uint64(len(rows)) != t.Count {
			return false
		}
		slices.SortFunc(rows, func(i, j int) int {
			return cmp.Compare(u.Evidence[i].Interval.Start, u.Evidence[j].Interval.Start)
		})
		for k := 1; k < len(rows); k++ {
			if u.Evidence[rows[k]].Interval.Start == u.Evidence[rows[k-1]].Interval.Start {
				return false
			}
		}
	}
	for _, j := range c.Joins {
		matched, ok := unique(byTrack[j.Left], byTrack[j.Right], u.Overlap)
		if !ok {
			return false
		}
		byTrack[j.Left] = matched
	}
	for i, m := range c.Measures {
		if m.Index >= uint64(len(byTrack[m.Track])) {
			return false
		}
		row := u.Evidence[byTrack[m.Track][m.Index]]
		switch m.Op {
		case "text":
			if row.Text == nil {
				return false
			}
			out[i].Text = row.Text.UTF8
		case "amplitude", "brightness":
			out[i].Number = row.Value
		case "distance":
			if len(byTrack[m.Reference]) != 1 {
				return false
			}
			ref := u.Evidence[byTrack[m.Reference][0]].Value
			out[i].Number = max(row.Value, ref) - min(row.Value, ref)
		case "level":
			if len(row.Results) != 1 {
				return false
			}
			r := row.Results[0]
			if r.Kind != media.Level || r.ModelRevision != m.Model || r.Source != row.Source || r.Cost > m.Budget {
				return false
			}
			out[i].Number = r.Value
		default:
			return false
		}
	}
	return true
}

// unique accepts exactly a permutation of guaranteed overlaps. A possible
// second match is enough to abstain. The compiler bounds either side at
// 64, so one bit per candidate suffices and no assignments are enumerated.
func unique(left, right []int, overlap func(int, int) (bool, bool, error)) ([]int, bool) {
	if len(left) == 0 || len(left) != len(right) || len(left) > 64 {
		return nil, false
	}
	matched := make([]int, len(right))
	var used uint64
	for i, r := range right {
		found := false
		for j, l := range left {
			possible, certain, err := overlap(r, l)
			if err != nil || possible != certain {
				return nil, false
			}
			if !certain {
				continue
			}
			bit := uint64(1) << j
			if found || used&bit != 0 {
				return nil, false
			}
			matched[i], found = l, true
			used |= bit
		}
		if !found {
			return nil, false
		}
	}
	return matched, true
}
