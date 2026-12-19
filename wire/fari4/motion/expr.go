package motion

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Expressions are deliberately bounded independently of the surrounding program.
const maxExprSource = 4096
const maxExprTokens = 1024
const maxExprDepth = 128

var exprNumber = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)

type callable struct {
	js    string
	arity int
	array bool
}

type exprParser struct {
	calls              map[string]callable
	source             string
	vars               map[string]string
	pos, tokens, depth int
	tok                string
	goTarget           bool
}

// expr emits a numeric JavaScript expression. Bound names are trusted JS identifiers.
func expr(source string, vars map[string]string) (string, error) {
	return compileExpr(source, vars, nil)
}
func compileExpr(source string, vars map[string]string, calls map[string]callable) (string, error) {
	return compileExprTarget(source, vars, calls, false)
}
func compileExprGo(source string, vars map[string]string, calls map[string]callable) (string, error) {
	return compileExprTarget(source, vars, calls, true)
}
func compileExprTarget(source string, vars map[string]string, calls map[string]callable, goTarget bool) (string, error) {
	if len(source) > maxExprSource {
		return "", fmt.Errorf("expression too long")
	}
	p := &exprParser{source: source, vars: vars, calls: calls, goTarget: goTarget}
	if err := p.next(); err != nil {
		return "", err
	}
	value, err := p.parse(1)
	if err != nil {
		return "", err
	}
	if p.tok != "" {
		return "", fmt.Errorf("unexpected token %q", p.tok)
	}
	return value, nil
}

func exprLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func exprDigit(c byte) bool  { return c >= '0' && c <= '9' }

func (p *exprParser) next() error {
	for p.pos < len(p.source) && strings.ContainsRune(" \t\r\n", rune(p.source[p.pos])) {
		p.pos++
	}
	if p.pos == len(p.source) {
		p.tok = ""
		return nil
	}
	p.tokens++
	if p.tokens > maxExprTokens {
		return fmt.Errorf("too many expression tokens")
	}
	s := p.source[p.pos:]
	c := s[0]
	if exprLetter(c) {
		i := 1
		for i < len(s) && (exprLetter(s[i]) || exprDigit(s[i])) {
			i++
		}
		p.tok = s[:i]
	} else if exprDigit(c) || c == '.' && len(s) > 1 && exprDigit(s[1]) {
		p.tok = exprNumber.FindString(s)
	} else if len(s) >= 2 && (s[:2] == "<=" || s[:2] == ">=" || s[:2] == "==" || s[:2] == "!=" || s[:2] == "&&" || s[:2] == "||") {
		p.tok = s[:2]
	} else if strings.ContainsRune("+-*/%<>!(),", rune(c)) {
		p.tok = s[:1]
	} else {
		return fmt.Errorf("invalid expression character %q", c)
	}
	p.pos += len(p.tok)
	return nil
}

func exprPrec(op string) int {
	switch op {
	case "||":
		return 1
	case "&&":
		return 2
	case "==", "!=":
		return 3
	case "<", ">", "<=", ">=":
		return 4
	case "+", "-":
		return 5
	case "*", "/", "%":
		return 6
	}
	return 0
}

func (p *exprParser) parse(min int) (string, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxExprDepth {
		return "", fmt.Errorf("expression nesting too deep")
	}
	left, err := p.primary()
	if err != nil {
		return "", err
	}
	for {
		op := p.tok
		prec := exprPrec(op)
		if prec < min {
			break
		}
		if err = p.next(); err != nil {
			return "", err
		}
		right, e := p.parse(prec + 1)
		if e != nil {
			return "", e
		}
		if p.goTarget {
			switch op {
			case "&&", "||":
				left = "_b2f(_truthy(" + left + ") " + op + " _truthy(" + right + "))"
			case "<", ">", "<=", ">=", "==", "!=":
				left = "_b2f((" + left + ") " + op + " (" + right + "))"
			case "%":
				left = "math.Mod(" + left + ", " + right + ")"
			default:
				left = "((" + left + ") " + op + " (" + right + "))"
			}
			continue
		}
		switch op {
		case "&&", "||":
			left = "(((" + left + ")!==0" + op + "(" + right + ")!==0)?1:0)"
		case "<", ">", "<=", ">=", "==", "!=":
			if op == "==" {
				op = "==="
			}
			if op == "!=" {
				op = "!=="
			}
			left = "((" + left + ")" + op + "(" + right + ")?1:0)"
		default:
			left = "((" + left + ")" + op + "(" + right + "))"
		}
	}
	return left, nil
}

func (p *exprParser) primary() (string, error) {
	t := p.tok
	if t == "" {
		return "", fmt.Errorf("expected expression")
	}
	if t == "+" || t == "-" || t == "!" {
		if err := p.next(); err != nil {
			return "", err
		}
		v, err := p.parse(7)
		if err != nil {
			return "", err
		}
		if t == "!" {
			if p.goTarget {
				return "_b2f(!_truthy(" + v + "))", nil
			}
			return "((" + v + ")===0?1:0)", nil
		}
		return "(" + t + "(" + v + "))", nil
	}
	if t == "(" {
		if err := p.next(); err != nil {
			return "", err
		}
		v, err := p.parse(1)
		if err != nil {
			return "", err
		}
		if p.tok != ")" {
			return "", fmt.Errorf("expected )")
		}
		if err := p.next(); err != nil {
			return "", err
		}
		return "(" + v + ")", nil
	}
	if exprDigit(t[0]) || t[0] == '.' {
		f, err := strconv.ParseFloat(t, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return "", fmt.Errorf("invalid numeric literal %q", t)
		}
		if err := p.next(); err != nil {
			return "", err
		}
		lit := strconv.FormatFloat(f, 'g', -1, 64)
		if p.goTarget {
			return "float64(" + lit + ")", nil
		}
		return lit, nil
	}
	if !exprLetter(t[0]) {
		return "", fmt.Errorf("unexpected token %q", t)
	}
	if err := p.next(); err != nil {
		return "", err
	}
	if p.tok != "(" {
		v, ok := p.vars[t]
		if !ok {
			return "", fmt.Errorf("unknown identifier %q", t)
		}
		return v, nil
	}
	arity := map[string]int{"sin": 1, "cos": 1, "abs": 1, "exp": 1, "log": 1, "floor": 1, "round": 1, "ceil": 1, "sqrt": 1, "atan2": 2, "hypot": 2, "min": 2, "max": 2, "pow": 2, "clamp": 3, "choose": 3}
	n, ok := arity[t]
	call, custom := p.calls[t]
	if custom {
		n, ok = call.arity, true
	}
	if !ok {
		return "", fmt.Errorf("unknown function %q", t)
	}
	if err := p.next(); err != nil {
		return "", err
	}
	args := make([]string, 0, n)
	if p.tok != ")" {
		for {
			v, err := p.parse(1)
			if err != nil {
				return "", err
			}
			args = append(args, v)
			if len(args) > n {
				return "", fmt.Errorf("wrong arity for %s", t)
			}
			if p.tok != "," {
				break
			}
			if err := p.next(); err != nil {
				return "", err
			}
		}
	}
	if p.tok != ")" || len(args) != n {
		return "", fmt.Errorf("wrong arity or missing ) for %s", t)
	}
	if err := p.next(); err != nil {
		return "", err
	}
	if custom {
		if p.goTarget && call.array {
			return "m.get(" + call.js + "[:], " + args[0] + ")", nil
		}
		return call.js + "(" + strings.Join(args, ",") + ")", nil
	}
	if p.goTarget {
		switch t {
		case "choose":
			return "(func() float64 { if _truthy(" + args[0] + ") { return " + args[1] + " }; return " + args[2] + " }())", nil
		case "clamp":
			return "_clamp(" + strings.Join(args, ", ") + ")", nil
		case "round":
			return "_round(" + args[0] + ")", nil
		default:
			return "math." + strings.ToUpper(t[:1]) + t[1:] + "(" + strings.Join(args, ", ") + ")", nil
		}
	}
	switch t {
	case "choose":
		return "((" + args[0] + ")!==0?(" + args[1] + "): (" + args[2] + "))", nil
	case "clamp":
		return "((_x,_lo,_hi)=>Math.min(Math.max(_x,_lo),_hi))(" + strings.Join(args, ",") + ")", nil
	default:
		return "Math." + t + "(" + strings.Join(args, ",") + ")", nil
	}
}
