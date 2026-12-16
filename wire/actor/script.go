package actor

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/WillBeebe/comlink/experiments/fari/wire/stage"
	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

// Incoming is a single delivery. The role's handler can inspect its own
// snapshot and its previous verified request from this sender only.
type Incoming struct {
	Role, Kind, From, To                    string
	Tokens, Observation, Decision, Previous []uint16
	Confidence                              float64
}

type snapshot struct {
	observation, decision []uint16
	confidence            float64
}

// Script is the single owner of admission and await order. Each handler runs
// on a separate mailbox worker, with no access to the coordinator or its maps.
type Script struct {
	ctx       context.Context
	mesh      *Mesh
	dir       string
	retain    int
	handle    func(Incoming) (Reply, error)
	seats     map[string]snapshot
	pending   map[string]*Future
	completed []Result
	started   bool
	life      *lifetime
	admitted  map[string]letter
}

// Execute runs one bounded program. No partial transcript is published on failure.
func Execute(args []string, out, stderr io.Writer, digest, memory string, retain int, program func(*Script) error, handle func(Incoming) (Reply, error)) error {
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
		return serveActor(ctx, opts, digest, handle)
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

	mesh, err := NewMesh(ctx, digest)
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
	s := &Script{life: life, ctx: ctx, mesh: mesh, dir: dir, retain: retain, handle: handle, seats: make(map[string]snapshot), pending: make(map[string]*Future)}
	if err := program(s); err != nil {
		return err
	}
	if len(s.pending) != 0 {
		return fmt.Errorf("%d unconsumed actor tickets", len(s.pending))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if life != nil {
		if err := life.finish(); err != nil {
			return err
		}
	}
	return Render(s.completed, opts, out)
}

func (s *Script) Spawn(name, role string) error {
	if !actorName.MatchString(name) || !actorName.MatchString(role) {
		return errors.New("invalid actor name or role")
	}
	if s.started {
		return errors.New("spawn all actors before sending")
	}
	if s.life != nil {
		return s.spawnDurable(name, role)
	}
	local, err := s.snapshot(name)
	if err != nil {
		return err
	}
	// Single writer: only this actor's mailbox goroutine touches these words.
	previous := make(map[string][]uint16)
	handle := s.handle
	err = s.mesh.Spawn(name, func(ctx context.Context, msg Message) (Reply, error) {
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		if msg.To != name {
			return Reply{}, errors.New("misdirected request")
		}
		in := Incoming{Role: role, Kind: msg.Receipt.Kind, From: msg.From, To: name,
			Tokens: slices.Clone(msg.Receipt.Tokens), Observation: slices.Clone(local.observation),
			Decision: slices.Clone(local.decision), Confidence: local.confidence, Previous: slices.Clone(previous[msg.From])}
		reply, err := handle(in)
		if err != nil {
			return Reply{}, err
		}
		if err := ctx.Err(); err != nil {
			return Reply{}, err
		}
		previous[msg.From] = msg.Receipt.Tokens
		return reply, nil
	})
	if err != nil {
		return fmt.Errorf("spawn %s: %w", name, err)
	}
	s.seats[name] = local
	return nil
}

func (s *Script) Send(from, to, ticket, kind, source string, tokens []uint16) error {
	if source != "" {
		if s.dir == "" || len(tokens) > 0 {
			return errors.New("invalid sensory send")
		}
		switch source {
		case "observation":
			tokens = s.seats[from].observation
		case "decision":
			tokens = s.seats[from].decision
		default:
			return errors.New("unknown actor memory field")
		}
	}
	var future *Future
	var err error
	if s.life != nil {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if s.admitted == nil {
			s.admitted = make(map[string]letter)
		}
		if _, ok := s.admitted[ticket]; ok || len(s.admitted) >= maxTickets {
			return errors.New("duplicate ticket or admission limit reached")
		}
		count := 0
		for t := range s.pending {
			if s.admitted[t].To == to {
				count++
			}
		}
		if count >= mailboxSize {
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
	s.pending[ticket] = future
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
