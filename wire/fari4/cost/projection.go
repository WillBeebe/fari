package cost

import (
	"encoding/hex"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// ShareKey identifies a pure, total computation eligible for sharing (Chapter 07).
// Sharing is permitted ONLY when all 7 fields agree.
type ShareKey struct {
	Op         string
	Params     string
	InputID    string
	Revision   uint64
	Authority  string
	Label      spec.Label
	Generation uint64
}

func canonTextOrHex(s string) spec.CanonNode {
	if utf8.ValidString(s) {
		return spec.CList(spec.CUint(0), spec.CText(s))
	}
	return spec.CList(spec.CUint(1), spec.CText(hex.EncodeToString([]byte(s))))
}

func canonLabel(l spec.Label) spec.CanonNode {
	n := spec.CList(spec.CUint(uint64(l.Kind)), l.Canon())
	if _, err := n.Encode(); err == nil {
		return spec.CList(spec.CUint(0), n)
	}
	readers := make([]spec.CanonNode, len(l.Readers))
	for i, r := range l.Readers {
		readers[i] = canonTextOrHex(r)
	}
	return spec.CList(
		spec.CUint(1),
		spec.CUint(uint64(l.Kind)),
		canonTextOrHex(l.Var),
		spec.CList(readers...),
	)
}

func mustEncodeCanon(n spec.CanonNode) string {
	enc, err := n.Encode()
	if err != nil {
		// Unreachable because canonTextOrHex and canonLabel only emit valid UTF-8 and uint/list nodes.
		panic(fmt.Sprintf("cost: canonical share key encoding failed: %v", err))
	}
	return string(enc)
}

func (k ShareKey) canonicalKey() string {
	return mustEncodeCanon(spec.CList(
		canonTextOrHex(k.Op),
		canonTextOrHex(k.Params),
		canonTextOrHex(k.InputID),
		spec.CUint(k.Revision),
		canonTextOrHex(k.Authority),
		canonLabel(k.Label),
		spec.CUint(k.Generation),
	))
}

func (k ShareKey) baseKey() string {
	return mustEncodeCanon(spec.CList(
		canonTextOrHex(k.Op),
		canonTextOrHex(k.Params),
		canonTextOrHex(k.InputID),
		spec.CUint(k.Revision),
		spec.CUint(k.Generation),
	))
}

// ShareTable deduplicates pure total computations by 7-field ShareKey,
// rejects cross-audience reuse with F4-FLOW, and tracks unique computations
// separately from materialized occurrences.
type ShareTable struct {
	entries          map[string]any
	byBase           map[string][]ShareKey
	Computations     int
	Materializations int
}

// NewShareTable creates an empty ShareTable.
func NewShareTable() *ShareTable {
	return &ShareTable{
		entries: make(map[string]any),
		byBase:  make(map[string][]ShareKey),
	}
}

// GetOrCompute returns the shared value when all 7 fields of key match an existing
// entry, or evaluates fn once and stores it. Every call increments Materializations;
// only a miss increments Computations.
func (st *ShareTable) GetOrCompute(key ShareKey, fn func() any) (any, bool) {
	st.Materializations++
	ck := key.canonicalKey()
	if v, ok := st.entries[ck]; ok {
		return v, true
	}
	v := fn()
	st.entries[ck] = v
	bk := key.baseKey()
	st.byBase[bk] = append(st.byBase[bk], key)
	st.Computations++
	return v, false
}

// CheckReuse verifies whether a computation cached under existing may be reused
// by a consumer with requestedAuthority and requestedAudience.
// Returns F4-FLOW if the authority differs or existing.Label does not flow to requestedAudience.
func CheckReuse(existing ShareKey, requestedAuthority string, requestedAudience spec.Label, span spec.Span) *spec.Diag {
	if existing.Authority != requestedAuthority || !existing.Label.FlowsTo(requestedAudience) {
		return spec.NewDiag(
			spec.ErrFlow,
			span,
			"cross-audience reuse rejected: cached under authority=%q label=%s, requested authority=%q audience=%s",
			existing.Authority, existing.Label.String(), requestedAuthority, requestedAudience.String(),
		).WithWitness(fmt.Sprintf("from=%s to=%s", existing.Label.String(), requestedAudience.String()))
	}
	return nil
}

// AttachOrReject attempts to attach a consumer to an existing cached computation
// matching (Op, Params, InputID, Revision, Generation). If an existing entry exists
// under a different audience/authority that does not flow to key.Label, returns F4-FLOW.
func (st *ShareTable) AttachOrReject(key ShareKey, span spec.Span) (any, bool, *spec.Diag) {
	ck := key.canonicalKey()
	if v, ok := st.entries[ck]; ok {
		st.Materializations++
		return v, true, nil
	}
	bk := key.baseKey()
	for _, existing := range st.byBase[bk] {
		if diag := CheckReuse(existing, key.Authority, key.Label, span); diag != nil {
			return nil, false, diag
		}
	}
	return nil, false, nil
}

// Rect represents a 2D damage region on a visual surface.
type Rect struct {
	X, Y, W, H int
}

// Patch represents a scoped state delta from revision From to revision To.
type Patch struct {
	Scope spec.ScopeID
	From  uint64
	To    uint64
	Data  string
}

// ComposePatch composes two adjacent patches in the same scope.
// Rejects scope mismatch or non-adjacent revisions (p1.To != p2.From) with F4-SCOPE (T07-10).
func ComposePatch(p1, p2 Patch, span spec.Span) (Patch, *spec.Diag) {
	if p1.Scope != p2.Scope {
		return Patch{}, spec.NewDiag(
			spec.ErrScope,
			span,
			"cannot compose patches from different scopes: %q vs %q",
			p1.Scope, p2.Scope,
		).WithWitness(fmt.Sprintf("scope1=%s scope2=%s", p1.Scope, p2.Scope))
	}
	if p1.To != p2.From {
		return Patch{}, spec.NewDiag(
			spec.ErrScope,
			span,
			"cannot compose non-adjacent patches: %d->%d followed by %d->%d",
			p1.From, p1.To, p2.From, p2.To,
		).WithWitness(fmt.Sprintf("expected_from=%d got_from=%d", p1.To, p2.From))
	}
	return Patch{
		Scope: p1.Scope,
		From:  p1.From,
		To:    p2.To,
		Data:  p1.Data + "+" + p2.Data,
	}, nil
}

// PendingReplacement is a queued surface update bound to a specific generation.
type PendingReplacement struct {
	Generation uint64
	Value      string
	Damage     []Rect
}

// DelayedReply is an asynchronous reply bound to a specific generation.
type DelayedReply struct {
	Generation uint64
	DeliverAt  int64 // deterministic clock timestamp in ns
	Value      string
	Damage     []Rect
}

// Surface is a deterministic projection surface supporting coalescing (T07-07),
// atomic diamond commits (T07-08), damage tracking, and generation invalidation on Detach (T07-09).
type Surface struct {
	ID             string
	Generation     uint64
	Displayed      string
	HasDisplayed   bool
	Pending        *PendingReplacement
	DelayedReplies []DelayedReply
	Damage         []Rect
	CommitCount    int
	Detached       bool
	Hidden         bool
	DirtyMarker    bool
	Share          *ShareTable
}

// NewSurface creates an attached Surface at generation 1 with initial displayed value.
func NewSurface(id, initial string) *Surface {
	return &Surface{
		ID:           id,
		Generation:   1,
		Displayed:    initial,
		HasDisplayed: true,
		Share:        NewShareTable(),
	}
}

func rectContains(a, b Rect) bool {
	return b.X >= a.X && b.Y >= a.Y && b.X+b.W <= a.X+a.W && b.Y+b.H <= a.Y+a.H
}

func rectsCanCoalesce(a, b Rect) bool {
	ax2, ay2 := a.X+a.W, a.Y+a.H
	bx2, by2 := b.X+b.W, b.Y+b.H
	// Overlapping interior.
	if a.X < bx2 && b.X < ax2 && a.Y < by2 && b.Y < ay2 {
		return true
	}
	// Exact horizontal adjacency (same Y and H, touching X edges).
	if a.Y == b.Y && a.H == b.H && (ax2 == b.X || bx2 == a.X) {
		return true
	}
	// Exact vertical adjacency (same X and W, touching Y edges).
	if a.X == b.X && a.W == b.W && (ay2 == b.Y || by2 == a.Y) {
		return true
	}
	return false
}

func rectUnion(a, b Rect) Rect {
	x1 := a.X
	if b.X < x1 {
		x1 = b.X
	}
	y1 := a.Y
	if b.Y < y1 {
		y1 = b.Y
	}
	x2 := a.X + a.W
	if bx2 := b.X + b.W; bx2 > x2 {
		x2 = bx2
	}
	y2 := a.Y + a.H
	if by2 := b.Y + b.H; by2 > y2 {
		y2 = by2
	}
	return Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

// coalesceRects preserves all prior pending damage rects and merges incoming
// rects that are duplicate, contained, overlapping, or edge-adjacent without
// losing any damaged area.
func coalesceRects(existing, incoming []Rect) []Rect {
	out := make([]Rect, 0, len(existing)+len(incoming))
	addRect := func(r Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		for {
			merged := false
			for i := 0; i < len(out); i++ {
				if rectContains(out[i], r) {
					return
				}
				if rectContains(r, out[i]) || rectsCanCoalesce(out[i], r) {
					r = rectUnion(out[i], r)
					out = append(out[:i], out[i+1:]...)
					merged = true
					break
				}
			}
			if !merged {
				out = append(out, r)
				return
			}
		}
	}
	for _, r := range existing {
		addRect(r)
	}
	for _, r := range incoming {
		addRect(r)
	}
	return out
}

// Stage queues a replacement value for the current generation, coalescing any
// prior pending replacement and its damage rects before the next tick.
func (s *Surface) Stage(gen uint64, value string, damage ...Rect) bool {
	if s.Detached || gen != s.Generation {
		return false
	}
	if s.Hidden {
		s.DirtyMarker = true
	}
	var prevDamage []Rect
	if s.Pending != nil && s.Pending.Generation == gen {
		prevDamage = s.Pending.Damage
	}
	s.Pending = &PendingReplacement{
		Generation: gen,
		Value:      value,
		Damage:     coalesceRects(prevDamage, damage),
	}
	return true
}

// EnqueueDelayedReply schedules an asynchronous reply for delivery at deliverAt.
func (s *Surface) EnqueueDelayedReply(gen uint64, deliverAt int64, value string, damage ...Rect) bool {
	if s.Detached || gen != s.Generation {
		return false
	}
	s.DelayedReplies = append(s.DelayedReplies, DelayedReply{
		Generation: gen,
		DeliverAt:  deliverAt,
		Value:      value,
		Damage:     append([]Rect(nil), damage...),
	})
	return true
}

// Detach invalidates the current generation, cancels pending replacements and
// delayed replies, and marks the surface detached (T07-09).
func (s *Surface) Detach() {
	s.Detached = true
	s.Generation++
	s.Pending = nil
	s.DelayedReplies = nil
	s.Damage = nil
	s.DirtyMarker = false
}

// Tick advances the surface to deterministic timestamp nowNS, coalescing any
// due replies for the current generation in stable DeliverAt order and performing
// at most one atomic commit when visible.
// While Hidden, due replies are coalesced into Pending and DirtyMarker remains
// true without committing until unhidden.
// If the pending value equals the already-displayed value (e.g. A->B->A before tick),
// zero visual commits occur (T07-07).
func (s *Surface) Tick(nowNS int64) bool {
	if s.Detached {
		return false
	}
	if s.Pending != nil && s.Pending.Generation != s.Generation {
		s.Pending = nil
	}

	// Collect due delayed replies matching current generation and sort stably by DeliverAt.
	var due []DelayedReply
	remaining := s.DelayedReplies[:0]
	for _, r := range s.DelayedReplies {
		if r.Generation != s.Generation {
			continue
		}
		if r.DeliverAt <= nowNS {
			due = append(due, r)
		} else {
			remaining = append(remaining, r)
		}
	}
	s.DelayedReplies = remaining

	if len(due) > 1 {
		sort.SliceStable(due, func(i, j int) bool {
			return due[i].DeliverAt < due[j].DeliverAt
		})
	}
	for _, r := range due {
		var prevDamage []Rect
		if s.Pending != nil && s.Pending.Generation == r.Generation {
			prevDamage = s.Pending.Damage
		}
		s.Pending = &PendingReplacement{
			Generation: r.Generation,
			Value:      r.Value,
			Damage:     coalesceRects(prevDamage, r.Damage),
		}
		if s.Hidden {
			s.DirtyMarker = true
		}
	}

	if s.Pending == nil {
		return false
	}
	if s.Hidden {
		s.DirtyMarker = true
		return false
	}

	pending := s.Pending
	s.Pending = nil
	s.DirtyMarker = false

	if s.HasDisplayed && pending.Value == s.Displayed {
		// Coalesced back to displayed value: zero visual commits.
		return false
	}

	s.Displayed = pending.Value
	s.HasDisplayed = true
	s.Damage = append(s.Damage, pending.Damage...)
	s.CommitCount++
	return true
}

// ActiveHandles returns the number of outstanding pending replacements or delayed replies.
func (s *Surface) ActiveHandles() int {
	n := len(s.DelayedReplies)
	if s.Pending != nil {
		n++
	}
	return n
}

// Animation enforces a finite animation with both an absolute deadline and a sample cap,
// forbidding descendant restarts (Chapter 07).
type Animation struct {
	ID         string
	DeadlineNS int64
	MaxSamples uint64
	Samples    uint64
	Stopped    bool
}

// NewAnimation creates a finite Animation after checking prof.AllowAnimation.
// Compact hosts forbid animation (returning F4-BUDGET).
func NewAnimation(id string, deadlineNS int64, maxSamples uint64, prof spec.Profile, span spec.Span) (*Animation, *spec.Diag) {
	if !prof.AllowAnimation {
		return nil, spec.NewDiag(
			spec.ErrBudget,
			span,
			"profile %q forbids animation",
			prof.Name,
		).WithConstraint("allow_animation == true")
	}
	return &Animation{
		ID:         id,
		DeadlineNS: deadlineNS,
		MaxSamples: maxSamples,
	}, nil
}

// Step advances the animation by one sample at nowNS. Returns true if a sample
// was produced, or false once either the deadline or sample cap is reached.
func (a *Animation) Step(nowNS int64) bool {
	if a.Stopped {
		return false
	}
	if nowNS > a.DeadlineNS || a.Samples >= a.MaxSamples {
		a.Stopped = true
		return false
	}
	a.Samples++
	if a.Samples >= a.MaxSamples {
		a.Stopped = true
	}
	return true
}

// RequestChildRestart rejects any attempt by a descendant to restart the animation
// with F4-CAUSE (T07-04).
func (a *Animation) RequestChildRestart(childID string, span spec.Span) *spec.Diag {
	return spec.NewDiag(
		spec.ErrCause,
		span,
		"child %q cannot restart animation %q (budget renewal forbidden)",
		childID, a.ID,
	).WithWitness(fmt.Sprintf("%s -> restart(%s)", childID, a.ID))
}
