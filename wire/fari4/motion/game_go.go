package motion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/format"
	"go/token"
	"maps"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type goScope struct {
	kind         string
	vars         map[string]string
	mutable      map[string]bool
	returned     bool
	whenReturned bool
}

type goFn struct {
	name   string
	goName string
	params []string
}

type goGameBuilder struct {
	Program
	pkg       string
	fields    strings.Builder
	initBody  strings.Builder
	fnBody    strings.Builder
	vars      map[string]string
	calls     map[string]callable
	arrays    map[string]int
	mutable   map[string]bool
	exported  map[string]bool
	stack     []goScope
	functions []goFn
	current   goFn
	storage   int
	done      bool
}

// CompileGameGo compiles a headless Fari 4 export game module into a
// deterministic, stdlib-only Go package matching the JavaScript game semantics.
func CompileGameGo(src []byte, pkg string) (*Program, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" || pkg == "main" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "expected an importable Go package name, got %q", pkg)
	}
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "motion source exceeds 256 KiB")
	}
	if !utf8.Valid(src) {
		return nil, spec.NewDiag(spec.ErrSyntax, spec.Span{}, "invalid UTF-8")
	}
	b := &goGameBuilder{
		pkg:      pkg,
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
	rawGo := b.render(src)
	formatted, err := format.Source(rawGo)
	if err != nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "internal Go game format error: %v", err)
	}
	b.Go = formatted
	b.Outputs = make([]string, len(b.functions))
	for i, fn := range b.functions {
		b.Outputs[i] = fn.name
	}
	b.MaxCells = b.storage
	return &b.Program, nil
}

func goExportName(name string) string {
	var out strings.Builder
	upper := true
	for _, r := range name {
		if r == '_' {
			upper = true
			continue
		}
		if upper {
			out.WriteRune(unicode.ToUpper(r))
			upper = false
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func goParamName(name string) string {
	if token.IsIdentifier(name) && name != "m" && name != "res" && name != "err" && name != "_" {
		return name
	}
	return "p_" + name
}

func (b *goGameBuilder) emitFn(format string, args ...any) {
	b.fnBody.WriteString(strings.Repeat("\t", len(b.stack)))
	fmt.Fprintf(&b.fnBody, format+"\n", args...)
}

func (b *goGameBuilder) push(kind string, whenRet bool) {
	b.stack = append(b.stack, goScope{
		kind:         kind,
		vars:         b.vars,
		mutable:      b.mutable,
		whenReturned: whenRet,
	})
	b.vars = maps.Clone(b.vars)
	b.mutable = maps.Clone(b.mutable)
}

func (b *goGameBuilder) pop() goScope {
	r := b.stack[len(b.stack)-1]
	b.stack = b.stack[:len(b.stack)-1]
	b.vars, b.mutable = r.vars, r.mutable
	return r
}

func (b *goGameBuilder) kind() string {
	if len(b.stack) == 0 {
		return ""
	}
	return b.stack[len(b.stack)-1].kind
}

func (b *goGameBuilder) expr(x string) (string, error) {
	return compileExprGo(x, b.vars, b.calls)
}

func (b *goGameBuilder) fresh(n string) bool {
	_, exists := b.calls[n]
	return validName(n) && b.vars[n] == "" && !exists && !strings.Contains(" sin cos abs exp log floor round ceil sqrt atan2 hypot min max pow clamp choose mount ", " "+n+" ")
}

func (b *goGameBuilder) line(line string) error {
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
				b.fnBody.WriteString("\treturn 0\n")
			}
			b.fnBody.WriteString("}\n\n")
			b.calls[b.current.name] = callable{js: "m.fn_" + b.current.name, arity: len(b.current.params)}
			b.functions = append(b.functions, b.current)
			b.current = goFn{}
		case "else":
			b.emitFn("}")
			if sc.returned && sc.whenReturned && len(b.stack) > 0 {
				b.stack[len(b.stack)-1].returned = true
			}
		default:
			b.emitFn("}")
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
				b.calls[m[1]] = callable{js: "m.a_" + m[1], arity: 1, array: true}
				fmt.Fprintf(&b.fields, "\ta_%s [%d]float64\n", m[1], n)
				return nil
			}
			return b.bindState(rest)
		case "durable":
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "Go game target does not support durable storage")
		case "scene":
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "Go game target does not support scene")
		case "fn":
			m := signature.FindStringSubmatch(rest)
			if m == nil || !b.fresh(m[1]) {
				return fmt.Errorf("expected unique fn name(arguments)")
			}
			goName := goExportName(m[1])
			if goName == "" || b.exported[goName] {
				return fmt.Errorf("duplicate or invalid Go method name %q for %q", goName, m[1])
			}
			b.exported[goName] = true
			b.current = goFn{name: m[1], goName: goName}
			b.push("fn", false)
			var declParams []string
			if strings.TrimSpace(m[2]) != "" {
				for _, v := range strings.Split(m[2], ",") {
					v = strings.TrimSpace(v)
					if !b.fresh(v) || v == b.current.name || len(declParams) >= 16 {
						return fmt.Errorf("invalid or duplicate parameter %q", v)
					}
					b.vars[v] = "v_" + v
					b.current.params = append(b.current.params, v)
					declParams = append(declParams, "v_"+v+" float64")
				}
			}
			if b.current.name == "start" && len(declParams) != 0 {
				return fmt.Errorf("start takes no parameters")
			}
			fmt.Fprintf(&b.fnBody, "func (m *Machine) fn_%s(%s) float64 {\n\tm.tick()\n", b.current.name, strings.Join(declParams, ", "))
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
		b.emitFn("for _r_%[1]s := 0; _r_%[1]s < %[2]d; _r_%[1]s++ {", f[1], n)
		b.push("repeat", false)
		b.emitFn("m.tick()")
		b.emitFn("v_%[1]s := float64(_r_%[1]s)", f[1])
		b.emitFn("_ = v_%s", f[1])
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
			b.emitFn("m.put(m.a_%s[:], %s, %s)", m[1], idx, v)
		} else if b.mutable[lhs] {
			b.emitFn("%s = m.finite(%s)", b.vars[lhs], v)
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
			b.emitFn("if _truthy(%s) {", x)
			b.push("when", false)
		case "return":
			b.emitFn("return m.finite(%s)", x)
			b.stack[len(b.stack)-1].returned = true
		case "call":
			b.emitFn("_ = %s", x)
		}
		return nil
	case "else":
		if b.kind() != "when" || rest != "" {
			return fmt.Errorf("unmatched else")
		}
		sc := b.pop()
		b.emitFn("} else {")
		b.push("else", sc.returned)
		return nil
	}
	return fmt.Errorf("unknown game instruction %s", op)
}

func (b *goGameBuilder) bindState(rest string) error {
	n, rhs, ok := strings.Cut(rest, "=")
	n = strings.TrimSpace(n)
	if !ok || !b.fresh(n) {
		return fmt.Errorf("invalid or duplicate binding %q", n)
	}
	x, err := b.expr(rhs)
	if err != nil {
		return err
	}
	fmt.Fprintf(&b.fields, "\ts_%s float64\n", n)
	fmt.Fprintf(&b.initBody, "\tm.s_%s = m.finite(%s)\n", n, x)
	b.vars[n] = "m.s_" + n
	b.mutable[n] = true
	return nil
}

func (b *goGameBuilder) bindLocal(rest string, mutable bool) error {
	n, rhs, ok := strings.Cut(rest, "=")
	n = strings.TrimSpace(n)
	if !ok || !b.fresh(n) || n == b.current.name {
		return fmt.Errorf("invalid or duplicate binding %q", n)
	}
	x, err := b.expr(rhs)
	if err != nil {
		return err
	}
	b.emitFn("v_%s := m.finite(%s)", n, x)
	b.emitFn("_ = v_%s", n)
	b.vars[n] = "v_" + n
	b.mutable[n] = mutable
	return nil
}

func (b *goGameBuilder) render(src []byte) []byte {
	sum := sha256.Sum256(src)
	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by faric game. DO NOT EDIT.\n\npackage %s\n\nimport (\n\t\"fmt\"\n\t\"math\"\n)\n\n", b.pkg)
	fmt.Fprintf(&out, "// SourceSHA256 is the SHA-256 digest of the Fari source compiled into this package.\nconst SourceSHA256 = %q\n\n", hex.EncodeToString(sum[:]))
	out.WriteString("type gameFault struct{ err error }\n\n")
	out.WriteString("// Machine holds the numeric state of one compiled Fari game instance.\ntype Machine struct {\n\tfuel int\n")
	out.WriteString(b.fields.String())
	out.WriteString("}\n\n")
	out.WriteString("// New initializes a fresh Machine and runs start() if declared.\nfunc New() (m *Machine, err error) {\n\tm = &Machine{}\n\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif f, ok := r.(gameFault); ok {\n\t\t\t\tm = nil\n\t\t\t\terr = f.err\n\t\t\t\treturn\n\t\t\t}\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	out.WriteString(b.initBody.String())
	if c, ok := b.calls["start"]; ok && c.arity == 0 {
		out.WriteString("\t_ = m.fn_start()\n")
	}
	out.WriteString("\treturn m, nil\n}\n\n")

	for _, fn := range b.functions {
		var sig, checks, args []string
		used := map[string]bool{}
		for i, p := range fn.params {
			pn := goParamName(p)
			if used[pn] {
				pn = fmt.Sprintf("p%d", i)
			}
			used[pn] = true
			sig = append(sig, pn+" float64")
			checks = append(checks, fmt.Sprintf("\t%s = m.finite(%s)\n", pn, pn))
			args = append(args, pn)
		}
		fmt.Fprintf(&out, "func (m *Machine) %s(%s) (res float64, err error) {\n\tm.fuel = 0\n\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif f, ok := r.(gameFault); ok {\n\t\t\t\tres = 0\n\t\t\t\terr = f.err\n\t\t\t\treturn\n\t\t\t}\n\t\t\tpanic(r)\n\t\t}\n\t}()\n", fn.goName, strings.Join(sig, ", "))
		for _, ch := range checks {
			out.WriteString(ch)
		}
		fmt.Fprintf(&out, "\treturn m.fn_%s(%s), nil\n}\n\n", fn.name, strings.Join(args, ", "))
	}

	out.WriteString(b.fnBody.String())
	out.WriteString(goGameHelpers)
	return out.Bytes()
}

const goGameHelpers = `func (m *Machine) tick() {
	m.fuel++
	if m.fuel > 2000000 {
		panic(gameFault{fmt.Errorf("game step limit")})
	}
}

func (m *Machine) finite(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		panic(gameFault{fmt.Errorf("nonfinite value")})
	}
	return x
}

func (m *Machine) index(i float64, size int) int {
	if math.IsNaN(i) || math.IsInf(i, 0) || math.Trunc(i) != i || i < 0 || i >= float64(size) {
		panic(gameFault{fmt.Errorf("index %g out of %d", i, size)})
	}
	return int(i)
}

func (m *Machine) get(a []float64, i float64) float64 {
	return a[m.index(i, len(a))]
}

func (m *Machine) put(a []float64, i, v float64) {
	a[m.index(i, len(a))] = m.finite(v)
}

func _truthy(x float64) bool {
	return x != 0 && !math.IsNaN(x)
}

func _b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func _clamp(x, lo, hi float64) float64 {
	return math.Min(math.Max(x, lo), hi)
}

// _round matches JavaScript Math.round (half toward +infinity, preserving -0).
func _round(x float64) float64 {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) == x {
		return x
	}
	if x < 0 && x >= -0.5 {
		return math.Copysign(0, -1)
	}
	if x > 0 && x < 0.5 {
		return 0
	}
	f := math.Floor(x)
	if x-f >= 0.5 {
		return f + 1
	}
	return f
}
`
