// Legacy Fari 1/2/3 stdlib-only Python 3.11+ library emitter with
// frozen slotted Input/Result dataclasses, full Tier 1/2 semantics,
// multi-decision support, optional .pyi stubs, and WSGI/ASGI/HTTP route adapters.

package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/pyemitpolicy"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// PythonLibraryOptions configures CompilePythonLibrary for Fari 1/2/3 programs.
type PythonLibraryOptions struct {
	Package, Function, Route, RouteAdapter string
	Async, Stubs                           bool
}

// PythonLibraryOutput holds generated Python 3.11+ code, optional .pyi stubs,
// and the source SHA-256 hex digest.
type PythonLibraryOutput struct {
	Code, Stubs  []byte
	SourceSHA256 string
}

func writePyTupleInts(b *bytes.Buffer, toks []uint16) {
	if len(toks) == 0 {
		b.WriteString("()")
		return
	}
	b.WriteByte('(')
	var scratch [24]byte
	for i, t := range toks {
		if i > 0 {
			b.WriteString(", ")
		}
		b.Write(strconv.AppendUint(scratch[:0], uint64(t), 10))
	}
	if len(toks) == 1 {
		b.WriteString(",)")
		return
	}
	b.WriteByte(')')
}

func writePyPartsCtx(out *bytes.Buffer, parts []pyemitpolicy.PyPart, indent string, args ...string) error {
	var scratch [24]byte
	for _, p := range parts {
		switch p.Kind {
		case pyemitpolicy.PyPartKind_PyText():
			out.WriteString(p.Text)
		case pyemitpolicy.PyPartKind_PyUint():
			out.Write(strconv.AppendUint(scratch[:0], p.Num, 10))
		case pyemitpolicy.PyPartKind_PyQuote():
			out.WriteString(py2Quote(p.Text))
		case pyemitpolicy.PyPartKind_PyIdent():
			b, err := pyemitpolicy.TryPyIdentBytes(p.Text)
			if err != nil {
				return fmt.Errorf("python ident %q: %w", p.Text, err)
			}
			out.Write(b)
		case pyemitpolicy.PyPartKind_PyIndent():
			out.WriteString(indent)
			for range p.Num {
				out.WriteString("    ")
			}
		case pyemitpolicy.PyPartKind_PyArg():
			out.WriteString(args[p.Num])
		case pyemitpolicy.PyPartKind_PyQuoteArg():
			out.WriteString(py2Quote(args[p.Num]))
		case pyemitpolicy.PyPartKind_PyMissingRouteArg():
			out.WriteString(py2Quote("missing route " + args[p.Num]))
		case pyemitpolicy.PyPartKind_PyLineErr():
			out.WriteString(py2Quote(fmt.Sprintf("line %d: %s", p.Num, p.Text)))
		case pyemitpolicy.PyPartKind_PyLineErrArg1():
			out.WriteString(py2Quote(fmt.Sprintf("line %d: %s%s", p.Num, p.Text, args[1])))
		}
	}
	return nil
}

func py2ValidPkg(pkg string) bool {
	ok, err := pyemitpolicy.TryPyValidPkg(pkg)
	return err == nil && ok
}

func py2Quote(s string) string {
	var b bytes.Buffer
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func py2TupleInts(toks []uint16) string {
	var b bytes.Buffer
	writePyTupleInts(&b, toks)
	return b.String()
}

// CompilePythonLibrary compiles a stateless Fari 1, 2, or 3 source program into
// deterministic, stdlib-only Python 3.11+ code (plus optional .pyi stubs and
// optional WSGI/ASGI/BaseHTTPRequestHandler serve-route adapters).
func CompilePythonLibrary(src []byte, opt PythonLibraryOptions) (*PythonLibraryOutput, error) {
	if syntax.IsFari4(src) {
		return nil, fmt.Errorf("fari 4 source must be compiled via fari4.CompilePython")
	}
	if !py2ValidPkg(opt.Package) {
		return nil, fmt.Errorf("invalid Python package identifier %q", opt.Package)
	}
	switch opt.RouteAdapter {
	case "", "wsgi", "asgi", "http":
	default:
		return nil, fmt.Errorf("unsupported -route-adapter %q (want wsgi, asgi, or http)", opt.RouteAdapter)
	}
	fnBase := opt.Function
	if fnBase == "" {
		fnBase = "run"
	}
	sb, err := pyemitpolicy.TryPySnakeAscii(fnBase)
	if err != nil {
		return nil, fmt.Errorf("invalid Python function name %q", opt.Function)
	}
	fnBase = string(sb)
	if isKw, kwErr := pyemitpolicy.TryIsPyKeyword(fnBase); kwErr != nil || !py2ValidPkg(fnBase) || strings.ContainsRune(fnBase, '.') || isKw {
		return nil, fmt.Errorf("invalid Python function name %q", opt.Function)
	}
	c, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	if c.actorProgram {
		return nil, fmt.Errorf("actor programs require the executable target")
	}
	if c.version >= 2 && c.usesTier1() {
		if err := c.checkFari2(); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(src)
	shaHex := hex.EncodeToString(sum[:])
	e := &py2Emitter{
		c: c, opt: opt, fnBase: fnBase, shaHex: shaHex,
		maxSym: notation.MaxSymbol, maxFrame: c.lim.FrameSymbols,
		maxStr: limits.V1.InputTextBytes, sets: c.sets,
		refrains: make(map[string]*refrainDecl),
	}
	if c.version >= 3 {
		e.maxSym = notation.MaxSymbol64
	}
	if e.maxFrame <= 0 {
		e.maxFrame = limits.V1.FrameSymbols
	}
	if err := e.emitAll(); err != nil {
		return nil, err
	}
	out := &PythonLibraryOutput{Code: bytes.Clone(e.out.Bytes()), SourceSHA256: shaHex}
	if opt.Stubs {
		out.Stubs = bytes.Clone(e.stubs.Bytes())
	}
	return out, nil
}

type py2UnitMeta struct {
	fnName, clsPrefix, directRoute     string
	namedInputs                        []namedInput
	defaults                           []uint16
	routes                             []routeField
	allPaths                           []string
	boolRoutes                         map[string]bool
	hasRuling, rulingBool, hasRecourse bool
}

type py2Emitter struct {
	c                        *compiler
	opt                      PythonLibraryOptions
	fnBase, shaHex           string
	maxSym                   uint16
	maxFrame, maxStr, tmpSeq int
	sets, localSets          map[string]wordSet
	refrains                 map[string]*refrainDecl
	refOrder, exports        []string
	units                    []py2UnitMeta
	out, stubs               bytes.Buffer
	err                      error
	curRoutes                map[string]string
	curBoolRts               map[string]bool
	curRulBool               bool
	curDirect                string
}

func (e *py2Emitter) to(out *bytes.Buffer, indent string, args ...string) func([]pyemitpolicy.PyPart, error) {
	return func(parts []pyemitpolicy.PyPart, err error) {
		if e.err != nil {
			return
		}
		if err != nil {
			e.err = err
			return
		}
		e.err = writePyPartsCtx(out, parts, indent, args...)
	}
}

func (e *py2Emitter) put(indent string, args ...string) func([]pyemitpolicy.PyPart, error) {
	return e.to(&e.out, indent, args...)
}

func (e *py2Emitter) strFn(b []byte, err error) string {
	if e.err == nil && err != nil {
		e.err = err
	}
	return string(b)
}

func (e *py2Emitter) ident(s string) string  { return e.strFn(pyemitpolicy.TryPyIdentBytes(s)) }
func (e *py2Emitter) snake(s string) string  { return e.strFn(pyemitpolicy.TryPySnakeAscii(s)) }
func (e *py2Emitter) pascal(s string) string { return e.strFn(pyemitpolicy.TryPyPascalAscii(s)) }

func (e *py2Emitter) fresh(prefix string) string {
	e.tmpSeq++
	return fmt.Sprintf("_%s_%d", prefix, e.tmpSeq)
}

func (e *py2Emitter) addExport(sym string) {
	if !slices.Contains(e.exports, sym) {
		e.exports = append(e.exports, sym)
	}
}

func (e *py2Emitter) emitAll() error {
	decisions, err := extractDecisions(e.c.ir)
	if err != nil {
		return err
	}
	if len(decisions) > 0 && e.opt.Route != "" {
		return fmt.Errorf("-route cannot be used with a file containing decision blocks")
	}
	e.collectRefrains(e.c.ir)
	for _, d := range decisions {
		e.collectRefrains(d.body)
	}
	e.emitHeader()
	e.emitWordSets(e.c.sets, "")
	if e.err != nil {
		return e.err
	}
	if len(decisions) == 0 {
		u, err := e.emitUnit(e.fnBase, e.opt.Route, e.c.defaults, e.c.namedInputs, e.c.ir, nil)
		if err != nil {
			return err
		}
		e.units = append(e.units, u)
	} else {
		seenFn := map[string]bool{}
		for _, d := range decisions {
			fn := e.snake(d.name)
			if e.err != nil {
				return fmt.Errorf("decision %s: %w", d.name, e.err)
			}
			if seenFn[fn] {
				return fmt.Errorf("duplicate Python decision name %q", fn)
			}
			seenFn[fn] = true
			if len(d.localSets) > 0 {
				e.emitWordSets(d.localSets, fn+"_")
			}
			u, err := e.emitUnit(fn, "", d.defaults, d.namedInputs, d.body, d.localSets)
			if err != nil {
				return fmt.Errorf("decision %s: %w", d.name, err)
			}
			e.units = append(e.units, u)
		}
	}
	if err := e.emitRefrainDefs(); err != nil {
		return err
	}
	if e.opt.RouteAdapter != "" {
		if err := e.emitRouteAdapter(); err != nil {
			return err
		}
	}
	e.emitExports()
	if e.opt.Stubs {
		e.emitStubs()
	}
	return e.err
}

func (e *py2Emitter) collectRefrains(ir []*instruction) {
	add := func(r *refrainDecl) {
		if _, ok := e.refrains[r.name]; !ok {
			e.refrains[r.name] = r
			e.refOrder = append(e.refOrder, r.name)
		}
	}
	for _, ins := range ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			add(ins.matchRows[0].refrain)
		}
		if ins.op == "_refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].scope != nil {
			for _, r := range ins.matchRows[0].scope.refrains {
				add(r)
			}
		}
		for _, row := range ins.matchRows {
			if row.stmt != nil {
				e.collectRefrains([]*instruction{row.stmt})
			}
			if len(row.body) > 0 {
				e.collectRefrains(row.body)
			}
		}
	}
}

func (e *py2Emitter) emitHeader() {
	if e.opt.Package != "" {
		e.addExport("FARI_PACKAGE")
	}
	for _, sym := range []string{"FARI_TARGET", "FARI_VERSION", "SOURCE_SHA256", "FariError", "FariValidationError", "FariRuntimeError"} {
		e.addExport(sym)
	}
	e.put("", e.shaHex, e.opt.Package)(pyemitpolicy.TryEmitPyPrelude(int32(e.c.version), e.opt.Package != "", e.opt.RouteAdapter, uint64(e.maxSym), uint64(e.maxFrame), uint64(e.maxStr)))
}

func (e *py2Emitter) emitWordSets(sets map[string]wordSet, prefix string) {
	if len(sets) == 0 || e.err != nil {
		return
	}
	names := make([]string, 0, len(sets))
	for k := range sets {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		id := e.ident(name)
		tupName, fsName := "_F2_SET_TUP_"+prefix+id, "_F2_SET_FS_"+prefix+id
		members := sets[name].members
		e.put("", tupName)(pyemitpolicy.TryEmitPyWordSet(0, 0, uint64(len(members))))
		for k, m := range members {
			e.put("", m)(pyemitpolicy.TryEmitPyWordSet(1, uint64(k), uint64(len(members))))
		}
		e.put("", tupName, fsName)(pyemitpolicy.TryEmitPyWordSet(2, 0, 0))
	}
	e.put("")(pyemitpolicy.TryEmitPyWordSet(3, 0, 0))
}

func (e *py2Emitter) setVars(name string) (string, string) {
	id := e.ident(name)
	if e.localSets != nil {
		if _, ok := e.localSets[name]; ok && len(e.units) > 0 {
			p := e.units[len(e.units)-1].fnName + "_"
			return "_F2_SET_TUP_" + p + id, "_F2_SET_FS_" + p + id
		}
	}
	return "_F2_SET_TUP_" + id, "_F2_SET_FS_" + id
}

func (e *py2Emitter) emitUnitTypes(out *bytes.Buffer, u py2UnitMeta, isStub bool) {
	if len(u.namedInputs) > 0 {
		e.to(out, "", u.clsPrefix)(pyemitpolicy.TryEmitPyUnitSection(0, 0, 0, false, false, false, false))
		for _, ni := range u.namedInputs {
			tokStr := ""
			if !isStub && ni.form == inputGlyph {
				tokStr = py2TupleInts(ni.tokens)
			}
			e.to(out, "", e.snake(ni.name), ni.strDefault, tokStr)(pyemitpolicy.TryEmitPyUnitSection(1, uint8(ni.form), ni.numDefault, ni.boolDefault, isStub, false, false))
		}
		e.to(out, "", u.fnName, u.clsPrefix)(pyemitpolicy.TryEmitPyUnitSection(2, 0, 0, isStub, false, false, false))
	}
	if u.directRoute == "" {
		e.to(out, "", u.clsPrefix)(pyemitpolicy.TryEmitPyUnitSection(3, 0, 0, u.hasRuling, u.rulingBool, u.hasRecourse, isStub))
		for _, rf := range u.routes {
			e.to(out, "", rf.field)(pyemitpolicy.TryEmitPyUnitSection(4, 0, 0, rf.isBool, isStub, false, false))
		}
		e.to(out, "")(pyemitpolicy.TryEmitPyUnitSection(5, 0, 0, isStub, false, false, false))
	}
}

func (e *py2Emitter) emitUnit(fnName, route string, defaults []uint16, namedInputs []namedInput, ir []*instruction, localSets map[string]wordSet) (py2UnitMeta, error) {
	prevLocal := e.localSets
	e.localSets = localSets
	defer func() { e.localSets = prevLocal }()

	routes, paths, boolRoutes, err := collectAndCheckRoutes(ir)
	if err != nil {
		return py2UnitMeta{}, err
	}
	if route != "" && routes[route] == "" {
		return py2UnitMeta{}, fmt.Errorf("no serve instruction for route %q", route)
	}
	rulingBool, err := checkRulingBool(ir)
	if err != nil {
		return py2UnitMeta{}, err
	}
	var rfields []routeField
	seenFields := map[string]string{}
	for _, path := range paths {
		seg, ok := parseSingleSegRoute(path)
		if !ok {
			continue
		}
		field := e.snake(seg)
		if e.err != nil {
			return py2UnitMeta{}, fmt.Errorf("route %q: %w", path, e.err)
		}
		if field == "last" || field == "routes" || field == "ruling" || field == "value" || field == "reason" || field == "recourse" || field == "source_sha256" {
			return py2UnitMeta{}, fmt.Errorf("route %q collides with reserved result field %q", path, field)
		}
		if prev, dup := seenFields[field]; dup {
			return py2UnitMeta{}, fmt.Errorf("route %q collides with %q on result field %q", path, prev, field)
		}
		seenFields[field] = path
		rfields = append(rfields, routeField{path: path, varName: routes[path], field: field, isBool: boolRoutes[path]})
	}
	hasRuling, hasRecourse, _, err := scanTier2Features(ir)
	if err != nil {
		return py2UnitMeta{}, err
	}
	clsPrefix := e.pascal(fnName)
	meta := py2UnitMeta{
		fnName: fnName, clsPrefix: clsPrefix, namedInputs: namedInputs, defaults: defaults,
		routes: rfields, allPaths: paths, boolRoutes: boolRoutes,
		hasRuling: hasRuling, rulingBool: rulingBool, hasRecourse: hasRecourse, directRoute: route,
	}
	if len(namedInputs) > 0 {
		e.addExport(clsPrefix + "Input")
		e.addExport("default_" + fnName + "_input")
	}
	if route == "" {
		e.addExport(clsPrefix + "Result")
	}
	e.addExport(fnName)

	e.emitUnitTypes(&e.out, meta, false)
	hasDirect, directBool := route != "", route != "" && boolRoutes[route]
	defToks := ""
	if len(namedInputs) == 0 {
		defToks = py2TupleInts(defaults)
	}
	e.put("", fnName, clsPrefix, defToks)(pyemitpolicy.TryEmitPyUnitSection(6, 0, 0, len(namedInputs) > 0, hasDirect, directBool, false))
	for _, ni := range namedInputs {
		e.put("", e.ident(ni.name), e.snake(ni.name), ni.name)(pyemitpolicy.TryEmitPyUnitSection(7, uint8(ni.form), 0, false, false, false, false))
	}
	e.put("")(pyemitpolicy.TryEmitPyUnitSection(8, 0, 0, len(paths) > 0, hasRuling, rulingBool, hasRecourse))

	e.curRoutes, e.curBoolRts, e.curRulBool, e.curDirect = routes, boolRoutes, rulingBool, route
	if err := e.emitSeq(ir, "    "); err != nil {
		return py2UnitMeta{}, err
	}
	if e.opt.Async {
		e.addExport("async_" + fnName)
	}
	recFlag := uint8(0)
	if hasRecourse {
		recFlag = 1
	}
	e.put("", clsPrefix, route)(pyemitpolicy.TryEmitPyUnitSection(9, recFlag, 0, hasDirect, directBool, len(paths) > 0, hasRuling))
	if !hasDirect {
		for _, rf := range rfields {
			e.put("", rf.field, rf.path)(pyemitpolicy.TryEmitPyUnitSection(10, 0, 0, rf.isBool, false, false, false))
		}
	}
	e.put("", fnName, clsPrefix)(pyemitpolicy.TryEmitPyUnitSection(11, 0, 0, hasDirect, len(namedInputs) > 0, directBool, e.opt.Async))
	return meta, e.err
}

func (e *py2Emitter) emitSeq(ir []*instruction, baseIndent string) error {
	indent := baseIndent
	var stack []string
	for _, ins := range ir {
		if e.err != nil {
			return e.err
		}
		switch ins.op {
		case "_decision", "_refrain", "decision", "refrain", "_recourse", "_encore_guard":
		case "rest":
			e.put(indent)(pyemitpolicy.TryEmitPyStmt(5, "", "", 0, 0, false, false))
		case "memory", "recent", "remember":
			return ins.err("Python libraries require stateless streams, unsupported operation %q", ins.op)
		case "send":
			var p string
			if ins.expr != nil {
				p = e.expr(0, ins.expr)
			} else if ins.copyName != "" {
				p = "v_" + e.ident(ins.copyName)
			} else {
				p = py2TupleInts(ins.tokens)
			}
			e.put(indent, p, ins.who)(pyemitpolicy.TryEmitPyStmt(9, ins.name, ins.kind, 0, 0, false, false))
		case "bind":
			a0, a1 := e.expr(0, ins.expr), ""
			if ins.reason != nil {
				a1 = e.expr(0, ins.reason)
			}
			e.put(indent, a0, a1)(pyemitpolicy.TryEmitPyStmt(0, ins.name, "", 0, 0, ins.reason != nil, false))
		case "if":
			e.put(indent, e.condOrLegacy(ins))(pyemitpolicy.TryEmitPyStmt(1, "", "", 0, 0, false, false))
			stack = append(stack, "if")
			indent += "    "
		case "else":
			if len(indent) >= 4 {
				indent = indent[:len(indent)-4]
			}
			e.put(indent)(pyemitpolicy.TryEmitPyStmt(2, "", "", 0, 0, false, false))
			indent += "    "
		case "repeat":
			e.put(indent)(pyemitpolicy.TryEmitPyStmt(3, e.fresh("rep"), "", 0, uint64(ins.count), false, false))
			stack = append(stack, "repeat")
			indent += "    "
		case "break":
			e.put(indent)(pyemitpolicy.TryEmitPyStmt(4, "", "", 0, 0, false, false))
		case "end":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
				if len(indent) >= 4 {
					indent = indent[:len(indent)-4]
				}
			}
		case "expect":
			a0, a1 := e.condOrLegacy(ins), ins.expectText
			if ins.reason != nil {
				a1 = e.expr(2, ins.reason)
			}
			e.put(indent, a0, a1)(pyemitpolicy.TryEmitPyStmt(7, "", "", uint64(ins.num), 0, ins.reason != nil, ins.reason == nil && ins.expectText != ""))
		case "fail":
			a0, a1 := "", ""
			if ins.expr != nil {
				a1 = e.expr(2, ins.expr)
			}
			if ins.cond != nil {
				a0 = e.cond(ins.cond)
			}
			e.put(indent, a0, a1)(pyemitpolicy.TryEmitPyStmt(8, "", "", uint64(ins.num), 0, ins.cond != nil, ins.expr != nil))
		case "ruling":
			var a0, a1, a2 string
			if ins.cond != nil {
				a0 = e.cond(ins.cond)
			}
			isBool := ins.expr != nil && ins.expr.vkind == kindBool
			if isBool {
				a1 = e.expr(3, ins.expr)
			} else if ins.expr != nil {
				a1 = e.expr(2, ins.expr)
			}
			if ins.reason != nil {
				a2 = e.expr(2, ins.reason)
			}
			e.put(indent, a0, a1, a2)(pyemitpolicy.TryEmitPyRuling(ins.kind, ins.cond != nil, ins.expr != nil, isBool, e.curRulBool, ins.reason != nil))
		case "recourse_ladder":
			ind := indent
			if ins.cond != nil {
				e.put(indent, e.cond(ins.cond))(pyemitpolicy.TryEmitPyRecourseLadder(0, ""))
				ind += "    "
			}
			for _, item := range ins.matchCols {
				e.put(ind, e.expr(2, item))(pyemitpolicy.TryEmitPyRecourseLadder(1, e.fresh("rc")))
			}
		case "serve":
			cs, isBool, tv := "", ins.expr != nil && ins.expr.vkind == kindBool, ""
			if ins.cond != nil {
				cs = e.cond(ins.cond)
			}
			if !isBool {
				tv = e.fresh("rt")
			}
			e.put(indent, cs, ins.name)(pyemitpolicy.TryEmitPyStmt(12, ins.copyName, tv, uint64(ins.num), 0, ins.cond != nil, isBool))
		case "return":
			e.put(indent, e.expr(0, ins.expr))(pyemitpolicy.TryEmitPyStmt(6, "", "", 0, 0, false, false))
		case "match_bind", "match_stmt":
			if err := e.emitMatch(ins, indent, ins.op == "match_stmt"); err != nil {
				return err
			}
		case "recourse_tail":
			if len(ins.matchRows) >= 2 {
				ev := e.fresh("err")
				e.put(indent)(pyemitpolicy.TryEmitPyStmt(10, "", "", 0, 0, false, false))
				if err := e.emitSeq(ins.matchRows[0].body, indent+"    "); err != nil {
					return err
				}
				rec := ins.matchRows[1]
				e.put(indent)(pyemitpolicy.TryEmitPyStmt(11, rec.errVar, ev, 0, 0, len(rec.body) == 0, false))
				if len(rec.body) > 0 {
					if err := e.emitSeq(rec.body, indent+"    "); err != nil {
						return err
					}
				}
			} else if len(ins.matchRows) == 1 {
				if err := e.emitSeq(ins.matchRows[0].body, indent); err != nil {
					return err
				}
			}
		case "encore":
			if err := e.emitEncore(ins, indent); err != nil {
				return err
			}
		default:
			return ins.err("unsupported instruction %q in Python library target", ins.op)
		}
	}
	return e.err
}

func (e *py2Emitter) emitEncore(ins *instruction, indent string) error {
	rows, rec := splitMatchRecourse(ins.matchRows)
	if len(rows) == 0 {
		return nil
	}
	attempts := max(ins.count+1, 1)
	iv, ev := e.fresh("enc"), e.fresh("err")
	e.put(indent)(pyemitpolicy.TryEmitPyEncore(0, iv, ev, uint64(attempts), "", false, false))
	if err := e.emitSeq(rows[0].body, indent+"        "); err != nil {
		return err
	}
	hasRec, errVar, emptyBody := rec != nil, "", false
	if hasRec {
		errVar, emptyBody = rec.errVar, len(rec.body) == 0
	}
	e.put(indent)(pyemitpolicy.TryEmitPyEncore(1, iv, ev, uint64(attempts), errVar, hasRec, emptyBody))
	if hasRec && !emptyBody {
		return e.emitSeq(rec.body, indent+"            ")
	}
	return e.err
}

func (e *py2Emitter) emitMatch(ins *instruction, indent string, isStmt bool) error {
	colVars := make([]string, len(ins.matchCols))
	for i, col := range ins.matchCols {
		cv := e.fresh("mc")
		e.put(indent, e.expr(0, col))(pyemitpolicy.TryEmitPyMatch(0, 0, cv, "", "", "", false))
		colVars[i] = cv
	}
	rows, recRow := splitMatchRecourse(ins.matchRows)
	ind := indent
	if recRow != nil {
		ind += "    "
	}
	matched := e.fresh("mm")
	e.put(indent)(pyemitpolicy.TryEmitPyMatch(1, 0, matched, "", "", "", recRow != nil))
	rhs := func(r matchRow) string {
		if r.failExpr != nil {
			return e.expr(2, r.failExpr)
		}
		return e.expr(0, r.valExpr)
	}
	for _, row := range rows {
		cs := e.matchRowCond(colVars, row.cells)
		if isStmt {
			e.put(ind, cs)(pyemitpolicy.TryEmitPyMatch(3, 0, matched, "", "", "", false))
			if row.stmt != nil {
				if err := e.emitSeq([]*instruction{row.stmt}, ind+"    "); err != nil {
					return err
				}
			} else if len(row.body) > 0 {
				if err := e.emitSeq(row.body, ind+"    "); err != nil {
					return err
				}
			}
		} else {
			e.put(ind, cs, rhs(row))(pyemitpolicy.TryEmitPyMatch(2, 0, matched, ins.name, "", "", row.failExpr != nil))
		}
	}
	e.put(ind)(pyemitpolicy.TryEmitPyMatch(4, uint64(ins.num), matched, "", "", "", false))
	if recRow != nil {
		if isStmt {
			e.put(indent)(pyemitpolicy.TryEmitPyMatch(6, 0, "", "", e.fresh("err"), recRow.errVar, len(recRow.body) == 0))
			if len(recRow.body) > 0 {
				return e.emitSeq(recRow.body, indent+"    ")
			}
		} else {
			e.put(indent, rhs(*recRow))(pyemitpolicy.TryEmitPyMatch(5, 0, "", ins.name, e.fresh("err"), recRow.errVar, recRow.failExpr != nil))
		}
	}
	return e.err
}

func (e *py2Emitter) node(res pyemitpolicy.PyNodeResult, err error, args ...string) string {
	if e.err != nil {
		return ""
	}
	if err != nil {
		e.err = err
		return ""
	}
	if !res.Ok {
		e.err = fmt.Errorf("%s", res.Err)
		return ""
	}
	var out bytes.Buffer
	if err := writePyPartsCtx(&out, res.Parts, "", args...); err != nil {
		e.err = err
		return ""
	}
	return out.String()
}

func (e *py2Emitter) exprList(want uint8, xs []*expr) string {
	items := make([]string, len(xs))
	for i, a := range xs {
		items[i] = e.expr(want, a)
	}
	return strings.Join(items, ", ")
}

func (e *py2Emitter) expr(want uint8, x *expr) string {
	if e.err != nil {
		return ""
	}
	if x == nil {
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 254, "", "", 0, false, false, false)
		return e.node(res, err)
	}
	switch x.kind {
	case exprLit:
		arg0, numV := "", x.numVal
		if want == 2 && x.isStr {
			arg0 = x.strVal
		} else if !(want == 1 && x.isNum) && !(want == 3 && x.isBool) {
			arg0 = py2TupleInts(litExprTokens(x))
		}
		if x.isBool && x.boolVal {
			numV = 1
		}
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 0, "", "", numV, x.isNum, x.isStr, x.isBool)
		return e.node(res, err, arg0)
	case exprIdent:
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 1, "", "", 0, false, false, false)
		return e.node(res, err, e.ident(x.name))
	case exprBin:
		l, r := e.expr(1, x.left), e.expr(1, x.right)
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 2, x.op, "", 0, false, false, false)
		return e.node(res, err, l, r)
	case exprMinMax:
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 3, x.op, "", 0, false, false, false)
		return e.node(res, err, e.exprList(1, x.args))
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		k := map[exprKind]uint8{exprFirstOf: 4, exprAfter: 5, exprCountOf: 6, exprLower: 7, exprTrim: 8}[x.kind]
		res, err := pyemitpolicy.TryEmitPyExprNode(want, k, "", "", 0, false, false, false)
		return e.node(res, err, e.expr(2, x.left))
	case exprPrefer:
		if len(x.args) == 0 {
			res, err := pyemitpolicy.TryEmitPyExprNode(want, 0, "", "", 0, false, false, false)
			return e.node(res, err, "()")
		}
		if x.preferCond != nil && len(x.args) >= 2 {
			res, err := pyemitpolicy.TryEmitPyExprNode(want, 9, "", "", 0, true, x.preferUnless, false)
			return e.node(res, err, e.expr(0, x.args[0]), e.cond(x.preferCond), e.expr(0, x.args[1]))
		}
		cur := e.expr(0, x.args[len(x.args)-1])
		if len(x.args) == 1 {
			res, err := pyemitpolicy.TryEmitPyExprNode(want, 0, "", "", 0, false, false, false)
			return e.node(res, err, cur)
		}
		for i := len(x.args) - 2; i >= 0; i-- {
			w := uint8(0)
			if i == 0 {
				w = want
			}
			res, err := pyemitpolicy.TryEmitPyExprNode(w, 9, "", "", 0, false, false, false)
			cur = e.node(res, err, e.expr(0, x.args[i]), cur)
		}
		return cur
	case exprBestOf:
		items := make([]string, len(x.args))
		for i := range x.args {
			items[i] = "(" + e.expr(0, x.args[i]) + ", " + e.expr(1, x.scores[i]) + ")"
		}
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 10, x.op, x.tiebreak, 0, false, false, false)
		return e.node(res, err, strings.Join(items, ", "))
	case exprCall:
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 11, "", "", 0, x.isSelfCall || x.isRecCall, len(x.args) > 0, false)
		return e.node(res, err, e.ident(x.name), e.exprList(0, x.args))
	default:
		res, err := pyemitpolicy.TryEmitPyExprNode(want, 255, "", "", 0, false, false, false)
		return e.node(res, err)
	}
}

func (e *py2Emitter) cond(c *cond) string {
	if e.err != nil {
		return ""
	}
	if c == nil {
		e.err = fmt.Errorf("missing condition")
		return ""
	}
	switch c.kind {
	case condCmp:
		w := uint8(1)
		if c.op == "==" || c.op == "!=" {
			w = 0
		}
		res, err := pyemitpolicy.TryEmitPyCondNode(0, c.op)
		return e.node(res, err, e.expr(w, c.left), e.expr(w, c.right))
	case condBetween:
		res, err := pyemitpolicy.TryEmitPyCondNode(1, "")
		return e.node(res, err, e.expr(1, c.lo), e.expr(1, c.left), e.expr(1, c.hi))
	case condSet:
		tupV, fsV := e.setVars(c.setName)
		res, err := pyemitpolicy.TryEmitPyCondNode(2, c.op)
		return e.node(res, err, e.expr(2, c.left), tupV, fsV)
	case condEmpty:
		res, err := pyemitpolicy.TryEmitPyCondNode(3, "")
		return e.node(res, err, e.expr(0, c.left))
	case condNot:
		res, err := pyemitpolicy.TryEmitPyCondNode(4, "")
		return e.node(res, err, e.cond(c.a))
	case condAnd, condOr:
		k := uint8(5)
		if c.kind == condOr {
			k = 6
		}
		res, err := pyemitpolicy.TryEmitPyCondNode(k, "")
		return e.node(res, err, e.cond(c.a), e.cond(c.b))
	default:
		res, err := pyemitpolicy.TryEmitPyCondNode(255, "")
		return e.node(res, err)
	}
}

func (e *py2Emitter) matchRowCond(colVars []string, cells []matchCell) string {
	var active []string
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		var kind uint8
		var a1, a2 string
		switch cell.kind {
		case cellEmpty:
			kind = 1
		case cellCmp:
			kind = 2
			w := uint8(1)
			if cell.op == "==" || cell.op == "!=" {
				w = 0
			}
			a1 = e.expr(w, cell.right)
		case cellBetween:
			kind, a1, a2 = 3, e.expr(1, cell.lo), e.expr(1, cell.hi)
		case cellSet:
			kind = 4
			a1, a2 = e.setVars(cell.setName)
		}
		var buf bytes.Buffer
		e.to(&buf, "", colVars[i], a1, a2)(pyemitpolicy.TryEmitPyMatchCell(kind, cell.op, cell.neg))
		active = append(active, buf.String())
	}
	if len(active) == 0 {
		return "True"
	}
	return strings.Join(active, " and ")
}

func (e *py2Emitter) condOrLegacy(ins *instruction) string {
	if ins.cond != nil {
		return e.cond(ins.cond)
	}
	return fmt.Sprintf("(v_%s %s v_%s)", e.ident(ins.left), ins.test, e.ident(ins.right))
}

func (e *py2Emitter) emitRefrainDefs() error {
	for _, name := range e.refOrder {
		r := e.refrains[name]
		e.put("", e.ident(r.name))(pyemitpolicy.TryEmitPyRefrainSection(0, r.recursive, false, int64(r.depth)))
		for i, p := range r.params {
			e.put("", e.ident(p))(pyemitpolicy.TryEmitPyRefrainSection(1, r.recursive, i > 0, int64(r.depth)))
		}
		e.put("")(pyemitpolicy.TryEmitPyRefrainSection(2, r.recursive, len(r.params) > 0, int64(r.depth)))
		if err := e.emitSeq(r.body, "    "); err != nil {
			return err
		}
		e.out.WriteString("    return _last\n\n\n")
	}
	return e.err
}

func (e *py2Emitter) emitRouteAdapter() error {
	if len(e.units) == 0 {
		return nil
	}
	u := e.units[0]
	if u.directRoute != "" {
		return fmt.Errorf("-route-adapter cannot be combined with -route")
	}
	for _, sym := range map[string][]string{
		"wsgi": {"make_wsgi_app", "wsgi_app"},
		"asgi": {"make_asgi_app", "asgi_app"},
		"http": {"make_http_handler", "FariHTTPRequestHandler"},
	}[e.opt.RouteAdapter] {
		e.addExport(sym)
	}
	if len(u.namedInputs) == 0 {
		e.put("")(pyemitpolicy.TryEmitPyQuerySection(0, 0))
	} else {
		e.put("", u.clsPrefix, u.fnName)(pyemitpolicy.TryEmitPyQuerySection(1, 0))
		snakes := make([]string, len(u.namedInputs))
		for i, ni := range u.namedInputs {
			snakes[i] = e.snake(ni.name)
			e.put("", snakes[i])(pyemitpolicy.TryEmitPyQuerySection(2, 0))
		}
		e.put("")(pyemitpolicy.TryEmitPyQuerySection(3, 0))
		for i, ni := range u.namedInputs {
			e.put("", ni.name, snakes[i])(pyemitpolicy.TryEmitPyQuerySection(4, uint8(ni.form)))
		}
		e.put("", u.clsPrefix)(pyemitpolicy.TryEmitPyQuerySection(5, 0))
	}
	e.put("", u.fnName)(pyemitpolicy.TryEmitPyRouteAdapterBody(e.opt.RouteAdapter))
	return e.err
}

func (e *py2Emitter) emitExports() {
	e.put("")(pyemitpolicy.TryEmitPyExportSection(0))
	for _, sym := range e.exports {
		e.put("", sym)(pyemitpolicy.TryEmitPyExportSection(1))
	}
	e.put("")(pyemitpolicy.TryEmitPyExportSection(2))
}

func (e *py2Emitter) emitStubs() {
	e.to(&e.stubs, "", e.shaHex)(pyemitpolicy.TryEmitPyStubsFrame(0, int32(e.c.version), e.opt.Package != "", e.opt.RouteAdapter))
	asyncFlag := uint8(0)
	if e.opt.Async {
		asyncFlag = 1
	}
	for _, u := range e.units {
		e.emitUnitTypes(&e.stubs, u, true)
		hasDirect := u.directRoute != ""
		e.to(&e.stubs, "", u.fnName, u.clsPrefix, "")(pyemitpolicy.TryEmitPyUnitSection(6, asyncFlag, 0, len(u.namedInputs) > 0, hasDirect, hasDirect && u.boolRoutes[u.directRoute], true))
	}
	e.to(&e.stubs, "")(pyemitpolicy.TryEmitPyStubsFrame(1, int32(e.c.version), e.opt.Package != "", e.opt.RouteAdapter))
}
