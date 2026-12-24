package compiler

import (
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
)

func (p *exprParser) parseVoteCond(kw string) (*cond, error) {
	tt := p.peek()
	identOk := tt.kind == tokWord && isIdent(tt.text)
	if res, err := actorpolicy.TryCheckVoteCondDecl(0, p.actor.st == nil, identOk, identOk && p.isActorTally(tt.text), kw, false, false, false, false); err != nil {
		return nil, p.line.err("%v", err)
	} else if !res.Ok {
		return nil, actErrFromParts(p.line, res.ErrParts, kw, tt.text, "")
	}
	p.pos++
	if kw == "veto" {
		wordExpr, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condVote, op: "veto", setName: tt.text, left: wordExpr}, nil
	}
	var wordExpr, thresh *expr
	var err error
	hasQuorum := true
	if kw == "quorum" {
		if res, err := actorpolicy.TryCheckVoteCondDecl(0, false, true, true, kw, p.peek().kind == tokEOF, false, false, false); err != nil {
			return nil, p.line.err("%v", err)
		} else if !res.Ok {
			return nil, actErrFromParts(p.line, res.ErrParts, kw, tt.text, "")
		}
		if p.canBeActorAtom(p.peek()) {
			saved := p.pos
			atom, aerr := p.parseActorAtom(kw)
			if aerr != nil {
				return nil, aerr
			}
			if p.startsActorValueExpr(p.peek()) {
				wordExpr = atom
				thresh, err = p.parseValueExpr()
			} else {
				p.pos = saved
				thresh, err = p.parseValueExpr()
			}
		} else {
			thresh, err = p.parseValueExpr()
		}
	} else {
		wordExpr, err = p.parseActorAtom(kw)
		if err == nil {
			hasQuorum = p.peek().kind == tokWord && p.peek().text == "quorum"
			if !hasQuorum {
				res, rerr := actorpolicy.TryCheckVoteCondDecl(1, false, true, true, kw, false, false, false, false)
				if rerr != nil {
					return nil, p.line.err("%v", rerr)
				}
				return nil, actErrFromParts(p.line, res.ErrParts, kw, tt.text, "")
			}
			p.pos++
			thresh, err = p.parseValueExpr()
		}
	}
	if err != nil {
		return nil, err
	}
	if res, err := actorpolicy.TryCheckVoteCondDecl(1, false, true, true, kw, false, hasQuorum, thresh.vkind.canBeThreshold(), isLiteralZeroExpr(thresh)); err != nil {
		return nil, p.line.err("%v", err)
	} else if !res.Ok {
		return nil, actErrFromParts(p.line, res.ErrParts, kw, tt.text, thresh.vkind.String())
	}
	return &cond{kind: condVote, op: kw, setName: tt.text, left: wordExpr, right: thresh}, nil
}

func (c *compiler) validHandlerWord(param, word string) bool {
	if word == param || word == "previous" || (c.memory != "" && localWord(word)) {
		return true
	}
	return c.version >= 2 && word == "index"
}

func (c *compiler) resolveHandlerExpr(l line, param, word string) (*expr, error) {
	if !c.validHandlerWord(param, word) {
		if c.version >= 2 && fari2Reserved[word] {
			return nil, l.err("unexpected keyword %q in handler expression", word)
		}
		return nil, l.err("unknown handler word %q", word)
	}
	vk := kindUntagged
	if word == "index" {
		vk = kindPlain
	}
	return &expr{kind: exprIdent, vkind: vk, name: word}, nil
}

func (c *compiler) reaction(param string, depth int, owner line) (*reaction, error) {
	if len(c.lines) == 0 {
		return nil, owner.err("missing reply")
	}
	l := c.lines[0]
	c.lines = c.lines[1:]
	lim := c.actorLimits()
	r := &reaction{line: l}
	switch {
	case c.version >= 2 && l.text == "abstain":
		r.kind, r.abstain = "which", true
		return r, nil
	case c.version >= 2 && (strings.HasPrefix(l.text, "abstain ") || strings.HasPrefix(l.text, "abstain\t") || strings.HasPrefix(l.text, "abstain(")):
		return nil, l.err("abstain takes no arguments")
	default:
		if kind, payload, ok := parseActorReply(l.text); ok {
			v, err := actorPayload(l, payload, c.version, lim)
			if err != nil {
				return nil, err
			}
			if v.ref != "" && !c.validHandlerWord(param, v.ref) {
				return nil, l.err("unknown handler word %q", v.ref)
			}
			r.kind, r.value = kind, v
			return r, nil
		}
		if thresh, ok := parseActorThreshold(l.text); ok {
			if c.memory == "" {
				return nil, l.err("confidence requires actor memory")
			}
			r.threshold = thresh
		} else if c.version >= 2 && (strings.HasPrefix(l.text, "if ") || strings.HasPrefix(l.text, "if(")) {
			rest := strings.TrimSpace(l.text[2:])
			toks, err := lexLine(l, rest)
			if err != nil {
				return nil, err
			}
			ep := exprParser{c: c, line: l, toks: toks, actor: &actorExprCtx{handlerParam: param}}
			cd, err := ep.parseCond()
			if err != nil {
				return nil, err
			}
			if ep.peek().kind != tokEOF {
				return nil, l.err("unexpected %q in handler condition", ep.peek().text)
			}
			r.cond = cd
		} else if op, left, test, right, ok := parseCompare(l.text); ok && op == "if" {
			if !c.validHandlerWord(param, left) || !c.validHandlerWord(param, right) {
				return nil, l.err("unknown handler comparison word")
			}
			r.left, r.op, r.right = left, test, right
		} else {
			return nil, l.err("expected a reply or conditional reply")
		}
	}
	if depth >= lim.HandlerDepth {
		if c.version == 1 {
			return nil, l.err("at most six nested conditions in a handler")
		}
		return nil, l.err("at most %d nested conditions in a handler", lim.HandlerDepth)
	}
	var err error
	r.yes, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "else" {
		return nil, l.err("every handler branch must reply, expected else")
	}
	c.lines = c.lines[1:]
	r.no, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return nil, l.err("missing end for conditional reply")
	}
	c.lines = c.lines[1:]
	return r, nil
}

func (st *actorState) parseExpect(l line) error {
	restStr := strings.TrimSpace(l.text[len("expect"):])
	rest, err := lexLine(l, restStr)
	if err != nil {
		return err
	}
	depth, becauseIdx := 0, -1
	for i, t := range rest {
		if t.kind == tokOp {
			if t.text == "(" {
				depth++
			} else if t.text == ")" {
				depth--
			}
		} else if depth == 0 && t.kind == tokWord && t.text == "because" {
			if becauseIdx >= 0 {
				return l.err("duplicate 'because' in expect")
			}
			becauseIdx = i
		}
	}
	condToks := rest
	var reason *expr
	expectText := l.text
	if becauseIdx >= 0 {
		condToks = rest[:becauseIdx]
		if becauseIdx+1 >= len(rest) {
			return l.err("expected message expression after 'because'")
		}
		rep := st.newEP(l, rest[becauseIdx+1:])
		reason, err = rep.parseValueExpr()
		if err != nil {
			return err
		}
		if rep.peek().kind != tokEOF {
			return l.err("unexpected %q after expect reason", rep.peek().text)
		}
		if idx := findTopLevelBecause(l.text); idx > 0 {
			expectText = strings.TrimSpace(l.text[:idx])
		}
	}
	ep := st.newEP(l, condToks)
	cd, err := ep.parseCond()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in expect condition", ep.peek().text)
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpExpect, cond: cd, reason: reason, expectText: expectText})
	return nil
}

func (st *actorState) parseFail(l line) error {
	restStr := strings.TrimSpace(l.text[len("fail"):])
	toks, err := lexLine(l, restStr)
	if err != nil {
		return err
	}
	ep := st.newEP(l, toks)
	msg, err := ep.parseValueExpr()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in fail message", ep.peek().text)
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpFail, reason: msg})
	return nil
}

func (st *actorState) parseBind(l line, name, rhsRaw string) error {
	rhs := strings.TrimSpace(rhsRaw)
	if strings.HasPrefix(rhs, "send ") || rhs == "send" || strings.HasPrefix(rhs, "await ") || rhs == "await" {
		return l.err("invalid send or await statement")
	}
	if !st.checkFreshName(l, name) {
		return l.err("duplicate or reserved name %q", name)
	}
	toks, err := lexLine(l, rhs)
	if err != nil {
		return err
	}
	ep := st.newEP(l, toks)
	e, err := ep.parseValueExpr()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in binding", ep.peek().text)
	}
	owner := ""
	if e.kind == exprIdent {
		if b, ok := st.bindings[e.name]; ok {
			owner = b.owner
		}
	}
	st.setBinding(name, actorBinding{owner: owner, vkind: e.vkind})
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpBind, bind: name, bindExpr: e})
	return nil
}
