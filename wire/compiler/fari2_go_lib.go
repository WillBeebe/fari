// Fari 2 route validation, multi-decision wrappers, and stdlib-only Go library emission.

package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/goemitpolicy"
	"github.com/WillBeebe/fari/wire/limits"
)

// ---------- Go Library Compilation ----------

type routeField struct {
	path, varName, field string
	isBool               bool
}

var reservedResultFields = map[string]bool{
	"Last": true, "Routes": true, "Ruling": true,
	"Value": true, "Reason": true, "Recourse": true, "SourceSHA256": true,
}

func parseSingleSegRoute(path string) (string, bool) {
	r, err := goemitpolicy.TryParseSingleSegRoute(path)
	if err != nil || !r.Ok {
		return "", false
	}
	return path[r.Start:], true
}

func collectRoutesFari2(ir []*instruction, routes map[string]string, paths *[]string, boolRoutes, nonBoolRoutes map[string]bool) {
	for _, i := range ir {
		if i.op == "serve" {
			if routes[i.name] == "" {
				routes[i.name] = "route" + strconv.Itoa(len(*paths))
				*paths = append(*paths, i.name)
			}
			if i.expr != nil && i.expr.vkind == kindBool {
				boolRoutes[i.name] = true
			} else {
				nonBoolRoutes[i.name] = true
			}
		}
		for _, row := range i.matchRows {
			if row.stmt != nil {
				collectRoutesFari2([]*instruction{row.stmt}, routes, paths, boolRoutes, nonBoolRoutes)
			}
			if len(row.body) > 0 {
				collectRoutesFari2(row.body, routes, paths, boolRoutes, nonBoolRoutes)
			}
		}
	}
}

func collectAndCheckRoutes(ir []*instruction) (routes map[string]string, paths []string, boolRoutes map[string]bool, err error) {
	routes = make(map[string]string)
	boolRoutes = make(map[string]bool)
	nonBoolRoutes := make(map[string]bool)
	collectRoutesFari2(ir, routes, &paths, boolRoutes, nonBoolRoutes)
	for _, path := range paths {
		if boolRoutes[path] && nonBoolRoutes[path] {
			return nil, nil, nil, fmt.Errorf("route %q mixes boolean and non-boolean values", path)
		}
	}
	return routes, paths, boolRoutes, nil
}

func compileGoLibraryFari2(src []byte, c *compiler, opt GoLibraryOptions) ([]byte, error) {
	decisions, err := extractDecisions(c.ir)
	if err != nil {
		return nil, err
	}
	if len(decisions) > 0 {
		return compileGoLibraryDecisions(src, c, decisions, opt)
	}
	g := c.newGoEmitter("fari_" + opt.Function + "_")
	rc := newRefCollector(g, false)
	collectSpecsForUnit(rc, c.namedInputs, c.ir)
	g.refMap = rc.refMap
	if err := emitGoLibraryUnit(g, opt.Function, opt.Route, c.defaults, c.namedInputs, c.ir); err != nil {
		return nil, err
	}
	var helpers bytes.Buffer
	if err := emitRefrains(g, &helpers, rc.refList); err != nil {
		return nil, err
	}
	if err := g.writeHelpers(&helpers); err != nil {
		return nil, err
	}
	return formatGoLibraryFari2(src, c.version, opt.Package, g.imports(), g.Bytes(), helpers.Bytes())
}

func compileGoLibraryDecisions(src []byte, c *compiler, decisions []*decisionDecl, opt GoLibraryOptions) ([]byte, error) {
	if opt.Route != "" {
		return nil, fmt.Errorf("-route cannot be used with a file containing decision blocks")
	}
	goNames, err := resolveDecisionGoNames(decisions, opt.Function)
	if err != nil {
		return nil, err
	}

	sharedPrefix := "fari_" + goNames[0] + "_"
	sharedG := c.newGoEmitter(sharedPrefix)
	sharedSets := make(map[string]bool, len(c.sets))
	for k := range c.sets {
		sharedSets[k] = true
	}

	rc := newRefCollector(sharedG, false)
	for _, d := range decisions {
		collectSpecsForUnit(rc, d.namedInputs, d.body)
	}
	sharedG.refMap = rc.refMap

	dedup := map[string]*localSetSlot{}
	var slots []*localSetSlot
	dgs := make([]*tier1Go, len(decisions))
	var bodies bytes.Buffer
	sourceSHA := sha256.Sum256(src)
	for idx, d := range decisions {
		dg := newDecisionEmitter(sharedPrefix, idx, c.sets, d, dedup, &slots, sharedG.ensureSetMemo())
		dg.version = sharedG.version
		dg.tracePkg = sharedG.tracePkg
		dg.shareHoist(sharedG)
		dg.refMap = rc.refMap
		dg.tmp = sharedG.tmp
		if err := emitGoLibraryUnit(dg, goNames[idx], "", d.defaults, d.namedInputs, d.body); err != nil {
			return nil, fmt.Errorf("decision %s: %w", d.name, err)
		}
		if idx > 0 {
			bodies.WriteByte('\n')
		}
		bodies.Write(dg.Bytes())
		// Bind replay metadata to the source used for code generation, even
		// when the .fari file is absent or has since changed on disk.
		fmt.Fprintf(&bodies, "\n// SourceSHA256 identifies the Fari source compiled into this decision.\nfunc (%sResult) SourceSHA256() string {\n\treturn \"%x\"\n}\n", goNames[idx], sourceSHA)
		sharedG.tmp = dg.tmp
		sharedG.mergeFrom(dg, sharedSets)
		dgs[idx] = dg
	}

	var helpers bytes.Buffer
	if err := writeDedupLocalSets(&helpers, dgs, decisions, slots); err != nil {
		return nil, err
	}
	if err := emitRefrains(sharedG, &helpers, rc.refList); err != nil {
		return nil, err
	}
	if err := sharedG.writeHelpers(&helpers); err != nil {
		return nil, err
	}
	return formatGoLibraryFari2(src, c.version, opt.Package, sharedG.imports(), bodies.Bytes(), helpers.Bytes())
}

func formatGoLibraryFari2(src []byte, version int, pkg string, imps []string, body, helpers []byte) ([]byte, error) {
	sum := sha256.Sum256(src)
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], sum[:])

	parts, err := goemitpolicy.TryEmitGoLibFileHead(int64(version), string(hexBuf[:]), pkg, imps)
	if err != nil {
		return nil, fmt.Errorf("emit go library header: %w", err)
	}
	var out bytes.Buffer
	out.Grow(len(body) + len(helpers) + 256)
	writeGoParts(&out, parts, "")
	out.Write(body)
	out.Write(helpers)
	return out.Bytes(), nil
}

func hasCompletedSend(ir []*instruction) (bool, error) {
	sum, err := analyzeRefrainIR(ir, 1, 0)
	if err != nil {
		return false, err
	}
	return sum.HasCompletedSend, nil
}

// isSendLastDead reports whether a completed send at seq[idx] is guaranteed to be
// overwritten by a subsequent unconditional completed send in the same block.
func isSendLastDead(seq []*instruction, idx int, inLoop bool) bool {
	if len(seq) > 4096 {
		return false
	}
	dops := make([]goemitpolicy.GoDeadOp, len(seq))
	for k, ins := range seq {
		dops[k] = goemitpolicy.GoDeadOp{Op: ins.op, Kind: ins.kind}
	}
	dead, err := goemitpolicy.TryIsSendLastDead(dops, uint64(idx))
	return err == nil && dead
}

func emitGoLibraryUnit(g *tier1Go, fnName, route string, defaults []uint16, namedInputs []namedInput, ir []*instruction) error {
	routes, paths, boolRoutes, err := collectAndCheckRoutes(ir)
	if err != nil {
		return err
	}
	if route != "" && routes[route] == "" {
		return fmt.Errorf("no serve instruction for route %q", route)
	}
	rulingBool, err := checkRulingBool(ir)
	if err != nil {
		return err
	}
	var fields []routeField
	seenFields := make(map[string]string)
	fieldByPath := make(map[string]string)
	for _, path := range paths {
		seg, ok := parseSingleSegRoute(path)
		if !ok {
			continue
		}
		field := snakeToPascal(seg)
		if reservedResultFields[field] {
			return fmt.Errorf("route %q collides with reserved result field %q", path, field)
		}
		if prev, ok := seenFields[field]; ok {
			return fmt.Errorf("route %q collides with %q on result field %q", path, prev, field)
		}
		seenFields[field] = path
		fieldByPath[path] = field
		fields = append(fields, routeField{path: path, varName: routes[path], field: field, isBool: boolRoutes[path]})
	}
	hasRuling, hasRecourse, hasTier2Ctrl, err := scanTier2Features(ir)
	if err != nil {
		return err
	}
	direct := route != "" && returnsRoute(ir, route) && !hasTier2Ctrl

	resultType := "string"
	zero := `""`
	if route == "" {
		resultType = fnName + "Result"
		zero = resultType + "{}"
	} else if boolRoutes[route] {
		resultType = "bool"
		zero = "false"
	}
	g.zero = zero
	g.rulingBool = rulingBool

	var emitErr error
	emitSec := func(stage uint8) {
		if emitErr != nil {
			return
		}
		parts, err := goemitpolicy.TryEmitGoLibStructSection(stage, int64(g.version), fnName, resultType, uint64(len(namedInputs)))
		if err != nil {
			emitErr = fmt.Errorf("emit go library struct section %d: %w", stage, err)
			return
		}
		writeGoParts(&g.Buffer, parts, "")
	}
	emitAligned := func(kind uint8, keys, vals []string) {
		maxK := 0
		for _, k := range keys {
			maxK = max(maxK, len(k))
		}
		for i, k := range keys {
			if emitErr != nil {
				return
			}
			parts, err := goemitpolicy.TryEmitGoLibStructField(kind, uint64(maxK-len(k)+1), k)
			if err != nil {
				emitErr = fmt.Errorf("emit go library field %q: %w", k, err)
				return
			}
			writeGoParts(&g.Buffer, parts, "", vals[i])
		}
	}
	if len(namedInputs) > 0 {
		inKeys, inTypes := make([]string, len(namedInputs)), make([]string, len(namedInputs))
		defKeys, defVals := make([]string, len(namedInputs)), make([]string, len(namedInputs))
		for i, ni := range namedInputs {
			inKeys[i], defKeys[i] = ni.field, ni.field+":"
			switch ni.form {
			case inputGlyph:
				inTypes[i], defVals[i] = "[]uint16", "[]uint16{"+formatNumbers(ni.tokens)+"}"
			case inputNum:
				inTypes[i], defVals[i] = "uint64", strconv.FormatUint(ni.numDefault, 10)
			case inputString:
				inTypes[i], defVals[i] = "string", strconv.Quote(ni.strDefault)
			case inputBool:
				inTypes[i], defVals[i] = "bool", strconv.FormatBool(ni.boolDefault)
			}
		}
		emitSec(0)
		emitAligned(0, inKeys, inTypes)
		emitSec(1)
		emitAligned(1, defKeys, defVals)
		emitSec(2)
	}
	if route == "" {
		resKeys, resVals := make([]string, 0, len(fields)+6), make([]string, 0, len(fields)+6)
		for _, rf := range fields {
			rt := "string"
			if rf.isBool {
				rt = "bool"
			}
			resKeys, resVals = append(resKeys, rf.field), append(resVals, rt)
		}
		valType := "string"
		if rulingBool {
			valType = "bool"
		}
		for _, extra := range [][2]string{{"Last", "[]uint16"}, {"Routes", "map[string]string"}, {"Ruling", "string"}, {"Value", valType}, {"Reason", "string"}, {"Recourse", "[]string"}} {
			resKeys, resVals = append(resKeys, extra[0]), append(resVals, extra[1])
		}
		emitSec(3)
		emitAligned(0, resKeys, resVals)
		emitSec(4)
	}
	emitSec(5)
	if emitErr != nil {
		return emitErr
	}
	g.indent++

	varVars := map[string]string{}
	constVals := map[string]*expr{}
	maxGlyph := g.maxGlyph()
	maxGlyphStr := strconv.Itoa(maxGlyph)
	retZero := g.zero + ", "
	if g.zero == "" {
		retZero = ""
	}
	if len(namedInputs) > 0 {
		if direct && boolRoutes[route] && g.emitScalarBoolMatch(namedInputs, ir) {
			g.close()
			return nil
		}
		for _, ni := range namedInputs {
			switch ni.form {
			case inputGlyph:
				vn := g.fresh("in_" + ni.name)
				varVars[ni.name] = vn
				g.varReps[vn] = repSlice
				g.needErrors = true
				defExpr := "[]uint16{}"
				if len(ni.tokens) > 0 {
					defExpr = g.hoistDefaultSlice(ni.tokens)
				}
				parts, err := goemitpolicy.TryEmitGoLibInputCheck(0, uint64(limits.V1.InputSymbols), uint64(maxGlyph), false)
				if err != nil {
					return err
				}
				g.writeParts(parts, vn, ni.field, defExpr, ni.name, g.fresh("sym"), retZero, fmt.Sprintf("input %s exceeds %d symbols", ni.name, limits.V1.InputSymbols), "input "+ni.name+" symbol outside 00-"+maxGlyphStr)
			case inputNum:
				fnRef := "in." + ni.field
				varVars[ni.name], g.varReps[fnRef] = fnRef, repUint64
			case inputString:
				g.needValidateText, g.needErrors = true, true
				parts, err := goemitpolicy.TryEmitGoLibInputCheck(1, 0, 0, false)
				if err != nil {
					return err
				}
				g.writeParts(parts, g.fresh("ie"), g.h("validateText"), ni.field, "input "+ni.name+": ", retZero)
				fnRef := "in." + ni.field
				varVars[ni.name], g.varReps[fnRef] = fnRef, repString
			case inputBool:
				fnRef := "in." + ni.field
				varVars[ni.name], g.varReps[fnRef] = fnRef, repBool
			}
		}
	} else {
		varVars["input"] = "input"
		g.needErrors = true
		defExpr := ""
		if defaults != nil {
			defExpr = g.hoistDefaultSlice(defaults)
		}
		parts, err := goemitpolicy.TryEmitGoLibInputCheck(2, uint64(limits.V1.InputSymbols), uint64(maxGlyph), defaults == nil)
		if err != nil {
			return err
		}
		g.writeParts(parts, defExpr, retZero, fmt.Sprintf("expected 1 to %d input symbols", limits.V1.InputSymbols), "input symbol outside 00-"+maxGlyphStr)
	}

	if !direct {
		for _, path := range paths {
			g.ln("var ", routes[path], " string")
		}
	}
	sent, err := hasCompletedSend(ir)
	if err != nil {
		return err
	}
	trackLast := route == "" && sent
	lastMayAlias := false
	var freshSliceVars map[string]bool
	markFresh := func(name string) {
		if !trackLast {
			return
		}
		if freshSliceVars == nil {
			freshSliceVars = map[string]bool{}
		}
		freshSliceVars[name] = true
	}
	if trackLast {
		g.ln("var last []uint16")
	}
	g.emitTier2ResultVars(hasRuling, hasRecourse)

	streams := make(map[string][]string)
	sendLitText := make(map[string]string)
	sc := &stmtCtx{
		g:         g,
		varVars:   varVars,
		constVals: constVals,
	}
	updateLastAlias := func(curIR []*instruction, mayAlias bool) {
		if mayAlias {
			lastMayAlias = true
		} else if len(sc.foldStack) == 0 && len(g.catchStack) == 0 && len(curIR) > 0 && len(ir) > 0 && &curIR[0] == &ir[0] {
			lastMayAlias = false
		}
	}
	sc.emitExtra = func(i *instruction, curIR []*instruction, idx int) (bool, error) {
		switch i.op {
		case "send":
			isStream := i.kind == "part" || i.kind == "cancel" || i.kind == "end"
			setLast := func(curIR []*instruction, expr string, mayAlias bool) {
				if trackLast && (curIR == nil || !isSendLastDead(curIR, idx, hasActiveLoop(sc.loopStack))) {
					updateLastAlias(curIR, mayAlias)
					g.ln("last = ", expr)
				}
			}
			checkEmpty := func(needCheck bool, srcCode string, srcRep goRep) {
				if needCheck && (srcRep == repString || srcRep == repSlice) {
					g.open("if len(", srcCode, ") == 0")
					g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
					g.close()
				}
			}
			needNonEmpty := i.kind == "say" || i.kind == "teach" || i.kind == "clarify"
			if !isStream && i.copyName != "" {
				if cv := sc.constVals[i.copyName]; cv != nil {
					if needNonEmpty {
						if k, empty := isLitEmpty(cv); k && empty {
							g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
							return true, nil
						}
					}
					sc.constVals[i.name] = cv
					setLast(curIR, g.exprSliceLiteral(cv, sc.lookup), cv.kind == exprIdent && !freshSliceVars[sc.lookup(cv.name)])
					return true, nil
				}
				srcCode := sc.lookup(i.copyName)
				srcRep := g.varRep(srcCode)
				checkEmpty(needNonEmpty, srcCode, srcRep)
				delete(sc.constVals, i.name)
				wv := g.fresh("w_" + i.name)
				g.varReps[wv] = srcRep
				if srcRep == repSlice && freshSliceVars[srcCode] {
					markFresh(wv)
				}
				g.ln(wv, " := ", srcCode)
				g.ln("_ = ", wv)
				sc.varVars[i.name] = wv
				if trackLast {
					if srcRep == repSlice {
						setLast(curIR, wv, !freshSliceVars[srcCode])
					} else {
						setLast(curIR, g.boxVal(goVal{wv, srcRep}), false)
					}
				}
				return true, nil
			}
			if !isStream && i.copyName == "" {
				delete(sc.constVals, i.name)
				if ascii, ok := decodePrintableASCIITokens(i.tokens); ok {
					sendLitText[i.name] = ascii
				}
				wv := g.fresh("w_" + i.name)
				g.varReps[wv] = repSlice
				markFresh(wv)
				tokExpr := "[]uint16{}"
				if len(i.tokens) > 0 {
					tokExpr = "[]uint16{" + formatNumbers(i.tokens) + "}"
				}
				g.ln(wv, " := ", tokExpr)
				g.ln("_ = ", wv)
				sc.varVars[i.name] = wv
				setLast(curIR, wv, false)
				return true, nil
			}
			// Stream send (part / cancel / end).
			var wv string
			if i.kind != "cancel" {
				exprStr := "[]uint16{}"
				if i.copyName != "" {
					if cv := sc.constVals[i.copyName]; cv != nil {
						if i.kind == "part" {
							if k, empty := isLitEmpty(cv); k && empty {
								g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
								return true, nil
							}
						}
						exprStr = g.exprSliceLiteral(cv, sc.lookup)
					} else {
						srcCode := sc.lookup(i.copyName)
						srcRep := g.varRep(srcCode)
						checkEmpty(i.kind == "part", srcCode, srcRep)
						exprStr = g.boxVal(goVal{srcCode, srcRep})
					}
				} else if len(i.tokens) > 0 {
					exprStr = "[]uint16{" + formatNumbers(i.tokens) + "}"
				}
				wv = g.fresh("w_" + i.name)
				g.varReps[wv] = repSlice
				g.ln(wv, " := ", exprStr)
				g.ln("_ = ", wv)
			}
			switch i.kind {
			case "part":
				streams[i.who] = append(streams[i.who], wv)
			case "cancel":
				delete(streams, i.who)
			case "end":
				parts := append(streams[i.who], wv)
				delete(streams, i.who)
				g.needSlices = true
				av := g.fresh("asm_" + i.name)
				g.varReps[av] = repSlice
				markFresh(av)
				g.ln(av, " := slices.Concat(", strings.Join(parts, ", "), ")")
				g.ln("_ = ", av)
				delete(sc.constVals, i.name)
				sc.varVars[i.name] = av
				setLast(curIR, av, false)
			}
			return true, nil

		case "if":
			if i.threshold != "" {
				return false, i.err("Go libraries cannot read persistent memory")
			}
			return false, nil

		case "serve":
			if i.cond != nil {
				fc, known, val := g.foldCond(i.cond, sc.constVals, sc.lookup)
				if known {
					if val {
						return true, nil
					}
				} else {
					uc := g.traceTest(i.num, g.emitCondExpr(fc, sc.lookup))
					g.openIf(negateBoolExpr(uc))
					defer g.close()
				}
			}
			rvar := routes[i.name]
			if !direct {
				g.emitLibServe(0, false, true, rvar, "line "+strconv.Itoa(i.num)+": duplicate route "+i.name)
			}
			if i.expr != nil && i.expr.vkind == kindBool {
				var bv string
				if cv := sc.constVals[i.copyName]; cv != nil && cv.kind == exprLit && cv.isBool {
					bv = strconv.FormatBool(cv.boolVal)
				} else if wv := sc.lookup(i.copyName); g.varRep(wv) == repBool {
					bv = wv
				} else {
					g.needDecBool = true
					bv = g.fresh("rb")
					g.emitLibServe(1, false, true, bv, g.fresh("re"), g.h("decodeBool"), g.boxVal(goVal{wv, g.varRep(wv)}), "line "+strconv.Itoa(i.num)+": expected boolean at "+i.name)
				}
				if !direct && (bv == "true" || bv == "false") {
					g.ln(rvar, " = ", strconv.Quote(bv))
				} else {
					g.emitLibServe(2, direct, false, rvar, bv)
				}
				return true, nil
			}
			// Text serve.
			if cv := sc.constVals[i.copyName]; cv != nil && cv.kind == exprLit && cv.isStr {
				if cv.strVal == "" {
					g.emitFailMsg("line " + strconv.Itoa(i.num) + ": serve requires nonempty payload at " + i.name)
				} else if direct {
					g.ln("return ", strconv.Quote(cv.strVal), ", nil")
				} else {
					g.ln(rvar, " = ", strconv.Quote(cv.strVal))
				}
				return true, nil
			}
			if litText, ok := sendLitText[i.copyName]; ok && litText != "" {
				if direct {
					g.ln("return ", strconv.Quote(litText), ", nil")
				} else {
					g.ln(rvar, " = ", strconv.Quote(litText))
				}
				return true, nil
			}
			var wv string
			var wRep goRep
			if cv := sc.constVals[i.copyName]; cv != nil {
				wv, wRep = g.exprSliceLiteral(cv, sc.lookup), repSlice
			} else {
				wv = sc.lookup(i.copyName)
				wRep = g.varRep(wv)
			}
			emptyMsg := "line " + strconv.Itoa(i.num) + ": serve requires nonempty payload at " + i.name
			if wRep == repString {
				g.emitLibServe(3, direct, true, rvar, wv, emptyMsg)
				return true, nil
			}
			g.needDecText = true
			g.emitLibServe(4, direct, true, rvar, g.boxVal(goVal{wv, wRep}), emptyMsg, g.fresh("rt"), g.fresh("re"), g.h("decodeText"), "line "+strconv.Itoa(i.num)+": expected printable ASCII at "+i.name)
			return true, nil
		}
		if i.op == "memory" || i.op == "recent" || i.op == "remember" {
			return false, i.err("Go libraries require stateless streams, unsupported operation %q", i.op)
		}
		return false, nil
	}

	if err := sc.emitSeq(ir); err != nil {
		return err
	}

	if route == "" {
		var inits []string
		if trackLast {
			if lastMayAlias {
				g.needSlices = true
				inits = append(inits, "Last: slices.Clone(last)")
			} else {
				inits = append(inits, "Last: last")
			}
		}
		if hasRuling {
			inits = append(inits, "Ruling: fariRuling", "Value: fariRulingVal", "Reason: fariRulingReason")
		}
		if hasRecourse {
			inits = append(inits, "Recourse: fariRecourse")
		}
		writePartsErr := func(parts []goemitpolicy.GoPart, err error) {
			if emitErr == nil {
				if err != nil {
					emitErr = err
				} else {
					writeGoParts(&g.Buffer, parts, "")
				}
			}
		}
		writePartsErr(goemitpolicy.TryEmitGoLibEpilogueHead(resultType, inits, len(paths) > 0))
		if len(paths) > 0 {
			for _, path := range paths {
				field, hasField := fieldByPath[path]
				writePartsErr(goemitpolicy.TryEmitGoLibEpilogueRoute(goemitpolicy.GoLibRouteField{
					Path: path, VarName: routes[path], Field: field, HasField: hasField, IsBool: boolRoutes[path],
				}, uint64(len(paths))))
			}
			writePartsErr(goemitpolicy.TryEmitGoLibEpilogueTail())
		}
		if emitErr != nil {
			return fmt.Errorf("emit go library epilogue: %w", emitErr)
		}
	} else if !direct {
		g.emitLibServe(5, boolRoutes[route], true, routes[route], "missing route "+route)
	}
	g.close()
	return nil
}
