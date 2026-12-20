package actor

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/stage"
	"github.com/WillBeebe/fari/wire/timeline"
)

// HostFunc handles one verified request for a host-answered actor role.
type HostFunc func(context.Context, Incoming) (Reply, error)

// HostHandlers maps "<role>/<kind>" (for example "voice/say" or "judge/teach")
// to the host callback answering requests for that declared host slot.
type HostHandlers map[string]HostFunc

// Incoming is a single delivery. The role's handler can inspect its own
// snapshot and its previous verified request from this sender only.
type Incoming struct {
	Role, Kind, From, To                    string
	Tokens, Observation, Decision, Previous []uint16
	Confidence                              float64
	Index                                   int
}

type snapshot struct {
	observation, decision []uint16
	confidence            float64
}

// Script is the single owner of admission and await order. Each handler runs
// on a separate mailbox worker, with no access to the coordinator or its maps.
type Script struct {
	ctx          context.Context
	mesh         *Mesh
	source       string
	dir          string
	retain       int
	lim          limits.Limits
	v1           bool
	handle       func(Incoming) (Reply, error)
	hosts        HostHandlers
	hostSlots    map[string]bool
	seats        map[string]snapshot
	pools        map[string]int
	pending      map[string]*Future
	groupPending map[string]*GroupFuture
	groupStats   map[string]GroupOutcome
	seenTickets  map[string]bool
	completed    []Result
	started      bool
	groupAwaited bool
	life         *lifetime
	admitted     map[string]letter
	assignPool   map[string]string
	actorThreads map[string]int
	supervisors  map[string]bool
}

// Execute runs one bounded v0 program. No partial transcript is published on failure.
func Execute(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	return execute(context.Background(), args, out, stderr, digest, memory, retain, actorV0, program, handle, nil, false)
}

// ExecuteV1 runs one bounded Fari 2 (v1 / fari/actor/2) program.
func ExecuteV1(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	return execute(context.Background(), args, out, stderr, digest, memory, retain, actorV1, program, handle, nil, false)
}

// Execute64 runs a Fari 3 program with the 64-symbol alphabet.
func Execute64(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	return execute(context.Background(), args, out, stderr, digest, memory, retain, actor64, program, handle, nil, false)
}

// ExecuteV1WithHosts runs one bounded Fari 2 (v1 / fari/actor/2) program with
// host-answered actor role handlers keyed by "<role>/<kind>".
func ExecuteV1WithHosts(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error), hosts HostHandlers) error {
	return ExecuteV1WithHostsContext(context.Background(), args, out, stderr, digest, memory, retain, program, handle, hosts)
}

// ExecuteV1WithHostsContext runs ExecuteV1WithHosts bounded by ctx in addition
// to the -timeout flag.
func ExecuteV1WithHostsContext(ctx context.Context, args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error), hosts HostHandlers) error {
	if ctx == nil {
		return errors.New("missing execute context")
	}
	return execute(ctx, args, out, stderr, digest, memory, retain, actorV1, program, handle, hosts, true)
}

func execute(parentCtx context.Context, args []string, out, stderr io.Writer, digest, memory string, retain int, version actorVersion, program func(*Script) error, handle func(Incoming) (Reply, error), hosts HostHandlers, withHosts bool) error {
	if err := parentCtx.Err(); err != nil {
		return err
	}
	opts, err := ParseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if program == nil || (handle == nil && (!withHosts || len(hosts) == 0)) {
		return errors.New("missing actor program or message handler")
	}
	ctx, cancel := context.WithTimeout(parentCtx, opts.Timeout)
	defer cancel()
	if opts.Worker {
		if withHosts {
			return errors.New("host-answered actor roles do not support -worker mode")
		}
		return serveActor(ctx, opts, digest, version, handle)
	}
	dir := ""
	if memory != "" {
		if !actorName.MatchString(memory) || opts.Memory == "" || retain < 1 || retain > timeline.MaxIndexRows {
			return errors.New("named actor memory requires -memory DIR and a valid declaration")
		}
		dir = filepath.Join(opts.Memory, memory)
	} else if opts.Memory != "" || retain != 0 {
		return errors.New("this program has no actor memory")
	}

	mesh, err := newMesh(ctx, digest, version)
	if err != nil {
		return err
	}
	var life *lifetime
	if opts.Mailbox != "" {
		life, err = newLifetime(opts, digest)
		if err != nil {
			mesh.Close()
			return err
		}
		defer life.close()
	}
	defer mesh.Close()
	s := &Script{
		life:         life,
		ctx:          ctx,
		mesh:         mesh,
		dir:          dir,
		retain:       retain,
		lim:          mesh.lim,
		v1:           version != actorV0,
		handle:       handle,
		hosts:        maps.Clone(hosts),
		seats:        make(map[string]snapshot),
		pools:        make(map[string]int),
		pending:      make(map[string]*Future),
		groupPending: make(map[string]*GroupFuture),
		groupStats:   make(map[string]GroupOutcome),
		seenTickets:  make(map[string]bool),
	}
	if err := program(s); err != nil {
		return err
	}
	if err := s.validateHostHandlers(); err != nil {
		return err
	}
	if unawaited := len(s.pending) + len(s.groupPending); unawaited != 0 {
		return fmt.Errorf("%d unconsumed actor tickets", unawaited)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if life != nil {
		if err := life.finish(); err != nil {
			return err
		}
	}
	opts.Source = s.source
	return renderResults(s.completed, opts, out, version, s.groupAwaited)
}

// SetSource supplies the original program for audio before the first send.
// Generated programs bind these bytes to the same digest as their messages.
func (s *Script) SetSource(source string) error {
	if s.started || s.source != "" {
		return errors.New("set actor source once before sending")
	}
	if source == "" || len(source) > s.lim.SourceBytes || !utf8.ValidString(source) || strings.IndexByte(source, 0) >= 0 {
		return errors.New("invalid actor source")
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(source))) != s.mesh.digest {
		return errors.New("actor source does not match the program digest")
	}
	s.source = source
	return nil
}

func (s *Script) Spawn(name, role string) error {
	if !actorName.MatchString(name) || !actorName.MatchString(role) {
		return errors.New("invalid actor name or role")
	}
	if s.started {
		return errors.New("spawn all actors before sending")
	}
	if s.pools[name] > 0 {
		return fmt.Errorf("duplicate actor or pool %q", name)
	}
	pool := s.assignPool[name]
	threads := s.actorThreads[name]
	if threads == 0 {
		threads = 1
	}
	if s.life != nil {
		if s.hasHostRole(role) {
			return fmt.Errorf("spawn %s: host-answered role %q does not support -mailbox DIR", name, role)
		}
		if threads > 1 {
			return fmt.Errorf("spawn %s: multithreaded actors do not support -mailbox DIR", name)
		}
		if err := s.spawnDurable(name, role, pool); err != nil {
			return err
		}
		delete(s.assignPool, name)
		delete(s.actorThreads, name)
		return nil
	}
	local, err := s.snapshot(name)
	if err != nil {
		return err
	}
	// Single writer when threads == 1; multithreaded actors omit previous so
	// concurrent invocations remain race-free and deterministic across targets.
	var previous map[string][]uint16
	if threads == 1 {
		previous = make(map[string][]uint16)
	}
	err = s.mesh.SpawnWith(name, SpawnOptions{Pool: pool, Threads: threads}, func(ctx context.Context, msg Message) (Reply, error) {
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		if msg.To != name {
			return Reply{}, errors.New("misdirected request")
		}
		var prev []uint16
		if previous != nil {
			prev = slices.Clone(previous[msg.From])
		}
		in := Incoming{Role: role, Kind: msg.Receipt.Kind, From: msg.From, To: name,
			Tokens: slices.Clone(msg.Receipt.Tokens), Observation: slices.Clone(local.observation),
			Decision: slices.Clone(local.decision), Confidence: local.confidence, Previous: prev}
		reply, err := s.dispatch(ctx, role, msg.Receipt.Kind, in)
		if err != nil {
			return Reply{}, err
		}
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		if previous != nil {
			previous[msg.From] = msg.Receipt.Tokens
		}
		return reply, nil
	})
	if err != nil {
		return fmt.Errorf("spawn %s: %w", name, err)
	}
	delete(s.assignPool, name)
	delete(s.actorThreads, name)
	s.seats[name] = local
	return nil
}

// SpawnPool registers count independent pool members sharing role, each
// receiving its 0-based index in Incoming.Index.
func (s *Script) SpawnPool(name string, count int, role string) error {
	if !s.v1 {
		return errors.New("actor pools require v1 script")
	}
	if !actorName.MatchString(name) || !actorName.MatchString(role) {
		return errors.New("invalid actor pool name or role")
	}
	if s.started {
		return errors.New("spawn all actors before sending")
	}
	if s.life != nil {
		return errors.New("durable actor pools are not supported yet")
	}
	if _, ok := s.seats[name]; ok || s.pools[name] > 0 {
		return fmt.Errorf("duplicate actor or pool %q", name)
	}
	if count < 1 || count > s.lim.Actors {
		return fmt.Errorf("pool size %d out of range [1, %d]", count, s.lim.Actors)
	}
	var localSnaps []snapshot
	if s.dir != "" {
		localSnaps = make([]snapshot, count)
		for i := range count {
			member := fmt.Sprintf("%s[%d]", name, i)
			snap, err := s.snapshot(member)
			if err != nil {
				return err
			}
			localSnaps[i] = snap
		}
	}
	pool := s.assignPool[name]
	threads := s.actorThreads[name]
	if threads == 0 {
		threads = 1
	}
	// Each member slot is owned exclusively by that member's serial worker
	// when threads == 1; multithreaded pool members omit previous.
	var perMemberPrev []map[string][]uint16
	if threads == 1 {
		perMemberPrev = make([]map[string][]uint16, count)
	}
	err := s.mesh.SpawnPoolWith(name, count, SpawnOptions{Pool: pool, Threads: threads}, func(ctx context.Context, msg Message) (Reply, error) {
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		idx := msg.Index
		if idx < 0 || idx >= count {
			return Reply{}, errors.New("invalid pool member index")
		}
		var snap snapshot
		if len(localSnaps) > 0 {
			snap = localSnaps[idx]
		}
		var prev []uint16
		if perMemberPrev != nil {
			if m := perMemberPrev[idx]; m != nil {
				prev = slices.Clone(m[msg.From])
			}
		}
		in := Incoming{
			Role:        role,
			Kind:        msg.Receipt.Kind,
			From:        msg.From,
			To:          msg.To,
			Tokens:      slices.Clone(msg.Receipt.Tokens),
			Observation: slices.Clone(snap.observation),
			Decision:    slices.Clone(snap.decision),
			Confidence:  snap.confidence,
			Previous:    prev,
			Index:       idx,
		}
		reply, err := s.dispatch(ctx, role, msg.Receipt.Kind, in)
		if err != nil {
			return Reply{}, err
		}
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		if perMemberPrev != nil {
			if perMemberPrev[idx] == nil {
				perMemberPrev[idx] = make(map[string][]uint16)
			}
			perMemberPrev[idx][msg.From] = msg.Receipt.Tokens
		}
		return reply, nil
	})
	if err != nil {
		return fmt.Errorf("spawn pool %s: %w", name, err)
	}
	delete(s.assignPool, name)
	delete(s.actorThreads, name)
	s.pools[name] = count
	for i, snap := range localSnaps {
		s.seats[fmt.Sprintf("%s[%d]", name, i)] = snap
	}
	return nil
}

func (s *Script) hasHostRole(role string) bool {
	prefix := role + "/"
	for k := range s.hostSlots {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func (s *Script) validateHostHandlers() error {
	if len(s.hostSlots) == 0 {
		return nil
	}
	keys := make([]string, 0, len(s.hostSlots))
	for k := range s.hostSlots {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if s.hosts[k] == nil {
			return fmt.Errorf("missing host handler for %s", k)
		}
	}
	return nil
}

func (s *Script) dispatch(ctx context.Context, role, kind string, in Incoming) (Reply, error) {
	key := role + "/" + kind
	if s.hostSlots[key] {
		fn := s.hosts[key]
		if fn == nil {
			return Reply{}, fmt.Errorf("missing host handler for %s", key)
		}
		return fn(ctx, in)
	}
	if s.handle == nil {
		return Reply{}, fmt.Errorf("unhandled %s for %s", kind, role)
	}
	return s.handle(in)
}

func (s *Script) resolveSource(from, source string, tokens []uint16) ([]uint16, error) {
	if source == "" {
		return tokens, nil
	}
	if s.dir == "" || len(tokens) > 0 {
		return nil, errors.New("invalid sensory send")
	}
	switch source {
	case "observation":
		return s.seats[from].observation, nil
	case "decision":
		return s.seats[from].decision, nil
	default:
		return nil, errors.New("unknown actor memory field")
	}
}

// Context returns the script's bounded execution context.
func (s *Script) Context() context.Context {
	return s.ctx
}

func (s *Script) Send(from, to, ticket, kind, source string, tokens []uint16) error {
	return s.SendWithParent(from, to, ticket, kind, source, tokens, "")
}

// SendWithParent submits a ticket whose v1/Fari 3 exchange binding commits to
// parent when parent is non-empty.
func (s *Script) SendWithParent(from, to, ticket, kind, source string, tokens []uint16, parent string) error {
	if parent != "" {
		if !s.v1 {
			return errors.New("parent binding requires v1 script")
		}
		if s.life != nil {
			return errors.New("parent binding is not supported with -mailbox DIR")
		}
	}
	if !s.started && (len(s.assignPool) != 0 || len(s.actorThreads) != 0) {
		return errors.New("spawn every actor configured with a pool or thread count before sending")
	}
	if err := s.validateHostHandlers(); err != nil {
		return err
	}
	var err error
	tokens, err = s.resolveSource(from, source, tokens)
	if err != nil {
		return err
	}
	if s.seenTickets[ticket] {
		return fmt.Errorf("duplicate actor ticket %q", ticket)
	}
	var future *Future
	if s.life != nil {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if s.admitted == nil {
			s.admitted = make(map[string]letter)
		}
		if _, ok := s.admitted[ticket]; ok || len(s.admitted) >= s.lim.Tickets {
			return errors.New("duplicate ticket or admission limit reached")
		}
		count := 0
		for t := range s.pending {
			if s.admitted[t].To == to {
				count++
			}
		}
		if count >= s.lim.MailboxDepth {
			return fmt.Errorf("mailbox full for %q", to)
		}
		l := letter{From: from, To: to, Ticket: ticket, Kind: kind, Tokens: slices.Clone(tokens)}
		future, err = s.submit(l)
		if err == nil {
			s.admitted[ticket] = l
		}
	} else {
		future, err = s.mesh.SendWithParent(from, to, ticket, kind, tokens, parent)
	}
	if err != nil {
		return fmt.Errorf("send %s from %s to %s: %w", ticket, from, to, err)
	}
	s.started = true
	s.seenTickets[ticket] = true
	s.pending[ticket] = future
	return nil
}

// SendGroup atomically submits one ticket per member of pool toPool.
func (s *Script) SendGroup(from, toPool, ticket, kind, source string, tokens []uint16) error {
	return s.SendGroupWithParent(from, toPool, ticket, kind, source, tokens, "")
}

// SendGroupWithParent atomically submits one v1/Fari 3 ticket per member of
// pool toPool, binding each exchange to parent when parent is non-empty.
func (s *Script) SendGroupWithParent(from, toPool, ticket, kind, source string, tokens []uint16, parent string) error {
	if !s.v1 {
		return errors.New("group send requires v1 script")
	}
	if s.life != nil {
		return errors.New("durable actor pools are not supported yet")
	}
	if !s.started && (len(s.assignPool) != 0 || len(s.actorThreads) != 0) {
		return errors.New("spawn every actor configured with a pool or thread count before sending")
	}
	if err := s.validateHostHandlers(); err != nil {
		return err
	}
	var err error
	tokens, err = s.resolveSource(from, source, tokens)
	if err != nil {
		return err
	}
	if s.seenTickets[ticket] {
		return fmt.Errorf("duplicate actor ticket %q", ticket)
	}
	gf, err := s.mesh.SendGroupWithParent(from, toPool, ticket, kind, tokens, parent)
	if err != nil {
		return fmt.Errorf("send %s from %s to %s: %w", ticket, from, toPool, err)
	}
	s.started = true
	s.seenTickets[ticket] = true
	s.groupPending[ticket] = gf
	return nil
}

func (s *Script) Await(ticket string) ([]uint16, error) {
	result, err := s.AwaitResult(ticket)
	if err != nil {
		return nil, err
	}
	return result.Response.Tokens, nil
}

// AwaitResult consumes a singleton ticket and returns a cloned verified Result.
func (s *Script) AwaitResult(ticket string) (Result, error) {
	future, ok := s.pending[ticket]
	if !ok {
		return Result{}, fmt.Errorf("unknown or consumed ticket %q", ticket)
	}
	if future == nil {
		return Result{}, fmt.Errorf("resume the mailbox before awaiting %s", ticket)
	}
	delete(s.pending, ticket)
	result, err := future.Await(s.ctx)
	if err != nil {
		return Result{}, fmt.Errorf("await %s: %w", ticket, err)
	}
	if result.Ticket != ticket {
		return Result{}, errors.New("misdirected response")
	}
	if s.life != nil {
		if err := s.life.received(result); err != nil {
			return Result{}, err
		}
	}
	s.completed = append(s.completed, result)
	return cloneResult(result), nil
}

func (s *Script) takeGroup(ticket string) (*GroupFuture, error) {
	gf, ok := s.groupPending[ticket]
	if !ok {
		return nil, fmt.Errorf("unknown or consumed group ticket %q", ticket)
	}
	delete(s.groupPending, ticket)
	s.groupAwaited = true
	return gf, nil
}

// AwaitGroupAll waits for all pool members to return identical verified tokens.
func (s *Script) AwaitGroupAll(ticket string, within time.Duration) ([]uint16, error) {
	gf, err := s.takeGroup(ticket)
	if err != nil {
		return nil, err
	}
	out, err := gf.AwaitAll(s.ctx, within)
	s.groupStats[ticket] = GroupOutcome{Replied: out.Replied, Members: out.Members}
	if err != nil {
		return nil, err
	}
	s.completed = append(s.completed, out.Results...)
	return slices.Clone(out.Results[0].Response.Tokens), nil
}

// AwaitGroupAny returns the first verified reply before within, or empty slice
// if all failed or the deadline expired. Use AwaitGroupAnyResult to distinguish
// an empty reply from a round with no winner.
func (s *Script) AwaitGroupAny(ticket string, within time.Duration) ([]uint16, error) {
	winner, present, err := s.AwaitGroupAnyResult(ticket, within)
	if err != nil {
		return nil, err
	}
	if !present {
		return []uint16{}, nil
	}
	return winner.Response.Tokens, nil
}

// AwaitGroupAnyResult consumes the group ticket even on error. A verified
// winner is present even when its payload is empty. The caller owns a copy
// of both receipts. An expired round or failure of every member yields no
// winner and no error. Cancellation of the script itself returns an error.
func (s *Script) AwaitGroupAnyResult(ticket string, within time.Duration) (winner Result, present bool, err error) {
	gf, err := s.takeGroup(ticket)
	if err != nil {
		return Result{}, false, err
	}
	out, err := gf.AwaitAny(s.ctx, within)
	s.groupStats[ticket] = GroupOutcome{Replied: out.Replied, Members: out.Members}
	if err != nil {
		return Result{}, false, err
	}
	if len(out.Results) == 0 {
		return Result{}, false, nil
	}
	s.completed = append(s.completed, out.Results...)
	return cloneResult(out.Results[0]), true, nil
}

// AwaitGroupCount collects verified replies before within, omits failed or
// late members, and returns the count of replies matching target.
func (s *Script) AwaitGroupCount(ticket string, target []uint16, within time.Duration) (int, error) {
	gf, err := s.takeGroup(ticket)
	if err != nil {
		return 0, err
	}
	count, out, err := gf.AwaitCount(s.ctx, target, within)
	s.groupStats[ticket] = GroupOutcome{Replied: out.Replied, Members: out.Members}
	if err != nil {
		return 0, err
	}
	s.completed = append(s.completed, out.Results...)
	return count, nil
}

// Replied returns the count of verified replies recorded when group ticket was
// awaited.
func (s *Script) Replied(ticket string) (int, error) {
	st, ok := s.groupStats[ticket]
	if !ok {
		return 0, fmt.Errorf("unknown or unawaited group ticket %q", ticket)
	}
	return st.Replied, nil
}

// Members returns the pool size N recorded when group ticket was awaited.
func (s *Script) Members(ticket string) (int, error) {
	st, ok := s.groupStats[ticket]
	if !ok {
		return 0, fmt.Errorf("unknown or unawaited group ticket %q", ticket)
	}
	return st.Members, nil
}

func (s *Script) snapshot(name string) (snapshot, error) {
	var local snapshot
	if s.dir != "" {
		window, err := (timeline.Store{Dir: s.dir, Seat: name}).WindowContext(s.ctx, s.retain)
		if err != nil {
			return local, fmt.Errorf("actor %s: %w", name, err)
		}
		if window.Head.Events == 0 {
			return local, fmt.Errorf("actor %s has no committed sensory memory", name)
		}
		last, err := window.AtFromEnd(0)
		if err != nil {
			return local, err
		}
		local.observation, err = stage.DecodeWord(last.Observation)
		if err != nil {
			return local, err
		}
		local.decision, err = stage.DecodeWord(last.Decision)
		if err != nil {
			return local, err
		}
		local.confidence = last.Confidence
	}
	return local, nil
}
