// Package actor schedules named Fari actors on local or migrated mailboxes.
// Each exchange returns a verified pair of Nexum receipts.
package actor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
)

type Message struct {
	From, To, Ticket string
	Receipt          link.Receipt
	Index            int
}

type Reply struct {
	Kind   string
	Tokens []uint16
	Line   int
}

type Result struct {
	From, To, Ticket  string
	Group             string `json:",omitempty"`
	Await             string `json:",omitempty"`
	Request, Response link.Receipt
	ReplyLine         int
}

// GroupOutcome summarizes verified replies from one group await in ascending
// member index order.
type GroupOutcome struct {
	Results []Result
	Replied int
	Members int
}

// Handler receives a private copy of the verified request. Handlers must
// honor cancellation and may not submit more work to their own mesh.
type Handler func(context.Context, Message) (Reply, error)

var (
	maxActors   = limits.V0.Actors
	maxTickets  = limits.V0.Tickets
	mailboxSize = limits.V0.MailboxDepth
)

var (
	actorName        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	indexedActorName = regexp.MustCompile(`^[a-z][a-z0-9_]*\[(0|[1-9][0-9]*)\]$`)
)

func validV1ActorName(s string) bool {
	return len(s) <= 64 && (actorName.MatchString(s) || indexedActorName.MatchString(s))
}

type actorBox struct {
	pool    string
	index   int
	handler Handler
	q       []*request
	head    int
	running bool
}

func (b *actorBox) queued() int {
	return len(b.q) - b.head
}

type Mesh struct {
	ctx     context.Context
	cancel  context.CancelFunc
	digest  string
	domain  string
	lim     limits.Limits
	v1      bool
	pool    *link.PairPool
	mu      sync.Mutex
	closed  bool
	boxes   map[string]*actorBox
	pools   map[string]int
	tickets map[string]bool
	groups  map[string]bool
	workers sync.WaitGroup
}

type request struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	from, to, ticket, kind string
	tokens                 []uint16
	dispatch               func(context.Context) (Result, error)
	taken                  atomic.Bool
	ready                  chan struct{}
	result                 Result
	err                    error
}

// Future shares its single consumption right even when copied by value.
type Future struct{ req *request }

// GroupFuture tracks a single group send across N pool members and shares its
// single consumption right.
type GroupFuture struct {
	ticket  string
	toPool  string
	members int
	futures []*Future
	taken   atomic.Bool
}

// NewMesh binds a v0 run to the program digest and the caller's lifetime.
func NewMesh(ctx context.Context, digest string) (*Mesh, error) {
	return newMesh(ctx, digest, limits.V0, false, "fari/actor/1")
}

// NewMeshV1 binds a v1 run (Fari 2 / fari/actor/2) to the program digest and
// the caller's lifetime.
func NewMeshV1(ctx context.Context, digest string) (*Mesh, error) {
	return newMesh(ctx, digest, limits.V1, true, "fari/actor/2")
}

func newMesh(ctx context.Context, digest string, lim limits.Limits, v1 bool, domain string) (*Mesh, error) {
	if ctx == nil {
		return nil, errors.New("missing mesh context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(digest) != 64 {
		return nil, errors.New("expected a SHA-256 hex digest")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, errors.New("invalid program digest")
	}
	run, cancel := context.WithCancel(ctx)
	var pool *link.PairPool
	if v1 {
		var err error
		pool, err = link.NewPairPoolV1(run, 0)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	m := &Mesh{
		ctx:     run,
		cancel:  cancel,
		digest:  digest,
		domain:  domain,
		lim:     lim,
		v1:      v1,
		pool:    pool,
		boxes:   make(map[string]*actorBox),
		pools:   make(map[string]int),
		tickets: make(map[string]bool),
		groups:  make(map[string]bool),
	}
	context.AfterFunc(run, func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
	})
	return m, nil
}

// Spawn starts one serial worker. Other actors may run concurrently.
func (m *Mesh) Spawn(name string, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return context.Canceled
	}
	if !actorName.MatchString(name) || handler == nil {
		return errors.New("invalid actor name or handler")
	}
	if m.boxes[name] != nil || m.pools[name] > 0 {
		return fmt.Errorf("duplicate actor %q", name)
	}
	if len(m.boxes) >= m.lim.Actors {
		return errors.New("actor limit exceeded")
	}
	m.boxes[name] = &actorBox{handler: handler}
	return nil
}

// SpawnPool registers N independent pool members named name[0] .. name[N-1],
// sharing handler and receiving their 0-based index in Message.Index.
func (m *Mesh) SpawnPool(name string, count int, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return context.Canceled
	}
	if !m.v1 {
		return errors.New("actor pools require v1 mesh")
	}
	if !actorName.MatchString(name) || handler == nil {
		return errors.New("invalid actor pool name or handler")
	}
	if count < 1 || count > m.lim.Actors {
		return fmt.Errorf("pool size %d out of range [1, %d]", count, m.lim.Actors)
	}
	if len(fmt.Sprintf("%s[%d]", name, count-1)) > 64 {
		return fmt.Errorf("pool member name %s[%d] exceeds 64 characters", name, count-1)
	}
	if m.boxes[name] != nil || m.pools[name] > 0 {
		return fmt.Errorf("duplicate actor or pool %q", name)
	}
	if len(m.boxes)+count > m.lim.Actors {
		return errors.New("actor limit exceeded")
	}
	for i := range count {
		member := fmt.Sprintf("%s[%d]", name, i)
		if m.boxes[member] != nil {
			return fmt.Errorf("duplicate actor %q", member)
		}
	}
	m.pools[name] = count
	for i := range count {
		member := fmt.Sprintf("%s[%d]", name, i)
		m.boxes[member] = &actorBox{pool: name, index: i, handler: handler}
	}
	return nil
}

func actorSymbols(tokens []uint16) bool {
	return validSymbols(tokens, limits.V0.FrameSymbols)
}

func validSymbols(tokens []uint16, maxFrame int) bool {
	if len(tokens) > maxFrame {
		return false
	}
	for _, v := range tokens {
		if v > 15 {
			return false
		}
	}
	return true
}

func (m *Mesh) validName(s string) bool {
	if m.v1 {
		return validV1ActorName(s)
	}
	return actorName.MatchString(s)
}

func (m *Mesh) enqueueLocked(box *actorBox, req *request) {
	box.q = append(box.q, req)
	if !box.running {
		box.running = true
		m.workers.Go(func() {
			m.drainBox(box)
		})
	}
}

func (m *Mesh) drainBox(box *actorBox) {
	for {
		m.mu.Lock()
		if box.head >= len(box.q) {
			box.q = box.q[:0]
			box.head = 0
			box.running = false
			m.mu.Unlock()
			return
		}
		req := box.q[box.head]
		box.q[box.head] = nil
		box.head++
		if box.head == len(box.q) {
			box.q = box.q[:0]
			box.head = 0
		} else if box.head >= 64 && box.head*2 >= len(box.q) {
			remaining := len(box.q) - box.head
			copy(box.q, box.q[box.head:])
			clear(box.q[remaining:])
			box.q = box.q[:remaining]
			box.head = 0
		}
		m.mu.Unlock()
		req.run(m.digest, m.domain, m.lim.FrameSymbols, box.index, box.handler, m.pool)
	}
}

// Send takes ownership of a copy of the symbols and never waits for space.
// Only accepted submissions consume a ticket.
func (m *Mesh) Send(from, to, ticket, kind string, tokens []uint16) (*Future, error) {
	return m.send(from, to, ticket, kind, tokens, nil)
}

// The same FIFO, deadline and single-consumption rules apply after migration.
func (m *Mesh) send(from, to, ticket, kind string, tokens []uint16, dispatch func(context.Context) (Result, error)) (*Future, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed {
		return nil, context.Canceled
	}
	if from == to || !m.validName(from) || !m.validName(to) || m.boxes[from] == nil || m.boxes[to] == nil {
		return nil, errors.New("expected two distinct spawned actors")
	}
	if !m.validName(ticket) || m.tickets[ticket] || m.groups[ticket] {
		return nil, errors.New("invalid or duplicate actor ticket")
	}
	if m.v1 {
		if base, _, ok := strings.Cut(ticket, "["); ok && m.groups[base] {
			return nil, errors.New("invalid or duplicate actor ticket")
		}
	}
	if len(m.tickets) >= m.lim.Tickets {
		return nil, errors.New("actor submission limit exceeded")
	}
	if (kind != "say" && kind != "teach") || len(tokens) < 1 || !validSymbols(tokens, m.lim.FrameSymbols) {
		return nil, fmt.Errorf("expected say or teach with 1..%d symbols", m.lim.FrameSymbols)
	}
	box := m.boxes[to]
	if box.queued() >= m.lim.MailboxDepth {
		return nil, fmt.Errorf("mailbox full for %q", to)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	req := &request{dispatch: dispatch, ctx: ctx, cancel: cancel, from: from, to: to, ticket: ticket, kind: kind, tokens: slices.Clone(tokens), ready: make(chan struct{})}
	m.tickets[ticket] = true
	m.enqueueLocked(box, req)
	return &Future{req}, nil
}

// SendGroup atomically admits one ticket per member of pool toPool, charged
// against the mesh ticket cap and each member's mailbox depth.
func (m *Mesh) SendGroup(from, toPool, ticket, kind string, tokens []uint16) (*GroupFuture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed {
		return nil, context.Canceled
	}
	if !m.v1 {
		return nil, errors.New("group send requires v1 mesh")
	}
	fromBox := m.boxes[from]
	n := m.pools[toPool]
	if !m.validName(from) || fromBox == nil || n <= 0 {
		return nil, errors.New("expected spawned sender and spawned destination pool")
	}
	if fromBox.pool == toPool {
		return nil, errors.New("pool member cannot group-send to its own pool")
	}
	if !actorName.MatchString(ticket) || m.groups[ticket] || m.tickets[ticket] {
		return nil, errors.New("invalid or duplicate group ticket")
	}
	if len(fmt.Sprintf("%s[%d]", ticket, n-1)) > 64 {
		return nil, fmt.Errorf("group ticket %s[%d] exceeds 64 characters", ticket, n-1)
	}
	if len(m.tickets)+n > m.lim.Tickets {
		return nil, errors.New("actor submission limit exceeded")
	}
	if (kind != "say" && kind != "teach") || len(tokens) < 1 || !validSymbols(tokens, m.lim.FrameSymbols) {
		return nil, fmt.Errorf("expected say or teach with 1..%d symbols", m.lim.FrameSymbols)
	}
	memberNames := make([]string, n)
	memberBoxes := make([]*actorBox, n)
	memberTickets := make([]string, n)
	for i := range n {
		member := fmt.Sprintf("%s[%d]", toPool, i)
		box := m.boxes[member]
		if box == nil {
			return nil, fmt.Errorf("missing pool member %q", member)
		}
		if box.queued() >= m.lim.MailboxDepth {
			return nil, fmt.Errorf("mailbox full for %q", member)
		}
		mt := fmt.Sprintf("%s[%d]", ticket, i)
		if m.tickets[mt] {
			return nil, fmt.Errorf("duplicate actor ticket %q", mt)
		}
		memberNames[i] = member
		memberBoxes[i] = box
		memberTickets[i] = mt
	}
	sharedTokens := slices.Clone(tokens)
	futures := make([]*Future, n)
	m.groups[ticket] = true
	for i := range n {
		ctx, cancel := context.WithCancel(m.ctx)
		req := &request{
			ctx:    ctx,
			cancel: cancel,
			from:   from,
			to:     memberNames[i],
			ticket: memberTickets[i],
			kind:   kind,
			tokens: sharedTokens,
			ready:  make(chan struct{}),
		}
		m.tickets[memberTickets[i]] = true
		m.enqueueLocked(memberBoxes[i], req)
		futures[i] = &Future{req}
	}
	return &GroupFuture{ticket: ticket, toPool: toPool, members: n, futures: futures}, nil
}

// Ticket returns the group ticket name.
func (g *GroupFuture) Ticket() string {
	if g == nil {
		return ""
	}
	return g.ticket
}

// Members returns the pool size N for this group exchange.
func (g *GroupFuture) Members() int {
	if g == nil {
		return 0
	}
	return g.members
}

func (g *GroupFuture) cancelAll() {
	for _, f := range g.futures {
		if f != nil && f.req != nil {
			f.req.taken.Store(true)
			f.req.cancel()
		}
	}
}

func withRoundTimeout(ctx context.Context, within time.Duration) (context.Context, context.CancelFunc, error) {
	if ctx == nil {
		return nil, nil, errors.New("missing await context")
	}
	if within < 0 {
		return nil, nil, errors.New("within duration must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if within > 0 {
		c, cancel := context.WithTimeout(ctx, within)
		return c, cancel, nil
	}
	c, cancel := context.WithCancel(ctx)
	return c, cancel, nil
}

// AwaitAll waits for all N pool members to return verified replies with
// identical Response.Tokens. Any failure, timeout, or disagreement fails.
func (g *GroupFuture) AwaitAll(ctx context.Context, within time.Duration) (GroupOutcome, error) {
	if g == nil || len(g.futures) == 0 || !g.taken.CompareAndSwap(false, true) {
		return GroupOutcome{}, errors.New("missing or consumed actor group future")
	}
	defer g.cancelAll()
	roundCtx, roundCancel, err := withRoundTimeout(ctx, within)
	if err != nil {
		return GroupOutcome{Members: g.members}, err
	}
	defer roundCancel()

	n := len(g.futures)
	results := make([]Result, n)
	errs := make([]error, n)
	done := make(chan int, n)
	var wg sync.WaitGroup
	for i, f := range g.futures {
		wg.Add(1)
		go func(idx int, fut *Future) {
			defer wg.Done()
			res, err := fut.Await(roundCtx)
			results[idx] = res
			errs[idx] = err
			done <- idx
		}(i, f)
	}
	var firstErr error
	replied := 0
	for range n {
		idx := <-done
		if errs[idx] != nil {
			if firstErr == nil {
				firstErr = errs[idx]
				roundCancel()
			}
		} else {
			results[idx].Group = g.ticket
			results[idx].Await = "all"
			replied++
		}
	}
	wg.Wait()
	if firstErr != nil {
		return GroupOutcome{Replied: replied, Members: n}, fmt.Errorf("await %s all: %w", g.ticket, firstErr)
	}
	if err := ctx.Err(); err != nil {
		return GroupOutcome{Replied: replied, Members: n}, err
	}
	expected := results[0].Response.Tokens
	for i := 1; i < n; i++ {
		if !slices.Equal(results[i].Response.Tokens, expected) {
			return GroupOutcome{Replied: n, Members: n}, fmt.Errorf("await %s all: member %d disagreed", g.ticket, i)
		}
	}
	return GroupOutcome{Results: results, Replied: n, Members: n}, nil
}

// AwaitAny waits for the first verified reply before the round deadline,
// cancels all remaining futures, and returns 1 result (or 0 if none arrived).
func (g *GroupFuture) AwaitAny(ctx context.Context, within time.Duration) (GroupOutcome, error) {
	if g == nil || len(g.futures) == 0 || !g.taken.CompareAndSwap(false, true) {
		return GroupOutcome{}, errors.New("missing or consumed actor group future")
	}
	defer g.cancelAll()
	roundCtx, roundCancel, err := withRoundTimeout(ctx, within)
	if err != nil {
		return GroupOutcome{Members: g.members}, err
	}
	defer roundCancel()

	n := len(g.futures)
	results := make([]Result, n)
	errs := make([]error, n)
	done := make(chan int, n)
	var wg sync.WaitGroup
	for i, f := range g.futures {
		wg.Add(1)
		go func(idx int, fut *Future) {
			defer wg.Done()
			res, err := fut.Await(roundCtx)
			results[idx] = res
			errs[idx] = err
			done <- idx
		}(i, f)
	}
	winnerIdx := -1
	for range n {
		idx := <-done
		if winnerIdx == -1 && errs[idx] == nil {
			winnerIdx = idx
			roundCancel()
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return GroupOutcome{Members: n}, err
	}
	if winnerIdx == -1 {
		return GroupOutcome{Replied: 0, Members: n}, nil
	}
	winner := results[winnerIdx]
	winner.Group = g.ticket
	winner.Await = "any"
	return GroupOutcome{Results: []Result{winner}, Replied: 1, Members: n}, nil
}

// AwaitSettled waits until every member finishes or the round deadline expires,
// canceling stragglers and returning all verified replies in ascending index order.
func (g *GroupFuture) AwaitSettled(ctx context.Context, within time.Duration) (GroupOutcome, error) {
	return g.awaitSettled(ctx, within, "tally")
}

func (g *GroupFuture) awaitSettled(ctx context.Context, within time.Duration, mode string) (GroupOutcome, error) {
	if g == nil || len(g.futures) == 0 || !g.taken.CompareAndSwap(false, true) {
		return GroupOutcome{}, errors.New("missing or consumed actor group future")
	}
	defer g.cancelAll()
	roundCtx, roundCancel, err := withRoundTimeout(ctx, within)
	if err != nil {
		return GroupOutcome{Members: g.members}, err
	}
	defer roundCancel()

	n := len(g.futures)
	results := make([]Result, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i, f := range g.futures {
		wg.Add(1)
		go func(idx int, fut *Future) {
			defer wg.Done()
			res, err := fut.Await(roundCtx)
			results[idx] = res
			errs[idx] = err
		}(i, f)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return GroupOutcome{Members: n}, err
	}
	verified := make([]Result, 0, n)
	for i := range n {
		if errs[i] == nil {
			r := results[i]
			r.Group = g.ticket
			r.Await = mode
			verified = append(verified, r)
		}
	}
	return GroupOutcome{Results: verified, Replied: len(verified), Members: n}, nil
}

// AwaitCount collects verified replies before the round deadline and counts how
// many equal target. Failed or late members are omitted without failing.
func (g *GroupFuture) AwaitCount(ctx context.Context, target []uint16, within time.Duration) (int, GroupOutcome, error) {
	out, err := g.awaitSettled(ctx, within, "count")
	if err != nil {
		return 0, out, err
	}
	matched := 0
	for _, r := range out.Results {
		if slices.Equal(r.Response.Tokens, target) {
			matched++
		}
	}
	return matched, out, nil
}

// Await consumes the future on success, failure or timeout. Canceling a wait
// also withdraws queued work or signals a running handler to stop.
func (f *Future) Await(ctx context.Context) (Result, error) {
	if f == nil || f.req == nil || !f.req.taken.CompareAndSwap(false, true) {
		return Result{}, errors.New("missing or consumed actor future")
	}
	req := f.req
	defer req.cancel()
	if ctx == nil {
		return Result{}, errors.New("missing await context")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-req.ready:
		return req.result, req.err
	case <-req.ctx.Done():
		// Completion also releases the request context, after publishing.
		select {
		case <-req.ready:
			return req.result, req.err
		default:
			return Result{}, req.ctx.Err()
		}
	}
}

// SessionStats returns shared Comlink handset session counters for v1 meshes
// (zero values for v0 meshes, which open a disposable handset pair per ticket).
func (m *Mesh) SessionStats() link.PairPoolStats {
	if m == nil || m.pool == nil {
		return link.PairPoolStats{}
	}
	return m.pool.Stats()
}

// Close cancels outstanding calls and joins all workers. It is idempotent.
func (m *Mesh) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.workers.Wait()
	if m.pool != nil {
		m.pool.Close()
	}
}

func (r *request) run(digest, domain string, frameSymbols, index int, handler Handler, pool *link.PairPool) {
	defer func() {
		if recover() != nil {
			r.err = errors.New("actor handler panicked")
		}
		if r.err != nil {
			r.result = Result{}
		}
		close(r.ready)
		r.cancel()
	}()
	if r.err = r.ctx.Err(); r.err != nil {
		return
	}
	if r.dispatch != nil {
		r.result, r.err = r.dispatch(r.ctx)
		return
	}
	binding := sha256.Sum256([]byte(strings.Join([]string{domain, digest, r.from, r.to, r.ticket}, "\x00")))
	bindingHex := hex.EncodeToString(binding[:])
	var handlerErr error
	invoke := func(received link.Receipt) (Reply, error) {
		if err := r.ctx.Err(); err != nil {
			return Reply{}, err
		}
		msg := Message{From: r.from, To: r.to, Ticket: r.ticket, Receipt: received, Index: index}
		msg.Receipt.Tokens = slices.Clone(received.Tokens)
		reply, err := handler(r.ctx, msg)
		if err != nil {
			handlerErr = err
			return Reply{}, err
		}
		if err := r.ctx.Err(); err != nil {
			return Reply{}, err
		}
		if reply.Kind != "echo" && reply.Kind != "refer" && reply.Kind != "which" {
			return Reply{}, errors.New("expected echo, refer or which reply")
		}
		if reply.Line < 1 || !validSymbols(reply.Tokens, frameSymbols) {
			return Reply{}, fmt.Errorf("expected a positive reply line and up to %d Fari symbols", frameSymbols)
		}
		return reply, nil
	}
	if pool != nil {
		var replyLine int
		var received, response link.Receipt
		received, response, r.err = pool.Exchange(r.ctx, bindingHex, r.kind, r.tokens, func(rec link.Receipt) (string, []uint16, error) {
			reply, err := invoke(rec)
			if err != nil {
				return "", nil, err
			}
			replyLine = reply.Line
			return reply.Kind, reply.Tokens, nil
		})
		if r.err == nil {
			r.result = Result{From: r.from, To: r.to, Ticket: r.ticket, Request: received, Response: response, ReplyLine: replyLine}
		}
	} else {
		r.err = link.WithPairContext(r.ctx, bindingHex, func(pair *link.Pair) error {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			received, err := pair.Send("a", r.kind, r.tokens, "")
			if err != nil {
				return err
			}
			reply, err := invoke(received)
			if err != nil {
				return err
			}
			response, err := pair.Send("b", reply.Kind, reply.Tokens, received.ID)
			if err != nil {
				return err
			}
			r.result = Result{From: r.from, To: r.to, Ticket: r.ticket, Request: received, Response: response, ReplyLine: reply.Line}
			return r.ctx.Err()
		})
	}
	if r.err != nil && handlerErr == nil {
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			r.err = ctxErr
		}
	}
}
