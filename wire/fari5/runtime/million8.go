package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// ObsTrackGrant is the host's per-source authorization for one Million8 track.
// Schema, SchemaDigest, Timing, Clock/Mapping error bounds, and (for text
// tracks) TextCodecPin are verified strictly at Bind8 time.
type ObsTrackGrant struct {
	ID, Source, Schema, SchemaDigest, Timing, TextCodecPin string
	Recordable                                             bool
	Clock                                                  media.Clock
	Mapping                                                *media.Mapping
}

// ObsBinding supplies the host scope, audience, epoch, window clock/interval,
// authorized Million8 track grants, and optional tighter byte quota.
type ObsBinding struct {
	Scope, Audience string
	Epoch           uint64
	Clock           media.Clock
	Interval        media.Interval
	Sources         map[string]ObsTrackGrant
	MaxBytes        uint64
	replay          bool // set only by Replay8, never from JSON
}

// ObsSample carries one Million8 observation delivery from the trusted host.
// All words in PackedWords (20 bytes/word) are validated on admission,
// including unused lanes and unused tiles. An all-zero valid word is never a gap.
type ObsSample struct {
	Epoch, Seq     uint64
	Interval       media.Interval
	CaptureID      string
	ParentPTS      int64
	HasParentPTS   bool
	SampleIndex    uint64
	HasSampleIndex bool
	FrameCount     uint64
	CueID          string
	Revision       uint64
	Final          bool
	Discontinuity  bool
	PackedWords    []byte
	Ref            string
}

// ObsSession owns one Million8 conversation window. Copying an ObsSession
// shares ownership and can never duplicate settlement authority.
type ObsSession struct{ *obsOwner }

type obsTrackState struct {
	spec         ObsTrack
	schema       *million8cat.Schema
	clock        media.Clock
	mappingPtr   *media.Mapping // nil when sharing window clock
	mapping      media.Mapping
	recordable   bool
	next         uint64
	retryThrough uint64
	gapThrough   uint64
	watermark    int64
	advanced     bool
	done         bool
	captionsLost bool
}

type obsEntry struct {
	track          string
	schema         string
	seq            uint64
	interval       media.Interval
	mapped         media.Interval
	clock          media.Clock
	offset         int64
	uncertainty    uint64
	bytes          uint64
	captureID      string
	parentPTS      int64
	hasParentPTS   bool
	sampleIndex    uint64
	hasSampleIndex bool
	frameCount     uint64
	cueID          string
	revision       uint64
	final          bool
	discontinuity  bool
	words          []million8cat.Word
	text           string
}

type obsCueKey struct {
	track string
	cueID string
}

type obsCueState struct {
	revision uint64
	final    bool
	revoked  bool
}

type obsRetryKey struct {
	track *obsTrackState
	seq   uint64
}

type obsRetryIdentity struct {
	span   media.Interval
	digest [sha256.Size]byte
}

type obsOwner struct {
	mu       sync.Mutex
	contract Contract
	scope    string
	audience string
	epoch    uint64
	clock    media.Clock
	interval media.Interval
	maxBytes uint64

	tracks  map[string]*obsTrackState
	order   []string
	events  []obsEntry
	cues    map[obsCueKey]obsCueState
	retries map[obsRetryKey]obsRetryIdentity

	receipt, revision, retained, peak, gaps, dropped, superseded uint64
	closed                                                       bool

	step     Transition
	stop     *time.Timer
	deadline time.Time
	done     chan struct{}
	terminal Reply
}

// Done closes once on settlement, including an idle deadline expiry.
func (s *ObsSession) Done() <-chan struct{} { return s.done }

// Terminal returns the existing terminal reply, or false while open.
func (s *ObsSession) Terminal() (Reply, bool) {
	select {
	case <-s.done:
		return s.terminal, true
	default:
		return Reply{}, false
	}
}

func validObsLabel(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validObsClock(c media.Clock) bool {
	return validObsLabel(c.ID) && c.Num != 0 && c.Den != 0
}

func obsMappingAlign(from, to media.Clock, m *media.Mapping) (media.Mapping, error) {
	if !validObsClock(from) || !validObsClock(to) {
		return media.Mapping{}, media.ErrClock
	}
	if from.ID == to.ID {
		if from != to || (m != nil && *m != (media.Mapping{})) {
			return media.Mapping{}, media.ErrClock
		}
		return media.Mapping{}, nil
	}
	if m == nil {
		return media.Mapping{}, media.ErrClock
	}
	return *m, nil
}

func obsBigUint(n uint64) *big.Int { return new(big.Int).SetUint64(n) }

func obsClockPos(t int64, from, to media.Clock, offset int64) *big.Rat {
	n := big.NewInt(t)
	n.Mul(n, obsBigUint(from.Num)).Mul(n, obsBigUint(to.Den))
	d := new(big.Int).Mul(obsBigUint(from.Den), obsBigUint(to.Num))
	q := new(big.Rat).SetFrac(n, d)
	return q.Add(q, new(big.Rat).SetInt64(offset))
}

func projectObsTick(t int64, from, to media.Clock, m media.Mapping, upper bool) (int64, error) {
	if from == to && m == (media.Mapping{}) {
		return t, nil
	}
	point := obsClockPos(t, from, to, m.Offset)
	q, rem := new(big.Int).DivMod(point.Num(), point.Denom(), new(big.Int))
	if upper {
		if rem.Sign() != 0 {
			q.Add(q, big.NewInt(1))
		}
		q.Add(q, obsBigUint(m.Error))
	} else {
		q.Sub(q, obsBigUint(m.Error))
	}
	if !q.IsInt64() {
		return 0, media.ErrClock
	}
	return q.Int64(), nil
}

func identifyObsRetry(s ObsSample) (obsRetryIdentity, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return obsRetryIdentity{}, err
	}
	return obsRetryIdentity{span: s.Interval, digest: sha256.Sum256(b)}, nil
}

// Bind8 binds a checked Million8 conversation contract (fari.conversation/2) to
// host-supplied track grants and returns a live or replay ObsSession.
func Bind8(c Contract, b ObsBinding, step Transition) (*ObsSession, error) {
	if !c.IsMillion8() {
		return nil, fmt.Errorf("M8-BIND: contract is not a Million8 observation plan: %w", media.ErrInvalid)
	}
	if len(c.Tracks) != 0 || len(c.Joins) != 0 || len(c.Measures) != 0 {
		return nil, fmt.Errorf("M8-BIND: Million8 contract must not mix v1 tracks, joins, or measures: %w", media.ErrInvalid)
	}
	if step == nil || c.DeadlineMS == 0 || c.DeadlineMS > 86400000 {
		return nil, fmt.Errorf("M8-BIND: invalid transition or deadline: %w", media.ErrInvalid)
	}
	if c.Events == 0 || c.Events > 4096 || c.Bytes == 0 {
		return nil, fmt.Errorf("M8-BIND: invalid window quotas: %w", media.ErrInvalid)
	}
	if !validObsLabel(b.Scope) || !validObsLabel(b.Audience) {
		return nil, fmt.Errorf("M8-BIND: invalid scope or audience: %w", media.ErrInvalid)
	}
	if b.Audience != c.Audience {
		return nil, fmt.Errorf("M8-BIND: audience mismatch: %w", media.ErrPermit)
	}
	if b.Epoch == 0 {
		return nil, fmt.Errorf("M8-BIND: epoch must be non-zero: %w", media.ErrInvalid)
	}
	if b.Interval.Start >= b.Interval.End {
		return nil, fmt.Errorf("M8-BIND: empty or inverted window interval: %w", media.ErrInvalid)
	}
	if !validObsClock(b.Clock) || b.Clock.ID != c.Clock {
		return nil, fmt.Errorf("M8-BIND: window clock mismatch: %w", media.ErrClock)
	}

	c = c.Clone()
	plan := c.Observations
	cat, ok := million8cat.LookupCatalog(plan.Catalog)
	if !ok {
		return nil, fmt.Errorf("M8-BIND: unknown catalog %q: %w", plan.Catalog, media.ErrInvalid)
	}
	if len(plan.Tracks) == 0 || len(plan.Tracks) > 64 {
		return nil, fmt.Errorf("M8-BIND: expected 1..64 observation tracks: %w", media.ErrInvalid)
	}

	limits := make(map[string]uint64, len(c.Mappings))
	for _, m := range c.Mappings {
		if !validObsLabel(m.Clock) || m.Clock == c.Clock {
			return nil, fmt.Errorf("M8-BIND: invalid clock mapping %q: %w", m.Clock, media.ErrClock)
		}
		if _, dup := limits[m.Clock]; dup {
			return nil, fmt.Errorf("M8-BIND: duplicate clock mapping %q: %w", m.Clock, media.ErrClock)
		}
		limits[m.Clock] = m.MaxErrorMS
	}

	maxBytes := c.Bytes
	if b.MaxBytes > 0 {
		maxBytes = min(maxBytes, b.MaxBytes)
	}

	type mappedClock struct {
		media.Clock
		media.Mapping
	}
	clocks := map[string]mappedClock{
		b.Clock.ID: {Clock: b.Clock},
	}

	tracks := make(map[string]*obsTrackState, len(plan.Tracks))
	order := make([]string, 0, len(plan.Tracks))
	wantCodecPin := million8cat.ByteCodecPin()

	for _, t := range plan.Tracks {
		if !validObsLabel(t.ID) || !validObsLabel(t.Source) || !validObsLabel(t.Clock) || tracks[t.ID] != nil || t.Count == 0 || t.Count > 4096 {
			return nil, fmt.Errorf("M8-BIND: invalid track declaration %q: %w", t.ID, media.ErrInvalid)
		}
		schema, ok := cat.Schemas[t.Schema]
		if !ok {
			return nil, fmt.Errorf("M8-BIND: track %s: unknown schema %q: %w", t.ID, t.Schema, media.ErrInvalid)
		}
		if t.SchemaDigest != schema.SchemaDigest {
			return nil, fmt.Errorf("M8-BIND: track %s: contract schema digest mismatch for %q: %w", t.ID, t.Schema, media.ErrInvalid)
		}
		if t.Timing != string(schema.Timing) {
			return nil, fmt.Errorf("M8-BIND: track %s: contract timing %q != schema timing %q: %w", t.ID, t.Timing, schema.Timing, media.ErrInvalid)
		}
		if t.Domain != 0 && t.Domain != schema.Domain {
			return nil, fmt.Errorf("M8-BIND: track %s: domain %d != schema domain %d: %w", t.ID, t.Domain, schema.Domain, media.ErrInvalid)
		}
		if t.LookaheadFrames != schema.LookaheadFrames {
			return nil, fmt.Errorf("M8-BIND: track %s: lookahead %d != schema lookahead %d: %w", t.ID, t.LookaheadFrames, schema.LookaheadFrames, media.ErrInvalid)
		}
		if schema.FixedWords {
			if t.MinWords != schema.MinWords || t.MaxWords != schema.MaxWords {
				return nil, fmt.Errorf("M8-BIND: track %s: fixed schema %q requires words [%d,%d], got [%d,%d]: %w", t.ID, t.Schema, schema.MinWords, schema.MaxWords, t.MinWords, t.MaxWords, media.ErrInvalid)
			}
		} else {
			if t.MinWords < schema.MinWords || t.MaxWords > schema.MaxWords || t.MinWords > t.MaxWords {
				return nil, fmt.Errorf("M8-BIND: track %s: word bounds [%d,%d] outside schema [%d,%d]: %w", t.ID, t.MinWords, t.MaxWords, schema.MinWords, schema.MaxWords, media.ErrInvalid)
			}
		}
		if schema.TextSchema {
			if t.MaxBytes == 0 || t.MaxBytes > million8cat.MaxTextWindowTokens {
				return nil, fmt.Errorf("M8-BIND: track %s: text max_bytes %d outside 1..%d: %w", t.ID, t.MaxBytes, million8cat.MaxTextWindowTokens, media.ErrInvalid)
			}
		} else if t.MaxBytes > 0 && t.MaxBytes < uint64(t.MinWords*million8cat.WordBytes) {
			return nil, fmt.Errorf("M8-BIND: track %s: max_bytes %d smaller than min_words payload: %w", t.ID, t.MaxBytes, media.ErrInvalid)
		}

		grant, ok := b.Sources[t.Source]
		if !ok || (grant.Source != "" && grant.Source != t.Source) || (grant.ID != "" && grant.ID != t.ID) {
			return nil, fmt.Errorf("M8-BIND: track %s: missing or mismatched grant for source %q: %w", t.ID, t.Source, media.ErrPermit)
		}
		if grant.Schema != t.Schema {
			return nil, fmt.Errorf("M8-BIND: track %s: grant schema %q != contract %q: %w", t.ID, grant.Schema, t.Schema, media.ErrPermit)
		}
		if grant.SchemaDigest != t.SchemaDigest {
			return nil, fmt.Errorf("M8-BIND: track %s: grant schema digest mismatch: %w", t.ID, media.ErrPermit)
		}
		if grant.Timing != t.Timing {
			return nil, fmt.Errorf("M8-BIND: track %s: grant timing %q != contract %q: %w", t.ID, grant.Timing, t.Timing, media.ErrPermit)
		}
		if schema.TextSchema && grant.TextCodecPin != wantCodecPin {
			return nil, fmt.Errorf("M8-BIND: track %s: text codec pin mismatch: %w", t.ID, media.ErrPermit)
		}
		if c.Recording && !grant.Recordable {
			return nil, fmt.Errorf("M8-BIND: track %s: recording requires recordable grant: %w", t.ID, media.ErrPermit)
		}

		clk := grant.Clock
		if clk == (media.Clock{}) {
			clk = b.Clock
		}
		if !validObsClock(clk) || clk.ID != t.Clock {
			return nil, fmt.Errorf("M8-BIND: track %s: clock %q != contract %q: %w", t.ID, clk.ID, t.Clock, media.ErrClock)
		}
		aligned, err := obsMappingAlign(clk, b.Clock, grant.Mapping)
		if err != nil {
			return nil, fmt.Errorf("M8-BIND: track %s: invalid clock mapping: %w", t.ID, media.ErrClock)
		}
		if t.Clock != c.Clock {
			limit, hasLimit := limits[t.Clock]
			if !hasLimit || grant.Mapping == nil || !withinError(b.Clock, grant.Mapping.Error, limit) {
				return nil, fmt.Errorf("M8-BIND: track %s: clock mapping error exceeds contract bound: %w", t.ID, media.ErrClock)
			}
		}
		mc := mappedClock{Clock: clk, Mapping: aligned}
		if prev, exists := clocks[clk.ID]; exists && prev != mc {
			return nil, fmt.Errorf("M8-BIND: track %s: conflicting parameters for clock %q: %w", t.ID, clk.ID, media.ErrClock)
		}
		clocks[clk.ID] = mc

		clk.ID = strings.Clone(clk.ID)
		var mPtr *media.Mapping
		if t.Clock != c.Clock {
			cp := aligned
			mPtr = &cp
		}

		tracks[t.ID] = &obsTrackState{
			spec:       t,
			schema:     schema.Clone(),
			clock:      clk,
			mappingPtr: mPtr,
			mapping:    aligned,
			recordable: grant.Recordable,
			next:       1,
		}
		order = append(order, t.ID)
	}

	for _, j := range plan.Joins {
		lt, lok := tracks[j.Left]
		rt, rok := tracks[j.Right]
		if !lok || !rok || j.Left == j.Right {
			return nil, fmt.Errorf("M8-BIND: invalid join (%q -> %q): %w", j.Left, j.Right, media.ErrInvalid)
		}
		switch j.Kind {
		case "parent":
			if !million8cat.ValidParentJoin(lt.spec.Schema, rt.spec.Schema) {
				return nil, fmt.Errorf("M8-BIND: invalid parent join schemas %s -> %s: %w", lt.spec.Schema, rt.spec.Schema, media.ErrInvalid)
			}
		case "unique":
		default:
			return nil, fmt.Errorf("M8-BIND: unsupported join kind %q: %w", j.Kind, media.ErrInvalid)
		}
	}

	for _, m := range plan.Measures {
		ts, ok := tracks[m.Track]
		if !ok || m.Index >= ts.spec.Count {
			return nil, fmt.Errorf("M8-BIND: measure %q references invalid track %q or index %d: %w", m.Name, m.Track, m.Index, media.ErrInvalid)
		}
		if err := validateObsMeasure(m, ts.schema); err != nil {
			return nil, fmt.Errorf("M8-BIND: measure %q: %w: %w", m.Name, err, media.ErrInvalid)
		}
	}

	winClock := b.Clock
	winClock.ID = strings.Clone(winClock.ID)

	o := &obsOwner{
		contract: c,
		scope:    strings.Clone(b.Scope),
		audience: strings.Clone(b.Audience),
		epoch:    b.Epoch,
		clock:    winClock,
		interval: b.Interval,
		maxBytes: maxBytes,
		tracks:   tracks,
		order:    order,
		step:     step,
		done:     make(chan struct{}),
	}
	if b.replay {
		return &ObsSession{o}, nil
	}
	lifetime := time.Duration(c.DeadlineMS) * time.Millisecond
	o.deadline = time.Now().Add(lifetime)
	s := &ObsSession{o}
	o.mu.Lock()
	o.stop = time.AfterFunc(lifetime, func() { s.Cancel() })
	o.mu.Unlock()
	return s, nil
}

func (o *obsOwner) mapSpanLocked(t *obsTrackState, span media.Interval) (media.Interval, error) {
	mapped, err := media.MapInterval(t.clock, o.clock, t.mappingPtr, span)
	if err != nil {
		return media.Interval{}, err
	}
	if mapped.End <= o.interval.Start || mapped.Start >= o.interval.End {
		return media.Interval{}, media.ErrOutside
	}
	return mapped, nil
}

func (o *obsOwner) addGapLocked(n uint64) {
	o.gaps += min(n, math.MaxUint64-o.gaps)
}

func (o *obsOwner) expiredLocked() bool {
	if o.deadline.IsZero() || time.Now().Before(o.deadline) {
		return false
	}
	o.cancelLocked()
	return true
}

func (o *obsOwner) revokeCueLocked(t *obsTrackState, key obsCueKey, revision uint64, replace int) {
	if o.cues == nil {
		o.cues = make(map[obsCueKey]obsCueState)
	}
	if _, exists := o.cues[key]; exists || uint64(len(o.cues)) < o.contract.Events {
		o.cues[key] = obsCueState{revision: revision, final: false, revoked: true}
	} else {
		t.captionsLost = true
	}
	if replace >= 0 {
		old := o.events[replace]
		o.retained -= old.bytes
		o.events = slices.Delete(o.events, replace, replace+1)
		o.superseded++
	}
}

// Observe8 validates and admits one Million8 observation sample on trackID.
func (s *ObsSession) Observe8(trackID string, sample ObsSample) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expiredLocked() || s.closed {
		return Reply{}, media.ErrClosed
	}
	t, ok := s.tracks[trackID]
	if !ok {
		return Reply{}, media.ErrPermit
	}
	if sample.Epoch != s.epoch {
		return Reply{}, media.ErrEpoch
	}
	if sample.Seq == 0 || sample.Seq == math.MaxUint64 {
		return Reply{}, media.ErrInvalid
	}
	if sample.Ref != "" && !validObsLabel(sample.Ref) {
		return Reply{}, media.ErrInvalid
	}
	if sample.CaptureID != "" && (!utf8.ValidString(sample.CaptureID) || strings.ContainsRune(sample.CaptureID, 0)) {
		return Reply{}, media.ErrInvalid
	}

	// Validate packed words length, word count bounds, and EVERY word/lane < 1,000,000.
	if len(sample.PackedWords) == 0 || len(sample.PackedWords)%million8cat.WordBytes != 0 {
		return Reply{}, fmt.Errorf("M8-OBSERVE: track %s packed words length %d must be a positive multiple of %d: %w", trackID, len(sample.PackedWords), million8cat.WordBytes, media.ErrInvalid)
	}
	wordCount := len(sample.PackedWords) / million8cat.WordBytes
	if wordCount < t.spec.MinWords || wordCount > t.spec.MaxWords || wordCount < t.schema.MinWords || wordCount > t.schema.MaxWords {
		return Reply{}, fmt.Errorf("M8-OBSERVE: track %s word count %d outside [%d,%d]: %w", trackID, wordCount, t.spec.MinWords, t.spec.MaxWords, media.ErrInvalid)
	}
	words, err := million8cat.UnpackWords(sample.PackedWords)
	if err != nil {
		return Reply{}, fmt.Errorf("M8-OBSERVE: track %s: %w: %w", trackID, err, media.ErrInvalid)
	}

	// Domain-specific decoding and validation before touching any session state.
	var decodedText string
	cueID := ""
	cueRevision := uint64(0)
	cueFinal := true
	isCaption := t.schema.ID == million8cat.SchemaCaptionsBytes1

	if t.schema.TextSchema {
		rawBytes, err := million8cat.DecodeByteWindow(words)
		if err != nil {
			return Reply{}, fmt.Errorf("M8-OBSERVE: track %s: %w: %w", trackID, err, media.ErrInvalid)
		}
		if uint64(len(rawBytes)) > t.spec.MaxBytes {
			return Reply{}, fmt.Errorf("M8-OBSERVE: track %s decoded bytes %d exceed max_bytes %d: %w", trackID, len(rawBytes), t.spec.MaxBytes, media.ErrInvalid)
		}
		if !utf8.Valid(rawBytes) {
			return Reply{}, fmt.Errorf("M8-OBSERVE: track %s payload is not valid UTF-8: %w", trackID, media.ErrInvalid)
		}
		switch t.schema.ID {
		case million8cat.SchemaDialogueBytes1:
			decodedText = string(rawBytes)
		case million8cat.SchemaRoutingBytes1:
			route, err := million8cat.ParseRoutingRouteText(rawBytes)
			if err != nil {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s: %w: %w", trackID, err, media.ErrInvalid)
			}
			decodedText = route
		case million8cat.SchemaCaptionsBytes1:
			rec, err := million8cat.ParseCaptionRecord(rawBytes)
			if err != nil {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s: %w: %w", trackID, err, media.ErrInvalid)
			}
			if sample.CueID != "" && sample.CueID != rec.CueID {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s cue_id mismatch: %w", trackID, media.ErrInvalid)
			}
			if sample.Revision != 0 && sample.Revision != rec.Revision {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s revision mismatch: %w", trackID, media.ErrInvalid)
			}
			if sample.Final && !rec.Final {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s final flag mismatch: %w", trackID, media.ErrInvalid)
			}
			if !sample.Final && rec.Final && sample.CueID != "" && sample.Revision != 0 {
				return Reply{}, fmt.Errorf("M8-OBSERVE: track %s final flag mismatch: %w", trackID, media.ErrInvalid)
			}
			decodedText = rec.Text
			cueID = strings.Clone(rec.CueID)
			cueRevision = rec.Revision
			cueFinal = rec.Final
		default:
			return Reply{}, fmt.Errorf("M8-OBSERVE: track %s unsupported text schema %q: %w", trackID, t.schema.ID, media.ErrInvalid)
		}
	} else if t.spec.MaxBytes > 0 && uint64(len(sample.PackedWords)) > t.spec.MaxBytes {
		return Reply{}, fmt.Errorf("M8-OBSERVE: track %s payload bytes %d exceed max_bytes %d: %w", trackID, len(sample.PackedWords), t.spec.MaxBytes, media.ErrInvalid)
	}

	mapped, err := s.mapSpanLocked(t, sample.Interval)
	if err != nil {
		return Reply{}, err
	}

	// Watermark and sequence checks.
	if t.done || (t.advanced && sample.Interval.Start < t.watermark) {
		return Reply{}, media.ErrLate
	}
	if sample.Seq < t.next {
		return Reply{}, media.ErrDuplicate
	}

	retry := obsRetryKey{track: t, seq: sample.Seq}
	if wanted, ok := s.retries[retry]; ok {
		got, err := identifyObsRetry(sample)
		if err != nil {
			return Reply{}, err
		}
		if got != wanted {
			return Reply{}, media.ErrRetryMismatch
		}
	} else if sample.Seq >= t.next && sample.Seq <= t.gapThrough {
		return Reply{}, media.ErrBackpressure
	}

	pinRetry := func() error {
		t.retryThrough = max(t.retryThrough, sample.Seq)
		if _, pinned := s.retries[retry]; !pinned {
			if uint64(len(s.retries)) >= s.contract.Events {
				t.gapThrough = max(t.gapThrough, sample.Seq)
				return media.ErrBackpressure
			}
			id, err := identifyObsRetry(sample)
			if err != nil {
				return err
			}
			if s.retries == nil {
				s.retries = make(map[obsRetryKey]obsRetryIdentity)
			}
			s.retries[retry] = id
		}
		return nil
	}

	if s.contract.Recording && sample.Seq > t.next {
		if err := pinRetry(); err != nil {
			return Reply{}, err
		}
		return Reply{}, media.ErrSequence
	}

	// Caption cue-ID supersession and post-Final rejection.
	replace := -1
	var credit uint64
	var cueKey obsCueKey
	if isCaption {
		cueKey = obsCueKey{track: trackID, cueID: cueID}
		if prev, seen := s.cues[cueKey]; seen {
			if prev.final || cueRevision <= prev.revision {
				return Reply{}, media.ErrSuperseded
			}
		}
		for i, old := range s.events {
			if old.track == trackID && old.cueID == cueID {
				replace = i
				credit = old.bytes
				break
			}
		}
	}

	sampleBytes := uint64(len(sample.PackedWords))
	retainedAfterCredit := s.retained - credit
	fits := !t.captionsLost &&
		(replace >= 0 || uint64(len(s.events)) < s.contract.Events) &&
		retainedAfterCredit <= s.maxBytes &&
		sampleBytes <= s.maxBytes-retainedAfterCredit

	dropped := false
	if !fits {
		if s.contract.Recording {
			if err := pinRetry(); err != nil {
				return Reply{}, err
			}
			return Reply{}, media.ErrBackpressure
		}
		dropped = true
	}

	// All fallible admission checks passed; commit state transition atomically.
	s.addGapLocked(sample.Seq - t.next)
	delete(s.retries, retry)
	t.next = sample.Seq + 1

	if dropped {
		s.dropped++
		s.addGapLocked(1)
		if isCaption {
			s.revokeCueLocked(t, cueKey, cueRevision, replace)
		}
		return s.publishLocked(true)
	}

	entry := obsEntry{
		track:          t.spec.ID,
		schema:         t.schema.ID,
		seq:            sample.Seq,
		interval:       sample.Interval,
		mapped:         mapped,
		clock:          t.clock,
		offset:         t.mapping.Offset,
		uncertainty:    t.mapping.Error,
		bytes:          sampleBytes,
		captureID:      strings.Clone(sample.CaptureID),
		parentPTS:      sample.ParentPTS,
		hasParentPTS:   sample.HasParentPTS,
		sampleIndex:    sample.SampleIndex,
		hasSampleIndex: sample.HasSampleIndex,
		frameCount:     sample.FrameCount,
		cueID:          cueID,
		revision:       cueRevision,
		final:          cueFinal,
		discontinuity:  sample.Discontinuity,
		words:          words,
		text:           decodedText,
	}

	if replace >= 0 {
		s.retained -= s.events[replace].bytes
		s.events[replace] = entry
		s.superseded++
	} else {
		s.events = append(s.events, entry)
	}
	s.retained += sampleBytes
	s.peak = max(s.peak, s.retained)
	if isCaption {
		if s.cues == nil {
			s.cues = make(map[obsCueKey]obsCueState)
		}
		s.cues[cueKey] = obsCueState{revision: cueRevision, final: cueFinal}
	}

	return s.publishLocked(true)
}

// Gap explicitly consumes one missing sequence on trackID and records a gap.
// Any window with a gap can only settle as an abstention.
func (s *ObsSession) Gap(trackID string, epoch, seq uint64, span media.Interval) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expiredLocked() || s.closed {
		return Reply{}, media.ErrClosed
	}
	t, ok := s.tracks[trackID]
	if !ok {
		return Reply{}, media.ErrPermit
	}
	if epoch != s.epoch {
		return Reply{}, media.ErrEpoch
	}
	if t.done || (t.advanced && span.Start < t.watermark) {
		return Reply{}, media.ErrLate
	}
	if seq != t.next || seq == math.MaxUint64 {
		return Reply{}, media.ErrSequence
	}
	if _, err := s.mapSpanLocked(t, span); err != nil {
		return Reply{}, err
	}
	retry := obsRetryKey{track: t, seq: seq}
	id, pinned := s.retries[retry]
	if pinned && id.span != span {
		return Reply{}, media.ErrRetryMismatch
	}
	delete(s.retries, retry)
	if t.schema.ID == million8cat.SchemaCaptionsBytes1 {
		for i := len(s.events) - 1; i >= 0; i-- {
			old := s.events[i]
			if old.track != trackID {
				continue
			}
			if (!pinned && seq <= t.gapThrough) || old.interval == span {
				s.revokeCueLocked(t, obsCueKey{track: trackID, cueID: old.cueID}, math.MaxUint64, i)
			}
		}
	}
	t.next++
	s.addGapLocked(1)
	return s.publishLocked(true)
}

// Advance certifies that no further observation on trackID will start before
// through (in trackID's clock ticks). Clock mapping uncertainty delays finality.
func (s *ObsSession) Advance(trackID string, epoch uint64, through int64) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expiredLocked() || s.closed {
		return Reply{}, media.ErrClosed
	}
	t, ok := s.tracks[trackID]
	if !ok {
		return Reply{}, media.ErrPermit
	}
	if epoch != s.epoch {
		return Reply{}, media.ErrEpoch
	}
	if t.next <= t.retryThrough {
		return Reply{}, media.ErrBackpressure
	}
	if t.advanced && through < t.watermark {
		return Reply{}, media.ErrLate
	}
	mappedThrough, err := projectObsTick(through, t.clock, s.clock, t.mapping, false)
	if err != nil {
		return Reply{}, err
	}
	t.advanced = true
	t.watermark = through
	t.done = mappedThrough >= s.interval.End
	return s.publishLocked(false)
}

// Cancel revokes any preview and terminates the window immediately.
func (s *ObsSession) Cancel() (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelLocked()
}

func (o *obsOwner) cancelLocked() (Reply, error) {
	if o.closed {
		return Reply{}, media.ErrClosed
	}
	if o.stop != nil {
		o.stop.Stop()
	}
	nextRev := o.revision + 1
	event := Event{
		Epoch:     o.epoch,
		Receipt:   o.receipt + 1,
		Revision:  nextRev,
		Cancelled: true,
		Values:    make([]Value, o.contract.MeasureCount()),
	}
	return o.commitEventLocked(event, nextRev, false, true)
}

func (o *obsOwner) closeLocked() {
	o.closed = true
	if o.stop != nil {
		o.stop.Stop()
	}
	o.events = nil
	o.cues = nil
	o.retries = nil
	o.retained = 0
}

func (o *obsOwner) publishLocked(changed bool) (Reply, error) {
	seenTracks := make(map[string]struct{}, len(o.tracks))
	partial := false
	uncertain := false
	for _, e := range o.events {
		seenTracks[e.track] = struct{}{}
		if e.schema == million8cat.SchemaCaptionsBytes1 && !e.final {
			partial = true
		}
		if e.uncertainty > 0 && (e.mapped.Start < o.interval.Start || e.mapped.End > o.interval.End) {
			uncertain = true
		}
	}
	allSeen := len(seenTracks) == len(o.tracks)
	allDone := true
	for _, id := range o.order {
		if !o.tracks[id].done {
			allDone = false
			break
		}
	}

	var preview, final, abstain bool
	if allDone {
		final = true
		if !allSeen || partial || o.gaps != 0 || uncertain {
			abstain = true
		}
	} else if allSeen && changed {
		preview = true
	}

	nextRev := o.revision
	if changed || final {
		nextRev++
	}
	if o.stop != nil && final {
		o.stop.Stop()
	}

	event := Event{
		Epoch:    o.epoch,
		Receipt:  o.receipt + 1,
		Revision: nextRev,
		Changed:  preview,
		Finished: final,
		Values:   make([]Value, o.contract.MeasureCount()),
	}
	if (preview || final) && !abstain && !uncertain && o.gaps == 0 {
		event.Valid = project8(o.contract, o.clock, o.events, event.Values)
	}
	return o.commitEventLocked(event, nextRev, final, false)
}

func (o *obsOwner) commitEventLocked(event Event, nextRev uint64, final, cancelled bool) (Reply, error) {
	out, stepErr := o.step(event)
	wantEffect := "none"
	if cancelled {
		wantEffect = "cancel"
	}
	if stepErr == nil && (event.Receipt == 0 || out.Receipt != event.Receipt || out.Status == "late" || len(out.Jobs) != 0 || out.Effect != wantEffect) {
		stepErr = fmt.Errorf("F5-ACTOR: inconsistent admission %d", event.Receipt)
	}
	if stepErr != nil {
		o.closeLocked()
		o.terminal = Reply{Status: "cancelled", Revision: nextRev, Receipt: o.receipt, Effect: "cancel"}
		close(o.done)
		return Reply{}, stepErr
	}
	o.receipt = out.Receipt
	o.revision = nextRev
	status, verdict := out.Status, out.Verdict
	if status != "preview" && status != "final" && status != "abstain" {
		verdict = ""
	}
	r := Reply{
		Status:    status,
		Receipt:   out.Receipt,
		Effect:    out.Effect,
		Verdict:   verdict,
		Revision:  nextRev,
		PeakBytes: o.peak,
		Gaps:      o.gaps,
		Dropped:   o.dropped,
	}
	if final || cancelled {
		o.closeLocked()
		o.terminal = r
		close(o.done)
	}
	return r, nil
}
