// Command wire transfers Fari v0 frames between two local-only Comlink
// handsets. All identities, graph state and the Unix sockets last one run.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/WillBeebe/comlink/internal/handset"
	"github.com/WillBeebe/nexum/v3/circuit"
	"github.com/WillBeebe/nexum/v3/nex"
)

type peer struct {
	phone  *handset.Phone
	events chan handset.Event
	key    nex.Identity
	*replica
}

func number(name string) string { return "mother00" + strings.Repeat(name, 120) }

func connect(ctx context.Context, dir string, issuer circuit.Identity, self, other string) (*peer, error) {
	id, err := circuit.NewIdentity()
	if err != nil {
		return nil, err
	}
	pub, err := id.Public()
	if err != nil {
		return nil, err
	}
	cred, err := circuit.Mint(issuer, number(self), pub)
	if err != nil {
		return nil, err
	}
	cfg := handset.Config{
		Identity: id, Credential: cred,
		Roots: map[string]string{"mother00": base64.StdEncoding.EncodeToString(cred.Mother)},
		Local: &handset.LocalConfig{Dir: dir, Peers: []string{number(other)}, Only: true},
	}
	key, err := nex.NewIdentity() // Decision key separate from disposable handset.
	if err != nil {
		return nil, err
	}
	p := &peer{key: key, events: make(chan handset.Event, 8)}
	p.phone, err = handset.Connect(ctx, cfg, "", "", "", func(e handset.Event) { p.events <- e })
	return p, err
}

func (p *peer) receive(ctx context.Context, call, kind, from string) (handset.Event, error) {
	select {
	case e := <-p.events:
		if e.Call != call || e.Type != kind || e.Packet.From != number(from) {
			return handset.Event{}, errors.New("unexpected handset event")
		}
		return e, nil
	case <-ctx.Done():
		return handset.Event{}, ctx.Err()
	}
}

func pair(a, b *peer, bundle string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	call, err := a.phone.Dial(ctx, number("b"))
	if err != nil {
		return "", err
	}
	if _, err := b.receive(ctx, call, "ring", "a"); err != nil {
		return "", err
	}
	if err := b.phone.Act(ctx, call, "answer", ""); err != nil {
		return "", err
	}
	if _, err := a.receive(ctx, call, "answer", "b"); err != nil {
		return "", err
	}
	ap, err := a.key.Public()
	if err != nil {
		return "", err
	}
	bp, err := b.key.Public()
	if err != nil {
		return "", err
	}
	for _, p := range []*peer{a, b} {
		p.replica, err = newReplica(call, bundle, ap, bp)
		if err != nil {
			return "", err
		}
	}
	return call, nil
}

func transfer(call string, sender, receiver *peer, t turn) (receipt, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := sender.sign(t, sender.key)
	if err != nil {
		return receipt{}, err
	}
	if err := sender.phone.Act(ctx, call, "say", string(raw)); err != nil {
		return receipt{}, err
	}
	event, err := receiver.receive(ctx, call, "say", t.From)
	if err != nil {
		return receipt{}, err
	}
	out, err := receiver.open(t.From, []byte(event.Text))
	if err != nil {
		return receipt{}, err
	}
	if out.Root != sender.graph.Root() || out.ID != sender.last {
		return receipt{}, errors.New("replicas diverged")
	}
	// The handset clears Body before notifying us. Estimate compact packet
	// size using the pinned circuit format (12-byte nonce, 16-byte tag).
	// A base64 field has the same encoded length for any bytes of that size.
	out.SealedBytes = out.Bytes + 12 + 16
	event.Packet.Body = make([]byte, out.SealedBytes)
	encoded, err := json.Marshal(event.Packet)
	if err != nil {
		return receipt{}, err
	}
	out.PacketBytes = len(encoded)
	return out, nil
}

func run(bundle string, in io.Reader, out io.Writer) error {
	if !isHex(bundle, 64) {
		return errors.New("-bundle requires a SHA-256 hex digest")
	}
	// Keep Unix socket paths short even when TMPDIR is long on macOS.
	dir, err := os.MkdirTemp("/tmp", "fari-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	issuer, err := circuit.NewIdentity()
	if err != nil {
		return err
	}
	a, err := connect(context.Background(), dir, issuer, "a", "b")
	if err != nil {
		return err
	}
	defer a.phone.Close()
	b, err := connect(context.Background(), dir, issuer, "b", "a")
	if err != nil {
		return err
	}
	defer b.phone.Close()
	call, err := pair(a, b, bundle)
	if err != nil {
		return err
	}
	scanner, enc := bufio.NewScanner(in), json.NewEncoder(out)
	for scanner.Scan() {
		var t turn
		if err := decode(scanner.Bytes(), &t); err != nil {
			return err
		}
		sender, receiver := a, b
		if t.From == "b" {
			sender, receiver = b, a
		}
		// A local grammar error is known to precede any signature or send.
		// Other failures are terminal. Never retry an ambiguous delivery.
		if err := sender.check(t); err != nil {
			if err := enc.Encode(map[string]string{"rejected": err.Error()}); err != nil {
				return err
			}
			continue
		}
		r, err := transfer(call, sender, receiver, t)
		if err != nil {
			return err
		}
		// Direct write to stdout so the next model turn can await this receipt.
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	bundle := flag.String("bundle", "", "SHA-256 binding the ordered pair and bundle")
	flag.Parse()
	if err := run(*bundle, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "wire:", err)
		os.Exit(1)
	}
}
