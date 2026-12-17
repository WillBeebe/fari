// Package compiler type checks Fari source and emits Go and Rust programs.
// It never evaluates source as host code, shells out or opens a handset.
package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

var MaxSource = limits.V0.SourceBytes

type line struct {
	num  int
	text string
}

func (l line) err(f string, args ...any) error {
	return fmt.Errorf("line %d: %s", l.num, fmt.Sprintf(f, args...))
}

// Synthetic IDs are used only by the static wire checker. At runtime each
// reference comes from the signed receipt of that particular execution.
type value struct {
	id, kind   string
	count      int
	vkind      valKind
	definition *instruction
}

type compiler struct {
	version               int
	lim                   limits.Limits
	exactPaths            bool
	trace                 bool
	inputLine             int
	defaults              []uint16
	namedInputs           []namedInput
	sets                  map[string]wordSet
	setOrder              []string
	actorProgram          bool
	ir                    []*instruction
	lines                 []line
	paths                 []grammar.Checker
	names                 map[string]value
	parts                 map[string]int
	branches, sends, work int
	memory                string
	outside               map[string]value
}

var (
	memoryOp = regexp.MustCompile(`^(remember|if recalled)\s+\$([a-z][a-z0-9_]*)\s+\$([a-z][a-z0-9_]*)\s+(0(?:\.[0-9]{1,17})?|1(?:\.0{1,17})?)$`)
	quoted   = regexp.MustCompile(`^([a-z][a-z0-9_]*\s*=\s*[ab]\s+<[a-z]+>)\s+"([^"]*)"(\s+@[a-z][a-z0-9_]*)?$`)
	serve    = regexp.MustCompile(`^serve\s+(/[a-zA-Z0-9/_-]*)\s+\$([a-z][a-z0-9_]*)$`)
	send     = regexp.MustCompile(`^([a-z][a-z0-9_]*)\s*=\s*([ab])\s+<([a-z]+)>([^\s]*)(?:\s+\$([a-z][a-z0-9_]*))?(?:\s+@([a-z][a-z0-9_]*))?$`)
	compare  = regexp.MustCompile(`^(if|expect)\s+([a-z][a-z0-9_]*)\s*(==|!=)\s*([a-z][a-z0-9_]*)$`)
)

// Compile preserves the single-target API for callers interested in Go.
func Compile(src []byte) ([]byte, error) {
	files, err := Generate(src)
	if err != nil {
		return nil, err
	}
	return files.Go, nil
}

// Generate validates all paths once and lowers the same instructions into both languages.
func Generate(src []byte) (*Sources, error) {
	return generate(src, false, false)
}

// GenerateTraced adds source-level execution events to the Go executable.
// Checking and source identity are identical to Generate.
func GenerateTraced(src []byte) (*Sources, error) {
	return generate(src, false, true)
}

func generateWithExactPaths(src []byte, exactPaths bool) (*Sources, error) {
	return generate(src, exactPaths, false)
}

func generate(src []byte, exactPaths, trace bool) (*Sources, error) {
	c, err := parseSourceWithOptions(src, exactPaths)
	if err != nil {
		return nil, err
	}
	c.trace = trace
	digest := fmt.Sprintf("%x", sha256.Sum256(src))
	source := string(src)
	var files *Sources
	switch {
	case c.actorProgram:
		files, err = c.actors(digest, source)
	case c.version >= 2 && c.usesTier1():
		files, err = emitFari2(c, digest, source)
	default:
		files, err = c.emitStream(digest, source)
	}
	if err != nil {
		return nil, err
	}
	files.Source, files.SourceSHA256 = source, digest
	return files, nil
}

// parseSource checks all stream paths before any backend emits code. Actors
// have their own grammar and are handed off after the common declarations.
func parseSource(src []byte) (*compiler, error) {
	return parseSourceWithOptions(src, false)
}

func parseSourceWithOptions(src []byte, exactPaths bool) (*compiler, error) {
	if len(src) > limits.V1.SourceBytes || !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return nil, fmt.Errorf("expected UTF-8 source up to %d MiB without NUL", limits.V1.SourceBytes>>20)
	}
	c := &compiler{names: map[string]value{}, parts: map[string]int{}, sets: map[string]wordSet{}, exactPaths: exactPaths}
	i := 0
	for raw := range bytes.Lines(src) {
		i++
		code := stripComment(string(raw))
		if code = strings.TrimSpace(code); code != "" {
			if len(c.lines) == 0 {
				switch code {
				case "fari 1":
					c.version = 1
					c.lim = limits.V0
					c.paths = []grammar.Checker{{}}
				case "fari 2", "fari 3":
					c.version = int(code[5] - '0')
					c.lim = limits.V1
					c.paths = []grammar.Checker{grammar.NewCheckerV1()}
				default:
					return nil, fmt.Errorf("expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction")
				}
				if len(src) > c.lim.SourceBytes {
					return nil, fmt.Errorf("expected UTF-8 source up to %d MiB without NUL", c.lim.SourceBytes>>20)
				}
			} else if len(c.lines) >= c.lim.Instructions {
				return nil, line{i, code}.err("program exceeds %d instructions", c.lim.Instructions)
			}
			c.lines = append(c.lines, line{i, code})
		}
	}
	if len(c.lines) == 0 {
		return nil, fmt.Errorf("expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction")
	}
	c.lines = c.lines[1:]
	if c.version == 1 {
		if len(c.lines) > 0 {
			l := c.lines[0]
			f := strings.Fields(l.text)
			if f[0] == "input" {
				if len(f) != 2 {
					return nil, l.err("expected input followed by default symbols")
				}
				tokens, err := c.parseGlyphs(f[1], c.lim.InputSymbols)
				if err != nil {
					return nil, l.err("%v", err)
				}
				// Check every path against the longest possible replacement input.
				c.names["input"] = value{count: c.lim.InputSymbols}
				c.defaults = tokens
				c.inputLine = l.num
				c.lines = c.lines[1:]
			}
		}
	} else {
		if err := c.parseInputs(); err != nil {
			return nil, err
		}
	}
	if err := c.declaration(); err != nil {
		return nil, err
	}
	if c.version >= 2 {
		if err := c.parseSets(); err != nil {
			return nil, err
		}
	}
	if len(c.lines) > 0 {
		first := strings.Fields(c.lines[0].text)
		if (first[0] == "when" || first[0] == "spawn" || first[0] == "supervisor" || first[0] == "pool") && (len(first) < 2 || first[1] != "=") {
			if c.defaults != nil || len(c.namedInputs) > 0 {
				return nil, c.lines[0].err("actor programs use messages instead of input")
			}
			if len(c.sets) > 0 {
				return nil, c.lines[0].err("set and phrases declarations are not yet supported in actor programs")
			}
			c.actorProgram = true
			return c, nil
		}
	}
	if err := c.block(); err != nil {
		return nil, err
	}
	if len(c.lines) > 0 {
		return nil, c.lines[0].err("unexpected %s", c.lines[0].text)
	}
	if err := c.finish(); err != nil {
		return nil, fmt.Errorf("at end of program: %w", err)
	}
	if c.sends == 0 {
		return nil, fmt.Errorf("expected at least one frame")
	}
	return c, nil
}

func (c *compiler) finish() error {
	for i := range c.paths {
		if err := c.paths[i].Finish(); err != nil {
			return err
		}
	}
	return nil
}

func (c *compiler) payload(l line, name string) (value, error) {
	v, ok := c.names[name]
	if !ok {
		return v, l.err("unknown payload %q", name)
	}
	if v.kind == "part" || v.kind == "cancel" {
		return v, l.err("cannot read provisional or cancelled payload %q", name)
	}
	if v.definition != nil {
		v.definition.used = true
	}
	return v, nil
}

func (c *compiler) block() error {
	for len(c.lines) > 0 {
		l := c.lines[0]
		if l.text == "else" || l.text == "end" {
			return nil
		}
		c.lines = c.lines[1:]
		if f := strings.Fields(l.text); (f[0] == "repeat" || f[0] == "for") && (len(f) < 2 || f[1] != "=") {
			if err := c.loop(l, f); err != nil {
				return err
			}
			continue
		}
		c.work++
		if c.work > c.lim.ExpandedWork {
			return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
		}
		if l.text == "break" {
			if c.outside == nil {
				return l.err("break requires a loop")
			}
			if err := c.finish(); err != nil {
				return l.err("finish streams before break: %v", err)
			}
			if len(c.lines) > 0 && c.lines[0].text != "end" && c.lines[0].text != "else" {
				return l.err("unreachable statement after break")
			}
			c.ir = append(c.ir, &instruction{line: l, op: "break"})
			continue
		}
		if c.version >= 2 {
			handled, err := c.parseFari2Stmt(l)
			if err != nil {
				return err
			}
			if handled {
				continue
			}
		}
		if m := memoryOp.FindStringSubmatch(l.text); m != nil {
			for _, name := range m[2:4] {
				v, err := c.payload(l, name)
				if err != nil {
					return err
				}
				if v.id == "" || v.count == 0 {
					return l.err("memory needs nonempty verified receipts")
				}
			}
			ins := &instruction{line: l, op: "remember", left: m[2], right: m[3], threshold: m[4]}
			c.ir = append(c.ir, ins)
			if m[1] == "if recalled" {
				ins.op = "if"
				if err := c.branch(l); err != nil {
					return err
				}
			}
			continue
		}
		if m := serve.FindStringSubmatch(l.text); m != nil {
			if c.outside != nil {
				return l.err("serve must be outside a loop")
			}
			value, err := c.payload(l, m[2])
			if err != nil {
				return err
			}
			if value.id == "" || value.count == 0 {
				return l.err("serve needs a nonempty verified receipt")
			}
			c.ir = append(c.ir, &instruction{line: l, op: "serve", name: m[1], copyName: m[2]})
			continue
		}
		if m := compare.FindStringSubmatch(l.text); m != nil {
			_, err := c.payload(l, m[2])
			if err != nil {
				return err
			}
			_, err = c.payload(l, m[4])
			if err != nil {
				return err
			}
			c.ir = append(c.ir, &instruction{line: l, op: m[1], left: m[2], test: m[3], right: m[4]})
			if m[1] == "if" {
				if err := c.branch(l); err != nil {
					return err
				}
			}
			continue
		}
		// A literal is encoded exactly once. Its text can never introduce a
		// frame kind, reference, comment or host-language instruction.
		if q := quoted.FindStringSubmatch(l.text); q != nil {
			tokens, err := textSymbolsLimit(l, q[2], c.lim.LiteralBytes)
			if err != nil {
				return err
			}
			l.text = q[1] + notation.Spell(tokens) + q[3]
		}
		m := send.FindStringSubmatch(l.text)
		if m == nil {
			return l.err("expected name = a|b <kind> with optional symbols and @reply, if, expect, remember or serve")
		}
		if err := c.frame(l, m); err != nil {
			return err
		}
	}
	return nil
}

// A branch has local receipt names. Forget arm-local receipts at end and
// OR-join answered flags across arms so branch checks remain linear.
func (c *compiler) branch(l line) error {
	c.branches++
	if c.branches > c.lim.StreamIfs {
		if c.lim.StreamIfs == limits.V0.StreamIfs {
			return l.err("at most six if statements per program")
		}
		return l.err("at most %d if statements per program", c.lim.StreamIfs)
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams before if: %v", err)
	}
	other := make([]grammar.Checker, len(c.paths))
	for i := range c.paths {
		other[i] = c.paths[i].Clone()
	}
	outer := c.names
	arm := func() error {
		c.names = maps.Clone(outer)
		before := len(c.lines)
		if err := c.block(); err != nil {
			return err
		}
		if len(c.lines) == before {
			return l.err("empty branch")
		}
		if err := c.finish(); err != nil {
			return l.err("finish streams inside branch: %v", err)
		}
		return nil
	}
	if err := arm(); err != nil {
		return err
	}
	if len(c.lines) > 0 && c.lines[0].text == "else" {
		c.ir = append(c.ir, &instruction{op: "else"})
		c.lines = c.lines[1:]
		c.paths, other = other, c.paths
		if err := arm(); err != nil {
			return err
		}
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return l.err("missing end for if")
	}
	c.lines = c.lines[1:]
	c.ir = append(c.ir, &instruction{op: "end"})
	if err := c.mergePaths(append(c.paths, other...), outer, l); err != nil {
		return err
	}
	c.names = outer
	return nil
}

func (c *compiler) frame(l line, m []string) error {
	ins, err := c.buildFrame(l, m)
	if err != nil {
		return err
	}
	c.ir = append(c.ir, ins)
	return nil
}

func (c *compiler) buildFrame(l line, m []string) (*instruction, error) {
	name, who, kind, glyphs, copyName, reply := m[1], m[2], m[3], m[4], m[5], m[6]
	if err := c.checkBindName(l, name); err != nil {
		return nil, err
	}
	tokens, err := c.parseGlyphs(glyphs, c.lim.FrameSymbols)
	if err != nil {
		return nil, l.err("%v", err)
	}
	n := len(tokens)
	if copyName != "" {
		if glyphs != "" {
			return nil, l.err("choose literal symbols or a $payload")
		}
		v, err := c.payload(l, copyName)
		if err != nil {
			return nil, err
		}
		n = v.count
	}
	ref := ""
	if reply != "" {
		if _, outer := c.outside[reply]; outer && kind == "clarify" {
			return nil, l.err("a loop must answer only questions created in this iteration")
		}
		prior, ok := c.names[reply]
		if !ok || prior.id == "" {
			return nil, l.err("unknown receipt @%s", reply)
		}
		ref = prior.id
		prior.definition.used = true
	}
	id := fmt.Sprintf("%064x", l.num)
	for i := range c.paths {
		if err := c.paths[i].Accept(who, kind, n, ref, id); err != nil {
			return nil, l.err("%s: %v", name, err)
		}
	}
	switch kind {
	case "part":
		c.parts[who] += n
	case "end":
		n += c.parts[who]
		delete(c.parts, who)
	case "cancel":
		delete(c.parts, who)
	}
	ins := &instruction{line: l, op: "send", name: name, who: who, kind: kind, tokens: tokens, copyName: copyName, reply: reply}
	c.names[name] = value{id: id, kind: kind, count: n, vkind: kindUntagged, definition: ins}
	c.sends++
	return ins, nil
}

func (c *compiler) parseGlyphs(s string, maxSymbols int) ([]uint16, error) {
	return parseGlyphsVersion(s, maxSymbols, c.version)
}

func parseGlyphsVersion(s string, maxSymbols, version int) ([]uint16, error) {
	if version == 3 {
		return notation.Parse64(s, maxSymbols)
	}

	return notation.ParseBounded(s, maxSymbols)
}

func textSymbols(l line, text string) ([]uint16, error) {
	return textSymbolsLimit(l, text, limits.V0.LiteralBytes)
}

func textSymbolsLimit(l line, text string, limit int) ([]uint16, error) {
	if len(text) > limit {
		return nil, l.err("a text frame holds at most %d ASCII bytes", limit)
	}
	tokens := make([]uint16, 0, 2*len(text))
	for _, ch := range text {
		if ch < 32 || ch > 126 || ch == '"' {
			return nil, l.err("expected printable ASCII in literal")
		}
		hi, lo := notation.ByteSymbols(byte(ch))
		tokens = append(tokens, hi, lo)
	}
	return tokens, nil
}

func stripComment(s string) string {
	inText := false
	for i, r := range s {
		if r == '"' {
			inText = !inText
		}
		if r == '#' && !inText {
			return s[:i]
		}
	}
	return s
}
