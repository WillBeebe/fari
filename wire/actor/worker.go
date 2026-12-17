package actor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/WillBeebe/fari/wire/mailbox"
	"github.com/WillBeebe/nexum/v3/nex"
)

var lifeID = regexp.MustCompile(`^[a-zA-Z0-9]{16,64}$`)

func validateImage(i image, digest string, version actorVersion) error {
	lim := version.limits()
	if i.Version != mailboxVersion || i.Program != digest || !actorName.MatchString(i.Name) || !actorName.MatchString(i.Role) ||
		!lifeID.MatchString(i.Life) || i.Previous == nil || len(i.Previous) >= lim.Actors ||
		len(i.Pending) > lim.MailboxDepth || len(i.Spent)+len(i.Pending) > lim.Tickets {
		return errors.New("invalid actor checkpoint")
	}
	w := i.Memory
	if w.Confidence < 0 || w.Confidence > 1 || len(w.Decision) > 15 || len(w.Observation) > 15 || !actorSymbols(w.Observation) || !actorSymbols(w.Decision) {
		return errors.New("invalid actor memory")
	}
	for peer, v := range i.Previous {
		if !actorName.MatchString(peer) || peer == i.Name || len(v) == 0 || !version.validSymbols(v, lim.FrameSymbols) {
			return errors.New("invalid sender memory")
		}
	}
	seen := map[string]bool{}
	for _, t := range i.Spent {
		if !actorName.MatchString(t) || seen[t] {
			return errors.New("invalid spent ticket")
		}
		seen[t] = true
	}
	for _, l := range i.Pending {
		if l.To != i.Name || !l.valid(version) || seen[l.Ticket] {
			return errors.New("invalid migrated request")
		}
		seen[l.Ticket] = true
	}
	return nil
}

func acceptOffer(dir, digest string, o offer, remote nex.Public, version actorVersion) (*inbox, status, error) {
	i := o.Image
	if !actorName.MatchString(o.Target) || !traceDigest.MatchString(o.Transfer) || nex.Verify(o.Public, "fari/move/1", o.proof(remote), o.Signature) != nil {
		return nil, status{}, errors.New("unverified actor transfer")
	}
	if o.Resume {
		if nex.Hash(i) != nex.Hash(locator(i)) || i.Program != digest || i.Version != mailboxVersion || !lifeID.MatchString(i.Life) || !actorName.MatchString(i.Name) || !actorName.MatchString(i.Role) {
			return nil, status{}, errors.New("invalid mailbox locator")
		}
	} else {
		if err := validateImage(i, digest, version); err != nil {
			return nil, status{}, err
		}
		if o.Transfer != transferID(o.Target, i) {
			return nil, status{}, errors.New("checkpoint digest mismatch")
		}
	}
	open := mailbox.Open
	if version == actor64 {
		open = mailbox.OpenV1
	}
	store, err := open(filepath.Join(dir, i.Life), i.Name)
	if err != nil {
		return nil, status{}, err
	}
	b := &inbox{store: store, program: digest, name: i.Name, version: version, v1: version == actor64}
	success := false
	defer func() {
		if !success {
			store.Close()
		}
	}()
	r, head, err := b.read()
	if err != nil {
		return nil, status{}, err
	}
	existing := head != ""
	if existing {
		// A repeated import is a lookup, never a restore over newer work.
		if r.Imported != o.Transfer || r.Image.Life != i.Life || r.Image.Role != i.Role || r.Retired != nil {
			return nil, status{}, errors.New("conflicting transfer")
		}
	} else {
		if o.Resume {
			return nil, status{}, errors.New("confirmed destination missing, refusing stale import")
		}
		r = record{Image: i, Done: map[string]completion{}, Imported: o.Transfer}
		head, err = b.save("", r)
		if err != nil {
			return nil, status{}, err
		}
	}
	success = true
	return b, status{Transfer: o.Transfer, Head: head, Queued: len(r.Image.Pending), Peers: len(r.Image.Previous), Applied: len(r.Done), Existing: existing}, nil
}

// The worker never runs the coordinator or reads the source's memory tree.
// It receives one signed checkpoint over Comlink and owns one actor.
func serveActor(ctx context.Context, opts Options, digest string, version actorVersion, handle func(Incoming) (Reply, error)) error {
	stream, err := workerPipes()
	if err != nil {
		return err
	}
	c, err := version.channel(ctx, stream, false, digest)
	if err != nil {
		return err
	}
	defer c.Close()
	key, err := nex.NewIdentity()
	if err != nil {
		return err
	}
	pub, err := key.Public()
	if err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	if err := sendPacket(c, station{host, os.Getpid(), pub}); err != nil {
		return err
	}
	var o offer
	if err := receivePacket(c, &o); err != nil {
		return err
	}
	b, st, err := acceptOffer(opts.Mailbox, digest, o, pub, version.deliveryVersion())
	if err != nil {
		return err
	}
	defer b.store.Close()
	if err := sendPacket(c, st); err != nil {
		return err
	}
	for {
		var q delivery
		if err := receivePacket(c, &q); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !actorName.MatchString(q.Ticket) || !actorName.MatchString(q.From) {
			return errors.New("invalid remote address")
		}
		dialect, err := version.dialogue(binding(o.Transfer, q.From, b.name, q.Ticket), false, key, o.Public)
		if err != nil {
			return err
		}
		msg, err := dialect.Receive(q.Wire)
		if err != nil {
			return err
		}
		l := letter{q.From, b.name, q.Ticket, msg.Kind, msg.Tokens}
		if _, err := b.admit(l); err != nil {
			return err
		}
		out, cached, err := b.apply(ctx, l, handle)
		if err != nil {
			return err
		}
		r, head, err := b.read()
		if err != nil {
			return err
		}
		a := answer{Ticket: q.Ticket, RequestID: msg.ID, Head: head, Applied: len(r.Done), Line: out.Line, Cached: cached}
		if q.Interrupt && !cached {
			// A controlled exit at the commit/reply boundary. Only the
			// checkpoint identity crosses the channel, never the answer.
			a.Interrupted = true
			return sendPacket(c, a)
		}
		a.Wire, _, err = dialect.Sign(out.Kind, out.Tokens)
		if err != nil {
			return err
		}
		if err := sendPacket(c, a); err != nil {
			return err
		}
	}
}
