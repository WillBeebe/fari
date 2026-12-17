package actor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/link"
)

func testDigest() string {
	sum := sha256.Sum256([]byte("voting-hedge-test"))
	return hex.EncodeToString(sum[:])
}

func asciiNibbles(s string) []uint16 {
	out := make([]uint16, 2*len(s))
	for i := range len(s) {
		out[2*i] = uint16(s[i] >> 4)
		out[2*i+1] = uint16(s[i] & 0x0f)
	}
	return out
}

func TestTallyTakesAscendingOrderAndClone(t *testing.T) {
	releaseLate := make(chan struct{})
	defer close(releaseLate)

	var gotTally Tally
	var stdout, stderr bytes.Buffer
	hosts := HostHandlers{
		"voice/say": func(ctx context.Context, in Incoming) (Reply, error) {
			switch in.Index {
			case 0:
				return Reply{Kind: "echo", Tokens: asciiNibbles("v0"), Line: 1}, nil
			case 1:
				return Reply{}, errors.New("voice1 failed")
			case 2:
				select {
				case <-ctx.Done():
					return Reply{}, ctx.Err()
				case <-releaseLate:
					return Reply{Kind: "echo", Tokens: asciiNibbles("late"), Line: 1}, nil
				}
			case 3:
				return Reply{Kind: "echo", Tokens: asciiNibbles("v3"), Line: 1}, nil
			}
			return Reply{Kind: "echo", Tokens: asciiNibbles("other"), Line: 1}, nil
		},
	}
	err := ExecuteV1WithHosts([]string{"-timeout", "5s", "-json"}, &stdout, &stderr, testDigest(), "", 0, func(s *Script) error {
		if err := s.Control("host", "voice", "say", 0); err != nil {
			return err
		}
		if err := s.Spawn("c", "c"); err != nil {
			return err
		}
		if err := s.SpawnPool("v", 4, "voice"); err != nil {
			return err
		}
		if err := s.SendGroup("c", "v", "r", "say", "", asciiNibbles("q")); err != nil {
			return err
		}
		tl, err := s.TallyGroup("r", 2*time.Second)
		if err != nil {
			return err
		}
		gotTally = tl
		return nil
	}, nil, hosts)
	if err != nil {
		t.Fatalf("ExecuteV1WithHosts: %v", err)
	}
	takes := gotTally.Takes()
	if len(takes) != 2 {
		t.Fatalf("got %d takes, want 2: %+v", len(takes), takes)
	}
	if takes[0].To != "v[0]" || takes[1].To != "v[3]" {
		t.Fatalf("takes out of order: %q, %q", takes[0].To, takes[1].To)
	}
	// Mutating the returned slice and token buffers must not affect subsequent calls.
	orig := append([]uint16(nil), takes[0].Response.Tokens...)
	takes[0].To = "mutated"
	takes[0].Response.Tokens[0] ^= 1
	again := gotTally.Takes()
	if again[0].To != "v[0]" || again[0].Response.Tokens[0] != orig[0] {
		t.Fatalf("Takes() did not return a deep clone: %+v", again[0])
	}
}

func TestParentReceiptBindingAndRejections(t *testing.T) {
	digest := testDigest()
	parent := HedgeParentDigest("parent-receipt-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := NewMeshV1(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	var mu sync.Mutex
	bindings := map[string]string{}
	seq := 0
	m.testExchange = func(ctx context.Context, binding, reqKind string, reqTokens []uint16, handle func(link.Receipt) (string, []uint16, error)) (link.Receipt, link.Receipt, error) {
		mu.Lock()
		seq++
		id := seq
		mu.Unlock()
		reqID := HedgeParentDigest("req", string(rune('a'+id)))
		reqRec := link.Receipt{From: "a", Seq: 1, Kind: reqKind, Tokens: reqTokens, ID: reqID, Root: reqID}
		rk, rt, err := handle(reqRec)
		if err != nil {
			return link.Receipt{}, link.Receipt{}, err
		}
		mu.Lock()
		bindings[string(decodeOrRaw(reqTokens))] = binding
		mu.Unlock()
		respID := HedgeParentDigest("resp", string(rune('a'+id)))
		respRec := link.Receipt{From: "b", Seq: 2, Kind: rk, Tokens: rt, ReplyTo: reqID, ID: respID, Root: respID}
		return reqRec, respRec, nil
	}

	noop := func(ctx context.Context, msg Message) (Reply, error) {
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
	}
	if err := m.Spawn("a", noop); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("b", noop); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("p", 2, noop); err != nil {
		t.Fatal(err)
	}

	f1, err := m.Send("a", "b", "t1", "say", asciiNibbles("noparent"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f1.Await(ctx); err != nil {
		t.Fatal(err)
	}
	f2, err := m.SendWithParent("a", "b", "t2", "say", asciiNibbles("withparent"), parent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f2.Await(ctx); err != nil {
		t.Fatal(err)
	}
	gf, err := m.SendGroupWithParent("a", "p", "g1", "say", asciiNibbles("grp"), parent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gf.AwaitSettled(ctx, time.Second); err != nil {
		t.Fatal(err)
	}

	wantNoParent := sha256Hex("fari/actor/2\x00" + digest + "\x00a\x00b\x00t1")
	wantParent := sha256Hex("fari/actor/2\x00" + digest + "\x00parent=" + parent + "\x00a\x00b\x00t2")
	if bindings["noparent"] != wantNoParent {
		t.Fatalf("no-parent binding mismatch: got %s want %s", bindings["noparent"], wantNoParent)
	}
	if bindings["withparent"] != wantParent {
		t.Fatalf("parent binding mismatch: got %s want %s", bindings["withparent"], wantParent)
	}
	if got := BindingDigest("fari/actor/2", digest, parent, "a", "p[0]", "g1[0]"); got != sha256Hex("fari/actor/2\x00"+digest+"\x00parent="+parent+"\x00a\x00p[0]\x00g1[0]") {
		t.Fatalf("group parent binding mismatch: %s", got)
	}

	// Reject NUL byte in parent.
	if _, err := m.SendWithParent("a", "b", "t3", "say", asciiNibbles("x"), "bad\x00p"); err == nil {
		t.Fatal("expected error for NUL in parent binding")
	}
	if _, err := m.SendGroupWithParent("a", "p", "g2", "say", asciiNibbles("x"), "bad\x00p"); err == nil {
		t.Fatal("expected error for NUL in group parent binding")
	}

	// Reject parent binding on v0 mesh.
	m0, err := NewMesh(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	defer m0.Close()
	if err := m0.Spawn("a", noop); err != nil {
		t.Fatal(err)
	}
	if err := m0.Spawn("b", noop); err != nil {
		t.Fatal(err)
	}
	if _, err := m0.SendWithParent("a", "b", "t1", "say", asciiNibbles("x"), parent); err == nil {
		t.Fatal("expected error for parent binding on v0 mesh")
	}
}

func TestHedgeCodecAndEvalMarks(t *testing.T) {
	// Exact 2047 B inline -> 4096 nibbles with 0x00 tag.
	p2047 := bytes.Repeat([]byte("a"), HedgeMaxInlineBytes)
	toks := EncodeHedgeFrame(p2047)
	if len(toks) != 4096 || toks[0] != 0 || toks[1] != 0 {
		t.Fatalf("2047 B frame len=%d tag=%d%d", len(toks), toks[0], toks[1])
	}
	tag, inline, _, err := DecodeHedgeFrame(toks)
	if err != nil || tag != HedgeFrameInline || !bytes.Equal(inline, p2047) {
		t.Fatalf("decode 2047 B failed: tag=%d err=%v", tag, err)
	}
	if _, err := VerifyHedgePayload(toks, p2047); err != nil {
		t.Fatalf("verify 2047 B failed: %v", err)
	}

	// 2048 B -> 0x01 + 32-byte SHA-256 = 66 nibbles.
	p2048 := bytes.Repeat([]byte("b"), HedgeMaxInlineBytes+1)
	dtoks := EncodeHedgeFrame(p2048)
	if len(dtoks) != 66 || dtoks[0] != 0 || dtoks[1] != 1 {
		t.Fatalf("2048 B frame len=%d tag=%d%d", len(dtoks), dtoks[0], dtoks[1])
	}
	tag, _, dig, err := DecodeHedgeFrame(dtoks)
	if err != nil || tag != HedgeFrameDigest || dig != sha256.Sum256(p2048) {
		t.Fatalf("decode 2048 B failed: tag=%d err=%v", tag, err)
	}
	if _, err := VerifyHedgePayload(dtoks, p2048); err != nil {
		t.Fatalf("verify 2048 B failed: %v", err)
	}
	if _, err := VerifyHedgePayload(dtoks, p2047); err == nil {
		t.Fatal("expected tamper error for digest payload <= 2047 B")
	}

	// Invalid frames.
	for _, bad := range [][]uint16{nil, {0}, {0, 0, 1}, {0, 2, 0, 0}, {0, 0, 16, 0}, {0, 1, 0, 0}} {
		if _, _, _, err := DecodeHedgeFrame(bad); err == nil {
			t.Fatalf("expected DecodeHedgeFrame error for %v", bad)
		}
	}

	// Judge request roundtrip and >2047 B digest rejection.
	in := HedgeJudgeInput{Floor: 40, Takes: []HedgeTake{{Index: 0, To: "v[0]", Text: "hello"}}}
	rtoks, err := EncodeHedgeJudgeRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	gotIn, err := DecodeHedgeJudgeRequest(rtoks)
	if err != nil || gotIn.Floor != 40 || len(gotIn.Takes) != 1 || gotIn.Takes[0].Text != "hello" {
		t.Fatalf("DecodeHedgeJudgeRequest mismatch: %+v err=%v", gotIn, err)
	}
	bigIn := HedgeJudgeInput{Takes: []HedgeTake{{Text: strings.Repeat("x", 2500)}}}
	bigToks, err := EncodeHedgeJudgeRequest(bigIn)
	if err != nil || len(bigToks) != 66 {
		t.Fatalf("expected digest frame for big judge request, len=%d err=%v", len(bigToks), err)
	}
	if _, err := DecodeHedgeJudgeRequest(bigToks); err == nil {
		t.Fatal("expected DecodeHedgeJudgeRequest to reject digest frame")
	}

	// EvalHedgeMarks filtering, spoofed survivor count ignored, and tie-break by lowest index.
	takes := []Result{
		{To: "v[3]", Response: link.Receipt{Tokens: asciiNibbles("three"), ID: "r3"}},
		{To: "v[1]", Response: link.Receipt{Tokens: asciiNibbles("one"), ID: "r1"}},
		{To: "v[2]", Response: link.Receipt{Tokens: asciiNibbles("low"), ID: "r2"}},
	}
	spoofed := EncodeHedgeFrame([]byte(`{"sound":[80,80,39],"done":[70,90,99],"nobody":12,"lead":20,"survivors":99}`))
	marks, err := EvalHedgeMarks(takes, 40, spoofed)
	if err != nil {
		t.Fatalf("EvalHedgeMarks: %v", err)
	}
	if marks.Survivors() != 2 || marks.Nobody() != 12 || marks.Done() != 90 || marks.Lead() != 20 || marks.TopSound() != 80 {
		t.Fatalf("unexpected marks: surv=%d nobody=%d done=%d lead=%d topSound=%d",
			marks.Survivors(), marks.Nobody(), marks.Done(), marks.Lead(), marks.TopSound())
	}
	top, ok := marks.Top()
	if !ok || top.Index != 1 || top.Text != "one" {
		t.Fatalf("expected tie-break winner v[1], got %+v ok=%v", top, ok)
	}
	leaders := marks.Leaders(1)
	if len(leaders) != 1 || leaders[0].Index != 1 {
		t.Fatalf("unexpected Leaders(1): %+v", leaders)
	}
	leaders[0].Tokens[0] ^= 1
	top2, _ := marks.Top()
	if top2.Tokens[0] == leaders[0].Tokens[0] {
		t.Fatal("Leaders did not clone tokens")
	}

	// All filtered below floor -> Survivors=0, Nobody=100, Done=0, Lead=0, BestSound=39.
	allLow, _ := EncodeHedgeMarks(HedgeJudgeReply{Sound: []uint64{10, 39, 20}, Done: []uint64{99, 99, 99}, Nobody: 0, Lead: 100})
	mLow, err := EvalHedgeMarks(takes, 40, allLow)
	if err != nil {
		t.Fatal(err)
	}
	if mLow.Survivors() != 0 || mLow.Nobody() != 100 || mLow.Done() != 0 || mLow.Lead() != 0 || mLow.TopSound() != 0 || mLow.BestSound() != 39 {
		t.Fatalf("all-low marks mismatch: %+v", mLow)
	}

	// Out-of-range and malformed rejections.
	badReplies := [][]uint16{
		EncodeHedgeFrame([]byte(`{"sound":[101,50,50]}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50,50,50],"done":[50,101,50]}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50,50,50],"nobody":101}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50,50,50],"lead":101}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50,50]}`)),
		EncodeHedgeFrame([]byte(`{"sound":[-1,50,50]}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50.5,50,50]}`)),
		EncodeHedgeFrame([]byte(`{"sound":[50,50,50],"done":[10]}`)),
		EncodeHedgeFrame([]byte(`not-json`)),
		dtoks,
	}
	for i, br := range badReplies {
		if _, err := EvalHedgeMarks(takes, 40, br); err == nil {
			t.Fatalf("case %d: expected EvalHedgeMarks error", i)
		}
	}
	if _, err := EvalHedgeMarks(nil, 40, allLow); err == nil {
		t.Fatal("expected error on empty takes")
	}
	if _, err := EvalHedgeMarks(takes, 101, allLow); err == nil {
		t.Fatal("expected error on floor > 100")
	}
}

func TestWireErrorPropagatesThroughTallyAndAwait(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := NewMeshV1(ctx, testDigest())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	m.testExchange = func(ctx context.Context, binding, reqKind string, reqTokens []uint16, handle func(link.Receipt) (string, []uint16, error)) (link.Receipt, link.Receipt, error) {
		return link.Receipt{}, link.Receipt{}, errors.New("signature verification failed")
	}
	noop := func(ctx context.Context, msg Message) (Reply, error) {
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
	}
	if err := m.Spawn("c", noop); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("j", noop); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("v", 2, noop); err != nil {
		t.Fatal(err)
	}

	gf, err := m.SendGroup("c", "v", "r", "say", asciiNibbles("q"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = gf.AwaitSettled(ctx, time.Second)
	if err == nil || !IsWireError(err) {
		t.Fatalf("expected WireError from AwaitSettled, got %v", err)
	}

	f, err := m.Send("c", "j", "jt", "say", asciiNibbles("q"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Await(ctx)
	if err == nil || !IsWireError(err) || IsHandlerError(err) {
		t.Fatalf("expected WireError (not HandlerError) from Await, got %v", err)
	}
}

func TestResolveHedgeLevelTieBreakAndExhaustion(t *testing.T) {
	mkMarks := func(takes []string, sound []uint64) HedgeMarks {
		t.Helper()
		res := make([]Result, len(takes))
		for i, s := range takes {
			res[i] = Result{To: "v[0]", Response: link.Receipt{Tokens: asciiNibbles(s), ID: "id-" + s, Root: "root-" + s}}
		}
		toks, _ := EncodeHedgeMarks(HedgeJudgeReply{Sound: sound, Done: sound})
		m, err := EvalHedgeMarks(res, 40, toks)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	// Equal-sound grant tie-breaks by lowest RoundID.
	win, _, _, _ := ResolveHedgeLevel([]HedgeOutcome{
		{Ruling: "grant_top", Marks: mkMarks([]string{"r5"}, []uint64{85}), RoundID: 5},
		{Ruling: "grant_top", Marks: mkMarks([]string{"r2"}, []uint64{85}), RoundID: 2},
	}, 2, 1, 3, 2)
	if win == nil || win.Text != "r2" {
		t.Fatalf("expected tie-break winner r2, got %+v", win)
	}

	// Escalate at top rung when sibling round defers: sibling continues to next depth.
	_, next, _, _ := ResolveHedgeLevel([]HedgeOutcome{
		{Ruling: "escalate", Marks: ZeroHedgeMarks(), RoundID: 1, Tier: 1, Payload: asciiNibbles("q")},
		{Ruling: "defer_top", Marks: mkMarks([]string{"keepme"}, []uint64{70}), RoundID: 2, Tier: 0, Payload: asciiNibbles("q"), JudgeReceiptID: "jid", JudgeReceiptRoot: "jroot"},
	}, 2, 1, 3, 2)
	if len(next) != 1 || decodeOrRaw(next[0].Payload) != "keepme" {
		t.Fatalf("expected only deferred sibling to continue, got %+v", next)
	}
	if next[0].Parent == "" {
		t.Fatal("expected non-empty parent digest for child-take node")
	}

	// All rounds escalate past top rung -> ladder exhausted, no fallback.
	win, next, fb, reason := ResolveHedgeLevel([]HedgeOutcome{
		{Ruling: "escalate", Marks: ZeroHedgeMarks(), RoundID: 1, Tier: 1, Payload: asciiNibbles("q")},
	}, 2, 1, 3, 2)
	if win != nil || len(next) != 0 || fb != nil || reason != "ladder exhausted" {
		t.Fatalf("expected ladder exhausted, got win=%v next=%v fb=%v reason=%q", win, next, fb, reason)
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func decodeOrRaw(toks []uint16) string {
	if s, ok := decodePrintableASCII(toks); ok {
		return s
	}
	return ""
}
