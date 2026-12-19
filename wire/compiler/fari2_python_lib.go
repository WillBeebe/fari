// Legacy Fari 1/2/3 stdlib-only Python 3.11+ library emitter with
// frozen slotted Input/Result dataclasses, full Tier 1/2 semantics,
// multi-decision support, optional .pyi stubs, and WSGI/ASGI/HTTP route adapters.

package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// PythonLibraryOptions configures CompilePythonLibrary for Fari 1/2/3 programs.
type PythonLibraryOptions struct {
	Package      string // Optional Python package/module label.
	Function     string // Base function name (defaults to "run").
	Route        string // Optional single serve route to return directly.
	RouteAdapter string // Optional serve-route adapter: "", "wsgi", "asgi", or "http".
	Async        bool   // Emit async wrapper coroutines alongside sync functions.
	Stubs        bool   // Populate PythonLibraryOutput.Stubs with .pyi stubs.
}

// PythonLibraryOutput holds generated Python 3.11+ code, optional .pyi stubs,
// and the source SHA-256 hex digest.
type PythonLibraryOutput struct {
	Code         []byte
	Stubs        []byte
	SourceSHA256 string
}

var py2IdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var py2Keywords = map[string]bool{
	"False": true, "None": true, "True": true,
	"and": true, "as": true, "assert": true, "async": true, "await": true,
	"break": true, "class": true, "continue": true, "def": true, "del": true,
	"elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true,
	"is": true, "lambda": true, "nonlocal": true, "not": true, "or": true,
	"pass": true, "raise": true, "return": true, "try": true, "while": true,
	"with": true, "yield": true,
}

func py2ValidPkg(pkg string) bool {
	if pkg == "" {
		return true
	}
	for _, seg := range strings.Split(pkg, ".") {
		if seg == "" || !py2IdentRe.MatchString(seg) || py2Keywords[seg] {
			return false
		}
	}
	return true
}

func py2Ident(s string) string {
	if s == "" {
		return "v"
	}
	var b strings.Builder
	for i, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if i == 0 && r >= '0' && r <= '9' {
			b.WriteByte('_')
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "v"
	}
	if py2Keywords[out] {
		out += "_"
	}
	return out
}

func py2Snake(s string) string {
	if s == "" {
		return "run"
	}
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1])) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	if out == "" {
		out = "run"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	if py2Keywords[out] {
		out += "_"
	}
	return out
}

func py2Pascal(s string) string {
	parts := strings.Split(py2Snake(s), "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		rs := []rune(p)
		rs[0] = unicode.ToUpper(rs[0])
		b.WriteString(string(rs))
	}
	out := b.String()
	if out == "" {
		return "Run"
	}
	if py2Keywords[out] {
		out += "_"
	}
	return out
}

func py2Quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func py2TupleInts(toks []uint16) string {
	if len(toks) == 0 {
		return "()"
	}
	parts := make([]string, len(toks))
	for i, t := range toks {
		parts[i] = strconv.FormatUint(uint64(t), 10)
	}
	if len(parts) == 1 {
		return "(" + parts[0] + ",)"
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// CompilePythonLibrary compiles a stateless Fari 1, 2, or 3 source program into
// deterministic, stdlib-only Python 3.11+ code (plus optional .pyi stubs and
// optional WSGI/ASGI/BaseHTTPRequestHandler serve-route adapters).
func CompilePythonLibrary(src []byte, opt PythonLibraryOptions) (*PythonLibraryOutput, error) {
	if syntax.IsFari4(src) {
		return nil, fmt.Errorf("fari 4 source must be compiled via fari4.CompilePython")
	}
	if !py2ValidPkg(opt.Package) {
		return nil, fmt.Errorf("invalid Python package identifier %q", opt.Package)
	}
	switch opt.RouteAdapter {
	case "", "wsgi", "asgi", "http":
	default:
		return nil, fmt.Errorf("unsupported -route-adapter %q (want wsgi, asgi, or http)", opt.RouteAdapter)
	}
	fnBase := opt.Function
	if fnBase == "" {
		fnBase = "run"
	}
	fnBase = py2Snake(fnBase)
	if !py2IdentRe.MatchString(fnBase) || py2Keywords[fnBase] {
		return nil, fmt.Errorf("invalid Python function name %q", opt.Function)
	}

	c, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	if c.actorProgram {
		return nil, fmt.Errorf("actor programs require the executable target")
	}
	if c.version >= 2 && c.usesTier1() {
		if err := c.checkFari2(); err != nil {
			return nil, err
		}
	}

	sum := sha256.Sum256(src)
	shaHex := hex.EncodeToString(sum[:])

	e := &py2Emitter{
		c:        c,
		opt:      opt,
		fnBase:   fnBase,
		shaHex:   shaHex,
		maxSym:   notation.MaxSymbol,
		maxFrame: c.lim.FrameSymbols,
		maxStr:   limits.V1.InputTextBytes,
		sets:     c.sets,
		refrains: make(map[string]*refrainDecl),
	}
	if c.version >= 3 {
		e.maxSym = notation.MaxSymbol64
	}
	if e.maxFrame <= 0 {
		e.maxFrame = limits.V1.FrameSymbols
	}

	if err := e.emitAll(); err != nil {
		return nil, err
	}
	out := &PythonLibraryOutput{
		Code:         bytes.Clone(e.out.Bytes()),
		SourceSHA256: shaHex,
	}
	if opt.Stubs {
		out.Stubs = bytes.Clone(e.stubs.Bytes())
	}
	return out, nil
}

type py2UnitMeta struct {
	fnName      string
	clsPrefix   string
	namedInputs []namedInput
	defaults    []uint16
	routes      []routeField
	allPaths    []string
	boolRoutes  map[string]bool
	hasRuling   bool
	rulingBool  bool
	hasRecourse bool
	directRoute string
}

type py2Emitter struct {
	c        *compiler
	opt      PythonLibraryOptions
	fnBase   string
	shaHex   string
	maxSym   uint16
	maxFrame int
	maxStr   int

	sets       map[string]wordSet
	localSets  map[string]wordSet
	refrains   map[string]*refrainDecl
	refOrder   []string
	units      []py2UnitMeta
	exports    []string
	tmpSeq     int
	out        bytes.Buffer
	stubs      bytes.Buffer
	curRoutes  map[string]string
	curBoolRts map[string]bool
	curRulBool bool
	curDirect  string
}

func (e *py2Emitter) fresh(prefix string) string {
	e.tmpSeq++
	return fmt.Sprintf("_%s_%d", prefix, e.tmpSeq)
}

func (e *py2Emitter) addExport(sym string) {
	for _, x := range e.exports {
		if x == sym {
			return
		}
	}
	e.exports = append(e.exports, sym)
}

func (e *py2Emitter) emitAll() error {
	decisions, err := extractDecisions(e.c.ir)
	if err != nil {
		return err
	}
	if len(decisions) > 0 && e.opt.Route != "" {
		return fmt.Errorf("-route cannot be used with a file containing decision blocks")
	}

	// Collect all refrains reachable in the file.
	e.collectRefrains(e.c.ir)
	for _, d := range decisions {
		e.collectRefrains(d.body)
	}

	e.emitHeader()
	e.emitRuntimeHelpers()
	e.emitWordSets(e.c.sets, "")

	if len(decisions) == 0 {
		u, err := e.emitUnit(e.fnBase, e.opt.Route, e.c.defaults, e.c.namedInputs, e.c.ir, nil)
		if err != nil {
			return err
		}
		e.units = append(e.units, u)
	} else {
		seenFn := map[string]bool{}
		for _, d := range decisions {
			fn := py2Snake(d.name)
			if seenFn[fn] {
				return fmt.Errorf("duplicate Python decision name %q", fn)
			}
			seenFn[fn] = true
			if len(d.localSets) > 0 {
				e.emitWordSets(d.localSets, fn+"_")
			}
			u, err := e.emitUnit(fn, "", d.defaults, d.namedInputs, d.body, d.localSets)
			if err != nil {
				return fmt.Errorf("decision %s: %w", d.name, err)
			}
			e.units = append(e.units, u)
		}
	}

	if err := e.emitRefrainDefs(); err != nil {
		return err
	}

	if e.opt.RouteAdapter != "" {
		if err := e.emitRouteAdapter(); err != nil {
			return err
		}
	}

	e.emitExports()
	if e.opt.Stubs {
		e.emitStubs()
	}
	return nil
}

func (e *py2Emitter) collectRefrains(ir []*instruction) {
	for _, ins := range ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			r := ins.matchRows[0].refrain
			if _, ok := e.refrains[r.name]; !ok {
				e.refrains[r.name] = r
				e.refOrder = append(e.refOrder, r.name)
			}
		}
		if ins.op == "_refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].scope != nil {
			for _, r := range ins.matchRows[0].scope.refrains {
				if _, ok := e.refrains[r.name]; !ok {
					e.refrains[r.name] = r
					e.refOrder = append(e.refOrder, r.name)
				}
			}
		}
		for _, row := range ins.matchRows {
			if row.stmt != nil {
				e.collectRefrains([]*instruction{row.stmt})
			}
			if len(row.body) > 0 {
				e.collectRefrains(row.body)
			}
		}
	}
}

func (e *py2Emitter) emitHeader() {
	fmt.Fprintf(&e.out, "# Code generated by faric from Fari source %d. DO NOT EDIT.\n", e.c.version)
	fmt.Fprintf(&e.out, "# Source SHA256: %s\n\n", e.shaHex)
	e.out.WriteString("from __future__ import annotations\n\n")
	if e.opt.RouteAdapter == "http" {
		e.out.WriteString("import json\n")
		e.out.WriteString("from http.server import BaseHTTPRequestHandler\n")
		e.out.WriteString("from urllib.parse import parse_qs, urlsplit\n")
	} else if e.opt.RouteAdapter == "wsgi" || e.opt.RouteAdapter == "asgi" {
		e.out.WriteString("import json\n")
		e.out.WriteString("from urllib.parse import parse_qs\n")
	}
	e.out.WriteString("from dataclasses import dataclass, field\n")
	e.out.WriteString("from typing import Any, Callable, Final, Literal, Mapping, Sequence\n\n")

	fmt.Fprintf(&e.out, "FARI_TARGET: Final[Literal[\"python\"]] = \"python\"\n")
	fmt.Fprintf(&e.out, "FARI_VERSION: Final[int] = %d\n", e.c.version)
	if e.opt.Package != "" {
		fmt.Fprintf(&e.out, "FARI_PACKAGE: Final[str] = %s\n", py2Quote(e.opt.Package))
		e.addExport("FARI_PACKAGE")
	}
	fmt.Fprintf(&e.out, "SOURCE_SHA256: Final[str] = %s\n\n", py2Quote(e.shaHex))

	e.addExport("FARI_TARGET")
	e.addExport("FARI_VERSION")
	e.addExport("SOURCE_SHA256")
	e.addExport("FariError")
	e.addExport("FariValidationError")
	e.addExport("FariRuntimeError")
}

func (e *py2Emitter) emitRuntimeHelpers() {
	e.out.WriteString(`class FariError(Exception):
    """Base error for Fari 1/2/3 Python libraries."""


class FariValidationError(FariError):
    """Raised when an input value violates a Fari symbol, integer, or ASCII constraint."""


class FariRuntimeError(FariError):
    """Raised on Fari expect/fail, overflow, underflow, division by zero, or route errors."""


_F2_U64_MAX: Final[int] = 18446744073709551615
`)
	fmt.Fprintf(&e.out, "_F2_MAX_SYM: Final[int] = %d\n", e.maxSym)
	fmt.Fprintf(&e.out, "_F2_MAX_FRAME: Final[int] = %d\n", e.maxFrame)
	fmt.Fprintf(&e.out, "_F2_MAX_TEXT: Final[int] = %d\n\n", e.maxStr)

	e.out.WriteString(`def _f2_check_word(w: Sequence[int], field_name: str = "input") -> tuple[int, ...]:
    if isinstance(w, (str, bytes)):
        raise FariValidationError(f"{field_name}: expected sequence of glyph ints, got {type(w).__name__}")
    out: list[int] = []
    for sym in w:
        if isinstance(sym, bool) or not isinstance(sym, int) or sym < 0 or sym > _F2_MAX_SYM:
            raise FariValidationError(f"{field_name}: symbol {sym!r} outside [0, {_F2_MAX_SYM}]")
        out.append(sym)
    if len(out) > _F2_MAX_FRAME:
        raise FariValidationError(f"{field_name}: length {len(out)} exceeds {_F2_MAX_FRAME}")
    return tuple(out)


def _f2_check_u64(v: int, field_name: str = "input") -> int:
    if isinstance(v, bool) or not isinstance(v, int) or v < 0 or v > _F2_U64_MAX:
        raise FariValidationError(f"{field_name}: expected uint64, got {v!r}")
    return v


def _f2_check_bool(v: bool, field_name: str = "input") -> bool:
    if not isinstance(v, bool):
        raise FariValidationError(f"{field_name}: expected bool, got {type(v).__name__}")
    return v


def _f2_validate_text(s: str, field_name: str = "input") -> str:
    if not isinstance(s, str):
        raise FariValidationError(f"{field_name}: expected str, got {type(s).__name__}")
    if len(s) > _F2_MAX_TEXT:
        raise FariValidationError(f"{field_name}: string input exceeds {_F2_MAX_TEXT} ASCII bytes")
    for ch in s:
        code = ord(ch)
        if code < 32 or code > 126:
            raise FariValidationError(f"{field_name}: expected printable ASCII in string input")
    return s


def _f2_encode_u64(n: int) -> tuple[int, ...]:
    n = _f2_check_u64(n, "uint64")
    if n == 0:
        return (0,)
    nibbles: list[int] = []
    while n > 0:
        nibbles.append(n & 15)
        n >>= 4
    nibbles.reverse()
    return tuple(nibbles)


def _f2_decode_u64(w: tuple[int, ...]) -> int:
    if len(w) == 0 or len(w) > 16 or (len(w) > 1 and w[0] == 0):
        raise FariRuntimeError("expected canonical unsigned integer")
    n = 0
    for s in w:
        if s < 0 or s > 15:
            raise FariRuntimeError("expected canonical unsigned integer")
        n = (n << 4) | s
    return n


def _f2_encode_text(s: str) -> tuple[int, ...]:
    _f2_validate_text(s)
    out: list[int] = []
    for ch in s:
        c = ord(ch)
        out.append(c >> 4)
        out.append(c & 15)
    return tuple(out)


def _f2_encode_ascii_raw(s: str) -> tuple[int, ...]:
    out: list[int] = []
    for ch in s:
        c = ord(ch)
        if c < 32 or c > 126:
            c = ord("?")
        out.append(c >> 4)
        out.append(c & 15)
    return tuple(out)


def _f2_decode_text(w: tuple[int, ...]) -> str:
    if len(w) % 2 != 0:
        raise FariRuntimeError("expected printable ASCII")
    chars: list[str] = []
    for i in range(0, len(w), 2):
        hi, lo = w[i], w[i + 1]
        if hi < 0 or hi > 15 or lo < 0 or lo > 15:
            raise FariRuntimeError("expected printable ASCII")
        c = (hi << 4) | lo
        if c < 32 or c > 126:
            raise FariRuntimeError("expected printable ASCII")
        chars.append(chr(c))
    return "".join(chars)


def _f2_encode_bool(b: bool) -> tuple[int, ...]:
    return (1,) if b else (0,)


def _f2_decode_bool(w: tuple[int, ...]) -> bool:
    if w == (1,):
        return True
    if w == (0,):
        return False
    raise FariRuntimeError("expected boolean")


def _f2_add(a: int, b: int) -> int:
    r = a + b
    if r > _F2_U64_MAX:
        raise FariRuntimeError("integer overflow in plus")
    return r


def _f2_sub(a: int, b: int) -> int:
    if a < b:
        raise FariRuntimeError("integer underflow in minus")
    return a - b


def _f2_mul(a: int, b: int) -> int:
    r = a * b
    if r > _F2_U64_MAX:
        raise FariRuntimeError("integer overflow in times")
    return r


def _f2_div(a: int, b: int) -> int:
    if b == 0:
        raise FariRuntimeError("division by zero")
    return a // b


def _f2_pct(p: int, total: int) -> int:
    return (p * total) // 100


def _f2_first_of(s: str) -> str:
    parts = s.split(" ")
    for p in parts:
        if p:
            return p
    return ""


def _f2_after(s: str) -> str:
    parts = [p for p in s.split(" ") if p]
    if len(parts) <= 1:
        return ""
    return " ".join(parts[1:])


def _f2_count_of(s: str) -> int:
    return sum(1 for p in s.split(" ") if p)


def _f2_set_match(op: str, s: str, members: tuple[str, ...], member_set: frozenset[str]) -> bool:
    if op == "in":
        return s in member_set
    if op == "any_in":
        return any(tok in member_set for tok in s.split(" ") if tok)
    if op == "all_in":
        toks = [tok for tok in s.split(" ") if tok]
        return len(toks) > 0 and all(tok in member_set for tok in toks)
    if op == "none_in":
        return all(tok not in member_set for tok in s.split(" ") if tok)
    if op == "starts":
        return any(s.startswith(m) for m in members)
    if op == "ends":
        return any(s.endswith(m) for m in members)
    if op == "contains":
        return any(m in s for m in members)
    raise FariRuntimeError(f"unsupported set operator {op!r}")


def _f2_best_of(
    candidates: list[tuple[tuple[int, ...], int]],
    highest: bool,
    tiebreak: str,
) -> tuple[int, ...]:
    best_word, best_score = candidates[0]
    tied = False
    for w, sc in candidates[1:]:
        better = sc > best_score if highest else sc < best_score
        if better:
            best_word, best_score = w, sc
            tied = False
        elif sc == best_score:
            if tiebreak == "last":
                best_word = w
            elif tiebreak == "lexical":
                if w < best_word:
                    best_word = w
            elif tiebreak == "fail":
                tied = True
    if tied and tiebreak == "fail":
        raise FariRuntimeError("tie in best of")
    return best_word


`)
}

func (e *py2Emitter) emitWordSets(sets map[string]wordSet, prefix string) {
	if len(sets) == 0 {
		return
	}
	names := make([]string, 0, len(sets))
	for k := range sets {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		ws := sets[name]
		tupName := "_F2_SET_TUP_" + prefix + py2Ident(name)
		fsName := "_F2_SET_FS_" + prefix + py2Ident(name)
		quoted := make([]string, len(ws.members))
		for i, m := range ws.members {
			quoted[i] = py2Quote(m)
		}
		tupLit := "()"
		if len(quoted) == 1 {
			tupLit = "(" + quoted[0] + ",)"
		} else if len(quoted) > 1 {
			tupLit = "(" + strings.Join(quoted, ", ") + ")"
		}
		fmt.Fprintf(&e.out, "%s: Final[tuple[str, ...]] = %s\n", tupName, tupLit)
		fmt.Fprintf(&e.out, "%s: Final[frozenset[str]] = frozenset(%s)\n", fsName, tupName)
	}
	e.out.WriteByte('\n')
}

func (e *py2Emitter) setVarsFor(name string) (string, string) {
	if e.localSets != nil {
		if _, ok := e.localSets[name]; ok {
			p := e.curLocalPrefix()
			return "_F2_SET_TUP_" + p + py2Ident(name), "_F2_SET_FS_" + p + py2Ident(name)
		}
	}
	return "_F2_SET_TUP_" + py2Ident(name), "_F2_SET_FS_" + py2Ident(name)
}

func (e *py2Emitter) curLocalPrefix() string {
	if len(e.units) > 0 {
		return e.units[len(e.units)-1].fnName + "_"
	}
	return ""
}

func (e *py2Emitter) emitUnit(fnName, route string, defaults []uint16, namedInputs []namedInput, ir []*instruction, localSets map[string]wordSet) (py2UnitMeta, error) {
	prevLocal := e.localSets
	e.localSets = localSets
	defer func() { e.localSets = prevLocal }()

	routes, paths, boolRoutes, err := collectAndCheckRoutes(ir)
	if err != nil {
		return py2UnitMeta{}, err
	}
	if route != "" && routes[route] == "" {
		return py2UnitMeta{}, fmt.Errorf("no serve instruction for route %q", route)
	}
	rulingBool, err := checkRulingBool(ir)
	if err != nil {
		return py2UnitMeta{}, err
	}
	var rfields []routeField
	seenFields := map[string]string{}
	fieldByPath := map[string]string{}
	for _, path := range paths {
		seg, ok := parseSingleSegRoute(path)
		if !ok {
			continue
		}
		field := py2Snake(seg)
		if field == "last" || field == "routes" || field == "ruling" || field == "value" || field == "reason" || field == "recourse" || field == "source_sha256" {
			return py2UnitMeta{}, fmt.Errorf("route %q collides with reserved result field %q", path, field)
		}
		if prev, dup := seenFields[field]; dup {
			return py2UnitMeta{}, fmt.Errorf("route %q collides with %q on result field %q", path, prev, field)
		}
		seenFields[field] = path
		fieldByPath[path] = field
		rfields = append(rfields, routeField{path: path, varName: routes[path], field: field, isBool: boolRoutes[path]})
	}
	hasRuling, hasRecourse, _ := scanTier2Features(ir)

	clsPrefix := py2Pascal(fnName)
	meta := py2UnitMeta{
		fnName:      fnName,
		clsPrefix:   clsPrefix,
		namedInputs: namedInputs,
		defaults:    defaults,
		routes:      rfields,
		allPaths:    paths,
		boolRoutes:  boolRoutes,
		hasRuling:   hasRuling,
		rulingBool:  rulingBool,
		hasRecourse: hasRecourse,
		directRoute: route,
	}

	// Emit Input dataclass + default_<fn>_input() when namedInputs are present.
	if len(namedInputs) > 0 {
		inCls := clsPrefix + "Input"
		defFn := "default_" + fnName + "_input"
		e.addExport(inCls)
		e.addExport(defFn)

		fmt.Fprintf(&e.out, "@dataclass(frozen=True, slots=True)\nclass %s:\n", inCls)
		for _, ni := range namedInputs {
			fName := py2Snake(ni.name)
			switch ni.form {
			case inputGlyph:
				fmt.Fprintf(&e.out, "    %s: tuple[int, ...] = %s\n", fName, py2TupleInts(ni.tokens))
			case inputNum:
				fmt.Fprintf(&e.out, "    %s: int = %d\n", fName, ni.numDefault)
			case inputString:
				fmt.Fprintf(&e.out, "    %s: str = %s\n", fName, py2Quote(ni.strDefault))
			case inputBool:
				bv := "False"
				if ni.boolDefault {
					bv = "True"
				}
				fmt.Fprintf(&e.out, "    %s: bool = %s\n", fName, bv)
			}
		}
		e.out.WriteString("\n\n")
		fmt.Fprintf(&e.out, "def %s() -> %s:\n    return %s()\n\n\n", defFn, inCls, inCls)
	}

	// Emit Result dataclass when route == "".
	retType := "str"
	if route == "" {
		resCls := clsPrefix + "Result"
		retType = resCls
		e.addExport(resCls)
		fmt.Fprintf(&e.out, "@dataclass(frozen=True, slots=True)\nclass %s:\n", resCls)
		e.out.WriteString("    last: tuple[int, ...] = ()\n")
		e.out.WriteString("    routes: dict[str, str] = field(default_factory=dict)\n")
		if hasRuling {
			e.out.WriteString("    ruling: str = \"\"\n")
			if rulingBool {
				e.out.WriteString("    value: bool = False\n")
			} else {
				e.out.WriteString("    value: str = \"\"\n")
			}
			e.out.WriteString("    reason: str = \"\"\n")
		}
		if hasRecourse {
			e.out.WriteString("    recourse: tuple[str, ...] = ()\n")
		}
		for _, rf := range rfields {
			if rf.isBool {
				fmt.Fprintf(&e.out, "    %s: bool = False\n", rf.field)
			} else {
				fmt.Fprintf(&e.out, "    %s: str = \"\"\n", rf.field)
			}
		}
		e.out.WriteString("\n    @property\n    def source_sha256(self) -> str:\n        return SOURCE_SHA256\n\n\n")
	} else if boolRoutes[route] {
		retType = "bool"
	}

	e.addExport(fnName)
	paramSig := fmt.Sprintf("input_tokens: Sequence[int] | None = None")
	if len(namedInputs) > 0 {
		paramSig = fmt.Sprintf("inp: %sInput | None = None", clsPrefix)
	}
	fmt.Fprintf(&e.out, "def %s(%s) -> %s:\n", fnName, paramSig, retType)
	if len(namedInputs) > 0 {
		fmt.Fprintf(&e.out, "    if inp is None:\n        inp = default_%s_input()\n", fnName)
		for _, ni := range namedInputs {
			vn := "v_" + py2Ident(ni.name)
			fn := py2Snake(ni.name)
			switch ni.form {
			case inputGlyph:
				fmt.Fprintf(&e.out, "    %s: tuple[int, ...] = _f2_check_word(inp.%s, %s)\n", vn, fn, py2Quote(ni.name))
			case inputNum:
				fmt.Fprintf(&e.out, "    %s: tuple[int, ...] = _f2_encode_u64(_f2_check_u64(inp.%s, %s))\n", vn, fn, py2Quote(ni.name))
			case inputString:
				fmt.Fprintf(&e.out, "    %s: tuple[int, ...] = _f2_encode_text(_f2_validate_text(inp.%s, %s))\n", vn, fn, py2Quote(ni.name))
			case inputBool:
				fmt.Fprintf(&e.out, "    %s: tuple[int, ...] = _f2_encode_bool(_f2_check_bool(inp.%s, %s))\n", vn, fn, py2Quote(ni.name))
			}
		}
	} else {
		fmt.Fprintf(&e.out, "    v_input: tuple[int, ...] = %s if input_tokens is None else _f2_check_word(input_tokens, \"input\")\n", py2TupleInts(defaults))
	}

	e.out.WriteString("    _last: tuple[int, ...] = ()\n")
	e.out.WriteString("    _streams: dict[str, list[int]] = {}\n")
	if len(paths) > 0 {
		e.out.WriteString("    _routes: dict[str, str] = {}\n")
	}
	if hasRuling {
		e.out.WriteString("    _ruling: str = \"\"\n")
		if rulingBool {
			e.out.WriteString("    _ruling_val: bool = False\n")
		} else {
			e.out.WriteString("    _ruling_val: str = \"\"\n")
		}
		e.out.WriteString("    _ruling_reason: str = \"\"\n")
	}
	if hasRecourse {
		e.out.WriteString("    _recourse: list[str] = []\n")
	}

	e.curRoutes = routes
	e.curBoolRts = boolRoutes
	e.curRulBool = rulingBool
	e.curDirect = route

	if err := e.emitSeq(ir, "    "); err != nil {
		return py2UnitMeta{}, err
	}

	if route == "" {
		var args []string
		args = append(args, "last=_last")
		if len(paths) > 0 {
			args = append(args, "routes=_routes")
		}
		if hasRuling {
			args = append(args, "ruling=_ruling", "value=_ruling_val", "reason=_ruling_reason")
		}
		if hasRecourse {
			args = append(args, "recourse=tuple(_recourse)")
		}
		for _, rf := range rfields {
			if rf.isBool {
				args = append(args, fmt.Sprintf("%s=(_routes.get(%s) == \"true\")", rf.field, py2Quote(rf.path)))
			} else {
				args = append(args, fmt.Sprintf("%s=_routes.get(%s, \"\")", rf.field, py2Quote(rf.path)))
			}
		}
		fmt.Fprintf(&e.out, "    return %sResult(%s)\n\n\n", clsPrefix, strings.Join(args, ", "))
	} else {
		fmt.Fprintf(&e.out, "    if %s not in _routes:\n        raise FariRuntimeError(%s)\n", py2Quote(route), py2Quote("missing route "+route))
		if boolRoutes[route] {
			fmt.Fprintf(&e.out, "    return _routes[%s] == \"true\"\n\n\n", py2Quote(route))
		} else {
			fmt.Fprintf(&e.out, "    return _routes[%s]\n\n\n", py2Quote(route))
		}
	}

	if e.opt.Async {
		asyncName := "async_" + fnName
		e.addExport(asyncName)
		argPass := "input_tokens"
		if len(namedInputs) > 0 {
			argPass = "inp"
		}
		fmt.Fprintf(&e.out, "async def %s(%s) -> %s:\n    return %s(%s)\n\n\n", asyncName, paramSig, retType, fnName, argPass)
	}

	return meta, nil
}

func (e *py2Emitter) emitSeq(ir []*instruction, baseIndent string) error {
	indent := baseIndent
	var stack []string
	var bodyBufs []bytes.Buffer // for encore / recourse_tail
	_ = bodyBufs

	for idx := 0; idx < len(ir); idx++ {
		ins := ir[idx]
		switch ins.op {
		case "_decision", "_refrain", "decision", "refrain":
			continue
		case "rest":
			fmt.Fprintf(&e.out, "%spass\n", indent)
			continue
		case "_recourse", "_encore_guard":
			// Handled structurally via recourse_tail / encore.
			continue
		case "memory", "recent", "remember":
			return ins.err("Python libraries require stateless streams, unsupported operation %q", ins.op)
		case "send":
			if err := e.emitSend(ins, indent); err != nil {
				return err
			}
		case "bind":
			valExpr, err := e.emitWordExpr(ins.expr)
			if err != nil {
				return err
			}
			if ins.reason != nil {
				recExpr, err := e.emitWordExpr(ins.reason)
				if err != nil {
					return err
				}
				fmt.Fprintf(&e.out, "%stry:\n%s    v_%s = %s\n%sexcept FariRuntimeError:\n%s    v_%s = %s\n",
					indent, indent, py2Ident(ins.name), valExpr, indent, indent, py2Ident(ins.name), recExpr)
			} else {
				fmt.Fprintf(&e.out, "%sv_%s = %s\n", indent, py2Ident(ins.name), valExpr)
			}
		case "if":
			condStr, err := e.emitCondOrLegacy(ins)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%sif %s:\n", indent, condStr)
			stack = append(stack, "if")
			indent += "    "
		case "else":
			if len(indent) >= 4 {
				indent = indent[:len(indent)-4]
			}
			fmt.Fprintf(&e.out, "%selse:\n", indent)
			indent += "    "
		case "repeat":
			iv := e.fresh("rep")
			fmt.Fprintf(&e.out, "%sfor %s in range(%d):\n", indent, iv, ins.count)
			stack = append(stack, "repeat")
			indent += "    "
		case "break":
			fmt.Fprintf(&e.out, "%sbreak\n", indent)
		case "end":
			if len(stack) > 0 {
				kind := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if len(indent) >= 4 {
					indent = indent[:len(indent)-4]
				}
				if kind == "encore" {
					// Closed inline by emitEncore.
				}
			}
		case "expect":
			condStr, err := e.emitCondOrLegacy(ins)
			if err != nil {
				return err
			}
			msgExpr := py2Quote(fmt.Sprintf("line %d: expect failed", ins.num))
			if ins.reason != nil {
				rStr, err := e.emitTextExpr(ins.reason)
				if err != nil {
					return err
				}
				msgExpr = rStr
			} else if ins.expectText != "" {
				msgExpr = py2Quote(ins.expectText)
			}
			fmt.Fprintf(&e.out, "%sif not (%s):\n%s    raise FariRuntimeError(%s)\n", indent, condStr, indent, msgExpr)
		case "fail":
			msgExpr := py2Quote(fmt.Sprintf("line %d: fail", ins.num))
			if ins.expr != nil {
				mStr, err := e.emitTextExpr(ins.expr)
				if err != nil {
					return err
				}
				msgExpr = mStr
			}
			if ins.cond != nil {
				cs, err := e.emitCond(ins.cond)
				if err != nil {
					return err
				}
				fmt.Fprintf(&e.out, "%sif not (%s):\n%s    raise FariRuntimeError(%s)\n", indent, cs, indent, msgExpr)
			} else {
				fmt.Fprintf(&e.out, "%sraise FariRuntimeError(%s)\n", indent, msgExpr)
			}
		case "ruling":
			if err := e.emitRuling(ins, indent); err != nil {
				return err
			}
		case "recourse_ladder":
			if err := e.emitRecourseLadder(ins, indent); err != nil {
				return err
			}
		case "serve":
			if err := e.emitServe(ins, indent); err != nil {
				return err
			}
		case "return":
			valExpr, err := e.emitWordExpr(ins.expr)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%sreturn %s\n", indent, valExpr)
		case "match_bind":
			if err := e.emitMatchBind(ins, indent); err != nil {
				return err
			}
		case "match_stmt":
			if err := e.emitMatchStmt(ins, indent); err != nil {
				return err
			}
		case "recourse_tail":
			if len(ins.matchRows) >= 2 {
				ev := e.fresh("err")
				fmt.Fprintf(&e.out, "%stry:\n", indent)
				if err := e.emitSeq(ins.matchRows[0].body, indent+"    "); err != nil {
					return err
				}
				fmt.Fprintf(&e.out, "%sexcept FariRuntimeError as %s:\n", indent, ev)
				rec := ins.matchRows[1]
				if rec.errVar != "" {
					fmt.Fprintf(&e.out, "%s    v_%s = _f2_encode_ascii_raw(str(%s))\n", indent, py2Ident(rec.errVar), ev)
				}
				if len(rec.body) > 0 {
					if err := e.emitSeq(rec.body, indent+"    "); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(&e.out, "%s    pass\n", indent)
				}
			} else if len(ins.matchRows) == 1 {
				if err := e.emitSeq(ins.matchRows[0].body, indent); err != nil {
					return err
				}
			}
		case "encore":
			if err := e.emitEncore(ins, indent); err != nil {
				return err
			}
		default:
			return ins.err("unsupported instruction %q in Python library target", ins.op)
		}
	}
	return nil
}

func (e *py2Emitter) emitEncore(ins *instruction, indent string) error {
	rows, rec := splitMatchRecourse(ins.matchRows)
	if len(rows) == 0 {
		return nil
	}
	attempts := ins.count + 1
	if attempts < 1 {
		attempts = 1
	}
	iv := e.fresh("enc")
	ev := e.fresh("err")
	fmt.Fprintf(&e.out, "%sfor %s in range(%d):\n", indent, iv, attempts)
	fmt.Fprintf(&e.out, "%s    try:\n", indent)
	if err := e.emitSeq(rows[0].body, indent+"        "); err != nil {
		return err
	}
	fmt.Fprintf(&e.out, "%s        break\n", indent)
	fmt.Fprintf(&e.out, "%s    except FariRuntimeError as %s:\n", indent, ev)
	fmt.Fprintf(&e.out, "%s        if %s + 1 >= %d:\n", indent, iv, attempts)
	if rec != nil {
		if rec.errVar != "" {
			fmt.Fprintf(&e.out, "%s            v_%s = _f2_encode_ascii_raw(str(%s))\n", indent, py2Ident(rec.errVar), ev)
		}
		if len(rec.body) > 0 {
			if err := e.emitSeq(rec.body, indent+"            "); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(&e.out, "%s            pass\n", indent)
		}
	} else {
		fmt.Fprintf(&e.out, "%s            raise\n", indent)
	}
	return nil
}

func (e *py2Emitter) emitSend(ins *instruction, indent string) error {
	var payloadExpr string
	if ins.expr != nil {
		var err error
		payloadExpr, err = e.emitWordExpr(ins.expr)
		if err != nil {
			return err
		}
	} else if ins.copyName != "" {
		payloadExpr = "v_" + py2Ident(ins.copyName)
	} else {
		payloadExpr = py2TupleInts(ins.tokens)
	}
	vn := "v_" + py2Ident(ins.name)
	switch ins.kind {
	case "part":
		key := py2Quote(ins.who)
		fmt.Fprintf(&e.out, "%s_p = %s\n", indent, payloadExpr)
		fmt.Fprintf(&e.out, "%s_streams.setdefault(%s, []).extend(_p)\n", indent, key)
		fmt.Fprintf(&e.out, "%s%s = _p\n", indent, vn)
	case "end":
		key := py2Quote(ins.who)
		fmt.Fprintf(&e.out, "%s_acc = _streams.pop(%s, [])\n", indent, key)
		fmt.Fprintf(&e.out, "%s_acc.extend(%s)\n", indent, payloadExpr)
		fmt.Fprintf(&e.out, "%s%s = tuple(_acc)\n", indent, vn)
		fmt.Fprintf(&e.out, "%s_last = %s\n", indent, vn)
	case "cancel":
		key := py2Quote(ins.who)
		fmt.Fprintf(&e.out, "%s_streams.pop(%s, None)\n", indent, key)
		fmt.Fprintf(&e.out, "%s%s = ()\n", indent, vn)
	default:
		fmt.Fprintf(&e.out, "%s%s = %s\n", indent, vn, payloadExpr)
		fmt.Fprintf(&e.out, "%s_last = %s\n", indent, vn)
	}
	return nil
}

func (e *py2Emitter) emitRuling(ins *instruction, indent string) error {
	ind := indent
	if ins.cond != nil {
		cs, err := e.emitCond(ins.cond)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%sif not (%s):\n", ind, cs)
		ind += "    "
	}
	fmt.Fprintf(&e.out, "%sif _ruling != \"\":\n%s    raise FariRuntimeError(\"duplicate ruling\")\n", ind, ind)
	var vv string
	if ins.expr != nil && ins.expr.vkind == kindBool {
		be, err := e.emitBoolExpr(ins.expr)
		if err != nil {
			return err
		}
		if e.curRulBool {
			vv = be
		} else {
			vv = fmt.Sprintf("(\"true\" if (%s) else \"false\")", be)
		}
	} else if ins.expr == nil && e.curRulBool {
		vv = "False"
	} else if ins.expr == nil {
		vv = "\"\""
	} else {
		var err error
		vv, err = e.emitTextExpr(ins.expr)
		if err != nil {
			return err
		}
	}
	rv := "\"\""
	if ins.reason != nil {
		var err error
		rv, err = e.emitTextExpr(ins.reason)
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(&e.out, "%s_ruling = %s\n%s_ruling_val = %s\n%s_ruling_reason = %s\n", ind, py2Quote(ins.kind), ind, vv, ind, rv)
	return nil
}

func (e *py2Emitter) emitRecourseLadder(ins *instruction, indent string) error {
	ind := indent
	if ins.cond != nil {
		cs, err := e.emitCond(ins.cond)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%sif not (%s):\n", ind, cs)
		ind += "    "
	}
	for _, item := range ins.matchCols {
		tv, err := e.emitTextExpr(item)
		if err != nil {
			return err
		}
		tmp := e.fresh("rc")
		fmt.Fprintf(&e.out, "%s%s = %s\n%sif %s == \"\":\n%s    raise FariRuntimeError(\"empty item in recourse ladder\")\n%s_recourse.append(%s)\n",
			ind, tmp, tv, ind, tmp, ind, ind, tmp)
	}
	return nil
}

func (e *py2Emitter) emitServe(ins *instruction, indent string) error {
	ind := indent
	if ins.cond != nil {
		cs, err := e.emitCond(ins.cond)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%sif not (%s):\n", ind, cs)
		ind += "    "
	}
	fmt.Fprintf(&e.out, "%sif %s in _routes:\n%s    raise FariRuntimeError(%s)\n",
		ind, py2Quote(ins.name), ind, py2Quote(fmt.Sprintf("line %d: duplicate route %s", ins.num, ins.name)))
	vn := "v_" + py2Ident(ins.copyName)
	if ins.expr != nil && ins.expr.vkind == kindBool {
		fmt.Fprintf(&e.out, "%s_routes[%s] = \"true\" if _f2_decode_bool(%s) else \"false\"\n", ind, py2Quote(ins.name), vn)
		return nil
	}
	tv := e.fresh("rt")
	fmt.Fprintf(&e.out, "%sif len(%s) == 0:\n%s    raise FariRuntimeError(%s)\n",
		ind, vn, ind, py2Quote(fmt.Sprintf("line %d: serve requires nonempty payload at %s", ins.num, ins.name)))
	fmt.Fprintf(&e.out, "%s%s = _f2_decode_text(%s)\n%s_routes[%s] = %s\n", ind, tv, vn, ind, py2Quote(ins.name), tv)
	return nil
}

func (e *py2Emitter) emitMatchBind(ins *instruction, indent string) error {
	colVars := make([]string, len(ins.matchCols))
	for i, col := range ins.matchCols {
		cv := e.fresh("mc")
		ce, err := e.emitWordExpr(col)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%s%s = %s\n", indent, cv, ce)
		colVars[i] = cv
	}
	rows, recRow := splitMatchRecourse(ins.matchRows)
	vn := "v_" + py2Ident(ins.name)
	ind := indent
	if recRow != nil {
		fmt.Fprintf(&e.out, "%stry:\n", indent)
		ind += "    "
	}
	matched := e.fresh("mm")
	fmt.Fprintf(&e.out, "%s%s = False\n", ind, matched)
	for _, row := range rows {
		cond, err := e.emitMatchRowCond(colVars, ins.matchCols, row.cells)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%sif not %s and (%s):\n", ind, matched, cond)
		if row.failExpr != nil {
			fe, err := e.emitTextExpr(row.failExpr)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%s    raise FariRuntimeError(%s)\n", ind, fe)
		} else {
			ve, err := e.emitWordExpr(row.valExpr)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%s    %s = %s\n%s    %s = True\n", ind, vn, ve, ind, matched)
		}
	}
	fmt.Fprintf(&e.out, "%sif not %s:\n%s    raise FariRuntimeError(%s)\n",
		ind, matched, ind, py2Quote(fmt.Sprintf("line %d: no match row succeeded", ins.num)))

	if recRow != nil {
		ev := e.fresh("err")
		fmt.Fprintf(&e.out, "%sexcept FariRuntimeError as %s:\n", indent, ev)
		if recRow.errVar != "" {
			fmt.Fprintf(&e.out, "%s    v_%s = _f2_encode_ascii_raw(str(%s))\n", indent, py2Ident(recRow.errVar), ev)
		}
		if recRow.failExpr != nil {
			fe, err := e.emitTextExpr(recRow.failExpr)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%s    raise FariRuntimeError(%s) from %s\n", indent, fe, ev)
		} else {
			ve, err := e.emitWordExpr(recRow.valExpr)
			if err != nil {
				return err
			}
			fmt.Fprintf(&e.out, "%s    %s = %s\n", indent, vn, ve)
		}
	}
	return nil
}

func (e *py2Emitter) emitMatchStmt(ins *instruction, indent string) error {
	colVars := make([]string, len(ins.matchCols))
	for i, col := range ins.matchCols {
		cv := e.fresh("mc")
		ce, err := e.emitWordExpr(col)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%s%s = %s\n", indent, cv, ce)
		colVars[i] = cv
	}
	rows, recRow := splitMatchRecourse(ins.matchRows)
	ind := indent
	if recRow != nil {
		fmt.Fprintf(&e.out, "%stry:\n", indent)
		ind += "    "
	}
	matched := e.fresh("mm")
	fmt.Fprintf(&e.out, "%s%s = False\n", ind, matched)
	for _, row := range rows {
		cond, err := e.emitMatchRowCond(colVars, ins.matchCols, row.cells)
		if err != nil {
			return err
		}
		fmt.Fprintf(&e.out, "%sif not %s and (%s):\n", ind, matched, cond)
		fmt.Fprintf(&e.out, "%s    %s = True\n", ind, matched)
		if row.stmt != nil {
			if err := e.emitSeq([]*instruction{row.stmt}, ind+"    "); err != nil {
				return err
			}
		} else if len(row.body) > 0 {
			if err := e.emitSeq(row.body, ind+"    "); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(&e.out, "%sif not %s:\n%s    raise FariRuntimeError(%s)\n",
		ind, matched, ind, py2Quote(fmt.Sprintf("line %d: no match row succeeded", ins.num)))

	if recRow != nil {
		ev := e.fresh("err")
		fmt.Fprintf(&e.out, "%sexcept FariRuntimeError as %s:\n", indent, ev)
		if recRow.errVar != "" {
			fmt.Fprintf(&e.out, "%s    v_%s = _f2_encode_ascii_raw(str(%s))\n", indent, py2Ident(recRow.errVar), ev)
		}
		if len(recRow.body) > 0 {
			if err := e.emitSeq(recRow.body, indent+"    "); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(&e.out, "%s    pass\n", indent)
		}
	}
	return nil
}

func (e *py2Emitter) emitMatchRowCond(colVars []string, colExprs []*expr, cells []matchCell) (string, error) {
	parts := make([]string, 0, len(cells))
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		colVar := colVars[i]
		colExpr := colExprs[i]
		var term string
		switch cell.kind {
		case cellEmpty:
			term = fmt.Sprintf("(len(%s) == 0)", colVar)
		case cellCmp:
			if cell.op == "==" || cell.op == "!=" {
				rhs, err := e.emitWordExpr(cell.right)
				if err != nil {
					return "", err
				}
				term = fmt.Sprintf("(%s %s %s)", colVar, cell.op, rhs)
			} else {
				rhs, err := e.emitNumExpr(cell.right)
				if err != nil {
					return "", err
				}
				term = fmt.Sprintf("(_f2_decode_u64(%s) %s %s)", colVar, cell.op, rhs)
			}
		case cellBetween:
			lo, err := e.emitNumExpr(cell.lo)
			if err != nil {
				return "", err
			}
			hi, err := e.emitNumExpr(cell.hi)
			if err != nil {
				return "", err
			}
			term = fmt.Sprintf("(%s <= _f2_decode_u64(%s) <= %s)", lo, colVar, hi)
		case cellSet:
			_ = colExpr
			tupV, fsV := e.setVarsFor(cell.setName)
			term = fmt.Sprintf("_f2_set_match(%s, _f2_decode_text(%s), %s, %s)", py2Quote(cell.op), colVar, tupV, fsV)
		}
		if cell.neg {
			term = "(not " + term + ")"
		}
		parts = append(parts, term)
	}
	if len(parts) == 0 {
		return "True", nil
	}
	return strings.Join(parts, " and "), nil
}

func (e *py2Emitter) emitCondOrLegacy(ins *instruction) (string, error) {
	if ins.cond != nil {
		return e.emitCond(ins.cond)
	}
	lv := "v_" + py2Ident(ins.left)
	rv := "v_" + py2Ident(ins.right)
	return fmt.Sprintf("(%s %s %s)", lv, ins.test, rv), nil
}

func (e *py2Emitter) emitCond(c *cond) (string, error) {
	switch c.kind {
	case condCmp:
		if c.op == "==" || c.op == "!=" {
			l, err := e.emitWordExpr(c.left)
			if err != nil {
				return "", err
			}
			r, err := e.emitWordExpr(c.right)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("(%s %s %s)", l, c.op, r), nil
		}
		l, err := e.emitNumExpr(c.left)
		if err != nil {
			return "", err
		}
		r, err := e.emitNumExpr(c.right)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s %s %s)", l, c.op, r), nil
	case condBetween:
		lv, err := e.emitNumExpr(c.left)
		if err != nil {
			return "", err
		}
		lo, err := e.emitNumExpr(c.lo)
		if err != nil {
			return "", err
		}
		hi, err := e.emitNumExpr(c.hi)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s <= %s <= %s)", lo, lv, hi), nil
	case condSet:
		sv, err := e.emitTextExpr(c.left)
		if err != nil {
			return "", err
		}
		tupV, fsV := e.setVarsFor(c.setName)
		return fmt.Sprintf("_f2_set_match(%s, %s, %s, %s)", py2Quote(c.op), sv, tupV, fsV), nil
	case condEmpty:
		wv, err := e.emitWordExpr(c.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(len(%s) == 0)", wv), nil
	case condNot:
		a, err := e.emitCond(c.a)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(not (%s))", a), nil
	case condAnd:
		a, err := e.emitCond(c.a)
		if err != nil {
			return "", err
		}
		b, err := e.emitCond(c.b)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((%s) and (%s))", a, b), nil
	case condOr:
		a, err := e.emitCond(c.a)
		if err != nil {
			return "", err
		}
		b, err := e.emitCond(c.b)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((%s) or (%s))", a, b), nil
	default:
		return "", fmt.Errorf("unsupported condition kind %d in Python library target", c.kind)
	}
}

func (e *py2Emitter) emitWordExpr(x *expr) (string, error) {
	if x == nil {
		return "()", nil
	}
	switch x.kind {
	case exprLit:
		return py2TupleInts(litExprTokens(x)), nil
	case exprIdent:
		return "v_" + py2Ident(x.name), nil
	case exprBin:
		n, err := e.emitNumExpr(x)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_u64(%s)", n), nil
	case exprMinMax:
		n, err := e.emitNumExpr(x)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_u64(%s)", n), nil
	case exprFirstOf:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_ascii_raw(_f2_first_of(%s))", s), nil
	case exprAfter:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_ascii_raw(_f2_after(%s))", s), nil
	case exprCountOf:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_u64(_f2_count_of(%s))", s), nil
	case exprLower:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_ascii_raw((%s).lower())", s), nil
	case exprTrim:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_encode_ascii_raw((%s).strip(\" \"))", s), nil
	case exprPrefer:
		if len(x.args) == 0 {
			return "()", nil
		}
		if x.preferCond != nil && len(x.args) >= 2 {
			cs, err := e.emitCond(x.preferCond)
			if err != nil {
				return "", err
			}
			a0, err := e.emitWordExpr(x.args[0])
			if err != nil {
				return "", err
			}
			a1, err := e.emitWordExpr(x.args[1])
			if err != nil {
				return "", err
			}
			if x.preferUnless {
				return fmt.Sprintf("(%s if not (%s) else %s)", a0, cs, a1), nil
			}
			return fmt.Sprintf("(%s if (%s) else %s)", a0, cs, a1), nil
		}
		parts := make([]string, len(x.args))
		for i, a := range x.args {
			ae, err := e.emitWordExpr(a)
			if err != nil {
				return "", err
			}
			parts[i] = ae
		}
		// Pick first non-empty candidate.
		exprStr := parts[len(parts)-1]
		for i := len(parts) - 2; i >= 0; i-- {
			exprStr = fmt.Sprintf("(%s or %s)", parts[i], exprStr)
		}
		return exprStr, nil
	case exprBestOf:
		pairs := make([]string, len(x.args))
		for i := range x.args {
			we, err := e.emitWordExpr(x.args[i])
			if err != nil {
				return "", err
			}
			se, err := e.emitNumExpr(x.scores[i])
			if err != nil {
				return "", err
			}
			pairs[i] = fmt.Sprintf("(%s, %s)", we, se)
		}
		hi := "True"
		if x.op == "lowest" {
			hi = "False"
		}
		tb := x.tiebreak
		if tb == "" {
			tb = "first"
		}
		return fmt.Sprintf("_f2_best_of([%s], %s, %s)", strings.Join(pairs, ", "), hi, py2Quote(tb)), nil
	case exprCall:
		args := make([]string, len(x.args))
		for i, a := range x.args {
			ae, err := e.emitWordExpr(a)
			if err != nil {
				return "", err
			}
			args[i] = ae
		}
		if x.isSelfCall || x.isRecCall {
			args = append(args, "_depth + 1")
		}
		return fmt.Sprintf("_f2_ref_%s(%s)", py2Ident(x.name), strings.Join(args, ", ")), nil
	default:
		return "", fmt.Errorf("unsupported expression kind %d in Python library target", x.kind)
	}
}

func (e *py2Emitter) emitNumExpr(x *expr) (string, error) {
	if x == nil {
		return "0", nil
	}
	switch x.kind {
	case exprLit:
		if x.isNum {
			return strconv.FormatUint(x.numVal, 10), nil
		}
		return fmt.Sprintf("_f2_decode_u64(%s)", py2TupleInts(litExprTokens(x))), nil
	case exprBin:
		l, err := e.emitNumExpr(x.left)
		if err != nil {
			return "", err
		}
		r, err := e.emitNumExpr(x.right)
		if err != nil {
			return "", err
		}
		switch x.op {
		case "plus":
			return fmt.Sprintf("_f2_add(%s, %s)", l, r), nil
		case "minus":
			return fmt.Sprintf("_f2_sub(%s, %s)", l, r), nil
		case "times":
			return fmt.Sprintf("_f2_mul(%s, %s)", l, r), nil
		case "divided by":
			return fmt.Sprintf("_f2_div(%s, %s)", l, r), nil
		case "percent of":
			return fmt.Sprintf("_f2_pct(%s, %s)", l, r), nil
		default:
			return "", fmt.Errorf("unsupported binary operator %q", x.op)
		}
	case exprMinMax:
		args := make([]string, len(x.args))
		for i, a := range x.args {
			ae, err := e.emitNumExpr(a)
			if err != nil {
				return "", err
			}
			args[i] = ae
		}
		return fmt.Sprintf("%s(%s)", x.op, strings.Join(args, ", ")), nil
	case exprCountOf:
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_count_of(%s)", s), nil
	default:
		we, err := e.emitWordExpr(x)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_decode_u64(%s)", we), nil
	}
}

func (e *py2Emitter) emitTextExpr(x *expr) (string, error) {
	if x == nil {
		return "\"\"", nil
	}
	if x.kind == exprLit && x.isStr {
		return py2Quote(x.strVal), nil
	}
	if x.kind == exprFirstOf {
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_first_of(%s)", s), nil
	}
	if x.kind == exprAfter {
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_f2_after(%s)", s), nil
	}
	if x.kind == exprLower {
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s).lower()", s), nil
	}
	if x.kind == exprTrim {
		s, err := e.emitTextExpr(x.left)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s).strip(\" \")", s), nil
	}
	we, err := e.emitWordExpr(x)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("_f2_decode_text(%s)", we), nil
}

func (e *py2Emitter) emitBoolExpr(x *expr) (string, error) {
	if x == nil {
		return "False", nil
	}
	if x.kind == exprLit && x.isBool {
		if x.boolVal {
			return "True", nil
		}
		return "False", nil
	}
	we, err := e.emitWordExpr(x)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("_f2_decode_bool(%s)", we), nil
}

func (e *py2Emitter) emitRefrainDefs() error {
	for _, name := range e.refOrder {
		r := e.refrains[name]
		params := make([]string, len(r.params))
		for i, p := range r.params {
			params[i] = fmt.Sprintf("v_%s: tuple[int, ...]", py2Ident(p))
		}
		if r.recursive {
			params = append(params, "_depth: int = 0")
		}
		fmt.Fprintf(&e.out, "def _f2_ref_%s(%s) -> tuple[int, ...]:\n", py2Ident(r.name), strings.Join(params, ", "))
		if r.recursive {
			maxD := r.depth
			if maxD <= 0 {
				maxD = 16
			}
			fmt.Fprintf(&e.out, "    if _depth > %d:\n        raise FariRuntimeError(\"refrain depth exceeded\")\n", maxD)
		}
		e.out.WriteString("    _last: tuple[int, ...] = ()\n    _streams: dict[str, list[int]] = {}\n")
		if err := e.emitSeq(r.body, "    "); err != nil {
			return err
		}
		e.out.WriteString("    return _last\n\n\n")
	}
	return nil
}

func (e *py2Emitter) emitRouteAdapter() error {
	if len(e.units) == 0 {
		return nil
	}
	u := e.units[0]
	if u.directRoute != "" {
		return fmt.Errorf("-route-adapter cannot be combined with -route")
	}
	e.emitInputFromQueryHelper(u)

	switch e.opt.RouteAdapter {
	case "wsgi":
		e.addExport("make_wsgi_app")
		e.addExport("wsgi_app")
		fmt.Fprintf(&e.out, `def make_wsgi_app(
    input_builder: Callable[[Mapping[str, Any]], Any] | None = None,
) -> Callable[[Mapping[str, Any], Callable[..., Any]], list[bytes]]:
    def _app(environ: Mapping[str, Any], start_response: Callable[..., Any]) -> list[bytes]:
        path = str(environ.get("PATH_INFO", "/") or "/")
        qs = parse_qs(str(environ.get("QUERY_STRING", "")), keep_blank_values=True)
        try:
            inp = input_builder(environ) if input_builder is not None else _f2_input_from_query(qs)
            res = %s(inp)
        except FariError as exc:
            body = str(exc).encode("utf-8")
            start_response(
                "400 Bad Request",
                [
                    ("Content-Type", "text/plain; charset=utf-8"),
                    ("Content-Length", str(len(body))),
                    ("X-Fari-Source-SHA256", SOURCE_SHA256),
                ],
            )
            return [body]
        if path in res.routes:
            body = res.routes[path].encode("utf-8")
            start_response(
                "200 OK",
                [
                    ("Content-Type", "text/plain; charset=utf-8"),
                    ("Content-Length", str(len(body))),
                    ("X-Fari-Source-SHA256", SOURCE_SHA256),
                ],
            )
            return [body]
        body = b"not found"
        start_response(
            "404 Not Found",
            [
                ("Content-Type", "text/plain; charset=utf-8"),
                ("Content-Length", str(len(body))),
                ("X-Fari-Source-SHA256", SOURCE_SHA256),
            ],
        )
        return [body]

    return _app


wsgi_app = make_wsgi_app()


`, u.fnName)

	case "asgi":
		e.addExport("make_asgi_app")
		e.addExport("asgi_app")
		fmt.Fprintf(&e.out, `def make_asgi_app(
    input_builder: Callable[[Mapping[str, Any]], Any] | None = None,
) -> Callable[[Mapping[str, Any], Callable[..., Any], Callable[..., Any]], Any]:
    async def _app(scope: Mapping[str, Any], receive: Callable[..., Any], send: Callable[..., Any]) -> None:
        if scope.get("type") != "http":
            raise FariRuntimeError(f"unsupported ASGI scope type {scope.get('type')!r}")
        path = str(scope.get("path", "/") or "/")
        raw_qs = scope.get("query_string", b"")
        try:
            if isinstance(raw_qs, bytes):
                try:
                    qs_str = raw_qs.decode("utf-8", errors="strict")
                except UnicodeDecodeError as exc:
                    raise FariValidationError("invalid UTF-8 query string") from exc
            else:
                qs_str = str(raw_qs)
            qs = parse_qs(qs_str, keep_blank_values=True)
            inp = input_builder(scope) if input_builder is not None else _f2_input_from_query(qs)
            res = %s(inp)
        except FariError as exc:
            body = str(exc).encode("utf-8")
            await send({
                "type": "http.response.start",
                "status": 400,
                "headers": [
                    (b"content-type", b"text/plain; charset=utf-8"),
                    (b"content-length", str(len(body)).encode("ascii")),
                    (b"x-fari-source-sha256", SOURCE_SHA256.encode("ascii")),
                ],
            })
            await send({"type": "http.response.body", "body": body, "more_body": False})
            return
        if path in res.routes:
            body = res.routes[path].encode("utf-8")
            status = 200
        else:
            body = b"not found"
            status = 404
        await send({
            "type": "http.response.start",
            "status": status,
            "headers": [
                (b"content-type", b"text/plain; charset=utf-8"),
                (b"content-length", str(len(body)).encode("ascii")),
                (b"x-fari-source-sha256", SOURCE_SHA256.encode("ascii")),
            ],
        })
        await send({"type": "http.response.body", "body": body, "more_body": False})

    return _app


asgi_app = make_asgi_app()


`, u.fnName)

	case "http":
		e.addExport("make_http_handler")
		e.addExport("FariHTTPRequestHandler")
		fmt.Fprintf(&e.out, `def make_http_handler(
    input_builder: Callable[[BaseHTTPRequestHandler], Any] | None = None,
) -> type[BaseHTTPRequestHandler]:
    class _Handler(BaseHTTPRequestHandler):
        def _dispatch(self) -> None:
            parsed = urlsplit(self.path)
            path = parsed.path or "/"
            qs = parse_qs(parsed.query, keep_blank_values=True)
            try:
                inp = input_builder(self) if input_builder is not None else _f2_input_from_query(qs)
                res = %s(inp)
            except FariError as exc:
                self._write_response(400, str(exc).encode("utf-8"))
                return
            if path in res.routes:
                self._write_response(200, res.routes[path].encode("utf-8"))
            else:
                self._write_response(404, b"not found")

        def _write_response(self, status: int, body: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.send_header("X-Fari-Source-SHA256", SOURCE_SHA256)
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:
            self._dispatch()

        def do_POST(self) -> None:
            self._dispatch()

        def log_message(self, format: str, *args: Any) -> None:
            return None

    return _Handler


FariHTTPRequestHandler = make_http_handler()


`, u.fnName)
	}
	return nil
}

func (e *py2Emitter) emitInputFromQueryHelper(u py2UnitMeta) {
	if len(u.namedInputs) == 0 {
		e.out.WriteString(`def _f2_input_from_query(qs: Mapping[str, list[str]]) -> tuple[int, ...] | None:
    vals = qs.get("input")
    if not vals or not vals[0]:
        return None
    raw = vals[0].strip()
    if raw.startswith("["):
        try:
            parsed = json.loads(raw)
        except (ValueError, TypeError) as exc:
            raise FariValidationError(f"input: invalid JSON glyph array {raw!r}") from exc
        if not isinstance(parsed, list):
            raise FariValidationError(f"input: expected JSON array of ints, got {type(parsed).__name__}")
        return _f2_check_word(parsed, "input")
    try:
        items = [int(x) for x in raw.split(",") if x.strip()]
    except ValueError as exc:
        raise FariValidationError(f"input: invalid glyph list {raw!r}") from exc
    return _f2_check_word(items, "input")


`)
		return
	}
	fmt.Fprintf(&e.out, "def _f2_input_from_query(qs: Mapping[str, list[str]]) -> %sInput:\n", u.clsPrefix)
	fmt.Fprintf(&e.out, "    base = default_%s_input()\n", u.fnName)
	e.out.WriteString("    kwargs: dict[str, Any] = {\n")
	for _, ni := range u.namedInputs {
		fn := py2Snake(ni.name)
		fmt.Fprintf(&e.out, "        %s: base.%s,\n", py2Quote(fn), fn)
	}
	e.out.WriteString("    }\n")
	for _, ni := range u.namedInputs {
		fn := py2Snake(ni.name)
		fmt.Fprintf(&e.out, "    if %s in qs and qs[%s]:\n        _raw = qs[%s][0]\n", py2Quote(ni.name), py2Quote(ni.name), py2Quote(ni.name))
		switch ni.form {
		case inputNum:
			fmt.Fprintf(&e.out, "        try:\n            kwargs[%s] = int(_raw)\n        except ValueError as exc:\n            raise FariValidationError(f\"%s: invalid int {_raw!r}\") from exc\n", py2Quote(fn), ni.name)
		case inputString:
			fmt.Fprintf(&e.out, "        kwargs[%s] = _raw\n", py2Quote(fn))
		case inputBool:
			fmt.Fprintf(&e.out, "        if _raw.lower() in (\"1\", \"true\", \"yes\"):\n            kwargs[%s] = True\n        elif _raw.lower() in (\"0\", \"false\", \"no\"):\n            kwargs[%s] = False\n        else:\n            raise FariValidationError(f\"%s: invalid bool {_raw!r}\")\n", py2Quote(fn), py2Quote(fn), ni.name)
		case inputGlyph:
			fmt.Fprintf(&e.out, "        _trimmed = _raw.strip()\n        if _trimmed.startswith(\"[\"):\n            try:\n                _parsed = json.loads(_trimmed)\n            except (ValueError, TypeError) as exc:\n                raise FariValidationError(f\"%s: invalid JSON glyph array {_raw!r}\") from exc\n            if not isinstance(_parsed, list):\n                raise FariValidationError(f\"%s: expected JSON array of ints\")\n            kwargs[%s] = _f2_check_word(_parsed, %s)\n        else:\n            try:\n                kwargs[%s] = _f2_check_word([int(x) for x in _trimmed.split(\",\") if x.strip()], %s)\n            except ValueError as exc:\n                raise FariValidationError(f\"%s: invalid glyph list {_raw!r}\") from exc\n",
				ni.name, ni.name, py2Quote(fn), py2Quote(ni.name), py2Quote(fn), py2Quote(ni.name), ni.name)
		}
	}
	fmt.Fprintf(&e.out, "    return %sInput(**kwargs)\n\n\n", u.clsPrefix)
}

func (e *py2Emitter) emitExports() {
	e.out.WriteString("__all__: Final[tuple[str, ...]] = (\n")
	for _, sym := range e.exports {
		fmt.Fprintf(&e.out, "    %s,\n", py2Quote(sym))
	}
	e.out.WriteString(")\n")
}

func (e *py2Emitter) emitStubs() {
	w := &e.stubs
	fmt.Fprintf(w, "# Type stubs generated by faric from Fari source %d. DO NOT EDIT.\n", e.c.version)
	fmt.Fprintf(w, "# Source SHA256: %s\n\n", e.shaHex)
	w.WriteString("from __future__ import annotations\n\n")
	if e.opt.RouteAdapter == "http" {
		w.WriteString("from http.server import BaseHTTPRequestHandler\n")
	}
	w.WriteString("from dataclasses import dataclass\n")
	w.WriteString("from typing import Any, Callable, Final, Literal, Mapping, Sequence\n\n")
	w.WriteString("FARI_TARGET: Final[Literal[\"python\"]]\n")
	w.WriteString("FARI_VERSION: Final[int]\n")
	if e.opt.Package != "" {
		w.WriteString("FARI_PACKAGE: Final[str]\n")
	}
	w.WriteString("SOURCE_SHA256: Final[str]\n\n")
	w.WriteString("class FariError(Exception): ...\n")
	w.WriteString("class FariValidationError(FariError): ...\n")
	w.WriteString("class FariRuntimeError(FariError): ...\n\n")

	for _, u := range e.units {
		if len(u.namedInputs) > 0 {
			fmt.Fprintf(w, "@dataclass(frozen=True, slots=True)\nclass %sInput:\n", u.clsPrefix)
			for _, ni := range u.namedInputs {
				fn := py2Snake(ni.name)
				switch ni.form {
				case inputGlyph:
					fmt.Fprintf(w, "    %s: tuple[int, ...] = ...\n", fn)
				case inputNum:
					fmt.Fprintf(w, "    %s: int = ...\n", fn)
				case inputString:
					fmt.Fprintf(w, "    %s: str = ...\n", fn)
				case inputBool:
					fmt.Fprintf(w, "    %s: bool = ...\n", fn)
				}
			}
			fmt.Fprintf(w, "\ndef default_%s_input() -> %sInput: ...\n\n", u.fnName, u.clsPrefix)
		}
		retTy := "str"
		if u.directRoute == "" {
			retTy = u.clsPrefix + "Result"
			fmt.Fprintf(w, "@dataclass(frozen=True, slots=True)\nclass %s:\n", retTy)
			w.WriteString("    last: tuple[int, ...] = ...\n    routes: dict[str, str] = ...\n")
			if u.hasRuling {
				w.WriteString("    ruling: str = ...\n")
				if u.rulingBool {
					w.WriteString("    value: bool = ...\n")
				} else {
					w.WriteString("    value: str = ...\n")
				}
				w.WriteString("    reason: str = ...\n")
			}
			if u.hasRecourse {
				w.WriteString("    recourse: tuple[str, ...] = ...\n")
			}
			for _, rf := range u.routes {
				if rf.isBool {
					fmt.Fprintf(w, "    %s: bool = ...\n", rf.field)
				} else {
					fmt.Fprintf(w, "    %s: str = ...\n", rf.field)
				}
			}
			w.WriteString("    @property\n    def source_sha256(self) -> str: ...\n\n")
		} else if u.boolRoutes[u.directRoute] {
			retTy = "bool"
		}
		if len(u.namedInputs) > 0 {
			fmt.Fprintf(w, "def %s(inp: %sInput | None = ...) -> %s: ...\n", u.fnName, u.clsPrefix, retTy)
			if e.opt.Async {
				fmt.Fprintf(w, "async def async_%s(inp: %sInput | None = ...) -> %s: ...\n", u.fnName, u.clsPrefix, retTy)
			}
		} else {
			fmt.Fprintf(w, "def %s(input_tokens: Sequence[int] | None = ...) -> %s: ...\n", u.fnName, retTy)
			if e.opt.Async {
				fmt.Fprintf(w, "async def async_%s(input_tokens: Sequence[int] | None = ...) -> %s: ...\n", u.fnName, retTy)
			}
		}
	}

	switch e.opt.RouteAdapter {
	case "wsgi":
		w.WriteString("\ndef make_wsgi_app(input_builder: Callable[[Mapping[str, Any]], Any] | None = ...) -> Callable[[Mapping[str, Any], Callable[..., Any]], list[bytes]]: ...\n")
		w.WriteString("wsgi_app: Callable[[Mapping[str, Any], Callable[..., Any]], list[bytes]]\n")
	case "asgi":
		w.WriteString("\ndef make_asgi_app(input_builder: Callable[[Mapping[str, Any]], Any] | None = ...) -> Callable[[Mapping[str, Any], Callable[..., Any], Callable[..., Any]], Any]: ...\n")
		w.WriteString("asgi_app: Callable[[Mapping[str, Any], Callable[..., Any], Callable[..., Any]], Any]\n")
	case "http":
		w.WriteString("\ndef make_http_handler(input_builder: Callable[[BaseHTTPRequestHandler], Any] | None = ...) -> type[BaseHTTPRequestHandler]: ...\n")
		w.WriteString("FariHTTPRequestHandler: type[BaseHTTPRequestHandler]\n")
	}
	w.WriteString("\n__all__: Final[tuple[str, ...]]\n")
}
