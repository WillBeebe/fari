package media

import (
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/media/internal/windowpolicy"
)

const maxAncestry = 4096

// A committed update seals source identities separately from its mutable
// evidence copy. No caption text, buffers, permits or live windows are kept.
type lineage struct {
	scope, audience string
	recordable      bool
	sources         []SourceRef
	width, height   uint64
	size            int
}

// Parents returns the direct inputs to this transform. Walk their Parents
// for earlier steps. A producer's original measurement has no parents.
func (s SourceRef) Parents() []SourceRef {
	if s.parents == nil {
		return nil
	}
	return slices.Clone(s.parents.sources)
}

// Derive binds a new host track to all inputs of a successful final update.
// The trusted host supplies the transform revision and derived data. A crop
// must have one visual parent. Captions and summaries can combine inputs.
func (u Update) Derive(t Track, transform string) (Track, error) {
	if !label(transform) || t.parents != nil {
		return Track{}, ErrInvalid
	}
	if u.lineage == nil || !u.lineage.allows(u.lineage.scope, u.lineage.audience, t) {
		return Track{}, ErrPermit
	}
	t.parents, t.transform = u.lineage, strings.Clone(transform)
	return t, nil
}

func (l *lineage) allows(scope, audience string, t Track) bool {
	if (t.Kind == Image || t.Kind == Video) && l.width == 0 {
		return false
	}
	ok, err := windowpolicy.Authorized(scope == l.scope && audience == l.audience, t.Recordable, l.recordable)
	return err == nil && ok
}

func (l *lineage) contains(frame ImageInfo) bool {
	return frame.Width == l.width && frame.Height == l.height && l.sources[0].Region.contains(frame.region())
}

func (w *window) lineage() *lineage {
	l := &lineage{scope: w.cfg.Scope, audience: w.cfg.Audience, recordable: w.recordable, size: len(w.events)}
	// Bound the entire ancestry, counting shared branches once per use.
	// Exhaustion only prevents another derivation. It never loses a final.
	for _, m := range w.events {
		if parent := m.Source.parents; parent != nil {
			l.size += parent.size
			if l.size > maxAncestry {
				return nil
			}
		}
		l.sources = append(l.sources, m.Source)
	}
	if len(w.events) == 1 {
		if f := w.events[0].frame(); f != nil {
			l.width, l.height = f.Width, f.Height
		}
	}
	return l
}
