package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari5"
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
	hasDecision           bool
	blockDepth            int
	loopDepth             int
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

// EmitOptions selects which target outputs to emit and whether Go output is formatted.
type EmitOptions struct {
	Go     bool
	Rust   bool
	Format bool
	Trace  bool
}

var emptyTokens = []uint16{}

// Retained until Stage 1B migrates fari2.go and actors.go.
var (
	memoryOp = regexp.MustCompile(`^(remember|if recalled)\s+\$([a-z][a-z0-9_]*)\s+\$([a-z][a-z0-9_]*)\s+(0(?:\.[0-9]{1,17})?|1(?:\.0{1,17})?)$`)
	quoted   = regexp.MustCompile(`^([a-z][a-z0-9_]*\s*=\s*[ab]\s+<[a-z]+>)\s+"([^"]*)"(\s+@[a-z][a-z0-9_]*)?$`)
	serve    = regexp.MustCompile(`^serve\s+(/[a-zA-Z0-9/_-]*)\s+\$([a-z][a-z0-9_]*)$`)
	send     = regexp.MustCompile(`^([a-z][a-z0-9_]*)\s*=\s*([ab])\s+<([a-z]+)>([^\s]*)(?:\s+\$([a-z][a-z0-9_]*))?(?:\s+@([a-z][a-z0-9_]*))?$`)
	compare  = regexp.MustCompile(`^(if|expect)\s+([a-z][a-z0-9_]*)\s*(==|!=)\s*([a-z][a-z0-9_]*)$`)
)

// Check validates Fari source without emitting Go or Rust code.
func Check(src []byte) error {
	if fari5.IsFari5(src) {
		_, err := fari5.Compile(src, "")
		return err
	}
	if syntax.IsFari4(src) {
		return checkFari4(src)
	}
	c, err := parseSource(src)
	if err != nil {
		return err
	}
	switch {
	case c.actorProgram:
		return c.checkActors()
	case c.version >= 2 && c.usesTier1():
		return c.checkFari2()
	default:
		return nil
	}
}

// Compile preserves the single-target API for callers interested in Go.
func Compile(src []byte) ([]byte, error) {
	return CompileGo(src)
}

// CompileGo checks Fari source and emits formatted Go code.
func CompileGo(src []byte) ([]byte, error) {
	files, err := GenerateWithOptions(src, EmitOptions{Go: true, Format: true})
	if err != nil {
		return nil, err
	}
	return files.Go, nil
}

// CompileRust checks Fari source and emits Rust code.
func CompileRust(src []byte) ([]byte, error) {
	files, err := GenerateWithOptions(src, EmitOptions{Rust: true})
	if err != nil {
		return nil, err
	}
	return files.Rust, nil
}

// Generate validates all paths once and lowers the same instructions into both languages.
func Generate(src []byte) (*Sources, error) {
	return GenerateWithOptions(src, EmitOptions{Go: true, Rust: true, Format: true})
}

// GenerateTraced adds source-level execution events to the Go executable.
// Checking and source identity are identical to Generate.
func GenerateTraced(src []byte) (*Sources, error) {
	return GenerateWithOptions(src, EmitOptions{Go: true, Rust: true, Format: true, Trace: true})
}

// GenerateWithOptions validates src and emits targets requested by opt.
func GenerateWithOptions(src []byte, opt EmitOptions) (*Sources, error) {
	if fari5.IsFari5(src) {
		return generateFari5(src, opt)
	}
	if syntax.IsFari4(src) {
		return generateFari4WithOptions(src, opt)
	}
	return generateProgram(src, opt, false)
}

func generateWithExactPaths(src []byte, exactPaths bool) (*Sources, error) {
	return generateProgram(src, EmitOptions{Go: true, Rust: true, Format: true}, exactPaths)
}

func generateProgram(src []byte, opt EmitOptions, exactPaths bool) (*Sources, error) {
	c, err := parseSourceWithOptions(src, exactPaths)
	if err != nil {
		return nil, err
	}
	c.trace = opt.Trace
	var digest, source string
	if opt.Go || opt.Rust {
		sum := sha256.Sum256(src)
		digest = hex.EncodeToString(sum[:])
		source = string(src)
	}
	var files *Sources
	switch {
	case c.actorProgram:
		files, err = c.actorsWithOptions(digest, source, opt)
	case c.version >= 2 && c.usesTier1():
		files, err = emitFari2WithOptions(c, digest, source, opt)
	case opt.Go || opt.Rust:
		files, err = c.emitStreamWithOptions(digest, source, opt)
	default:
		return &Sources{SourceVersion: c.version}, nil
	}
	if err != nil {
		return nil, err
	}
	if !opt.Go && !opt.Rust {
		return &Sources{Actors: files.Actors, SourceVersion: c.version, RustUnsupported: files.RustUnsupported}, nil
	}
	if !opt.Go {
		files.Go = nil
	}
	if !opt.Rust {
		files.Rust = nil
	}
	files.Source, files.SourceSHA256, files.SourceVersion = source, digest, c.version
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
	c := &compiler{
		names:      map[string]value{},
		exactPaths: exactPaths,
		lines:      make([]line, 0, min(64, len(src)/16+1)),
	}
	lineNum := 0
	rem := src
	for len(rem) > 0 {
		lineNum++
		var raw []byte
		if nl := bytes.IndexByte(rem, '\n'); nl >= 0 {
			raw = rem[:nl]
			rem = rem[nl+1:]
		} else {
			raw = rem
			rem = nil
		}
		code := trimSpaceBytes(stripCommentBytes(raw))
		if len(code) == 0 {
			continue
		}
		if c.version == 0 {
			switch string(code) {
			case "fari 1":
				c.version = 1
				c.lim = limits.V0
				c.paths = make([]grammar.Checker, 1, 2)
			case "fari 2", "fari 3":
				c.version = int(code[5] - '0')
				c.lim = limits.V1
				c.sets = map[string]wordSet{}
				c.paths = make([]grammar.Checker, 1, 2)
				c.paths[0] = grammar.NewCheckerV1()
			default:
				return nil, fmt.Errorf("expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction")
			}
			if len(src) > c.lim.SourceBytes {
				return nil, fmt.Errorf("expected UTF-8 source up to %d MiB without NUL", c.lim.SourceBytes>>20)
			}
			continue
		}
		text := string(code)
		if len(c.lines) >= c.lim.Instructions-1 {
			return nil, line{lineNum, text}.err("program exceeds %d instructions", c.lim.Instructions)
		}
		c.lines = append(c.lines, line{lineNum, text})
	}
	if c.version == 0 {
		return nil, fmt.Errorf("expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction")
	}
	if c.version == 1 {
		if len(c.lines) > 0 {
			l := c.lines[0]
			if fw, rest := splitFirstField(l.text); fw == "input" {
				arg, tail := splitFirstField(rest)
				if arg == "" || tail != "" {
					return nil, l.err("expected input followed by default symbols")
				}
				tokens, err := c.parseGlyphs(arg, c.lim.InputSymbols)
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
		if w1, w2 := firstTwoFields(c.lines[0].text); (w1 == "when" || w1 == "spawn" || w1 == "supervisor" || w1 == "pool") && w2 != "=" {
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
		if fw, sw := firstTwoFields(l.text); (fw == "repeat" || fw == "for") && sw != "=" {
			if err := c.loop(l); err != nil {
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
		if hasKeywordSpace(l.text, "remember") || strings.HasPrefix(l.text, "if recalled") {
			if op, left, right, threshold, ok := parseMemoryOp(l.text); ok {
				for _, name := range [2]string{left, right} {
					v, err := c.payload(l, name)
					if err != nil {
						return err
					}
					if v.id == "" || v.count == 0 {
						return l.err("memory needs nonempty verified receipts")
					}
				}
				ins := &instruction{line: l, op: "remember", left: left, right: right, threshold: threshold}
				c.ir = append(c.ir, ins)
				if op == "if recalled" {
					ins.op = "if"
					if err := c.branch(l); err != nil {
						return err
					}
				}
				continue
			}
		}
		if hasKeywordSpace(l.text, "serve") {
			if path, copyName, ok := parseServe(l.text); ok {
				if c.outside != nil {
					return l.err("serve must be outside a loop")
				}
				value, err := c.payload(l, copyName)
				if err != nil {
					return err
				}
				if value.id == "" || value.count == 0 {
					return l.err("serve needs a nonempty verified receipt")
				}
				c.ir = append(c.ir, &instruction{line: l, op: "serve", name: path, copyName: copyName})
				continue
			}
		}
		if hasKeywordSpace(l.text, "if") || hasKeywordSpace(l.text, "expect") {
			if op, left, test, right, ok := parseCompare(l.text); ok {
				_, err := c.payload(l, left)
				if err != nil {
					return err
				}
				_, err = c.payload(l, right)
				if err != nil {
					return err
				}
				c.ir = append(c.ir, &instruction{line: l, op: op, left: left, test: test, right: right})
				if op == "if" {
					if err := c.branch(l); err != nil {
						return err
					}
				}
				continue
			}
		}
		pf, ok := parseFrame(l.text)
		if !ok {
			return l.err("expected name = a|b <kind> with optional symbols and @reply, if, expect, remember or serve")
		}
		if err := c.frame(l, pf); err != nil {
			return err
		}
	}
	return nil
}

// A branch has local receipt names. Forget arm-local receipts at end and
// OR-join answered flags across arms so branch checks remain linear.
func (c *compiler) branch(l line) error {
	c.blockDepth++
	err := c.branchBody(l)
	c.blockDepth--
	return err
}

func (c *compiler) branchBody(l line) error {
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
	other := make([]grammar.Checker, len(c.paths), max(2, len(c.paths)*2))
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

func (c *compiler) frame(l line, pf parsedFrame) error {
	var ins *instruction
	var err error
	if pf.isQuoted {
		var tokens []uint16
		tokens, err = textSymbolsLimit(l, pf.litText, c.lim.LiteralBytes)
		if err != nil {
			return err
		}
		ins, err = c.buildFrameTokens(l, pf.name, pf.who, pf.kind, tokens, "", pf.reply)
	} else if pf.glyphs == "" {
		ins, err = c.buildFrameTokens(l, pf.name, pf.who, pf.kind, emptyTokens, pf.copyName, pf.reply)
	} else {
		if err = c.checkBindName(l, pf.name); err != nil {
			return err
		}
		var tokens []uint16
		tokens, err = c.parseGlyphs(pf.glyphs, c.lim.FrameSymbols)
		if err != nil {
			return l.err("%v", err)
		}
		ins, err = c.buildFrameChecked(l, pf.name, pf.who, pf.kind, tokens, pf.copyName, pf.reply)
	}
	if err != nil {
		return err
	}
	c.ir = append(c.ir, ins)
	return nil
}

// buildFrame is retained until Stage 1B migrates fari2.go to buildFrameTokens.
func (c *compiler) buildFrame(l line, m []string) (*instruction, error) {
	name, who, kind, glyphs, copyName, reply := m[1], m[2], m[3], m[4], m[5], m[6]
	if err := c.checkBindName(l, name); err != nil {
		return nil, err
	}
	tokens, err := c.parseGlyphs(glyphs, c.lim.FrameSymbols)
	if err != nil {
		return nil, l.err("%v", err)
	}
	return c.buildFrameChecked(l, name, who, kind, tokens, copyName, reply)
}

func (c *compiler) buildFrameTokens(l line, name, who, kind string, tokens []uint16, copyName, reply string) (*instruction, error) {
	if err := c.checkBindName(l, name); err != nil {
		return nil, err
	}
	return c.buildFrameChecked(l, name, who, kind, tokens, copyName, reply)
}

func (c *compiler) buildFrameChecked(l line, name, who, kind string, tokens []uint16, copyName, reply string) (*instruction, error) {
	n := len(tokens)
	if copyName != "" {
		if n > 0 {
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
	id := formatHex64ID(l.num)
	for i := range c.paths {
		if err := c.paths[i].Accept(who, kind, n, ref, id); err != nil {
			return nil, l.err("%s: %v", name, err)
		}
	}
	switch kind {
	case "part":
		if c.parts == nil {
			c.parts = map[string]int{}
		}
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
	if len(s) == 0 && maxSymbols >= 0 {
		return emptyTokens, nil
	}
	if version == 3 {
		return notation.Parse64(s, maxSymbols)
	}
	return notation.ParseBounded(s, maxSymbols)
}

func textSymbols(l line, text string) ([]uint16, error) {
	return textSymbolsLimit(l, text, limits.V0.LiteralBytes)
}

func textSymbolsLimit(l line, text string, limit int) ([]uint16, error) {
	tooLong, badChar := isPrintableASCII(text, limit)
	if tooLong {
		return nil, l.err("a text frame holds at most %d ASCII bytes", limit)
	}
	if badChar {
		return nil, l.err("expected printable ASCII in literal")
	}
	if len(text) == 0 {
		return emptyTokens, nil
	}
	tokens := make([]uint16, 2*len(text))
	for i := 0; i < len(text); i++ {
		ch := text[i]
		tokens[2*i] = uint16(ch >> 4)
		tokens[2*i+1] = uint16(ch & 15)
	}
	return tokens, nil
}

func stripCommentBytes(raw []byte) []byte {
	hash := bytes.IndexByte(raw, '#')
	if hash < 0 {
		return raw
	}
	if bytes.IndexByte(raw[:hash], '"') < 0 {
		return raw[:hash]
	}
	inText := false
	for i, ch := range raw {
		if ch == '"' {
			inText = !inText
		} else if ch == '#' && !inText {
			return raw[:i]
		}
	}
	return raw
}

func trimSpaceBytes(b []byte) []byte {
	start := 0
	for start < len(b) {
		c := b[start]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			start++
			continue
		}
		if c >= utf8.RuneSelf {
			return bytes.TrimSpace(b[start:])
		}
		break
	}
	end := len(b)
	for end > start {
		c := b[end-1]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			end--
			continue
		}
		if c >= utf8.RuneSelf {
			return bytes.TrimSpace(b[start:end])
		}
		break
	}
	return b[start:end]
}

func isRegexSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\f' || b == '\n'
}

func hasKeywordSpace(s, kw string) bool {
	return len(s) > len(kw) && strings.HasPrefix(s, kw) && isRegexSpace(s[len(kw)])
}

func skipRegexSpaces(s string, pos int) (int, bool) {
	start := pos
	for pos < len(s) && isRegexSpace(s[pos]) {
		pos++
	}
	return pos, pos > start
}

func scanLowerIdent(s string, pos int) (string, int, bool) {
	if pos >= len(s) || s[pos] < 'a' || s[pos] > 'z' {
		return "", pos, false
	}
	start := pos
	pos++
	for pos < len(s) {
		b := s[pos]
		if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' {
			pos++
			continue
		}
		break
	}
	return s[start:pos], pos, true
}

func scanThreshold(s string, pos int) (string, int, bool) {
	if pos >= len(s) {
		return "", pos, false
	}
	start := pos
	switch s[pos] {
	case '0':
		pos++
		if pos < len(s) && s[pos] == '.' {
			pos++
			digits := 0
			for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
				pos++
				digits++
				if digits > 17 {
					return "", pos, false
				}
			}
			if digits == 0 {
				return "", pos, false
			}
		}
		return s[start:pos], pos, true
	case '1':
		pos++
		if pos < len(s) && s[pos] == '.' {
			pos++
			digits := 0
			for pos < len(s) && s[pos] == '0' {
				pos++
				digits++
				if digits > 17 {
					return "", pos, false
				}
			}
			if digits == 0 {
				return "", pos, false
			}
		}
		return s[start:pos], pos, true
	default:
		return "", pos, false
	}
}

func parseMemoryOp(s string) (op, left, right, threshold string, ok bool) {
	var pos int
	switch {
	case strings.HasPrefix(s, "remember"):
		op = "remember"
		pos = len("remember")
	case strings.HasPrefix(s, "if recalled"):
		op = "if recalled"
		pos = len("if recalled")
	default:
		return "", "", "", "", false
	}
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace || pos >= len(s) || s[pos] != '$' {
		return "", "", "", "", false
	}
	left, pos, ok = scanLowerIdent(s, pos+1)
	if !ok {
		return "", "", "", "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace || pos >= len(s) || s[pos] != '$' {
		return "", "", "", "", false
	}
	right, pos, ok = scanLowerIdent(s, pos+1)
	if !ok {
		return "", "", "", "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace {
		return "", "", "", "", false
	}
	threshold, pos, ok = scanThreshold(s, pos)
	if !ok || pos != len(s) {
		return "", "", "", "", false
	}
	return op, left, right, threshold, true
}

func parseServe(s string) (path, copyName string, ok bool) {
	if !strings.HasPrefix(s, "serve") {
		return "", "", false
	}
	pos, hasSpace := skipRegexSpaces(s, len("serve"))
	if !hasSpace || pos >= len(s) || s[pos] != '/' {
		return "", "", false
	}
	pathStart := pos
	pos++
	for pos < len(s) {
		b := s[pos]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '/' || b == '_' || b == '-' {
			pos++
			continue
		}
		break
	}
	path = s[pathStart:pos]
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace || pos >= len(s) || s[pos] != '$' {
		return "", "", false
	}
	copyName, pos, ok = scanLowerIdent(s, pos+1)
	if !ok || pos != len(s) {
		return "", "", false
	}
	return path, copyName, true
}

func parseCompare(s string) (op, left, test, right string, ok bool) {
	var pos int
	switch {
	case strings.HasPrefix(s, "if"):
		op = "if"
		pos = len("if")
	case strings.HasPrefix(s, "expect"):
		op = "expect"
		pos = len("expect")
	default:
		return "", "", "", "", false
	}
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace {
		return "", "", "", "", false
	}
	left, pos, ok = scanLowerIdent(s, pos)
	if !ok {
		return "", "", "", "", false
	}
	pos, _ = skipRegexSpaces(s, pos)
	if pos+2 > len(s) {
		return "", "", "", "", false
	}
	two := s[pos : pos+2]
	if two != "==" && two != "!=" {
		return "", "", "", "", false
	}
	test = two
	pos, _ = skipRegexSpaces(s, pos+2)
	right, pos, ok = scanLowerIdent(s, pos)
	if !ok || pos != len(s) {
		return "", "", "", "", false
	}
	return op, left, test, right, true
}

type parsedFrame struct {
	name     string
	who      string
	kind     string
	isQuoted bool
	litText  string
	glyphs   string
	copyName string
	reply    string
}

func parseFrame(s string) (parsedFrame, bool) {
	var pf parsedFrame
	var ok bool
	pos := 0
	pf.name, pos, ok = scanLowerIdent(s, pos)
	if !ok {
		return pf, false
	}
	pos, _ = skipRegexSpaces(s, pos)
	if pos >= len(s) || s[pos] != '=' {
		return pf, false
	}
	pos, _ = skipRegexSpaces(s, pos+1)
	if pos >= len(s) || (s[pos] != 'a' && s[pos] != 'b') {
		return pf, false
	}
	pf.who = s[pos : pos+1]
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos+1)
	if !hasSpace || pos >= len(s) || s[pos] != '<' {
		return pf, false
	}
	pos++
	kindStart := pos
	for pos < len(s) && s[pos] >= 'a' && s[pos] <= 'z' {
		pos++
	}
	if pos == kindStart || pos >= len(s) || s[pos] != '>' {
		return pf, false
	}
	pf.kind = s[kindStart:pos]
	pos++
	if pos == len(s) {
		return pf, true
	}

	if isRegexSpace(s[pos]) {
		afterSpace, _ := skipRegexSpaces(s, pos)
		if afterSpace < len(s) && s[afterSpace] == '"' {
			qStart := afterSpace + 1
			if qEndRel := strings.IndexByte(s[qStart:], '"'); qEndRel >= 0 {
				qEnd := qStart + qEndRel
				afterQuote := qEnd + 1
				if afterQuote == len(s) {
					pf.isQuoted = true
					pf.litText = s[qStart:qEnd]
					return pf, true
				}
				if isRegexSpace(s[afterQuote]) {
					atPos, _ := skipRegexSpaces(s, afterQuote)
					if atPos < len(s) && s[atPos] == '@' {
						if reply, endPos, ok := scanLowerIdent(s, atPos+1); ok && endPos == len(s) {
							pf.isQuoted = true
							pf.litText = s[qStart:qEnd]
							pf.reply = reply
							return pf, true
						}
					}
				}
			}
		}
	}

	gStart := pos
	for pos < len(s) && !isRegexSpace(s[pos]) {
		pos++
	}
	pf.glyphs = s[gStart:pos]
	if pos < len(s) {
		pos, hasSpace = skipRegexSpaces(s, pos)
		if !hasSpace || pos >= len(s) {
			return pf, false
		}
		if s[pos] == '$' {
			pf.copyName, pos, ok = scanLowerIdent(s, pos+1)
			if !ok {
				return pf, false
			}
			if pos < len(s) {
				pos, hasSpace = skipRegexSpaces(s, pos)
				if !hasSpace || pos >= len(s) {
					return pf, false
				}
			}
		}
		if pos < len(s) {
			if s[pos] != '@' {
				return pf, false
			}
			pf.reply, pos, ok = scanLowerIdent(s, pos+1)
			if !ok {
				return pf, false
			}
		}
		if pos != len(s) {
			return pf, false
		}
	}
	return pf, true
}
