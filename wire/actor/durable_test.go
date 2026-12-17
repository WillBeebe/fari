package actor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/mailbox"
	"github.com/WillBeebe/nexum/v3/nex"
)

func durableOpen(t *testing.T, dir string) *inbox {
	t.Helper()
	st, err := mailbox.Open(dir, "luna")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &inbox{store: st, program: meshTestDigest, name: "luna"}
}

func durableSeed(t *testing.T, dir string) *inbox {
	t.Helper()
	b := durableOpen(t, dir)
	i := image{Version: mailboxVersion, Program: b.program, Life: "aUniqueActorLife23", Name: b.name, Role: "listener",
		Memory:   words{Observation: []uint16{0, 2}, Decision: []uint16{4}, Confidence: 0.75},
		Previous: map[string][]uint16{"ada": {5}}, Spent: []string{"earlier"}}
	if _, err := b.save("", record{Image: i, Done: map[string]completion{}}); err != nil {
		t.Fatal(err)
	}
	return b
}

func durableRead(t *testing.T, b *inbox) (record, string) {
	t.Helper()
	r, h, err := b.read()
	if err != nil || h == "" {
		t.Fatal("missing durable actor", err)
	}
	return r, h
}

func TestDurableAdmissionAndFIFO(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local")
	b := durableSeed(t, dir)
	first := letter{"ada", "luna", "first", "say", []uint16{1}}
	second := letter{"ada", "luna", "second", "teach", []uint16{2}}
	conflicts := func() {
		t.Helper()
		for _, bad := range []letter{
			{"neo", "luna", "first", "say", []uint16{1}},
			{"ada", "neo", "first", "say", []uint16{1}},
			{"ada", "luna", "first", "teach", []uint16{1}},
			{"ada", "luna", "first", "say", []uint16{9}},
		} {
			if _, err := b.admit(bad); err == nil {
				t.Fatal("accepted conflicting ticket", bad)
			}
		}
	}
	for _, l := range []letter{first, second} {
		if got, err := b.admit(l); err != nil || got != nil {
			t.Fatal(got, err)
		}
	}
	_, pending := durableRead(t, b)
	if _, err := b.admit(first); err != nil {
		t.Fatal(err)
	}
	conflicts()
	calls := 0
	handle := func(in Incoming) (Reply, error) {
		calls++
		reply := Reply{Kind: "refer", Tokens: in.Previous, Line: 8}
		clear(in.Tokens)
		return reply, nil
	}
	if _, _, err := b.apply(t.Context(), second, handle); err == nil || calls != 0 {
		t.Fatal("skipped queue head", err)
	}
	r, h := durableRead(t, b)
	if h != pending || !reflect.DeepEqual(r.Image.Pending, []letter{first, second}) {
		t.Fatal("queue changed", r.Image)
	}
	if err := b.store.Close(); err != nil {
		t.Fatal(err)
	}
	b = durableOpen(t, dir)
	got, cached, err := b.apply(t.Context(), first, handle)
	if err != nil || cached || !slices.Equal(got.Tokens, []uint16{5}) {
		t.Fatal(got, cached, err)
	}
	clear(got.Tokens)
	_, done := durableRead(t, b)
	// The worker committed but there is no verified receipt yet.
	if _, _, err := b.retire("node", "endpoint"); err == nil {
		t.Fatal("retired unacknowledged outcome")
	}
	conflicts()
	if err := b.store.Close(); err != nil {
		t.Fatal(err)
	}
	b = durableOpen(t, dir)
	if got, err := b.admit(first); err != nil || got != nil {
		t.Fatal(got, err)
	}
	got, cached, err = b.apply(t.Context(), first, handle)
	if err != nil || !cached || !slices.Equal(got.Tokens, []uint16{5}) || calls != 1 {
		t.Fatal(got, cached, err)
	}
	if _, h := durableRead(t, b); h != done {
		t.Fatal("duplicate request advanced state")
	}
	got, cached, err = b.apply(t.Context(), second, handle)
	if err != nil || cached || !slices.Equal(got.Tokens, first.Tokens) || calls != 2 {
		t.Fatal(got, cached, err)
	}
	r, _ = durableRead(t, b)
	if len(r.Image.Pending) != 0 || len(r.Done) != 2 || !slices.Equal(r.Image.Spent, []string{"earlier", "first", "second"}) ||
		!slices.Equal(r.Image.Previous["ada"], second.Tokens) {
		t.Fatal("unexpected committed state", r.Image)
	}
}

func TestDurableSupervisedRestartAndReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "actors")
	var luna, neo int
	handle := func(in Incoming) (Reply, error) {
		switch in.To {
		case "neo":
			neo++
		case "luna":
			luna++
			switch luna {
			case 1:
				clear(in.Tokens)
				panic("before commit")
			case 2:
				if !slices.Equal(in.Tokens, []uint16{1}) || len(in.Previous) != 0 {
					return Reply{}, errors.New("panic changed durable state")
				}
			case 3:
				if !slices.Equal(in.Tokens, []uint16{2}) || !slices.Equal(in.Previous, []uint16{1}) {
					return Reply{}, errors.New("out of sequence after recovery")
				}
			default:
				return Reply{}, errors.New("already handled")
			}
		}
		return Reply{Kind: "echo", Line: 9, Tokens: in.Tokens}, nil
	}
	var prior []byte
	for pass := range 2 {
		program := func(s *Script) error {
			if err := s.Control("supervisor", "choir", "", 1); err != nil {
				return err
			}
			if err := s.Control("watch", "luna", "choir", 0); err != nil {
				return err
			}
			if err := s.Control("watch", "neo", "choir", 0); err != nil {
				return err
			}
			if err := scriptSeats(s, "ada", "luna", "neo"); err != nil {
				return err
			}
			if s.Control("pause", "ada", "", 0) == nil || s.Control("resume", "luna", "", 0) == nil {
				return errors.New("invalid control accepted")
			}
			if err := s.Control("pause", "luna", "", 0); err != nil {
				return err
			}
			if s.Control("pause", "luna", "", 0) == nil || s.Send("luna", "ada", "forbidden", "say", "", []uint16{3}) == nil {
				return errors.New("paused actor still active")
			}
			for i, ticket := range []string{"one", "two"} {
				if err := s.Send("ada", "luna", ticket, "say", "", []uint16{uint16(i + 1)}); err != nil {
					return err
				}
			}
			if s.Send("ada", "luna", "one", "say", "", []uint16{1}) == nil || s.Send("ada", "neo", "one", "say", "", []uint16{1}) == nil {
				return errors.New("reused paused ticket")
			}
			if _, err := s.Await("one"); err == nil {
				return errors.New("awaited paused mailbox")
			}
			if err := s.Send("ada", "neo", "sibling", "say", "", []uint16{7}); err != nil {
				return err
			}
			if _, err := s.Await("sibling"); err != nil {
				return err
			}
			if err := s.Control("resume", "luna", "", 0); err != nil {
				return err
			}
			if s.Control("pause", "luna", "", 0) == nil {
				return errors.New("paused with outstanding tickets")
			}
			for i, ticket := range []string{"two", "one"} {
				got, err := s.Await(ticket)
				if err != nil {
					return err
				}
				if !slices.Equal(got, []uint16{uint16(2 - i)}) {
					return fmt.Errorf("wrong result for %s", ticket)
				}
			}
			for _, change := range []func(*Result){
				func(r *Result) { r.ReplyLine++ },
				func(r *Result) { r.Request.Tokens = []uint16{15} },
				func(r *Result) { r.Response.ReplyTo = nex.Hash("other request") },
			} {
				altered := s.completed[0]
				change(&altered)
				if s.life.received(altered) == nil {
					return errors.New("mismatched receipt accepted")
				}
			}
			events := s.life.tree.Events()
			if len(events) != 1-pass || pass == 0 && (events[0].Supervisor != "choir" || events[0].Name != "luna") {
				return fmt.Errorf("wrong restart charges %v", events)
			}
			return nil
		}
		var out bytes.Buffer
		if err := Execute([]string{"-mailbox", dir, "-json"}, &out, io.Discard, meshTestDigest, "", 0, program, handle); err != nil {
			t.Fatal(err)
		}
		if luna != 3 || neo != 1 {
			t.Fatal("unexpected activation counts", luna, neo)
		}
		if pass == 1 && !bytes.Equal(prior, out.Bytes()) {
			t.Fatal("receipt replay diverged")
		}
		prior = out.Bytes()
	}
}

func TestDurableRetirementSurvivesRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "source")
	b := durableSeed(t, dir)
	queued := letter{"ada", "luna", "queued", "say", []uint16{9}}
	if _, err := b.admit(queued); err != nil {
		t.Fatal(err)
	}
	i, f, err := b.retire("node", "first")
	if err != nil || f.Confirmed || f.Transfer != transferID("node", i) {
		t.Fatal(f, err)
	}
	for _, confirmed := range []bool{false, true} {
		if err := b.store.Close(); err != nil {
			t.Fatal(err)
		}
		b = durableOpen(t, dir)
		_, head := durableRead(t, b)
		if _, _, err := b.apply(t.Context(), queued, func(Incoming) (Reply, error) { t.Fatal("retired actor ran locally"); return Reply{}, nil }); err == nil {
			t.Fatal("retired actor accepted local delivery")
		}
		if _, err := b.admit(letter{"ada", "luna", "extra", "say", []uint16{5}}); err == nil {
			t.Fatal("new work at retired source")
		}
		if _, _, err := b.retire("node", "second"); err == nil {
			t.Fatal("changed destination")
		}
		if err := b.confirm(nex.Hash("wrong owner")); err == nil {
			t.Fatal("confirmed wrong transfer")
		}
		again, retry, err := b.retire("node", "first")
		if err != nil || retry.Transfer != f.Transfer || retry.Confirmed != confirmed || !reflect.DeepEqual(i, again) {
			t.Fatal("different transfer on retry", err)
		}
		if _, next := durableRead(t, b); head != next {
			t.Fatal("retries changed frozen source")
		}
		if err := b.confirm(f.Transfer); err != nil {
			t.Fatal(err)
		}
		if _, next := durableRead(t, b); (next == head) != confirmed {
			t.Fatal("confirmation did not commit exactly once")
		}
	}
}

func TestDurableSignedImportAndDuplicateDelivery(t *testing.T) {
	root := t.TempDir()
	source := durableSeed(t, filepath.Join(root, "source"))
	dir := filepath.Join(root, "destination")
	l := letter{"ada", "luna", "queued", "teach", []uint16{9}}
	if _, err := source.admit(l); err != nil {
		t.Fatal(err)
	}
	img, retired, err := source.retire("node", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	identity := func() (nex.Identity, nex.Public) {
		t.Helper()
		key, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := key.Public()
		if err != nil {
			t.Fatal(err)
		}
		return key, pub
	}
	sender, pub := identity()
	_, worker := identity()
	_, other := identity()
	sign := func(state image, transfer string, resume bool) offer {
		o := offer{Image: state, Target: retired.Target, Transfer: transfer, Resume: resume, Public: pub}
		o.Signature = nex.Sign(sender, "fari/move/1", o.proof(worker))
		return o
	}
	reject := func(o offer, peer nex.Public) {
		t.Helper()
		if b, _, err := acceptOffer(dir, meshTestDigest, o, peer, actorV0); err == nil || b != nil {
			t.Fatal("accepted invalid transfer")
		}
	}
	full := sign(img, retired.Transfer, false)
	tampered := full
	tampered.Signature = bytes.Clone(full.Signature)
	tampered.Signature[0] ^= 1
	reject(tampered, worker)
	tampered = full
	tampered.Image.Memory.Confidence = .25
	reject(tampered, worker)
	reject(full, other)
	stale := img
	stale.Spent = append(slices.Clone(img.Spent), l.Ticket)
	reject(sign(stale, transferID(retired.Target, stale), false), worker)
	// A confirmed reconnect may never recreate missing actor state.
	loc := locator(img)
	if !reflect.DeepEqual(loc, image{Version: img.Version, Program: img.Program, Name: img.Name, Role: img.Role, Life: img.Life}) {
		t.Fatal("locator discloses extra state")
	}
	reject(sign(loc, retired.Transfer, true), worker)
	reject(sign(img, retired.Transfer, true), worker)
	owner, status, err := acceptOffer(dir, meshTestDigest, full, worker, actorV0)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.store.Close()
	if status.Existing || status.Transfer != retired.Transfer || status.Queued != 1 || status.Peers != 1 || status.Applied != 0 {
		t.Fatal(status)
	}
	if err := source.confirm(status.Transfer); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.admit(letter{"ada", "luna", "earlier", "say", []uint16{8}}); err == nil {
		t.Fatal("revived pre-migration ticket")
	}
	if _, err := owner.admit(l); err != nil {
		t.Fatal(err)
	}
	calls := 0
	handle := func(in Incoming) (Reply, error) {
		calls++
		if !slices.Equal(in.Previous, []uint16{5}) || !slices.Equal(in.Observation, img.Memory.Observation) ||
			!slices.Equal(in.Decision, img.Memory.Decision) || in.Confidence != img.Memory.Confidence {
			return Reply{}, errors.New("lost actor memory")
		}
		return Reply{Kind: "refer", Tokens: in.Previous, Line: 11}, nil
	}
	reply, cached, err := owner.apply(t.Context(), l, handle)
	if err != nil || cached || !slices.Equal(reply.Tokens, []uint16{5}) {
		t.Fatal(reply, cached, err)
	}
	_, applied := durableRead(t, owner)
	if applied == status.Head {
		t.Fatal("no durable outcome")
	}
	if err := owner.store.Close(); err != nil {
		t.Fatal(err)
	}
	// Replay an uncertain original transfer, then resume with only a locator.
	// Neither path may replace the newer state or invoke the handler again.
	conflicting := img
	conflicting.Memory.Confidence = .125
	reject(sign(conflicting, transferID(retired.Target, conflicting), false), worker)
	for _, resume := range []bool{false, true} {
		o := full
		if resume {
			sender, pub = identity()
			_, worker = identity()
			o = sign(loc, retired.Transfer, true)
		}
		b, st, err := acceptOffer(dir, meshTestDigest, o, worker, actorV0)
		if err != nil {
			t.Fatal(err)
		}
		defer b.store.Close()
		if !st.Existing || st.Queued != 0 || st.Applied != 1 || st.Head != applied {
			t.Fatal("replaced newer state", st)
		}
		if _, err := b.admit(l); err != nil {
			t.Fatal(err)
		}
		answer, hit, err := b.apply(t.Context(), l, handle)
		if err != nil || !hit || calls != 1 || !reflect.DeepEqual(reply, answer) {
			t.Fatal(answer, hit, calls, err)
		}
		r, h := durableRead(t, b)
		if h != applied || !slices.Equal(r.Image.Previous["ada"], l.Tokens) {
			t.Fatal("duplicate advanced state")
		}
		if err := b.store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDurableAdmissionDuringHandler(t *testing.T) {
	b := durableSeed(t, filepath.Join(t.TempDir(), "local"))
	first := letter{"ada", "luna", "one", "say", []uint16{1}}
	second := letter{"ada", "luna", "two", "say", []uint16{2}}
	if _, err := b.admit(first); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, _, err := b.apply(t.Context(), first, func(in Incoming) (Reply, error) {
			close(started)
			<-release
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	}
	queued := make(chan error, 1)
	go func() { _, err := b.admit(second); queued <- err }()
	select {
	case err := <-queued:
		close(release)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("admission blocked on the first handler")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, _ := durableRead(t, b)
	if len(r.Image.Pending) != 1 || !r.Image.Pending[0].matches(second) || !slices.Equal(r.Image.Previous["ada"], first.Tokens) {
		t.Fatal("lost the appended tail or handler result")
	}
}

func TestRecoveredSourceCannotOriginateWork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local")
	b := durableSeed(t, dir)
	if _, _, err := b.retire("other", "endpoint"); err != nil {
		t.Fatal(err)
	}
	if err := b.store.Close(); err != nil {
		t.Fatal(err)
	}
	blocked := errors.New("application blocked")
	err := Execute([]string{"-mailbox", dir}, io.Discard, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("luna", "listener"); err != nil {
			return err
		}
		if err := s.Spawn("ada", "listener"); err != nil {
			return err
		}
		if err := s.Send("luna", "ada", "fresh", "say", "", []uint16{9}); err == nil {
			return errors.New("fresh work from a retired name")
		}
		r, _ := durableRead(t, s.life.boxes["ada"].inbox)
		if len(r.Image.Pending) != 0 {
			return errors.New("phantom work in recipient queue")
		}
		return blocked
	}, func(in Incoming) (Reply, error) { return Reply{}, errors.New("handler unexpectedly executed") })
	if !errors.Is(err, blocked) {
		t.Fatal(err)
	}
}
