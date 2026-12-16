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

	"github.com/WillBeebe/comlink/experiments/fari/wire/mailbox"
	"github.com/WillBeebe/nexum/v3/nex"
)

const mailboxVersion = "fari/mailbox/1"

type letter struct {
	From, To, Ticket, Kind string
	Tokens                 []uint16
}

func (l letter) valid() bool {
	return actorName.MatchString(l.From) && actorName.MatchString(l.To) && l.From != l.To && actorName.MatchString(l.Ticket) && (l.Kind == "say" || l.Kind == "teach") && len(l.Tokens) > 0 && actorSymbols(l.Tokens)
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

// All updates use Load under the same mutex. A failed or panicking activation
// cannot leave mutated state in memory for the next attempt.
type inbox struct {
	mu            sync.Mutex
	store         *mailbox.Store
	program, name string
	// Bound to the source tombstone so replay can never originate fresh
	// outbound work under the name of a retired actor.
	outbound map[string]string
	retired  bool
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

func (s *Script) spawnDurable(name, role string) error {
	d := s.life
	if _, ok := d.boxes[name]; ok {
		return errors.New("duplicate durable actor")
	}
	if !d.watched[name] {
		if err := d.tree.Add(name, "", 0); err != nil {
			return err
		}
	}
	st, err := mailbox.Open(d.opts.Mailbox, name)
	if err != nil {
		return err
	}
	box := &inbox{store: st, name: name, program: d.program}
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
	return s.mesh.Spawn(name, func(ctx context.Context, m Message) (Reply, error) {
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

// Acknowledge admission only after the queue is durable. A repeated ticket
// must match every byte of the original request, including both endpoints.
func (b *inbox) admit(l letter) (*Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !l.valid() || l.To != b.name {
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
	if len(r.Image.Pending) >= mailboxSize || len(r.Image.Spent)+len(r.Image.Pending) >= maxTickets {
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
		Observation: slices.Clone(w.Observation), Decision: slices.Clone(w.Decision), Confidence: w.Confidence, Previous: slices.Clone(i.Previous[l.From])}
	reply, err := handle(in)
	if err != nil {
		return Reply{}, false, err
	}
	if reply.Line <= 0 || (reply.Kind != "refer" && reply.Kind != "echo" && reply.Kind != "which") || !actorSymbols(reply.Tokens) {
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
