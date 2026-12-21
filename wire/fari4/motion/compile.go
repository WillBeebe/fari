// Package motion compiles bounded Fari 4 frame functions and canvas programs.
// It emits code at build time. No parser or evaluator ships to the browser.
package motion

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const (
	maxSource     = 256 << 10
	maxStatements = 512
	maxCells      = 4096
	maxDepth      = 8
)

type Program struct {
	Entry, Target        string
	JS, Go, Python       []byte
	Inputs, Outputs      []string
	Statements, MaxCells int
}

var identifier = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)
var gridHeader = regexp.MustCompile(`^grid[ \t]+(\w+)[ \t]+(\w+)[ \t]+\((.*)\)[ \t]+limit[ \t]+([0-9]+)$`)
var commands = map[string]int{"line": 5, "stamp": 5, "rect": 5, "circle": 4}

func validName(s string) bool {
	return identifier.MatchString(s) && s != "constructor" && s != "prototype" && s != "shaders"
}

// Detect recognizes only the first declaration, never a string or comment.
func Detect(src []byte) string {
	if !bytes.Contains(src, []byte("game")) && !bytes.Contains(src, []byte("animation")) && !bytes.Contains(src, []byte("canvas")) {
		return ""
	}
	for len(src) > 0 {
		var line []byte
		line, src, _ = bytes.Cut(src, []byte{'\n'})
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' || string(line) == "fari 4" {
			continue
		}
		f := bytes.Fields(line)
		if len(f) >= 2 && string(f[0]) == "export" && (string(f[1]) == "game" || string(f[1]) == "animation" || string(f[1]) == "canvas") {
			return string(f[1])
		}
		return ""
	}
	return ""
}

type block struct {
	kind  string
	outer map[string]string
}
type emitter struct {
	Program
	code   bytes.Buffer
	vars   map[string]string
	blocks []block
	draws  int
	closed bool
}

func (e *emitter) write(format string, args ...any) {
	e.code.WriteString(strings.Repeat("  ", 1+len(e.blocks)))
	fmt.Fprintf(&e.code, format+"\n", args...)
}

// Compile accepts one program and rejects cross-target use. Inputs are read
// before any output is published, so a caller can reuse its state object.
func Compile(src []byte, target string) (*Program, error) {
	if target != "game" && target != "canvas" && target != "animation" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unknown motion target")
	}
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "motion source exceeds 256 KiB")
	}
	if !utf8.Valid(src) {
		return nil, spec.NewDiag(spec.ErrSyntax, spec.Span{}, "invalid UTF-8")
	}
	if target == "game" {
		return game(src)
	}
	sf := spec.NewSourceFile("", src)
	e := &emitter{Program: Program{Target: target}, vars: map[string]string{}}
	first := true
	for offset := 0; offset < len(src); {
		start := offset
		raw, _, _ := bytes.Cut(src[start:], []byte{'\n'})
		offset += len(raw) + 1
		line := strings.TrimSpace(string(raw))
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
		if e.Entry == "" {
			f := strings.Fields(line)
			if len(f) != 3 || f[0] != "export" || !validName(f[2]) {
				return nil, spec.NewDiag(spec.ErrSyntax, span, "expected export %s name", target)
			}
			if f[1] != target {
				return nil, spec.NewDiag(spec.ErrTarget, span, "expected %s source", target)
			}
			e.Entry = f[2]
			if target == "canvas" {
				fmt.Fprintf(&e.code, "function fari_%s(s, pen) {\n  let cells = 0;\n", e.Entry)
			} else {
				fmt.Fprintf(&e.code, "function fari_%s(s, out) {\n", e.Entry)
			}
			continue
		}
		e.Statements++
		if e.Statements > maxStatements || len(line) > 8192 {
			return nil, spec.NewDiag(spec.ErrLimit, span, "motion statement limit exceeded")
		}
		if err := e.statement(line); err != nil {
			return nil, spec.NewDiag(spec.ErrSyntax, span, "%s", err)
		}
	}
	if !e.closed {
		return nil, spec.NewDiag(spec.ErrSyntax, sf.SpanOf(len(src), len(src)), "missing end")
	}
	e.JS = e.code.Bytes()
	return &e.Program, nil
}

func (e *emitter) statement(line string) error {
	if e.closed {
		return fmt.Errorf("unexpected statement after end")
	}
	if line == "end" || line == "else" {
		if len(e.blocks) == 0 {
			if line == "else" {
				return fmt.Errorf("unmatched else")
			}
			return e.finish()
		}
		last := e.blocks[len(e.blocks)-1]
		e.blocks = e.blocks[:len(e.blocks)-1]
		e.vars = last.outer
		if line == "else" {
			if last.kind != "when" {
				return fmt.Errorf("unmatched else")
			}
			e.write("} else {")
			e.push("else")
		} else if last.kind == "grid" {
			e.write("    }\n    }\n  }")
		} else {
			e.write("}")
		}
		return nil
	}
	kw := strings.Fields(line)[0]
	rest := strings.TrimSpace(line[len(kw):])
	switch kw {
	case "input":
		if !validName(rest) || e.vars[rest] != "" || e.Statements != len(e.Inputs)+1 {
			return fmt.Errorf("expected unique input before program body")
		}
		e.Inputs = append(e.Inputs, rest)
		e.vars[rest] = "_" + rest
		e.write("const _%s = s.%s;", rest, rest)
		e.write("if (!Number.isFinite(_%s)) throw new RangeError('invalid input %s');", rest, rest)
		return nil
	case "let", "output":
		name, rhs, ok := strings.Cut(rest, "=")
		name = strings.TrimSpace(name)
		if !ok || !validName(name) {
			return fmt.Errorf("expected %s name = expression", kw)
		}
		js, err := expr(rhs, e.vars)
		if err != nil {
			return err
		}
		if kw == "let" {
			if e.vars[name] != "" {
				return fmt.Errorf("duplicate binding %s", name)
			}
			e.vars[name] = "_" + name
			e.write("const _%s = %s;", name, js)
			return nil
		}
		if e.Target != "animation" {
			return fmt.Errorf("output requires animation")
		}
		for _, k := range e.Outputs {
			if k == name {
				return fmt.Errorf("duplicate output %s", name)
			}
		}
		e.Outputs = append(e.Outputs, name)
		e.write("const result_%s = %s;", name, js)
		e.write("if (!Number.isFinite(result_%s)) throw new RangeError('invalid output %s');", name, name)
		return nil
	}
	if e.Target != "canvas" {
		return fmt.Errorf("unsupported animation statement")
	}
	switch kw {
	case "when":
		if len(e.blocks) >= maxDepth {
			return fmt.Errorf("canvas nesting limit")
		}
		js, err := expr(rest, e.vars)
		if err != nil {
			return err
		}
		e.write("if (%s) {", js)
		e.push("when")
		return nil
	case "grid":
		return e.grid(line)
	}
	name, params, ok := strings.Cut(line, "(")
	name = strings.TrimSpace(name)
	arity, known := commands[name]
	if !ok || !known || !strings.HasSuffix(params, ")") {
		return fmt.Errorf("expected canvas command")
	}
	args, err := e.args(params[:len(params)-1], arity)
	if err != nil {
		return err
	}
	e.draws++
	e.write("pen.%s(%s);", name, strings.Join(args, ", "))
	return nil
}

func (e *emitter) push(kind string) {
	e.blocks = append(e.blocks, block{kind, e.vars})
	e.vars = maps.Clone(e.vars)
}

// Split only outer commas. Nested calls are parsed by the expression checker.
func (e *emitter) args(src string, n int) ([]string, error) {
	depth, start := 0, 0
	args := make([]string, 0, n)
	for i, c := range src + "," {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth != 0 {
				continue
			}
			if len(args) == n {
				return nil, fmt.Errorf("expected %d arguments", n)
			}
			js, err := expr(src[start:i], e.vars)
			if err != nil {
				return nil, err
			}
			args = append(args, js)
			start = i + 1
		}
		if depth < 0 {
			return nil, fmt.Errorf("unbalanced arguments")
		}
	}
	if depth != 0 || len(args) != n {
		return nil, fmt.Errorf("expected %d arguments", n)
	}
	return args, nil
}

func (e *emitter) grid(line string) error {
	m := gridHeader.FindStringSubmatch(line)
	if m == nil || len(e.blocks) != 0 || e.MaxCells != 0 {
		return fmt.Errorf("expected one top-level grid x y (left, top, right, bottom, dx, dy) limit N")
	}
	x, y := m[1], m[2]
	if x == y || !validName(x) || !validName(y) || e.vars[x] != "" || e.vars[y] != "" {
		return fmt.Errorf("invalid grid variables")
	}
	limit, err := strconv.Atoi(m[4])
	if err != nil || limit < 1 || limit > maxCells {
		return fmt.Errorf("grid limit must be in 1..%d", maxCells)
	}
	args, err := e.args(m[3], 6)
	if err != nil {
		return err
	}
	e.MaxCells = limit
	for i, name := range []string{"left", "top", "right", "bottom", "dx", "dy"} {
		e.write("const %s = %s;", name, args[i])
		e.write("if (!Number.isFinite(%s)) throw new RangeError('invalid grid');", name)
	}
	// Include left < right in the outer guard so an empty, very tall grid
	// cannot spend unbounded time walking rows without ever consuming fuel.
	e.write("if (dx > 0 && dy > 0 && left < right) {")
	e.write("  for (let _%s = top; _%s < bottom && cells < %d; _%s += dy) {", y, y, limit, y)
	e.write("    for (let _%s = left; _%s < right && cells < %d; _%s += dx) {", x, x, limit, x)
	e.write("      cells++;")
	e.push("grid")
	e.vars[x], e.vars[y] = "_"+x, "_"+y
	return nil
}

func (e *emitter) finish() error {
	if e.Target == "animation" {
		if len(e.Outputs) == 0 {
			return fmt.Errorf("expected at least one output")
		}
		for _, name := range e.Outputs {
			e.write("out.%s = result_%s;", name, name)
		}
		e.write("return out;")
	} else {
		if e.draws == 0 {
			return fmt.Errorf("expected at least one draw command")
		}
		if e.draws*max(1, e.MaxCells) > 65536 {
			return fmt.Errorf("canvas exceeds 65536 drawing commands")
		}
		e.write("return cells;")
	}
	e.code.WriteString("}\n")
	e.closed = true
	return nil
}
