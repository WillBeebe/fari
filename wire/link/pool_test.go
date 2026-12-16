package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func testBinding(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func TestPairPoolReuseAndConcurrentHandlers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	p, err := NewPairPoolV1(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Lazy init: no temp dir or lanes created before first exchange.
	if st := p.Stats(); st.Dialed != 0 || st.Exchanges != 0 {
		t.Fatalf("expected lazy init, got %+v", st)
	}

	const concurrent = 10 // > maxLanes (2): must not deadlock when all handlers block together.
	var entered sync.WaitGroup
	entered.Add(concurrent)
	release := make(chan struct{})

	type outcome struct {
		req, resp Receipt
		err       error
	}
	outs := make([]outcome, concurrent)
	var wg sync.WaitGroup
	for i := range concurrent {
		wg.Go(func() {
			tok := []uint16{uint16(i % 16)}
			req, resp, err := p.Exchange(ctx, testBinding(fmt.Sprintf("c-%d", i)), "say", tok, func(r Receipt) (string, []uint16, error) {
				entered.Done()
				select {
				case <-release:
				case <-ctx.Done():
					return "", nil, ctx.Err()
				}
				return "echo", r.Tokens, nil
			})
			outs[i] = outcome{req, resp, err}
		})
	}
	entered.Wait()
	close(release)
	wg.Wait()

	seenIDs := map[string]bool{}
	seenRoots := map[string]bool{}
	for i, o := range outs {
		if o.err != nil {
			t.Fatalf("exchange %d failed: %v", i, o.err)
		}
		if o.req.From != "a" || o.req.Seq != 1 || o.req.ReplyTo != "" ||
			o.resp.From != "b" || o.resp.Seq != 2 || o.resp.ReplyTo != o.req.ID ||
			!slices.Equal(o.resp.Tokens, []uint16{uint16(i % 16)}) {
			t.Fatalf("exchange %d bad receipts: %+v / %+v", i, o.req, o.resp)
		}
		if seenIDs[o.req.ID] || seenIDs[o.resp.ID] || seenRoots[o.req.Root] || seenRoots[o.resp.Root] {
			t.Fatalf("exchange %d reused receipt ID or root", i)
		}
		seenIDs[o.req.ID], seenIDs[o.resp.ID] = true, true
		seenRoots[o.req.Root], seenRoots[o.resp.Root] = true, true
	}

	// Capture temp dir before Close to verify cleanup.
	p.mu.Lock()
	dir := p.dir
	p.mu.Unlock()
	if dir == "" {
		t.Fatal("expected initialized socket dir")
	}

	st := p.Stats()
	if st.Dialed < 1 || st.Dialed > 2 || st.Reused < int64(concurrent*2-2) || st.Exchanges != concurrent {
		t.Fatalf("unexpected reuse stats: %+v", st)
	}

	// Max v1 frame (4,096 symbols) must succeed across the shared pool.
	big := make([]uint16, limits.V1.FrameSymbols)
	for i := range big {
		big[i] = uint16(i % 16)
	}
	req, resp, err := p.Exchange(ctx, testBinding("big-v1"), "teach", big, func(r Receipt) (string, []uint16, error) {
		return "refer", r.Tokens, nil
	})
	if err != nil || !slices.Equal(req.Tokens, big) || !slices.Equal(resp.Tokens, big) {
		t.Fatalf("big v1 exchange failed: err=%v reqLen=%d respLen=%d", err, len(req.Tokens), len(resp.Tokens))
	}

	p.Close()
	p.Close() // idempotent
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("socket dir %s still exists after Close: %v", dir, err)
	}
	if _, _, err := p.Exchange(ctx, testBinding("after-close"), "say", []uint16{1}, func(Receipt) (string, []uint16, error) {
		return "echo", []uint16{1}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled after Close, got %v", err)
	}
}

func TestPairPoolCancellationAndErrors(t *testing.T) {
	if _, err := NewPairPoolV1(nil, 2); err == nil {
		t.Fatal("accepted nil ctx")
	}
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if _, err := NewPairPoolV1(canceled, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled, got %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := NewPairPoolV1(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// Invalid arguments.
	okHandle := func(r Receipt) (string, []uint16, error) { return "echo", r.Tokens, nil }
	for _, tc := range []struct {
		name    string
		binding string
		kind    string
		tokens  []uint16
	}{
		{"short_binding", "abcd", "say", []uint16{1}},
		{"upper_binding", strings.ToUpper(testBinding("u")), "say", []uint16{1}},
		{"empty_tokens", testBinding("e"), "say", nil},
		{"too_many_tokens", testBinding("m"), "say", make([]uint16, limits.V1.FrameSymbols+1)},
		{"bad_kind", testBinding("k"), "echo", []uint16{1}},
	} {
		if _, _, err := p.Exchange(ctx, tc.binding, tc.kind, tc.tokens, okHandle); err == nil {
			t.Errorf("%s: unexpectedly succeeded", tc.name)
		}
	}

	// Handler error does not poison the pool.
	wantErr := errors.New("handler refused")
	if _, _, err := p.Exchange(ctx, testBinding("err"), "say", []uint16{1}, func(Receipt) (string, []uint16, error) {
		return "", nil, wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("expected handler error, got %v", err)
	}

	// Cancel mid-handler, then confirm subsequent exchange succeeds cleanly.
	hCtx, hCancel := context.WithCancel(ctx)
	if _, _, err := p.Exchange(hCtx, testBinding("cancel-h"), "say", []uint16{2}, func(Receipt) (string, []uint16, error) {
		hCancel()
		return "echo", []uint16{2}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled, got %v", err)
	}

	// Verify pool remains usable after cancellation and retires any closed lane cleanly.
	if _, resp, err := p.Exchange(ctx, testBinding("recover"), "say", []uint16{9}, okHandle); err != nil || !slices.Equal(resp.Tokens, []uint16{9}) {
		t.Fatalf("recovery failed: %v %+v", err, resp)
	}
}

func TestPairPoolReplayAndCrossTicketRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := NewPairPoolV1(ctx, 1) // force every exchange onto the exact same handset lane and keys
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.ensureInit(); err != nil {
		t.Fatal(err)
	}

	bind := func(domain, digest, from, to, ticket string) string {
		sum := sha256.Sum256([]byte(strings.Join([]string{domain, digest, from, to, ticket}, "\x00")))
		return hex.EncodeToString(sum[:])
	}
	d1 := strings.Repeat("aa", 32)
	d2 := strings.Repeat("bb", 32)
	baseBind := bind("fari/actor/2", d1, "conductor", "choir[0]", "r1[0]")

	callerA, err := NewDialogueV1(baseBind, true, p.keyA, p.pubB)
	if err != nil {
		t.Fatal(err)
	}
	defer callerA.close()
	calleeA, err := NewDialogueV1(baseBind, false, p.keyB, p.pubA)
	if err != nil {
		t.Fatal(err)
	}
	defer calleeA.close()

	reqWire, _, err := callerA.Sign("say", []uint16{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	// Relay the signed request over the shared Comlink lane.
	deliveredReq, err := p.relay(ctx, "a", reqWire)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := calleeA.Receive(deliveredReq); err != nil {
		t.Fatalf("legitimate request rejected: %v", err)
	}
	respWire, _, err := calleeA.Sign("echo", []uint16{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	deliveredResp, err := p.relay(ctx, "b", respWire)
	if err != nil {
		t.Fatal(err)
	}
	// Replaying the same request into a dialogue that already received it must fail
	// (and retire the dialogue, rejecting any subsequent Sign).
	calleeReplay, err := NewDialogueV1(baseBind, false, p.keyB, p.pubA)
	if err != nil {
		t.Fatal(err)
	}
	defer calleeReplay.close()
	if _, err := calleeReplay.Receive(deliveredReq); err != nil {
		t.Fatal(err)
	}
	if _, err := calleeReplay.Receive(deliveredReq); err == nil {
		t.Fatal("accepted replayed request on same dialogue")
	}
	if _, _, err := calleeReplay.Sign("echo", []uint16{1, 2, 3}); err == nil {
		t.Fatal("dialogue remained usable after rejected replay")
	}

	// Cross-ticket, cross-recipient, cross-sender, cross-digest, and cross-domain
	// dialogues sharing the exact same pool keys and handset lane must reject reqWire.
	for _, tc := range []struct {
		name    string
		binding string
		v0      bool
	}{
		{"different_ticket", bind("fari/actor/2", d1, "conductor", "choir[0]", "r1[1]"), false},
		{"different_recipient", bind("fari/actor/2", d1, "conductor", "choir[1]", "r1[0]"), false},
		{"different_sender", bind("fari/actor/2", d1, "other", "choir[0]", "r1[0]"), false},
		{"different_digest", bind("fari/actor/2", d2, "conductor", "choir[0]", "r1[0]"), false},
		{"different_domain", bind("fari/actor/1", d1, "conductor", "choir[0]", "r1[0]"), false},
		{"v0_downgrade", baseBind, true},
	} {
		t.Run("req_"+tc.name, func(t *testing.T) {
			var other *Dialogue
			var err error
			if tc.v0 {
				other, err = NewDialogue(tc.binding, false, p.keyB, p.pubA)
			} else {
				other, err = NewDialogueV1(tc.binding, false, p.keyB, p.pubA)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer other.close()
			replayed, err := p.relay(ctx, "a", reqWire)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := other.Receive(replayed); err == nil {
				t.Fatalf("accepted cross-context request for %s", tc.name)
			}
		})
	}

	// Tampered request envelope (1-byte token flip) must fail verification.
	tampered := slices.Clone(deliveredReq)
	idx := strings.Index(string(tampered), "[1,2,3]")
	if idx < 0 {
		t.Fatalf("tokens missing in %s", tampered)
	}
	tampered[idx+1] = '9'
	freshCallee, err := NewDialogueV1(baseBind, false, p.keyB, p.pubA)
	if err != nil {
		t.Fatal(err)
	}
	defer freshCallee.close()
	if _, err := freshCallee.Receive(tampered); err == nil {
		t.Fatal("accepted tampered request envelope")
	}

	// Replaying ticket A's response onto ticket B's open caller dialogue must fail.
	otherBind := bind("fari/actor/2", d1, "conductor", "choir[1]", "r1[1]")
	callerB, err := NewDialogueV1(otherBind, true, p.keyA, p.pubB)
	if err != nil {
		t.Fatal(err)
	}
	defer callerB.close()
	if _, _, err := callerB.Sign("say", []uint16{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := callerB.Receive(deliveredResp); err == nil {
		t.Fatal("accepted cross-ticket response replay")
	}

	// Complete legitimate reply on callerA, then confirm replaying it fails.
	if _, err := callerA.Receive(deliveredResp); err != nil {
		t.Fatalf("legitimate reply rejected: %v", err)
	}
	if _, err := callerA.Receive(deliveredResp); err == nil {
		t.Fatal("accepted replayed reply on same dialogue")
	}

	if st := p.Stats(); st.Dialed != 1 {
		t.Fatalf("expected all replays to run over 1 shared lane, got %+v", st)
	}
}
