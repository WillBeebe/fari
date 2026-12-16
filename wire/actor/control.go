package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/supervise"
	"github.com/WillBeebe/nexum/v3/nex"
)

// Event traces deliberately omit message payloads and sensory words.
type event struct {
	Time       time.Time
	Action     string
	Actor      string
	Host       string
	PID        int
	Ticket     string `json:",omitempty"`
	Transfer   string `json:",omitempty"`
	Head       string `json:",omitempty"`
	Supervisor string `json:",omitempty"`
	Queued     int    `json:",omitempty"`
	Peers      int    `json:",omitempty"`
	Applied    int    `json:",omitempty"`
	Cached     bool   `json:",omitempty"`
}

type lifetime struct {
	opts        Options
	program     string
	boxes       map[string]*resident
	tree        *supervise.Tree
	watched     map[string]bool
	events      *os.File
	mu          sync.Mutex
	interrupted bool
}

type resident struct {
	*inbox
	paused bool
	held   []letter
	remote *destination
}

func newLifetime(opts Options, digest string) (*lifetime, error) {
	d := &lifetime{opts: opts, program: digest, boxes: map[string]*resident{}, tree: supervise.New(), watched: map[string]bool{}}
	if opts.Events != "" {
		f, err := os.OpenFile(opts.Events, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		d.events = f
	}
	return d, nil
}

func (d *lifetime) log(e event) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.Action == "interrupted" {
		d.interrupted = true
	}
	if d.events == nil {
		return nil
	}
	e.Time = time.Now().UTC()
	if e.Host == "" {
		e.Host, _ = os.Hostname()
		e.PID = os.Getpid()
	}
	if err := json.NewEncoder(d.events).Encode(e); err != nil {
		return err
	}
	return d.events.Sync()
}

func (d *lifetime) finish() error {
	for _, b := range d.boxes {
		if b.paused {
			return fmt.Errorf("%s still paused", b.name)
		}
	}
	for _, r := range d.tree.Events() {
		if err := d.log(event{Action: "restart", Actor: r.Name, Supervisor: r.Supervisor}); err != nil {
			return err
		}
	}
	if d.opts.Interrupt != "" && !d.interrupted {
		return errors.New("requested interruption did not occur")
	}
	return nil
}

func (d *lifetime) close() {
	for _, b := range d.boxes {
		if b.remote != nil {
			b.remote.close()
		}
		b.store.Close()
	}
	if d.events != nil {
		d.events.Close()
	}
}

// Control executes checked declarations and cutovers on the coordinator.
// Only an explicitly paused mailbox can move. No handler can trigger an SSH
// connection or choose an executable. That mapping belongs to the operator.
func (s *Script) Control(op, name, arg string, limit int) error {
	d := s.life
	if d == nil {
		return errors.New("supervision and mobility require -mailbox DIR")
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	switch op {
	case "supervisor", "watch":
		if s.started || limit < 0 || limit > limits.V0.Restarts {
			return errors.New("invalid supervision declaration")
		}
		if err := d.tree.Add(name, arg, limit); err != nil {
			return err
		}
		if op == "watch" {
			d.watched[name] = true
		}
		return nil
	}
	b := d.boxes[name]
	if b == nil || !d.watched[name] || b.remote != nil {
		return fmt.Errorf("%s is not a local supervised actor", name)
	}
	switch op {
	case "pause":
		if b.paused {
			return errors.New("already paused")
		}
		for t := range s.pending {
			l := s.admitted[t]
			if l.From == name || l.To == name {
				return fmt.Errorf("await %s before pause", t)
			}
		}
		b.paused = true
		return d.log(event{Action: "pause", Actor: name})
	case "migrate", "resume":
		if !b.paused {
			return fmt.Errorf("pause %s first", name)
		}
		if op == "migrate" {
			if !b.retired {
				b.outbound = make(map[string]string)
				for ticket, l := range s.admitted {
					if l.From == name {
						b.outbound[ticket] = nex.Hash(l)
					}
				}
			}
			target, err := d.move(s.ctx, b, arg)
			if err != nil {
				return err
			}
			b.remote = target
		}
		b.paused = false
		for _, l := range b.held {
			f, err := s.submit(l)
			if err != nil {
				return err
			}
			s.pending[l.Ticket] = f
		}
		b.held = nil
		return nil
	default:
		return errors.New("unknown mailbox operation")
	}
}

func (s *Script) submit(l letter) (*Future, error) {
	d := s.life
	from, to := d.boxes[l.From], d.boxes[l.To]
	if !l.valid() || from == nil || to == nil || from.paused || from.remote != nil {
		return nil, errors.New("invalid local sender or request")
	}
	if from.retired && from.outbound[l.Ticket] != nex.Hash(l) {
		return nil, errors.New("retired actor cannot originate new work")
	}
	var dispatch func(context.Context) (Result, error)
	if to.remote != nil {
		dispatch = func(ctx context.Context) (Result, error) { return to.remote.deliver(ctx, l) }
	} else {
		saved, err := to.admit(l)
		if err != nil {
			return nil, err
		}
		if to.paused {
			to.held = append(to.held, l)
			return nil, d.log(event{Action: "queued", Actor: l.To, Ticket: l.Ticket, Queued: len(to.held)})
		}
		if saved != nil {
			dispatch = func(context.Context) (Result, error) {
				return *saved, d.log(event{Action: "receipt", Actor: l.To, Ticket: l.Ticket, Cached: true})
			}
		}
	}
	return s.mesh.send(l.From, l.To, l.Ticket, l.Kind, l.Tokens, dispatch)
}
