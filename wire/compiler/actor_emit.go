package compiler

import (
	"bytes"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"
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
	var (
		body, r    bytes.Buffer
		emitter    actorV1Emitter
		needSlices bool
	)
	if opt.Go {
		body.Grow(512 + len(literal) + len(p.ops)*96 + len(p.handlers)*128)
		fmt.Fprintf(&body, "func main() {\n\tif err := actor.Execute(os.Args[1:], os.Stdout, os.Stderr, %q, %q, %d, program, receive); err != nil {\n\t\tfmt.Fprintln(os.Stderr, \"fari:\", err)\n\t\tos.Exit(1)\n\t}\n}\n\nfunc program(s *actor.Script) error {\n\tif err := s.SetSource(%s); err != nil {\n\t\treturn err\n\t}\n", digest, p.memory, p.retain, literal)
	}
	if opt.Rust {
		r.Grow(len(actorsRust) + len(literal) + 512 + len(p.ops)*96 + len(p.handlers)*128)
		r.WriteString(actorsRust)
		fmt.Fprintf(&r, "\nfn main(){run(%q,%q,%d);}\n#[allow(unused_variables)]\nfn program(s:&Script)->Result<(),()>{\ns.set_source(b%s)?;\n", digest, p.memory, p.retain, literal)
	}
	traceStep := func(depth, line int) {
		if opt.Go && trace && line > 0 {
			writeGoIndent(&body, depth)
			fmt.Fprintf(&body, "actor.TraceStep(%d)\n", line)
		}
	}
	writeIfErr := func(stmt string) {
		body.WriteString("\tif err := ")
		body.WriteString(stmt)
		body.WriteString("; err != nil {\n\t\treturn err\n\t}\n")
	}
	control := func(c actorControl) {
		if opt.Go {
			writeIfErr(fmt.Sprintf("s.Control(%q, %q, %q, %d)", c.op, c.name, c.arg, c.limit))
		}
		if opt.Rust {
			fmt.Fprintf(&r, "s.control(%q,%q,%q,%d)?;\n", c.op, c.name, c.arg, c.limit)
		}
	}
	traceStep(1, p.memoryLine)
	for _, tp := range p.threadPools {
		traceStep(1, tp.line)
		control(actorControl{op: "pool", name: tp.name, limit: tp.threads})
	}
	for _, c := range p.supervisors {
		traceStep(1, c.line)
		control(c)
	}
	for _, a := range p.spawns {
		traceStep(1, a.line)
		if a.threadPool != "" {
			control(actorControl{op: "assign", name: a.name, arg: a.threadPool})
		}
		if a.threads > 1 {
			control(actorControl{op: "threads", name: a.name, limit: a.threads})
		}
		if a.supervisor != "" {
			control(actorControl{op: "watch", name: a.name, arg: a.supervisor})
		}
		if opt.Go {
			writeIfErr(fmt.Sprintf("s.Spawn(%q, %q)", a.name, a.role))
		}
		if opt.Rust {
			fmt.Fprintf(&r, "s.spawn(%q,%q)?;\n", a.name, a.role)
		}
	}
	for _, op := range p.ops {
		traceStep(1, op.num)
		switch {
		case op.control.op != "":
			control(op.control)
		case op.from != "":
			source, gv, rv := "", "nil", "&[]"
			switch v := op.payload; {
			case localWord(v.ref):
				source = v.ref
			case v.ref != "":
				gv, rv = "v_"+v.ref, "&v_"+v.ref
			default:
				if opt.Go {
					goExpr, numStr := emitter.lit(v.tokens, opt.Rust)
					gv = goExpr
					if opt.Rust {
						rv = "&[" + numStr + "]"
					}
				} else if opt.Rust {
					rv = "&[" + formatNumbers(v.tokens) + "]"
				}
			}
			if opt.Go {
				writeIfErr(fmt.Sprintf("s.Send(%q, %q, %q, %q, %q, %s)", op.from, op.to, op.ticket, op.kind, source, gv))
			}
			if opt.Rust {
				fmt.Fprintf(&r, "s.send(%q,%q,%q,%q,%q,%s)?;\n", op.from, op.to, op.ticket, op.kind, source, rv)
			}
		case op.bind != "":
			if opt.Go {
				fmt.Fprintf(&body, "\tv_%s, err := s.Await(%q)\n\tif err != nil {\n\t\treturn err\n\t}\n\t_ = v_%s\n", op.bind, op.ticket, op.bind)
			}
			if opt.Rust {
				fmt.Fprintf(&r, "let v_%s=s.wait(%q)?;\n", op.bind, op.ticket)
			}
		default:
			if opt.Go {
				fmt.Fprintf(&body, "\tif _, err := s.Await(%q); err != nil {\n\t\treturn err\n\t}\n", op.ticket)
			}
			if opt.Rust {
				fmt.Fprintf(&r, "s.wait(%q)?;\n", op.ticket)
			}
		}
	}
	if opt.Go {
		body.WriteString("\treturn nil\n}\n\nfunc receive(m actor.Incoming) (actor.Reply, error) {\n")
	}
	if opt.Rust {
		r.WriteString("Ok(())\n}\nfn receive(m:Incoming)->Result<Reply,()>{\n")
	}
	for _, h := range p.handlers {
		if opt.Go {
			fmt.Fprintf(&body, "\tif m.Role == %q && m.Kind == %q {\n", h.role, h.kind)
			traceStep(2, h.line)
		}
		if opt.Rust {
			fmt.Fprintf(&r, "if m.role==%q && m.kind==%q {\n", h.role, h.kind)
		}
		if emitReaction(&body, &r, &emitter, h.param, h.body, 2, trace, opt) {
			needSlices = true
		}
		if opt.Go {
			body.WriteString("\t}\n")
		}
		if opt.Rust {
			r.WriteString("}\n")
		}
	}
	if opt.Go {
		body.WriteString("\treturn actor.Reply{}, fmt.Errorf(\"unhandled %s for %s\", m.Kind, m.Role)\n}\n")
		for _, h := range emitter.hoisted {
			body.WriteString("\nvar ")
			body.WriteString(h.name)
			body.WriteString(" = []uint16{")
			writeNumbers(&body, h.tokens)
			body.WriteString("}\n")
		}
	}
	if opt.Rust {
		r.WriteString("Err(())\n}\n")
	}

	var goOut, rustOut []byte
	if opt.Go {
		var out bytes.Buffer
		out.Grow(body.Len() + 192)
		out.WriteString("// Code generated by faric. DO NOT EDIT.\npackage main\n\nimport (\n\t\"fmt\"\n\t\"github.com/WillBeebe/fari/wire/actor\"\n\t\"os\"\n")
		if needSlices {
			out.WriteString("\t\"slices\"\n")
		}
		out.WriteString(")\n\n")
		out.Write(body.Bytes())
		goOut = out.Bytes()
	}
	if opt.Rust {
		rustOut = r.Bytes()
	}
	return &Sources{Go: goOut, Rust: rustOut, Actors: true, SourceVersion: p.version}, nil
}

func emitReaction(g, r *bytes.Buffer, emitter *actorV1Emitter, param string, b *reaction, depth int, trace bool, opt EmitOptions) (usedSlices bool) {
	field := func(ref string) (string, string) {
		if ref == param {
			ref = "tokens"
		}
		return "m." + strings.ToUpper(ref[:1]) + ref[1:], "m." + ref
	}
	var test string
	switch {
	case b.kind != "":
		if opt.Go && trace && b.num > 0 {
			writeGoIndent(g, depth)
			fmt.Fprintf(g, "actor.TraceStep(%d)\n", b.num)
		}
		gv, rv := "[]uint16{}", "vec![]"
		if b.value.ref != "" {
			gv, rv = field(b.value.ref)
		} else if len(b.value.tokens) > 0 {
			if opt.Go {
				goExpr, numStr := emitter.lit(b.value.tokens, opt.Rust)
				gv = goExpr
				if opt.Rust {
					rv = "vec![" + numStr + "]"
				}
			} else if opt.Rust {
				rv = "vec![" + formatNumbers(b.value.tokens) + "]"
			}
		}
		if opt.Go {
			writeGoIndent(g, depth)
			fmt.Fprintf(g, "return actor.Reply{Kind: %q, Tokens: %s, Line: %d}, nil\n", b.kind, gv, b.num)
		}
		if opt.Rust {
			fmt.Fprintf(r, "return Ok(Reply{kind:%q.to_owned(),tokens:%s,line:%d});\n", b.kind, rv, b.num)
		}
		return false
	case b.threshold != "":
		if opt.Go {
			test = "m.Confidence >= " + b.threshold
		}
		if opt.Rust {
			fmt.Fprintf(r, "if m.confidence >= %sf64 {\n", b.threshold)
		}
	default:
		gl, rl := field(b.left)
		gr, rr := field(b.right)
		if opt.Go {
			usedSlices = true
			neg := ""
			if b.op == "!=" {
				neg = "!"
			}
			test = fmt.Sprintf("%sslices.Equal(%s, %s)", neg, gl, gr)
		}
		if opt.Rust {
			fmt.Fprintf(r, "if %s %s %s {\n", rl, b.op, rr)
		}
	}
	if opt.Go {
		writeGoIndent(g, depth)
		if trace {
			fmt.Fprintf(g, "if actor.TraceTest(%d, %s) {\n", b.num, test)
		} else {
			fmt.Fprintf(g, "if %s {\n", test)
		}
	}
	if emitReaction(g, r, emitter, param, b.yes, depth+1, trace, opt) {
		usedSlices = true
	}
	if opt.Go {
		writeGoIndent(g, depth)
		g.WriteString("} else {\n")
	}
	if opt.Rust {
		r.WriteString("}else{\n")
	}
	if emitReaction(g, r, emitter, param, b.no, depth+1, trace, opt) {
		usedSlices = true
	}
	if opt.Go {
		writeGoIndent(g, depth)
		g.WriteString("}\n")
	}
	if opt.Rust {
		r.WriteString("}\n")
	}
	return usedSlices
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

	emitIfErr := func(stmt string) {
		g.open("if ", stmt)
		g.linef("return err")
		g.close()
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
			nv := g.fresh("st")
			g.linef("%s, err := s.%s(%q)", nv, method, ticket)
			emitIfErr("err != nil")
			g.needEncUint = true
			wv := g.fresh("stw")
			g.linef("%s := %s(uint64(%s))", wv, g.h("encodeUint64"), nv)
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
		emitIfErr(fmt.Sprintf("err := s.Control(\"pool\", %q, \"\", %d); err != nil", tp.name, tp.threads))
	}
	for _, c := range p.supervisors {
		g.traceStep(c.line)
		emitIfErr(fmt.Sprintf("err := s.Control(%q, %q, %q, %d); err != nil", c.op, c.name, c.arg, c.limit))
	}
	for _, h := range p.hostHandlers {
		g.traceStep(h.line)
		emitIfErr(fmt.Sprintf("err := s.Control(\"host\", %q, %q, 0); err != nil", h.role, h.kind))
	}
	for _, a := range p.spawns {
		g.traceStep(a.line)
		if a.threadPool != "" {
			emitIfErr(fmt.Sprintf("err := s.Control(\"assign\", %q, %q, 0); err != nil", a.name, a.threadPool))
		}
		if a.threads > 1 {
			emitIfErr(fmt.Sprintf("err := s.Control(\"threads\", %q, \"\", %d); err != nil", a.name, a.threads))
		}
		if a.poolSize > 0 {
			if a.supervisor != "" {
				g.needStrconv = true
				iv := g.fresh("i")
				g.open("for ", iv, " := 0; ", iv, " < ", strconv.Itoa(a.poolSize), "; ", iv, "++")
				// go/format omits spaces around + inside this call argument (go/printer cutoff=4 at depth>=2, prec(ADD)=4).
				emitIfErr(fmt.Sprintf("err := s.Control(\"watch\", %q+strconv.Itoa(%s)+\"]\", %q, 0); err != nil", a.name+"[", iv, a.supervisor))
				g.close()
			}
			emitIfErr(fmt.Sprintf("err := s.SpawnPool(%q, %d, %q); err != nil", a.name, a.poolSize, a.role))
			continue
		}
		if a.supervisor != "" {
			emitIfErr(fmt.Sprintf("err := s.Control(\"watch\", %q, %q, 0); err != nil", a.name, a.supervisor))
		}
		emitIfErr(fmt.Sprintf("err := s.Spawn(%q, %q); err != nil", a.name, a.role))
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

	if p.hasActorRuling {
		g.needErrors = true
		g.ln("var fariRuling, fariRulingErr string")
		g.ln("_ = fariRuling")
	}
	for _, op := range p.ops {
		switch op.opKind {
		case actorOpElse, actorOpEnd, actorOpIf, actorOpExpect:
			// Delimiters have no action. Tests report the evaluated result.
		default:
			g.traceStep(op.num)
		}
		switch op.opKind {
		case actorOpLegacy:
			switch {
			case op.control.op != "":
				emitIfErr(fmt.Sprintf("err := s.Control(%q, %q, %q, %d); err != nil", op.control.op, op.control.name, op.control.arg, op.control.limit))
			case op.from != "":
				source, gv := emitPayload(op.payload)
				emitIfErr(fmt.Sprintf("err := s.Send(%q, %q, %q, %q, %q, %s); err != nil", op.from, op.to, op.ticket, op.kind, source, gv))
			case op.bind != "":
				g.linef("v_%s, err := s.Await(%q)", op.bind, op.ticket)
				emitIfErr("err != nil")
				g.linef("_ = v_%s", op.bind)
			default:
				emitIfErr(fmt.Sprintf("_, err := s.Await(%q); err != nil", op.ticket))
			}
		case actorOpGroupSend:
			source, gv := emitPayload(op.payload)
			emitIfErr(fmt.Sprintf("err := s.SendGroup(%q, %q, %q, %q, %q, %s); err != nil", op.from, op.to, op.ticket, op.kind, source, gv))
		case actorOpGroupAwait:
			dur := "0"
			if op.within > 0 {
				needTime = true
				dur = fmt.Sprintf("time.Duration(%d)", int64(op.within))
			}
			switch op.awaitMode {
			case "all", "any":
				method := "AwaitGroupAll"
				if op.awaitMode == "any" {
					method = "AwaitGroupAny"
				}
				if op.bind != "" {
					g.linef("v_%s, err := s.%s(%q, %s)", op.bind, method, op.ticket, dur)
					emitIfErr("err != nil")
					g.linef("_ = v_%s", op.bind)
				} else {
					emitIfErr(fmt.Sprintf("_, err := s.%s(%q, %s); err != nil", method, op.ticket, dur))
				}
			case "count":
				var refs []string
				collectExprRefs(op.countExpr, &refs)
				stats := prepareStats(refs)
				target := g.emitExpr(op.countExpr, lookupWith(stats))
				if op.bind != "" {
					cv := g.fresh("cnt")
					g.linef("%s, err := s.AwaitGroupCount(%q, %s, %s)", cv, op.ticket, target, dur)
					emitIfErr("err != nil")
					g.needEncUint = true
					g.linef("v_%s := %s(uint64(%s))", op.bind, g.h("encodeUint64"), cv)
					g.linef("_ = v_%s", op.bind)
				} else {
					emitIfErr(fmt.Sprintf("_, err := s.AwaitGroupCount(%q, %s, %s); err != nil", op.ticket, target, dur))
				}
			}
		case actorOpGroupTally:
			dur := "0"
			if op.within > 0 {
				needTime = true
				dur = fmt.Sprintf("time.Duration(%d)", int64(op.within))
			}
			g.linef("t_%s, err := s.TallyGroup(%q, %s)", op.bind, op.ticket, dur)
			emitIfErr("err != nil")
			g.linef("_ = t_%s", op.bind)
		case actorOpBind:
			var refs []string
			collectExprRefs(op.bindExpr, &refs)
			stats := prepareStats(refs)
			g.linef("v_%s := %s", op.bind, g.emitExpr(op.bindExpr, lookupWith(stats)))
			g.linef("_ = v_%s", op.bind)
		case actorOpExpect:
			var refs []string
			collectCondRefs(op.cond, &refs)
			if op.reason != nil {
				collectExprRefs(op.reason, &refs)
			}
			stats := prepareStats(refs)
			g.emitExpect(op.line, op.cond, "", "", "", op.reason, op.expectText, lookupWith(stats))
		case actorOpFail:
			var refs []string
			collectExprRefs(op.reason, &refs)
			stats := prepareStats(refs)
			g.emitFail(op.reason, lookupWith(stats))
		case actorOpRest:
		case actorOpIf:
			var refs []string
			collectCondRefs(op.cond, &refs)
			stats := prepareStats(refs)
			okVar := g.emitCond(op.cond, lookupWith(stats))
			g.openIf(g.traceTest(op.num, okVar))
		case actorOpElse:
			g.elseOpen()
		case actorOpEnd:
			g.close()
		case actorOpHedgeCall:
			hc := op.hedgeCall
			var refs []string
			collectExprRefs(hc.arg, &refs)
			stats := prepareStats(refs)
			argCode := g.emitExpr(hc.arg, lookupWith(stats))
			call := fmt.Sprintf("fari_hedge_%s(s, %s, %d)", hc.hedge.name, argCode, hc.baseRound)
			if hc.hedge.usesRuling {
				call = fmt.Sprintf("fari_hedge_%s(s, %s, %d, &fariRuling, &fariRulingErr)", hc.hedge.name, argCode, hc.baseRound)
			}
			if op.bind != "" {
				g.linef("v_%s, err := %s", op.bind, call)
				emitIfErr("err != nil")
				g.linef("_ = v_%s", op.bind)
			} else {
				emitIfErr(fmt.Sprintf("_, err := %s; err != nil", call))
			}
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
			stats := prepareStats(refs)
			emitActorRuling(g, op.num, op.ruling, "fariRuling", "fariRulingErr", false, lookupWith(stats))
		}
	}
	if p.hasActorRuling {
		g.open(`if fariRulingErr != ""`)
		g.ln("return errors.New(fariRulingErr)")
		g.close()
	}
	progBody := g.String()
	g.Reset()
	g.zero = "actor.Reply{}"
	g.indent = 1

	for _, h := range p.handlers {
		g.open("if m.Role == ", strconv.Quote(h.role), " && m.Kind == ", strconv.Quote(h.kind))
		g.traceStep(h.line)
		emitReactionV2(g, h.param, h.body)
		g.close()
	}
	recvBody := g.String()

	g.Reset()
	emitHedgeFunctions(g, p.hedges, &needTime)
	hedgeBody := g.String()

	var helpers bytes.Buffer
	g.writeHelpers(&helpers)

	extra := []string{"github.com/WillBeebe/fari/wire/actor"}
	if needTime {
		extra = append(extra, "time")
	}
	imps := slices.Compact(g.imports(extra...))

	literal := sourceLiteral(source)
	var out bytes.Buffer
	out.Grow(len(progBody) + len(recvBody) + len(hedgeBody) + helpers.Len() + len(literal) + 512)
	fmt.Fprintf(&out, "// Code generated by faric from Fari source %d. DO NOT EDIT.\n", p.version)
	out.WriteString("package main\n\nimport (\n")
	for _, imp := range imps {
		out.WriteString("\t")
		out.WriteString(strconv.Quote(imp))
		out.WriteByte('\n')
	}
	out.WriteString(")\n\n")
	if len(p.hostHandlers) > 0 {
		fmt.Fprintf(&out, `var hostHandlers actor.HostHandlers

func main() {
	if err := runWithHosts(hostHandlers); err != nil {
		fmt.Fprintln(os.Stderr, "fari:", err)
		os.Exit(1)
	}
}

func runWithHosts(hosts actor.HostHandlers) error {
	return actor.ExecuteV1WithHosts(os.Args[1:], os.Stdout, os.Stderr, %q, %q, %d, program, receive, hosts)
}

func program(s *actor.Script) error {
	if err := s.SetSource(%s); err != nil {
		return err
	}
%s	return nil
}

func receive(m actor.Incoming) (actor.Reply, error) {
%s	return actor.Reply{}, fmt.Errorf("unhandled %%s for %%s", m.Kind, m.Role)
}
`, digest, p.memory, p.retain, literal, progBody, recvBody)
	} else {
		execute := "ExecuteV1"
		if p.version == 3 {
			execute = "Execute64"
		}
		fmt.Fprintf(&out, `func main() {
	if err := actor.%s(os.Args[1:], os.Stdout, os.Stderr, %q, %q, %d, program, receive); err != nil {
		fmt.Fprintln(os.Stderr, "fari:", err)
		os.Exit(1)
	}
}

func program(s *actor.Script) error {
	if err := s.SetSource(%s); err != nil {
		return err
	}
%s	return nil
}

func receive(m actor.Incoming) (actor.Reply, error) {
%s	return actor.Reply{}, fmt.Errorf("unhandled %%s for %%s", m.Kind, m.Role)
}
`, execute, digest, p.memory, p.retain, literal, progBody, recvBody)
	}
	out.WriteString(hedgeBody)
	out.Write(helpers.Bytes())

	goOut := out.Bytes()
	var rustOut []byte
	if opt.Rust {
		rustOut = fariActorsRustStub(p.version, unsupported)
	}
	return &Sources{Go: goOut, Rust: rustOut, Actors: true, SourceVersion: p.version, RustUnsupported: unsupported}, nil
}

func emitReactionV2(g *tier1Go, param string, b *reaction) {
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
		g.linef("return actor.Reply{Kind: \"which\", Tokens: nil, Line: %d}, nil", b.num)
		return
	case b.kind != "":
		var gv string
		if b.value.ref != "" {
			gv = lookup(b.value.ref)
		} else if len(b.value.tokens) > 0 {
			gv = g.hoistDefaultSlice(b.value.tokens)
		} else {
			gv = "[]uint16{}"
		}
		g.linef("return actor.Reply{Kind: %q, Tokens: %s, Line: %d}, nil", b.kind, gv, b.num)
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
	emitReactionV2(g, param, b.yes)
	g.elseOpen()
	emitReactionV2(g, param, b.no)
	g.close()
}
