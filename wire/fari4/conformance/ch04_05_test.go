package conformance

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func TestConformance_Ch04_05(t *testing.T) {
	runChapters(t, "04", "05")
}

func c04_span(line int) spec.Span {
	return spec.Span{
		File:  "ch04_05.fari",
		Start: spec.Pos{Offset: line * 10, Line: line, Col: 1},
		End:   spec.Pos{Offset: line*10 + 5, Line: line, Col: 6},
	}
}

func c04_glyphWord(n int, glyph string) string {
	return strings.Repeat(glyph, n)
}

func c04_assertPlayOK(t *testing.T, tc CatalogCase, src, fnName string) *interp.Result {
	t.Helper()
	res, err := fari4.Play([]byte(src), fnName, defaultProf())
	if err != nil {
		t.Fatalf("%s fari4.Play(%s) failed: %v\nsource:\n%s", tc.ID, fnName, err, src)
	}
	if res == nil {
		t.Fatalf("%s fari4.Play returned nil result", tc.ID)
	}
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("%s leaked live linear origins after Play: %v", tc.ID, res.Audit.LiveLinear)
	}
	return res
}

func init() {
	// --- Chapter 04: Resources, effects, authority, IFC, and retry (T04-01..T04-13) ---

	// T04-01: capture Ticket in Fn even if map has one row -> reject F4-USE
	registerCase("T04-01", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
refrain bad_map(t: Ticket) -> Vec<Bool, 1> ! {await}
    xs = [1]
    return map(xs, fn(n: UInt) -> Bool ! {await}
        _ = await(t)
        return true
    end)
end
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companions:
		// 1) map over 1-row Vec with reusable closure not capturing Ticket.
		okMap := `fari 4
refrain ok_map() -> Vec<Bool, 1> ! {}
    xs = [true]
    return map(xs, fn(b: Bool) -> b)
end
`
		assertAdmitSource(t, tc, okMap, defaultProf())

		// 2) Once closure capturing Ticket and invoked once.
		okOnce := `fari 4
refrain ok_once(t: Ticket) -> Reply<Unit> ! {await}
    cb = once() -> Reply<Unit> ! {await}
        return await(t)
    end
    return cb()
end
`
		assertAdmitSource(t, tc, okOnce, defaultProf())
	})

	// T04-02: capture a ticket in Once and settle in every arm -> admit
	registerCase("T04-02", func(t *testing.T, tc CatalogCase) {
		// Nearest-invalid companion: omitting settlement in one arm fails F4-USE.
		badSrc := `fari 4
refrain unbalanced_once(flag: Bool, t: Ticket) -> Unit ! {await}
    cb = once() -> Unit ! {await}
        if flag
            _ = await(t)
        end
    end
    cb()
end
`
		assertRejectErr(t, CatalogCase{ID: tc.ID + "_companion", Code: string(spec.ErrUse), Expect: "unsettled arm"}, func() error {
			_, err := fari4.CheckWithProfile([]byte(badSrc), tc.ID+"_bad.fari", defaultProf())
			return err
		}())

		okSrc := `fari 4
refrain settle_once(flag: Bool, t: Ticket) -> Reply<Unit> ! {await}
    cb = once() -> Reply<Unit> ! {await}
        if flag
            return await(t)
        else
            return await(t)
        end
    end
    return cb()
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-03: evaluate f(move(ticket), try parse(text)) with no cleanup on parse failure -> reject F4-USE
	registerCase("T04-03", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain consume(t: Ticket, n: UInt) -> Reply<Unit> ! {await}
    return await(t)
end

refrain bad_order(t: Ticket, txt: Text<16>) -> Reply<Unit> ! {await, fail}
    return consume(move(t), try parse(txt))
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: parse first, then settle/transfer t on both Ok and Err arms.
		okSrc := `fari 4
refrain consume(t: Ticket, n: UInt) -> Reply<Unit> ! {await}
    return await(t)
end

refrain settle_none(t: Ticket) -> Option<Reply<Unit>> ! {await}
    _ = await(t)
    return None
end

refrain good_order(t: Ticket, txt: Text<16>) -> Option<Reply<Unit>> ! {await}
    match parse(txt)
        Ok(n) -> return Some(consume(move(t), n))
        Err(_) -> return settle_none(move(t))
    end
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-04: discard linear error data with try -> reject F4-USE
	registerCase("T04-04", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain bad_try(r: Result<Bool, Ticket>) -> Bool ! {fail}
    return try r
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: explicit match transfers/settles the linear error Ticket.
		okMatchSrc := `fari 4
refrain ok_match(r: Result<Bool, Ticket>) -> Bool ! {await}
    return match r
        Ok(b)  -> b
        Err(t) -> false
    end
end
`
		// Verify match requires settling linear Err(t): omitting await(t) rejects F4-USE, awaiting admits.
		_, errUnsettled := fari4.CheckWithProfile([]byte(okMatchSrc), tc.ID+"_unsettled.fari", defaultProf())
		assertRejectErr(t, CatalogCase{ID: tc.ID + "_match_unsettled", Code: string(spec.ErrUse), Expect: "linear Err payload must settle"}, errUnsettled)

		okSettleSrc := `fari 4
refrain ok_try_match(r: Result<Bool, Ticket>) -> Bool ! {await}
    match r
        Ok(b)  -> return b
        Err(t) -> return await_false(t)
    end
end

refrain await_false(t: Ticket) -> Bool ! {await}
    _ = await(t)
    return false
end
`
		assertAdmitSource(t, tc, okSettleSrc, defaultProf())

		// Also verify handled linear try_err via uses.CallStage (nearest-valid handler transfer).
		chkCtx := uses.NewContext(spec.PublicLabel())
		stage := uses.NewCallStage(chkCtx, c04_span(1))
		if d := stage.FailArg("ERR_LIN", &spec.TWriter{Scope: "S1"}, true, c04_span(2)); d != nil {
			t.Fatalf("%s handled linear error payload in CallStage failed: %v", tc.ID, d)
		}
	})

	// T04-05: call play in a total pure function -> reject F4-EFFECT
	registerCase("T04-05", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain pure_play() -> Unit ! {}
    play(1)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: declare ! {play}.
		okSrc := `fari 4
refrain do_play() -> Unit ! {play}
    play(1)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-06: write with record effect and a Grant but no writer -> reject F4-AUTH
	registerCase("T04-06", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
opaque Grant = Bytes<16,16> derives Data

refrain no_writer(grant: Grant) -> Unit ! {record}
    append_writer(grant)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: write through live Writer<S> handle.
		okSrc := `fari 4
refrain with_writer<S: Scope>(w: Writer<S>) -> Sealed ! {record<S>}
    w2 = append_writer(w, <01>)
    return finish_writer(w2)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-07: choose a constant public beep on a private condition -> reject F4-FLOW
	registerCase("T04-07", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain leak_beep(secret: Bool @ Alice) -> Unit ! {play}
    if secret
        play_cue(1)
    end
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: public condition driving play_cue.
		okSrc := `fari 4
refrain public_beep(pub: Bool) -> Unit ! {play}
    if pub
        play_cue(1)
    end
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-08: select zero-argument public output closure using private bit -> reject F4-FLOW
	registerCase("T04-08", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain leak_cb(secret: Bool @ Alice) -> Unit ! {play}
    cb: Fn() -> Unit ! {play} = if secret then fn() -> play_cue(1) else fn() -> ()
    cb()
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: select zero-arg closure on a public Bool.
		okSrc := `fari 4
refrain ok_cb(pub: Bool) -> Unit ! {play}
    cb: Fn() -> Unit ! {play} = if pub then fn() -> play_cue(1) else fn() -> ()
    cb()
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-09: public failure message includes private input length -> reject F4-FLOW
	registerCase("T04-09", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain leak_len(xs: Window<Bool,16> @ Alice) -> Unit ! {fail}
    fail BadLen len(xs)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: public input length in public failure message.
		okSrc := `fari 4
refrain public_len(xs: Window<Bool,16>) -> Unit ! {fail}
    fail BadLen len(xs)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-10: publish checksum of private recording to everyone -> reject F4-FLOW
	registerCase("T04-10", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain leak_sum(rec: Bytes<1,16> @ Alice) -> Unit ! {publish}
    publish(checksum(rec))
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: publish checksum to an authorized Alice permit, or checksum of public bytes.
		okSrc := `fari 4
refrain ok_sum<S: Scope>(pm: SendPermit<S, Alice>, rec: Bytes<1,16> @ Alice) -> Unit ! {publish<S>}
    publish(pm, checksum(rec))
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-11: transmit public input to a smaller authorized audience with a valid permit -> admit
	registerCase("T04-11", func(t *testing.T, tc CatalogCase) {
		okSrc := `fari 4
refrain shrink_ok<S: Scope>(pm: SendPermit<S, team>, msg: Bool) -> Unit ! {publish<S>}
    publish(pm, msg)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())

		// Direct label monotonicity check via uses.Checker: {Alice, Bob} -> {Alice} allowed; {Alice} -> {Alice, Bob} rejected.
		uChk := uses.NewChecker()
		ab := spec.SetLabel("Alice", "Bob")
		alice := spec.SetLabel("Alice")
		if d := uChk.CheckFlow(ab, spec.PublicLabel(), alice, c04_span(1), "shrink"); d != nil {
			t.Fatalf("%s expected {Alice,Bob} -> {Alice} to pass, got %v", tc.ID, d)
		}
		assertRejectDiag(t, CatalogCase{ID: tc.ID + "_widen", Code: string(spec.ErrFlow), Expect: "cannot widen audience"},
			uChk.CheckFlow(alice, spec.PublicLabel(), ab, c04_span(2), "widen"))
	})

	// T04-12: retry uncertain delivery with spent permission -> reject F4-RETRY
	registerCase("T04-12", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain bad_retry<S: Scope>(pm: SendPermit<S>) -> Unit ! {send<S>, await<S>}
    encore 2
        tkt = submit(1, pm)
        _ = await(tkt)
    end
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: encore 0 (single attempt, no retransmission of spent permission).
		okSrc := `fari 4
refrain single_attempt<S: Scope>(pm: SendPermit<S>) -> Unit ! {send<S>, await<S>}
    encore 0
        tkt = submit(1, pm)
        _ = await(tkt)
    end
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T04-13: encore 2 with three recoverable failures -> observe three attempts, handler once
	registerCase("T04-13", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain retry_three() -> Refusal ! {play, fail}
    encore 2
        play_cue("attempt")
        fail net_err "timeout"
    recourse as err
        play_cue("handled")
        return err
    end
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c04_assertPlayOK(t, tc, src, "retry_three")
		if res.Exit.Tag != spec.ExitNormal {
			t.Fatalf("%s expected normal exit after recourse handler, got %s", tc.ID, res.Exit)
		}
		if res.Cost.Retries != 2 {
			t.Fatalf("%s expected 2 retries (3 total attempts), got %d", tc.ID, res.Cost.Retries)
		}
		attempts, handled := 0, 0
		for _, ev := range res.Trace {
			if ev.Kind == "play_cue" && ev.Message == `"attempt"` {
				attempts++
			}
			if ev.Kind == "play_cue" && ev.Message == `"handled"` {
				handled++
			}
		}
		if attempts != 3 || handled != 1 {
			t.Fatalf("%s expected 3 attempts and 1 handler invocation, got attempts=%d handled=%d (trace=%+v)",
				tc.ID, attempts, handled, res.Trace)
		}
	})

	// --- Chapter 05: Conversations, sessions, actors, and tallies (T05-01..T05-29) ---

	// T05-01: say length 4096 without reference -> admit (complete)
	registerCase("T05-01", func(t *testing.T, tc CatalogCase) {
		src := fmt.Sprintf("fari 4\ns = a <say>%s\n", c04_glyphWord(4096, "<00>"))
		assertAdmitSource(t, tc, src, defaultProf())
		res := c04_assertPlayOK(t, tc, src, "")
		if len(res.Trace) != 1 || res.Trace[0].Kind != "frame" || res.Trace[0].FrameKind != "say" || len(res.Trace[0].Glyphs) != 4096 {
			t.Fatalf("%s expected 1 complete 4096-symbol say frame, got %+v", tc.ID, res.Trace)
		}
	})

	// T05-02: say length 0 -> reject F4-SIZE
	registerCase("T05-02", func(t *testing.T, tc CatalogCase) {
		assertRejectSource(t, tc, "fari 4\ns = a <say>\n", defaultProf())
		assertAdmitSource(t, tc, "fari 4\ns = a <say><00>\n", defaultProf())
	})

	// T05-03: echo without a reference -> reject F4-PROTOCOL
	registerCase("T05-03", func(t *testing.T, tc CatalogCase) {
		assertRejectSource(t, tc, "fari 4\ne = b <echo><01>\n", defaultProf())
		assertAdmitSource(t, tc, "fari 4\ns = a <say><01>\ne = b <echo><01> @s\n", defaultProf())
	})

	// T05-04: echo empty with a complete earlier citation -> admit (verified empty value)
	registerCase("T05-04", func(t *testing.T, tc CatalogCase) {
		src := "fari 4\ns = a <say><01><02>\ne = b <echo> @s\n"
		assertAdmitSource(t, tc, src, defaultProf())
		res := c04_assertPlayOK(t, tc, src, "")
		if len(res.Trace) != 2 || res.Trace[1].Kind != "frame" || res.Trace[1].FrameKind != "echo" || len(res.Trace[1].Glyphs) != 0 {
			t.Fatalf("%s expected verified empty echo trace, got %+v", tc.ID, res.Trace)
		}
	})

	// T05-05: echo distinct tokens from the cited payload -> admit (no equality evidence)
	registerCase("T05-05", func(t *testing.T, tc CatalogCase) {
		src := "fari 4\ns = a <say><01><02>\ne = b <echo><03><04><05> @s\n"
		assertAdmitSource(t, tc, src, defaultProf())

		// Companion: `expect e == s` compiles statically (no static equality evidence), fails dynamically.
		withExpect := src + "expect e == s\n"
		assertAdmitSource(t, tc, withExpect, defaultProf())
		res := c04_assertPlayOK(t, tc, withExpect, "")
		if res.Exit.Tag != spec.ExitFail || res.FailCode != "ExpectFailed" {
			t.Fatalf("%s companion expect e == s expected ExitFail(ExpectFailed), got %s (%q)", tc.ID, res.Exit, res.FailCode)
		}
	})

	// T05-06: which citing own say -> reject F4-PROTOCOL
	registerCase("T05-06", func(t *testing.T, tc CatalogCase) {
		assertRejectSource(t, tc, "fari 4\ns = a <say><01>\nq = a <which> @s\n", defaultProf())
		assertAdmitSource(t, tc, "fari 4\ns = a <say><01>\nq = b <which> @s\n", defaultProf())
	})

	// T05-07: which citing peer which -> reject F4-PROTOCOL
	registerCase("T05-07", func(t *testing.T, tc CatalogCase) {
		bad := "fari 4\ns = a <say><01>\nq = b <which> @s\nq2 = a <which> @q\n"
		assertRejectSource(t, tc, bad, defaultProf())
		ok := "fari 4\ns = a <say><01>\nq = b <which> @s\nc = a <clarify><02> @q\n"
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-08: finish with unanswered question -> admit (affine right may expire)
	registerCase("T05-08", func(t *testing.T, tc CatalogCase) {
		src := "fari 4\ns = a <say><01>\nq = b <which> @s\n"
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if len(mod.Explain.Ownership) == 0 {
			t.Fatalf("%s expected ownership drop record for expired Answer right", tc.ID)
		}
		c04_assertPlayOK(t, tc, src, "")
	})

	// T05-09: clarify twice through aliases of one question -> reject F4-USE
	registerCase("T05-09", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
s = a <say><01>
q = b <which> @s
q2 = q
c1 = a <clarify><02> @q
c2 = a <clarify><03> @q2
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: refer @q2 remains legal after clarifying @q.
		ok := `fari 4
s = a <say><01>
q = b <which> @s
q2 = q
c1 = a <clarify><02> @q
r1 = a <refer> @q2
`
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-10: clarify after one preceding arm might have clarified -> reject F4-USE
	registerCase("T05-10", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
input flag : Bool = true
s = a <say><01>
q = b <which> @s
if flag
    c1 = a <clarify><02> @q
end
c2 = a <clarify><03> @q
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: clarify in the mutually exclusive else arm.
		ok := `fari 4
input flag : Bool = true
s = a <say><01>
q = b <which> @s
if flag
    c1 = a <clarify><02> @q
else
    c2 = a <clarify><03> @q
end
`
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-11: cite receipt from another circuit with same spelling -> reject F4-SCOPE
	registerCase("T05-11", func(t *testing.T, tc CatalogCase) {
		sp := c04_span(1)
		c1 := spec.ScopeID("circuit-1")
		c2 := spec.ScopeID("circuit-2")
		st := sessions.NewStreamStateV1(c1)
		if _, d := st.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "a", Kind: "say", MinLen: 2, MaxLen: 2, FrameID: "same_id", Span: sp,
		}); d != nil {
			t.Fatalf("%s setup say failed: %v", tc.ID, d)
		}
		_, dCross := st.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "refer", MinLen: 1, MaxLen: 1,
			RefCircuit: c2, RefID: "same_id", FrameID: "f2", Span: sp,
		})
		assertRejectDiag(t, tc, dCross)

		// Nearest-valid companion: citing same_id on its own circuit c1 succeeds.
		if _, dOK := st.Step(spec.FrameStepReq{
			Circuit: c1, Sender: "b", Kind: "refer", MinLen: 1, MaxLen: 1,
			RefCircuit: c1, RefID: "same_id", FrameID: "f2", Span: sp,
		}); dOK != nil {
			t.Fatalf("%s same-circuit companion failed: %v", tc.ID, dOK)
		}
	})

	// T05-12: copy provisional part as payload -> reject F4-PROTOCOL
	registerCase("T05-12", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
p = a <part><01>
b <say> $p
a <end> @p
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: end the part stream first, then copy $whole.
		ok := `fari 4
p = a <part><01>
whole = a <end> @p
b <say> $whole
`
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-13: continue after newer tail using earlier tail -> reject F4-USE
	registerCase("T05-13", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
p1 = a <part><01>
p2 = a <part><02> @p1
p3 = a <part><03> @p1
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: chain p3 from p2 and close p3.
		ok := `fari 4
p1 = a <part><01>
p2 = a <part><02> @p1
p3 = a <part><03> @p2
whole = a <end> @p3
`
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-14: cancel with one glyph -> reject F4-PROTOCOL
	registerCase("T05-14", func(t *testing.T, tc CatalogCase) {
		bad := `fari 4
p1 = a <part><01>
a <cancel><02> @p1
`
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: empty cancel.
		ok := `fari 4
p1 = a <part><01>
a <cancel> @p1
`
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-15: 16 parts of 4096 and empty end -> admit 65536 assembled symbols
	registerCase("T05-15", func(t *testing.T, tc CatalogCase) {
		var b strings.Builder
		b.WriteString("fari 4\n")
		chunk := c04_glyphWord(4096, "<00>")
		for i := 0; i < 16; i++ {
			if i == 0 {
				fmt.Fprintf(&b, "p%d = a <part>%s\n", i, chunk)
			} else {
				fmt.Fprintf(&b, "p%d = a <part>%s @p%d\n", i, chunk, i-1)
			}
		}
		b.WriteString("whole = a <end> @p15\n")
		mod := assertAdmitSource(t, tc, b.String(), defaultProf())
		last := mod.TopLevel[len(mod.TopLevel)-1]
		refTy, ok := last.IRType().(*spec.TRef)
		if !ok {
			t.Fatalf("%s expected TRef on <end>, got %T", tc.ID, last.IRType())
		}
		lo, lok := refTy.Low.IsConst()
		hi, hok := refTy.High.IsConst()
		if !lok || !hok || lo.Uint64() != 65536 || hi.Uint64() != 65536 {
			t.Fatalf("%s expected assembled length [65536, 65536], got [%s, %s]", tc.ID, refTy.Low, refTy.High)
		}
	})

	// T05-16: 16 parts of 4096 and one-symbol end -> reject F4-SIZE (65537 exceeds stream)
	registerCase("T05-16", func(t *testing.T, tc CatalogCase) {
		var b strings.Builder
		b.WriteString("fari 4\n")
		chunk := c04_glyphWord(4096, "<00>")
		for i := 0; i < 16; i++ {
			if i == 0 {
				fmt.Fprintf(&b, "p%d = a <part>%s\n", i, chunk)
			} else {
				fmt.Fprintf(&b, "p%d = a <part>%s @p%d\n", i, chunk, i-1)
			}
		}
		b.WriteString("whole = a <end><01> @p15\n")
		assertRejectSource(t, tc, b.String(), defaultProf())
	})

	// T05-17: copy assembled 4097-symbol value to one frame -> reject F4-SIZE
	registerCase("T05-17", func(t *testing.T, tc CatalogCase) {
		chunk := c04_glyphWord(4096, "<00>")
		bad := fmt.Sprintf("fari 4\np0 = a <part>%s\nbig = a <end><01> @p0\nb <say> $big\n", chunk)
		assertRejectSource(t, tc, bad, defaultProf())

		// Nearest-valid companion: 4096-symbol assembled value copied into a single <say> frame.
		ok := fmt.Sprintf("fari 4\np0 = a <part>%s\nfit = a <end> @p0\nb <say> $fit\n", chunk)
		assertAdmitSource(t, tc, ok, defaultProf())
	})

	// T05-18: complete path with a live tail -> reject F4-USE
	registerCase("T05-18", func(t *testing.T, tc CatalogCase) {
		assertRejectSource(t, tc, "fari 4\np0 = a <part><01>\n", defaultProf())
		assertAdmitSource(t, tc, "fari 4\np0 = a <part><01>\na <end> @p0\n", defaultProf())
	})

	// T05-19: await a settled ticket after timeout -> reject F4-USE
	registerCase("T05-19", func(t *testing.T, tc CatalogCase) {
		// 1) Session TicketState timeout settlement followed by await -> F4-USE.
		sp := c04_span(1)
		tk := sessions.NewTicketState("mesh1", "t1", "caller", "worker")
		if d := tk.Timeout(sp); d != nil {
			t.Fatalf("%s unexpected Timeout diagnostic: %v", tc.ID, d)
		}
		assertRejectDiag(t, tc, tk.Await(sp))

		// 2) Full pipeline: awaiting an already-settled Ticket fails F4-USE.
		badSrc := `fari 4
refrain await_twice(t: Ticket) -> Reply<Unit> ! {await}
    _ = await(t)
    return await(t)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: single await settles fresh Ticket.
		okSrc := `fari 4
refrain await_once(t: Ticket) -> Reply<Unit> ! {await}
    return await(t)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T05-20: read previous through a helper in a threaded role -> reject F4-ROLE
	registerCase("T05-20", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain read_prev() -> Option<Word<64,0,4096>>
    return previous
end

actor worker threaded 2
    when say msg
        _ = read_prev()
    end
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: serial role may read previous through helper.
		okSrc := `fari 4
refrain read_prev() -> Option<Word<64,0,4096>>
    return previous
end

actor worker serial
    when say msg
        _ = read_prev()
    end
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T05-21: send from an actor handler through a callback -> reject F4-ROLE
	registerCase("T05-21", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain send_via(cb: Fn() -> Unit ! {send}) -> Unit ! {send}
    cb()
end

actor worker serial
    when say msg
        send_via(fn() -> Unit ! {send}
            a <say><01>
        end)
    end
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: pure callback inside actor handler.
		okSrc := `fari 4
refrain apply_cb(cb: Fn() -> Bool ! {}) -> Bool ! {}
    return cb()
end

actor worker serial
    when say msg
        _ = apply_cb(fn() -> true)
    end
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T05-22: 8 serial recipients in one 2-worker pool plus a single unpooled caller -> admit (9 actors, 3 workers, 8 tickets)
	registerCase("T05-22", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
pool workers threads 2

actor recv serial pool workers count 8
    when say msg
        _ = msg
    end
end

actor caller serial count 1 threads 1
    when say msg
        _ = msg
    end
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if mod.Explain.CostContributors["mesh_actors"] != "9" || mod.Explain.CostContributors["mesh_workers"] != "3" {
			t.Fatalf("%s expected 9 actors and 3 workers in module explain, got %+v", tc.ID, mod.Explain.CostContributors)
		}

		// Verify full round admission totals via sessions.Checker.CheckActorMesh.
		chk := sessions.NewChecker()
		req := spec.ActorMeshReq{
			Pools: map[string]uint64{"workers": 2},
			Deployments: []spec.ActorDeploySpec{
				{Name: "recv", Count: 8, Pool: "workers", Threads: 1, Serial: true},
				{Name: "caller", Count: 1, Pool: "", Threads: 1, Serial: true},
			},
			Sends: []spec.ActorSendSpec{
				{Recipients: []string{"w1", "w2", "w3", "w4", "w5", "w6", "w7", "w8"}},
			},
			Span: c04_span(1),
		}
		adm, d := chk.CheckActorMesh(req, defaultProf())
		if d != nil {
			t.Fatalf("%s CheckActorMesh failed: %v", tc.ID, d)
		}
		if adm.Actors != 9 || adm.Workers != 3 || adm.NewTickets != 8 || adm.TotalTickets != 8 {
			t.Fatalf("%s expected Actors=9 Workers=3 Tickets=8, got %+v", tc.ID, adm)
		}
	})

	// T05-23: one recipient with 512 outstanding then a group send including it -> reject F4-BUDGET
	registerCase("T05-23", func(t *testing.T, tc CatalogCase) {
		chk := sessions.NewChecker()
		req := spec.ActorMeshReq{
			Pools: map[string]uint64{"workers": 2},
			Deployments: []spec.ActorDeploySpec{
				{Name: "recv", Count: 8, Pool: "workers", Threads: 1, Serial: true},
			},
			PendingPerRecv: map[string]uint64{"w3": 512},
			Sends: []spec.ActorSendSpec{
				{Recipients: []string{"w1", "w2", "w3", "w4"}},
			},
			Span: c04_span(1),
		}
		_, d := chk.CheckActorMesh(req, defaultProf())
		assertRejectDiag(t, tc, d)

		// Nearest-valid companion: 511 outstanding + 1 group send = 512 (at exact cap).
		reqOK := req
		reqOK.PendingPerRecv = map[string]uint64{"w3": 511}
		adm, dOK := chk.CheckActorMesh(reqOK, defaultProf())
		if dOK != nil || adm.MaxOutstanding != 512 {
			t.Fatalf("%s expected 511+1=512 to succeed, got adm=%+v diag=%v", tc.ID, adm, dOK)
		}
	})

	// T05-24: any returns a verified empty refer -> observe Some(empty)
	registerCase("T05-24", func(t *testing.T, tc CatalogCase) {
		res := sessions.Any([]sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: ""},
		}, nil)
		if !res.Present || res.Winner == nil || res.Winner.Payload != "" || res.Fault != nil {
			t.Fatalf("%s sessions.Any expected Some(empty), got %+v", tc.ID, res)
		}

		// Static admission of `any` over a live Round whose Reply carries empty/non-empty Text.
		src := `fari 4
refrain race_empty(r: Round<1, Text<16>>) -> Result<Option<Reply<Text<16>>>, Refusal> ! {await}
    return any(r)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
	})

	// T05-25: any deadline with no winner and no terminal fault -> observe None
	registerCase("T05-25", func(t *testing.T, tc CatalogCase) {
		res := sessions.Any(nil, nil)
		if res.Present || res.Winner != nil || res.Fault != nil {
			t.Fatalf("%s sessions.Any expected None, got %+v", tc.ID, res)
		}

		// Static admission of `any` over a 2-member Round returning Option<Reply<...>>.
		src := `fari 4
refrain race_none(r: Round<2, Text<16>>) -> Result<Option<Reply<Text<16>>>, Refusal> ! {await}
    return any(r)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
	})

	// T05-26: 5 members, two yes, one no, one empty which, one missing -> observe R=4 V=3 majority(yes,3)=true
	registerCase("T05-26", func(t *testing.T, tc CatalogCase) {
		sp := c04_span(1)
		replies := []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w2", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w3", Act: "refer", Payload: "no"},
			{RoundID: "r1", Sender: "w4", Act: "which", Payload: ""},
		}
		tl, d := sessions.NewTally("r1", 5, replies, sp)
		if d != nil {
			t.Fatalf("%s NewTally failed: %v", tc.ID, d)
		}
		if tl.Responses != 4 || tl.Substantive != 3 || tl.Abstentions != 1 {
			t.Fatalf("%s expected R=4 V=3 Abstentions=1, got %+v", tc.ID, tl)
		}
		ok3, d := tl.Majority("yes", 3, sp)
		if d != nil || !ok3 {
			t.Fatalf("%s expected majority(yes,3)=true, got %v (%v)", tc.ID, ok3, d)
		}

		// End-to-end interpreter observation via fari4.Play.
		src := `fari 4
refrain check_maj() -> Bool
    tl = tally([Some("yes"), Some("yes"), Some("no"), Some(""), None])
    return majority(tl, "yes", 3)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		playRes := c04_assertPlayOK(t, tc, src, "check_maj")
		if playRes.Value.Kind != interp.ValBool || !playRes.Value.Bool {
			t.Fatalf("%s Play expected true, got %s", tc.ID, playRes.Value)
		}
	})

	// T05-27: same tally majority(yes,4) -> observe false
	registerCase("T05-27", func(t *testing.T, tc CatalogCase) {
		sp := c04_span(1)
		replies := []sessions.VerifiedReply{
			{RoundID: "r1", Sender: "w1", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w2", Act: "refer", Payload: "yes"},
			{RoundID: "r1", Sender: "w3", Act: "refer", Payload: "no"},
			{RoundID: "r1", Sender: "w4", Act: "which", Payload: ""},
		}
		tl, d := sessions.NewTally("r1", 5, replies, sp)
		if d != nil {
			t.Fatalf("%s NewTally failed: %v", tc.ID, d)
		}
		ok4, d := tl.Majority("yes", 4, sp)
		if d != nil || ok4 {
			t.Fatalf("%s expected majority(yes,4)=false, got %v (%v)", tc.ID, ok4, d)
		}

		src := `fari 4
refrain check_maj4() -> Bool
    tl = tally([Some("yes"), Some("yes"), Some("no"), Some(""), None])
    return majority(tl, "yes", 4)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		playRes := c04_assertPlayOK(t, tc, src, "check_maj4")
		if playRes.Value.Kind != interp.ValBool || playRes.Value.Bool {
			t.Fatalf("%s Play expected false, got %s", tc.ID, playRes.Value)
		}
	})

	// T05-28: majority with literal quorum zero -> reject F4-BOUND
	registerCase("T05-28", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain bad_quorum(tl: Tally<R1,5>) -> Bool
    return majority(tl, "yes", 0)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Nearest-valid companion: quorum 1.
		okSrc := `fari 4
refrain ok_quorum(tl: Tally<R1,5>) -> Bool
    return majority(tl, "yes", 1)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
	})

	// T05-29: divide tally count by cast from different round -> reject F4-SCOPE
	registerCase("T05-29", func(t *testing.T, tc CatalogCase) {
		badSrc := `fari 4
refrain bad_rounds(t1: Tally<R1,5>, t2: Tally<R2,5>) -> UInt
    return count(t1, t2)
end
`
		assertRejectSource(t, tc, badSrc, defaultProf())

		// Also verify sessions.Tally.Ratio rejects cross-round division with F4-SCOPE.
		sp := c04_span(1)
		t1, _ := sessions.NewTally("r1", 2, nil, sp)
		t2, _ := sessions.NewTally("r2", 2, nil, sp)
		_, _, dRatio := t1.Ratio("yes", t2, sp)
		assertRejectDiag(t, tc, dRatio)

		// Nearest-valid companion: combine same-round tallies (both R1).
		okSrc := `fari 4
refrain same_round(t1: Tally<R1,5>, t2: Tally<R1,5>) -> UInt
    return count(t1, t2)
end
`
		assertAdmitSource(t, tc, okSrc, defaultProf())
		if _, _, dOK := t1.Ratio("yes", t1, sp); dOK != nil {
			t.Fatalf("%s same-round Ratio failed: %v", tc.ID, dOK)
		}
	})
}
