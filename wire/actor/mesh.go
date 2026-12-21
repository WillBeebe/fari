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

	"github.com/WillBeebe/fari/wire/internal/roundpolicy"
	"github.com/WillBeebe/fari/wire/internal/schedule"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/link"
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
	maxPools    = limits.V0.Actors
	maxThreads  = limits.V0.Actors
	maxTickets  = limits.V0.Tickets
	mailboxSize = limits.V0.MailboxDepth
)

// SpawnOptions configures an actor's thread pool and handler concurrency.
// Zero values reserve a serial FIFO lane with one handler at a time.
type SpawnOptions struct {
	Pool    string
	Threads int
}

var (
	actorName        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	indexedActorName = regexp.MustCompile(`^[a-z][a-z0-9_]*\[(0|[1-9][0-9]*)\]$`)
)

func validV1ActorName(s string) bool {
	return len(s) <= 64 && (actorName.MatchString(s) || indexedActorName.MatchString(s))
}

type workerPool = schedule.Pool[*request]

type actorBox struct {
	name, pool string
	index      int
	handler    Handler
	tp         *workerPool
	limit      int
}

func (b *actorBox) queued() int { return b.tp.Pending(b.name) }

// The actor domain commits to the program's alphabet independently of the
// transport version. Fari 2 and 3 share the same capacity limits.
type actorVersion string

const (
	actorV0 actorVersion = "fari/actor/1"
	actorV1 actorVersion = "fari/actor/2"
	actor64 actorVersion = "fari/actor/3"
)

func (v actorVersion) limits() limits.Limits {
	if v == actorV1 || v == actor64 {
		return limits.V1
	}
	return limits.V0
}

// HandlerError wraps an error returned directly by an actor's message handler.
type HandlerError struct {
	Err error
}

func (e *HandlerError) Error() string { return e.Err.Error() }
func (e *HandlerError) Unwrap() error { return e.Err }

// IsHandlerError reports whether err originated from an actor handler callback.
func IsHandlerError(err error) bool {
	var he *HandlerError
	return errors.As(err, &he)
}

// WireError wraps an uncatchable wire, signature, frame-integrity, or transport error.
type WireError struct {
	Err error
}

func (e *WireError) Error() string { return e.Err.Error() }
func (e *WireError) Unwrap() error { return e.Err }

// IsWireError reports whether err originated from wire, signature, or transport handling.
func IsWireError(err error) bool {
	var we *WireError
	return errors.As(err, &we)
}

type exchangeFn func(
	ctx context.Context,
	binding, reqKind string,
	reqTokens []uint16,
	handle func(link.Receipt) (replyKind string, replyTokens []uint16, err error),
) (link.Receipt, link.Receipt, error)

// BindingDigest returns the lowercase SHA-256 hex exchange binding for one
// actor ticket. When parent is non-empty, "parent="+parent is bound between
// digest and from so child exchanges commit to their parent receipt digest.
func BindingDigest(domain, digest, parent, from, to, ticket string) string {
	var sum [sha256.Size]byte
	if parent != "" {
		sum = sha256.Sum256([]byte(strings.Join([]string{domain, digest, "parent=" + parent, from, to, ticket}, "\x00")))
	} else {
		sum = sha256.Sum256([]byte(strings.Join([]string{domain, digest, from, to, ticket}, "\x00")))
	}
	return hex.EncodeToString(sum[:])
}

type Mesh struct {
	ctx          context.Context
	cancel       context.CancelFunc
	stopAfter    func() bool
	stopOnce     sync.Once
	digest       string
	domain       actorVersion
	lim          limits.Limits
	pool         *link.PairPool
	testExchange exchangeFn
	mu           sync.Mutex
	closed       bool
	boxes        map[string]*actorBox
	pools        map[string]int
	threadPools  map[string]*workerPool
	unpooled     *workerPool
	threads      int
	tickets      map[string]bool
	groups       map[string]bool
}

type request struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	from, to, ticket, kind string
	parent                 string
	tokens                 []uint16
	box                    *actorBox
	dispatch               func(context.Context) (Result, error)
	taken                  atomic.Bool
	ready                  chan struct{}
	round                  *groupCompletion
	groupDone              chan<- int
	groupIdx               int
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
	round   *groupCompletion
	done    chan int
}

// All copies of a group share a single settlement right. Publish an any
// winner when verification finishes, even if AwaitAny has not started yet.
// The first successful publication (or last failure) closes ready.
type groupCompletion struct {
	meshDone  <-chan struct{}
	taken     atomic.Bool
	mu        sync.Mutex
	ready     chan struct{}
	remaining int
	winner    *request
	verified  time.Time
}

func (r *request) publish() {
	if g := r.round; g != nil {
		g.mu.Lock()
		if g.winner == nil {
			g.remaining--
			if r.err == nil {
				g.winner = r
				g.verified = time.Now()
			}
			if g.winner != nil || g.remaining == 0 {
				close(g.ready)
			}
		}
		g.mu.Unlock()
	}
	close(r.ready)
	r.cancel()
	if r.groupDone != nil {
		r.groupDone <- r.groupIdx
	}
}

// NewMesh binds a v0 run to the program digest and the caller's lifetime.
func NewMesh(ctx context.Context, digest string) (*Mesh, error) {
	return newMesh(ctx, digest, actorV0)
}

// NewMeshV1 binds a v1 run (Fari 2 / fari/actor/2) to the program digest and
// the caller's lifetime.
func NewMeshV1(ctx context.Context, digest string) (*Mesh, error) {
	return newMesh(ctx, digest, actorV1)
}

// NewMesh64 binds a Fari 3 run to a 64-symbol dialogue and the caller's lifetime.
func NewMesh64(ctx context.Context, digest string) (*Mesh, error) {
	return newMesh(ctx, digest, actor64)
}

func newMesh(ctx context.Context, digest string, version actorVersion) (*Mesh, error) {
	lim := version.limits()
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
	if version != actorV0 {
		open := link.NewPairPoolV1
		if version == actor64 {
			open = link.NewPairPool64
		}
		var err error
		pool, err = open(run, 0)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	m := &Mesh{
		ctx:         run,
		cancel:      cancel,
		digest:      digest,
		domain:      version,
		lim:         lim,
		pool:        pool,
		boxes:       make(map[string]*actorBox),
		pools:       make(map[string]int),
		threadPools: make(map[string]*workerPool),
		tickets:     make(map[string]bool),
		groups:      make(map[string]bool),
	}
	// Each private actor reserves its full width, so every unpooled
	// actor can run at once without allocating thousands of idle pools.
	m.unpooled = schedule.New(&m.mu, lim.Actors, m.runRequest)
	m.stopAfter = context.AfterFunc(run, m.stop)
	return m, nil
}

func (m *Mesh) closedErrLocked() error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return context.Canceled
	}
	return nil
}

func (m *Mesh) runRequest(req *request) {
	req.run(m.digest, m.domain, m.lim.FrameSymbols, req.box.index, req.box.handler, m.pool, m.testExchange)
}

// AddPool creates a named fixed-size thread pool (1..lim.Actors workers) shared
// by actors spawned with SpawnOptions.Pool. Total threads across all named
// pools and unpooled actors are bounded to lim.Actors (64 for v0, 16384 for v1).
// Pool workers are spawned lazily up to size as runnable work arrives.
func (m *Mesh) AddPool(name string, size int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.closedErrLocked(); err != nil {
		return err
	}
	if !actorName.MatchString(name) {
		return errors.New("invalid thread pool name")
	}
	if size < 1 || size > m.lim.Actors {
		return fmt.Errorf("expected pool size from 1 to %d", m.lim.Actors)
	}
	if m.threadPools[name] != nil {
		return fmt.Errorf("duplicate thread pool %q", name)
	}
	if m.boxes[name] != nil || m.pools[name] > 0 {
		return fmt.Errorf("thread pool %q conflicts with actor", name)
	}
	if len(m.threadPools) >= m.lim.Actors {
		return errors.New("thread pool limit exceeded")
	}
	if size > m.lim.Actors-m.threads {
		return errors.New("worker thread limit exceeded")
	}
	m.threadPools[name] = schedule.New(&m.mu, size, m.runRequest)
	m.threads += size
	return nil
}

// HasPool reports whether a named thread pool exists in this mesh.
func (m *Mesh) HasPool(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.threadPools[name] != nil
}

// Spawn starts one serial worker. Other actors may run concurrently.
func (m *Mesh) Spawn(name string, handler Handler) error {
	return m.SpawnWith(name, SpawnOptions{}, handler)
}

// SpawnWith registers an actor on a named thread pool or a private worker pool
// sized to opts.Threads (default 1). Actors with Threads > 1 may invoke handler
// concurrently and must be safe for concurrent use without mutable per-sender state.
func (m *Mesh) SpawnWith(name string, opts SpawnOptions, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.closedErrLocked(); err != nil {
		return err
	}
	if !actorName.MatchString(name) || handler == nil {
		return errors.New("invalid actor name or handler")
	}
	if m.boxes[name] != nil || m.pools[name] > 0 {
		return fmt.Errorf("duplicate actor %q", name)
	}
	if m.threadPools[name] != nil {
		return fmt.Errorf("actor %q conflicts with thread pool", name)
	}
	if len(m.boxes) >= m.lim.Actors {
		return errors.New("actor limit exceeded")
	}
	tp, threads, err := m.assignThreads(name, 1, opts)
	if err != nil {
		return err
	}
	m.boxes[name] = &actorBox{name: name, handler: handler, tp: tp, limit: threads}
	return nil
}

// assignThreads charges private widths once. Named pools reserve their
// budget at declaration, regardless of the number of actors that share it.
func (m *Mesh) assignThreads(name string, count int, opts SpawnOptions) (*workerPool, int, error) {
	threads := opts.Threads
	if threads == 0 {
		threads = 1
	}
	if threads < 1 || threads > m.lim.Actors {
		return nil, 0, fmt.Errorf("expected actor threads from 1 to %d", m.lim.Actors)
	}
	if opts.Pool != "" {
		tp := m.threadPools[opts.Pool]
		if tp == nil {
			return nil, 0, fmt.Errorf("unknown thread pool %q", opts.Pool)
		}
		if threads > tp.Size() {
			return nil, 0, fmt.Errorf("actor %q threads (%d) exceed pool %q size (%d)", name, threads, opts.Pool, tp.Size())
		}
		return tp, threads, nil
	}
	if threads > (m.lim.Actors-m.threads)/count {
		return nil, 0, errors.New("worker thread limit exceeded")
	}
	m.threads += count * threads
	return m.unpooled, threads, nil
}

// SpawnPool registers N independent pool members named name[0] .. name[N-1],
// sharing handler and receiving their 0-based index in Message.Index.
func (m *Mesh) SpawnPool(name string, count int, handler Handler) error {
	return m.SpawnPoolWith(name, count, SpawnOptions{}, handler)
}

// SpawnPoolWith registers N independent pool members configured with opts.
// When opts.Pool is set, all members share that named thread pool (each up to
// opts.Threads concurrent handlers). When opts.Pool is empty, each member gets
// its own reserved width on the mesh scheduler.
func (m *Mesh) SpawnPoolWith(name string, count int, opts SpawnOptions, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.closedErrLocked(); err != nil {
		return err
	}
	if m.domain == actorV0 {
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
	if m.threadPools[name] != nil {
		return fmt.Errorf("actor pool %q conflicts with thread pool", name)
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
	tp, threads, err := m.assignThreads(name, count, opts)
	if err != nil {
		return err
	}
	m.pools[name] = count
	for i := range count {
		member := fmt.Sprintf("%s[%d]", name, i)
		m.boxes[member] = &actorBox{name: member, pool: name, index: i, handler: handler, tp: tp, limit: threads}
	}
	return nil
}

func actorSymbols(tokens []uint16) bool {
	return actorV0.validSymbols(tokens, limits.V0.FrameSymbols)
}

func (v actorVersion) validSymbols(tokens []uint16, maxFrame int) bool {
	if len(tokens) > maxFrame {
		return false
	}
	maxSymbol := uint16(15)
	if v == actor64 {
		maxSymbol = 63
	}
	for _, symbol := range tokens {
		if symbol > maxSymbol {
			return false
		}
	}
	return true
}

func (m *Mesh) validName(s string) bool {
	if m.domain != actorV0 {
		return validV1ActorName(s)
	}
	return actorName.MatchString(s)
}

func (m *Mesh) enqueueLocked(box *actorBox, req *request) {
	req.box = box
	box.tp.Push(box.name, box.limit, req)
}

// Send takes ownership of a copy of the symbols and never waits for space.
// Only accepted submissions consume a ticket.
func (m *Mesh) Send(from, to, ticket, kind string, tokens []uint16) (*Future, error) {
	return m.sendWithParent(from, to, ticket, kind, tokens, "", nil)
}

// SendWithParent submits a v1/Fari 3 ticket whose exchange binding commits to
// parent when parent is non-empty.
func (m *Mesh) SendWithParent(from, to, ticket, kind string, tokens []uint16, parent string) (*Future, error) {
	return m.sendWithParent(from, to, ticket, kind, tokens, parent, nil)
}

// The same FIFO, deadline and single-consumption rules apply after migration.
func (m *Mesh) send(from, to, ticket, kind string, tokens []uint16, dispatch func(context.Context) (Result, error)) (*Future, error) {
	return m.sendWithParent(from, to, ticket, kind, tokens, "", dispatch)
}

func (m *Mesh) sendWithParent(from, to, ticket, kind string, tokens []uint16, parent string, dispatch func(context.Context) (Result, error)) (*Future, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed {
		return nil, context.Canceled
	}
	if parent != "" {
		if m.domain == actorV0 {
			return nil, errors.New("parent binding requires v1 mesh")
		}
		if strings.ContainsRune(parent, '\x00') {
			return nil, errors.New("invalid parent binding")
		}
	}
	if from == to || !m.validName(from) || !m.validName(to) || m.boxes[from] == nil || m.boxes[to] == nil {
		return nil, errors.New("expected two distinct spawned actors")
	}
	if !m.validName(ticket) || m.tickets[ticket] || m.groups[ticket] {
		return nil, errors.New("invalid or duplicate actor ticket")
	}
	if m.domain != actorV0 {
		if base, _, ok := strings.Cut(ticket, "["); ok && m.groups[base] {
			return nil, errors.New("invalid or duplicate actor ticket")
		}
	}
	if len(m.tickets) >= m.lim.Tickets {
		return nil, errors.New("actor submission limit exceeded")
	}
	if (kind != "say" && kind != "teach") || len(tokens) < 1 || !m.domain.validSymbols(tokens, m.lim.FrameSymbols) {
		return nil, fmt.Errorf("expected say or teach with 1..%d symbols", m.lim.FrameSymbols)
	}
	box := m.boxes[to]
	if box.queued() >= m.lim.MailboxDepth {
		return nil, fmt.Errorf("mailbox full for %q", to)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	req := &request{dispatch: dispatch, ctx: ctx, cancel: cancel, from: from, to: to, ticket: ticket, kind: kind, parent: parent, tokens: slices.Clone(tokens), ready: make(chan struct{})}
	m.tickets[ticket] = true
	m.enqueueLocked(box, req)
	return &Future{req}, nil
}

// SendGroup atomically admits one ticket per member of pool toPool, charged
// against the mesh ticket cap and each member's mailbox depth.
func (m *Mesh) SendGroup(from, toPool, ticket, kind string, tokens []uint16) (*GroupFuture, error) {
	return m.SendGroupWithParent(from, toPool, ticket, kind, tokens, "")
}

// SendGroupWithParent atomically admits one v1/Fari 3 ticket per member of
// pool toPool, binding each member exchange to parent when parent is non-empty.
func (m *Mesh) SendGroupWithParent(from, toPool, ticket, kind string, tokens []uint16, parent string) (*GroupFuture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed {
		return nil, context.Canceled
	}
	if m.domain == actorV0 {
		return nil, errors.New("group send requires v1 mesh")
	}
	if parent != "" && strings.ContainsRune(parent, '\x00') {
		return nil, errors.New("invalid parent binding")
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
	if (kind != "say" && kind != "teach") || len(tokens) < 1 || !m.domain.validSymbols(tokens, m.lim.FrameSymbols) {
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
	round := &groupCompletion{meshDone: m.ctx.Done(), ready: make(chan struct{}), remaining: n}
	groupDone := make(chan int, n)
	m.groups[ticket] = true
	for i := range n {
		ctx, cancel := context.WithCancel(m.ctx)
		req := &request{
			ctx:       ctx,
			cancel:    cancel,
			from:      from,
			to:        memberNames[i],
			ticket:    memberTickets[i],
			kind:      kind,
			parent:    parent,
			tokens:    sharedTokens,
			ready:     make(chan struct{}),
			round:     round,
			groupDone: groupDone,
			groupIdx:  i,
		}
		m.tickets[memberTickets[i]] = true
		m.enqueueLocked(memberBoxes[i], req)
		futures[i] = &Future{req}
	}
	return &GroupFuture{ticket: ticket, toPool: toPool, members: n, futures: futures, round: round, done: groupDone}, nil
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
	if g == nil || g.round == nil || !g.round.taken.CompareAndSwap(false, true) {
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
	var firstErr error
	replied := 0
	for completed := 0; completed < n && firstErr == nil; {
		select {
		case <-roundCtx.Done():
			firstErr = roundCtx.Err()
		case idx := <-g.done:
			completed++
			req := g.futures[idx].req
			req.taken.Store(true)
			if req.err != nil {
				firstErr = req.err
			} else {
				res := req.result
				res.Group = g.ticket
				res.Await = "all"
				results[idx] = res
				replied++
			}
		}
	}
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
	if g == nil || g.round == nil || !g.round.taken.CompareAndSwap(false, true) {
		return GroupOutcome{}, errors.New("missing or consumed actor group future")
	}
	defer g.cancelAll()
	roundCtx, roundCancel, err := withRoundTimeout(ctx, within)
	if err != nil {
		return GroupOutcome{Members: g.members}, err
	}
	defer roundCancel()

	n := len(g.futures)
	select {
	case <-g.round.ready:
	case <-g.round.meshDone:
	case <-roundCtx.Done():
	}
	// A timer and a verified reply can both be ready when we wake up.
	// Compare the recorded completion instant with the round deadline.
	g.round.mu.Lock()
	first := g.round.winner
	if deadline, ok := roundCtx.Deadline(); ok && !g.round.verified.Before(deadline) {
		first = nil
	}
	g.round.mu.Unlock()
	fault := ctx.Err()
	outcome, err := roundpolicy.SettleAny(first != nil, fault != nil)
	if err != nil {
		return GroupOutcome{Members: n}, err
	}
	switch outcome {
	case roundpolicy.AnyOutcomeFault:
		return GroupOutcome{Members: n}, fault
	case roundpolicy.AnyOutcomeNoWinner:
		return GroupOutcome{Members: n}, nil
	case roundpolicy.AnyOutcomeWinner:
	default:
		return GroupOutcome{Members: n}, errors.New("invalid any outcome")
	}
	winner := first.result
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
	if g == nil || g.round == nil || !g.round.taken.CompareAndSwap(false, true) {
		return GroupOutcome{}, errors.New("missing or consumed actor group future")
	}
	defer g.cancelAll()
	roundCtx, roundCancel, err := withRoundTimeout(ctx, within)
	if err != nil {
		return GroupOutcome{Members: g.members}, err
	}
	defer roundCancel()

	n := len(g.futures)
	settled := make([]bool, n)
	for completed := 0; completed < n; {
		select {
		case <-roundCtx.Done():
			goto done
		case idx := <-g.done:
			completed++
			settled[idx] = true
			g.futures[idx].req.taken.Store(true)
		}
	}
done:
	if err := ctx.Err(); err != nil {
		return GroupOutcome{Members: n}, err
	}
	verified := make([]Result, 0, n)
	for i := range n {
		if !settled[i] {
			continue
		}
		req := g.futures[i].req
		if req.err != nil {
			if mode == "tally" && IsWireError(req.err) {
				return GroupOutcome{Members: n}, req.err
			}
			continue
		}
		r := req.result
		r.Group = g.ticket
		r.Await = mode
		verified = append(verified, r)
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

func (m *Mesh) stop() {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.cancel()
		m.closed = true
		drained := m.unpooled.Drain()
		for _, p := range m.threadPools {
			drained = append(drained, p.Drain()...)
		}
		err := m.ctx.Err()
		m.mu.Unlock()
		for _, req := range drained {
			req.err = err
			req.publish()
		}
	})
}

// Close cancels outstanding calls, drains queued futures and joins all workers.
// It is idempotent.
func (m *Mesh) Close() {
	m.stop()
	m.stopAfter()
	m.unpooled.Wait()
	for _, p := range m.threadPools {
		p.Wait()
	}
	if m.pool != nil {
		m.pool.Close()
	}
}

var errHandlerPanicked = errors.New("actor handler panicked")

func (r *request) run(digest string, version actorVersion, frameSymbols, index int, handler Handler, pool *link.PairPool, testExchange exchangeFn) {
	defer func() {
		if recover() != nil {
			r.err = errHandlerPanicked
		}
		if r.err != nil {
			r.result = Result{}
		}
		r.publish()
	}()
	if r.err = r.ctx.Err(); r.err != nil {
		return
	}
	// A callback can terminate its goroutine via runtime.Goexit. In that
	// case the deferred cleanup still needs to resolve a failed future.
	r.err = errHandlerPanicked
	if r.dispatch != nil {
		r.result, r.err = r.dispatch(r.ctx)
		return
	}
	bindingHex := BindingDigest(string(version), digest, r.parent, r.from, r.to, r.ticket)
	var handlerErr error
	var handlerFault bool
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
			handlerFault = true
			return Reply{}, errors.New("expected echo, refer or which reply")
		}
		if reply.Line < 1 || !version.validSymbols(reply.Tokens, frameSymbols) {
			handlerFault = true
			return Reply{}, fmt.Errorf("expected a positive reply line and up to %d Fari symbols", frameSymbols)
		}
		return reply, nil
	}
	if testExchange != nil || pool != nil {
		var replyLine int
		var received, response link.Receipt
		ex := testExchange
		if ex == nil {
			ex = pool.Exchange
		}
		received, response, r.err = ex(r.ctx, bindingHex, r.kind, r.tokens, func(rec link.Receipt) (string, []uint16, error) {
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
	if r.err != nil {
		switch {
		case handlerErr != nil:
			if !IsWireError(r.err) && !IsHandlerError(r.err) {
				r.err = &HandlerError{Err: r.err}
			}
		case handlerFault:
		case r.ctx.Err() != nil:
			r.err = r.ctx.Err()
		default:
			if !IsWireError(r.err) && !IsHandlerError(r.err) {
				r.err = &WireError{Err: r.err}
			}
		}
	}
}
