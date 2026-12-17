// Fari 2 top-level and block declarations: inputs, sets, decisions, recourse, encore, and scope guards.

package compiler

import (
	"maps"
	"math/bits"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/grammar"
)

func (c *compiler) parseInputs() error {
	seenFields := make(map[string]string, len(c.namedInputs))
	for _, prev := range c.namedInputs {
		seenFields[prev.field] = prev.name
	}
	for len(c.lines) > 0 {
		l := c.lines[0]
		if !isWordHead(l.text, "input") {
			break
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return err
		}
		if len(toks) == 1 {
			return l.err("expected input followed by default symbols")
		}
		if c.version == 1 {
			if len(toks) != 2 || toks[1].kind != tokGlyph {
				return l.err("expected input followed by default symbols")
			}
			tokens, err := c.parseGlyphs(toks[1].text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			c.names["input"] = value{count: c.lim.InputSymbols}
			c.defaults = tokens
			c.inputLine = l.num
			c.lines = c.lines[1:]
			break
		}
		// fari 2: either at most one legacy "input <glyphs>" or one or more named "input NAME DEFAULT".
		if toks[1].kind == tokGlyph {
			if len(c.namedInputs) > 0 {
				return l.err("cannot mix named input declarations with unnamed input")
			}
			if c.defaults != nil {
				return l.err("duplicate unnamed input declaration")
			}
			if len(toks) != 2 {
				return l.err("expected input followed by default symbols")
			}
			tokens, err := c.parseGlyphs(toks[1].text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			c.names["input"] = value{count: c.lim.InputSymbols}
			c.defaults = tokens
			c.inputLine = l.num
			c.lines = c.lines[1:]
			continue
		}
		if toks[1].kind != tokWord {
			return l.err("expected input NAME DEFAULT or input <glyphs>")
		}
		if c.defaults != nil {
			return l.err("cannot mix named input declarations with unnamed input")
		}
		name := toks[1].text
		if err := c.checkBindName(l, name); err != nil {
			return err
		}
		if len(toks) < 3 {
			return l.err("input %q requires a default literal", name)
		}
		if len(toks) > 3 {
			return l.err("unexpected trailing token %q in input %q", toks[3].text, name)
		}
		field := snakeToPascal(name)
		if prev, ok := seenFields[field]; ok {
			return l.err("input %q collides with %q on Go field %q", name, prev, field)
		}
		seenFields[field] = name
		ni := namedInput{line: l, name: name, field: field}
		switch def := toks[2]; def.kind {
		case tokGlyph:
			tokens, err := c.parseGlyphs(def.text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			ni.form, ni.vkind, ni.tokens = inputGlyph, kindUntagged, tokens
			c.names[name] = value{count: c.lim.InputSymbols, vkind: kindUntagged}
		case tokString:
			tokens, err := textSymbolsLimit(l, def.text, c.lim.LiteralBytes)
			if err != nil {
				return err
			}
			ni.form, ni.vkind, ni.tokens, ni.strDefault = inputString, kindText, tokens, def.text
			c.names[name] = value{count: c.lim.InputSymbols, vkind: kindText}
		case tokNum:
			vk, n, tokens, err := parseNumberOrUnit(l, def.text)
			if err != nil {
				return err
			}
			ni.form, ni.vkind, ni.tokens, ni.numDefault = inputNum, vk, tokens, n
			c.names[name] = value{count: 16, vkind: vk}
		case tokWord:
			if def.text != "true" && def.text != "false" {
				return l.err("input %q default must be a glyph, string, bool, or unsigned decimal literal", name)
			}
			bv := def.text == "true"
			ni.form, ni.vkind, ni.tokens, ni.boolDefault = inputBool, kindBool, boolTokenSlice(bv), bv
			c.names[name] = value{count: 1, vkind: kindBool}
		default:
			return l.err("input %q default must be a glyph, string, bool, or unsigned decimal literal", name)
		}
		c.namedInputs = append(c.namedInputs, ni)
		c.lines = c.lines[1:]
	}
	return nil
}

func (c *compiler) parseSets() error {
	allowRefrain := !inDecisionGuard(c.ir)
	for len(c.lines) > 0 {
		l := c.lines[0]
		isSet := isWordHead(l.text, "set")
		isPhrases := isWordHead(l.text, "phrases")
		isRefrain := allowRefrain && isWordHead(l.text, "refrain")
		if !isSet && !isPhrases && !isRefrain {
			break
		}
		if isRefrain {
			c.lines = c.lines[1:]
			toks, err := lexLine(l, l.text)
			if err != nil {
				return err
			}
			if err := c.parseRefrain(l, toks); err != nil {
				return err
			}
			continue
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return err
		}
		if len(toks) != 3 || toks[1].kind != tokWord || toks[2].kind != tokString {
			return l.err("expected %s NAME \"...\"", toks[0].text)
		}
		name := toks[1].text
		if err := c.checkBindName(l, name); err != nil {
			return err
		}
		raw := toks[2].text
		tooLong, badChar := isPrintableASCII(raw, c.lim.LiteralBytes)
		if tooLong {
			return l.err("a text frame holds at most %d ASCII bytes", c.lim.LiteralBytes)
		}
		if badChar {
			return l.err("expected printable ASCII in literal")
		}
		var members []string
		var seen map[string]bool
		addMember := func(w string) {
			if seen == nil {
				if slices.Contains(members, w) {
					return
				}
				if len(members) >= 16 {
					seen = make(map[string]bool, len(members)+4)
					for _, prev := range members {
						seen[prev] = true
					}
					seen[w] = true
				}
				members = append(members, w)
				return
			}
			if !seen[w] {
				seen[w] = true
				members = append(members, w)
			}
		}
		if isSet {
			i := 0
			for i < len(raw) {
				for i < len(raw) && raw[i] == ' ' {
					i++
				}
				if i >= len(raw) {
					break
				}
				j := i + 1
				for j < len(raw) && raw[j] != ' ' {
					j++
				}
				addMember(raw[i:j])
				i = j
			}
			if len(members) == 0 {
				return l.err("set %q must contain at least one word", name)
			}
		} else {
			if raw == "" {
				return l.err("phrases %q must contain at least one phrase", name)
			}
			for item := range strings.SplitSeq(raw, ",") {
				trimmed := strings.Trim(item, " ")
				if trimmed == "" {
					return l.err("phrases %q contains an empty entry", name)
				}
				addMember(trimmed)
			}
		}
		if c.sets == nil {
			c.sets = map[string]wordSet{}
		}
		c.sets[name] = wordSet{line: l, name: name, isPhrases: isPhrases, members: members}
		c.setOrder = append(c.setOrder, name)
		c.lines = c.lines[1:]
	}
	if allowRefrain && hasRefrainInIR(c.ir) && len(c.lines) > 0 {
		w1, w2 := firstTwoFields(c.lines[0].text)
		if (w1 == "when" || w1 == "spawn" || w1 == "supervisor" || w1 == "pool") && w2 != "=" {
			return c.lines[0].err("refrain declarations are not yet supported in actor programs")
		}
	}
	return nil
}

func parseRecourseHeader(l line, toks []tok) (string, error) {
	if len(toks) == 1 && toks[0].kind == tokWord && toks[0].text == "recourse" {
		return "", nil
	}
	if len(toks) == 3 && toks[0].kind == tokWord && toks[0].text == "recourse" &&
		toks[1].kind == tokWord && toks[1].text == "as" && toks[2].kind == tokWord {
		return toks[2].text, nil
	}
	return "", l.err("expected 'recourse' or 'recourse as NAME'")
}

func inRecourseGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_recourse_guard"
}

func inDecisionGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_decision_guard"
}

func inRefrainGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_refrain_guard"
}

func inEncoreGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_encore_guard"
}

func newScopeGuard(op string, sc *blockScope) *instruction {
	return &instruction{op: op, matchRows: []matchRow{{scope: sc}}}
}

func (c *compiler) currentScope() *blockScope {
	if len(c.ir) > 0 && len(c.ir[0].matchRows) > 0 {
		return c.ir[0].matchRows[0].scope
	}
	return nil
}

func (c *compiler) visibleRefrains() []*refrainDecl {
	if sc := c.currentScope(); sc != nil {
		return sc.refrains
	}
	var out []*refrainDecl
	for _, ins := range c.ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			out = append(out, ins.matchRows[0].refrain)
		} else if ins.op != "memory" {
			break
		}
	}
	return out
}

func (c *compiler) currentRefrain() *refrainDecl {
	if sc := c.currentScope(); sc != nil {
		return sc.current
	}
	return nil
}

func (c *compiler) inEncore() bool {
	if sc := c.currentScope(); sc != nil {
		return sc.inEncore
	}
	return false
}

func (c *compiler) lookupRefrain(name string) *refrainDecl {
	if sc := c.currentScope(); sc != nil {
		if sc.current != nil && sc.current.name == name {
			return sc.current
		}
		for _, r := range sc.refrains {
			if r.name == name {
				return r
			}
		}
		return nil
	}
	for _, ins := range c.ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			if ins.matchRows[0].refrain.name == name {
				return ins.matchRows[0].refrain
			}
		} else if ins.op != "memory" {
			break
		}
	}
	return nil
}

func (c *compiler) hasLaterRefrain(name string) bool {
	for _, l := range c.lines {
		if !isWordHead(l.text, "refrain") {
			continue
		}
		toks, err := lexLine(l, l.text)
		if err == nil && len(toks) >= 2 && toks[1].kind == tokWord && toks[1].text == name {
			return true
		}
	}
	return false
}

func hasRefrainInIR(ir []*instruction) bool {
	for _, ins := range ir {
		if ins.op == "refrain" {
			return true
		}
		if ins.op != "memory" {
			break
		}
	}
	return false
}

func (c *compiler) inActualLoop() bool {
	if sc := c.currentScope(); sc != nil && sc.inLoop {
		return true
	}
	return c.loopDepth > 0
}

func (c *compiler) parseRecourseBlock(l line, errVar string, outer map[string]value, paths []grammar.Checker, endLine line, endCtx, label string) ([]*instruction, []grammar.Checker, error) {
	childScope := &blockScope{
		refrains: c.visibleRefrains(),
		current:  c.currentRefrain(),
		inLoop:   c.inActualLoop(),
	}
	savedIR, savedNames := c.ir, c.names
	savedBlockDepth, savedLoopDepth := c.blockDepth, c.loopDepth
	defer func() {
		c.ir, c.names = savedIR, savedNames
		c.blockDepth, c.loopDepth = savedBlockDepth, savedLoopDepth
	}()
	if len(outer) > 0 {
		c.names = maps.Clone(outer)
	} else {
		c.names = map[string]value{}
	}
	c.paths = paths
	c.blockDepth, c.loopDepth = 0, 0
	c.ir = []*instruction{newScopeGuard("_recourse_guard", childScope)}
	if errVar != "" {
		if err := c.checkBindName(l, errVar); err != nil {
			return nil, nil, err
		}
		c.names[errVar] = value{count: c.lim.InputSymbols, vkind: kindText}
	}
	if err := c.block(); err != nil {
		return nil, nil, err
	}
	if len(c.lines) == 0 {
		return nil, nil, endLine.err("missing end for %s", endCtx)
	}
	if c.lines[0].text != "end" {
		return nil, nil, c.lines[0].err("unexpected %q in %s", c.lines[0].text, label)
	}
	body := c.ir[1:]
	if len(body) == 0 {
		return nil, nil, l.err("empty recourse block; use rest")
	}
	if childScope.current != nil {
		if err := checkRefrainPure(body); err != nil {
			return nil, nil, err
		}
	}
	if err := c.finish(); err != nil {
		return nil, nil, l.err("finish streams inside %s: %v", endCtx, err)
	}
	return body, c.paths, nil
}

func (c *compiler) parseTailRecourse(l line, toks []tok) error {
	if inRecourseGuard(c.ir) {
		return l.err("duplicate recourse block")
	}
	if c.outside != nil || c.blockDepth != 0 {
		return l.err("recourse handler block is only allowed on match or once at program tail")
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams before recourse: %v", err)
	}
	errVar, err := parseRecourseHeader(l, toks)
	if err != nil {
		return err
	}
	// Handler sees only program inputs (id == "" && definition == nil) and sets,
	// because bindings created inside the guarded body may not have executed.
	entryNames := make(map[string]value)
	for k, v := range c.names {
		if v.id == "" && v.definition == nil {
			entryNames[k] = v
		}
	}
	inDec := inDecisionGuard(c.ir)
	split := 0
	for split < len(c.ir) && (c.ir[split].op == "memory" || c.ir[split].op == "refrain" || c.ir[split].op == "_decision_guard") {
		split++
	}
	memIR := append([]*instruction(nil), c.ir[:split]...)
	guardedBody := append([]*instruction(nil), c.ir[split:]...)
	savedPaths := c.paths

	handlerBody, handlerPaths, err := c.parseRecourseBlock(l, errVar, entryNames, []grammar.Checker{grammar.NewCheckerV1()}, l, "recourse", "recourse block")
	if err != nil {
		return err
	}
	if !inDec {
		c.lines = c.lines[1:]
		if len(c.lines) > 0 {
			if isWordHead(c.lines[0].text, "recourse") {
				return c.lines[0].err("duplicate program-level recourse block")
			}
			return c.lines[0].err("program-level recourse must be the final block in the program")
		}
	}
	if err := c.mergePaths(append(savedPaths, handlerPaths...), entryNames, l); err != nil {
		return err
	}
	c.names = entryNames
	c.ir = append(memIR, &instruction{
		line: l,
		op:   "recourse_tail",
		matchRows: []matchRow{
			{body: guardedBody},
			{line: l, isRecourse: true, errVar: errVar, body: handlerBody},
		},
	})
	return nil
}

func (c *compiler) parseDecision(l line, toks []tok) error {
	if inDecisionGuard(c.ir) {
		return l.err("nested decision blocks are not allowed")
	}
	if inRecourseGuard(c.ir) || inRefrainGuard(c.ir) || inEncoreGuard(c.ir) || c.outside != nil || c.blockDepth != 0 {
		return l.err("decision blocks are only allowed at top level")
	}
	if c.memory != "" {
		return l.err("memory declarations are not allowed with decision blocks")
	}
	for _, ins := range c.ir {
		if ins.op != "decision" && ins.op != "refrain" {
			return l.err("cannot mix decision blocks with top-level statements")
		}
	}
	if len(toks) != 2 || toks[1].kind != tokWord {
		return l.err("expected decision NAME")
	}
	name := toks[1].text
	if err := c.checkBindName(l, name); err != nil {
		return err
	}
	pascal := snakeToPascal(name)
	for _, ins := range c.ir {
		if ins.op == "decision" && (ins.name == name || snakeToPascal(ins.name) == pascal) {
			return l.err("decision %q collides with %q", name, ins.name)
		}
	}

	savedNames, savedSets, savedSetOrder := c.names, c.sets, c.setOrder
	savedNamedInputs, savedDefaults := c.namedInputs, c.defaults
	savedInputLine := c.inputLine
	savedIR, savedPaths := c.ir, c.paths
	savedBranches, savedSends, savedParts := c.branches, c.sends, c.parts
	savedHasDecision, savedBlockDepth, savedLoopDepth := c.hasDecision, c.blockDepth, c.loopDepth
	restore := func() {
		c.names, c.sets, c.setOrder = savedNames, savedSets, savedSetOrder
		c.namedInputs, c.defaults = savedNamedInputs, savedDefaults
		c.inputLine = savedInputLine
		c.ir, c.paths = savedIR, savedPaths
		c.branches, c.sends, c.parts = savedBranches, savedSends, savedParts
		c.hasDecision, c.blockDepth, c.loopDepth = savedHasDecision, savedBlockDepth, savedLoopDepth
	}
	defer restore()

	decRefrains := c.visibleRefrains()
	if len(savedNames) > 0 {
		c.names = maps.Clone(savedNames)
	} else {
		c.names = map[string]value{}
	}
	if len(savedSets) > 0 {
		c.sets = maps.Clone(savedSets)
	} else {
		c.sets = nil
	}
	c.setOrder = append([]string(nil), savedSetOrder...)
	c.namedInputs = append([]namedInput(nil), savedNamedInputs...)
	c.defaults = savedDefaults
	c.ir = []*instruction{newScopeGuard("_decision_guard", &blockScope{refrains: decRefrains})}
	c.paths = make([]grammar.Checker, 1, 2)
	c.paths[0] = grammar.NewCheckerV1()
	c.branches, c.sends, c.parts = 0, 0, nil
	c.hasDecision, c.blockDepth, c.loopDepth = false, 0, 0

	if err := c.parseInputs(); err != nil {
		return err
	}
	sharedSetCount := len(savedSetOrder)
	if err := c.parseSets(); err != nil {
		return err
	}
	var localSets map[string]wordSet
	var localSetOrder []string
	if len(c.setOrder) > sharedSetCount {
		localSetOrder = append([]string(nil), c.setOrder[sharedSetCount:]...)
		localSets = make(map[string]wordSet, len(localSetOrder))
		for _, sn := range localSetOrder {
			localSets[sn] = c.sets[sn]
		}
	}
	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for decision %q", name)
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in decision %q", c.lines[0].text, name)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty decision %q", name)
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams inside decision %q: %v", name, err)
	}
	if c.sends == 0 {
		return l.err("decision %q requires at least one frame or ruling", name)
	}
	decl := &decisionDecl{
		line:          l,
		inputLine:     c.inputLine,
		name:          name,
		defaults:      c.defaults,
		namedInputs:   append([]namedInput(nil), c.namedInputs...),
		localSets:     localSets,
		localSetOrder: localSetOrder,
		body:          body,
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "decision",
		name:      name,
		matchRows: []matchRow{{decision: decl}},
	})
	savedHasDecision = true
	savedSends++
	return nil
}

func (c *compiler) parseBlockRecourse(l line, toks []tok) error {
	sc := c.currentScope()
	if sc.recRow != nil {
		return l.err("duplicate recourse block")
	}
	isEncore := inEncoreGuard(c.ir)
	if len(c.ir) <= 1 {
		if isEncore {
			return sc.hdrLine.err("empty encore block")
		}
		return sc.hdrLine.err("empty refrain %q", sc.current.name)
	}
	errVar, err := parseRecourseHeader(l, toks)
	if err != nil {
		return err
	}
	beforeRec := c.work - 1
	var recPathsIn []grammar.Checker
	ctx, label := "refrain", "refrain recourse"
	if isEncore {
		ctx, label = "encore", "encore recourse"
		if err := c.finish(); err != nil {
			return l.err("finish streams inside encore: %v", err)
		}
		sc.bodyPaths = c.paths
		recPathsIn = clonePaths(sc.entryPaths)
	} else {
		recPathsIn = []grammar.Checker{grammar.NewCheckerV1()}
	}
	savedOutside, savedInEncore := c.outside, sc.inEncore
	if isEncore {
		c.outside, sc.inEncore = sc.prevOutside, false
	}
	body, recPaths, err := c.parseRecourseBlock(l, errVar, sc.entryNames, recPathsIn, sc.hdrLine, ctx, label)
	c.outside, sc.inEncore = savedOutside, savedInEncore
	if err != nil {
		return err
	}
	sc.recRow = &matchRow{line: l, isRecourse: true, errVar: errVar, body: body}
	sc.recPaths = recPaths
	sc.recWork = c.work - beforeRec
	return nil
}

func (c *compiler) parseEncore(l line, toks []tok) error {
	if len(toks) != 2 || toks[1].kind != tokNum {
		return l.err("expected encore N (1 to %d)", c.lim.Restarts)
	}
	n, err := bound(l, toks[1].text, c.lim.Restarts)
	if err != nil {
		return err
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams before encore: %v", err)
	}
	outer, prevOutside, savedIR := c.names, c.outside, c.ir
	savedBlockDepth, savedLoopDepth := c.blockDepth, c.loopDepth
	parentInLoop := c.inActualLoop()
	entryPaths := clonePaths(c.paths)
	startWork := c.work
	sc := &blockScope{
		refrains:    c.visibleRefrains(),
		current:     c.currentRefrain(),
		inLoop:      parentInLoop,
		inEncore:    true,
		hdrLine:     l,
		entryNames:  outer,
		entryPaths:  entryPaths,
		prevOutside: prevOutside,
	}
	if len(outer) > 0 {
		c.names = maps.Clone(outer)
	} else {
		c.names = map[string]value{}
	}
	c.outside = outer
	c.blockDepth, c.loopDepth = 0, 0
	c.ir = []*instruction{newScopeGuard("_encore_guard", sc)}
	defer func() {
		c.names, c.outside, c.ir = outer, prevOutside, savedIR
		c.blockDepth, c.loopDepth = savedBlockDepth, savedLoopDepth
	}()

	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for encore")
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in encore", c.lines[0].text)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty encore block")
	}
	if !parentInLoop {
		if err := checkNoStrayBreak(body); err != nil {
			return err
		}
		if sc.recRow != nil {
			if err := checkNoStrayBreak(sc.recRow.body); err != nil {
				return err
			}
		}
	}
	if sc.recRow != nil {
		if err := c.mergePaths(append(sc.bodyPaths, sc.recPaths...), outer, l); err != nil {
			return err
		}
	} else {
		if err := c.finish(); err != nil {
			return l.err("finish streams inside encore: %v", err)
		}
		if err := c.mergePaths(c.paths, outer, l); err != nil {
			return err
		}
	}
	bodyWork := c.work - startWork - sc.recWork
	hi, scaled := bits.Mul64(uint64(bodyWork), uint64(n+1))
	total, cry1 := bits.Add64(uint64(startWork), scaled, 0)
	total, cry2 := bits.Add64(total, uint64(sc.recWork), 0)
	if hi != 0 || cry1 != 0 || cry2 != 0 || total > uint64(c.lim.ExpandedWork) {
		return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
	}
	c.work = int(total)

	rows := []matchRow{{body: body}}
	if sc.recRow != nil {
		rows = append(rows, *sc.recRow)
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "encore",
		count:     n,
		matchRows: rows,
	})
	return nil
}

func findBlockBounds(ir []*instruction, start int) (elseIdx, endIdx int) {
	depth, elseIdx := 0, -1
	for k := start + 1; k < len(ir); k++ {
		switch ir[k].op {
		case "if", "repeat", "recent":
			depth++
		case "else":
			if depth == 0 {
				elseIdx = k
			}
		case "end":
			if depth == 0 {
				return elseIdx, k
			}
			depth--
		}
	}
	return elseIdx, len(ir) - 1
}
