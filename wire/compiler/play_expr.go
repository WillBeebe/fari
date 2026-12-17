package compiler

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/notation"
)

// Values in the checked IR erase to wire symbols. Equality compares the
// symbols directly. Only an operation requiring a number or text decodes it.
func playNumber(n uint64) []uint16 { return encodeUint64(n) }

func playUint(w []uint16) (uint64, error) {
	if len(w) == 0 || len(w) > 16 || len(w) > 1 && w[0] == 0 {
		return 0, errors.New("expected canonical unsigned integer")
	}
	var n uint64
	for _, s := range w {
		if s > 15 {
			return 0, errors.New("expected canonical unsigned integer")
		}
		n = n<<4 | uint64(s)
	}
	return n, nil
}

func playText(w []uint16) (string, error) {
	if len(w)%2 != 0 {
		return "", errors.New("expected printable ASCII")
	}
	b := make([]byte, len(w)/2)
	for i := range b {
		hi, lo := w[2*i], w[2*i+1]
		ch := hi<<4 | lo
		if hi > 15 || lo > 15 || ch < 32 || ch > 126 {
			return "", errors.New("expected printable ASCII")
		}
		b[i] = byte(ch)
	}
	return string(b), nil
}

func playASCII(s string) []uint16 {
	w := make([]uint16, 2*len(s))
	for i := range len(s) {
		ch := s[i]
		if ch < 32 || ch > 126 {
			ch = '?'
		}
		w[2*i], w[2*i+1] = notation.ByteSymbols(ch)
	}
	return w
}

func (p *player) numeric(e *expr) (uint64, error) {
	w, err := p.eval(e)
	if err != nil {
		return 0, err
	}
	return playUint(w)
}

func (p *player) eval(e *expr) ([]uint16, error) {
	if err := p.spend(1); err != nil {
		return nil, err
	}
	switch e.kind {
	case exprLit:
		return e.tokens, nil
	case exprIdent:
		w, ok := p.vars[e.name]
		if !ok {
			return nil, fmt.Errorf("unbound name %q", e.name)
		}
		return w, nil
	case exprBin:
		a, err := p.numeric(e.left)
		if err != nil {
			return nil, err
		}
		b, err := p.numeric(e.right)
		if err != nil {
			return nil, err
		}
		return playArithmetic(e.op, a, b)
	case exprMinMax:
		var best uint64
		for i, arg := range e.args {
			n, err := p.numeric(arg)
			if err != nil {
				return nil, err
			}
			if i == 0 || e.op == "min" && n < best || e.op == "max" && n > best {
				best = n
			}
		}
		return playNumber(best), nil
	case exprCountTally:
		return p.countTally(e)
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		w, err := p.eval(e.left)
		if err != nil {
			return nil, err
		}
		if err := p.spend(len(w)); err != nil {
			return nil, err
		}
		s, err := playText(w)
		if err != nil {
			return nil, err
		}
		switch e.kind {
		case exprCountOf:
			return playNumber(uint64(len(strings.Fields(s)))), nil
		case exprLower:
			s = strings.ToLower(s)
		case exprTrim:
			s = strings.TrimSpace(s)
		case exprFirstOf, exprAfter:
			fields := strings.Fields(s)
			if len(fields) == 0 {
				return []uint16{}, nil
			}
			if e.kind == exprFirstOf {
				s = fields[0]
			} else {
				s = strings.Join(fields[1:], " ")
			}
		}
		return playASCII(s), nil
	case exprPrefer:
		if e.preferCond != nil {
			ok, err := p.test(e.preferCond)
			if err != nil {
				return nil, err
			}
			if ok == e.preferUnless {
				return p.eval(e.args[1])
			}
		}
		for _, arg := range e.args {
			w, err := p.eval(arg)
			if err != nil || len(w) != 0 {
				return w, err
			}
		}
		return []uint16{}, nil
	case exprBestOf:
		return p.bestOf(e)
	case exprCall:
		args := make([][]uint16, len(e.args))
		for i, arg := range e.args {
			w, err := p.eval(arg)
			if err != nil {
				return nil, err
			}
			args[i] = w
		}
		return p.call(e.callTarget, args)
	}
	return nil, errors.New("unknown expression")
}

func playArithmetic(op string, a, b uint64) ([]uint16, error) {
	switch op {
	case "plus":
		sum, carry := bits.Add64(a, b, 0)
		if carry == 0 {
			return playNumber(sum), nil
		}
	case "minus":
		if a < b {
			return nil, errors.New("integer underflow")
		}
		return playNumber(a - b), nil
	case "times":
		hi, lo := bits.Mul64(a, b)
		if hi == 0 {
			return playNumber(lo), nil
		}
	case "divided by":
		if b == 0 {
			return nil, errors.New("division by zero")
		}
		return playNumber(a / b), nil
	case "percent of":
		// The quotient can fit even when the product overflows 64 bits.
		hi, lo := bits.Mul64(a, b)
		if hi < 100 {
			q, _ := bits.Div64(hi, lo, 100)
			return playNumber(q), nil
		}
	default:
		return nil, fmt.Errorf("unknown arithmetic operator %q", op)
	}
	return nil, errors.New("integer overflow")
}

func (p *player) bestOf(e *expr) ([]uint16, error) {
	var best []uint16
	var score uint64
	var tied bool
	for i, arg := range e.args {
		w, err := p.eval(arg)
		if err != nil {
			return nil, err
		}
		n, err := p.numeric(e.scores[i])
		if err != nil {
			return nil, err
		}
		if i == 0 || e.op == "highest" && n > score || e.op == "lowest" && n < score {
			best, score, tied = w, n, false
		} else if n == score {
			switch e.tiebreak {
			case "last":
				best = w
			case "lexical":
				if err := p.spend(min(len(w), len(best))); err != nil {
					return nil, err
				}
				if slices.Compare(w, best) < 0 {
					best = w
				}
			case "fail":
				tied = true
			}
		}
	}
	if tied {
		return nil, errors.New("tie in best of")
	}
	return best, nil
}

func (p *player) test(cd *cond) (bool, error) {
	if err := p.spend(1); err != nil {
		return false, err
	}
	switch cd.kind {
	case condVote:
		return p.vote(cd)
	case condNot:
		ok, err := p.test(cd.a)
		return !ok, err
	case condAnd, condOr:
		ok, err := p.test(cd.a)
		if err != nil || cd.kind == condAnd && !ok || cd.kind == condOr && ok {
			return ok, err
		}
		return p.test(cd.b)
	}
	w, err := p.eval(cd.left)
	if err != nil {
		return false, err
	}
	switch cd.kind {
	case condCmp:
		return p.compare(w, cd.op, cd.right)
	case condBetween:
		return p.between(w, cd.lo, cd.hi)
	case condSet:
		return p.inSet(w, cd.op, cd.setName)
	case condEmpty:
		return len(w) == 0, nil
	}
	return false, errors.New("unknown condition")
}

func (p *player) matches(cols [][]uint16, cells []matchCell) (bool, error) {
	if err := p.spend(len(cells)); err != nil {
		return false, err
	}
	for i, cell := range cells {
		var ok bool
		var err error
		switch cell.kind {
		case cellWild:
			continue
		case cellCmp:
			ok, err = p.compare(cols[i], cell.op, cell.right)
		case cellBetween:
			ok, err = p.between(cols[i], cell.lo, cell.hi)
		case cellSet:
			ok, err = p.inSet(cols[i], cell.op, cell.setName)
		case cellEmpty:
			ok = len(cols[i]) == 0
		}
		if err != nil || ok == cell.neg {
			return false, err
		}
	}
	return true, nil
}

func (p *player) compare(w []uint16, op string, right *expr) (bool, error) {
	if op == "==" || op == "!=" {
		r, err := p.eval(right)
		if err != nil {
			return false, err
		}
		if err := p.spend(min(len(w), len(r))); err != nil {
			return false, err
		}
		equal := slices.Equal(w, r)
		if op == "!=" {
			return !equal, nil
		}
		return equal, nil
	}
	a, err := playUint(w)
	if err != nil {
		return false, err
	}
	b, err := p.numeric(right)
	if err != nil {
		return false, err
	}
	switch op {
	case "<":
		return a < b, nil
	case "<=":
		return a <= b, nil
	case ">":
		return a > b, nil
	case ">=":
		return a >= b, nil
	}
	return false, fmt.Errorf("unknown comparison %q", op)
}

func (p *player) between(w []uint16, lo, hi *expr) (bool, error) {
	n, err := playUint(w)
	if err != nil {
		return false, err
	}
	a, err := p.numeric(lo)
	if err != nil {
		return false, err
	}
	b, err := p.numeric(hi)
	if err != nil {
		return false, err
	}
	if a > b {
		return false, errors.New("invalid between range")
	}
	return a <= n && n <= b, nil
}

func (p *player) inSet(w []uint16, op, name string) (bool, error) {
	members := p.sets[name].members
	if err := p.spend(len(w) + len(members)); err != nil {
		return false, err
	}
	s, err := playText(w)
	if err != nil {
		return false, err
	}
	switch op {
	case "in":
		return slices.Contains(members, s), nil
	case "any_in", "none_in", "all_in":
		set := make(map[string]bool, len(members))
		for _, member := range members {
			if err := p.spend(len(member)); err != nil {
				return false, err
			}
			set[member] = true
		}
		fields := strings.Fields(s)
		for _, f := range fields {
			if op == "all_in" {
				if !set[f] {
					return false, nil
				}
			} else if set[f] {
				return op == "any_in", nil
			}
		}
		return op == "none_in" || op == "all_in" && len(fields) > 0, nil
	case "starts", "ends", "contains":
		for _, member := range members {
			if err := p.spend(len(s)); err != nil {
				return false, err
			}
			if op == "starts" && strings.HasPrefix(s, member) ||
				op == "ends" && strings.HasSuffix(s, member) ||
				op == "contains" && strings.Contains(s, member) {
				return true, nil
			}
		}
		return false, nil
	}
	return false, fmt.Errorf("unknown set test %q", op)
}
