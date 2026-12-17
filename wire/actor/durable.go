package actor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/mailbox"
	"github.com/WillBeebe/fari/wire/supervise"
	"github.com/WillBeebe/nexum/v3/nex"
)

const mailboxVersion = "fari/mailbox/1"

type letter struct {
	From, To, Ticket, Kind string
	Tokens                 []uint16
}

func (l letter) valid(version actorVersion) bool {
	return actorName.MatchString(l.From) && actorName.MatchString(l.To) && l.From != l.To && actorName.MatchString(l.Ticket) &&
		(l.Kind == "say" || l.Kind == "teach") && len(l.Tokens) > 0 && version.validSymbols(l.Tokens, version.limits().FrameSymbols)
}
func (l letter) matches(r letter) bool {
	return l.From == r.From && l.To == r.To && l.Ticket == r.Ticket && l.Kind == r.Kind && slices.Equal(l.Tokens, r.Tokens)
}

type words struct {
	Observation, Decision []uint16
	Confidence            float64
}

// image is all a new owner needs. Earlier receipt bodies, other actors'
// snapshots and signing keys stay behind. Spent tickets cannot be reintroduced.
type image struct {
	Version, Program, Life, Name, Role string
	Memory                             words
	Previous                           map[string][]uint16
	Pending                            []letter
	Spent                              []string
}

type completion struct {
	Input    letter
	Output   Reply
	Received *Result
}

type fence struct {
	Target, Endpoint, Transfer string
	Confirmed                  bool
}
type record struct {
	Image    image
	Done     map[string]completion
	Retired  *fence
	Imported string
	Outbound map[string]string `json:",omitempty"`
}

type mailboxStore interface {
	Load() ([]byte, string, error)
	Commit(expected string, data []byte) (string, error)
	Close() error
}

// sharedPoolHandle binds one pool member inbox to a shared mailbox.PoolStore
// and closes the underlying store once every member handle has closed.
type sharedPoolHandle struct {
	pool   *mailbox.PoolStore
	member *mailbox.PoolMember
	refs   *atomic.Int64
	closed atomic.Bool
}

func (h *sharedPoolHandle) Load() ([]byte, string, error) {
	return h.member.Load()
}

func (h *sharedPoolHandle) Commit(expected string, data []byte) (string, error) {
	return h.member.Commit(expected, data)
}

func (h *sharedPoolHandle) Close() error {
	if !h.closed.CompareAndSwap(false, true) {
		return nil
	}
	err := h.member.Close()
	if h.refs.Add(-1) == 0 {
		err = errors.Join(err, h.pool.Close())
	}
	return err
}

// All updates use Load under the same mutex. A failed or panicking activation
// cannot leave mutated state in memory for the next attempt.
type inbox struct {
	mu            sync.Mutex
	store         mailboxStore
	program, name string
	v1            bool
	version       actorVersion
	lim           limits.Limits
	index         int
	// Bound to the source tombstone so replay can never originate fresh
	// outbound work under the name of a retired actor.
	outbound map[string]string
	retired  bool
}

func (b *inbox) limits() limits.Limits {
	return effectivePoolLimits(b.v1, b.lim)
}

func (b *inbox) validLetter(l letter) bool {
	if !b.v1 {
		return l.valid(actorV0)
	}
	return validV1ActorName(l.From) && validV1ActorName(l.To) && l.From != l.To &&
		validV1ActorName(l.Ticket) && (l.Kind == "say" || l.Kind == "teach") &&
		len(l.Tokens) > 0 && b.version.validSymbols(l.Tokens, b.limits().FrameSymbols)
}

func canonical(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return errors.New("invalid mailbox protocol record")
	}
	if enc, err := json.Marshal(v); err != nil || !bytes.Equal(data, enc) {
		return errors.New("noncanonical mailbox protocol record")
	}
	return nil
}

func (b *inbox) read() (record, string, error) {
	data, head, err := b.store.Load()
	var r record
	if err != nil || head == "" {
		return r, head, err
	}
	if err := canonical(data, &r); err != nil {
		return r, head, err
	}
	i := r.Image
	if i.Version != mailboxVersion || i.Program != b.program || i.Name != b.name || i.Life == "" || i.Previous == nil || r.Done == nil {
		return r, head, errors.New("mailbox does not belong to this program and actor")
	}
	return r, head, nil
}

func (b *inbox) save(head string, r record) (string, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return b.store.Commit(head, data)
}

func (s *Script) spawnDurable(name, role, pool string) error {
	d := s.life
	if _, ok := d.boxes[name]; ok {
		return errors.New("duplicate durable actor")
	}
	if !d.watched[name] {
		if err := d.tree.Add(name, "", 0); err != nil {
			return err
		}
	}
	var st *mailbox.Store
	var err error
	if s.v1 {
		st, err = mailbox.OpenV1(d.opts.Mailbox, name)
	} else {
		st, err = mailbox.Open(d.opts.Mailbox, name)
	}
	if err != nil {
		return err
	}
	box := &inbox{store: st, name: name, program: d.program, v1: s.v1, lim: s.lim, version: s.mesh.domain}
	home := &resident{inbox: box}
	d.boxes[name] = home
	r, head, err := box.read()
	if err != nil {
		return err
	}
	if head == "" {
		snap, err := s.snapshot(name)
		if err != nil {
			return err
		}
		r = record{Image: image{Version: mailboxVersion, Program: d.program, Name: name, Role: role, Life: rand.Text(),
			Memory: words{snap.observation, snap.decision, snap.confidence}, Previous: map[string][]uint16{}}, Done: map[string]completion{}}
		if _, err = box.save("", r); err != nil {
			return err
		}
	} else if r.Image.Role != role || r.Imported != "" {
		return errors.New("incompatible actor role or directly opened migration")
	}
	box.retired = r.Retired != nil
	box.outbound = r.Outbound
	w := r.Image.Memory
	s.seats[name] = snapshot{w.Observation, w.Decision, w.Confidence}
	return s.mesh.SpawnWith(name, SpawnOptions{Pool: pool, Threads: 1}, func(ctx context.Context, m Message) (Reply, error) {
		l := letter{m.From, m.To, m.Ticket, m.Receipt.Kind, m.Receipt.Tokens}
		var reply Reply
		var cached bool
		err := d.tree.Run(ctx, name, func() error {
			var err error
			reply, cached, err = box.apply(ctx, l, s.handle)
			return err
		})
		if err == nil {
			err = d.log(event{Action: "local", Actor: name, Ticket: l.Ticket, Cached: cached})
		}
		return reply, err
	})
}

func openPoolMailbox(dir, name string, v1 bool, lim limits.Limits) (*mailbox.PoolStore, error) {
	if v1 {
		if lim.MailboxBytes > 0 && lim.MailboxBytes != limits.V1.MailboxBytes {
			return mailbox.OpenPoolWithLimit(dir, name, lim.MailboxBytes)
		}
		return mailbox.OpenPoolV1(dir, name)
	}
	if lim.MailboxBytes > 0 && lim.MailboxBytes != limits.V0.MailboxBytes {
		return mailbox.OpenPoolWithLimit(dir, name, lim.MailboxBytes)
	}
	return mailbox.OpenPool(dir, name)
}

func effectivePoolLimits(v1 bool, lim limits.Limits) limits.Limits {
	base := limits.V0
	if v1 {
		base = limits.V1
	}
	if lim.Actors > 0 {
		base.Actors = lim.Actors
	}
	if lim.MailboxDepth > 0 {
		base.MailboxDepth = lim.MailboxDepth
	}
	if lim.MailboxBytes > 0 {
		base.MailboxBytes = lim.MailboxBytes
	}
	if lim.Tickets > 0 {
		base.Tickets = lim.Tickets
	}
	if lim.FrameSymbols > 0 {
		base.FrameSymbols = lim.FrameSymbols
	}
	return base
}

// openDurablePool opens one shared append-only pool mailbox store and returns
// count member inboxes backed by it. Closing all returned inboxes closes the
// underlying PoolStore and releases its exclusive lease.
func openDurablePool(dir, program, name string, count int, role string, v1 bool, lim limits.Limits, snaps []snapshot) ([]*inbox, []snapshot, error) {
	if !actorName.MatchString(name) || !actorName.MatchString(role) {
		return nil, nil, errors.New("invalid actor pool name or role")
	}
	eff := effectivePoolLimits(v1, lim)
	if count < 1 || count > eff.Actors {
		return nil, nil, fmt.Errorf("pool size %d out of range [1, %d]", count, eff.Actors)
	}
	if len(fmt.Sprintf("%s[%d]", name, count-1)) > 64 {
		return nil, nil, fmt.Errorf("pool member name %s[%d] exceeds 64 characters", name, count-1)
	}
	if len(snaps) != 0 && len(snaps) != count {
		return nil, nil, errors.New("pool snapshot count mismatch")
	}
	pool, err := openPoolMailbox(dir, name, v1, lim)
	if err != nil {
		return nil, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			pool.Close()
		}
	}()
	refs := new(atomic.Int64)
	refs.Store(int64(count))
	boxes := make([]*inbox, count)
	mem := make([]snapshot, count)
	var seeds []mailbox.PoolEntry
	for i := range count {
		member := fmt.Sprintf("%s[%d]", name, i)
		h := &sharedPoolHandle{pool: pool, member: pool.Member(member), refs: refs}
		box := &inbox{store: h, program: program, name: member, v1: v1, lim: eff, index: i}
		r, head, err := box.read()
		if err != nil {
			return nil, nil, err
		}
		if head == "" {
			var snap snapshot
			if len(snaps) > 0 {
				snap = snaps[i]
			}
			r = record{
				Image: image{
					Version:  mailboxVersion,
					Program:  program,
					Name:     member,
					Role:     role,
					Life:     rand.Text(),
					Memory:   words{snap.observation, snap.decision, snap.confidence},
					Previous: map[string][]uint16{},
				},
				Done: map[string]completion{},
			}
			data, err := json.Marshal(r)
			if err != nil {
				return nil, nil, err
			}
			seeds = append(seeds, mailbox.PoolEntry{Member: member, Expected: "", Data: data})
		} else if r.Image.Role != role || r.Imported != "" {
			return nil, nil, errors.New("incompatible actor role or directly opened migration")
		}
		box.retired = r.Retired != nil
		box.outbound = r.Outbound
		w := r.Image.Memory
		mem[i] = snapshot{w.Observation, w.Decision, w.Confidence}
		boxes[i] = box
	}
	if len(seeds) > 0 {
		if _, err := pool.CommitBatch(seeds); err != nil {
			return nil, nil, err
		}
	}
	ok = true
	return boxes, mem, nil
}

func runIsolated(ctx context.Context, attempt func() error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if recover() != nil {
			err = supervise.ErrPanic
		}
	}()
	return attempt()
}

// spawnDurablePool registers count durable pool members backed by a single
// shared append-only pool mailbox store instead of one file per member.
func (s *Script) spawnDurablePool(name string, count int, role string) error {
	d := s.life
	if d == nil {
		return errors.New("durable actor pools require -mailbox DIR")
	}
	if !s.v1 {
		return errors.New("actor pools require v1 script")
	}
	if !actorName.MatchString(name) || !actorName.MatchString(role) {
		return errors.New("invalid actor pool name or role")
	}
	if s.started {
		return errors.New("spawn all actors before sending")
	}
	if _, ok := s.seats[name]; ok || s.pools[name] > 0 || d.boxes[name] != nil {
		return fmt.Errorf("duplicate actor or pool %q", name)
	}
	if count < 1 || count > s.lim.Actors {
		return fmt.Errorf("pool size %d out of range [1, %d]", count, s.lim.Actors)
	}
	if len(fmt.Sprintf("%s[%d]", name, count-1)) > 64 {
		return fmt.Errorf("pool member name %s[%d] exceeds 64 characters", name, count-1)
	}
	for i := range count {
		member := fmt.Sprintf("%s[%d]", name, i)
		if _, ok := d.boxes[member]; ok {
			return fmt.Errorf("duplicate durable actor %q", member)
		}
	}
	pool := s.assignPool[name]
	threads := s.actorThreads[name]
	if threads == 0 {
		threads = 1
	}
	if threads > 1 {
		return fmt.Errorf("spawn pool %s: multithreaded actors do not support -mailbox DIR", name)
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
	boxes, mem, err := openDurablePool(d.opts.Mailbox, d.program, name, count, role, s.v1, s.lim, localSnaps)
	if err != nil {
		return err
	}
	closeBoxes := func() {
		for _, b := range boxes {
			b.store.Close()
		}
	}
	handle := s.handle
	if err := s.mesh.SpawnPoolWith(name, count, SpawnOptions{Pool: pool, Threads: 1}, func(ctx context.Context, m Message) (Reply, error) {
		idx := m.Index
		if idx < 0 || idx >= count {
			return Reply{}, errors.New("invalid pool member index")
		}
		box := boxes[idx]
		l := letter{m.From, m.To, m.Ticket, m.Receipt.Kind, m.Receipt.Tokens}
		var reply Reply
		var cached bool
		attempt := func() error {
			var err error
			reply, cached, err = box.apply(ctx, l, handle)
			return err
		}
		var err error
		if d.watched[box.name] {
			err = d.tree.Run(ctx, box.name, attempt)
		} else {
			err = runIsolated(ctx, attempt)
		}
		if err == nil {
			err = d.log(event{Action: "local", Actor: box.name, Ticket: l.Ticket, Cached: cached})
		}
		return reply, err
	}); err != nil {
		closeBoxes()
		return fmt.Errorf("spawn pool %s: %w", name, err)
	}
	for i, box := range boxes {
		d.boxes[box.name] = &resident{inbox: box}
		s.seats[box.name] = mem[i]
	}
	delete(s.assignPool, name)
	delete(s.actorThreads, name)
	s.pools[name] = count
	return nil
}

// Acknowledge admission only after the queue is durable. A repeated ticket
// must match every byte of the original request, including both endpoints.
func (b *inbox) admit(l letter) (*Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.validLetter(l) || l.To != b.name {
		return nil, errors.New("invalid durable request")
	}
	r, head, err := b.read()
	if err != nil {
		return nil, err
	}
	if head == "" {
		return nil, errors.New("missing mailbox")
	}
	if done, ok := r.Done[l.Ticket]; ok {
		if !done.Input.matches(l) {
			return nil, errors.New("ticket conflicts with committed request")
		}
		if r.Retired != nil && done.Received == nil {
			return nil, errors.New("source retired before verified receipt")
		}
		return done.Received, nil
	}
	for _, p := range r.Image.Pending {
		if p.Ticket == l.Ticket {
			if !p.matches(l) {
				return nil, errors.New("ticket conflicts with pending request")
			}
			return nil, nil
		}
	}
	if r.Retired != nil {
		return nil, errors.New("actor has migrated")
	}
	if slices.Contains(r.Image.Spent, l.Ticket) {
		return nil, errors.New("request predates migration")
	}
	depth, tickets := mailboxSize, maxTickets
	if b.v1 {
		lim := b.limits()
		depth, tickets = lim.MailboxDepth, lim.Tickets
	}
	if len(r.Image.Pending) >= depth || len(r.Image.Spent)+len(r.Image.Pending) >= tickets {
		return nil, errors.New("durable mailbox full")
	}
	r.Image.Pending = append(r.Image.Pending, l)
	_, err = b.save(head, r)
	return nil, err
}

func (b *inbox) apply(ctx context.Context, l letter, handle func(Incoming) (Reply, error)) (Reply, bool, error) {
	// Each activation owns the head of its FIFO. Let other senders append
	// while this handler runs, then merge the result with the current tail.
	b.mu.Lock()
	r, head, err := b.read()
	b.mu.Unlock()
	if err != nil {
		return Reply{}, false, err
	}
	if head == "" || r.Retired != nil {
		return Reply{}, false, errors.New("no active owner here")
	}
	if v, ok := r.Done[l.Ticket]; ok {
		if !v.Input.matches(l) {
			return Reply{}, false, errors.New("ticket collision")
		}
		return v.Output, true, nil
	}
	i := &r.Image
	if len(i.Pending) == 0 || !i.Pending[0].matches(l) {
		return Reply{}, false, errors.New("out of order durable delivery")
	}
	w := i.Memory
	in := Incoming{Role: i.Role, Kind: l.Kind, From: l.From, To: l.To, Tokens: slices.Clone(l.Tokens),
		Observation: slices.Clone(w.Observation), Decision: slices.Clone(w.Decision), Confidence: w.Confidence, Previous: slices.Clone(i.Previous[l.From]), Index: b.index}
	reply, err := handle(in)
	if err != nil {
		return Reply{}, false, err
	}
	if reply.Line <= 0 || (reply.Kind != "refer" && reply.Kind != "echo" && reply.Kind != "which") || !b.version.validSymbols(reply.Tokens, b.limits().FrameSymbols) {
		return Reply{}, false, errors.New("invalid durable reply")
	}
	if err := ctx.Err(); err != nil {
		return Reply{}, false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	r, head, err = b.read()
	if err != nil {
		return Reply{}, false, err
	}
	i = &r.Image
	if r.Retired != nil || len(i.Pending) == 0 || !i.Pending[0].matches(l) {
		return Reply{}, false, errors.New("lost ownership of mailbox head")
	}
	// Consume input, advance per-sender memory, and cache the reply together.
	i.Previous[l.From] = l.Tokens
	i.Pending = i.Pending[1:]
	i.Spent = append(i.Spent, l.Ticket)
	r.Done[l.Ticket] = completion{Input: l, Output: reply}
	_, err = b.save(head, r)
	return reply, false, err
}

func (d *lifetime) received(result Result) error {
	home := d.boxes[result.To]
	if home == nil {
		return errors.New("unknown recipient")
	}
	if home.remote != nil {
		return nil
	}
	b := home.inbox
	b.mu.Lock()
	defer b.mu.Unlock()
	r, head, err := b.read()
	if err != nil {
		return err
	}
	c, ok := r.Done[result.Ticket]
	request := letter{result.From, result.To, result.Ticket, result.Request.Kind, result.Request.Tokens}
	if !ok || !c.Input.matches(request) || result.ReplyLine != c.Output.Line || result.Response.ReplyTo != result.Request.ID || c.Output.Kind != result.Response.Kind || !slices.Equal(c.Output.Tokens, result.Response.Tokens) {
		return errors.New("verified response disagrees with durable outcome")
	}
	if c.Received != nil {
		return nil
	}
	if r.Retired != nil {
		return errors.New("cannot record new results at a retired owner")
	}
	c.Received = &result
	r.Done[result.Ticket] = c
	_, err = b.save(head, r)
	return err
}

func (b *inbox) retire(target, endpoint string) (image, fence, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, head, err := b.read()
	if err != nil {
		return image{}, fence{}, err
	}
	if head == "" || r.Imported != "" {
		return image{}, fence{}, errors.New("invalid migration origin")
	}
	for _, v := range r.Done {
		if v.Received == nil {
			return image{}, fence{}, errors.New("await all earlier requests before migration")
		}
	}
	f := fence{Target: target, Endpoint: nex.Hash(endpoint), Transfer: transferID(target, r.Image)}
	if r.Retired != nil {
		f.Confirmed = r.Retired.Confirmed
		if *r.Retired != f {
			return image{}, fence{}, fmt.Errorf("%s already fenced for another endpoint", b.name)
		}
	} else {
		r.Retired = &f
		r.Outbound = b.outbound
		if _, err := b.save(head, r); err != nil {
			return image{}, fence{}, err
		}
	}
	b.retired = true
	return r.Image, f, nil
}

func (b *inbox) confirm(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, head, err := b.read()
	if err != nil {
		return err
	}
	if r.Retired == nil || r.Retired.Transfer != id {
		return errors.New("mismatched owner confirmation")
	}
	if r.Retired.Confirmed {
		return nil
	}
	r.Retired.Confirmed = true
	_, err = b.save(head, r)
	return err
}
func transferID(target string, i image) string {
	return nex.Hash(struct {
		Domain, Target string
		Image          image
	}{"fari/transfer/1", target, i})
}
