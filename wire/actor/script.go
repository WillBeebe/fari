package actor

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/stage"
	"github.com/WillBeebe/fari/wire/timeline"
)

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
	return execute(args, out, stderr, digest, memory, retain, actorV0, program, handle)
}

// ExecuteV1 runs one bounded Fari 2 (v1 / fari/actor/2) program.
func ExecuteV1(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	return execute(args, out, stderr, digest, memory, retain, actorV1, program, handle)
}

// Execute64 runs a Fari 3 program with the 64-symbol alphabet.
func Execute64(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	return execute(args, out, stderr, digest, memory, retain, actor64, program, handle)
}

func execute(args []string, out, stderr io.Writer, digest, memory string, retain int, version actorVersion, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
	opts, err := ParseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if program == nil || handle == nil {
		return errors.New("missing actor program or message handler")
	}
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()
	if opts.Worker {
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
	handle := s.handle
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
		reply, err := handle(in)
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
	handle := s.handle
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
		reply, err := handle(in)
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

func (s *Script) Send(from, to, ticket, kind, source string, tokens []uint16) error {
	if !s.started && (len(s.assignPool) != 0 || len(s.actorThreads) != 0) {
		return errors.New("spawn every actor configured with a pool or thread count before sending")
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
		future, err = s.mesh.Send(from, to, ticket, kind, tokens)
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
	if !s.v1 {
		return errors.New("group send requires v1 script")
	}
	if s.life != nil {
		return errors.New("durable actor pools are not supported yet")
	}
	if !s.started && (len(s.assignPool) != 0 || len(s.actorThreads) != 0) {
		return errors.New("spawn every actor configured with a pool or thread count before sending")
	}
	var err error
	tokens, err = s.resolveSource(from, source, tokens)
	if err != nil {
		return err
	}
	if s.seenTickets[ticket] {
		return fmt.Errorf("duplicate actor ticket %q", ticket)
	}
	gf, err := s.mesh.SendGroup(from, toPool, ticket, kind, tokens)
	if err != nil {
		return fmt.Errorf("send %s from %s to %s: %w", ticket, from, toPool, err)
	}
	s.started = true
	s.seenTickets[ticket] = true
	s.groupPending[ticket] = gf
	return nil
}

func (s *Script) Await(ticket string) ([]uint16, error) {
	future, ok := s.pending[ticket]
	if !ok {
		return nil, fmt.Errorf("unknown or consumed ticket %q", ticket)
	}
	if future == nil {
		return nil, fmt.Errorf("resume the mailbox before awaiting %s", ticket)
	}
	delete(s.pending, ticket)
	result, err := future.Await(s.ctx)
	if err != nil {
		return nil, fmt.Errorf("await %s: %w", ticket, err)
	}
	if result.Ticket != ticket {
		return nil, errors.New("misdirected response")
	}
	if s.life != nil {
		if err := s.life.received(result); err != nil {
			return nil, err
		}
	}
	s.completed = append(s.completed, result)
	return slices.Clone(result.Response.Tokens), nil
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
// if all failed or the deadline expired.
func (s *Script) AwaitGroupAny(ticket string, within time.Duration) ([]uint16, error) {
	gf, err := s.takeGroup(ticket)
	if err != nil {
		return nil, err
	}
	out, err := gf.AwaitAny(s.ctx, within)
	s.groupStats[ticket] = GroupOutcome{Replied: out.Replied, Members: out.Members}
	if err != nil {
		return nil, err
	}
	s.completed = append(s.completed, out.Results...)
	if len(out.Results) == 0 {
		return []uint16{}, nil
	}
	return slices.Clone(out.Results[0].Response.Tokens), nil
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
