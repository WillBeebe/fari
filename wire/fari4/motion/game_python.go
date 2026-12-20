package motion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type pyScope struct {
	kind         string
	vars         map[string]string
	mutable      map[string]bool
	hasStmt      bool
	returned     bool
	whenReturned bool
}

type pyFn struct {
	name   string
	params []string
}

type pyGameBuilder struct {
	Program
	fields    strings.Builder
	initBody  strings.Builder
	fnBody    strings.Builder
	vars      map[string]string
	calls     map[string]callable
	arrays    map[string]int
	mutable   map[string]bool
	exported  map[string]bool
	stack     []pyScope
	functions []pyFn
	current   pyFn
	storage   int
	done      bool
}

var pyHardKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true, "def": true,
	"del": true, "elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true, "is": true,
	"lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true, "raise": true,
	"return": true, "try": true, "while": true, "with": true, "yield": true,
}

// CompileGamePython compiles a headless Fari 4 export game module into a
// deterministic, stdlib-only Python 3.11+ Machine with full semantic parity
// with CompileGameGo (including IEEE-754 math, JS Math.round, math.fmod,
// short-circuit choose/&&/||, bounds checks, finite checks, and the
// 2,000,000-tick step limit).
func CompileGamePython(src []byte) (*Program, error) {
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "motion source exceeds 256 KiB")
	}
	if !utf8.Valid(src) {
		return nil, spec.NewDiag(spec.ErrSyntax, spec.Span{}, "invalid UTF-8")
	}
	b := &pyGameBuilder{
		vars:     map[string]string{},
		calls:    map[string]callable{},
		arrays:   map[string]int{},
		mutable:  map[string]bool{},
		exported: map[string]bool{},
	}
	b.Target = "game"
	sf := spec.NewSourceFile("", src)
	first := true
	for off := 0; off < len(src); {
		chunk, _, _ := bytes.Cut(src[off:], []byte{'\n'})
		raw := string(chunk)
		line := strings.TrimSpace(raw)
		start := off
		off += len(raw) + 1
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		span := sf.SpanOf(start, start+len(raw))
		if first {
			if line != "fari 4" {
				return nil, spec.NewDiag(spec.ErrSyntax, span, "expected fari 4")
			}
			first = false
			continue
		}
		b.Statements++
		if b.Statements > 4096 || len(line) > 8192 || len(b.stack) > 32 {
			return nil, spec.NewDiag(spec.ErrLimit, span, "game statement or depth limit")
		}
		if err := b.line(line); err != nil {
			if d, ok := err.(*spec.Diag); ok {
				d.Span = span
				return nil, d
			}
			return nil, spec.NewDiag(spec.ErrSyntax, span, "%s", err)
		}
	}
	if !b.done {
		return nil, spec.NewDiag(spec.ErrSyntax, sf.SpanOf(len(src), len(src)), "game requires closing end")
	}
	b.Python = b.render(src)
	b.Outputs = make([]string, len(b.functions))
	for i, fn := range b.functions {
		b.Outputs[i] = fn.name
	}
	b.MaxCells = b.storage
	return &b.Program, nil
}

func pyParamName(name string) string {
	if pyHardKeywords[name] || name == "self" || name == "_" || strings.HasPrefix(name, "_") {
		return "p_" + name
	}
	return name
}

func (b *pyGameBuilder) emitFn(format string, args ...any) {
	// Methods sit inside `class Machine:` (depth + 1 levels of 4 spaces).
	b.fnBody.WriteString(strings.Repeat("    ", len(b.stack)+1))
	fmt.Fprintf(&b.fnBody, format+"\n", args...)
	if len(b.stack) > 0 {
		b.stack[len(b.stack)-1].hasStmt = true
	}
}

func (b *pyGameBuilder) push(kind string, whenRet bool) {
	b.stack = append(b.stack, pyScope{
		kind:         kind,
		vars:         b.vars,
		mutable:      b.mutable,
		whenReturned: whenRet,
	})
	b.vars = maps.Clone(b.vars)
	b.mutable = maps.Clone(b.mutable)
}

func (b *pyGameBuilder) pop() pyScope {
	r := b.stack[len(b.stack)-1]
	b.stack = b.stack[:len(b.stack)-1]
	b.vars, b.mutable = r.vars, r.mutable
	return r
}

func (b *pyGameBuilder) kind() string {
	if len(b.stack) == 0 {
		return ""
	}
	return b.stack[len(b.stack)-1].kind
}

func (b *pyGameBuilder) expr(x string) (string, error) {
	return compileExprPython(x, b.vars, b.calls)
}

func (b *pyGameBuilder) fresh(n string) bool {
	_, exists := b.calls[n]
	return validName(n) && b.vars[n] == "" && !exists && !strings.Contains(" sin cos abs exp log floor round ceil sqrt atan2 hypot min max pow clamp choose mount ", " "+n+" ")
}

func (b *pyGameBuilder) line(line string) error {
	if b.done {
		return fmt.Errorf("unexpected statement after game")
	}
	f := strings.Fields(line)
	op := f[0]
	rest := strings.TrimSpace(line[len(op):])
	if b.Entry == "" {
		if len(f) != 3 || op != "export" || f[1] != "game" || !validName(f[2]) {
			return fmt.Errorf("expected export game name")
		}
		b.Entry = f[2]
		return nil
	}
	if line == "end" {
		if len(b.stack) == 0 {
			if len(b.functions) == 0 {
				return fmt.Errorf("expected a function")
			}
			b.done = true
			return nil
		}
		sc := b.pop()
		switch sc.kind {
		case "fn":
			if !sc.returned {
				b.fnBody.WriteString("        return 0.0\n")
			}
			b.fnBody.WriteString("\n")
			b.calls[b.current.name] = callable{js: "self._fn_" + b.current.name, arity: len(b.current.params)}
			b.functions = append(b.functions, b.current)
			b.current = pyFn{}
		case "else":
			if !sc.hasStmt {
				b.fnBody.WriteString(strings.Repeat("    ", len(b.stack)+2) + "pass\n")
			}
			if sc.returned && sc.whenReturned && len(b.stack) > 0 {
				b.stack[len(b.stack)-1].returned = true
			}
		default:
			if !sc.hasStmt {
				b.fnBody.WriteString(strings.Repeat("    ", len(b.stack)+2) + "pass\n")
			}
		}
		return nil
	}
	if b.kind() == "" {
		switch op {
		case "state":
			if m := vector.FindStringSubmatch(rest); m != nil {
				n, err := strconv.Atoi(m[2])
				if !b.fresh(m[1]) || err != nil || n < 1 || n > 65536-b.storage {
					return fmt.Errorf("invalid array or storage limit")
				}
				b.storage += n
				b.arrays[m[1]] = n
				b.calls[m[1]] = callable{js: "self._a_" + m[1], arity: 1, array: true}
				fmt.Fprintf(&b.fields, "        self._a_%s: list[float] = [0.0] * %d\n", m[1], n)
				return nil
			}
			return b.bindState(rest)
		case "durable":
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "Python game target does not support durable storage")
		case "scene":
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "Python game target does not support scene")
		case "fn":
			m := signature.FindStringSubmatch(rest)
			if m == nil || !b.fresh(m[1]) {
				return fmt.Errorf("expected unique fn name(arguments)")
			}
			if pyHardKeywords[m[1]] {
				return fmt.Errorf("Python keyword cannot be used as game function name %q", m[1])
			}
			if b.exported[m[1]] {
				return fmt.Errorf("duplicate Python method name %q", m[1])
			}
			b.exported[m[1]] = true
			b.current = pyFn{name: m[1]}
			b.push("fn", false)
			declParams := []string{"self"}
			if strings.TrimSpace(m[2]) != "" {
				for _, v := range strings.Split(m[2], ",") {
					v = strings.TrimSpace(v)
					if !b.fresh(v) || v == b.current.name || len(b.current.params) >= 16 {
						return fmt.Errorf("invalid or duplicate parameter %q", v)
					}
					b.vars[v] = "v_" + v
					b.current.params = append(b.current.params, v)
					declParams = append(declParams, "v_"+v+": float")
				}
			}
			if b.current.name == "start" && len(b.current.params) != 0 {
				return fmt.Errorf("start takes no parameters")
			}
			fmt.Fprintf(&b.fnBody, "    def _fn_%s(%s) -> float:\n        self._tick()\n", b.current.name, strings.Join(declParams, ", "))
			b.stack[len(b.stack)-1].hasStmt = true
			return nil
		}
		return fmt.Errorf("expected state, durable, fn or scene")
	}
	if op == "repeat" {
		if len(f) != 3 || !b.fresh(f[1]) || f[1] == b.current.name {
			return fmt.Errorf("expected repeat index count")
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 1 || n > 4096 {
			return fmt.Errorf("invalid repeat bound")
		}
		b.emitFn("for _r_%s in range(%d):", f[1], n)
		b.push("repeat", false)
		b.emitFn("self._tick()")
		b.emitFn("v_%s: float = float(_r_%s)", f[1], f[1])
		b.vars[f[1]] = "v_" + f[1]
		return nil
	}
	switch op {
	case "let", "var":
		return b.bindLocal(rest, op == "var")
	case "set":
		lhs, rhs, ok := strings.Cut(rest, "=")
		lhs = strings.TrimSpace(lhs)
		if !ok {
			return fmt.Errorf("expected assignment")
		}
		v, err := b.expr(rhs)
		if err != nil {
			return err
		}
		if m := signature.FindStringSubmatch(lhs); m != nil && b.arrays[m[1]] > 0 {
			idx, err := b.expr(m[2])
			if err != nil {
				return err
			}
			b.emitFn("self._put(self._a_%s, %s, %s)", m[1], idx, v)
		} else if b.mutable[lhs] {
			b.emitFn("%s = self._finite(%s)", b.vars[lhs], v)
		} else {
			return fmt.Errorf("unknown or immutable target %q", lhs)
		}
		return nil
	case "when", "return", "call":
		x, err := b.expr(rest)
		if err != nil {
			return err
		}
		switch op {
		case "when":
			b.emitFn("if _truthy(%s):", x)
			b.push("when", false)
		case "return":
			b.emitFn("return self._finite(%s)", x)
			b.stack[len(b.stack)-1].returned = true
		case "call":
			b.emitFn("%s", x)
		}
		return nil
	case "else":
		if b.kind() != "when" || rest != "" {
			return fmt.Errorf("unmatched else")
		}
		sc := b.pop()
		if !sc.hasStmt {
			b.fnBody.WriteString(strings.Repeat("    ", len(b.stack)+2) + "pass\n")
		}
		b.emitFn("else:")
		b.push("else", sc.returned)
		return nil
	}
	return fmt.Errorf("unknown game instruction %s", op)
}

func (b *pyGameBuilder) bindState(rest string) error {
	n, rhs, ok := strings.Cut(rest, "=")
	n = strings.TrimSpace(n)
	if !ok || !b.fresh(n) {
		return fmt.Errorf("invalid or duplicate binding %q", n)
	}
	x, err := b.expr(rhs)
	if err != nil {
		return err
	}
	fmt.Fprintf(&b.fields, "        self._s_%s: float = 0.0\n", n)
	fmt.Fprintf(&b.initBody, "        self._s_%s = self._finite(%s)\n", n, x)
	b.vars[n] = "self._s_" + n
	b.mutable[n] = true
	return nil
}

func (b *pyGameBuilder) bindLocal(rest string, mutable bool) error {
	n, rhs, ok := strings.Cut(rest, "=")
	n = strings.TrimSpace(n)
	if !ok || !b.fresh(n) || n == b.current.name {
		return fmt.Errorf("invalid or duplicate binding %q", n)
	}
	x, err := b.expr(rhs)
	if err != nil {
		return err
	}
	b.emitFn("v_%s: float = self._finite(%s)", n, x)
	b.vars[n] = "v_" + n
	b.mutable[n] = mutable
	return nil
}

func (b *pyGameBuilder) render(src []byte) []byte {
	sum := sha256.Sum256(src)
	var out bytes.Buffer
	out.WriteString("# Code generated by faric game -python. DO NOT EDIT.\n")
	out.WriteString("from __future__ import annotations\n\n")
	out.WriteString("import math\n\n")
	fmt.Fprintf(&out, "SOURCE_SHA256: str = %q\n", hex.EncodeToString(sum[:]))
	fmt.Fprintf(&out, "STEP_LIMIT: int = %d\n\n", GameStepLimit)
	out.WriteString(pyGameHelpers)
	out.WriteString("\nclass Machine:\n")
	out.WriteString("    \"\"\"Headless compiled Fari 4 game machine with Go/JS semantic parity.\"\"\"\n\n")
	out.WriteString("    def __init__(self) -> None:\n")
	out.WriteString("        self._fuel: int = 0\n")
	out.WriteString(b.fields.String())
	out.WriteString(b.initBody.String())
	if c, ok := b.calls["start"]; ok && c.arity == 0 {
		out.WriteString("        self._fn_start()\n")
	}
	out.WriteString("\n")
	out.WriteString(pyMachineMethods)
	out.WriteString("\n")

	for _, fn := range b.functions {
		sig := []string{"self"}
		args := make([]string, 0, len(fn.params))
		checks := make([]string, 0, len(fn.params))
		used := map[string]bool{}
		for i, p := range fn.params {
			pn := pyParamName(p)
			if used[pn] {
				pn = fmt.Sprintf("p%d", i)
			}
			used[pn] = true
			sig = append(sig, pn+": float")
			checks = append(checks, fmt.Sprintf("        %s = self._finite(float(%s))\n", pn, pn))
			args = append(args, pn)
		}
		fmt.Fprintf(&out, "    def %s(%s) -> float:\n        self._fuel = 0\n", fn.name, strings.Join(sig, ", "))
		for _, ch := range checks {
			out.WriteString(ch)
		}
		fmt.Fprintf(&out, "        return self._fn_%s(%s)\n\n", fn.name, strings.Join(args, ", "))
	}

	out.WriteString(b.fnBody.String())
	out.WriteString("def new() -> Machine:\n    return Machine()\n")
	return out.Bytes()
}

const pyMachineMethods = `    def _tick(self) -> None:
        self._fuel += 1
        if self._fuel > STEP_LIMIT:
            raise GameFault("game step limit")

    def _finite(self, x: float) -> float:
        if math.isnan(x) or math.isinf(x):
            raise GameFault("nonfinite value")
        return x

    def _index(self, i: float, size: int) -> int:
        if math.isnan(i) or math.isinf(i) or math.trunc(i) != i or i < 0.0 or i >= float(size):
            raise GameFault(f"index {_fmt_g(i)} out of {size}")
        return int(i)

    def _get(self, a: list[float], i: float) -> float:
        return a[self._index(i, len(a))]

    def _put(self, a: list[float], i: float, v: float) -> None:
        a[self._index(i, len(a))] = self._finite(v)
`

const pyGameHelpers = `class GameFault(RuntimeError):
    """Raised on step-limit exhaustion, non-finite numbers, or out-of-bounds access."""


def _fmt_g(x: float) -> str:
    if math.isnan(x):
        return "NaN"
    if math.isinf(x):
        return "-Inf" if x < 0.0 else "+Inf"
    if x == 0.0:
        return "-0" if math.copysign(1.0, x) < 0.0 else "0"
    sign = "-" if x < 0.0 else ""
    s = repr(-x if x < 0.0 else x)
    if "e" in s or "E" in s:
        m, e_str = s.lower().split("e")
        exp = int(e_str)
    else:
        m, exp = s, 0
    if "." in m:
        int_p, frac_p = m.split(".")
    else:
        int_p, frac_p = m, ""
    raw = int_p + frac_p
    lead = len(raw) - len(raw.lstrip("0"))
    exp += len(int_p) - 1 - lead
    digits = raw.lstrip("0").rstrip("0")
    if exp < -4 or exp >= 6:
        mant = digits[0] if len(digits) == 1 else f"{digits[0]}.{digits[1:]}"
        return f"{sign}{mant}e{exp:+03d}"
    if exp >= len(digits) - 1:
        return sign + digits + "0" * (exp - len(digits) + 1)
    if exp >= 0:
        return sign + digits[: exp + 1] + "." + digits[exp + 1 :]
    return sign + "0." + "0" * (-exp - 1) + digits


def _truthy(x: float) -> bool:
    return x != 0.0 and not math.isnan(x)


def _b2f(b: bool) -> float:
    return 1.0 if b else 0.0


def _div(a: float, b: float) -> float:
    if b == 0.0:
        if a == 0.0 or math.isnan(a):
            return math.nan
        return math.copysign(math.inf, a) * math.copysign(1.0, b)
    return a / b


def _fmod(a: float, b: float) -> float:
    if b == 0.0 or math.isnan(a) or math.isnan(b) or math.isinf(a):
        return math.nan
    return math.fmod(a, b)


def _min(a: float, b: float) -> float:
    if math.isnan(a) or math.isnan(b):
        return math.nan
    if a == b:
        return a if math.copysign(1.0, a) < math.copysign(1.0, b) else b
    return a if a < b else b


def _max(a: float, b: float) -> float:
    if math.isnan(a) or math.isnan(b):
        return math.nan
    if a == b:
        return a if math.copysign(1.0, a) > math.copysign(1.0, b) else b
    return a if a > b else b


def _clamp(x: float, lo: float, hi: float) -> float:
    return _min(_max(x, lo), hi)


def _round(x: float) -> float:
    if x == 0.0 or math.isnan(x) or math.isinf(x) or math.trunc(x) == x:
        return x
    if -0.5 <= x < 0.0:
        return -0.0
    if 0.0 < x < 0.5:
        return 0.0
    f = math.floor(x)
    if x - f >= 0.5:
        return f + 1.0
    return f


def _exp(x: float) -> float:
    if math.isnan(x):
        return math.nan
    try:
        return math.exp(x)
    except OverflowError:
        return math.inf


def _log(x: float) -> float:
    if x < 0.0 or math.isnan(x):
        return math.nan
    if x == 0.0:
        return -math.inf
    return math.log(x)


def _sqrt(x: float) -> float:
    if x < 0.0 or math.isnan(x):
        return math.nan
    return math.sqrt(x)


def _floor(x: float) -> float:
    if math.isnan(x) or math.isinf(x):
        return x
    r = float(math.floor(x))
    return math.copysign(r, x) if r == 0.0 else r


def _ceil(x: float) -> float:
    if math.isnan(x) or math.isinf(x):
        return x
    r = float(math.ceil(x))
    return math.copysign(r, x) if r == 0.0 else r


def _sin(x: float) -> float:
    if math.isnan(x) or math.isinf(x):
        return math.nan
    return math.sin(x)


def _cos(x: float) -> float:
    if math.isnan(x) or math.isinf(x):
        return math.nan
    return math.cos(x)


def _is_odd_int(x: float) -> bool:
    if math.isnan(x) or math.isinf(x) or abs(x) >= 9007199254740992.0:
        return False
    return math.trunc(x) == x and (int(x) & 1) == 1


def _pow(a: float, b: float) -> float:
    if a == 0.0 and b < 0.0:
        if math.copysign(1.0, a) < 0.0 and _is_odd_int(b):
            return -math.inf
        return math.inf
    try:
        return math.pow(a, b)
    except ValueError:
        return math.nan
    except OverflowError:
        if a < 0.0 and _is_odd_int(b):
            return -math.inf
        return math.inf
`

// compileExprPython reuses the motion expression grammar while emitting Python 3.11+
// IEEE-754-faithful float expressions with JS/Go parity.
type pyExprParser struct {
	calls              map[string]callable
	source             string
	vars               map[string]string
	pos, tokens, depth int
	tok                string
}

type pyExpr struct {
	code     string
	prec     int
	boolOp   string
	boolBody string
}

func (e pyExpr) wrap(need int) string {
	if e.prec < need {
		return "(" + e.code + ")"
	}
	return e.code
}

func isPyZeroLiteral(s string) bool {
	return s == "0.0"
}

func compileExprPython(source string, vars map[string]string, calls map[string]callable) (string, error) {
	if len(source) > maxExprSource {
		return "", fmt.Errorf("expression too long")
	}
	p := &pyExprParser{source: source, vars: vars, calls: calls}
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
	return value.code, nil
}

func (p *pyExprParser) next() error {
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

func (p *pyExprParser) parse(min int) (pyExpr, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxExprDepth {
		return pyExpr{}, fmt.Errorf("expression nesting too deep")
	}
	left, err := p.primary()
	if err != nil {
		return pyExpr{}, err
	}
	for {
		op := p.tok
		prec := exprPrec(op)
		if prec < min {
			break
		}
		if err = p.next(); err != nil {
			return pyExpr{}, err
		}
		right, e := p.parse(prec + 1)
		if e != nil {
			return pyExpr{}, e
		}
		switch op {
		case "&&":
			lb := "_truthy(" + left.code + ")"
			if left.boolOp == "and" {
				lb = left.boolBody
			}
			rb := "_truthy(" + right.code + ")"
			if right.boolOp == "and" {
				rb = right.boolBody
			}
			body := lb + " and " + rb
			left = pyExpr{code: "_b2f(" + body + ")", prec: 8, boolOp: "and", boolBody: body}
		case "||":
			lb := "_truthy(" + left.code + ")"
			if left.boolOp == "or" {
				lb = left.boolBody
			}
			rb := "_truthy(" + right.code + ")"
			if right.boolOp == "or" {
				rb = right.boolBody
			}
			body := lb + " or " + rb
			left = pyExpr{code: "_b2f(" + body + ")", prec: 8, boolOp: "or", boolBody: body}
		case "<", ">", "<=", ">=", "==", "!=":
			left = pyExpr{code: "_b2f(" + left.code + " " + op + " " + right.code + ")", prec: 8}
		case "/":
			left = pyExpr{code: "_div(" + left.code + ", " + right.code + ")", prec: 8}
		case "%":
			left = pyExpr{code: "_fmod(" + left.code + ", " + right.code + ")", prec: 8}
		case "+", "-":
			left = pyExpr{code: left.wrap(5) + " " + op + " " + right.wrap(6), prec: 5}
		case "*":
			left = pyExpr{code: left.wrap(6) + " * " + right.wrap(7), prec: 6}
		default:
			left = pyExpr{code: "(" + left.code + " " + op + " " + right.code + ")", prec: 8}
		}
	}
	return left, nil
}

func (p *pyExprParser) primary() (pyExpr, error) {
	t := p.tok
	if t == "" {
		return pyExpr{}, fmt.Errorf("expected expression")
	}
	if t == "+" || t == "-" || t == "!" {
		if err := p.next(); err != nil {
			return pyExpr{}, err
		}
		v, err := p.parse(7)
		if err != nil {
			return pyExpr{}, err
		}
		if t == "!" {
			return pyExpr{code: "_b2f(not _truthy(" + v.code + "))", prec: 8}, nil
		}
		if t == "-" && isPyZeroLiteral(v.code) {
			return pyExpr{code: "0.0", prec: 8}, nil
		}
		return pyExpr{code: t + v.wrap(8), prec: 7}, nil
	}
	if t == "(" {
		if err := p.next(); err != nil {
			return pyExpr{}, err
		}
		v, err := p.parse(1)
		if err != nil {
			return pyExpr{}, err
		}
		if p.tok != ")" {
			return pyExpr{}, fmt.Errorf("expected )")
		}
		if err := p.next(); err != nil {
			return pyExpr{}, err
		}
		return pyExpr{code: v.code, prec: v.prec}, nil
	}
	if exprDigit(t[0]) || t[0] == '.' {
		f, err := strconv.ParseFloat(t, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return pyExpr{}, fmt.Errorf("invalid numeric literal %q", t)
		}
		if err := p.next(); err != nil {
			return pyExpr{}, err
		}
		lit := strconv.FormatFloat(f, 'g', -1, 64)
		if !strings.ContainsAny(lit, ".eE") {
			lit += ".0"
		}
		return pyExpr{code: lit, prec: 8}, nil
	}
	if !exprLetter(t[0]) {
		return pyExpr{}, fmt.Errorf("unexpected token %q", t)
	}
	if err := p.next(); err != nil {
		return pyExpr{}, err
	}
	if p.tok != "(" {
		v, ok := p.vars[t]
		if !ok {
			return pyExpr{}, fmt.Errorf("unknown identifier %q", t)
		}
		return pyExpr{code: v, prec: 8}, nil
	}
	arity := map[string]int{"sin": 1, "cos": 1, "abs": 1, "exp": 1, "log": 1, "floor": 1, "round": 1, "ceil": 1, "sqrt": 1, "atan2": 2, "hypot": 2, "min": 2, "max": 2, "pow": 2, "clamp": 3, "choose": 3}
	n, ok := arity[t]
	call, custom := p.calls[t]
	if custom {
		n, ok = call.arity, true
	}
	if !ok {
		return pyExpr{}, fmt.Errorf("unknown function %q", t)
	}
	if err := p.next(); err != nil {
		return pyExpr{}, err
	}
	args := make([]string, 0, n)
	if p.tok != ")" {
		for {
			v, err := p.parse(1)
			if err != nil {
				return pyExpr{}, err
			}
			args = append(args, v.code)
			if len(args) > n {
				return pyExpr{}, fmt.Errorf("wrong arity for %s", t)
			}
			if p.tok != "," {
				break
			}
			if err := p.next(); err != nil {
				return pyExpr{}, err
			}
		}
	}
	if p.tok != ")" || len(args) != n {
		return pyExpr{}, fmt.Errorf("wrong arity or missing ) for %s", t)
	}
	if err := p.next(); err != nil {
		return pyExpr{}, err
	}
	if custom {
		if call.array {
			return pyExpr{code: "self._get(" + call.js + ", " + args[0] + ")", prec: 8}, nil
		}
		return pyExpr{code: call.js + "(" + strings.Join(args, ", ") + ")", prec: 8}, nil
	}
	switch t {
	case "choose":
		return pyExpr{code: "((" + args[1] + ") if _truthy(" + args[0] + ") else (" + args[2] + "))", prec: 8}, nil
	case "clamp":
		return pyExpr{code: "_clamp(" + strings.Join(args, ", ") + ")", prec: 8}, nil
	case "round":
		return pyExpr{code: "_round(" + args[0] + ")", prec: 8}, nil
	case "min":
		return pyExpr{code: "_min(" + args[0] + ", " + args[1] + ")", prec: 8}, nil
	case "max":
		return pyExpr{code: "_max(" + args[0] + ", " + args[1] + ")", prec: 8}, nil
	case "exp":
		return pyExpr{code: "_exp(" + args[0] + ")", prec: 8}, nil
	case "log":
		return pyExpr{code: "_log(" + args[0] + ")", prec: 8}, nil
	case "sqrt":
		return pyExpr{code: "_sqrt(" + args[0] + ")", prec: 8}, nil
	case "pow":
		return pyExpr{code: "_pow(" + args[0] + ", " + args[1] + ")", prec: 8}, nil
	case "abs":
		return pyExpr{code: "math.fabs(" + args[0] + ")", prec: 8}, nil
	case "floor":
		return pyExpr{code: "_floor(" + args[0] + ")", prec: 8}, nil
	case "ceil":
		return pyExpr{code: "_ceil(" + args[0] + ")", prec: 8}, nil
	case "sin":
		return pyExpr{code: "_sin(" + args[0] + ")", prec: 8}, nil
	case "cos":
		return pyExpr{code: "_cos(" + args[0] + ")", prec: 8}, nil
	default:
		return pyExpr{code: "math." + t + "(" + strings.Join(args, ", ") + ")", prec: 8}, nil
	}
}
