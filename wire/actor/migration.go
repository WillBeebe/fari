package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"

	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/supervise"
	"github.com/WillBeebe/nexum/v3/nex"
)

// Only public keys leave a process. Comlink pins the remote application
// session, then both endpoints independently sign and verify each exchange.
type station struct {
	Host   string
	PID    int
	Public nex.Public
}
type offer struct {
	Image            image
	Target, Transfer string
	Resume           bool
	Public           nex.Public
	Signature        []byte
}

// Resume with a locator alone. A replacement process cannot reconstruct an
// answer from the old checkpoint if its own committed mailbox has vanished.
func locator(i image) image {
	return image{Version: i.Version, Program: i.Program, Life: i.Life, Name: i.Name, Role: i.Role}
}

func (o offer) proof(remote nex.Public) []string {
	return []string{o.Target, o.Transfer, nex.Hash(o.Image), o.Public.ID(), remote.ID(), fmt.Sprint(o.Resume)}
}

type status struct {
	Transfer, Head         string
	Queued, Peers, Applied int
	Existing               bool
}
type delivery struct {
	Ticket, From string
	Wire         []byte
	Interrupt    bool
}
type answer struct {
	Ticket, RequestID, Head string
	Applied, Line           int
	Cached, Interrupted     bool
	Wire                    []byte
}

func binding(transfer, from, to, ticket string) string {
	return nex.Hash([]string{"fari/delivery/1", transfer, from, to, ticket})
}

// Fari 1 and 2 share the original migration protocol. Fari 3 uses scaled
// channels and a separate dialogue domain for its wider symbol alphabet.
func (v actorVersion) deliveryVersion() actorVersion {
	if v == actor64 {
		return actor64
	}
	return actorV0
}

func (v actorVersion) dialogue(id string, caller bool, self nex.Identity, peer nex.Public) (*link.Dialogue, error) {
	if v == actor64 {
		return link.NewDialogue64(id, caller, self, peer)
	}
	return link.NewDialogue(id, caller, self, peer)
}

func sendPacket(c *link.Channel, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Send(raw)
}
func receivePacket(c *link.Channel, v any) error {
	raw, err := c.Receive()
	if err != nil {
		return err
	}
	return canonical(raw, v)
}

// A durable source tombstone is committed before sending the first byte of
// actor state. An uncertain cutover can only retry the exact same transfer.
type destination struct {
	ctx      context.Context
	owner    *lifetime
	actor    *resident
	target   string
	conn     *link.Channel
	child    *exec.Cmd
	station  station
	signer   nex.Identity
	transfer string
	injected bool
}

func (d *lifetime) move(ctx context.Context, b *resident, target string) (*destination, error) {
	peer := &destination{ctx: ctx, owner: d, actor: b, target: target}
	if err := peer.connect(); err != nil {
		peer.close()
		return nil, fmt.Errorf("migrate %s to %s: %w", b.name, target, err)
	}
	return peer, nil
}

func (p *destination) close() {
	if p.conn != nil {
		p.conn.Close()
		p.child.Wait()
		p.conn = nil
	}
}

func (p *destination) connect() error {
	d := p.owner
	channel, child, err := launch(p.ctx, d.opts, p.target, d.program, p.actor.version)
	if err != nil {
		return err
	}
	p.conn, p.child = channel, child
	var node station
	if err := receivePacket(channel, &node); err != nil {
		return fmt.Errorf("worker hello: %w", err)
	}
	if node.Host == "" || node.PID < 1 || node.Public.Validate() != nil {
		return errors.New("invalid worker identity")
	}
	p.station = node
	p.signer, err = nex.NewIdentity()
	if err != nil {
		return err
	}
	pub, err := p.signer.Public()
	if err != nil {
		return err
	}
	i, f, err := p.actor.retire(p.target, d.opts.Peer+"@"+node.Host)
	if err != nil {
		return err
	}
	p.transfer = f.Transfer
	if f.Confirmed {
		i = locator(i)
	}
	action := "fenced"
	if f.Confirmed {
		action = "reconnect"
	}
	if err := d.log(event{Action: action, Actor: i.Name, Transfer: f.Transfer, Queued: len(i.Pending), Peers: len(i.Previous)}); err != nil {
		return err
	}
	o := offer{Image: i, Target: p.target, Transfer: f.Transfer, Resume: f.Confirmed, Public: pub}
	o.Signature = nex.Sign(p.signer, "fari/move/1", o.proof(node.Public))
	if err := sendPacket(channel, o); err != nil {
		return err
	}
	var ack status
	if err := receivePacket(channel, &ack); err != nil {
		return fmt.Errorf("import confirmation: %w", err)
	}
	if ack.Transfer != f.Transfer || !traceDigest.MatchString(ack.Head) || f.Confirmed && !ack.Existing ||
		!ack.Existing && (ack.Queued != len(i.Pending) || ack.Peers != len(i.Previous) || ack.Applied != 0) {
		return errors.New("invalid migration confirmation")
	}
	if err := p.actor.confirm(f.Transfer); err != nil {
		return err
	}
	return d.log(event{Action: "owner", Actor: i.Name, Host: node.Host, PID: node.PID, Transfer: f.Transfer, Head: ack.Head,
		Queued: ack.Queued, Peers: ack.Peers, Applied: ack.Applied, Cached: ack.Existing})
}

// This is the only network operation the supervisor may repeat. A fresh
// request signature authenticates each attempt. The durable ticket identifies
// the logical application step and the destination caches its committed reply.
func (p *destination) deliver(ctx context.Context, l letter) (Result, error) {
	var result Result
	err := p.owner.tree.Run(ctx, l.To, func() error {
		if p.conn == nil {
			if err := p.connect(); err != nil {
				p.close()
				return err
			}
		}
		var err error
		result, err = p.exchange(l)
		if err != nil {
			p.close()
		}
		return err
	})
	return result, err
}

func (p *destination) exchange(l letter) (Result, error) {
	dial, err := p.actor.version.dialogue(binding(p.transfer, l.From, l.To, l.Ticket), true, p.signer, p.station.Public)
	if err != nil {
		return Result{}, err
	}
	wire, q, err := dial.Sign(l.Kind, l.Tokens)
	if err != nil {
		return Result{}, err
	}
	inject := !p.injected && l.Ticket == p.owner.opts.Interrupt
	if err := sendPacket(p.conn, delivery{l.Ticket, l.From, wire, inject}); err != nil {
		return Result{}, supervise.Retry(err)
	}
	raw, err := p.conn.Receive()
	if err != nil {
		return Result{}, supervise.Retry(err)
	}
	var a answer
	if err := canonical(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Ticket != l.Ticket || a.RequestID != q.ID || a.Line < 1 || a.Applied < 1 || !traceDigest.MatchString(a.Head) {
		return Result{}, errors.New("misdirected remote result")
	}
	e := event{Actor: l.To, Host: p.station.Host, PID: p.station.PID, Transfer: p.transfer, Ticket: l.Ticket, Head: a.Head, Cached: a.Cached, Applied: a.Applied}
	if a.Interrupted {
		if !inject || a.Cached || len(a.Wire) != 0 {
			return Result{}, errors.New("unexpected worker interruption")
		}
		p.injected = true
		e.Action = "interrupted"
		if err := p.owner.log(e); err != nil {
			return Result{}, err
		}
		return Result{}, supervise.Retry(errors.New("worker stopped after commit before reply"))
	}
	response, err := dial.Receive(a.Wire)
	if err != nil {
		return Result{}, err
	}
	e.Action = "remote"
	if err := p.owner.log(e); err != nil {
		return Result{}, err
	}
	return Result{From: l.From, To: l.To, Ticket: l.Ticket, Request: q, Response: response, ReplyLine: a.Line}, nil
}
