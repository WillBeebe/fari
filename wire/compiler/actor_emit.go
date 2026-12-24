package compiler

import (
	"bytes"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
)

//go:embed actors.rs
var actorsRust string

type actorHoist struct {
	name   string
	nums   string
	tokens []uint16
}

type actorV1Emitter struct {
	hoistMap map[string]actorHoist
	hoisted  []actorHoist
}

func (e *actorV1Emitter) lit(tokens []uint16, wantRust bool) (goExpr, rustNums string) {
	if len(tokens) == 0 {
		return "[]uint16{}", ""
	}
	var keyBuf [128]byte
	key := string(appendNumbers(keyBuf[:0], tokens))
	if h, ok := e.hoistMap[key]; ok {
		return h.name, h.nums
	}
	if e.hoistMap == nil {
		e.hoistMap = make(map[string]actorHoist)
	}
	nums := ""
	if wantRust {
		nums = key
	}
	name := "fari_lit" + strconv.Itoa(len(e.hoisted))
	h := actorHoist{name: name, nums: nums, tokens: tokens}
	e.hoistMap[key] = h
	e.hoisted = append(e.hoisted, h)
	return name, nums
}

func (e *actorV1Emitter) packReaction(reactions *[]actorpolicy.ActReaction, r *reaction) int32 {
	if r == nil {
		return -1
	}
	var litName string
	if r.kind != "" && r.value.ref == "" && len(r.value.tokens) > 0 {
		litName, _ = e.lit(r.value.tokens, false)
	}
	yesIdx := e.packReaction(reactions, r.yes)
	noIdx := e.packReaction(reactions, r.no)
	idx := int32(len(*reactions))
	*reactions = append(*reactions, actorpolicy.ActReaction{
		Line: int64(r.num), Kind: r.kind, ValRef: r.value.ref, LitName: litName,
		Tokens: r.value.tokens, Threshold: r.threshold, Left: r.left, Right: r.right,
		Op: r.op, Yes: yesIdx, No: noIdx,
	})
	return idx
}

func writeActPartsArgs(out *bytes.Buffer, indent int, parts []actorpolicy.ActPart, literal string, markers map[uint64]string, args ...string) {
	for _, p := range parts {
		switch p.Kind {
		case actorpolicy.ActPartKind_ActText():
			out.WriteString(p.Text)
		case actorpolicy.ActPartKind_ActQuote():
			out.WriteString(strconv.Quote(p.Text))
		case actorpolicy.ActPartKind_ActUint():
			out.WriteString(strconv.FormatUint(p.Num, 10))
		case actorpolicy.ActPartKind_ActInt64():
			out.WriteString(strconv.FormatInt(p.Snum, 10))
		case actorpolicy.ActPartKind_ActNums():
			writeNumbers(out, p.Tokens)
		case actorpolicy.ActPartKind_ActSourceLiteral():
			out.WriteString(literal)
		case actorpolicy.ActPartKind_ActBodyMarker():
			if markers != nil {
				out.WriteString(markers[p.Num])
			}
		case actorpolicy.ActPartKind_ActArg():
			out.WriteString(args[p.Num])
		case actorpolicy.ActPartKind_ActQuoteArg():
			out.WriteString(strconv.Quote(args[p.Num]))
		case actorpolicy.ActPartKind_ActIndent():
			writeGoIndent(out, indent+int(p.Num))
		case actorpolicy.ActPartKind_ActFieldUc():
			out.WriteString("m.")
			if len(p.Text) > 0 {
				b := p.Text[0]
				if b >= 'a' && b <= 'z' {
					b -= 'a' - 'A'
				}
				out.WriteByte(b)
				out.WriteString(p.Text[1:])
			}
		}
	}
}

func writeActParts(out *bytes.Buffer, parts []actorpolicy.ActPart, literal string, markers map[uint64]string) {
	writeActPartsArgs(out, 0, parts, literal, markers)
}

// Both targets compile the orchestration and every handler branch. Only the
// mailboxes, wire protocol and indexed reads are shared runtime operations.
func emitActors(digest, source string, p actorProgram) (*Sources, error) {
	return emitActorsWithOptions(digest, source, p, EmitOptions{Go: true, Rust: true, Format: true, Trace: p.trace})
}

func emitActorsWithOptions(digest, source string, p actorProgram, opt EmitOptions) (*Sources, error) {
	if p.version >= 2 {
		return emitActorsV2WithOptions(digest, source, p, opt)
	}
	if !opt.Go && !opt.Rust {
		return &Sources{Actors: true, SourceVersion: p.version}, nil
	}
	trace := p.trace || opt.Trace
	literal := sourceLiteral(source)
	var emitter actorV1Emitter

	pools := make([]actorpolicy.ActThreadPool, len(p.threadPools))
	for i, tp := range p.threadPools {
		pools[i] = actorpolicy.ActThreadPool{Line: int64(tp.line), Name: tp.name, Threads: int64(tp.threads)}
	}
	sups := make([]actorpolicy.ActControl, len(p.supervisors))
	for i, c := range p.supervisors {
		sups[i] = actorpolicy.ActControl{Line: int64(c.line), Op: c.op, Name: c.name, Arg: c.arg, Limit: int64(c.limit)}
	}
	spawns := make([]actorpolicy.ActSpawn, len(p.spawns))
	for i, a := range p.spawns {
		spawns[i] = actorpolicy.ActSpawn{Line: int64(a.line), Name: a.name, Role: a.role, ThreadPool: a.threadPool, Supervisor: a.supervisor, Threads: int64(a.threads)}
	}
	ops := make([]actorpolicy.ActOp, len(p.ops))
	for i, op := range p.ops {
		ao := actorpolicy.ActOp{
			Line: int64(op.num), Ticket: op.ticket, From: op.from, To: op.to, MsgKind: op.kind, Bind: op.bind,
			Control: actorpolicy.ActControl{Line: int64(op.control.line), Op: op.control.op, Name: op.control.name, Arg: op.control.arg, Limit: int64(op.control.limit)},
		}
		switch {
		case op.control.op != "":
			ao.OpKind = 0
		case op.from != "":
			ao.OpKind = 1
			switch {
			case localWord(op.payload.ref):
				ao.PayloadKind, ao.PayloadRef = 0, op.payload.ref
			case op.payload.ref != "":
				ao.PayloadKind, ao.PayloadRef = 1, op.payload.ref
			default:
				ao.PayloadKind, ao.Tokens = 2, op.payload.tokens
				if opt.Go && len(op.payload.tokens) > 0 {
					ao.LitName, _ = emitter.lit(op.payload.tokens, false)
				}
			}
		case op.bind != "":
			ao.OpKind = 2
		default:
			ao.OpKind = 3
		}
		ops[i] = ao
	}
	var reactions []actorpolicy.ActReaction
	handlers := make([]actorpolicy.ActHandler, len(p.handlers))
	for i, h := range p.handlers {
		handlers[i] = actorpolicy.ActHandler{Line: int64(h.line), Role: h.role, Kind: h.kind, Param: h.param, Root: emitter.packReaction(&reactions, h.body)}
	}
	hoisted := make([]actorpolicy.ActHoist, len(emitter.hoisted))
	for i, h := range emitter.hoisted {
		hoisted[i] = actorpolicy.ActHoist{Name: h.name, Tokens: h.tokens}
	}

	res, err := actorpolicy.TryEmitActorV1(actorpolicy.ActV1Req{
		WantGo: opt.Go, WantRust: opt.Rust, Trace: trace, Digest: digest, Memory: p.memory, Retain: int64(p.retain),
		Pools: pools, Supervisors: sups, Spawns: spawns, Ops: ops, Handlers: handlers, Reactions: reactions, Hoisted: hoisted,
	})
	if err != nil {
		return nil, fmt.Errorf("emit v1 actors: %w", err)
	}
	if res.Truncated {
		return nil, fmt.Errorf("emit v1 actors: generated output exceeded policy buffer")
	}

	var goOut, rustOut []byte
	if opt.Go {
		var out bytes.Buffer
		out.Grow(len(literal) + len(res.GoParts)*24)
		writeActParts(&out, res.GoParts, literal, nil)
		goOut = out.Bytes()
	}
	if opt.Rust {
		var r bytes.Buffer
		r.Grow(len(actorsRust) + len(literal) + len(res.RustParts)*24)
		r.WriteString(actorsRust)
		writeActParts(&r, res.RustParts, literal, nil)
		rustOut = r.Bytes()
	}
	return &Sources{Go: goOut, Rust: rustOut, Actors: true, SourceVersion: p.version}, nil
}

var (
	fari2ActorsRustStub = []byte("compile_error!(\"Fari 2 actor programs are not yet supported on the Rust target; use -target go\");\n")
	fari3ActorsRustStub = []byte("compile_error!(\"Fari 3 actor programs are not yet supported on the Rust target; use -target go\");\n")
)

func fariActorsRustStub(version int, unsupported string) []byte {
	if version == 2 {
		return fari2ActorsRustStub
	}
	if version == 3 {
		return fari3ActorsRustStub
	}
	return []byte("compile_error!(\"" + unsupported + " are not yet supported on the Rust target; use -target go\");\n")
}

// emitActorsV2 lowers Fari 2 and 3 actor programs to the corresponding Go
// runtime. Only Fari 1 actors currently have a Rust backend.
func emitActorsV2(digest, source string, p actorProgram) (*Sources, error) {
	return emitActorsV2WithOptions(digest, source, p, EmitOptions{Go: true, Rust: true, Format: true, Trace: p.trace})
}

func emitActorsV2WithOptions(digest, source string, p actorProgram, opt EmitOptions) (*Sources, error) {
	unsupported := fmt.Sprintf("Fari %d actor programs", p.version)
	if !opt.Go && !opt.Rust {
		return &Sources{Actors: true, SourceVersion: p.version, RustUnsupported: unsupported}, nil
	}
	if !opt.Go {
		return &Sources{Rust: fariActorsRustStub(p.version, unsupported), Actors: true, SourceVersion: p.version, RustUnsupported: unsupported}, nil
	}

	g := newTier1Go("fari_", "", nil, nil)
	g.version = p.version
	if p.trace || opt.Trace {
		g.tracePkg = "actor"
	}
	g.needFmt = true
	g.needOS = true
	g.indent = 1
	needTime := false

	var emitErr error
	emitV2 := func(kind uint8, num int64, f0, f1 bool, args ...string) {
		if emitErr != nil {
			return
		}
		parts, err := actorpolicy.TryEmitActorV2Stmt(kind, num, f0, f1)
		if err != nil {
			emitErr = err
			return
		}
		writeActPartsArgs(&g.Buffer, g.indent, parts, "", nil, args...)
	}

	prepareStats := func(refs []string) map[string]string {
		if len(refs) == 0 {
			return nil
		}
		slices.Sort(refs)
		refs = slices.Compact(refs)
		var out map[string]string
		for _, ref := range refs {
			var method, ticket string
			if t, ok := strings.CutPrefix(ref, "@replied:"); ok {
				method, ticket = "Replied", t
			} else if t, ok := strings.CutPrefix(ref, "@members:"); ok {
				method, ticket = "Members", t
			} else {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			nv, wv := g.fresh("st"), g.fresh("stw")
			g.needEncUint = true
			emitV2(8, 0, false, false, nv, method, ticket, wv, g.h("encodeUint64"))
			out[ref] = wv
		}
		return out
	}
	lookupWith := func(stats map[string]string) func(string) string {
		return func(name string) string {
			if v, ok := stats[name]; ok {
				return v
			}
			if tn, ok := strings.CutPrefix(name, "@tally:"); ok {
				return "t_" + tn
			}
			return "v_" + name
		}
	}

	g.traceStep(p.memoryLine)
	for _, tp := range p.threadPools {
		g.traceStep(tp.line)
		emitV2(0, int64(tp.threads), false, false, "pool", tp.name, "")
	}
	for _, c := range p.supervisors {
		g.traceStep(c.line)
		emitV2(0, int64(c.limit), false, false, c.op, c.name, c.arg)
	}
	for _, h := range p.hostHandlers {
		g.traceStep(h.line)
		emitV2(0, 0, false, false, "host", h.role, h.kind)
	}
	for _, a := range p.spawns {
		g.traceStep(a.line)
		if a.threadPool != "" {
			emitV2(0, 0, false, false, "assign", a.name, a.threadPool)
		}
		if a.threads > 1 {
			emitV2(0, int64(a.threads), false, false, "threads", a.name, "")
		}
		if a.poolSize > 0 {
			if a.supervisor != "" {
				g.needStrconv = true
				emitV2(1, int64(a.poolSize), false, false, g.fresh("i"), a.name+"[", a.supervisor)
			}
			emitV2(2, int64(a.poolSize), false, false, a.name, a.role)
			continue
		}
		if a.supervisor != "" {
			emitV2(0, 0, false, false, "watch", a.name, a.supervisor)
		}
		emitV2(3, 0, false, false, a.name, a.role)
	}

	emitPayload := func(v actorValue) (source, gv string) {
		switch {
		case localWord(v.ref):
			return v.ref, "nil"
		case v.ref != "":
			return "", "v_" + v.ref
		case len(v.tokens) == 0:
			return "", "[]uint16{}"
		default:
			return "", g.hoistDefaultSlice(v.tokens)
		}
	}
	durExpr := func(op actorOp) string {
		if op.within > 0 {
			needTime = true
			return fmt.Sprintf("time.Duration(%d)", int64(op.within))
		}
		return "0"
	}

	if p.hasActorRuling {
		g.needErrors = true
		emitV2(10, 0, false, false)
	}
	for _, op := range p.ops {
		switch op.opKind {
		case actorOpElse, actorOpEnd, actorOpIf, actorOpExpect:
		default:
			g.traceStep(op.num)
		}
		switch op.opKind {
		case actorOpLegacy:
			switch {
			case op.control.op != "":
				emitV2(0, int64(op.control.limit), false, false, op.control.op, op.control.name, op.control.arg)
			case op.from != "":
				source, gv := emitPayload(op.payload)
				emitV2(4, 0, false, false, op.from, op.to, op.ticket, op.kind, source, gv)
			default:
				emitV2(5, 0, op.bind != "", false, op.bind, op.ticket, "")
			}
		case actorOpGroupSend:
			source, gv := emitPayload(op.payload)
			emitV2(4, 0, true, false, op.from, op.to, op.ticket, op.kind, source, gv)
		case actorOpGroupAwait:
			dur := durExpr(op)
			switch op.awaitMode {
			case "all", "any":
				m := int64(1)
				if op.awaitMode == "any" {
					m = 2
				}
				emitV2(5, m, op.bind != "", true, op.bind, op.ticket, dur)
			case "count":
				var refs []string
				collectExprRefs(op.countExpr, &refs)
				target := g.emitExpr(op.countExpr, lookupWith(prepareStats(refs)))
				cv := ""
				if op.bind != "" {
					cv = g.fresh("cnt")
					g.needEncUint = true
				}
				emitV2(6, 0, op.bind != "", false, op.bind, cv, op.ticket, target, dur, g.h("encodeUint64"))
			}
		case actorOpGroupTally:
			emitV2(7, 0, false, false, op.bind, op.ticket, durExpr(op))
		case actorOpBind:
			var refs []string
			collectExprRefs(op.bindExpr, &refs)
			g.linef("v_%s := %s", op.bind, g.emitExpr(op.bindExpr, lookupWith(prepareStats(refs))))
			g.linef("_ = v_%s", op.bind)
		case actorOpExpect:
			var refs []string
			collectCondRefs(op.cond, &refs)
			if op.reason != nil {
				collectExprRefs(op.reason, &refs)
			}
			g.emitExpect(op.line, op.cond, "", "", "", op.reason, op.expectText, lookupWith(prepareStats(refs)))
		case actorOpFail:
			var refs []string
			collectExprRefs(op.reason, &refs)
			g.emitFail(op.reason, lookupWith(prepareStats(refs)))
		case actorOpRest:
		case actorOpIf:
			var refs []string
			collectCondRefs(op.cond, &refs)
			g.openIf(g.traceTest(op.num, g.emitCond(op.cond, lookupWith(prepareStats(refs)))))
		case actorOpElse:
			g.elseOpen()
		case actorOpEnd:
			g.close()
		case actorOpHedgeCall:
			hc := op.hedgeCall
			var refs []string
			collectExprRefs(hc.arg, &refs)
			argCode := g.emitExpr(hc.arg, lookupWith(prepareStats(refs)))
			emitV2(9, int64(hc.baseRound), op.bind != "", hc.hedge.usesRuling, op.bind, hc.hedge.name, argCode)
		case actorOpRuling:
			var refs []string
			if op.ruling.val != nil {
				collectExprRefs(op.ruling.val, &refs)
			}
			if op.ruling.reason != nil {
				collectExprRefs(op.ruling.reason, &refs)
			}
			if op.ruling.unless != nil {
				collectCondRefs(op.ruling.unless, &refs)
			}
			emitActorRuling(g, op.num, op.ruling, "fariRuling", "fariRulingErr", false, lookupWith(prepareStats(refs)))
		}
	}
	if p.hasActorRuling {
		emitV2(10, 0, true, false)
	}
	progBody := g.String()
	g.Reset()
	g.zero = "actor.Reply{}"
	g.indent = 1

	for _, h := range p.handlers {
		emitV2(12, 0, false, false, h.role, h.kind)
		g.indent++
		g.traceStep(h.line)
		emitReactionV2(g, h.param, h.body, emitV2)
		g.close()
	}
	if emitErr != nil {
		return nil, fmt.Errorf("emit v2 actors: %w", emitErr)
	}
	recvBody := g.String()

	g.Reset()
	if err := emitHedgeFunctions(g, p.hedges, &needTime); err != nil {
		return nil, err
	}
	hedgeBody := g.String()

	var helpers bytes.Buffer
	if err := g.writeHelpers(&helpers); err != nil {
		return nil, err
	}

	extra := []string{"github.com/WillBeebe/fari/wire/actor"}
	if needTime {
		extra = append(extra, "time")
	}
	imps := slices.Compact(g.imports(extra...))

	literal := sourceLiteral(source)
	parts, err := actorpolicy.TryEmitActorV2Shell(actorpolicy.ActV2ShellReq{
		Version:         int64(p.version),
		Digest:          digest,
		Memory:          p.memory,
		Retain:          int64(p.retain),
		HasHostHandlers: len(p.hostHandlers) > 0,
		Imports:         imps,
	})
	if err != nil {
		return nil, fmt.Errorf("emit v2 actors shell: %w", err)
	}
	var out bytes.Buffer
	out.Grow(len(progBody) + len(recvBody) + len(hedgeBody) + helpers.Len() + len(literal) + 512)
	writeActParts(&out, parts, literal, map[uint64]string{
		1: progBody,
		2: recvBody,
		3: hedgeBody,
		4: helpers.String(),
	})

	goOut := out.Bytes()
	var rustOut []byte
	if opt.Rust {
		rustOut = fariActorsRustStub(p.version, unsupported)
	}
	return &Sources{Go: goOut, Rust: rustOut, Actors: true, SourceVersion: p.version, RustUnsupported: unsupported}, nil
}

func emitReactionV2(g *tier1Go, param string, b *reaction, emitV2 func(uint8, int64, bool, bool, ...string)) {
	lookup := func(ref string) string {
		if ref == "index" {
			g.needEncUint = true
			return fmt.Sprintf("%s(uint64(m.Index))", g.h("encodeUint64"))
		}
		if ref == param {
			return "m.Tokens"
		}
		return "m." + strings.ToUpper(ref[:1]) + ref[1:]
	}
	if b.kind != "" {
		g.traceStep(b.num)
	}
	var test string
	switch {
	case b.abstain:
		emitV2(11, int64(b.num), true, false)
		return
	case b.kind != "":
		gv := "[]uint16{}"
		if b.value.ref != "" {
			gv = lookup(b.value.ref)
		} else if len(b.value.tokens) > 0 {
			gv = g.hoistDefaultSlice(b.value.tokens)
		}
		emitV2(11, int64(b.num), false, false, b.kind, gv)
		return
	case b.threshold != "":
		test = "m.Confidence >= " + b.threshold
	case b.cond != nil:
		test = g.emitCond(b.cond, lookup)
	default:
		g.needSlices = true
		neg := ""
		if b.op == "!=" {
			neg = "!"
		}
		test = neg + "slices.Equal(" + lookup(b.left) + ", " + lookup(b.right) + ")"
	}
	g.openIf(g.traceTest(b.num, test))
	emitReactionV2(g, param, b.yes, emitV2)
	g.elseOpen()
	emitReactionV2(g, param, b.no, emitV2)
	g.close()
}
