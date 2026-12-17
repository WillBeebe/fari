// Fari 2 route validation, multi-decision wrappers, and stdlib-only Go library emission.

package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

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
	if len(path) < 2 || path[0] != '/' {
		return "", false
	}
	c0 := path[1]
	if c0 < 'a' || c0 > 'z' {
		return "", false
	}
	for i := 2; i < len(path); i++ {
		c := path[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return "", false
		}
	}
	return path[1:], true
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
	g.writeHelpers(&helpers)
	return formatGoLibraryFari2(src, c.version, opt.Package, g.imports(), g.Bytes(), helpers.Bytes()), nil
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
	writeDedupLocalSets(&helpers, dgs, decisions, slots)
	if err := emitRefrains(sharedG, &helpers, rc.refList); err != nil {
		return nil, err
	}
	sharedG.writeHelpers(&helpers)
	return formatGoLibraryFari2(src, c.version, opt.Package, sharedG.imports(), bodies.Bytes(), helpers.Bytes()), nil
}

func formatGoLibraryFari2(src []byte, version int, pkg string, imps []string, body, helpers []byte) []byte {
	sum := sha256.Sum256(src)
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], sum[:])

	var out bytes.Buffer
	out.Grow(len(body) + len(helpers) + 256)
	fmt.Fprintf(&out, "// Code generated by faric from Fari source %d. DO NOT EDIT.\n// Source SHA256: ", version)
	out.Write(hexBuf[:])
	out.WriteString("\n\npackage ")
	out.WriteString(pkg)
	out.WriteString("\n\n")
	if len(imps) == 1 {
		out.WriteString("import ")
		quoteBuf(&out, imps[0])
		out.WriteString("\n\n")
	} else if len(imps) > 1 {
		out.WriteString("import (\n")
		for _, imp := range imps {
			out.WriteByte('\t')
			quoteBuf(&out, imp)
			out.WriteByte('\n')
		}
		out.WriteString(")\n\n")
	}
	out.Write(body)
	out.Write(helpers)
	return out.Bytes()
}

func hasCompletedSend(ir []*instruction) bool {
	for _, ins := range ir {
		if ins.op == "send" && ins.kind != "part" && ins.kind != "cancel" {
			return true
		}
		for _, row := range ins.matchRows {
			if row.stmt != nil && hasCompletedSend([]*instruction{row.stmt}) {
				return true
			}
			if len(row.body) > 0 && hasCompletedSend(row.body) {
				return true
			}
		}
	}
	return false
}

// isSendLastDead reports whether a completed send at seq[idx] is guaranteed to be
// overwritten by a subsequent unconditional completed send in the same block.
func isSendLastDead(seq []*instruction, idx int, inLoop bool) bool {
	depth := 0
	for k := idx + 1; k < len(seq); k++ {
		ins := seq[k]
		switch ins.op {
		case "if", "repeat", "recent":
			depth++
		case "else":
			if depth == 0 {
				return false
			}
		case "end":
			if depth == 0 {
				return false
			}
			depth--
		case "break", "fail", "expect", "match_stmt", "recourse_tail", "encore":
			if depth == 0 {
				return false
			}
		case "send":
			if depth == 0 && ins.kind != "part" && ins.kind != "cancel" {
				return true
			}
		}
	}
	return false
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
	hasRuling, hasRecourse, hasTier2Ctrl := scanTier2Features(ir)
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

	if len(namedInputs) > 0 {
		inKeys := make([]string, len(namedInputs))
		inTypes := make([]string, len(namedInputs))
		defKeys := make([]string, len(namedInputs))
		defVals := make([]string, len(namedInputs))
		for i, ni := range namedInputs {
			inKeys[i] = ni.field
			defKeys[i] = ni.field + ":"
			switch ni.form {
			case inputGlyph:
				inTypes[i] = "[]uint16"
				defVals[i] = "[]uint16{" + formatNumbers(ni.tokens) + "}"
			case inputNum:
				inTypes[i] = "uint64"
				defVals[i] = strconv.FormatUint(ni.numDefault, 10)
			case inputString:
				inTypes[i] = "string"
				defVals[i] = strconv.Quote(ni.strDefault)
			case inputBool:
				inTypes[i] = "bool"
				defVals[i] = strconv.FormatBool(ni.boolDefault)
			}
		}
		g.open("type ", fnName, "Input struct")
		writeAlignedPairs(&g.Buffer, "\t", inKeys, inTypes, "", true)
		g.close()
		g.WriteByte('\n')
		g.open("func Default", fnName, "Input() ", fnName, "Input")
		g.openNoSpace("return ", fnName, "Input")
		writeAlignedPairs(&g.Buffer, "\t\t", defKeys, defVals, ",", true)
		g.close()
		g.close()
		g.WriteByte('\n')
	}

	if route == "" {
		resKeys := make([]string, 0, len(fields)+6)
		resTypes := make([]string, 0, len(fields)+6)
		for _, rf := range fields {
			resKeys = append(resKeys, rf.field)
			if rf.isBool {
				resTypes = append(resTypes, "bool")
			} else {
				resTypes = append(resTypes, "string")
			}
		}
		valType := "string"
		if rulingBool {
			valType = "bool"
		}
		resKeys = append(resKeys, "Last", "Routes", "Ruling", "Value", "Reason", "Recourse")
		resTypes = append(resTypes, "[]uint16", "map[string]string", "string", valType, "string", "[]string")
		g.open("type ", resultType, " struct")
		writeAlignedPairs(&g.Buffer, "\t", resKeys, resTypes, "", true)
		g.close()
		g.WriteByte('\n')
	}

	varVars := map[string]string{}
	constVals := map[string]*expr{}
	maxGlyphStr := strconv.Itoa(g.maxGlyph())
	if len(namedInputs) > 0 {
		g.ln("// ", fnName, " evaluates a Fari ", strconv.Itoa(g.version), " program locally.")
		g.open("func ", fnName, "(in ", fnName, "Input) (", resultType, ", error)")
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
				g.ln(vn, " := in.", ni.field)
				g.open("if ", vn, " == nil")
				if len(ni.tokens) == 0 {
					g.ln(vn, " = []uint16{}")
				} else {
					g.ln(vn, " = ", g.hoistDefaultSlice(ni.tokens))
				}
				g.elseOpen()
				g.open("if len(", vn, ") > ", strconv.Itoa(limits.V1.InputSymbols))
				g.emitFailMsg("input " + ni.name + " exceeds " + strconv.Itoa(limits.V1.InputSymbols) + " symbols")
				g.close()
				sv := g.fresh("sym")
				g.open("for _, ", sv, " := range ", vn)
				g.open("if ", sv, " > ", maxGlyphStr)
				g.emitFailMsg("input " + ni.name + " symbol outside 00-" + maxGlyphStr)
				g.close()
				g.close()
				g.close()
				g.ln("_ = ", vn)
			case inputNum:
				fnRef := "in." + ni.field
				varVars[ni.name] = fnRef
				g.varReps[fnRef] = repUint64
			case inputString:
				g.needValidateText = true
				g.needErrors = true
				ev := g.fresh("ie")
				g.open("if ", ev, " := ", g.h("validateText"), "(in.", ni.field, "); ", ev, " != nil")
				g.emitRetErr("errors.New(" + strconv.Quote("input "+ni.name+": ") + " + " + ev + ".Error())")
				g.close()
				fnRef := "in." + ni.field
				varVars[ni.name] = fnRef
				g.varReps[fnRef] = repString
			case inputBool:
				fnRef := "in." + ni.field
				varVars[ni.name] = fnRef
				g.varReps[fnRef] = repBool
			}
		}
	} else {
		varVars["input"] = "input"
		g.ln("// ", fnName, " evaluates a Fari ", strconv.Itoa(g.version), " program locally. A nil input uses the source default.")
		g.open("func ", fnName, "(input []uint16) (", resultType, ", error)")
		if defaults == nil {
			g.open("if input != nil")
			g.emitFailMsg("program does not declare input")
			g.close()
		} else {
			g.open("if input == nil")
			g.ln("input = ", g.hoistDefaultSlice(defaults))
			g.elseOpen()
			g.open("if len(input) == 0 || len(input) > ", strconv.Itoa(limits.V1.InputSymbols))
			g.emitFailMsg("expected 1 to " + strconv.Itoa(limits.V1.InputSymbols) + " input symbols")
			g.close()
			g.open("for _, symbol := range input")
			g.open("if symbol > ", maxGlyphStr)
			g.emitFailMsg("input symbol outside 00-" + maxGlyphStr)
			g.close()
			g.close()
			g.close()
		}
	}

	if !direct {
		for _, path := range paths {
			g.ln("var ", routes[path], " string")
		}
	}
	trackLast := route == "" && hasCompletedSend(ir)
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
			if !isStream && i.copyName != "" {
				if cv := sc.constVals[i.copyName]; cv != nil {
					if i.kind == "say" || i.kind == "teach" || i.kind == "clarify" {
						if k, empty := isLitEmpty(cv); k && empty {
							g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
							return true, nil
						}
					}
					sc.constVals[i.name] = cv
					if trackLast && (curIR == nil || !isSendLastDead(curIR, idx, hasActiveLoop(sc.loopStack))) {
						updateLastAlias(curIR, cv.kind == exprIdent && !freshSliceVars[sc.lookup(cv.name)])
						g.ln("last = ", g.exprSliceLiteral(cv, sc.lookup))
					}
					return true, nil
				}
				srcCode := sc.lookup(i.copyName)
				srcRep := g.varRep(srcCode)
				if i.kind == "say" || i.kind == "teach" || i.kind == "clarify" {
					if srcRep == repString || srcRep == repSlice {
						g.open("if len(", srcCode, ") == 0")
						g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
						g.close()
					}
				}
				delete(sc.constVals, i.name)
				wv := g.fresh("w_" + i.name)
				g.varReps[wv] = srcRep
				if srcRep == repSlice && freshSliceVars[srcCode] {
					markFresh(wv)
				}
				g.ln(wv, " := ", srcCode)
				g.ln("_ = ", wv)
				sc.varVars[i.name] = wv
				if trackLast && (curIR == nil || !isSendLastDead(curIR, idx, hasActiveLoop(sc.loopStack))) {
					if srcRep == repSlice {
						updateLastAlias(curIR, !freshSliceVars[srcCode])
						g.ln("last = ", wv)
					} else {
						updateLastAlias(curIR, false)
						g.ln("last = ", g.boxVal(goVal{wv, srcRep}))
					}
				}
				return true, nil
			}
			if !isStream && i.copyName == "" {
				delete(sc.constVals, i.name)
				if ascii, ok := decodePrintableASCIITokens(i.tokens); ok {
					sendLitText[i.name] = ascii
				}
				// Wait: preserve exact slice expression for non-copied tokens.
				wv := g.fresh("w_" + i.name)
				g.varReps[wv] = repSlice
				markFresh(wv)
				var tokExpr string
				if len(i.tokens) == 0 {
					tokExpr = "[]uint16{}"
				} else {
					tokExpr = "[]uint16{" + formatNumbers(i.tokens) + "}"
				}
				g.ln(wv, " := ", tokExpr)
				g.ln("_ = ", wv)
				sc.varVars[i.name] = wv
				if trackLast && (curIR == nil || !isSendLastDead(curIR, idx, hasActiveLoop(sc.loopStack))) {
					updateLastAlias(curIR, false)
					g.ln("last = ", wv)
				}
				return true, nil
			}
			// Stream send (part / cancel / end).
			var wv string
			if i.kind != "cancel" {
				var exprStr string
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
						if i.kind == "part" && (srcRep == repString || srcRep == repSlice) {
							g.open("if len(", srcCode, ") == 0")
							g.emitFailFatal("line " + strconv.Itoa(i.num) + ": " + i.name + ": empty utterance")
							g.close()
						}
						exprStr = g.boxVal(goVal{srcCode, srcRep})
					}
				} else if len(i.tokens) == 0 {
					exprStr = "[]uint16{}"
				} else {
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
				return true, nil
			case "cancel":
				delete(streams, i.who)
				return true, nil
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
				if trackLast && (curIR == nil || !isSendLastDead(curIR, idx, hasActiveLoop(sc.loopStack))) {
					updateLastAlias(curIR, false)
					g.ln("last = ", av)
				}
				return true, nil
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
				g.open("if ", rvar, ` != ""`)
				g.emitFailMsg("line " + strconv.Itoa(i.num) + ": duplicate route " + i.name)
				g.close()
			}
			if i.expr != nil && i.expr.vkind == kindBool {
				var bv string
				if cv := sc.constVals[i.copyName]; cv != nil && cv.kind == exprLit && cv.isBool {
					bv = strconv.FormatBool(cv.boolVal)
				} else {
					wv := sc.lookup(i.copyName)
					if g.varRep(wv) == repBool {
						bv = wv
					} else {
						g.needDecBool = true
						bvar, ev := g.fresh("rb"), g.fresh("re")
						g.ln(bvar, ", ", ev, " := ", g.h("decodeBool"), "(", g.boxVal(goVal{wv, g.varRep(wv)}), ")")
						g.open("if ", ev, " != nil")
						g.emitFailMsg("line " + strconv.Itoa(i.num) + ": expected boolean at " + i.name)
						g.close()
						bv = bvar
					}
				}
				if direct {
					g.ln("return ", bv, ", nil")
				} else if bv == "true" {
					g.ln(rvar, ` = "true"`)
				} else if bv == "false" {
					g.ln(rvar, ` = "false"`)
				} else {
					g.open("if ", bv)
					g.ln(rvar, ` = "true"`)
					g.elseOpen()
					g.ln(rvar, ` = "false"`)
					g.close()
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
				wv = g.exprSliceLiteral(cv, sc.lookup)
				wRep = repSlice
			} else {
				wv = sc.lookup(i.copyName)
				wRep = g.varRep(wv)
			}
			if wRep == repString {
				g.open("if len(", wv, ") == 0")
				g.emitFailMsg("line " + strconv.Itoa(i.num) + ": serve requires nonempty payload at " + i.name)
				g.close()
				if direct {
					g.ln("return ", wv, ", nil")
				} else {
					g.ln(rvar, " = ", wv)
				}
				return true, nil
			}
			wSlice := g.boxVal(goVal{wv, wRep})
			g.needDecText = true
			g.open("if len(", wSlice, ") == 0")
			g.emitFailMsg("line " + strconv.Itoa(i.num) + ": serve requires nonempty payload at " + i.name)
			g.close()
			tv, ev := g.fresh("rt"), g.fresh("re")
			g.ln(tv, ", ", ev, " := ", g.h("decodeText"), "(", wSlice, ")")
			g.open("if ", ev, " != nil")
			g.emitFailMsg("line " + strconv.Itoa(i.num) + ": expected printable ASCII at " + i.name)
			g.close()
			if direct {
				g.ln("return ", tv, ", nil")
			} else {
				g.ln(rvar, " = ", tv)
			}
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
		if len(paths) == 0 {
			g.ln("return ", resultType, "{", strings.Join(inits, ", "), "}, nil")
		} else {
			g.ln("result := ", resultType, "{", strings.Join(inits, ", "), "}")
			pathCap := strconv.Itoa(len(paths))
			for _, path := range paths {
				rvar := routes[path]
				g.open("if ", rvar, ` != ""`)
				g.open("if result.Routes == nil")
				g.ln("result.Routes = make(map[string]string, ", pathCap, ")")
				g.close()
				g.ln("result.Routes[", strconv.Quote(path), "] = ", rvar)
				if field, ok := fieldByPath[path]; ok {
					if boolRoutes[path] {
						g.ln("result.", field, " = ", rvar, ` == "true"`)
					} else {
						g.ln("result.", field, " = ", rvar)
					}
				}
				g.close()
			}
			g.ln("return result, nil")
		}
	} else if !direct {
		rvar := routes[route]
		g.open("if ", rvar, ` == ""`)
		g.emitFailMsg("missing route " + route)
		g.close()
		if boolRoutes[route] {
			g.ln("return ", rvar, ` == "true", nil`)
		} else {
			g.ln("return ", rvar, ", nil")
		}
	}
	g.close()
	return nil
}
