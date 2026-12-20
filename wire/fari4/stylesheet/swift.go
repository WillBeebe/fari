package stylesheet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

const remBasePX = 16.0

var (
	swiftIdentRegexp = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	decimalRegexp    = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)$`)
)

// Namespace names that would collide with Swift standard/UI types, nested
// token groups, or Swift reserved words inside the generated enum body.
var forbiddenNamespaces = map[string]bool{
	"_":            true,
	"CGFloat":      true,
	"CSSVars":      true,
	"Color":        true,
	"Colors":       true,
	"CoreGraphics": true,
	"Double":       true,
	"Foundation":   true,
	"Layers":       true,
	"Metrics":      true,
	"Raw":          true,
	"Sendable":     true,
	"String":       true,
	"Swift":        true,
	"SwiftUI":      true,
	"Themes":       true,
}

// Member names that cannot be cleanly used on dot-lookup or collide with
// generated namespace metadata and sub-enums.
var unsafeMemberNames = map[string]bool{
	"CSSVars":      true,
	"Colors":       true,
	"Metrics":      true,
	"Protocol":     true,
	"Raw":          true,
	"Self":         true,
	"Themes":       true,
	"Type":         true,
	"deinit":       true,
	"entry":        true,
	"false":        true,
	"init":         true,
	"layers":       true,
	"nil":          true,
	"self":         true,
	"sourceSHA256": true,
	"subscript":    true,
	"super":        true,
	"themes":       true,
	"true":         true,
}

var swiftKeywords = map[string]bool{
	"Any":             true,
	"Protocol":        true,
	"Self":            true,
	"Type":            true,
	"actor":           true,
	"any":             true,
	"as":              true,
	"associatedtype":  true,
	"async":           true,
	"await":           true,
	"borrowing":       true,
	"break":           true,
	"case":            true,
	"catch":           true,
	"class":           true,
	"consuming":       true,
	"continue":        true,
	"default":         true,
	"defer":           true,
	"deinit":          true,
	"do":              true,
	"else":            true,
	"enum":            true,
	"extension":       true,
	"fallthrough":     true,
	"false":           true,
	"fileprivate":     true,
	"for":             true,
	"func":            true,
	"guard":           true,
	"if":              true,
	"import":          true,
	"in":              true,
	"init":            true,
	"inout":           true,
	"internal":        true,
	"is":              true,
	"isolated":        true,
	"let":             true,
	"nil":             true,
	"nonisolated":     true,
	"open":            true,
	"operator":        true,
	"package":         true,
	"precedencegroup": true,
	"private":         true,
	"protocol":        true,
	"public":          true,
	"repeat":          true,
	"rethrows":        true,
	"return":          true,
	"self":            true,
	"sending":         true,
	"some":            true,
	"static":          true,
	"struct":          true,
	"subscript":       true,
	"super":           true,
	"switch":          true,
	"throw":           true,
	"throws":          true,
	"true":            true,
	"try":             true,
	"typealias":       true,
	"var":             true,
	"where":           true,
	"while":           true,
}

type tokenKind int

const (
	kindString tokenKind = iota
	kindMetric
	kindColor
)

type swiftColor struct {
	r, g, b, a float64
}

type swiftToken struct {
	rawName   string
	cssName   string
	swiftName string
	declName  string
	rawValue  string
	kind      tokenKind
	metricVal float64
	metricSrc string
	colorVal  swiftColor
}

type themeTokens struct {
	name   string
	tokens []swiftToken
}

type stylesheetModel struct {
	tokens []swiftToken
	layers []string
	themes []themeTokens
}

// CompileSwift checks src using Compile first and emits deterministic,
// zero-dependency Swift 6 design tokens wrapped in `public enum <Namespace>`.
// When namespace is empty, it defaults to PascalCase(entry) + "Tokens".
//
// Declared stylesheet tokens (`token name = "value"`) are exposed as:
//   - `entry`, `sourceSHA256`, and `layers` metadata constants,
//   - `Raw.<token>` and `CSSVars.<token>` string constants for every declared token,
//   - top-level `String` constants for string/font tokens,
//   - `CGFloat` constants (and `Metrics.<token>`, falling back to `Double` when
//     CoreGraphics is unavailable) for `px`, `rem` (16pt base), and unitless numbers,
//   - `#if canImport(SwiftUI)` `Color` properties (and `Colors.<token>`) for
//     `#rgb`, `#rgba`, `#rrggbb`, `#rrggbbaa`, `rgb(...)`, and `rgba(...)`,
//   - `Themes` enum containing declared `dark`/`light` theme token namespaces.
func CompileSwift(src []byte, namespace string) ([]byte, error) {
	prog, err := Compile(src)
	if err != nil {
		return nil, err
	}
	ns := namespace
	if ns == "" {
		ns = pascalCase(prog.Entry) + "Tokens"
	} else if !validSwiftNamespace(ns) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid Swift namespace %q", namespace)
	}

	model := extractStylesheetModel(src)
	assignSwiftNames(model.tokens)
	for i := range model.themes {
		assignSwiftNames(model.themes[i].tokens)
	}

	sum := sha256.Sum256(src)
	shaHex := hex.EncodeToString(sum[:])

	var out bytes.Buffer
	out.WriteString("// Code generated by fari4/stylesheet.CompileSwift; DO NOT EDIT.\n\n")
	out.WriteString("#if canImport(CoreGraphics)\nimport CoreGraphics\n#endif\n")
	out.WriteString("#if canImport(SwiftUI)\nimport SwiftUI\n#endif\n\n")
	fmt.Fprintf(&out, "public enum %s: Sendable {\n", ns)
	fmt.Fprintf(&out, "    public static let entry: String = %s\n", quoteSwiftString(prog.Entry))
	fmt.Fprintf(&out, "    public static let sourceSHA256: String = %s\n", quoteSwiftString(shaHex))
	fmt.Fprintf(&out, "    public static let layers: [String] = %s\n\n", formatSwiftStringArray(model.layers))

	writeRawSection(&out, model.tokens)
	writeCSSVarsSection(&out, model.tokens)
	writeStringSection(&out, model.tokens)
	writeMetricSection(&out, model.tokens)
	writeColorSection(&out, model.tokens)
	writeThemesSection(&out, model.themes)

	out.WriteString("}\n")
	if out.Len() > maxOutput {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "Swift output exceeds limit")
	}
	return out.Bytes(), nil
}

func formatSwiftStringArray(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = quoteSwiftString(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func writeRawSection(out *bytes.Buffer, tokens []swiftToken) {
	if len(tokens) == 0 {
		out.WriteString("    public enum Raw: Sendable {}\n")
		return
	}
	out.WriteString("    public enum Raw: Sendable {\n")
	for _, tok := range tokens {
		fmt.Fprintf(out, "        // %s\n", tok.cssName)
		fmt.Fprintf(out, "        public static let %s: String = %s\n", tok.declName, quoteSwiftString(tok.rawValue))
	}
	out.WriteString("    }\n")
}

func writeCSSVarsSection(out *bytes.Buffer, tokens []swiftToken) {
	if len(tokens) == 0 {
		out.WriteString("\n    public enum CSSVars: Sendable {}\n")
		return
	}
	out.WriteString("\n    public enum CSSVars: Sendable {\n")
	for _, tok := range tokens {
		fmt.Fprintf(out, "        public static let %s: String = %s\n", tok.declName, quoteSwiftString(tok.cssName))
	}
	out.WriteString("    }\n")
}

func writeStringSection(out *bytes.Buffer, tokens []swiftToken) {
	wroteHeader := false
	for _, tok := range tokens {
		if tok.kind != kindString {
			continue
		}
		if !wroteHeader {
			out.WriteByte('\n')
			wroteHeader = true
		}
		fmt.Fprintf(out, "    public static let %s: String = %s\n", tok.declName, quoteSwiftString(tok.rawValue))
	}
}

func writeMetricSection(out *bytes.Buffer, tokens []swiftToken) {
	var metrics []swiftToken
	for _, tok := range tokens {
		if tok.kind == kindMetric {
			metrics = append(metrics, tok)
		}
	}
	if len(metrics) == 0 {
		out.WriteString("\n    public enum Metrics: Sendable {}\n")
		return
	}
	out.WriteString("\n    #if canImport(CoreGraphics)\n")
	writeMetricDecls(out, metrics, "CGFloat")
	out.WriteString("    #else\n")
	writeMetricDecls(out, metrics, "Double")
	out.WriteString("    #endif\n")
}

func writeMetricDecls(out *bytes.Buffer, metrics []swiftToken, typ string) {
	for _, tok := range metrics {
		val := formatSwiftFloat(tok.metricVal)
		if tok.metricSrc != "" {
			fmt.Fprintf(out, "    // %s (%s)\n", tok.cssName, tok.metricSrc)
		}
		fmt.Fprintf(out, "    public static let %s: %s = %s\n", tok.declName, typ, val)
	}
	fmt.Fprintf(out, "\n    public enum Metrics: Sendable {\n")
	for _, tok := range metrics {
		val := formatSwiftFloat(tok.metricVal)
		fmt.Fprintf(out, "        public static let %s: %s = %s\n", tok.declName, typ, val)
	}
	out.WriteString("    }\n")
}

func writeColorSection(out *bytes.Buffer, tokens []swiftToken) {
	var colors []swiftToken
	for _, tok := range tokens {
		if tok.kind == kindColor {
			colors = append(colors, tok)
		}
	}
	out.WriteString("\n    #if canImport(SwiftUI)\n")
	if len(colors) == 0 {
		out.WriteString("    public enum Colors: Sendable {}\n")
		out.WriteString("    #endif\n")
		return
	}
	for _, tok := range colors {
		expr := formatSwiftColor(tok.colorVal)
		fmt.Fprintf(out, "    // %s (%s)\n", tok.cssName, tok.rawValue)
		fmt.Fprintf(out, "    public static var %s: Color {\n        %s\n    }\n", tok.declName, expr)
	}
	out.WriteString("\n    public enum Colors: Sendable {\n")
	for _, tok := range colors {
		expr := formatSwiftColor(tok.colorVal)
		fmt.Fprintf(out, "        public static var %s: Color {\n            %s\n        }\n", tok.declName, expr)
	}
	out.WriteString("    }\n")
	out.WriteString("    #endif\n")
}

func writeThemesSection(out *bytes.Buffer, themes []themeTokens) {
	if len(themes) == 0 {
		out.WriteString("\n    public enum Themes: Sendable {}\n")
		return
	}
	names := make([]string, len(themes))
	for i, th := range themes {
		names[i] = th.name
	}
	out.WriteString("\n    public enum Themes: Sendable {\n")
	fmt.Fprintf(out, "        public static let names: [String] = %s\n", formatSwiftStringArray(names))
	for _, th := range themes {
		fmt.Fprintf(out, "\n        public enum %s: Sendable {\n", pascalCase(th.name))
		if len(th.tokens) == 0 {
			out.WriteString("            public enum Raw: Sendable {}\n")
			out.WriteString("            public enum CSSVars: Sendable {}\n")
			out.WriteString("            public enum Metrics: Sendable {}\n")
			out.WriteString("            #if canImport(SwiftUI)\n")
			out.WriteString("            public enum Colors: Sendable {}\n")
			out.WriteString("            #endif\n")
			out.WriteString("        }\n")
			continue
		}
		out.WriteString("            public enum Raw: Sendable {\n")
		for _, tok := range th.tokens {
			fmt.Fprintf(out, "                public static let %s: String = %s\n", tok.declName, quoteSwiftString(tok.rawValue))
		}
		out.WriteString("            }\n")
		out.WriteString("            public enum CSSVars: Sendable {\n")
		for _, tok := range th.tokens {
			fmt.Fprintf(out, "                public static let %s: String = %s\n", tok.declName, quoteSwiftString(tok.cssName))
		}
		out.WriteString("            }\n")
		var metrics, colors []swiftToken
		for _, tok := range th.tokens {
			switch tok.kind {
			case kindMetric:
				metrics = append(metrics, tok)
			case kindColor:
				colors = append(colors, tok)
			}
		}
		if len(metrics) == 0 {
			out.WriteString("            public enum Metrics: Sendable {}\n")
		} else {
			out.WriteString("            #if canImport(CoreGraphics)\n")
			out.WriteString("            public enum Metrics: Sendable {\n")
			for _, tok := range metrics {
				fmt.Fprintf(out, "                public static let %s: CGFloat = %s\n", tok.declName, formatSwiftFloat(tok.metricVal))
			}
			out.WriteString("            }\n")
			out.WriteString("            #else\n")
			out.WriteString("            public enum Metrics: Sendable {\n")
			for _, tok := range metrics {
				fmt.Fprintf(out, "                public static let %s: Double = %s\n", tok.declName, formatSwiftFloat(tok.metricVal))
			}
			out.WriteString("            }\n")
			out.WriteString("            #endif\n")
		}
		out.WriteString("            #if canImport(SwiftUI)\n")
		if len(colors) == 0 {
			out.WriteString("            public enum Colors: Sendable {}\n")
		} else {
			out.WriteString("            public enum Colors: Sendable {\n")
			for _, tok := range colors {
				fmt.Fprintf(out, "                public static var %s: Color {\n                    %s\n                }\n", tok.declName, formatSwiftColor(tok.colorVal))
			}
			out.WriteString("            }\n")
		}
		out.WriteString("            #endif\n")
		out.WriteString("        }\n")
	}
	out.WriteString("    }\n")
}

func extractTokens(src []byte) []swiftToken {
	return extractStylesheetModel(src).tokens
}

func extractStylesheetModel(src []byte) stylesheetModel {
	ts, _ := syntax.Lex(spec.NewSourceFile("", src), spec.DefaultProfile())
	var lines [][]spec.Token
	for _, t := range ts {
		if t.Kind == spec.TokEOF || t.Kind == spec.TokNewline {
			continue
		}
		for len(lines) < t.Span.Start.Line {
			lines = append(lines, nil)
		}
		lines[t.Span.Start.Line-1] = append(lines[t.Span.Start.Line-1], t)
	}

	var baseTokens []swiftToken
	var overrideTokens []swiftToken
	seenBase := map[string]bool{}
	seenOverride := map[string]bool{}

	var layers []string
	seenLayers := map[string]bool{}
	recordLayer := func(name string) {
		if !seenLayers[name] {
			seenLayers[name] = true
			layers = append(layers, name)
		}
	}

	var themeOrder []string
	themeToks := map[string][]swiftToken{}
	themeSeen := map[string]map[string]bool{}
	recordTheme := func(name string) {
		if _, ok := themeSeen[name]; !ok {
			themeOrder = append(themeOrder, name)
			themeSeen[name] = map[string]bool{}
		}
	}

	state := "header"
	var blocks []blockFrame
	topKind := func() string {
		if len(blocks) == 0 {
			return ""
		}
		return blocks[len(blocks)-1].kind
	}
	canNestConditional := func() bool {
		return len(blocks) == 0 || (len(blocks) == 1 && blocks[0].kind == "layer")
	}

	for n := 1; n < len(lines); n++ {
		line := lines[n]
		if len(line) == 0 {
			continue
		}
		t := line[0]
		switch state {
		case "header":
			state = "body"
		case "body":
			if len(line) == 1 && t.Raw == "end" {
				if len(blocks) > 0 {
					blocks = blocks[:len(blocks)-1]
				} else {
					state = "done"
				}
				continue
			}
			if t.Raw == "layer" && len(line) >= 4 && len(blocks) == 0 {
				if names, ok := parseLayerOrder(line); ok {
					for _, name := range names {
						recordLayer(name)
					}
				}
				continue
			}
			if t.Raw == "layer" && len(line) == 2 && len(blocks) == 0 {
				if v, ok := literal(line[1]); ok {
					recordLayer(v)
					blocks = append(blocks, blockFrame{kind: "layer", name: v})
				}
				continue
			}
			if t.Raw == "property" && len(blocks) == 0 {
				state = "property"
				continue
			}
			if len(line) == 2 && canNestConditional() {
				switch t.Raw {
				case "media", "container":
					blocks = append(blocks, blockFrame{kind: t.Raw})
					continue
				case "theme":
					if v, ok := parseThemeName(line[1]); ok {
						recordTheme(v)
						blocks = append(blocks, blockFrame{kind: "theme", name: v})
					}
					continue
				}
			}
			if len(line) == 2 && len(blocks) == 0 && t.Raw == "keyframes" {
				blocks = append(blocks, blockFrame{kind: "keyframes"})
				continue
			}
			if topKind() == "keyframes" {
				if len(line) == 2 && t.Raw == "stop" {
					state = "rule"
				}
				continue
			}
			if len(line) == 2 && t.Raw == "rule" {
				state = "rule"
			}
		case "property":
			if len(line) == 1 && t.Raw == "end" {
				state = "body"
			}
		case "rule":
			if len(line) == 1 && t.Raw == "end" {
				state = "body"
				continue
			}
			if len(line) == 4 && t.Raw == "token" {
				rawName := line[1].Raw
				val, _ := literal(line[3])
				tok := classifyToken(rawName, val)
				switch topKind() {
				case "", "layer":
					if !seenBase[rawName] {
						seenBase[rawName] = true
						baseTokens = append(baseTokens, tok)
					}
				case "media", "container":
					if !seenOverride[rawName] {
						seenOverride[rawName] = true
						overrideTokens = append(overrideTokens, tok)
					}
				case "theme":
					thName := blocks[len(blocks)-1].name
					if !themeSeen[thName][rawName] {
						themeSeen[thName][rawName] = true
						themeToks[thName] = append(themeToks[thName], tok)
					}
					if !seenOverride[rawName] {
						seenOverride[rawName] = true
						overrideTokens = append(overrideTokens, tok)
					}
				}
			}
		}
	}

	out := make([]swiftToken, 0, len(baseTokens)+len(overrideTokens))
	out = append(out, baseTokens...)
	for _, tok := range overrideTokens {
		if !seenBase[tok.rawName] {
			out = append(out, tok)
		}
	}

	themes := make([]themeTokens, len(themeOrder))
	for i, name := range themeOrder {
		themes[i] = themeTokens{name: name, tokens: themeToks[name]}
	}
	return stylesheetModel{
		tokens: out,
		layers: layers,
		themes: themes,
	}
}

func classifyToken(rawName, val string) swiftToken {
	tok := swiftToken{
		rawName:  rawName,
		cssName:  "--" + strings.ReplaceAll(rawName, "_", "-"),
		rawValue: val,
		kind:     kindString,
	}
	if c, ok := parseColor(val); ok {
		tok.kind = kindColor
		tok.colorVal = c
		return tok
	}
	if m, note, ok := parseMetric(val); ok {
		tok.kind = kindMetric
		tok.metricVal = m
		tok.metricSrc = note
		return tok
	}
	return tok
}

func assignSwiftNames(tokens []swiftToken) {
	used := make(map[string]bool, len(tokens)+len(unsafeMemberNames))
	for k := range unsafeMemberNames {
		used[k] = true
	}
	for i := range tokens {
		name := camelCase(tokens[i].rawName)
		if unsafeMemberNames[name] {
			name += "Token"
		}
		if used[name] {
			base := name
			for n := 2; ; n++ {
				cand := fmt.Sprintf("%s_%d", base, n)
				if !used[cand] {
					name = cand
					break
				}
			}
		}
		used[name] = true
		tokens[i].swiftName = name
		if swiftKeywords[name] {
			tokens[i].declName = "`" + name + "`"
		} else {
			tokens[i].declName = name
		}
	}
}

func validSwiftNamespace(ns string) bool {
	return swiftIdentRegexp.MatchString(ns) && !forbiddenNamespaces[ns] && !swiftKeywords[ns]
}

func pascalCase(snake string) string {
	parts := strings.Split(snake, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		c := p[0]
		if c >= 'a' && c <= 'z' {
			b.WriteByte(c - 'a' + 'A')
			b.WriteString(p[1:])
		} else {
			b.WriteString(p)
		}
	}
	return b.String()
}

func camelCase(snake string) string {
	parts := strings.Split(snake, "_")
	var b strings.Builder
	first := true
	for _, p := range parts {
		if p == "" {
			continue
		}
		if first {
			b.WriteString(p)
			first = false
			continue
		}
		c := p[0]
		if c >= 'a' && c <= 'z' {
			b.WriteByte(c - 'a' + 'A')
			b.WriteString(p[1:])
		} else {
			b.WriteString(p)
		}
	}
	return b.String()
}

func parseColor(s string) (swiftColor, bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "#") {
		return parseHexColor(s[1:])
	}
	lower := strings.ToLower(s)
	var inner string
	switch {
	case strings.HasPrefix(lower, "rgba(") && strings.HasSuffix(lower, ")"):
		inner = s[5 : len(s)-1]
	case strings.HasPrefix(lower, "rgb(") && strings.HasSuffix(lower, ")"):
		inner = s[4 : len(s)-1]
	default:
		return swiftColor{}, false
	}
	return parseRGBFunc(strings.TrimSpace(inner))
}

func parseHexColor(h string) (swiftColor, bool) {
	switch len(h) {
	case 3, 4:
		var vals [4]float64
		vals[3] = 1
		for i := 0; i < len(h); i++ {
			d, ok := hexNibble(h[i])
			if !ok {
				return swiftColor{}, false
			}
			vals[i] = float64(d) / 15.0
		}
		return swiftColor{r: vals[0], g: vals[1], b: vals[2], a: vals[3]}, true
	case 6, 8:
		var vals [4]float64
		vals[3] = 1
		for i := 0; i < len(h)/2; i++ {
			hi, ok1 := hexNibble(h[2*i])
			lo, ok2 := hexNibble(h[2*i+1])
			if !ok1 || !ok2 {
				return swiftColor{}, false
			}
			vals[i] = float64((hi<<4)|lo) / 255.0
		}
		return swiftColor{r: vals[0], g: vals[1], b: vals[2], a: vals[3]}, true
	default:
		return swiftColor{}, false
	}
}

func hexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func parseRGBFunc(inner string) (swiftColor, bool) {
	if inner == "" {
		return swiftColor{}, false
	}
	if strings.Contains(inner, ",") {
		if strings.Contains(inner, "/") {
			return swiftColor{}, false
		}
		parts := strings.Split(inner, ",")
		if len(parts) != 3 && len(parts) != 4 {
			return swiftColor{}, false
		}
		return parseRGBParts(parts[:3], parts[3:])
	}
	left, right, hasSlash := strings.Cut(inner, "/")
	if hasSlash && strings.Contains(right, "/") {
		return swiftColor{}, false
	}
	rgbParts := strings.Fields(left)
	if len(rgbParts) != 3 {
		return swiftColor{}, false
	}
	var alphaParts []string
	if hasSlash {
		alphaParts = strings.Fields(right)
		if len(alphaParts) != 1 {
			return swiftColor{}, false
		}
	}
	return parseRGBParts(rgbParts, alphaParts)
}

func parseRGBParts(rgb []string, alpha []string) (swiftColor, bool) {
	r, ok := parseRGBChannel(rgb[0])
	if !ok {
		return swiftColor{}, false
	}
	g, ok := parseRGBChannel(rgb[1])
	if !ok {
		return swiftColor{}, false
	}
	b, ok := parseRGBChannel(rgb[2])
	if !ok {
		return swiftColor{}, false
	}
	a := 1.0
	if len(alpha) == 1 {
		var okAlpha bool
		a, okAlpha = parseAlphaChannel(alpha[0])
		if !okAlpha {
			return swiftColor{}, false
		}
	}
	return swiftColor{r: r, g: g, b: b, a: a}, true
}

func parseRGBChannel(tok string) (float64, bool) {
	tok = strings.TrimSpace(tok)
	if strings.HasSuffix(tok, "%") {
		v, ok := parseFiniteDecimal(strings.TrimSuffix(tok, "%"))
		if !ok {
			return 0, false
		}
		return clamp01(v / 100.0), true
	}
	v, ok := parseFiniteDecimal(tok)
	if !ok {
		return 0, false
	}
	return clamp01(v / 255.0), true
}

func parseAlphaChannel(tok string) (float64, bool) {
	tok = strings.TrimSpace(tok)
	if strings.HasSuffix(tok, "%") {
		v, ok := parseFiniteDecimal(strings.TrimSuffix(tok, "%"))
		if !ok {
			return 0, false
		}
		return clamp01(v / 100.0), true
	}
	v, ok := parseFiniteDecimal(tok)
	if !ok {
		return 0, false
	}
	return clamp01(v), true
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func parseMetric(s string) (float64, string, bool) {
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "px"):
		v, ok := parseFiniteDecimal(s[:len(s)-2])
		if !ok {
			return 0, "", false
		}
		return v, s, true
	case strings.HasSuffix(lower, "rem"):
		v, ok := parseFiniteDecimal(s[:len(s)-3])
		if !ok {
			return 0, "", false
		}
		scaled := v * remBasePX
		if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
			return 0, "", false
		}
		if scaled == 0 {
			scaled = 0
		}
		return scaled, fmt.Sprintf("%s -> %spt @ 16px root", s, formatSwiftFloat(scaled)), true
	default:
		v, ok := parseFiniteDecimal(s)
		if !ok {
			return 0, "", false
		}
		return v, "", true
	}
}

func parseFiniteDecimal(s string) (float64, bool) {
	if !decimalRegexp.MatchString(s) {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if v == 0 {
		v = 0
	}
	return v, true
}

func formatSwiftFloat(v float64) string {
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func formatSwiftColor(c swiftColor) string {
	return fmt.Sprintf(
		"Color(.sRGB, red: %s, green: %s, blue: %s, opacity: %s)",
		formatSwiftFloat(c.r),
		formatSwiftFloat(c.g),
		formatSwiftFloat(c.b),
		formatSwiftFloat(c.a),
	)
}

func quoteSwiftString(s string) string {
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
				fmt.Fprintf(&b, `\u{%02X}`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

