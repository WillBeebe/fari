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

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
)

type Message struct {
	From, To, Ticket string
	Receipt          link.Receipt
}

type Reply struct {
	Kind   string
	Tokens []uint16
	Line   int
}

type Result struct {
	From, To, Ticket  string
	Request, Response link.Receipt
	ReplyLine         int
}

// Handler receives a private copy of the verified request. Handlers must
// honor cancellation and may not submit more work to their own mesh.
type Handler func(context.Context, Message) (Reply, error)

var (
	maxActors   = limits.V0.Actors
	maxTickets  = limits.V0.Tickets
	mailboxSize = limits.V0.MailboxDepth
)

var actorName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

type Mesh struct {
	ctx     context.Context
	cancel  context.CancelFunc
	digest  string
	mu      sync.Mutex
	boxes   map[string]chan *request
	tickets map[string]bool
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

// NewMesh binds a run to the program digest and the caller's lifetime.
func NewMesh(ctx context.Context, digest string) (*Mesh, error) {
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
	m := &Mesh{ctx: run, cancel: cancel, digest: digest, boxes: make(map[string]chan *request), tickets: make(map[string]bool)}
	// Close under the same lock as admission. Workers drain canceled
	// requests so even queued futures receive a terminal result.
	context.AfterFunc(run, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, box := range m.boxes {
			close(box)
		}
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
	if !actorName.MatchString(name) || handler == nil {
		return errors.New("invalid actor name or handler")
	}
	if _, ok := m.boxes[name]; ok {
		return fmt.Errorf("duplicate actor %q", name)
	}
	if len(m.boxes) >= maxActors {
		return errors.New("actor limit exceeded")
	}
	box := make(chan *request, mailboxSize)
	m.boxes[name] = box
	m.workers.Go(func() {
		for req := range box {
			req.run(m.digest, handler)
		}
	})
	return nil
}

func actorSymbols(tokens []uint16) bool {
	if len(tokens) > limits.V0.FrameSymbols {
		return false
	}
	for _, v := range tokens {
		if v > 15 {
			return false
		}
	}
	return true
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
	if from == to || m.boxes[from] == nil || m.boxes[to] == nil {
		return nil, errors.New("expected two distinct spawned actors")
	}
	if !actorName.MatchString(ticket) || m.tickets[ticket] {
		return nil, errors.New("invalid or duplicate actor ticket")
	}
	if len(m.tickets) >= maxTickets {
		return nil, errors.New("actor submission limit exceeded")
	}
	if (kind != "say" && kind != "teach") || len(tokens) < 1 || !actorSymbols(tokens) {
		return nil, fmt.Errorf("expected say or teach with 1..%d symbols", limits.V0.FrameSymbols)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	req := &request{dispatch: dispatch, ctx: ctx, cancel: cancel, from: from, to: to, ticket: ticket, kind: kind, tokens: slices.Clone(tokens), ready: make(chan struct{})}
	select {
	case m.boxes[to] <- req:
		m.tickets[ticket] = true
		return &Future{req}, nil
	default:
		cancel()
		return nil, fmt.Errorf("mailbox full for %q", to)
	}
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

// Close cancels outstanding calls and joins all workers. It is idempotent.
func (m *Mesh) Close() {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	m.workers.Wait()
}

func (r *request) run(digest string, handler Handler) {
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
	binding := sha256.Sum256([]byte(strings.Join([]string{"fari/actor/1", digest, r.from, r.to, r.ticket}, "\x00")))
	r.err = link.WithPairContext(r.ctx, hex.EncodeToString(binding[:]), func(pair *link.Pair) error {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		received, err := pair.Send("a", r.kind, r.tokens, "")
		if err != nil {
			return err
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		msg := Message{From: r.from, To: r.to, Ticket: r.ticket, Receipt: received}
		msg.Receipt.Tokens = slices.Clone(received.Tokens)
		reply, err := handler(r.ctx, msg)
		if err != nil {
			return err
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if reply.Kind != "echo" && reply.Kind != "refer" && reply.Kind != "which" {
			return errors.New("expected echo, refer or which reply")
		}
		if reply.Line < 1 || !actorSymbols(reply.Tokens) {
			return fmt.Errorf("expected a positive reply line and up to %d Fari symbols", limits.V0.FrameSymbols)
		}
		response, err := pair.Send("b", reply.Kind, reply.Tokens, received.ID)
		if err != nil {
			return err
		}
		r.result = Result{From: r.from, To: r.to, Ticket: r.ticket, Request: received, Response: response, ReplyLine: reply.Line}
		return r.ctx.Err()
	})
}
