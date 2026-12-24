// Package web compiles bounded Fari 4 web applications into self-contained,
// stdlib-only Go HTTP servers, hydrated progressive-enhancement bundles,
// offline single-file SPAs, or composable Go SSR embed packages.
package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/format"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/web/internal/webw5"
)

const (
	maxSource     = 256 << 10
	maxStatements = 2048
	maxDepth      = 24
	maxStoreLimit = 4096
	maxTextLen    = 4096
	maxStyles     = 16
	maxPages      = 64
	maxActions    = 64
	maxStores     = 16
	maxSeeds      = 256
)

// WebMode selects the web compilation target mode.
type WebMode string

const (
	ModeSSR     WebMode = "ssr"
	ModeHydrate WebMode = "hydrate"
	ModeSPA     WebMode = "spa"
	ModeEmbed   WebMode = "embed"
)

// WebRuntime selects the client execution runtime for non-SSR modes.
type WebRuntime string

const (
	RuntimeJS     WebRuntime = "js"
	RuntimeWasm   WebRuntime = "wasm"
	RuntimeHybrid WebRuntime = "hybrid"
)

// Options supplies precompiled assets owned by the caller or CLI (legacy SSR API).
type Options struct {
	CSS          []byte
	SourceSHA256 string
}

// CompileWebOptions configures web-v2 compilation across modes and runtimes.
type CompileWebOptions struct {
	Mode         WebMode
	Runtime      WebRuntime
	CSS          []byte
	SourceSHA256 string
	SourceFile   string
	SingleFile   bool
	SourceMap    bool
	OutDir       string
	Package      string
}

// Program is the checked and compiled output of an export web module.
type Program struct {
	Entry          string
	Title          string
	Go             []byte
	Styles         []string
	Pages          []string
	Actions        []string
	Stores         []string
	Mode           WebMode
	Runtime        WebRuntime
	ContractSHA256 string
	SourceSHA256   string
	CSS            []byte
	CSSHash        string
	CSSPath        string
	ClientJS       []byte
	ClientJSHash   string
	ClientJSPath   string
	Wasm           []byte
	WasmPath       string
	SourceMap      []byte
	HTML           []byte
	EmbedPackage   string
	ManifestJSON   []byte
	Files          map[string][]byte
}

var (
	classRe    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`)
	hrefRe     = regexp.MustCompile(`^/(?:[a-zA-Z0-9_-]+(?:/[a-zA-Z0-9_-]+)*)?(?:\?[a-zA-Z0-9_]+=[a-zA-Z0-9_-]+(?:&[a-zA-Z0-9_]+=[a-zA-Z0-9_-]+)*)?$`)
	svgPathRe  = regexp.MustCompile(`^[MmLlHhVvCcSsQqTtAaZz0-9., +-]+$`)
	numLitRe   = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)
	intLitRe   = regexp.MustCompile(`^-?[0-9]{1,9}$`)
	rangeRe    = regexp.MustCompile(`^([0-9]{1,4})\.\.([0-9]{1,4})$`)
	typedRngRe = regexp.MustCompile(`^Range<(-?[0-9]{1,9}),(-?[0-9]{1,9})>$`)
	typedTxtRe = regexp.MustCompile(`^text<([0-9]{1,4}),([0-9]{1,4})>$`)
	typedChRe  = regexp.MustCompile(`^choice<([a-zA-Z0-9_-]+(?:,[a-zA-Z0-9_-]+)*)>$`)
	interpRe   = regexp.MustCompile(`\{([^{}]+)\}`)
)

func w5IsASCIIBytes(bs []byte) bool {
	for _, b := range bs {
		if b >= 0x80 {
			return false
		}
	}
	return true
}

func w5ValidUTF8Cap(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s)
}

func isWebIdent(s string) bool {
	if !w5ValidUTF8Cap(s, 256) {
		return false
	}
	ok, err := webw5.TryIsWebIdent(s)
	return err == nil && ok
}

func isRouteSeg(s string) bool {
	if w5ValidUTF8Cap(s, 512) {
		if ok, err := webw5.TryIsRouteSeg(s); err == nil {
			return ok
		}
	}
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func isChoiceVal(s string) bool {
	if !w5ValidUTF8Cap(s, 256) {
		return false
	}
	ok, err := webw5.TryIsChoiceVal(s)
	return err == nil && ok
}

func isContainerTag(tag string) bool {
	if len(tag) > 16 || !w5ValidUTF8Cap(tag, 64) {
		return false
	}
	ok, err := webw5.TryIsContainerTag(tag)
	return err == nil && ok
}

func isTextLeafTag(tag string) bool {
	if len(tag) > 16 || !w5ValidUTF8Cap(tag, 64) {
		return false
	}
	ok, err := webw5.TryIsTextLeafTag(tag)
	return err == nil && ok
}

// IsWeb reports whether src declares an export web module on its first declaration line.
func IsWeb(src []byte) bool {
	if len(src) > maxSource || !bytes.Contains(src, []byte("web")) {
		return false
	}
	for len(src) > 0 {
		var line []byte
		line, src, _ = bytes.Cut(src, []byte{'\n'})
		if len(line) <= 4096 && w5IsASCIIBytes(line) {
			st, err := webw5.TryIsWebHeaderLine(line)
			if err == nil {
				switch st {
				case 0:
					continue
				case 1:
					return true
				default:
					return false
				}
			}
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' || string(line) == "fari 4" {
			continue
		}
		f := bytes.Fields(line)
		return len(f) >= 2 && string(f[0]) == "export" && string(f[1]) == "web"
	}
	return false
}

// StyleRefs parses src and returns its declared relative stylesheet paths in order.
func StyleRefs(src []byte) ([]string, error) {
	a, err := parse(src)
	if err != nil {
		return nil, err
	}
	return slices.Clone(a.styles), nil
}

// Compile parses, type-checks, and emits a formatted, stdlib-only Go HTTP server (SSR mode).
func Compile(src []byte, opt Options) (*Program, error) {
	return CompileWeb(src, CompileWebOptions{
		Mode:         ModeSSR,
		Runtime:      RuntimeJS,
		CSS:          opt.CSS,
		SourceSHA256: opt.SourceSHA256,
	})
}

// CompileWeb parses, type-checks, and compiles a Fari 4 web application for the
// selected mode (ssr|hydrate|spa|embed) and runtime (js|wasm|hybrid).
func CompileWeb(src []byte, opt CompileWebOptions) (*Program, error) {
	if opt.Mode == "" {
		opt.Mode = ModeSSR
	}
	switch opt.Mode {
	case ModeSSR, ModeHydrate, ModeSPA, ModeEmbed:
	default:
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unsupported web mode %q (want ssr, hydrate, spa, or embed)", opt.Mode)
	}
	if opt.Runtime == "" {
		opt.Runtime = RuntimeJS
	}
	switch opt.Runtime {
	case RuntimeJS, RuntimeWasm, RuntimeHybrid:
	default:
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unsupported web runtime %q (want js, wasm, or hybrid)", opt.Runtime)
	}

	a, err := parse(src)
	if err != nil {
		return nil, err
	}
	if opt.Mode != ModeSSR {
		if nested := findNestedEach(a); nested != nil {
			return nil, spec.NewDiag(spec.ErrTarget, nested.span, "nested each loops are not supported in %s mode (supported in ssr mode only)", opt.Mode)
		}
	}
	digest := opt.SourceSHA256
	if digest == "" {
		sum := sha256.Sum256(src)
		digest = hex.EncodeToString(sum[:])
	}

	contractJSON := buildContractJSON(a)
	contractSum := sha256.Sum256(contractJSON)
	contractSHA := hex.EncodeToString(contractSum[:])

	tr := assignHydrationAnchors(a)

	embedPkg := opt.Package
	if opt.Mode == ModeEmbed {
		if embedPkg == "" {
			embedPkg = a.entry
		}
		if !token.IsIdentifier(embedPkg) || embedPkg == "_" || embedPkg == "main" {
			return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "embed package %q must be an importable Go identifier", embedPkg)
		}
	}

	embedScope := ""
	finalCSS := bytes.Clone(opt.CSS)
	if opt.Mode == ModeEmbed {
		embedScope = a.entry + "_" + contractSHA[:8]
		if len(bytes.TrimSpace(finalCSS)) > 0 {
			finalCSS = scopeCSS(finalCSS, embedScope)
		}
	}

	var cssHash, cssPath string
	if len(bytes.TrimSpace(finalCSS)) > 0 {
		cssHash = shortHash12(finalCSS)
		if opt.Mode == ModeSSR {
			cssPath = "/style.css"
		} else {
			cssPath = "/style." + cssHash + ".css"
		}
	}

	var wasmBytes []byte
	var wasmPath string
	if opt.Mode != ModeSSR && opt.Runtime != RuntimeJS {
		wasmBytes = buildWebWasmModule(contractSHA)
		wasmHash := shortHash12(wasmBytes)
		wasmPath = "/app." + wasmHash + ".wasm"
	}

	var clientJS, sourceMap []byte
	var jsHash, jsPath string
	if opt.Mode != ModeSSR {
		clientJS, sourceMap = emitWebClientJS(a, tr, opt, contractSHA, digest, wasmPath, wasmBytes, embedScope)
		jsHash = shortHash12(clientJS)
		jsPath = "/app." + jsHash + ".mjs"
		if opt.SourceMap && len(sourceMap) > 0 && !(opt.Mode == ModeSPA && opt.SingleFile) {
			clientJS = append(clientJS, []byte(fmt.Sprintf("//# sourceMappingURL=app.%s.mjs.map\n", jsHash))...)
			if srcName := opt.SourceFile; srcName != "" {
				sourceMap = buildWebSourceMapV3(srcName, clientJS)
			} else {
				sourceMap = buildWebSourceMapV3(a.entry+".fari", clientJS)
			}
		}
	}

	pages := make([]string, len(a.pages))
	for i, p := range a.pages {
		pages[i] = p.path
	}
	actions := make([]string, len(a.actions))
	for i, ac := range a.actions {
		actions[i] = ac.path
	}
	stores := make([]string, len(a.stores))
	for i, st := range a.stores {
		stores[i] = st.name
	}

	prog := &Program{
		Entry:          a.entry,
		Title:          a.title,
		Styles:         slices.Clone(a.styles),
		Pages:          pages,
		Actions:        actions,
		Stores:         stores,
		Mode:           opt.Mode,
		Runtime:        opt.Runtime,
		ContractSHA256: contractSHA,
		SourceSHA256:   digest,
		CSS:            finalCSS,
		CSSHash:        cssHash,
		CSSPath:        cssPath,
		ClientJS:       clientJS,
		ClientJSHash:   jsHash,
		ClientJSPath:   jsPath,
		Wasm:           wasmBytes,
		WasmPath:       wasmPath,
		SourceMap:      sourceMap,
		EmbedPackage:   embedPkg,
		Files:          map[string][]byte{},
	}

	if opt.Mode == ModeSPA {
		spaScript := clientJS
		if !opt.SingleFile {
			// Also prepare single-file IIFE HTML for offline Prog.HTML.
			iifeOpt := opt
			iifeOpt.SingleFile = true
			spaScript, _ = emitWebClientJS(a, tr, iifeOpt, contractSHA, digest, wasmPath, wasmBytes, embedScope)
		}
		prog.HTML = buildSingleFileSPAHTML(a, finalCSS, spaScript, contractSHA, len(wasmBytes) > 0)
	}

	if opt.Mode == ModeEmbed || opt.Mode == ModeHydrate || opt.Mode == ModeSPA {
		prog.ManifestJSON = buildWebManifestJSON(a, opt, prog, embedScope)
	}

	var rawGo []byte
	if opt.Mode == ModeEmbed {
		rawGo, err = emitGoEmbed(a, prog, embedPkg, embedScope)
	} else if opt.Mode == ModeSPA {
		rawGo, err = emitGoSPA(a, prog)
	} else {
		rawGo, err = emitGoServer(a, prog)
	}
	if err != nil {
		return nil, err
	}
	formatted, err := format.Source(rawGo)
	if err != nil {
		return nil, fmt.Errorf("internal: format generated Go: %w", err)
	}
	prog.Go = formatted

	// Populate multi-file bundle map deterministically.
	switch opt.Mode {
	case ModeSSR:
		prog.Files["server.go"] = prog.Go
	case ModeHydrate:
		prog.Files["server.go"] = prog.Go
		if prog.ClientJSPath != "" {
			prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")] = prog.ClientJS
		}
		if prog.CSSPath != "" && len(prog.CSS) > 0 {
			prog.Files[strings.TrimPrefix(prog.CSSPath, "/")] = prog.CSS
		}
		if len(prog.SourceMap) > 0 && prog.ClientJSPath != "" {
			prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")+".map"] = prog.SourceMap
		}
		if prog.WasmPath != "" && len(prog.Wasm) > 0 {
			prog.Files[strings.TrimPrefix(prog.WasmPath, "/")] = prog.Wasm
		}
		prog.Files["manifest.json"] = prog.ManifestJSON
	case ModeSPA:
		if opt.SingleFile {
			prog.Files["index.html"] = prog.HTML
		} else {
			prog.Files["server.go"] = prog.Go
			prog.Files["index.html"] = prog.HTML
			if prog.ClientJSPath != "" {
				prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")] = prog.ClientJS
			}
			if prog.CSSPath != "" && len(prog.CSS) > 0 {
				prog.Files[strings.TrimPrefix(prog.CSSPath, "/")] = prog.CSS
			}
			if len(prog.SourceMap) > 0 && prog.ClientJSPath != "" {
				prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")+".map"] = prog.SourceMap
			}
			if prog.WasmPath != "" && len(prog.Wasm) > 0 {
				prog.Files[strings.TrimPrefix(prog.WasmPath, "/")] = prog.Wasm
			}
			prog.Files["manifest.json"] = prog.ManifestJSON
		}
	case ModeEmbed:
		prog.Files[embedPkg+".go"] = prog.Go
		if prog.ClientJSPath != "" {
			prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")] = prog.ClientJS
		}
		if prog.CSSPath != "" && len(prog.CSS) > 0 {
			prog.Files[strings.TrimPrefix(prog.CSSPath, "/")] = prog.CSS
		}
		if len(prog.SourceMap) > 0 && prog.ClientJSPath != "" {
			prog.Files[strings.TrimPrefix(prog.ClientJSPath, "/")+".map"] = prog.SourceMap
		}
		if prog.WasmPath != "" && len(prog.Wasm) > 0 {
			prog.Files[strings.TrimPrefix(prog.WasmPath, "/")] = prog.Wasm
		}
		prog.Files["manifest.json"] = prog.ManifestJSON
	}

	return prog, nil
}

type valType string

const (
	tyText valType = "text"
	tyInt  valType = "int"
	tyBool valType = "bool"
)

type tokenRec struct {
	text   string
	quoted bool
}

type lineRec struct {
	num  int
	span spec.Span
	toks []tokenRec
}

type app struct {
	entry     string
	title     string
	styles    []string
	states    []*stateDecl
	stateMap  map[string]*stateDecl
	stores    []*storeDecl
	storeMap  map[string]*storeDecl
	seeds     []*seedDecl
	actions   []*actionDecl
	actionMap map[string]*actionDecl
	pages     []*pageDecl
	pageMap   map[string]*pageDecl
	isV2      bool
}

type stateDecl struct {
	name string
	ty   valType
	lit  string
}

type fieldDecl struct {
	name    string
	ty      valType
	format  string
	minLen  int
	maxLen  int
	choices []string
	defLit  string
}

type storeDecl struct {
	name     string
	limit    int
	fields   []*fieldDecl
	fieldMap map[string]*fieldDecl
}

type seedDecl struct {
	store  *storeDecl
	values map[string]string
}

type paramDecl struct {
	name         string
	ty           valType
	format       string
	minLen       int
	maxLen       int
	hasNumBounds bool
	minNum       float64
	maxNum       float64
	choices      []string
	defVal       string
	hasDef       bool
}

type routeParam struct {
	name    string
	kind    string // "range", "int", "choice", "text"
	ty      valType
	minVal  int
	maxVal  int
	choices []string
	index   int
}

type actionDecl struct {
	path          string
	segments      []string
	routeParams   []*routeParam
	routeParamMap map[string]*routeParam
	isDynamic     bool
	params        []*paramDecl
	paramMap      map[string]*paramDecl
	stmts         []actionStmt
	redirect      *redirectTarget
	sourcePage    *pageDecl
	span          spec.Span
}

type redirectTarget struct {
	tmpl   string
	params []string
}

type actionStmt struct {
	kind     string
	store    *storeDecl
	field    *fieldDecl
	state    *stateDecl
	idParam  string
	boolVal  bool
	exprKind string
	exprVal  string
	values   map[string]struct{ kind, val string }
}

type queryDecl struct {
	name     string
	ty       valType
	choices  []string
	hasRange bool
	minVal   int
	maxVal   int
	defVal   string
}

type pageDecl struct {
	path          string
	segments      []string
	routeParams   []*routeParam
	routeParamMap map[string]*routeParam
	isDynamic     bool
	title         string
	queries       []*queryDecl
	queryMap      map[string]*queryDecl
	nodes         []*node
	span          spec.Span
}

type flagMod struct {
	cls  string
	cond *condExpr
}

type selectOption struct {
	val      string
	label    string
	selected *condExpr
}

type node struct {
	kind        string
	tag         string
	hk          string
	rhk         string
	formIdx     int
	classes     []string
	flags       []flagMod
	pressed     *condExpr
	ariaCurrent *condExpr
	ariaLive    string
	describedBy string
	tmpl        string
	href        string
	aria        string
	actionPath  string
	targetAct   *actionDecl
	inputName   string
	inputType   string
	inputLabel  string
	inputValue  string
	placeholder string
	required    bool
	maxLen      int
	minNum      string
	maxNum      string
	stepNum     string
	rows        int
	checked     *condExpr
	labelFor    string
	options     []selectOption
	svgW, svgH  string
	svgLabel    string
	svgArgs     []string
	cond        *condExpr
	loopVar     string
	loopStore   *storeDecl
	loopHasWh   bool
	loopField   string
	loopBool    bool
	loopRev     bool
	children    []*node
	elseNodes   []*node
	span        spec.Span
}

type valExpr struct {
	kind    string // state, query, route, loop_id, loop_field, count, lit_text, lit_int, lit_bool
	ty      valType
	name    string
	field   string
	store   *storeDecl
	hasFilt bool
	filtFld string
	filtVal bool
	lit     string
}

type condExpr struct {
	kind string // atom, cmp
	neg  bool
	atom *valExpr
	op   string
	lhs  *valExpr
	rhs  *valExpr
}

func tokenizeLine(raw string) ([]tokenRec, error) {
	var toks []tokenRec
	i := 0
	n := len(raw)
	for i < n {
		for i < n && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= n || raw[i] == '#' {
			break
		}
		if raw[i] == '"' {
			i++
			var b strings.Builder
			closed := false
			for i < n {
				c := raw[i]
				if c == '"' {
					i++
					closed = true
					break
				}
				if c == '\\' {
					if i+1 >= n {
						return nil, fmt.Errorf("unterminated escape in string")
					}
					switch raw[i+1] {
					case '"':
						b.WriteByte('"')
						i += 2
					case '\\':
						b.WriteByte('\\')
						i += 2
					case 'u':
						if i+6 > n {
							return nil, fmt.Errorf("short \\u escape")
						}
						code, err := strconv.ParseUint(raw[i+2:i+6], 16, 32)
						if err != nil || code < 0x20 || code == 0x7f || (code >= 0xd800 && code <= 0xdfff) {
							return nil, fmt.Errorf("invalid \\u escape")
						}
						b.WriteRune(rune(code))
						i += 6
					default:
						return nil, fmt.Errorf("unsupported escape \\%c", raw[i+1])
					}
					continue
				}
				if c < 0x20 || c == 0x7f {
					return nil, fmt.Errorf("control character in string")
				}
				r, sz := utf8.DecodeRuneInString(raw[i:])
				if r == utf8.RuneError && sz == 1 {
					return nil, fmt.Errorf("invalid UTF-8")
				}
				b.WriteRune(r)
				i += sz
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string")
			}
			toks = append(toks, tokenRec{text: b.String(), quoted: true})
			continue
		}
		start := i
		isRoute := raw[start] == '/'
		inGeneric := false
		for i < n && raw[i] != ' ' && raw[i] != '\t' && raw[i] != '#' && raw[i] != '"' {
			if raw[i] == '=' {
				if i > start {
					break
				}
				if i+1 < n && raw[i+1] == '=' {
					i += 2
					break
				}
				i++
				break
			}
			if (raw[i] == '!' || raw[i] == '<' || raw[i] == '>') && i+1 < n && raw[i+1] == '=' {
				if i > start {
					break
				}
				i += 2
				break
			}
			if raw[i] == '<' {
				if isRoute || raw[start:i] == "Range" || raw[start:i] == "choice" || raw[start:i] == "text" {
					inGeneric = true
					i++
					continue
				}
				if i > start {
					break
				}
				i++
				break
			}
			if raw[i] == '>' {
				if inGeneric {
					inGeneric = false
					i++
					continue
				}
				if i > start {
					break
				}
				i++
				break
			}
			i++
		}
		toks = append(toks, tokenRec{text: raw[start:i]})
	}
	return toks, nil
}

type parser struct {
	lines []lineRec
	pos   int
	app   *app
	sf    *spec.SourceFile
}

func (p *parser) eof() bool    { return p.pos >= len(p.lines) }
func (p *parser) cur() lineRec { return p.lines[p.pos] }
func (p *parser) errAt(sp spec.Span, f string, args ...any) error {
	return spec.NewDiag(spec.ErrSyntax, sp, f, args...)
}

func parse(src []byte) (*app, error) {
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "web source exceeds 256 KiB")
	}
	if !utf8.Valid(src) {
		return nil, spec.NewDiag(spec.ErrSyntax, spec.Span{}, "invalid UTF-8")
	}
	sf := spec.NewSourceFile("", src)
	var lines []lineRec
	num := 0
	for off := 0; off < len(src); {
		num++
		chunk, _, _ := bytes.Cut(src[off:], []byte{'\n'})
		raw := strings.TrimSuffix(string(chunk), "\r")
		sp := sf.SpanOf(off, off+len(raw))
		off += len(chunk) + 1
		toks, err := tokenizeLine(raw)
		if err != nil {
			return nil, spec.NewDiag(spec.ErrSyntax, sp, "%s", err)
		}
		if len(toks) == 0 {
			continue
		}
		if len(lines) >= maxStatements {
			return nil, spec.NewDiag(spec.ErrLimit, sp, "web app exceeds statement limit")
		}
		lines = append(lines, lineRec{num: num, span: sp, toks: toks})
	}
	if len(lines) < 2 || len(lines[0].toks) != 2 || lines[0].toks[0].quoted || lines[0].toks[0].text != "fari" || lines[0].toks[1].quoted || lines[0].toks[1].text != "4" {
		return nil, spec.NewDiag(spec.ErrSyntax, sf.SpanOf(0, min(len(src), 6)), "expected first line fari 4")
	}
	hdr := lines[1]
	if len(hdr.toks) != 3 || hdr.toks[0].text != "export" || hdr.toks[1].text != "web" || hdr.toks[2].quoted || !isWebIdent(hdr.toks[2].text) {
		return nil, spec.NewDiag(spec.ErrSyntax, hdr.span, "expected export web lower_snake_name")
	}
	a := &app{
		entry:     hdr.toks[2].text,
		title:     hdr.toks[2].text,
		stateMap:  map[string]*stateDecl{},
		storeMap:  map[string]*storeDecl{},
		actionMap: map[string]*actionDecl{},
		pageMap:   map[string]*pageDecl{},
	}
	p := &parser{lines: lines, pos: 2, app: a, sf: sf}
	closed := false
	for !p.eof() {
		ln := p.cur()
		op := ln.toks[0]
		if op.quoted {
			return nil, p.errAt(ln.span, "expected declaration keyword")
		}
		p.pos++
		switch op.text {
		case "end":
			if len(ln.toks) != 1 {
				return nil, p.errAt(ln.span, "unexpected tokens after end")
			}
			closed = true
			goto done
		case "title":
			if len(ln.toks) != 2 || !ln.toks[1].quoted || ln.toks[1].text == "" || len(ln.toks[1].text) > 200 {
				return nil, p.errAt(ln.span, "title expects a non-empty quoted string (<= 200 bytes)")
			}
			a.title = ln.toks[1].text
		case "style":
			if len(ln.toks) != 2 || !ln.toks[1].quoted || !validRelStyle(ln.toks[1].text) {
				return nil, p.errAt(ln.span, "style expects a relative .fari path without ..")
			}
			if len(a.styles) >= maxStyles {
				return nil, spec.NewDiag(spec.ErrLimit, ln.span, "too many stylesheets")
			}
			a.styles = append(a.styles, ln.toks[1].text)
		case "state":
			if err := p.parseState(ln); err != nil {
				return nil, err
			}
		case "store":
			if err := p.parseStore(ln); err != nil {
				return nil, err
			}
		case "seed":
			if err := p.parseSeed(ln); err != nil {
				return nil, err
			}
		case "action":
			if err := p.parseAction(ln); err != nil {
				return nil, err
			}
		case "page":
			if err := p.parsePage(ln); err != nil {
				return nil, err
			}
		default:
			return nil, p.errAt(ln.span, "unexpected declaration %q", op.text)
		}
	}
done:
	if !closed {
		return nil, p.errAt(sf.SpanOf(len(src), len(src)), "missing closing end for web app")
	}
	if !p.eof() {
		return nil, p.errAt(p.cur().span, "unexpected content after web app end")
	}
	if len(a.pages) == 0 {
		return nil, p.errAt(hdr.span, "web app requires at least one page")
	}
	if err := validateCrossRefs(a); err != nil {
		return nil, err
	}
	return a, nil
}

func validRelStyle(s string) bool {
	if len(s) > 256 || !w5ValidUTF8Cap(s, 512) {
		return false
	}
	ok, err := webw5.TryValidRelStyle(s)
	return err == nil && ok
}

func parseRoutePattern(raw string) (segments []string, params []*routeParam, paramMap map[string]*routeParam, isDyn bool, err error) {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return nil, nil, nil, false, fmt.Errorf("route must start with single /")
	}
	if raw == "/style.css" || raw == "/manifest.json" || strings.HasPrefix(raw, "/app.") || strings.HasPrefix(raw, "/style.") {
		return nil, nil, nil, false, fmt.Errorf("reserved route path %q", raw)
	}
	paramMap = map[string]*routeParam{}
	if raw == "/" {
		return nil, nil, paramMap, false, nil
	}
	if strings.HasSuffix(raw, "/") {
		return nil, nil, nil, false, fmt.Errorf("route %q must not end with /", raw)
	}
	segs := strings.Split(raw[1:], "/")
	for idx, seg := range segs {
		if strings.HasPrefix(seg, ":") {
			isDyn = true
			rest := seg[1:]
			name, specStr, ok := strings.Cut(rest, ":")
			if !ok {
				if !isWebIdent(rest) {
					return nil, nil, nil, false, fmt.Errorf("invalid route param %q", seg)
				}
				rp := &routeParam{name: rest, kind: "text", ty: tyText, minVal: 1, maxVal: 128, index: idx}
				if paramMap[rp.name] != nil {
					return nil, nil, nil, false, fmt.Errorf("duplicate route param %q", rp.name)
				}
				params = append(params, rp)
				paramMap[rp.name] = rp
				continue
			}
			if !isWebIdent(name) || paramMap[name] != nil {
				return nil, nil, nil, false, fmt.Errorf("invalid or duplicate route param %q", name)
			}
			rp := &routeParam{name: name, index: idx}
			switch {
			case specStr == "int":
				rp.kind, rp.ty = "int", tyInt
			case typedRngRe.MatchString(specStr):
				m := typedRngRe.FindStringSubmatch(specStr)
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo > hi {
					return nil, nil, nil, false, fmt.Errorf("invalid Range<%d,%d>", lo, hi)
				}
				rp.kind, rp.ty, rp.minVal, rp.maxVal = "range", tyInt, lo, hi
			case typedTxtRe.MatchString(specStr):
				m := typedTxtRe.FindStringSubmatch(specStr)
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo < 1 || hi < lo || hi > 256 {
					return nil, nil, nil, false, fmt.Errorf("invalid text<%d,%d>", lo, hi)
				}
				rp.kind, rp.ty, rp.minVal, rp.maxVal = "text", tyText, lo, hi
			case typedChRe.MatchString(specStr):
				m := typedChRe.FindStringSubmatch(specStr)
				rp.kind, rp.ty = "choice", tyText
				rp.choices = strings.Split(m[1], ",")
			default:
				return nil, nil, nil, false, fmt.Errorf("unsupported route param spec %q", specStr)
			}
			params = append(params, rp)
			paramMap[name] = rp
		} else {
			if !isRouteSeg(seg) {
				return nil, nil, nil, false, fmt.Errorf("invalid route segment %q", seg)
			}
		}
	}
	return segs, params, paramMap, isDyn, nil
}

func (p *parser) parseState(ln lineRec) error {
	if len(ln.toks) != 4 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || ln.toks[2].quoted || ln.toks[2].text != "=" {
		return p.errAt(ln.span, "expected state name = literal")
	}
	name := ln.toks[1].text
	if name == "count" || p.app.stateMap[name] != nil || p.app.storeMap[name] != nil {
		return p.errAt(ln.span, "duplicate or reserved state name %q", name)
	}
	v := ln.toks[3]
	sd := &stateDecl{name: name}
	switch {
	case v.quoted:
		if len(v.text) > maxTextLen {
			return p.errAt(ln.span, "state text literal too long")
		}
		sd.ty, sd.lit = tyText, v.text
	case v.text == "true" || v.text == "false":
		sd.ty, sd.lit = tyBool, v.text
	case intLitRe.MatchString(v.text):
		sd.ty, sd.lit = tyInt, v.text
	default:
		return p.errAt(ln.span, "state default must be a string, integer, true, or false")
	}
	p.app.states = append(p.app.states, sd)
	p.app.stateMap[name] = sd
	return nil
}

func (p *parser) parseStore(ln lineRec) error {
	if len(ln.toks) != 4 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || ln.toks[2].text != "limit" || ln.toks[3].quoted {
		return p.errAt(ln.span, "expected store name limit N")
	}
	lim, err := strconv.Atoi(ln.toks[3].text)
	if err != nil || lim < 1 || lim > maxStoreLimit {
		return p.errAt(ln.span, "store limit must be between 1 and %d", maxStoreLimit)
	}
	name := ln.toks[1].text
	if p.app.storeMap[name] != nil || p.app.stateMap[name] != nil {
		return p.errAt(ln.span, "duplicate store name %q", name)
	}
	if len(p.app.stores) >= maxStores {
		return spec.NewDiag(spec.ErrLimit, ln.span, "too many stores")
	}
	st := &storeDecl{name: name, limit: lim, fieldMap: map[string]*fieldDecl{}}
	for !p.eof() {
		fl := p.cur()
		p.pos++
		if !fl.toks[0].quoted && fl.toks[0].text == "end" && len(fl.toks) == 1 {
			if len(st.fields) == 0 {
				return p.errAt(fl.span, "store %q requires at least one field", name)
			}
			p.app.stores = append(p.app.stores, st)
			p.app.storeMap[name] = st
			return nil
		}
		if fl.toks[0].quoted || fl.toks[0].text != "field" || len(fl.toks) < 3 || fl.toks[1].quoted || !isWebIdent(fl.toks[1].text) {
			return p.errAt(fl.span, "expected field name type spec")
		}
		fn := fl.toks[1].text
		if fn == "id" || st.fieldMap[fn] != nil {
			return p.errAt(fl.span, "duplicate or reserved field %q", fn)
		}
		fd := &fieldDecl{name: fn}
		switch fl.toks[2].text {
		case "text":
			if len(fl.toks) != 4 || fl.toks[3].quoted {
				return p.errAt(fl.span, "text field expects min..max")
			}
			m := rangeRe.FindStringSubmatch(fl.toks[3].text)
			if m == nil {
				return p.errAt(fl.span, "text field expects min..max")
			}
			lo, _ := strconv.Atoi(m[1])
			hi, _ := strconv.Atoi(m[2])
			if lo < 0 || hi < 1 || lo > hi || hi > maxTextLen {
				return p.errAt(fl.span, "invalid text bounds")
			}
			fd.ty, fd.minLen, fd.maxLen = tyText, lo, hi
		case "email", "date", "number":
			p.app.isV2 = true
			fd.ty, fd.format, fd.minLen, fd.maxLen = tyText, fl.toks[2].text, 1, 254
			if len(fl.toks) == 4 && fl.toks[3].quoted {
				fd.defLit = fl.toks[3].text
			}
		case "bool":
			if len(fl.toks) != 4 || fl.toks[3].quoted || (fl.toks[3].text != "true" && fl.toks[3].text != "false") {
				return p.errAt(fl.span, "bool field expects default true or false")
			}
			fd.ty, fd.defLit = tyBool, fl.toks[3].text
		case "int":
			if len(fl.toks) != 4 || fl.toks[3].quoted || !intLitRe.MatchString(fl.toks[3].text) {
				return p.errAt(fl.span, "int field expects integer default")
			}
			fd.ty, fd.defLit = tyInt, fl.toks[3].text
		case "choice":
			p.app.isV2 = true
			if len(fl.toks) < 6 {
				return p.errAt(fl.span, "choice field expects options and default")
			}
			fd.ty = tyText
			rest := fl.toks[3:]
			for i := 0; i < len(rest); i++ {
				if rest[i].quoted {
					return p.errAt(fl.span, "choice options must be unquoted")
				}
				if rest[i].text == "default" {
					if i+2 != len(rest) || rest[i+1].quoted || !slices.Contains(fd.choices, rest[i+1].text) {
						return p.errAt(fl.span, "choice default must match an option")
					}
					fd.defLit = rest[i+1].text
					break
				}
				fd.choices = append(fd.choices, rest[i].text)
			}
			if fd.defLit == "" {
				return p.errAt(fl.span, "choice field requires default")
			}
		default:
			return p.errAt(fl.span, "unsupported field type %q", fl.toks[2].text)
		}
		st.fields = append(st.fields, fd)
		st.fieldMap[fn] = fd
	}
	return p.errAt(ln.span, "unterminated store %q", name)
}

func (p *parser) parseSeed(ln lineRec) error {
	if len(ln.toks) < 5 || ln.toks[1].quoted {
		return p.errAt(ln.span, "expected seed store field=value ...")
	}
	st := p.app.storeMap[ln.toks[1].text]
	if st == nil {
		return p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
	}
	if len(p.app.seeds) >= maxSeeds {
		return spec.NewDiag(spec.ErrLimit, ln.span, "too many seed rows")
	}
	vals := map[string]string{}
	for i := 2; i < len(ln.toks); i += 3 {
		if i+2 >= len(ln.toks) || ln.toks[i].quoted || ln.toks[i+1].text != "=" {
			return p.errAt(ln.span, "expected field=literal in seed")
		}
		fd := st.fieldMap[ln.toks[i].text]
		if fd == nil {
			return p.errAt(ln.span, "unknown field %q on store %q", ln.toks[i].text, st.name)
		}
		if err := checkFieldLit(fd, ln.toks[i+2]); err != nil {
			return p.errAt(ln.span, "%s", err)
		}
		vals[fd.name] = ln.toks[i+2].text
	}
	for _, fd := range st.fields {
		if _, ok := vals[fd.name]; !ok {
			if fd.ty == tyText && fd.minLen > 0 && fd.defLit == "" && len(fd.choices) == 0 {
				return p.errAt(ln.span, "seed for %q missing required field %q", st.name, fd.name)
			}
			vals[fd.name] = fd.defLit
		}
	}
	p.app.seeds = append(p.app.seeds, &seedDecl{store: st, values: vals})
	return nil
}

func checkFieldLit(fd *fieldDecl, tok tokenRec) error {
	switch fd.ty {
	case tyText:
		if len(fd.choices) > 0 {
			if tok.quoted && slices.Contains(fd.choices, tok.text) {
				return nil
			}
			if !tok.quoted && slices.Contains(fd.choices, tok.text) {
				return nil
			}
			return fmt.Errorf("field %q expects one of %v", fd.name, fd.choices)
		}
		if !tok.quoted {
			return fmt.Errorf("field %q expects quoted string", fd.name)
		}
		if len(tok.text) < fd.minLen || len(tok.text) > fd.maxLen {
			return fmt.Errorf("field %q length %d outside %d..%d", fd.name, len(tok.text), fd.minLen, fd.maxLen)
		}
	case tyBool:
		if tok.quoted || (tok.text != "true" && tok.text != "false") {
			return fmt.Errorf("field %q expects true or false", fd.name)
		}
	case tyInt:
		if tok.quoted || !intLitRe.MatchString(tok.text) {
			return fmt.Errorf("field %q expects integer", fd.name)
		}
	}
	return nil
}

func (p *parser) parseAction(ln lineRec) error {
	if len(ln.toks) != 2 || ln.toks[1].quoted {
		return p.errAt(ln.span, "action expects a valid route path (e.g. /add)")
	}
	path := ln.toks[1].text
	segs, rparams, rmap, isDyn, err := parseRoutePattern(path)
	if err != nil {
		return p.errAt(ln.span, "%s", err)
	}
	if isDyn {
		p.app.isV2 = true
	}
	if p.app.actionMap[path] != nil {
		return p.errAt(ln.span, "duplicate action route %q", path)
	}
	if len(p.app.actions) >= maxActions {
		return spec.NewDiag(spec.ErrLimit, ln.span, "too many actions")
	}
	ac := &actionDecl{
		path:          path,
		segments:      segs,
		routeParams:   rparams,
		routeParamMap: rmap,
		isDynamic:     isDyn,
		paramMap:      map[string]*paramDecl{},
		span:          ln.span,
	}
	// Make route params available as action params automatically (if not shadowed).
	for _, rp := range rparams {
		pd := &paramDecl{name: rp.name, ty: rp.ty}
		switch rp.kind {
		case "range":
			pd.hasNumBounds, pd.minNum, pd.maxNum = true, float64(rp.minVal), float64(rp.maxVal)
		case "choice":
			pd.choices = rp.choices
		case "text":
			pd.minLen, pd.maxLen = rp.minVal, rp.maxVal
		}
		ac.paramMap[rp.name] = pd
	}
	seenStmt := false
	for !p.eof() {
		sl := p.cur()
		p.pos++
		op := sl.toks[0]
		if op.quoted {
			return p.errAt(sl.span, "expected action statement")
		}
		switch op.text {
		case "end":
			if len(sl.toks) != 1 {
				return p.errAt(sl.span, "unexpected tokens after end")
			}
			if ac.redirect == nil {
				return p.errAt(sl.span, "action %q requires a redirect", path)
			}
			p.app.actions = append(p.app.actions, ac)
			p.app.actionMap[path] = ac
			return nil
		case "param":
			if seenStmt {
				return p.errAt(sl.span, "params must appear before action statements")
			}
			if err := p.parseParam(ac, sl); err != nil {
				return err
			}
		case "redirect":
			if ac.redirect != nil {
				return p.errAt(sl.span, "duplicate redirect")
			}
			rt, err := p.parseRedirect(ac, sl)
			if err != nil {
				return err
			}
			ac.redirect = rt
			seenStmt = true
		default:
			if ac.redirect != nil {
				return p.errAt(sl.span, "redirect must be the last statement in action")
			}
			seenStmt = true
			st, err := p.parseActionStmt(ac, sl)
			if err != nil {
				return err
			}
			ac.stmts = append(ac.stmts, st)
		}
	}
	return p.errAt(ln.span, "unterminated action %q", path)
}

func (p *parser) parseParam(ac *actionDecl, ln lineRec) error {
	if len(ln.toks) < 3 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || ln.toks[2].quoted {
		return p.errAt(ln.span, "expected param name type ...")
	}
	name := ln.toks[1].text
	if ac.paramMap[name] != nil {
		return p.errAt(ln.span, "duplicate param %q", name)
	}
	pd := &paramDecl{name: name}
	switch {
	case ln.toks[2].text == "text":
		if len(ln.toks) != 4 || ln.toks[3].quoted {
			return p.errAt(ln.span, "param text expects min..max")
		}
		m := rangeRe.FindStringSubmatch(ln.toks[3].text)
		if m == nil {
			return p.errAt(ln.span, "param text expects min..max")
		}
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		if lo < 0 || hi < 1 || lo > hi || hi > maxTextLen {
			return p.errAt(ln.span, "invalid text bounds")
		}
		pd.ty, pd.minLen, pd.maxLen = tyText, lo, hi
	case ln.toks[2].text == "email":
		p.app.isV2 = true
		pd.ty, pd.format, pd.minLen, pd.maxLen = tyText, "email", 3, 254
	case ln.toks[2].text == "date":
		p.app.isV2 = true
		pd.ty, pd.format, pd.minLen, pd.maxLen = tyText, "date", 10, 10
	case ln.toks[2].text == "number":
		p.app.isV2 = true
		pd.ty, pd.format, pd.minLen, pd.maxLen = tyText, "number", 1, 64
		if len(ln.toks) == 4 && !ln.toks[3].quoted {
			if m := rangeRe.FindStringSubmatch(ln.toks[3].text); m != nil {
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo > hi {
					return p.errAt(ln.span, "invalid number range")
				}
				pd.hasNumBounds, pd.minNum, pd.maxNum = true, float64(lo), float64(hi)
			}
		}
	case typedRngRe.MatchString(ln.toks[2].text):
		p.app.isV2 = true
		m := typedRngRe.FindStringSubmatch(ln.toks[2].text)
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		if lo > hi {
			return p.errAt(ln.span, "invalid Range<%d,%d>", lo, hi)
		}
		pd.ty, pd.format, pd.hasNumBounds, pd.minNum, pd.maxNum = tyInt, "range", true, float64(lo), float64(hi)
	case ln.toks[2].text == "int":
		pd.ty = tyInt
		if len(ln.toks) == 4 && !ln.toks[3].quoted {
			p.app.isV2 = true
			if m := rangeRe.FindStringSubmatch(ln.toks[3].text); m != nil {
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo > hi {
					return p.errAt(ln.span, "invalid int range")
				}
				pd.hasNumBounds, pd.minNum, pd.maxNum = true, float64(lo), float64(hi)
			} else {
				return p.errAt(ln.span, "param int expects optional min..max")
			}
		} else if len(ln.toks) != 3 {
			return p.errAt(ln.span, "param int takes at most one range argument")
		}
	case ln.toks[2].text == "bool":
		if len(ln.toks) != 3 {
			return p.errAt(ln.span, "param bool takes no arguments")
		}
		pd.ty = tyBool
	case ln.toks[2].text == "choice":
		if len(ln.toks) < 4 {
			return p.errAt(ln.span, "param choice expects one or more options")
		}
		pd.ty = tyText
		rest := ln.toks[3:]
		for i := 0; i < len(rest); i++ {
			if rest[i].quoted {
				return p.errAt(ln.span, "choice options must be unquoted identifiers")
			}
			if rest[i].text == "default" {
				if i+2 != len(rest) || rest[i+1].quoted || !slices.Contains(pd.choices, rest[i+1].text) {
					return p.errAt(ln.span, "default must match a declared choice option")
				}
				pd.defVal = rest[i+1].text
				pd.hasDef = true
				break
			}
			if !isChoiceVal(rest[i].text) {
				return p.errAt(ln.span, "invalid choice option %q", rest[i].text)
			}
			pd.choices = append(pd.choices, rest[i].text)
		}
		if len(pd.choices) == 0 {
			return p.errAt(ln.span, "param choice expects at least one option")
		}
	default:
		return p.errAt(ln.span, "unsupported param type %q", ln.toks[2].text)
	}
	ac.params = append(ac.params, pd)
	ac.paramMap[name] = pd
	return nil
}

func (p *parser) parseRedirect(ac *actionDecl, ln lineRec) (*redirectTarget, error) {
	if len(ln.toks) != 2 {
		return nil, p.errAt(ln.span, "redirect expects a local path")
	}
	raw := ln.toks[1].text
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return nil, p.errAt(ln.span, "redirect must be a single-slash local path")
	}
	var params []string
	var check strings.Builder
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(raw, -1) {
		check.WriteString(raw[last:loc[0]])
		pname := raw[loc[2]:loc[3]]
		pd := ac.paramMap[pname]
		if pd == nil || (len(pd.choices) == 0 && pd.ty != tyInt) {
			return nil, p.errAt(ln.span, "redirect interpolation %q must be a choice or int param", pname)
		}
		params = append(params, pname)
		check.WriteString("x")
		last = loc[1]
	}
	check.WriteString(raw[last:])
	if !hrefRe.MatchString(check.String()) {
		return nil, p.errAt(ln.span, "invalid redirect path %q", raw)
	}
	return &redirectTarget{tmpl: raw, params: params}, nil
}

func (p *parser) parseActionStmt(ac *actionDecl, ln lineRec) (actionStmt, error) {
	op := ln.toks[0].text
	switch op {
	case "insert":
		if len(ln.toks) < 5 || ln.toks[1].quoted {
			return actionStmt{}, p.errAt(ln.span, "expected insert store field=expr ...")
		}
		st := p.app.storeMap[ln.toks[1].text]
		if st == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
		}
		vals := map[string]struct{ kind, val string }{}
		for i := 2; i < len(ln.toks); i += 3 {
			if i+2 >= len(ln.toks) || ln.toks[i].quoted || ln.toks[i+1].text != "=" {
				return actionStmt{}, p.errAt(ln.span, "expected field=expr in insert")
			}
			fd := st.fieldMap[ln.toks[i].text]
			if fd == nil {
				return actionStmt{}, p.errAt(ln.span, "unknown field %q on %q", ln.toks[i].text, st.name)
			}
			ek, ev, err := resolveActionExpr(ac, fd.ty, ln.toks[i+2])
			if err != nil {
				return actionStmt{}, p.errAt(ln.span, "field %q: %s", fd.name, err)
			}
			vals[fd.name] = struct{ kind, val string }{ek, ev}
		}
		for _, fd := range st.fields {
			if _, ok := vals[fd.name]; !ok {
				if fd.ty == tyText && fd.minLen > 0 && fd.defLit == "" && len(fd.choices) == 0 {
					return actionStmt{}, p.errAt(ln.span, "insert into %q missing required field %q", st.name, fd.name)
				}
				vals[fd.name] = struct{ kind, val string }{"lit", fd.defLit}
			}
		}
		return actionStmt{kind: "insert", store: st, values: vals}, nil
	case "toggle":
		if len(ln.toks) != 4 || ln.toks[1].quoted || ln.toks[2].quoted || ln.toks[3].quoted {
			return actionStmt{}, p.errAt(ln.span, "expected toggle store id_param bool_field")
		}
		st := p.app.storeMap[ln.toks[1].text]
		if st == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
		}
		pd := ac.paramMap[ln.toks[2].text]
		if pd == nil || pd.ty != tyInt {
			return actionStmt{}, p.errAt(ln.span, "toggle expects an int param for id")
		}
		fd := st.fieldMap[ln.toks[3].text]
		if fd == nil || fd.ty != tyBool {
			return actionStmt{}, p.errAt(ln.span, "toggle expects a bool field")
		}
		return actionStmt{kind: "toggle", store: st, idParam: pd.name, field: fd}, nil
	case "set_field":
		if len(ln.toks) != 6 || ln.toks[1].quoted || ln.toks[2].quoted || ln.toks[3].quoted || ln.toks[4].text != "=" {
			return actionStmt{}, p.errAt(ln.span, "expected set_field store id_param field = expr")
		}
		st := p.app.storeMap[ln.toks[1].text]
		if st == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
		}
		pd := ac.paramMap[ln.toks[2].text]
		if pd == nil || pd.ty != tyInt {
			return actionStmt{}, p.errAt(ln.span, "set_field expects an int param for id")
		}
		fd := st.fieldMap[ln.toks[3].text]
		if fd == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown field %q", ln.toks[3].text)
		}
		ek, ev, err := resolveActionExpr(ac, fd.ty, ln.toks[5])
		if err != nil {
			return actionStmt{}, p.errAt(ln.span, "%s", err)
		}
		return actionStmt{kind: "set_field", store: st, idParam: pd.name, field: fd, exprKind: ek, exprVal: ev}, nil
	case "delete":
		if len(ln.toks) != 3 || ln.toks[1].quoted || ln.toks[2].quoted {
			return actionStmt{}, p.errAt(ln.span, "expected delete store id_param")
		}
		st := p.app.storeMap[ln.toks[1].text]
		if st == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
		}
		pd := ac.paramMap[ln.toks[2].text]
		if pd == nil || pd.ty != tyInt {
			return actionStmt{}, p.errAt(ln.span, "delete expects an int param for id")
		}
		return actionStmt{kind: "delete", store: st, idParam: pd.name}, nil
	case "delete_where":
		if len(ln.toks) != 5 || ln.toks[1].quoted || ln.toks[2].quoted || ln.toks[3].text != "==" || ln.toks[4].quoted || (ln.toks[4].text != "true" && ln.toks[4].text != "false") {
			return actionStmt{}, p.errAt(ln.span, "expected delete_where store bool_field == true|false")
		}
		st := p.app.storeMap[ln.toks[1].text]
		if st == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown store %q", ln.toks[1].text)
		}
		fd := st.fieldMap[ln.toks[2].text]
		if fd == nil || fd.ty != tyBool {
			return actionStmt{}, p.errAt(ln.span, "delete_where expects a bool field")
		}
		return actionStmt{kind: "delete_where", store: st, field: fd, boolVal: ln.toks[4].text == "true"}, nil
	case "set":
		if len(ln.toks) != 4 || ln.toks[1].quoted || ln.toks[2].text != "=" {
			return actionStmt{}, p.errAt(ln.span, "expected set state = expr")
		}
		sd := p.app.stateMap[ln.toks[1].text]
		if sd == nil {
			return actionStmt{}, p.errAt(ln.span, "unknown state %q", ln.toks[1].text)
		}
		ek, ev, err := resolveActionExpr(ac, sd.ty, ln.toks[3])
		if err != nil {
			return actionStmt{}, p.errAt(ln.span, "%s", err)
		}
		return actionStmt{kind: "set", state: sd, exprKind: ek, exprVal: ev}, nil
	case "inc", "dec":
		if len(ln.toks) != 2 || ln.toks[1].quoted {
			return actionStmt{}, p.errAt(ln.span, "expected %s int_state", op)
		}
		sd := p.app.stateMap[ln.toks[1].text]
		if sd == nil || sd.ty != tyInt {
			return actionStmt{}, p.errAt(ln.span, "%s expects an int state", op)
		}
		return actionStmt{kind: op, state: sd}, nil
	default:
		return actionStmt{}, p.errAt(ln.span, "unknown action statement %q", op)
	}
}

func resolveActionExpr(ac *actionDecl, want valType, tok tokenRec) (string, string, error) {
	if !tok.quoted {
		if pd := ac.paramMap[tok.text]; pd != nil {
			if pd.ty != want {
				return "", "", fmt.Errorf("param %q has type %s, want %s", pd.name, pd.ty, want)
			}
			return "param", pd.name, nil
		}
	}
	switch want {
	case tyText:
		if !tok.quoted {
			return "", "", fmt.Errorf("expected quoted text or text param, got %q", tok.text)
		}
		return "lit", tok.text, nil
	case tyBool:
		if tok.quoted || (tok.text != "true" && tok.text != "false") {
			return "", "", fmt.Errorf("expected true, false, or bool param")
		}
		return "lit", tok.text, nil
	case tyInt:
		if tok.quoted || !intLitRe.MatchString(tok.text) {
			return "", "", fmt.Errorf("expected integer or int param")
		}
		return "lit", tok.text, nil
	}
	return "", "", fmt.Errorf("invalid expression")
}

func (p *parser) parsePage(ln lineRec) error {
	if len(ln.toks) != 2 || ln.toks[1].quoted {
		return p.errAt(ln.span, "page expects a valid route path (e.g. /)")
	}
	path := ln.toks[1].text
	segs, rparams, rmap, isDyn, err := parseRoutePattern(path)
	if err != nil {
		return p.errAt(ln.span, "%s", err)
	}
	if isDyn {
		p.app.isV2 = true
	}
	if p.app.pageMap[path] != nil {
		return p.errAt(ln.span, "duplicate page route %q", path)
	}
	if len(p.app.pages) >= maxPages {
		return spec.NewDiag(spec.ErrLimit, ln.span, "too many pages")
	}
	pg := &pageDecl{
		path:          path,
		segments:      segs,
		routeParams:   rparams,
		routeParamMap: rmap,
		isDynamic:     isDyn,
		title:         p.app.title,
		queryMap:      map[string]*queryDecl{},
		span:          ln.span,
	}
	for !p.eof() {
		cl := p.cur()
		if !cl.toks[0].quoted && cl.toks[0].text == "title" {
			p.pos++
			if len(cl.toks) != 2 || !cl.toks[1].quoted || cl.toks[1].text == "" || len(cl.toks[1].text) > 200 {
				return p.errAt(cl.span, "page title expects a non-empty quoted string")
			}
			pg.title = cl.toks[1].text
			continue
		}
		if !cl.toks[0].quoted && cl.toks[0].text == "query" {
			p.pos++
			if err := p.parseQuery(pg, cl); err != nil {
				return err
			}
			continue
		}
		break
	}
	nodes, term, err := p.parseNodes(pg, nil, false, 0, false)
	if err != nil {
		return err
	}
	if term != "end" {
		return p.errAt(ln.span, "unterminated page %q", path)
	}
	pg.nodes = nodes
	p.app.pages = append(p.app.pages, pg)
	p.app.pageMap[path] = pg
	return nil
}

func (p *parser) parseQuery(pg *pageDecl, ln lineRec) error {
	if len(ln.toks) < 5 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || ln.toks[2].quoted {
		return p.errAt(ln.span, "expected query name choice|int|bool ... default val")
	}
	name := ln.toks[1].text
	if pg.queryMap[name] != nil || pg.routeParamMap[name] != nil {
		return p.errAt(ln.span, "duplicate query %q", name)
	}
	qd := &queryDecl{name: name}
	switch ln.toks[2].text {
	case "choice":
		if len(ln.toks) < 6 {
			return p.errAt(ln.span, "expected query name choice v1 v2 ... default v1")
		}
		qd.ty = tyText
		rest := ln.toks[3:]
		foundDef := false
		for i := 0; i < len(rest); i++ {
			if rest[i].quoted {
				return p.errAt(ln.span, "query choice options must be unquoted")
			}
			if rest[i].text == "default" {
				if i+2 != len(rest) || rest[i+1].quoted || !slices.Contains(qd.choices, rest[i+1].text) {
					return p.errAt(ln.span, "query default must match a declared choice")
				}
				qd.defVal = rest[i+1].text
				foundDef = true
				break
			}
			if !isChoiceVal(rest[i].text) {
				return p.errAt(ln.span, "invalid query option %q", rest[i].text)
			}
			qd.choices = append(qd.choices, rest[i].text)
		}
		if !foundDef || len(qd.choices) == 0 {
			return p.errAt(ln.span, "query choice requires options and default")
		}
	case "int":
		p.app.isV2 = true
		qd.ty = tyInt
		rest := ln.toks[3:]
		if len(rest) == 3 && !rest[0].quoted {
			if m := typedRngRe.FindStringSubmatch(rest[0].text); m != nil {
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo > hi {
					return p.errAt(ln.span, "invalid query range")
				}
				qd.hasRange, qd.minVal, qd.maxVal = true, lo, hi
				rest = rest[1:]
			} else if m := rangeRe.FindStringSubmatch(rest[0].text); m != nil {
				lo, _ := strconv.Atoi(m[1])
				hi, _ := strconv.Atoi(m[2])
				if lo > hi {
					return p.errAt(ln.span, "invalid query range")
				}
				qd.hasRange, qd.minVal, qd.maxVal = true, lo, hi
				rest = rest[1:]
			}
		}
		if len(rest) != 2 || rest[0].text != "default" || rest[1].quoted || !intLitRe.MatchString(rest[1].text) {
			return p.errAt(ln.span, "expected query name int [Range<lo,hi>] default N")
		}
		qd.defVal = rest[1].text
	case "bool":
		p.app.isV2 = true
		qd.ty = tyBool
		if len(ln.toks) != 5 || ln.toks[3].text != "default" || ln.toks[4].quoted || (ln.toks[4].text != "true" && ln.toks[4].text != "false") {
			return p.errAt(ln.span, "expected query name bool default true|false")
		}
		qd.defVal = ln.toks[4].text
	default:
		return p.errAt(ln.span, "unsupported query type %q", ln.toks[2].text)
	}
	pg.queries = append(pg.queries, qd)
	pg.queryMap[name] = qd
	return nil
}

type loopScope struct {
	name  string
	store *storeDecl
	outer *loopScope
}

func (ls *loopScope) lookup(name string) *storeDecl {
	for c := ls; c != nil; c = c.outer {
		if c.name == name {
			return c.store
		}
	}
	return nil
}

func parseClasses(toks []tokenRec) ([]string, error) {
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		if t.quoted || !classRe.MatchString(t.text) {
			return nil, fmt.Errorf("invalid CSS class %q", t.text)
		}
		out = append(out, t.text)
	}
	return out, nil
}

type blockMods struct {
	flags       []flagMod
	pressed     *condExpr
	ariaCurrent *condExpr
	ariaLive    string
}

func (p *parser) parseBlockMods(pg *pageDecl, ls *loopScope, allowPressed bool) (blockMods, error) {
	var m blockMods
	for !p.eof() {
		cl := p.cur()
		if cl.toks[0].quoted {
			break
		}
		switch cl.toks[0].text {
		case "flag":
			p.pos++
			if len(cl.toks) < 3 || cl.toks[1].quoted || !classRe.MatchString(cl.toks[1].text) {
				return m, p.errAt(cl.span, "expected flag class condition")
			}
			cond, err := p.parseCond(pg, ls, cl.toks[2:], cl.span)
			if err != nil {
				return m, err
			}
			m.flags = append(m.flags, flagMod{cls: cl.toks[1].text, cond: cond})
		case "pressed":
			if !allowPressed {
				return m, nil
			}
			p.pos++
			if len(cl.toks) < 2 {
				return m, p.errAt(cl.span, "expected pressed condition")
			}
			cond, err := p.parseCond(pg, ls, cl.toks[1:], cl.span)
			if err != nil {
				return m, err
			}
			m.pressed = cond
		case "current":
			p.pos++
			p.app.isV2 = true
			if len(cl.toks) < 2 {
				return m, p.errAt(cl.span, "expected current condition")
			}
			cond, err := p.parseCond(pg, ls, cl.toks[1:], cl.span)
			if err != nil {
				return m, err
			}
			m.ariaCurrent = cond
		case "live":
			p.pos++
			p.app.isV2 = true
			if len(cl.toks) != 2 || cl.toks[1].quoted || (cl.toks[1].text != "polite" && cl.toks[1].text != "assertive" && cl.toks[1].text != "off") {
				return m, p.errAt(cl.span, "live expects polite, assertive, or off")
			}
			m.ariaLive = cl.toks[1].text
		default:
			return m, nil
		}
	}
	return m, nil
}

func (p *parser) checkHref(pg *pageDecl, ls *loopScope, raw string, sp spec.Span) error {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return p.errAt(sp, "link path must be a single-slash local path")
	}
	var check strings.Builder
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(raw, -1) {
		check.WriteString(raw[last:loc[0]])
		inner, err := tokenizeLine(raw[loc[2]:loc[3]])
		if err != nil {
			return p.errAt(sp, "href interpolation: %s", err)
		}
		if _, err := p.parseVal(pg, ls, inner, sp); err != nil {
			return err
		}
		check.WriteString("x")
		last = loc[1]
	}
	check.WriteString(raw[last:])
	if !hrefRe.MatchString(check.String()) {
		return p.errAt(sp, "invalid local href %q", raw)
	}
	return nil
}

func (p *parser) parseNodes(pg *pageDecl, ls *loopScope, allowElse bool, depth int, inSVG bool) ([]*node, string, error) {
	if depth > maxDepth {
		return nil, "", spec.NewDiag(spec.ErrLimit, p.cur().span, "node nesting exceeds limit")
	}
	var nodes []*node
	for !p.eof() {
		ln := p.cur()
		if ln.toks[0].quoted {
			return nil, "", p.errAt(ln.span, "expected node keyword")
		}
		op := ln.toks[0].text
		p.pos++
		if op == "end" && len(ln.toks) == 1 {
			return nodes, "end", nil
		}
		if op == "else" && allowElse && len(ln.toks) == 1 {
			return nodes, "else", nil
		}
		if inSVG {
			nd, err := p.parseSVGChild(ln)
			if err != nil {
				return nil, "", err
			}
			nodes = append(nodes, nd)
			continue
		}
		switch {
		case isContainerTag(op):
			cls, err := parseClasses(ln.toks[1:])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			mods, err := p.parseBlockMods(pg, ls, false)
			if err != nil {
				return nil, "", err
			}
			ch, term, err := p.parseNodes(pg, ls, false, depth+1, false)
			if err != nil {
				return nil, "", err
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated <%s>", op)
			}
			nodes = append(nodes, &node{
				kind: "container", tag: op, classes: cls, flags: mods.flags, ariaLive: mods.ariaLive, children: ch, span: ln.span,
			})
		case op == "label" && len(ln.toks) >= 4 && !ln.toks[1].quoted && ln.toks[1].text == "for":
			p.app.isV2 = true
			if ln.toks[2].quoted || !isWebIdent(ln.toks[2].text) || !ln.toks[len(ln.toks)-1].quoted {
				return nil, "", p.errAt(ln.span, "expected label for field_name [class...] \"text\"")
			}
			cls, err := parseClasses(ln.toks[3 : len(ln.toks)-1])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			tmpl := ln.toks[len(ln.toks)-1].text
			if err := p.checkTemplate(pg, ls, tmpl, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "leaf", tag: "label", labelFor: ln.toks[2].text, classes: cls, tmpl: tmpl, span: ln.span})
		case isTextLeafTag(op):
			if len(ln.toks) < 2 || !ln.toks[len(ln.toks)-1].quoted {
				return nil, "", p.errAt(ln.span, "expected %s [class...] \"text\"", op)
			}
			cls, err := parseClasses(ln.toks[1 : len(ln.toks)-1])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			tmpl := ln.toks[len(ln.toks)-1].text
			if err := p.checkTemplate(pg, ls, tmpl, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "leaf", tag: op, classes: cls, tmpl: tmpl, span: ln.span})
		case op == "text":
			if len(ln.toks) != 2 || !ln.toks[1].quoted {
				return nil, "", p.errAt(ln.span, "expected text \"...\"")
			}
			if err := p.checkTemplate(pg, ls, ln.toks[1].text, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "text", tmpl: ln.toks[1].text, span: ln.span})
		case op == "link":
			if len(ln.toks) < 3 || !ln.toks[1].quoted || !ln.toks[len(ln.toks)-1].quoted {
				return nil, "", p.errAt(ln.span, "expected link \"/path\" [class...] \"text\"")
			}
			if err := p.checkHref(pg, ls, ln.toks[1].text, ln.span); err != nil {
				return nil, "", err
			}
			cls, err := parseClasses(ln.toks[2 : len(ln.toks)-1])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			tmpl := ln.toks[len(ln.toks)-1].text
			if err := p.checkTemplate(pg, ls, tmpl, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "link", href: ln.toks[1].text, classes: cls, tmpl: tmpl, span: ln.span})
		case op == "a":
			if len(ln.toks) < 2 || !ln.toks[1].quoted {
				return nil, "", p.errAt(ln.span, "expected a \"/path\" [class...]")
			}
			if err := p.checkHref(pg, ls, ln.toks[1].text, ln.span); err != nil {
				return nil, "", err
			}
			cls, err := parseClasses(ln.toks[2:])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			mods, err := p.parseBlockMods(pg, ls, false)
			if err != nil {
				return nil, "", err
			}
			ch, term, err := p.parseNodes(pg, ls, false, depth+1, false)
			if err != nil {
				return nil, "", err
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated a block")
			}
			nodes = append(nodes, &node{
				kind: "a", href: ln.toks[1].text, classes: cls, flags: mods.flags, ariaCurrent: mods.ariaCurrent, children: ch, span: ln.span,
			})
		case op == "form":
			if len(ln.toks) < 2 {
				return nil, "", p.errAt(ln.span, "expected form /action [class...]")
			}
			if err := p.checkHref(pg, ls, ln.toks[1].text, ln.span); err != nil {
				return nil, "", err
			}
			cls, err := parseClasses(ln.toks[2:])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			ch, term, err := p.parseNodes(pg, ls, false, depth+1, false)
			if err != nil {
				return nil, "", err
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated form block")
			}
			nodes = append(nodes, &node{kind: "form", actionPath: ln.toks[1].text, classes: cls, children: ch, span: ln.span})
		case op == "input":
			nd, err := p.parseInput(pg, ls, ln)
			if err != nil {
				return nil, "", err
			}
			nodes = append(nodes, nd)
		case op == "textarea":
			nd, err := p.parseTextarea(ln)
			if err != nil {
				return nil, "", err
			}
			nodes = append(nodes, nd)
		case op == "select":
			nd, err := p.parseSelect(pg, ls, ln)
			if err != nil {
				return nil, "", err
			}
			nodes = append(nodes, nd)
		case op == "hidden":
			if len(ln.toks) != 3 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || !ln.toks[2].quoted {
				return nil, "", p.errAt(ln.span, "expected hidden name \"value\"")
			}
			if err := p.checkTemplate(pg, ls, ln.toks[2].text, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "hidden", inputName: ln.toks[1].text, tmpl: ln.toks[2].text, span: ln.span})
		case op == "button":
			if len(ln.toks) < 2 || !ln.toks[len(ln.toks)-1].quoted {
				return nil, "", p.errAt(ln.span, "expected button [class...] \"text\"")
			}
			cls, err := parseClasses(ln.toks[1 : len(ln.toks)-1])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			tmpl := ln.toks[len(ln.toks)-1].text
			if err := p.checkTemplate(pg, ls, tmpl, ln.span); err != nil {
				return nil, "", err
			}
			nodes = append(nodes, &node{kind: "button", classes: cls, tmpl: tmpl, span: ln.span})
		case op == "submit":
			if len(ln.toks) < 2 || !ln.toks[len(ln.toks)-1].quoted {
				return nil, "", p.errAt(ln.span, "expected submit [class...] \"aria-label\"")
			}
			cls, err := parseClasses(ln.toks[1 : len(ln.toks)-1])
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			aria := ln.toks[len(ln.toks)-1].text
			if err := p.checkTemplate(pg, ls, aria, ln.span); err != nil {
				return nil, "", err
			}
			mods, err := p.parseBlockMods(pg, ls, true)
			if err != nil {
				return nil, "", err
			}
			ch, term, err := p.parseNodes(pg, ls, false, depth+1, false)
			if err != nil {
				return nil, "", err
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated submit block")
			}
			nodes = append(nodes, &node{kind: "submit", classes: cls, aria: aria, flags: mods.flags, pressed: mods.pressed, children: ch, span: ln.span})
		case op == "svg":
			if len(ln.toks) < 3 || ln.toks[1].quoted || ln.toks[2].quoted || !numLitRe.MatchString(ln.toks[1].text) || !numLitRe.MatchString(ln.toks[2].text) {
				return nil, "", p.errAt(ln.span, "expected svg width height [class...] [\"label\"]")
			}
			clsToks := ln.toks[3:]
			svgLabel := ""
			if len(clsToks) > 0 && clsToks[len(clsToks)-1].quoted {
				svgLabel = clsToks[len(clsToks)-1].text
				clsToks = clsToks[:len(clsToks)-1]
				p.app.isV2 = true
			}
			cls, err := parseClasses(clsToks)
			if err != nil {
				return nil, "", p.errAt(ln.span, "%s", err)
			}
			ch, term, err := p.parseNodes(pg, ls, false, depth+1, true)
			if err != nil {
				return nil, "", err
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated svg block")
			}
			nodes = append(nodes, &node{kind: "svg", svgW: ln.toks[1].text, svgH: ln.toks[2].text, svgLabel: svgLabel, classes: cls, children: ch, span: ln.span})
		case op == "when":
			cond, err := p.parseCond(pg, ls, ln.toks[1:], ln.span)
			if err != nil {
				return nil, "", err
			}
			thenNodes, term, err := p.parseNodes(pg, ls, true, depth+1, false)
			if err != nil {
				return nil, "", err
			}
			var elseNodes []*node
			if term == "else" {
				elseNodes, term, err = p.parseNodes(pg, ls, false, depth+1, false)
				if err != nil {
					return nil, "", err
				}
			}
			if term != "end" {
				return nil, "", p.errAt(ln.span, "unterminated when block")
			}
			nodes = append(nodes, &node{kind: "when", cond: cond, children: thenNodes, elseNodes: elseNodes, span: ln.span})
		case op == "each":
			nd, err := p.parseEach(pg, ls, ln, depth)
			if err != nil {
				return nil, "", err
			}
			nodes = append(nodes, nd)
		default:
			return nil, "", p.errAt(ln.span, "unknown node %q", op)
		}
	}
	return nil, "", p.errAt(p.lines[len(p.lines)-1].span, "unexpected end of file; missing end")
}

func (p *parser) parseInput(pg *pageDecl, ls *loopScope, ln lineRec) (*node, error) {
	if len(ln.toks) < 3 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || !ln.toks[2].quoted {
		return nil, p.errAt(ln.span, "expected input name \"placeholder\" [type ...] [label \"...\"] [required] [max N] [class...]")
	}
	nd := &node{kind: "input", inputName: ln.toks[1].text, inputType: "text", placeholder: ln.toks[2].text, span: ln.span}
	for i := 3; i < len(ln.toks); i++ {
		t := ln.toks[i]
		if t.quoted {
			return nil, p.errAt(ln.span, "unexpected quoted token in input")
		}
		consumeEq := func() {
			if i+1 < len(ln.toks) && !ln.toks[i+1].quoted && ln.toks[i+1].text == "=" {
				i++
			}
		}
		switch t.text {
		case "required":
			nd.required = true
		case "type":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "input type expects text|number|email|date|checkbox|radio")
			}
			it := ln.toks[i+1].text
			switch it {
			case "text", "number", "email", "date", "checkbox", "radio":
				nd.inputType = it
			default:
				return nil, p.errAt(ln.span, "unsupported input type %q", it)
			}
			i++
		case "label":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || !ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "input label expects quoted string")
			}
			nd.inputLabel = ln.toks[i+1].text
			i++
		case "value":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || !ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "input value expects quoted string")
			}
			nd.inputValue = ln.toks[i+1].text
			i++
		case "describedby":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || !ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "describedby expects quoted id")
			}
			nd.describedBy = ln.toks[i+1].text
			i++
		case "min":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted || !numLitRe.MatchString(ln.toks[i+1].text) {
				return nil, p.errAt(ln.span, "min expects numeric literal")
			}
			nd.minNum = ln.toks[i+1].text
			i++
		case "step":
			p.app.isV2 = true
			consumeEq()
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted || !numLitRe.MatchString(ln.toks[i+1].text) {
				return nil, p.errAt(ln.span, "step expects numeric literal")
			}
			nd.stepNum = ln.toks[i+1].text
			i++
		case "max":
			consumeEq()
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "max expects integer")
			}
			if nd.inputType == "number" {
				if !numLitRe.MatchString(ln.toks[i+1].text) {
					return nil, p.errAt(ln.span, "invalid max value")
				}
				nd.maxNum = ln.toks[i+1].text
			} else {
				n, err := strconv.Atoi(ln.toks[i+1].text)
				if err != nil || n < 1 || n > maxTextLen {
					return nil, p.errAt(ln.span, "invalid max length")
				}
				nd.maxLen = n
			}
			i++
		case "checked":
			p.app.isV2 = true
			if i+1 >= len(ln.toks) {
				return nil, p.errAt(ln.span, "checked expects condition")
			}
			cond, err := p.parseCond(pg, ls, []tokenRec{ln.toks[i+1]}, ln.span)
			if err != nil {
				return nil, err
			}
			nd.checked = cond
			i++
		default:
			if !classRe.MatchString(t.text) {
				return nil, p.errAt(ln.span, "invalid CSS class %q", t.text)
			}
			nd.classes = append(nd.classes, t.text)
		}
	}
	return nd, nil
}

func (p *parser) parseTextarea(ln lineRec) (*node, error) {
	p.app.isV2 = true
	if len(ln.toks) < 3 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || !ln.toks[2].quoted {
		return nil, p.errAt(ln.span, "expected textarea name \"placeholder\" [label \"...\"] [rows N] [max N] [required] [class...]")
	}
	nd := &node{kind: "textarea", inputName: ln.toks[1].text, placeholder: ln.toks[2].text, rows: 3, span: ln.span}
	for i := 3; i < len(ln.toks); i++ {
		t := ln.toks[i]
		if t.quoted {
			return nil, p.errAt(ln.span, "unexpected quoted token in textarea")
		}
		switch t.text {
		case "required":
			nd.required = true
		case "label":
			if i+1 >= len(ln.toks) || !ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "textarea label expects quoted string")
			}
			nd.inputLabel = ln.toks[i+1].text
			i++
		case "rows":
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "rows expects integer")
			}
			r, err := strconv.Atoi(ln.toks[i+1].text)
			if err != nil || r < 1 || r > 40 {
				return nil, p.errAt(ln.span, "rows must be 1..40")
			}
			nd.rows = r
			i++
		case "max":
			if i+1 >= len(ln.toks) || ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "max expects integer")
			}
			n, err := strconv.Atoi(ln.toks[i+1].text)
			if err != nil || n < 1 || n > maxTextLen {
				return nil, p.errAt(ln.span, "invalid max length")
			}
			nd.maxLen = n
			i++
		default:
			if !classRe.MatchString(t.text) {
				return nil, p.errAt(ln.span, "invalid CSS class %q", t.text)
			}
			nd.classes = append(nd.classes, t.text)
		}
	}
	return nd, nil
}

func (p *parser) parseSelect(pg *pageDecl, ls *loopScope, ln lineRec) (*node, error) {
	p.app.isV2 = true
	if len(ln.toks) < 2 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) {
		return nil, p.errAt(ln.span, "expected select name [label \"...\"] [required] [class...]")
	}
	nd := &node{kind: "select", inputName: ln.toks[1].text, span: ln.span}
	for i := 2; i < len(ln.toks); i++ {
		t := ln.toks[i]
		if t.quoted {
			return nil, p.errAt(ln.span, "unexpected quoted token in select")
		}
		switch t.text {
		case "required":
			nd.required = true
		case "label":
			if i+1 >= len(ln.toks) || !ln.toks[i+1].quoted {
				return nil, p.errAt(ln.span, "select label expects quoted string")
			}
			nd.inputLabel = ln.toks[i+1].text
			i++
		default:
			if !classRe.MatchString(t.text) {
				return nil, p.errAt(ln.span, "invalid CSS class %q", t.text)
			}
			nd.classes = append(nd.classes, t.text)
		}
	}
	for !p.eof() {
		ol := p.cur()
		p.pos++
		if !ol.toks[0].quoted && ol.toks[0].text == "end" && len(ol.toks) == 1 {
			if len(nd.options) == 0 {
				return nil, p.errAt(ol.span, "select %q requires at least one option", nd.inputName)
			}
			return nd, nil
		}
		if ol.toks[0].quoted || ol.toks[0].text != "option" || len(ol.toks) < 3 || !ol.toks[1].quoted || !ol.toks[2].quoted {
			return nil, p.errAt(ol.span, "expected option \"value\" \"label\" [selected cond]")
		}
		opt := selectOption{val: ol.toks[1].text, label: ol.toks[2].text}
		if len(ol.toks) > 3 {
			if ol.toks[3].quoted || ol.toks[3].text != "selected" || len(ol.toks) < 5 {
				return nil, p.errAt(ol.span, "expected selected condition on option")
			}
			cond, err := p.parseCond(pg, ls, ol.toks[4:], ol.span)
			if err != nil {
				return nil, err
			}
			opt.selected = cond
		}
		nd.options = append(nd.options, opt)
	}
	return nil, p.errAt(ln.span, "unterminated select %q", nd.inputName)
}

func (p *parser) parseSVGChild(ln lineRec) (*node, error) {
	op := ln.toks[0].text
	nums := func(args []tokenRec) ([]string, error) {
		out := make([]string, len(args))
		for i, t := range args {
			if t.quoted || !numLitRe.MatchString(t.text) {
				return nil, fmt.Errorf("expected numeric SVG coordinate, got %q", t.text)
			}
			out[i] = t.text
		}
		return out, nil
	}
	switch op {
	case "path":
		if len(ln.toks) != 2 || !ln.toks[1].quoted || len(ln.toks[1].text) > 2048 || !svgPathRe.MatchString(ln.toks[1].text) {
			return nil, p.errAt(ln.span, "svg path expects a safe quoted path string")
		}
		return &node{kind: "path", svgArgs: []string{ln.toks[1].text}}, nil
	case "rect":
		if len(ln.toks) != 5 && len(ln.toks) != 6 {
			return nil, p.errAt(ln.span, "svg rect expects x y w h [rx]")
		}
		a, err := nums(ln.toks[1:])
		if err != nil {
			return nil, p.errAt(ln.span, "%s", err)
		}
		return &node{kind: "rect", svgArgs: a}, nil
	case "circle":
		if len(ln.toks) != 4 {
			return nil, p.errAt(ln.span, "svg circle expects cx cy r")
		}
		a, err := nums(ln.toks[1:])
		if err != nil {
			return nil, p.errAt(ln.span, "%s", err)
		}
		return &node{kind: "circle", svgArgs: a}, nil
	case "line":
		if len(ln.toks) != 5 {
			return nil, p.errAt(ln.span, "svg line expects x1 y1 x2 y2")
		}
		a, err := nums(ln.toks[1:])
		if err != nil {
			return nil, p.errAt(ln.span, "%s", err)
		}
		return &node{kind: "line", svgArgs: a}, nil
	default:
		return nil, p.errAt(ln.span, "unsupported svg element %q", op)
	}
}

func (p *parser) parseEach(pg *pageDecl, ls *loopScope, ln lineRec, depth int) (*node, error) {
	if len(ln.toks) < 4 || ln.toks[1].quoted || !isWebIdent(ln.toks[1].text) || ln.toks[2].text != "in" || ln.toks[3].quoted {
		return nil, p.errAt(ln.span, "expected each var in store [where field == true|false] [reverse]")
	}
	vname := ln.toks[1].text
	if ls.lookup(vname) != nil || vname == "count" {
		return nil, p.errAt(ln.span, "loop variable %q shadows an outer variable or keyword", vname)
	}
	st := p.app.storeMap[ln.toks[3].text]
	if st == nil {
		return nil, p.errAt(ln.span, "unknown store %q", ln.toks[3].text)
	}
	nd := &node{kind: "each", loopVar: vname, loopStore: st, span: ln.span}
	i := 4
	if i < len(ln.toks) && ln.toks[i].text == "where" {
		if i+3 >= len(ln.toks) || ln.toks[i+1].quoted || ln.toks[i+2].text != "==" || ln.toks[i+3].quoted || (ln.toks[i+3].text != "true" && ln.toks[i+3].text != "false") {
			return nil, p.errAt(ln.span, "each where expects bool_field == true|false")
		}
		fd := st.fieldMap[ln.toks[i+1].text]
		if fd == nil || fd.ty != tyBool {
			return nil, p.errAt(ln.span, "each where expects a bool field")
		}
		nd.loopHasWh = true
		nd.loopField = fd.name
		nd.loopBool = ln.toks[i+3].text == "true"
		i += 4
	}
	if i < len(ln.toks) && ln.toks[i].text == "reverse" {
		nd.loopRev = true
		i++
	}
	if i != len(ln.toks) {
		return nil, p.errAt(ln.span, "unexpected trailing token in each")
	}
	inner := &loopScope{name: vname, store: st, outer: ls}
	ch, term, err := p.parseNodes(pg, inner, false, depth+1, false)
	if err != nil {
		return nil, err
	}
	if term != "end" {
		return nil, p.errAt(ln.span, "unterminated each block")
	}
	nd.children = ch
	return nd, nil
}

func (p *parser) parseVal(pg *pageDecl, ls *loopScope, toks []tokenRec, sp spec.Span) (*valExpr, error) {
	if len(toks) == 0 {
		return nil, p.errAt(sp, "expected value")
	}
	if !toks[0].quoted && toks[0].text == "count" {
		if len(toks) < 2 || len(toks) > 3 || toks[1].quoted {
			return nil, p.errAt(sp, "expected count store [bool_field|!bool_field]")
		}
		st := p.app.storeMap[toks[1].text]
		if st == nil {
			return nil, p.errAt(sp, "unknown store %q", toks[1].text)
		}
		ve := &valExpr{kind: "count", ty: tyInt, store: st}
		if len(toks) == 3 {
			f := toks[2].text
			val := true
			if strings.HasPrefix(f, "!") {
				val = false
				f = f[1:]
			}
			fd := st.fieldMap[f]
			if fd == nil || fd.ty != tyBool {
				return nil, p.errAt(sp, "count filter %q must be a bool field", f)
			}
			ve.hasFilt, ve.filtFld, ve.filtVal = true, fd.name, val
		}
		return ve, nil
	}
	if len(toks) != 1 {
		return nil, p.errAt(sp, "unexpected tokens in expression")
	}
	t := toks[0]
	if t.quoted {
		return &valExpr{kind: "lit_text", ty: tyText, lit: t.text}, nil
	}
	if t.text == "true" || t.text == "false" {
		return &valExpr{kind: "lit_bool", ty: tyBool, lit: t.text}, nil
	}
	if intLitRe.MatchString(t.text) {
		return &valExpr{kind: "lit_int", ty: tyInt, lit: t.text}, nil
	}
	if vname, fname, ok := strings.Cut(t.text, "."); ok {
		st := ls.lookup(vname)
		if st == nil {
			return nil, p.errAt(sp, "unknown loop variable %q", vname)
		}
		if fname == "id" {
			return &valExpr{kind: "loop_id", ty: tyInt, name: vname}, nil
		}
		fd := st.fieldMap[fname]
		if fd == nil {
			return nil, p.errAt(sp, "unknown field %q on %q", fname, st.name)
		}
		return &valExpr{kind: "loop_field", ty: fd.ty, name: vname, field: fd.name}, nil
	}
	if rp := pg.routeParamMap[t.text]; rp != nil {
		return &valExpr{kind: "route", ty: rp.ty, name: rp.name}, nil
	}
	if qd := pg.queryMap[t.text]; qd != nil {
		return &valExpr{kind: "query", ty: qd.ty, name: qd.name}, nil
	}
	if sd := p.app.stateMap[t.text]; sd != nil {
		return &valExpr{kind: "state", ty: sd.ty, name: sd.name}, nil
	}
	return nil, p.errAt(sp, "unknown identifier %q", t.text)
}

func (p *parser) parseCond(pg *pageDecl, ls *loopScope, toks []tokenRec, sp spec.Span) (*condExpr, error) {
	if len(toks) == 0 {
		return nil, p.errAt(sp, "expected condition")
	}
	opIdx := -1
	opStr := ""
	for i, t := range toks {
		if !t.quoted && (t.text == "==" || t.text == "!=" || t.text == "<" || t.text == "<=" || t.text == ">" || t.text == ">=") {
			opIdx = i
			opStr = t.text
			break
		}
	}
	if opIdx >= 0 {
		lhs, err := p.parseVal(pg, ls, toks[:opIdx], sp)
		if err != nil {
			return nil, err
		}
		rhs, err := p.parseVal(pg, ls, toks[opIdx+1:], sp)
		if err != nil {
			return nil, err
		}
		if lhs.ty != rhs.ty {
			return nil, p.errAt(sp, "cannot compare %s and %s", lhs.ty, rhs.ty)
		}
		if (opStr == "<" || opStr == "<=" || opStr == ">" || opStr == ">=") && lhs.ty != tyInt {
			return nil, p.errAt(sp, "operator %s requires int operands", opStr)
		}
		return &condExpr{kind: "cmp", op: opStr, lhs: lhs, rhs: rhs}, nil
	}
	if len(toks) == 1 && !toks[0].quoted && strings.HasPrefix(toks[0].text, "!") {
		atom, err := p.parseVal(pg, ls, []tokenRec{{text: toks[0].text[1:]}}, sp)
		if err != nil {
			return nil, err
		}
		if atom.ty != tyBool {
			return nil, p.errAt(sp, "negation requires a bool expression")
		}
		return &condExpr{kind: "atom", neg: true, atom: atom}, nil
	}
	atom, err := p.parseVal(pg, ls, toks, sp)
	if err != nil {
		return nil, err
	}
	if atom.ty != tyBool {
		return nil, p.errAt(sp, "condition requires a bool expression or comparison")
	}
	return &condExpr{kind: "atom", atom: atom}, nil
}

func (p *parser) checkTemplate(pg *pageDecl, ls *loopScope, tmpl string, sp spec.Span) error {
	for _, m := range interpRe.FindAllStringSubmatch(tmpl, -1) {
		inner, err := tokenizeLine(m[1])
		if err != nil {
			return p.errAt(sp, "template interpolation: %s", err)
		}
		if _, err := p.parseVal(pg, ls, inner, sp); err != nil {
			return err
		}
	}
	return nil
}

func matchActionTarget(tmpl string, a *app) *actionDecl {
	if ac := a.actionMap[tmpl]; ac != nil {
		return ac
	}
	norm := interpRe.ReplaceAllString(tmpl, "__PARAM__")
	if norm == "/" {
		return a.actionMap["/"]
	}
	segs := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	for _, ac := range a.actions {
		if len(ac.segments) != len(segs) {
			continue
		}
		ok := true
		for i, s := range ac.segments {
			if strings.HasPrefix(s, ":") {
				continue
			}
			if s != segs[i] {
				ok = false
				break
			}
		}
		if ok {
			return ac
		}
	}
	return nil
}

func validateCrossRefs(a *app) error {
	var walk func(pg *pageDecl, ns []*node) error
	walk = func(pg *pageDecl, ns []*node) error {
		for _, nd := range ns {
			if nd.kind == "form" {
				ac := matchActionTarget(nd.actionPath, a)
				if ac == nil {
					return spec.NewDiag(spec.ErrSyntax, nd.span, "form targets undeclared action %q", nd.actionPath)
				}
				nd.targetAct = ac
				if ac.sourcePage == nil {
					ac.sourcePage = pg
				}
			}
			if err := walk(pg, nd.children); err != nil {
				return err
			}
			if err := walk(pg, nd.elseNodes); err != nil {
				return err
			}
		}
		return nil
	}
	for _, pg := range a.pages {
		if err := walk(pg, pg.nodes); err != nil {
			return err
		}
	}
	for _, ac := range a.actions {
		if ac.sourcePage == nil && len(a.pages) > 0 {
			ac.sourcePage = a.pages[0]
		}
	}
	return nil
}

func goIdent(s string) string {
	if len(s) <= 2048 {
		if res, err := webw5.TryGoIdentBytes([]byte(s)); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}

func goType(t valType) string {
	if !w5ValidUTF8Cap(string(t), 32) {
		return ""
	}
	w, err := webw5.TryGoTypeWord(string(t))
	if err != nil {
		return ""
	}
	return w
}

func emitGoSharedRuntime(b *strings.Builder, a *app, prog *Program, embedScope string) {
	w := func(f string, args ...any) { fmt.Fprintf(b, f+"\n", args...) }
	hasCSS := len(bytes.TrimSpace(prog.CSS)) > 0

	w("const FariEntry = %q", a.entry)
	w("const FariMode = %q", string(prog.Mode))
	w("const FariRuntime = %q", string(prog.Runtime))
	w("const FariContractSHA256 = %q", prog.ContractSHA256)
	w("const SourceSHA256 = %q", prog.SourceSHA256)
	w("const appCSS = %q", string(prog.CSS))
	w("const appCSSPath = %q", prog.CSSPath)
	w("const appClientJS = %q", string(prog.ClientJS))
	w("const appClientJSPath = %q", prog.ClientJSPath)
	w("const appSourceMap = %q", string(prog.SourceMap))
	w("const appWasm = %q", string(prog.Wasm))
	w("const appWasmPath = %q", prog.WasmPath)
	w("const appManifestJSON = %q", string(prog.ManifestJSON))
	w("const appScope = %q", embedScope)
	w("")

	for _, st := range a.stores {
		w("type row%s struct {", goIdent(st.name))
		w("\tID int `json:\"id\"`")
		for _, fd := range st.fields {
			w("\tF_%s %s `json:%q`", goIdent(fd.name), goType(fd.ty), fd.name)
		}
		w("}")
		w("")
	}
	w("type appState struct {")
	w("\tRevision uint64 `json:\"revision\"`")
	for _, sd := range a.states {
		w("\tS_%s %s `json:%q`", goIdent(sd.name), goType(sd.ty), sd.name)
	}
	for _, st := range a.stores {
		w("\tT_%s []row%s `json:%q`", goIdent(st.name), goIdent(st.name), st.name)
		w("\tNext_%s int `json:%q`", goIdent(st.name), "next_"+st.name)
	}
	w("}")
	w("")
	w("func defaultState() appState {")
	w("\ts := appState{Revision: 1,")
	for _, sd := range a.states {
		if sd.ty == tyText {
			w("\t\tS_%s: %q,", goIdent(sd.name), sd.lit)
		} else {
			w("\t\tS_%s: %s,", goIdent(sd.name), sd.lit)
		}
	}
	for _, st := range a.stores {
		w("\t\tNext_%s: 1,", goIdent(st.name))
	}
	w("\t}")
	for _, seed := range a.seeds {
		gn := goIdent(seed.store.name)
		fmt.Fprintf(b, "\ts.T_%s = append(s.T_%s, row%s{ID: s.Next_%s", gn, gn, gn, gn)
		for _, fd := range seed.store.fields {
			v := seed.values[fd.name]
			if fd.ty == tyText {
				fmt.Fprintf(b, ", F_%s: %q", goIdent(fd.name), v)
			} else {
				fmt.Fprintf(b, ", F_%s: %s", goIdent(fd.name), v)
			}
		}
		w("})")
		w("\ts.Next_%s++", gn)
	}
	w("\treturn s")
	w("}")
	w("")
	w("func (s appState) clone() appState {")
	w("\tout := s")
	for _, st := range a.stores {
		gn := goIdent(st.name)
		w("\tif s.T_%s != nil {", gn)
		w("\t\tout.T_%s = make([]row%s, len(s.T_%s))", gn, gn, gn)
		w("\t\tcopy(out.T_%s, s.T_%s)", gn, gn)
		w("\t}")
	}
	w("\treturn out")
	w("}")
	w("")

	w("type formRenderCtx struct {")
	w("\taction string")
	w("\tvals   url.Values")
	w("\terrs   map[string]string")
	w("}")
	w("")
	w("type idemEntry struct {")
	w("\treqHash  string")
	w("\tstatus   int")
	w("\tctype    string")
	w("\tlocation string")
	w("\trevision uint64")
	w("\tbody     string")
	w("}")
	w("")

	w("type webServer struct {")
	w("\tmu       sync.RWMutex")
	w("\tstate    appState")
	w("\tdataPath string")
	w("\tprefix   string")
	w("\tidemKeys []string")
	w("\tidemMap  map[string]idemEntry")
	w("}")
	w("")
	w("func applyPrefix(prefix, path string) string {")
	w("\tif prefix == \"\" || !strings.HasPrefix(path, \"/\") { return path }")
	w("\treturn prefix + path")
	w("}")
	w("")
	w("func newWebServer(dataPath string) (*webServer, error) {")
	w("\tws := &webServer{state: defaultState(), dataPath: dataPath, idemMap: map[string]idemEntry{}}")
	w("\tws.mu.Lock()")
	w("\terr := ws.loadLocked()")
	w("\tws.mu.Unlock()")
	w("\tif err != nil { return nil, err }")
	w("\treturn ws, nil")
	w("}")
	w("")
	w("func (s *webServer) loadLocked() error {")
	w("\tif s.dataPath == \"\" { return nil }")
	w("\traw, err := os.ReadFile(s.dataPath)")
	w("\tif os.IsNotExist(err) { return nil }")
	w("\tif err != nil { return err }")
	w("\tvar loaded appState")
	w("\tif err := json.Unmarshal(raw, &loaded); err != nil { return err }")
	w("\tif loaded.Revision < 1 { loaded.Revision = 1 }")
	for _, st := range a.stores {
		gn := goIdent(st.name)
		w("\tif len(loaded.T_%s) > %d { loaded.T_%s = loaded.T_%s[:%d] }", gn, st.limit, gn, gn, st.limit)
		w("\tif loaded.Next_%s < 1 { loaded.Next_%s = len(loaded.T_%s) + 1 }", gn, gn, gn)
	}
	w("\ts.state = loaded")
	w("\treturn nil")
	w("}")
	w("")
	w("func (s *webServer) saveLocked(st appState) error {")
	w("\tif s.dataPath == \"\" { return nil }")
	w("\traw, err := json.MarshalIndent(st, \"\", \"  \")")
	w("\tif err != nil { return err }")
	w("\tdir := filepath.Dir(s.dataPath)")
	w("\tif err := os.MkdirAll(dir, 0700); err != nil { return err }")
	w("\ttmp, err := os.CreateTemp(dir, \".fari-web-*\")")
	w("\tif err != nil { return err }")
	w("\ttmpName := tmp.Name()")
	w("\tcleanup := true")
	w("\tdefer func() { if cleanup { _ = os.Remove(tmpName) } }()")
	w("\tif _, err := tmp.Write(raw); err != nil { _ = tmp.Close(); return err }")
	w("\tif err := tmp.Sync(); err != nil { _ = tmp.Close(); return err }")
	w("\tif err := tmp.Close(); err != nil { return err }")
	w("\tif err := os.Rename(tmpName, s.dataPath); err != nil { return err }")
	w("\tcleanup = false")
	w("\treturn nil")
	w("}")
	w("")

	csp := "default-src 'self'; style-src 'self'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'self'"
	if prog.Mode == ModeHydrate || prog.Mode == ModeEmbed {
		if prog.Runtime == RuntimeJS {
			csp = "default-src 'self'; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'"
		} else {
			csp = "default-src 'self'; style-src 'self'; script-src 'self' 'wasm-unsafe-eval'; object-src 'none'; base-uri 'none'; form-action 'self'"
		}
	}
	w("func setSecurityHeaders(w http.ResponseWriter) {")
	w("\tw.Header().Set(\"X-Content-Type-Options\", \"nosniff\")")
	w("\tw.Header().Set(\"X-Frame-Options\", \"DENY\")")
	w("\tw.Header().Set(\"Referrer-Policy\", \"no-referrer\")")
	w("\tw.Header().Set(\"Content-Security-Policy\", %q)", csp)
	w("}")
	w("")
	w("func writeHTML(w http.ResponseWriter, r *http.Request, status int, rev uint64, body string) {")
	w("\tsetSecurityHeaders(w)")
	w("\tw.Header().Set(\"Content-Type\", \"text/html; charset=utf-8\")")
	w("\tw.Header().Set(\"Cache-Control\", \"no-store\")")
	w("\tw.Header().Set(\"X-Fari-Revision\", strconv.FormatUint(rev, 10))")
	w("\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(body)))")
	w("\tw.WriteHeader(status)")
	w("\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, body) }")
	w("}")
	w("")
	w("func writeRawJSONRPC(w http.ResponseWriter, r *http.Request, status int, rev uint64, raw []byte) {")
	w("\tsetSecurityHeaders(w)")
	w("\tw.Header().Set(\"Content-Type\", \"application/vnd.fari.v2+json\")")
	w("\tw.Header().Set(\"Cache-Control\", \"no-store\")")
	w("\tw.Header().Set(\"X-Fari-Revision\", strconv.FormatUint(rev, 10))")
	w("\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(raw)))")
	w("\tw.WriteHeader(status)")
	w("\tif r.Method != http.MethodHead { _, _ = w.Write(raw) }")
	w("}")
	w("")
	w("func writeJSONRPC(w http.ResponseWriter, r *http.Request, status int, rev uint64, payload any) []byte {")
	w("\traw, _ := json.Marshal(payload)")
	w("\twriteRawJSONRPC(w, r, status, rev, raw)")
	w("\treturn raw")
	w("}")
	w("")
	w("func wantsJSONRPC(r *http.Request) bool {")
	w("\treturn strings.Contains(r.Header.Get(\"Accept\"), \"application/vnd.fari.v2+json\")")
	w("}")
	w("")
	w("func wantsHTML422(r *http.Request) bool {")
	w("\tif %v { return true }", a.isV2)
	w("\treturn strings.Contains(r.Header.Get(\"Accept\"), \"text/html\")")
	w("}")
	w("")
	w("func validEmail(s string) bool {")
	w("\tif len(s) < 3 || len(s) > 254 || strings.ContainsAny(s, \"<> \\t\\r\\n\") { return false }")
	w("\ta, err := mail.ParseAddress(s)")
	w("\treturn err == nil && a.Address == s && strings.Contains(s, \"@\") && strings.Contains(strings.SplitN(s, \"@\", 2)[1], \".\")")
	w("}")
	w("")
	w("func validDate(s string) bool {")
	w("\t_, err := time.Parse(\"2006-01-02\", s)")
	w("\treturn err == nil")
	w("}")
	w("")
	w("func validNumber(s string, hasB bool, lo, hi float64) bool {")
	w("\tv, err := strconv.ParseFloat(s, 64)")
	w("\tif err != nil || math.IsNaN(v) || math.IsInf(v, 0) { return false }")
	w("\tif hasB && (v < lo || v > hi) { return false }")
	w("\treturn true")
	w("}")
	w("")
	w("func escapeJSONForHTMLScript(raw []byte) string {")
	w("\ts := string(raw)")
	w("\ts = strings.ReplaceAll(s, \"\\u2028\", \"\\\\u2028\")")
	w("\ts = strings.ReplaceAll(s, \"\\u2029\", \"\\\\u2029\")")
	w("\treturn s")
	w("}")
	w("")
	w("func (s *webServer) saveIdemLocked(key string, ent idemEntry) {")
	w("\tif s.idemMap == nil { s.idemMap = map[string]idemEntry{} }")
	w("\tif _, exists := s.idemMap[key]; !exists {")
	w("\t\tif len(s.idemKeys) >= 256 {")
	w("\t\t\tevict := s.idemKeys[0]")
	w("\t\t\ts.idemKeys = s.idemKeys[1:]")
	w("\t\t\tdelete(s.idemMap, evict)")
	w("\t\t}")
	w("\t\ts.idemKeys = append(s.idemKeys, key)")
	w("\t}")
	w("\ts.idemMap[key] = ent")
	w("}")
	w("")

	w("func (s *webServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {")
	w("\tp := r.URL.EscapedPath()")
	if hasCSS {
		w("\tif p == appCSSPath {")
		w("\t\tif r.Method != http.MethodGet && r.Method != http.MethodHead { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
		w("\t\tsetSecurityHeaders(w)")
		w("\t\tw.Header().Set(\"Content-Type\", \"text/css; charset=utf-8\")")
		if prog.Mode != ModeSSR {
			w("\t\tw.Header().Set(\"Cache-Control\", \"public, max-age=31536000, immutable\")")
		}
		w("\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(appCSS)))")
		w("\t\tw.WriteHeader(http.StatusOK)")
		w("\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, appCSS) }")
		w("\t\treturn")
		w("\t}")
	}
	if prog.Mode != ModeSSR && prog.ClientJSPath != "" {
		w("\tif p == appClientJSPath {")
		w("\t\tif r.Method != http.MethodGet && r.Method != http.MethodHead { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
		w("\t\tsetSecurityHeaders(w)")
		w("\t\tw.Header().Set(\"Content-Type\", \"text/javascript; charset=utf-8\")")
		w("\t\tw.Header().Set(\"Cache-Control\", \"public, max-age=31536000, immutable\")")
		w("\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(appClientJS)))")
		w("\t\tw.WriteHeader(http.StatusOK)")
		w("\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, appClientJS) }")
		w("\t\treturn")
		w("\t}")
		if len(prog.SourceMap) > 0 {
			w("\tif p == appClientJSPath+\".map\" {")
			w("\t\tif r.Method != http.MethodGet && r.Method != http.MethodHead { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
			w("\t\tsetSecurityHeaders(w)")
			w("\t\tw.Header().Set(\"Content-Type\", \"application/json; charset=utf-8\")")
			w("\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(appSourceMap)))")
			w("\t\tw.WriteHeader(http.StatusOK)")
			w("\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, appSourceMap) }")
			w("\t\treturn")
			w("\t}")
		}
		if prog.WasmPath != "" {
			w("\tif p == appWasmPath {")
			w("\t\tif r.Method != http.MethodGet && r.Method != http.MethodHead { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
			w("\t\tsetSecurityHeaders(w)")
			w("\t\tw.Header().Set(\"Content-Type\", \"application/wasm\")")
			w("\t\tw.Header().Set(\"Cache-Control\", \"public, max-age=31536000, immutable\")")
			w("\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(appWasm)))")
			w("\t\tw.WriteHeader(http.StatusOK)")
			w("\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, appWasm) }")
			w("\t\treturn")
			w("\t}")
		}
	}
	w("\tswitch p {")
	for i, pg := range a.pages {
		if pg.isDynamic {
			continue
		}
		w("\tcase %q:", pg.path)
		w("\t\tif r.Method == http.MethodGet || r.Method == http.MethodHead { s.page%d(w, r, nil, nil, http.StatusOK); return }", i)
		for j, ac := range a.actions {
			if !ac.isDynamic && ac.path == pg.path {
				w("\t\tif r.Method == http.MethodPost { s.action%d(w, r, nil); return }", j)
			}
		}
		w("\t\thttp.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return")
	}
	for j, ac := range a.actions {
		if ac.isDynamic || a.pageMap[ac.path] != nil {
			continue
		}
		w("\tcase %q:", ac.path)
		w("\t\tif r.Method != http.MethodPost { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
		w("\t\ts.action%d(w, r, nil); return", j)
	}
	w("\t}")

	// Dynamic route matching.
	hasDyn := false
	for _, pg := range a.pages {
		if pg.isDynamic {
			hasDyn = true
			break
		}
	}
	if !hasDyn {
		for _, ac := range a.actions {
			if ac.isDynamic {
				hasDyn = true
				break
			}
		}
	}
	if hasDyn {
		w("\tif len(p) > 1 {")
		w("\t\tsegs := strings.Split(strings.TrimPrefix(p, \"/\"), \"/\")")
		for i, pg := range a.pages {
			if !pg.isDynamic {
				continue
			}
			emitDynRouteMatch(b, pg.segments, pg.routeParams, fmt.Sprintf("page%d", i), "GET", fmt.Sprintf("s.page%d(w, r, rp, nil, http.StatusOK)", i))
		}
		for j, ac := range a.actions {
			if !ac.isDynamic {
				continue
			}
			emitDynRouteMatch(b, ac.segments, ac.routeParams, fmt.Sprintf("action%d", j), "POST", fmt.Sprintf("s.action%d(w, r, rp)", j))
		}
		w("\t}")
	}
	w("\thttp.NotFound(w, r)")
	w("}")
	w("")

	for _, st := range a.stores {
		gn := goIdent(st.name)
		w("func count%s(rows []row%s) int { return len(rows) }", gn, gn)
		for _, fd := range st.fields {
			if fd.ty == tyBool {
				w("func count%s_%s(rows []row%s, want bool) int { n := 0; for _, r := range rows { if r.F_%s == want { n++ } }; return n }", gn, goIdent(fd.name), gn, goIdent(fd.name))
			}
		}
	}
	w("")

	for i, pg := range a.pages {
		w("func (s *webServer) renderPage%d(r *http.Request, st appState, rparams map[string]string, fctx *formRenderCtx, prefix string) string {", i)
		w("\t_ = rparams")
		w("\t_ = fctx")
		w("\t_ = st")
		w("\t_ = prefix")
		w("\tq := r.URL.Query()")
		w("\t_ = q")
		for _, rp := range pg.routeParams {
			if rp.ty == tyInt {
				w("\trp_%s, _ := strconv.Atoi(rparams[%q])", rp.name, rp.name)
			} else {
				w("\trp_%s := rparams[%q]", rp.name, rp.name)
			}
			w("\t_ = rp_%s", rp.name)
		}
		for _, qd := range pg.queries {
			switch qd.ty {
			case tyInt:
				w("\tq_%s := %s", qd.name, qd.defVal)
				w("\tif v, err := strconv.Atoi(q.Get(%q)); err == nil {", qd.name)
				if qd.hasRange {
					w("\t\tif v >= %d && v <= %d { q_%s = v }", qd.minVal, qd.maxVal, qd.name)
				} else {
					w("\t\tq_%s = v", qd.name)
				}
				w("\t}")
			case tyBool:
				w("\tq_%s := %s", qd.name, qd.defVal)
				w("\tswitch q.Get(%q) { case \"true\", \"1\": q_%s = true; case \"false\", \"0\": q_%s = false }", qd.name, qd.name, qd.name)
			default:
				w("\tq_%s := q.Get(%q)", qd.name, qd.name)
				w("\tswitch q_%s {", qd.name)
				w("\tcase %s:", quoteJoin(qd.choices))
				w("\tdefault: q_%s = %q", qd.name, qd.defVal)
				w("\t}")
			}
		}
		w("\tvar buf bytes.Buffer")
		if prog.Mode == ModeEmbed {
			w("\tbuf.WriteString(\"<div data-fari-scope=%s>\")", goEscape(strconv.Quote(embedScope)))
			if hasCSS {
				w("\tbuf.WriteString(\"<link rel=\\\"stylesheet\\\" href=\\\"\" + html.EscapeString(applyPrefix(prefix, appCSSPath)) + \"\\\">\")")
			}
		} else {
			w("\tbuf.WriteString(\"<!doctype html><html lang=\\\"en\\\"><head><meta charset=\\\"utf-8\\\"><meta name=\\\"viewport\\\" content=\\\"width=device-width,initial-scale=1\\\"><title>%s</title>\")", goEscape(htmlEscapeStatic(pg.title)))
			if hasCSS {
				w("\tbuf.WriteString(\"<link rel=\\\"stylesheet\\\" href=\\\"\" + appCSSPath + \"\\\">\")")
			}
			w("\tbuf.WriteString(\"</head><body>\")")
		}
		em := &nodeEmitter{
			b:          b,
			a:          a,
			pg:         pg,
			mode:       prog.Mode,
			hydrate:    prog.Mode == ModeHydrate || prog.Mode == ModeEmbed,
			embedScope: embedScope,
		}
		for _, nd := range pg.nodes {
			em.emit(nd, 0)
		}
		if prog.Mode == ModeHydrate || prog.Mode == ModeEmbed {
			w("\tqMap := map[string]any{}")
			for _, qd := range pg.queries {
				w("\tqMap[%q] = q_%s", qd.name, qd.name)
			}
			w("\tstateMap := map[string]any{}")
			for _, sd := range a.states {
				w("\tstateMap[%q] = st.S_%s", sd.name, goIdent(sd.name))
			}
			w("\tstoresMap := map[string]any{}")
			for _, st := range a.stores {
				w("\tstoresMap[%q] = st.T_%s", st.name, goIdent(st.name))
			}
			w("\treqURL := \"/\"")
			w("\tif r != nil && r.URL != nil { reqURL = r.URL.RequestURI() }")
			w("\thydratePayload := map[string]any{\"contract\": FariContractSHA256, \"revision\": st.Revision, \"route\": %q, \"url\": applyPrefix(prefix, reqURL), \"params\": rparams, \"query\": qMap, \"state\": stateMap, \"stores\": storesMap}", pg.path)
			if prog.Mode == ModeEmbed {
				w("\tif prefix != \"\" { hydratePayload[\"prefix\"] = prefix }")
			}
			if prog.WasmPath != "" {
				w("\thydratePayload[\"wasmPath\"] = applyPrefix(prefix, appWasmPath)")
			}
			w("\tif rawJSON, err := json.Marshal(hydratePayload); err == nil {")
			w("\t\tbuf.WriteString(\"<script type=\\\"application/json\\\" id=\\\"__fari_state\\\">\")")
			w("\t\tbuf.WriteString(escapeJSONForHTMLScript(rawJSON))")
			w("\t\tbuf.WriteString(\"</script>\")")
			w("\t}")
			w("\tbuf.WriteString(\"<script type=\\\"module\\\" src=\\\"\" + html.EscapeString(applyPrefix(prefix, appClientJSPath)) + \"\\\"></script>\")")
		}
		if prog.Mode == ModeEmbed {
			w("\tbuf.WriteString(\"</div>\")")
		} else {
			w("\tbuf.WriteString(\"</body></html>\")")
		}
		w("\treturn buf.String()")
		w("}")
		w("")
		w("func (s *webServer) page%d(w http.ResponseWriter, r *http.Request, rparams map[string]string, fctx *formRenderCtx, status int) {", i)
		w("\ts.mu.RLock()")
		w("\tst := s.state.clone()")
		w("\tprefix := s.prefix")
		w("\ts.mu.RUnlock()")
		w("\tbody := s.renderPage%d(r, st, rparams, fctx, prefix)", i)
		w("\twriteHTML(w, r, status, st.Revision, body)")
		w("}")
		w("")
	}

	for j, ac := range a.actions {
		srcPageIdx := 0
		if ac.sourcePage != nil {
			for idx, pg := range a.pages {
				if pg == ac.sourcePage {
					srcPageIdx = idx
					break
				}
			}
		}
		w("func (s *webServer) action%d(w http.ResponseWriter, r *http.Request, rparams map[string]string) {", j)
		w("\t_ = rparams")
		w("\tr.Body = http.MaxBytesReader(w, r.Body, 16<<10)")
		w("\tif err := r.ParseForm(); err != nil { http.Error(w, \"Bad Request\", http.StatusBadRequest); return }")
		w("\tvar hasRev bool")
		w("\tvar cliRev uint64")
		w("\tif revHdr := strings.TrimSpace(r.Header.Get(\"X-Fari-Revision\")); revHdr != \"\" {")
		w("\t\tvar err error")
		w("\t\tcliRev, err = strconv.ParseUint(revHdr, 10, 64)")
		w("\t\tif err != nil { http.Error(w, \"Invalid X-Fari-Revision\", http.StatusBadRequest); return }")
		w("\t\thasRev = true")
		w("\t}")
		w("\tidemKey := strings.TrimSpace(r.Header.Get(\"Idempotency-Key\"))")
		w("\tvar idemFullKey, reqDigest string")
		w("\tif idemKey != \"\" {")
		w("\t\tif len(idemKey) > 128 { http.Error(w, \"Invalid Idempotency-Key\", http.StatusBadRequest); return }")
		w("\t\tidemFullKey = r.URL.EscapedPath() + \"\\x00\" + idemKey")
		w("\t\tsum := sha256.Sum256([]byte(r.PostForm.Encode()))")
		w("\t\treqDigest = hex.EncodeToString(sum[:])")
		w("\t}")

		w("\tfieldErrs := map[string]string{}")
		w("\tsubmitted := map[string]string{}")
		for _, rp := range ac.routeParams {
			vn := "p_" + rp.name
			if rp.ty == tyInt {
				w("\t%s, _ := strconv.Atoi(rparams[%q])", vn, rp.name)
			} else {
				w("\t%s := rparams[%q]", vn, rp.name)
			}
			w("\t_ = %s", vn)
		}
		for _, pd := range ac.params {
			vn := "p_" + pd.name
			w("\traw_%s := r.PostFormValue(%q)", pd.name, pd.name)
			w("\tsubmitted[%q] = raw_%s", pd.name, pd.name)
			switch {
			case len(pd.choices) > 0:
				w("\t%s := strings.TrimSpace(raw_%s)", vn, pd.name)
				w("\tswitch %s {", vn)
				w("\tcase %s:", quoteJoin(pd.choices))
				if pd.hasDef {
					w("\tdefault: %s = %q", vn, pd.defVal)
				} else {
					w("\tdefault: fieldErrs[%q] = \"invalid selection\"", pd.name)
				}
				w("\t}")
			case pd.format == "email":
				w("\t%s := strings.TrimSpace(raw_%s)", vn, pd.name)
				w("\tif !validEmail(%s) { fieldErrs[%q] = \"enter a valid email address\" }", vn, pd.name)
			case pd.format == "date":
				w("\t%s := strings.TrimSpace(raw_%s)", vn, pd.name)
				w("\tif !validDate(%s) { fieldErrs[%q] = \"enter a valid YYYY-MM-DD date\" }", vn, pd.name)
			case pd.format == "number":
				w("\t%s := strings.TrimSpace(raw_%s)", vn, pd.name)
				w("\tif !validNumber(%s, %v, %v, %v) { fieldErrs[%q] = \"enter a valid number\" }", vn, pd.hasNumBounds, pd.minNum, pd.maxNum, pd.name)
			case pd.ty == tyText:
				w("\t%s := strings.TrimSpace(raw_%s)", vn, pd.name)
				w("\tif len(%s) < %d || len(%s) > %d { fieldErrs[%q] = \"length must be %d..%d\" }", vn, pd.minLen, vn, pd.maxLen, pd.name, pd.minLen, pd.maxLen)
			case pd.ty == tyInt:
				w("\t%s, err_%s := strconv.Atoi(strings.TrimSpace(raw_%s))", vn, pd.name, pd.name)
				w("\tif err_%s != nil { fieldErrs[%q] = \"must be an integer\" }", pd.name, pd.name)
				if pd.hasNumBounds {
					w("\telse if %s < %d || %s > %d { fieldErrs[%q] = \"must be between %d and %d\" }", vn, int(pd.minNum), vn, int(pd.maxNum), pd.name, int(pd.minNum), int(pd.maxNum))
				}
			case pd.ty == tyBool:
				w("\trawB_%s := strings.TrimSpace(raw_%s)", pd.name, pd.name)
				w("\t%s := rawB_%s == \"true\" || rawB_%s == \"1\" || rawB_%s == \"on\"", vn, pd.name, pd.name, pd.name)
			}
			w("\t_ = %s", vn)
		}

		w("\ts.mu.Lock()")
		w("\tprefix := s.prefix")
		w("\tif idemFullKey != \"\" {")
		w("\t\tif ent, hit := s.idemMap[idemFullKey]; hit {")
		w("\t\t\ts.mu.Unlock()")
		w("\t\t\tif ent.reqHash != reqDigest {")
		w("\t\t\t\tif wantsJSONRPC(r) { writeJSONRPC(w, r, http.StatusConflict, ent.revision, map[string]any{\"ok\": false, \"status\": 409, \"error\": \"idempotency_mismatch\", \"message\": \"Idempotency-Key reused with different payload\", \"revision\": ent.revision}); return }")
		w("\t\t\t\thttp.Error(w, \"Conflict: Idempotency-Key payload mismatch\", http.StatusConflict); return")
		w("\t\t\t}")
		w("\t\t\tsetSecurityHeaders(w)")
		w("\t\t\tw.Header().Set(\"X-Fari-Revision\", strconv.FormatUint(ent.revision, 10))")
		w("\t\t\tif ent.location != \"\" { http.Redirect(w, r, ent.location, ent.status); return }")
		w("\t\t\tw.Header().Set(\"Content-Type\", ent.ctype)")
		w("\t\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(ent.body)))")
		w("\t\t\tw.WriteHeader(ent.status)")
		w("\t\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, ent.body) }")
		w("\t\t\treturn")
		w("\t\t}")
		w("\t}")
		w("\tif hasRev && cliRev != s.state.Revision {")
		w("\t\tcurRev := s.state.Revision")
		w("\t\ts.mu.Unlock()")
		w("\t\tif wantsJSONRPC(r) { writeJSONRPC(w, r, http.StatusConflict, curRev, map[string]any{\"ok\": false, \"status\": 409, \"error\": \"conflict\", \"message\": \"revision mismatch\", \"revision\": curRev}); return }")
		w("\t\thttp.Error(w, \"Conflict: stale revision\", http.StatusConflict); return")
		w("\t}")
		w("\tif len(fieldErrs) > 0 {")
		w("\t\tcurSt := s.state.clone()")
		w("\t\tif wantsJSONRPC(r) {")
		w("\t\t\traw, _ := json.Marshal(map[string]any{\"ok\": false, \"status\": 422, \"error\": \"validation_failed\", \"errors\": fieldErrs, \"values\": submitted, \"revision\": curSt.Revision})")
		w("\t\t\tif idemFullKey != \"\" { s.saveIdemLocked(idemFullKey, idemEntry{reqHash: reqDigest, status: http.StatusUnprocessableEntity, ctype: \"application/vnd.fari.v2+json\", revision: curSt.Revision, body: string(raw)}) }")
		w("\t\t\ts.mu.Unlock()")
		w("\t\t\twriteRawJSONRPC(w, r, http.StatusUnprocessableEntity, curSt.Revision, raw)")
		w("\t\t\treturn")
		w("\t\t}")
		w("\t\tif wantsHTML422(r) {")
		w("\t\t\tfctx := &formRenderCtx{action: %q, vals: r.PostForm, errs: fieldErrs}", ac.path)
		w("\t\t\tbody := s.renderPage%d(r, curSt, rparams, fctx, prefix)", srcPageIdx)
		w("\t\t\tif idemFullKey != \"\" { s.saveIdemLocked(idemFullKey, idemEntry{reqHash: reqDigest, status: http.StatusUnprocessableEntity, ctype: \"text/html; charset=utf-8\", revision: curSt.Revision, body: body}) }")
		w("\t\t\ts.mu.Unlock()")
		w("\t\t\twriteHTML(w, r, http.StatusUnprocessableEntity, curSt.Revision, body)")
		w("\t\t\treturn")
		w("\t\t}")
		w("\t\ts.mu.Unlock()")
		w("\t\thttp.Error(w, \"Bad Request\", http.StatusBadRequest); return")
		w("\t}")

		w("\tnext := s.state.clone()")
		for _, st := range ac.stmts {
			emitActionStmt(b, st)
		}
		w("\tnext.Revision++")
		w("\tif err := s.saveLocked(next); err != nil { s.mu.Unlock(); http.Error(w, \"Internal Server Error\", http.StatusInternalServerError); return }")
		w("\ts.state = next")
		w("\tdest := applyPrefix(prefix, %s)", emitRedirectExpr(ac.redirect))
		w("\tif wantsJSONRPC(r) {")
		w("\t\tstateMap := map[string]any{}")
		for _, sd := range a.states {
			w("\t\tstateMap[%q] = next.S_%s", sd.name, goIdent(sd.name))
		}
		w("\t\tstoresMap := map[string]any{}")
		for _, st := range a.stores {
			w("\t\tstoresMap[%q] = next.T_%s", st.name, goIdent(st.name))
		}
		w("\t\traw, _ := json.Marshal(map[string]any{\"ok\": true, \"status\": 200, \"redirect\": dest, \"revision\": next.Revision, \"state\": map[string]any{\"state\": stateMap, \"stores\": storesMap}})")
		w("\t\tif idemFullKey != \"\" { s.saveIdemLocked(idemFullKey, idemEntry{reqHash: reqDigest, status: http.StatusOK, ctype: \"application/vnd.fari.v2+json\", revision: next.Revision, body: string(raw)}) }")
		w("\t\ts.mu.Unlock()")
		w("\t\twriteRawJSONRPC(w, r, http.StatusOK, next.Revision, raw)")
		w("\t\treturn")
		w("\t}")
		w("\tif idemFullKey != \"\" { s.saveIdemLocked(idemFullKey, idemEntry{reqHash: reqDigest, status: http.StatusSeeOther, location: dest, revision: next.Revision}) }")
		w("\ts.mu.Unlock()")
		w("\tsetSecurityHeaders(w)")
		w("\tw.Header().Set(\"X-Fari-Revision\", strconv.FormatUint(next.Revision, 10))")
		w("\thttp.Redirect(w, r, dest, http.StatusSeeOther)")
		w("}")
		w("")
	}
}

func emitDynRouteMatch(b *strings.Builder, segs []string, rparams []*routeParam, tag, wantMethod, callStmt string) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "\t\t"+f+"\n", args...) }
	paramByIdx := map[int]*routeParam{}
	for _, rp := range rparams {
		paramByIdx[rp.index] = rp
	}
	w("if len(segs) == %d {", len(segs))
	conds := []string{}
	for idx, s := range segs {
		if !strings.HasPrefix(s, ":") {
			conds = append(conds, fmt.Sprintf("segs[%d] == %q", idx, s))
		}
	}
	if len(conds) > 0 {
		w("\tif %s {", strings.Join(conds, " && "))
	} else {
		w("\tif true {")
	}
	w("\t\trp := map[string]string{}")
	w("\t\tvalid := true")
	for idx := range segs {
		rp := paramByIdx[idx]
		if rp == nil {
			continue
		}
		switch rp.kind {
		case "int":
			w("\t\tif _, err := strconv.Atoi(segs[%d]); err != nil { valid = false } else { rp[%q] = segs[%d] }", idx, rp.name, idx)
		case "range":
			w("\t\tif v, err := strconv.Atoi(segs[%d]); err != nil || v < %d || v > %d { valid = false } else { rp[%q] = segs[%d] }", idx, rp.minVal, rp.maxVal, rp.name, idx)
		case "choice":
			w("\t\tswitch segs[%d] { case %s: rp[%q] = segs[%d]; default: valid = false }", idx, quoteJoin(rp.choices), rp.name, idx)
		case "text":
			w("\t\tif len(segs[%d]) < %d || len(segs[%d]) > %d { valid = false } else { rp[%q] = segs[%d] }", idx, rp.minVal, idx, rp.maxVal, rp.name, idx)
		}
	}
	w("\t\tif valid {")
	if wantMethod == "GET" {
		w("\t\t\tif r.Method == http.MethodGet || r.Method == http.MethodHead { %s; return }", callStmt)
	} else {
		w("\t\t\tif r.Method == http.MethodPost { %s; return }", callStmt)
	}
	w("\t\t\thttp.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return")
	w("\t\t}")
	w("\t}")
	w("}")
	_ = tag
}

func emitGoServer(a *app, prog *Program) ([]byte, error) {
	var b strings.Builder
	w := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	w("// Code generated by faric web (%s) from %s. DO NOT EDIT.", prog.Mode, a.entry)
	w("// Source SHA256: %s", prog.SourceSHA256)
	w("// Contract SHA256: %s", prog.ContractSHA256)
	w("package main")
	w("")
	w("import (")
	for _, imp := range []string{
		"bytes", "crypto/sha256", "encoding/hex", "encoding/json", "flag", "fmt",
		"html", "io", "log", "math", "net", "net/http", "net/mail", "net/url",
		"os", "path/filepath", "strconv", "strings", "sync", "time",
	} {
		w("\t%q", imp)
	}
	w(")")
	w("")
	w("var _ = strings.TrimSpace")
	w("var _ = strconv.Itoa")
	w("var _ = url.QueryEscape")
	w("var _ = html.EscapeString")
	w("var _ = math.IsNaN")
	w("var _ = mail.ParseAddress")
	w("var _ = sha256.Sum256")
	w("var _ = hex.EncodeToString")
	w("")
	emitGoSharedRuntime(&b, a, prog, "")
	w("func main() {")
	w("\taddr := flag.String(\"addr\", \"127.0.0.1:8080\", \"listen address\")")
	w("\tdata := flag.String(\"data\", \"\", \"optional JSON file for persisting state\")")
	w("\tflag.Parse()")
	w("\tws, err := newWebServer(*data)")
	w("\tif err != nil { log.Fatal(err) }")
	w("\tcop := http.NewCrossOriginProtection()")
	w("\tsrv := &http.Server{")
	w("\t\tHandler: cop.Handler(ws),")
	w("\t\tReadHeaderTimeout: 5 * time.Second,")
	w("\t\tReadTimeout: 10 * time.Second,")
	w("\t\tWriteTimeout: 10 * time.Second,")
	w("\t\tIdleTimeout: 30 * time.Second,")
	w("\t\tMaxHeaderBytes: 16 << 10,")
	w("\t}")
	w("\tln, err := net.Listen(\"tcp4\", *addr)")
	w("\tif err != nil { log.Fatal(err) }")
	w("\tdefer ln.Close()")
	w("\tfmt.Fprintf(os.Stderr, \"http://%%s/\\n\", ln.Addr())")
	w("\tlog.Fatal(srv.Serve(ln))")
	w("}")
	return []byte(b.String()), nil
}

func emitGoSPA(a *app, prog *Program) ([]byte, error) {
	var b strings.Builder
	w := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	w("// Code generated by faric web (spa) from %s. DO NOT EDIT.", a.entry)
	w("// Source SHA256: %s", prog.SourceSHA256)
	w("// Contract SHA256: %s", prog.ContractSHA256)
	w("package main")
	w("")
	w("import (")
	for _, imp := range []string{"flag", "fmt", "io", "log", "net", "net/http", "os", "strconv", "time"} {
		w("\t%q", imp)
	}
	w(")")
	w("")
	w("const spaHTML = %q", string(prog.HTML))
	w("const appManifestJSON = %q", string(prog.ManifestJSON))
	w("")
	w("func main() {")
	w("\taddr := flag.String(\"addr\", \"127.0.0.1:8080\", \"listen address\")")
	w("\tflag.Parse()")
	w("\tmux := http.NewServeMux()")
	w("\tmux.HandleFunc(\"/\", func(w http.ResponseWriter, r *http.Request) {")
	w("\t\tif r.Method != http.MethodGet && r.Method != http.MethodHead { http.Error(w, \"Method Not Allowed\", http.StatusMethodNotAllowed); return }")
	w("\t\tw.Header().Set(\"X-Content-Type-Options\", \"nosniff\")")
	w("\t\tw.Header().Set(\"X-Frame-Options\", \"DENY\")")
	w("\t\tw.Header().Set(\"Referrer-Policy\", \"no-referrer\")")
	w("\t\tw.Header().Set(\"Content-Type\", \"text/html; charset=utf-8\")")
	w("\t\tw.Header().Set(\"Content-Length\", strconv.Itoa(len(spaHTML)))")
	w("\t\tw.WriteHeader(http.StatusOK)")
	w("\t\tif r.Method != http.MethodHead { _, _ = io.WriteString(w, spaHTML) }")
	w("\t})")
	w("\tcop := http.NewCrossOriginProtection()")
	w("\tsrv := &http.Server{Handler: cop.Handler(mux), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}")
	w("\tln, err := net.Listen(\"tcp4\", *addr)")
	w("\tif err != nil { log.Fatal(err) }")
	w("\tdefer ln.Close()")
	w("\tfmt.Fprintf(os.Stderr, \"http://%%s/\\n\", ln.Addr())")
	w("\tlog.Fatal(srv.Serve(ln))")
	w("}")
	return []byte(b.String()), nil
}

func emitGoEmbed(a *app, prog *Program, pkg, scope string) ([]byte, error) {
	var b strings.Builder
	w := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	w("// Code generated by faric web (embed) from %s. DO NOT EDIT.", a.entry)
	w("// Source SHA256: %s", prog.SourceSHA256)
	w("// Contract SHA256: %s", prog.ContractSHA256)
	w("package %s", pkg)
	w("")
	w("import (")
	for _, imp := range []string{
		"bytes", "crypto/sha256", "encoding/hex", "encoding/json", "fmt",
		"html", "io", "math", "net/http", "net/mail", "net/url",
		"os", "path/filepath", "strconv", "strings", "sync", "time",
	} {
		w("\t%q", imp)
	}
	w(")")
	w("")
	w("var _ = strings.TrimSpace")
	w("var _ = strconv.Itoa")
	w("var _ = url.QueryEscape")
	w("var _ = html.EscapeString")
	w("var _ = math.IsNaN")
	w("var _ = mail.ParseAddress")
	w("var _ = sha256.Sum256")
	w("var _ = hex.EncodeToString")
	w("")
	emitGoSharedRuntime(&b, a, prog, scope)
	w("// App is a composable SSR + hydration handler generated from %s.", a.entry)
	w("type App struct {")
	w("\tws      *webServer")
	w("\thandler http.Handler")
	w("}")
	w("")
	w("// NewApp constructs an App backed by optional JSON persistence at dataPath.")
	w("func NewApp(dataPath string) (*App, error) {")
	w("\tws, err := newWebServer(dataPath)")
	w("\tif err != nil { return nil, err }")
	w("\tcop := http.NewCrossOriginProtection()")
	w("\treturn &App{ws: ws, handler: cop.Handler(ws)}, nil")
	w("}")
	w("")
	w("func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.handler.ServeHTTP(w, r) }")
	w("func (a *App) CSS() []byte { return []byte(appCSS) }")
	w("func (a *App) ClientJS() []byte { return []byte(appClientJS) }")
	w("func (a *App) ManifestJSON() []byte { return []byte(appManifestJSON) }")
	w("func (a *App) Revision() uint64 { a.ws.mu.RLock(); defer a.ws.mu.RUnlock(); return a.ws.state.Revision }")
	w("")
	w("// Mount registers the embedded web app onto mux under prefix (e.g. \"/widget\").")
	w("func (a *App) Mount(mux *http.ServeMux, prefix string) {")
	w("\tp := strings.TrimRight(prefix, \"/\")")
	w("\ta.ws.mu.Lock()")
	w("\ta.ws.prefix = p")
	w("\ta.ws.mu.Unlock()")
	w("\tif p == \"\" { mux.Handle(\"/\", a); return }")
	w("\tmux.Handle(p+\"/\", http.StripPrefix(p, a))")
	w("}")
	w("")
	w("// SetPrefix configures the URL prefix used by RenderFragment when mounted outside Mount().")
	w("func (a *App) SetPrefix(prefix string) {")
	w("\ta.ws.mu.Lock()")
	w("\ta.ws.prefix = strings.TrimRight(prefix, \"/\")")
	w("\ta.ws.mu.Unlock()")
	w("}")
	w("")
	w("// RenderFragment renders the default page fragment for composition inside host templates.")
	w("func (a *App) RenderFragment(r *http.Request) string {")
	w("\ta.ws.mu.RLock(); st := a.ws.state.clone(); prefix := a.ws.prefix; a.ws.mu.RUnlock()")
	w("\treturn a.ws.renderPage0(r, st, nil, nil, prefix)")
	w("}")
	return []byte(b.String()), nil
}

func quoteJoin(xs []string) string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = strconv.Quote(x)
	}
	return strings.Join(out, ", ")
}

func htmlEscapeStatic(s string) string {
	if len(s) <= 4096 {
		if res, err := webw5.TryHtmlEscapeBytes([]byte(s)); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#39;")
	return r.Replace(s)
}

func goEscape(s string) string {
	q := strconv.Quote(s)
	return q[1 : len(q)-1]
}

func emitRedirectExpr(rt *redirectTarget) string {
	if len(rt.params) == 0 {
		return strconv.Quote(rt.tmpl)
	}
	var parts []string
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(rt.tmpl, -1) {
		if loc[0] > last {
			parts = append(parts, strconv.Quote(rt.tmpl[last:loc[0]]))
		}
		pname := rt.tmpl[loc[2]:loc[3]]
		parts = append(parts, fmt.Sprintf("url.QueryEscape(fmt.Sprint(p_%s))", pname))
		last = loc[1]
	}
	if last < len(rt.tmpl) {
		parts = append(parts, strconv.Quote(rt.tmpl[last:]))
	}
	return strings.Join(parts, " + ")
}

func actionExprGo(ty valType, kind, val string) string {
	if w5ValidUTF8Cap(string(ty), 16) && w5ValidUTF8Cap(kind, 32) {
		if mode, err := webw5.TryActionExprMode(string(ty), kind); err == nil {
			switch mode {
			case 0:
				return "p_" + val
			case 1:
				return strconv.Quote(val)
			default:
				return val
			}
		}
	}
	if kind == "param" {
		return "p_" + val
	}
	if ty == tyText {
		return strconv.Quote(val)
	}
	return val
}

func emitActionStmt(b *strings.Builder, st actionStmt) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "\t"+f+"\n", args...) }
	switch st.kind {
	case "insert":
		gn := goIdent(st.store.name)
		w("if len(next.T_%s) >= %d {", gn, st.store.limit)
		w("\ts.mu.Unlock()")
		w("\tif wantsJSONRPC(r) { writeJSONRPC(w, r, http.StatusConflict, next.Revision, map[string]any{\"ok\": false, \"status\": 409, \"error\": \"conflict\", \"message\": \"Store limit reached\", \"revision\": next.Revision}); return }")
		w("\thttp.Error(w, \"Store limit reached\", http.StatusConflict); return")
		w("}")
		fmt.Fprintf(b, "\tnext.T_%s = append(next.T_%s, row%s{ID: next.Next_%s", gn, gn, gn, gn)
		for _, fd := range st.store.fields {
			ev := st.values[fd.name]
			fmt.Fprintf(b, ", F_%s: %s", goIdent(fd.name), actionExprGo(fd.ty, ev.kind, ev.val))
		}
		fmt.Fprint(b, "})\n")
		w("next.Next_%s++", gn)
	case "toggle":
		gn := goIdent(st.store.name)
		fn := goIdent(st.field.name)
		w("for i := range next.T_%s { if next.T_%s[i].ID == p_%s { next.T_%s[i].F_%s = !next.T_%s[i].F_%s; break } }", gn, gn, st.idParam, gn, fn, gn, fn)
	case "set_field":
		gn := goIdent(st.store.name)
		fn := goIdent(st.field.name)
		w("for i := range next.T_%s { if next.T_%s[i].ID == p_%s { next.T_%s[i].F_%s = %s; break } }", gn, gn, st.idParam, gn, fn, actionExprGo(st.field.ty, st.exprKind, st.exprVal))
	case "delete":
		gn := goIdent(st.store.name)
		w("for i := range next.T_%s { if next.T_%s[i].ID == p_%s { next.T_%s = append(next.T_%s[:i], next.T_%s[i+1:]...); break } }", gn, gn, st.idParam, gn, gn, gn)
	case "delete_where":
		gn := goIdent(st.store.name)
		fn := goIdent(st.field.name)
		w("{ kept := next.T_%s[:0]; for _, row := range next.T_%s { if row.F_%s != %v { kept = append(kept, row) } }; next.T_%s = kept }", gn, gn, fn, st.boolVal, gn)
	case "set":
		w("next.S_%s = %s", goIdent(st.state.name), actionExprGo(st.state.ty, st.exprKind, st.exprVal))
	case "inc":
		w("next.S_%s++", goIdent(st.state.name))
	case "dec":
		w("next.S_%s--", goIdent(st.state.name))
	}
}

type nodeEmitter struct {
	b              *strings.Builder
	a              *app
	pg             *pageDecl
	mode           WebMode
	hydrate        bool
	embedScope     string
	curFormIdx     int
	curFormAct     string
	eachKeyExpr    string
	skipNextEachHK bool
}

func (e *nodeEmitter) w(depth int, f string, args ...any) {
	e.b.WriteString(strings.Repeat("\t", depth+1))
	fmt.Fprintf(e.b, f+"\n", args...)
}

func (e *nodeEmitter) writeStr(depth int, s string) {
	if s != "" {
		e.w(depth, "buf.WriteString(%q)", s)
	}
}

func (e *nodeEmitter) emitHK(depth int, hk string) {
	if e.hydrate && hk != "" {
		e.writeStr(depth, ` data-fari-hk="`+hk+`"`)
	}
}

func (e *nodeEmitter) emitRHK(depth int, rhk string) {
	if e.hydrate && rhk != "" {
		e.writeStr(depth, ` data-fari-rhk="`+rhk+`"`)
	}
}

func (e *nodeEmitter) emitEachKey(depth int) {
	if e.hydrate && e.eachKeyExpr != "" {
		e.w(depth, `buf.WriteString(" data-fari-key=\""); buf.WriteString(%s); buf.WriteByte('"')`, e.eachKeyExpr)
		e.eachKeyExpr = ""
	}
}

func (e *nodeEmitter) emitPrefix(depth int) {
	if e.mode == ModeEmbed {
		e.w(depth, "buf.WriteString(html.EscapeString(prefix))")
	}
}

func (e *nodeEmitter) emitClasses(depth int, classes []string, flags []flagMod) {
	if len(classes) == 0 && len(flags) == 0 {
		return
	}
	if len(flags) == 0 {
		e.writeStr(depth, " class=\""+strings.Join(classes, " ")+"\"")
		return
	}
	e.w(depth, "{ var cls []string")
	for _, c := range classes {
		e.w(depth+1, "cls = append(cls, %q)", c)
	}
	for _, fl := range flags {
		e.w(depth+1, "if %s { cls = append(cls, %q) }", e.condGo(fl.cond), fl.cls)
	}
	e.w(depth+1, "if len(cls) > 0 { buf.WriteString(\" class=\\\"\"); buf.WriteString(strings.Join(cls, \" \")); buf.WriteByte('\"') }")
	e.w(depth, "}")
}

func (e *nodeEmitter) emit(nd *node, depth int) {
	switch nd.kind {
	case "container":
		e.writeStr(depth, "<"+nd.tag)
		hk := nd.hk
		skipEach := false
		if e.hydrate && hk == "" && len(nd.children) == 1 && nd.children[0].kind == "each" && nd.children[0].hk != "" {
			hk = nd.children[0].hk
			skipEach = true
		}
		e.emitHK(depth, hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		if nd.ariaLive != "" {
			e.writeStr(depth, ` aria-live="`+nd.ariaLive+`"`)
		}
		e.emitClasses(depth, nd.classes, nd.flags)
		e.writeStr(depth, ">")
		for _, ch := range nd.children {
			if skipEach && ch.kind == "each" {
				e.skipNextEachHK = true
			}
			e.emit(ch, depth)
		}
		e.writeStr(depth, "</"+nd.tag+">")
	case "leaf":
		e.writeStr(depth, "<"+nd.tag)
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		if nd.labelFor != "" {
			fid := fmt.Sprintf("f_%d_%s", e.curFormIdx, nd.labelFor)
			e.writeStr(depth, ` for="`+fid+`"`)
		}
		e.emitClasses(depth, nd.classes, nil)
		e.writeStr(depth, ">")
		e.emitTemplate(depth, nd.tmpl)
		e.writeStr(depth, "</"+nd.tag+">")
	case "text":
		if e.hydrate && (nd.hk != "" || nd.rhk != "") {
			e.writeStr(depth, "<span")
			e.emitHK(depth, nd.hk)
			e.emitRHK(depth, nd.rhk)
			e.writeStr(depth, ">")
			e.emitTemplate(depth, nd.tmpl)
			e.writeStr(depth, "</span>")
		} else {
			e.emitTemplate(depth, nd.tmpl)
		}
	case "link":
		e.writeStr(depth, "<a href=\"")
		e.emitPrefix(depth)
		e.emitHrefTemplate(depth, nd.href)
		e.writeStr(depth, "\"")
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		e.emitClasses(depth, nd.classes, nil)
		e.writeStr(depth, ">")
		e.emitTemplate(depth, nd.tmpl)
		e.writeStr(depth, "</a>")
	case "a":
		e.writeStr(depth, "<a href=\"")
		e.emitPrefix(depth)
		e.emitHrefTemplate(depth, nd.href)
		e.writeStr(depth, "\"")
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		if nd.ariaCurrent != nil {
			e.w(depth, "if %s { buf.WriteString(\" aria-current=\\\"page\\\"\") }", e.condGo(nd.ariaCurrent))
		}
		e.emitClasses(depth, nd.classes, nd.flags)
		e.writeStr(depth, ">")
		for _, ch := range nd.children {
			e.emit(ch, depth)
		}
		e.writeStr(depth, "</a>")
	case "form":
		prevFormIdx, prevFormAct := e.curFormIdx, e.curFormAct
		e.curFormIdx = nd.formIdx
		actKey := nd.actionPath
		if nd.targetAct != nil {
			actKey = nd.targetAct.path
		}
		e.curFormAct = actKey
		e.writeStr(depth, "<form method=\"post\" action=\"")
		e.emitPrefix(depth)
		e.emitHrefTemplate(depth, nd.actionPath)
		e.writeStr(depth, "\"")
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		if e.hydrate {
			e.writeStr(depth, ` data-fari-action="`)
			e.emitHrefTemplate(depth, nd.actionPath)
			e.writeStr(depth, `"`)
		}
		e.emitClasses(depth, nd.classes, nil)
		e.writeStr(depth, ">")
		for _, ch := range nd.children {
			e.emit(ch, depth)
		}
		e.w(depth, "if fctx != nil && fctx.action == %q && len(fctx.errs) > 0 {", actKey)
		e.w(depth+1, "buf.WriteString(\"<div class=\\\"fari-form-errors\\\" role=\\\"alert\\\" aria-live=\\\"polite\\\">Validation failed. Please correct the highlighted fields.</div>\")")
		e.w(depth, "}")
		e.writeStr(depth, "</form>")
		e.curFormIdx, e.curFormAct = prevFormIdx, prevFormAct
	case "input":
		it := nd.inputType
		if it == "" {
			it = "text"
		}
		fid := fmt.Sprintf("f_%d_%s", e.curFormIdx, nd.inputName)
		if nd.inputValue != "" && it == "radio" {
			fid += "_" + htmlEscapeStatic(nd.inputValue)
		}
		errID := fmt.Sprintf("err_%d_%s", e.curFormIdx, nd.inputName)
		if nd.inputLabel != "" {
			e.writeStr(depth, fmt.Sprintf(`<label for="%s">%s</label>`, fid, htmlEscapeStatic(nd.inputLabel)))
		}
		e.writeStr(depth, fmt.Sprintf(`<input type="%s" name="%s"`, it, nd.inputName))
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		if nd.inputLabel != "" || e.a.isV2 || e.hydrate {
			e.writeStr(depth, fmt.Sprintf(` id="%s"`, fid))
		}
		if e.hydrate {
			e.writeStr(depth, fmt.Sprintf(` data-fari-errid="%s"`, errID))
		}
		if nd.placeholder != "" && it != "checkbox" && it != "radio" {
			e.writeStr(depth, fmt.Sprintf(` placeholder="%s"`, htmlEscapeStatic(nd.placeholder)))
		}
		if it != "checkbox" && it != "radio" {
			e.writeStr(depth, ` autocomplete="off"`)
		}
		if nd.required {
			e.writeStr(depth, " required")
		}
		if nd.maxLen > 0 {
			e.writeStr(depth, fmt.Sprintf(` maxlength="%d"`, nd.maxLen))
		}
		if nd.minNum != "" {
			e.writeStr(depth, fmt.Sprintf(` min="%s"`, nd.minNum))
		}
		if nd.maxNum != "" {
			e.writeStr(depth, fmt.Sprintf(` max="%s"`, nd.maxNum))
		}
		if nd.stepNum != "" {
			e.writeStr(depth, fmt.Sprintf(` step="%s"`, nd.stepNum))
		}
		if nd.describedBy != "" {
			e.writeStr(depth, fmt.Sprintf(` aria-describedby="%s"`, htmlEscapeStatic(nd.describedBy)))
		}
		if len(nd.classes) > 0 {
			e.writeStr(depth, fmt.Sprintf(` class="%s"`, strings.Join(nd.classes, " ")))
		}
		// Value / checked preservation on 422 re-render.
		switch it {
		case "checkbox":
			val := nd.inputValue
			if val == "" {
				val = "true"
			}
			e.writeStr(depth, fmt.Sprintf(` value="%s"`, htmlEscapeStatic(val)))
			e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
			e.w(depth+1, "if fctx.vals.Has(%q) { buf.WriteString(\" checked\") }", nd.inputName)
			if nd.checked != nil {
				e.w(depth, "} else if %s {", e.condGo(nd.checked))
				e.w(depth+1, "buf.WriteString(\" checked\")")
			}
			e.w(depth, "}")
		case "radio":
			e.writeStr(depth, fmt.Sprintf(` value="%s"`, htmlEscapeStatic(nd.inputValue)))
			e.w(depth, "if fctx != nil && fctx.action == %q && fctx.vals.Get(%q) == %q { buf.WriteString(\" checked\") }", e.curFormAct, nd.inputName, nd.inputValue)
		default:
			e.w(depth, "if fctx != nil && fctx.action == %q && fctx.vals.Has(%q) {", e.curFormAct, nd.inputName)
			e.w(depth+1, "buf.WriteString(\" value=\\\"\"); buf.WriteString(html.EscapeString(fctx.vals.Get(%q))); buf.WriteByte('\"')", nd.inputName)
			e.w(depth, "}")
		}
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if _, bad := fctx.errs[%q]; bad { buf.WriteString(\" aria-invalid=\\\"true\\\" aria-describedby=\\\"%s\\\"\") }", nd.inputName, errID)
		e.w(depth, "}")
		e.writeStr(depth, ">")
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if msg, bad := fctx.errs[%q]; bad { buf.WriteString(\"<span id=\\\"%s\\\" class=\\\"fari-error\\\" role=\\\"alert\\\" aria-live=\\\"polite\\\">\"); buf.WriteString(html.EscapeString(msg)); buf.WriteString(\"</span>\") }", nd.inputName, errID)
		e.w(depth, "}")
	case "textarea":
		fid := fmt.Sprintf("f_%d_%s", e.curFormIdx, nd.inputName)
		errID := fmt.Sprintf("err_%d_%s", e.curFormIdx, nd.inputName)
		if nd.inputLabel != "" {
			e.writeStr(depth, fmt.Sprintf(`<label for="%s">%s</label>`, fid, htmlEscapeStatic(nd.inputLabel)))
		}
		e.writeStr(depth, fmt.Sprintf(`<textarea id="%s" name="%s" placeholder="%s" rows="%d"`, fid, nd.inputName, htmlEscapeStatic(nd.placeholder), nd.rows))
		if e.hydrate {
			e.writeStr(depth, fmt.Sprintf(` data-fari-errid="%s"`, errID))
		}
		if nd.required {
			e.writeStr(depth, " required")
		}
		if nd.maxLen > 0 {
			e.writeStr(depth, fmt.Sprintf(` maxlength="%d"`, nd.maxLen))
		}
		if len(nd.classes) > 0 {
			e.writeStr(depth, fmt.Sprintf(` class="%s"`, strings.Join(nd.classes, " ")))
		}
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if _, bad := fctx.errs[%q]; bad { buf.WriteString(\" aria-invalid=\\\"true\\\" aria-describedby=\\\"%s\\\"\") }", nd.inputName, errID)
		e.w(depth, "}")
		e.writeStr(depth, ">")
		e.w(depth, "if fctx != nil && fctx.action == %q && fctx.vals.Has(%q) { buf.WriteString(html.EscapeString(fctx.vals.Get(%q))) }", e.curFormAct, nd.inputName, nd.inputName)
		e.writeStr(depth, "</textarea>")
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if msg, bad := fctx.errs[%q]; bad { buf.WriteString(\"<span id=\\\"%s\\\" class=\\\"fari-error\\\" role=\\\"alert\\\" aria-live=\\\"polite\\\">\"); buf.WriteString(html.EscapeString(msg)); buf.WriteString(\"</span>\") }", nd.inputName, errID)
		e.w(depth, "}")
	case "select":
		fid := fmt.Sprintf("f_%d_%s", e.curFormIdx, nd.inputName)
		errID := fmt.Sprintf("err_%d_%s", e.curFormIdx, nd.inputName)
		if nd.inputLabel != "" {
			e.writeStr(depth, fmt.Sprintf(`<label for="%s">%s</label>`, fid, htmlEscapeStatic(nd.inputLabel)))
		}
		e.writeStr(depth, fmt.Sprintf(`<select id="%s" name="%s"`, fid, nd.inputName))
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		if e.hydrate {
			e.writeStr(depth, fmt.Sprintf(` data-fari-errid="%s"`, errID))
		}
		if nd.required {
			e.writeStr(depth, " required")
		}
		if len(nd.classes) > 0 {
			e.writeStr(depth, fmt.Sprintf(` class="%s"`, strings.Join(nd.classes, " ")))
		}
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if _, bad := fctx.errs[%q]; bad { buf.WriteString(\" aria-invalid=\\\"true\\\" aria-describedby=\\\"%s\\\"\") }", nd.inputName, errID)
		e.w(depth, "}")
		e.writeStr(depth, ">")
		for _, opt := range nd.options {
			e.writeStr(depth, fmt.Sprintf(`<option value="%s"`, htmlEscapeStatic(opt.val)))
			e.w(depth, "if fctx != nil && fctx.action == %q && fctx.vals.Has(%q) {", e.curFormAct, nd.inputName)
			e.w(depth+1, "if fctx.vals.Get(%q) == %q { buf.WriteString(\" selected\") }", nd.inputName, opt.val)
			if opt.selected != nil {
				e.w(depth, "} else if %s {", e.condGo(opt.selected))
				e.w(depth+1, "buf.WriteString(\" selected\")")
			}
			e.w(depth, "}")
			e.writeStr(depth, ">"+htmlEscapeStatic(opt.label)+"</option>")
		}
		e.writeStr(depth, "</select>")
		e.w(depth, "if fctx != nil && fctx.action == %q {", e.curFormAct)
		e.w(depth+1, "if msg, bad := fctx.errs[%q]; bad { buf.WriteString(\"<span id=\\\"%s\\\" class=\\\"fari-error\\\" role=\\\"alert\\\" aria-live=\\\"polite\\\">\"); buf.WriteString(html.EscapeString(msg)); buf.WriteString(\"</span>\") }", nd.inputName, errID)
		e.w(depth, "}")
	case "hidden":
		e.writeStr(depth, "<input type=\"hidden\" name=\""+nd.inputName+"\"")
		e.emitRHK(depth, nd.rhk)
		e.writeStr(depth, " value=\"")
		e.emitTemplate(depth, nd.tmpl)
		e.writeStr(depth, "\">")
	case "button":
		e.writeStr(depth, "<button type=\"submit\"")
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		e.emitClasses(depth, nd.classes, nil)
		e.writeStr(depth, ">")
		e.emitTemplate(depth, nd.tmpl)
		e.writeStr(depth, "</button>")
	case "submit":
		e.writeStr(depth, "<button type=\"submit\"")
		e.emitHK(depth, nd.hk)
		e.emitRHK(depth, nd.rhk)
		e.emitEachKey(depth)
		e.emitClasses(depth, nd.classes, nd.flags)
		if nd.aria != "" {
			e.writeStr(depth, " aria-label=\"")
			e.emitTemplate(depth, nd.aria)
			e.writeStr(depth, "\"")
		}
		if nd.pressed != nil {
			e.w(depth, "if %s { buf.WriteString(\" aria-pressed=\\\"true\\\"\") } else { buf.WriteString(\" aria-pressed=\\\"false\\\"\") }", e.condGo(nd.pressed))
		}
		e.writeStr(depth, ">")
		for _, ch := range nd.children {
			e.emit(ch, depth)
		}
		e.writeStr(depth, "</button>")
	case "svg":
		cls := ""
		if len(nd.classes) > 0 {
			cls = " class=\"" + strings.Join(nd.classes, " ") + "\""
		}
		if nd.svgLabel != "" {
			e.writeStr(depth, fmt.Sprintf(`<svg width="%s" height="%s" viewBox="0 0 %s %s" role="img" aria-label="%s"%s`, nd.svgW, nd.svgH, nd.svgW, nd.svgH, htmlEscapeStatic(nd.svgLabel), cls))
			e.emitEachKey(depth)
			e.writeStr(depth, fmt.Sprintf(`><title>%s</title>`, htmlEscapeStatic(nd.svgLabel)))
		} else {
			e.writeStr(depth, fmt.Sprintf(`<svg width="%s" height="%s" viewBox="0 0 %s %s" aria-hidden="true"%s`, nd.svgW, nd.svgH, nd.svgW, nd.svgH, cls))
			e.emitEachKey(depth)
			e.writeStr(depth, ">")
		}
		for _, ch := range nd.children {
			e.emit(ch, depth)
		}
		e.writeStr(depth, "</svg>")
	case "path":
		e.writeStr(depth, fmt.Sprintf("<path d=\"%s\"></path>", nd.svgArgs[0]))
	case "rect":
		rx := ""
		if len(nd.svgArgs) == 5 {
			rx = fmt.Sprintf(" rx=\"%s\"", nd.svgArgs[4])
		}
		e.writeStr(depth, fmt.Sprintf("<rect x=\"%s\" y=\"%s\" width=\"%s\" height=\"%s\"%s></rect>", nd.svgArgs[0], nd.svgArgs[1], nd.svgArgs[2], nd.svgArgs[3], rx))
	case "circle":
		e.writeStr(depth, fmt.Sprintf("<circle cx=\"%s\" cy=\"%s\" r=\"%s\"></circle>", nd.svgArgs[0], nd.svgArgs[1], nd.svgArgs[2]))
	case "line":
		e.writeStr(depth, fmt.Sprintf("<line x1=\"%s\" y1=\"%s\" x2=\"%s\" y2=\"%s\"></line>", nd.svgArgs[0], nd.svgArgs[1], nd.svgArgs[2], nd.svgArgs[3]))
	case "when":
		if e.hydrate && (nd.hk != "" || nd.rhk != "") {
			tag := "div"
			attr := "data-fari-hk"
			key := nd.hk
			if nd.hk == "" {
				tag = "span"
				attr = "data-fari-rhk"
				key = nd.rhk
			}
			e.w(depth, "if %s {", e.condGo(nd.cond))
			e.writeStr(depth+1, `<`+tag+` `+attr+`="`+key+`_then">`)
			for _, ch := range nd.children {
				e.emit(ch, depth+1)
			}
			e.writeStr(depth+1, `</`+tag+`>`)
			if len(nd.elseNodes) > 0 {
				e.writeStr(depth+1, `<`+tag+` `+attr+`="`+key+`_else" hidden>`)
				for _, ch := range nd.elseNodes {
					e.emit(ch, depth+1)
				}
				e.writeStr(depth+1, `</`+tag+`>`)
			}
			e.w(depth, "} else {")
			e.writeStr(depth+1, `<`+tag+` `+attr+`="`+key+`_then" hidden>`)
			for _, ch := range nd.children {
				e.emit(ch, depth+1)
			}
			e.writeStr(depth+1, `</`+tag+`>`)
			if len(nd.elseNodes) > 0 {
				e.writeStr(depth+1, `<`+tag+` `+attr+`="`+key+`_else">`)
				for _, ch := range nd.elseNodes {
					e.emit(ch, depth+1)
				}
				e.writeStr(depth+1, `</`+tag+`>`)
			}
			e.w(depth, "}")
		} else {
			e.w(depth, "if %s {", e.condGo(nd.cond))
			for _, ch := range nd.children {
				e.emit(ch, depth+1)
			}
			if len(nd.elseNodes) > 0 {
				e.w(depth, "} else {")
				for _, ch := range nd.elseNodes {
					e.emit(ch, depth+1)
				}
			}
			e.w(depth, "}")
		}
	case "each":
		skipHK := e.skipNextEachHK
		e.skipNextEachHK = false
		gn := goIdent(nd.loopStore.name)
		lv := "v_" + nd.loopVar
		if e.hydrate && nd.hk != "" && !skipHK {
			e.writeStr(depth, `<div data-fari-hk="`+nd.hk+`">`)
		}
		if nd.loopRev {
			e.w(depth, "for i_%s := len(st.T_%s) - 1; i_%s >= 0; i_%s-- {", nd.loopVar, gn, nd.loopVar, nd.loopVar)
			e.w(depth+1, "%s := st.T_%s[i_%s]", lv, gn, nd.loopVar)
		} else {
			e.w(depth, "for _, %s := range st.T_%s {", lv, gn)
		}
		if nd.loopHasWh {
			e.w(depth+1, "if %s.F_%s != %v { continue }", lv, goIdent(nd.loopField), nd.loopBool)
		}
		e.w(depth+1, "_ = %s", lv)
		if e.hydrate && eachRowNeedsWrapper(nd) {
			e.w(depth+1, `buf.WriteString("<div data-fari-key=\""); buf.WriteString(strconv.Itoa(%s.ID)); buf.WriteString("\">")`, lv)
			for _, ch := range nd.children {
				e.emit(ch, depth+1)
			}
			e.writeStr(depth+1, "</div>")
		} else {
			prevKeyExpr := e.eachKeyExpr
			for ci, ch := range nd.children {
				if ci == 0 && e.hydrate {
					e.eachKeyExpr = fmt.Sprintf("strconv.Itoa(%s.ID)", lv)
				}
				e.emit(ch, depth+1)
			}
			e.eachKeyExpr = prevKeyExpr
		}
		e.w(depth, "}")
		if e.hydrate && nd.hk != "" && !skipHK {
			e.writeStr(depth, "</div>")
		}
	}
}

func (e *nodeEmitter) valGo(v *valExpr) string {
	switch v.kind {
	case "state":
		return "st.S_" + goIdent(v.name)
	case "query":
		return "q_" + v.name
	case "route":
		return "rp_" + v.name
	case "loop_id":
		return "v_" + v.name + ".ID"
	case "loop_field":
		return "v_" + v.name + ".F_" + goIdent(v.field)
	case "count":
		gn := goIdent(v.store.name)
		if v.hasFilt {
			return fmt.Sprintf("count%s_%s(st.T_%s, %v)", gn, goIdent(v.filtFld), gn, v.filtVal)
		}
		return fmt.Sprintf("count%s(st.T_%s)", gn, gn)
	case "lit_text":
		return strconv.Quote(v.lit)
	case "lit_int", "lit_bool":
		return v.lit
	}
	return ""
}

func (e *nodeEmitter) condGo(c *condExpr) string {
	if c.kind == "atom" {
		if c.neg {
			return "!(" + e.valGo(c.atom) + ")"
		}
		return e.valGo(c.atom)
	}
	return fmt.Sprintf("(%s %s %s)", e.valGo(c.lhs), c.op, e.valGo(c.rhs))
}

func findNestedEach(a *app) *node {
	var walk func(ns []*node, inLoop bool) *node
	walk = func(ns []*node, inLoop bool) *node {
		for _, nd := range ns {
			if nd.kind == "each" {
				if inLoop {
					return nd
				}
				if hit := walk(nd.children, true); hit != nil {
					return hit
				}
				continue
			}
			if hit := walk(nd.children, inLoop); hit != nil {
				return hit
			}
			if hit := walk(nd.elseNodes, inLoop); hit != nil {
				return hit
			}
		}
		return nil
	}
	for _, pg := range a.pages {
		if hit := walk(pg.nodes, false); hit != nil {
			return hit
		}
	}
	return nil
}

func (e *nodeEmitter) emitHrefTemplate(depth int, tmpl string) {
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(tmpl, -1) {
		if loc[0] > last {
			e.writeStr(depth, htmlEscapeStatic(tmpl[last:loc[0]]))
		}
		inner, _ := tokenizeLine(tmpl[loc[2]:loc[3]])
		escFn := "url.PathEscape"
		if strings.Contains(tmpl[:loc[0]], "?") {
			escFn = "url.QueryEscape"
		}
		e.w(depth, "buf.WriteString(html.EscapeString(%s(%s)))", escFn, e.interpGo(inner))
		last = loc[1]
	}
	if last < len(tmpl) {
		e.writeStr(depth, htmlEscapeStatic(tmpl[last:]))
	}
}

func (e *nodeEmitter) emitTemplate(depth int, tmpl string) {
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(tmpl, -1) {
		if loc[0] > last {
			e.writeStr(depth, htmlEscapeStatic(tmpl[last:loc[0]]))
		}
		inner, _ := tokenizeLine(tmpl[loc[2]:loc[3]])
		e.w(depth, "buf.WriteString(html.EscapeString(%s))", e.interpGo(inner))
		last = loc[1]
	}
	if last < len(tmpl) {
		e.writeStr(depth, htmlEscapeStatic(tmpl[last:]))
	}
}

func (e *nodeEmitter) interpGo(toks []tokenRec) string {
	if toks[0].text == "count" {
		st := e.a.storeMap[toks[1].text]
		gn := goIdent(st.name)
		if len(toks) == 3 {
			f := toks[2].text
			val := true
			if strings.HasPrefix(f, "!") {
				val = false
				f = f[1:]
			}
			return fmt.Sprintf("strconv.Itoa(count%s_%s(st.T_%s, %v))", gn, goIdent(f), gn, val)
		}
		return fmt.Sprintf("strconv.Itoa(count%s(st.T_%s))", gn, gn)
	}
	t := toks[0]
	if t.quoted {
		return strconv.Quote(t.text)
	}
	if vname, fname, ok := strings.Cut(t.text, "."); ok {
		if fname == "id" {
			return "strconv.Itoa(v_" + vname + ".ID)"
		}
		return "fmt.Sprint(v_" + vname + ".F_" + goIdent(fname) + ")"
	}
	if e.pg.routeParamMap[t.text] != nil {
		return "fmt.Sprint(rp_" + t.text + ")"
	}
	if e.pg.queryMap[t.text] != nil {
		return "fmt.Sprint(q_" + t.text + ")"
	}
	if sd := e.a.stateMap[t.text]; sd != nil {
		if sd.ty == tyText {
			return "st.S_" + goIdent(sd.name)
		}
		return "fmt.Sprint(st.S_" + goIdent(sd.name) + ")"
	}
	return strconv.Quote(t.text)
}
