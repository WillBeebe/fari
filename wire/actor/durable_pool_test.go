package actor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/mailbox"
)

func closeInboxes(t *testing.T, boxes []*inbox) {
	t.Helper()
	for _, b := range boxes {
		if err := b.store.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestDurablePoolSharedLogThousandMembersAndReopen(t *testing.T) {
	const count = 1000
	dir := filepath.Join(t.TempDir(), "pool")
	boxes, _, err := openDurablePool(dir, meshTestDigest, "choir", count, "singer", true, limits.V1, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Only 1 append-only log file (.fmp) and 1 lock file (.lock) for 1,000 members.
	entries, err := os.ReadDir(dir)
	if err != nil {
		closeInboxes(t, boxes)
		t.Fatal(err)
	}
	var names []string
	var logFiles int
	for _, e := range entries {
		names = append(names, e.Name())
		if strings.HasSuffix(e.Name(), ".fmp") {
			logFiles++
		}
	}
	slices.Sort(names)
	if logFiles != 1 || !slices.Equal(names, []string{"choir.fmp", "choir.lock"}) {
		closeInboxes(t, boxes)
		t.Fatalf("expected 1 pool log + 1 lock file, got %v (logFiles=%d)", names, logFiles)
	}

	// Exclusive lease held while even one member inbox remains open.
	if err := boxes[0].store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openDurablePool(dir, meshTestDigest, "choir", count, "singer", true, limits.V1, nil); !errors.Is(err, mailbox.ErrBusy) {
		closeInboxes(t, boxes)
		t.Fatalf("expected ErrBusy while sibling inbox open, got %v", err)
	}
	// Double-close on member 0 must not drop refcount prematurely.
	if err := boxes[0].store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openDurablePool(dir, meshTestDigest, "choir", count, "singer", true, limits.V1, nil); !errors.Is(err, mailbox.ErrBusy) {
		closeInboxes(t, boxes)
		t.Fatalf("double-close released shared lease early: %v", err)
	}

	// Concurrent interleaved admit/apply on distinct remaining members.
	active := []int{1, 2, 17, 63, 255, 512, 777, 999}
	var wg sync.WaitGroup
	errs := make(chan error, len(active))
	for _, idx := range active {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			member := fmt.Sprintf("choir[%d]", i)
			ticket := fmt.Sprintf("t[%d]", i)
			tok := []uint16{uint16(i % 16)}
			l := letter{From: "ada", To: member, Ticket: ticket, Kind: "say", Tokens: tok}
			if _, err := boxes[i].admit(l); err != nil {
				errs <- err
				return
			}
			reply, cached, err := boxes[i].apply(t.Context(), l, func(in Incoming) (Reply, error) {
				if in.Index != i || in.To != member || in.Role != "singer" {
					return Reply{}, fmt.Errorf("unexpected incoming: %+v", in)
				}
				return Reply{Kind: "echo", Line: 3, Tokens: in.Tokens}, nil
			})
			if err != nil || cached || !slices.Equal(reply.Tokens, tok) {
				errs <- fmt.Errorf("member %d apply: reply=%+v cached=%v err=%v", i, reply, cached, err)
			}
		}(idx)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		closeInboxes(t, boxes)
		t.Fatal(err)
	}

	// Closing every remaining inbox releases the shared PoolStore lease.
	closeInboxes(t, boxes)

	// Reopen with wrong role must fail cleanly and still release the lease.
	if _, _, err := openDurablePool(dir, meshTestDigest, "choir", count, "other", true, limits.V1, nil); err == nil {
		t.Fatal("accepted incompatible role on reopen")
	}

	// Reopen and verify persisted state + duplicate ticket idempotency.
	reopened, _, err := openDurablePool(dir, meshTestDigest, "choir", count, "singer", true, limits.V1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeInboxes(t, reopened)
	for _, i := range active {
		member := fmt.Sprintf("choir[%d]", i)
		ticket := fmt.Sprintf("t[%d]", i)
		tok := []uint16{uint16(i % 16)}
		r, _ := durableRead(t, reopened[i])
		if !slices.Equal(r.Image.Previous["ada"], tok) || !slices.Contains(r.Image.Spent, ticket) || len(r.Image.Pending) != 0 {
			t.Fatalf("member %d lost state after reopen: %+v", i, r.Image)
		}
		l := letter{From: "ada", To: member, Ticket: ticket, Kind: "say", Tokens: tok}
		if _, err := reopened[i].admit(l); err != nil {
			t.Fatalf("member %d idempotent re-admit failed: %v", i, err)
		}
		reply, cached, err := reopened[i].apply(t.Context(), l, func(Incoming) (Reply, error) {
			return Reply{}, errors.New("handler re-ran after durable commit")
		})
		if err != nil || !cached || !slices.Equal(reply.Tokens, tok) {
			t.Fatalf("member %d cached replay failed: reply=%+v cached=%v err=%v", i, reply, cached, err)
		}
	}
	// Untouched member remained isolated with empty history.
	r0, _ := durableRead(t, reopened[0])
	if len(r0.Image.Previous) != 0 || len(r0.Image.Spent) != 0 || len(r0.Done) != 0 {
		t.Fatalf("untouched member mutated: %+v", r0)
	}
}

func TestDurablePoolTruncatedTailRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "trunc")
	boxes, _, err := openDurablePool(dir, meshTestDigest, "choir", 4, "singer", true, limits.V1, nil)
	if err != nil {
		t.Fatal(err)
	}
	l0 := letter{From: "ada", To: "choir[0]", Ticket: "r[0]", Kind: "say", Tokens: []uint16{4}}
	if _, err := boxes[0].admit(l0); err != nil {
		closeInboxes(t, boxes)
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "choir.fmp")
	goodInfo, err := os.Stat(logPath)
	if err != nil {
		closeInboxes(t, boxes)
		t.Fatal(err)
	}
	l1 := letter{From: "ada", To: "choir[1]", Ticket: "r[1]", Kind: "say", Tokens: []uint16{7}}
	if _, err := boxes[1].admit(l1); err != nil {
		closeInboxes(t, boxes)
		t.Fatal(err)
	}
	closeInboxes(t, boxes)

	full, err := os.ReadFile(logPath)
	if err != nil || int64(len(full)) <= goodInfo.Size()+16 {
		t.Fatalf("unexpected log size %d (good=%d) err=%v", len(full), goodInfo.Size(), err)
	}
	// Simulate crash truncating mid-record on choir[1]'s admit.
	cut := goodInfo.Size() + (int64(len(full))-goodInfo.Size())/2
	if err := os.WriteFile(logPath, full[:cut], 0600); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := openDurablePool(dir, meshTestDigest, "choir", 4, "singer", true, limits.V1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeInboxes(t, reopened)
	r0, _ := durableRead(t, reopened[0])
	if len(r0.Image.Pending) != 1 || !r0.Image.Pending[0].matches(l0) {
		t.Fatalf("choir[0] lost committed record: %+v", r0.Image.Pending)
	}
	r1, _ := durableRead(t, reopened[1])
	if len(r1.Image.Pending) != 0 {
		t.Fatalf("choir[1] kept truncated record: %+v", r1.Image.Pending)
	}
	// Re-admitting l1 succeeds cleanly after tail trim.
	if _, err := reopened[1].admit(l1); err != nil {
		t.Fatal(err)
	}
}

func TestDurablePoolV0AndV1Caps(t *testing.T) {
	// v0 cap (1 MiB) rejects a record exceeding 1 MiB without corrupting prior state,
	// while v1 cap (16 MiB) accepts the same >1 MiB write and enforces 16 MiB.
	dir0 := filepath.Join(t.TempDir(), "v0")
	b0, _, err := openDurablePool(dir0, meshTestDigest, "choir", 2, "singer", false, limits.V0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeInboxes(t, b0)
	// v0 rejects bracketed pool letters in admit (Fari 1 strict naming).
	if _, err := b0[0].admit(letter{From: "ada", To: "choir[0]", Ticket: "t", Kind: "say", Tokens: []uint16{1}}); err == nil {
		t.Fatal("v0 inbox accepted bracketed pool member letter")
	}
	r0, h0 := durableRead(t, b0[0])
	bigTok := make([]uint16, 400000) // ~800 KB+ JSON array
	rBig := r0
	rBig.Image.Previous = map[string][]uint16{"ada": bigTok}
	if enc, err := json.Marshal(rBig); err != nil || len(enc) <= limits.V0.MailboxBytes/2 {
		t.Fatalf("unexpected encoded size %d err=%v", len(enc), err)
	}
	if _, err := b0[0].save(h0, rBig); err != nil {
		t.Fatalf("expected ~800 KB record to fit inside v0 1 MiB log: %v", err)
	}
	_, h1 := durableRead(t, b0[1])
	r1, _ := durableRead(t, b0[1])
	r1.Image.Previous = map[string][]uint16{"ada": bigTok}
	if _, err := b0[1].save(h1, r1); !errors.Is(err, mailbox.ErrFull) {
		t.Fatalf("expected ErrFull on second ~800 KB write under v0 1 MiB cap, got %v", err)
	}
	// Earlier committed record on choir[0] remains intact.
	after0, _ := durableRead(t, b0[0])
	if len(after0.Image.Previous["ada"]) != len(bigTok) {
		t.Fatal("v0 overflow corrupted choir[0] state")
	}

	// Exact boundary + overflow under v0 (1 MiB) and v1 (16 MiB) via PoolStore handle.
	for _, tc := range []struct {
		name string
		v1   bool
		lim  limits.Limits
	}{
		{name: "v0", v1: false, lim: limits.V0},
		{name: "v1", v1: true, lim: limits.V1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.name)
			boxes, _, err := openDurablePool(dir, meshTestDigest, "choir", 1, "singer", tc.v1, tc.lim, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer closeInboxes(t, boxes)
			info, err := os.Stat(filepath.Join(dir, "choir.fmp"))
			if err != nil {
				t.Fatal(err)
			}
			_, head, err := boxes[0].store.Load()
			if err != nil {
				t.Fatal(err)
			}
			rem := tc.lim.MailboxBytes - int(info.Size()) - mailbox.PoolFrameSize("choir[0]", 0)
			if _, err := boxes[0].store.Commit(head, make([]byte, rem+1)); !errors.Is(err, mailbox.ErrFull) {
				t.Fatalf("%s: expected ErrFull at cap+1, got %v", tc.name, err)
			}
			exact := bytes.Repeat([]byte{0x33}, rem)
			if _, err := boxes[0].store.Commit(head, exact); err != nil {
				t.Fatalf("%s: exact boundary failed: %v", tc.name, err)
			}
		})
	}
}

func TestScriptSpawnDurablePoolEndToEnd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "script")
	const count = 8
	var handled int
	var mu sync.Mutex
	handle := func(in Incoming) (Reply, error) {
		mu.Lock()
		handled++
		mu.Unlock()
		return Reply{Kind: "echo", Line: 5, Tokens: append(slices.Clone(in.Tokens), uint16(in.Index))}, nil
	}
	for pass := range 2 {
		err := ExecuteV1([]string{"-mailbox", dir, "-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
			if err := s.Spawn("ada", "sender"); err != nil {
				return err
			}
			if err := s.spawnDurablePool("choir", count, "singer"); err != nil {
				return err
			}
			// Dispatch a verified mesh request to choir[3] and choir[7] with durable admit + received.
			for _, idx := range []int{3, 7} {
				member := fmt.Sprintf("choir[%d]", idx)
				ticket := fmt.Sprintf("say_%d", idx)
				tok := []uint16{2}
				l := letter{From: "ada", To: member, Ticket: ticket, Kind: "say", Tokens: tok}
				saved, err := s.life.boxes[member].admit(l)
				if err != nil {
					return err
				}
				if pass == 1 {
					if saved == nil || !slices.Equal(saved.Response.Tokens, []uint16{2, uint16(idx)}) {
						return fmt.Errorf("pass 1 missing cached receipt for %s: %+v", member, saved)
					}
					continue
				}
				f, err := s.mesh.Send("ada", member, ticket, "say", tok)
				if err != nil {
					return err
				}
				res, err := f.Await(s.ctx)
				if err != nil {
					return err
				}
				if !slices.Equal(res.Response.Tokens, []uint16{2, uint16(idx)}) {
					return fmt.Errorf("unexpected response for %s: %v", member, res.Response.Tokens)
				}
				if err := s.life.received(res); err != nil {
					return err
				}
			}
			// Keep renderResults happy (requires >= 1 result when no group was awaited).
			s.groupAwaited = true
			return nil
		}, handle)
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}
	if handled != 2 {
		t.Fatalf("expected handler called twice total across replay, got %d", handled)
	}
	// Verify only 1 choir.fmp file (plus ada.fmb for singleton sender).
	matches, err := filepath.Glob(filepath.Join(dir, "choir*.fmp"))
	if err != nil || !slices.Equal(matches, []string{filepath.Join(dir, "choir.fmp")}) {
		t.Fatalf("unexpected pool log files: %v err=%v", matches, err)
	}
	// Verify lifetime.close() released choir.lock so a fresh PoolStore can open.
	ps, err := mailbox.OpenPoolV1(dir, "choir")
	if err != nil {
		t.Fatalf("pool lease not released after ExecuteV1: %v", err)
	}
	ps.Close()
}
