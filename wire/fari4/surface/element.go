package surface

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

var (
	routeToken     = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	slotToken      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)
	svgViewBoxRe   = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?(\s+-?[0-9]+(\.[0-9]+)?){3}$`)
	svgPARRe       = regexp.MustCompile(`^(none|(xMin|xMid|xMax)(YMin|YMid|YMax)(\s+(meet|slice))?)$`)
	svgPathRe      = regexp.MustCompile(`^[MmLlHhVvCcSsQqTtAaZz0-9., +-]+$`)
	svgNumRe       = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	svgNonNegNumRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	svgOpacityRe   = regexp.MustCompile(`^(0(\.[0-9]+)?|1(\.0+)?)$`)
	svgPaintRe     = regexp.MustCompile(`^(none|currentColor|transparent|#[0-9a-fA-F]{3,8}|[a-zA-Z]{1,24}|rgba?\([0-9., %]+\)|var\(--[a-zA-Z0-9_-]+(,\s*(#[0-9a-fA-F]{3,8}|[a-zA-Z0-9_-]+))?\))$`)
	svgTransformRe = regexp.MustCompile(`^(translate|scale|rotate|skewX|skewY|matrix)\([0-9., +-]+\)(\s+(translate|scale|rotate|skewX|skewY|matrix)\([0-9., +-]+\))*$`)
)

// scalar reads a literal or checked scalar field. Static bounds travel with
// the value, so text escaping and numeric ranges can be proved before output.
func (p *compiler) scalar(env scope) (any, *typ) {
	tok := p.cur()
	switch tok.Kind {
	case spec.TokString:
		p.pos++
		s, e := strconv.Unquote(tok.Raw)
		if e != nil || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\x00") {
			fail(spec.ErrType, tok.Span, "invalid surface string")
		}
		kind := "ascii"
		for _, c := range s {
			if c > 127 {
				kind = "utf8"
				break
			}
		}
		return s, &typ{kind: kind, low: len(s), high: len(s), size: sat(6*len(s) + 2)}
	case spec.TokInt:
		p.pos++
		n, e := strconv.ParseUint(tok.Raw, 10, 53)
		if e != nil || uint64(int(n)) != n {
			fail(spec.ErrBound, tok.Span, "expected exact integer literal")
		}
		return int(n), &typ{kind: "range", low: int(n), high: int(n), size: len(tok.Raw)}
	case spec.TokTrue, spec.TokFalse:
		p.pos++
		return tok.Kind == spec.TokTrue, boolean
	}
	r := p.path(env)
	return []any{"get", r.path}, r.t
}

type pendingAction struct {
	prop       string
	event      string
	intentName string
	span       spec.Span
	fields     map[string]any
	steps      int
	hasValue   bool
	valueField string
	valueSpan  spec.Span
	targetType *typ
}

func eventMaskBit(ev string) uint8 {
	switch ev {
	case "activate":
		return evActivate
	case "input":
		return evInput
	case "change":
		return evChange
	case "submit":
		return evSubmit
	case "dismiss":
		return evDismiss
	}
	return 0
}

func (p *compiler) peekNext() spec.Token {
	if p.pos+1 >= len(p.ts) {
		return spec.Token{Kind: spec.TokEOF}
	}
	return p.ts[p.pos+1]
}

func (p *compiler) parseAction(env scope, prop, event string, allowValueSentinel bool) pendingAction {
	tok := p.cur()
	name := p.ident(true)
	fs, ok := p.types[p.plan.Intent].cases[name]
	if !ok {
		fail(spec.ErrType, tok.Span, "unknown intent %s", name)
	}
	pa := pendingAction{
		prop:       prop,
		event:      event,
		intentName: name,
		span:       tok.Span,
		fields:     map[string]any{},
		steps:      len(fs) + 1,
	}
	if len(fs) > 0 || p.cur().Kind == spec.TokLParen {
		p.expect("(")
		p.skip()
		for i, f := range fs {
			if i > 0 {
				p.expect(",")
				p.skip()
			}
			arg := p.cur()
			target := f.t
			// Contextual `value` sentinel binds the control's live DOM value in surface-v3.
			if allowValueSentinel && p.plan.Profile == ProfileV3 && arg.Kind == spec.TokIdentLower && arg.Raw == "value" {
				nxt := p.peekNext()
				if nxt.Kind == spec.TokComma || nxt.Kind == spec.TokRParen || nxt.Kind == spec.TokNewline {
					switch target.kind {
					case "ascii", "utf8", "bool", "range", "enum":
					default:
						fail(spec.ErrType, arg.Span, "expected scalar intent field %s for value binding", f.name)
					}
					if pa.hasValue {
						fail(spec.ErrType, arg.Span, "duplicate value sentinel in intent %s", name)
					}
					p.pos++
					pa.hasValue = true
					pa.valueField = f.name
					pa.valueSpan = arg.Span
					pa.targetType = target
					continue
				}
			}
			// Nullary enum literals are valid intent arguments in surface-v3.
			if p.plan.Profile == ProfileV3 && target.kind == "enum" && arg.Kind == spec.TokIdentUpper {
				if _, ok := target.cases[arg.Raw]; !ok {
					fail(spec.ErrType, arg.Span, "unknown enum constructor %s", arg.Raw)
				}
				p.pos++
				pa.fields[f.name] = arg.Raw
				continue
			}
			v, t := p.scalar(env)
			switch target.kind {
			case "ascii", "utf8", "bool", "range":
			case "enum":
				if (p.plan.Profile != ProfileV3 && p.plan.Machine == nil) || target != t {
					fail(spec.ErrType, arg.Span, "expected a matching enum field on a machine surface")
				}
			default:
				fail(spec.ErrType, arg.Span, "expected scalar intent field %s", f.name)
			}
			if (target.kind != t.kind && !(target.kind == "utf8" && t.kind == "ascii")) || t.low < target.low || t.high > target.high {
				fail(spec.ErrType, arg.Span, "intent argument does not fit field %s", f.name)
			}
			pa.fields[f.name] = v
		}
		p.skip()
		p.expect(")")
	}
	return pa
}

func (p *compiler) token() string {
	t := p.cur()
	if t.Kind != spec.TokString {
		fail(spec.ErrType, t.Span, "class must be a checked literal, table lookup or flag")
	}
	v, _ := p.scalar(nil)
	s := v.(string)
	if !classToken.MatchString(s) || len(s) > p.limits.MaxLabel {
		fail(spec.ErrType, t.Span, "invalid class token")
	}
	return s
}

func (p *compiler) classPart(env scope) (any, int) {
	tok := p.cur()
	if tok.Kind == spec.TokString {
		s := p.token()
		return s, len(s)
	}
	name := p.ident(false)
	p.expect("(")
	v := p.path(env)
	if name == "flag" {
		if v.t.kind != "bool" {
			fail(spec.ErrType, tok.Span, "flag requires a Bool")
		}
		p.expect(",")
		s := p.token()
		p.expect(")")
		return []any{"flag", v.path, s}, len(s)
	}
	p.expect(")")
	n := p.table(tok, v.t)
	return []any{"lookup", name, v.path}, n
}

func (p *compiler) classes(env scope) (any, int, int) {
	if !p.take("classes") {
		v, n := p.classPart(env)
		return v, n, 1
	}
	p.expect("(")
	p.skip()
	parts := []any{"classes"}
	n := 0
	for {
		v, width := p.classPart(env)
		if len(parts) > 1 {
			n++
		}
		n = sat(n + width)
		parts = append(parts, v)
		p.skip()
		if !p.take(",") {
			break
		}
		p.skip()
	}
	p.expect(")")
	return parts, n, len(parts)
}

func (p *compiler) checkTextProp(prop string, v any, t *typ, maxBytes int, sp spec.Span, requireNonEmpty, checkBlank bool) int {
	if t.kind != "ascii" && t.kind != "utf8" {
		fail(spec.ErrType, sp, "%s requires text", prop)
	}
	if t.high > maxBytes {
		fail(spec.ErrBudget, sp, "%s exceeds %d bytes", prop, maxBytes)
	}
	if requireNonEmpty && t.low == 0 {
		fail(spec.ErrType, sp, "expected nonempty %s", prop)
	}
	if checkBlank {
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			fail(spec.ErrType, sp, "blank accessible %s", prop)
		}
	}
	return 6 * t.high
}

func (p *compiler) checkLiteralChoice(prop string, v any, t *typ, sp spec.Span, allowed ...string) string {
	s, ok := v.(string)
	if !ok || (t.kind != "ascii" && t.kind != "utf8") {
		fail(spec.ErrType, sp, "%s must be a literal string", prop)
	}
	for _, a := range allowed {
		if s == a {
			return s
		}
	}
	fail(spec.ErrType, sp, "unsupported %s %q", prop, s)
	return ""
}

func (p *compiler) checkSvgNumProp(prop string, v any, t *typ, re *regexp.Regexp, sp spec.Span) int {
	switch t.kind {
	case "range":
		return t.size
	case "ascii":
		if t.low < 1 || t.high > 16 {
			fail(spec.ErrBudget, sp, "%s string exceeds 16 bytes", prop)
		}
		if s, ok := v.(string); ok && !re.MatchString(s) {
			fail(spec.ErrType, sp, "invalid numeric %s %q", prop, s)
		}
		return t.high + 2
	default:
		fail(spec.ErrType, sp, "%s requires range or numeric ASCII", prop)
		return 0
	}
}

func (p *compiler) checkSvgPaintProp(prop string, v any, t *typ, sp spec.Span) int {
	if t.kind != "ascii" || t.low < 1 || t.high > 64 {
		fail(spec.ErrType, sp, "%s requires nonempty ASCII up to 64 bytes", prop)
	}
	if s, ok := v.(string); ok && !svgPaintRe.MatchString(s) {
		fail(spec.ErrType, sp, "invalid SVG %s value", prop)
	}
	return 6 * t.high
}

func isSvgElementKind(kind string) bool {
	switch kind {
	case "svg_rect", "svg_circle", "svg_line", "svg_path", "svg_text", "svg_g":
		return true
	}
	return false
}

func checkValueTypeFit(domType, targetType *typ, sp spec.Span, field string) {
	if targetType.kind == "enum" {
		if domType != targetType {
			fail(spec.ErrType, sp, "value binding does not match enum field %s", field)
		}
		return
	}
	if (targetType.kind != domType.kind && !(targetType.kind == "utf8" && domType.kind == "ascii")) ||
		domType.low < targetType.low || domType.high > targetType.high {
		fail(spec.ErrType, sp, "value binding does not fit field %s", field)
	}
}

func (p *compiler) element(env scope, depth, keyBytes int, parentKind string) ([]any, work) {
	tok := p.cur()
	kind := p.ident(false)
	v3 := p.plan.Profile == ProfileV3

	if v3 {
		switch parentKind {
		case "table":
			if kind != "thead" && kind != "tbody" {
				fail(spec.ErrType, tok.Span, "table may only contain thead or tbody, got %s", kind)
			}
		case "thead", "tbody":
			if kind != "tr" {
				fail(spec.ErrType, tok.Span, "%s may only contain tr, got %s", parentKind, kind)
			}
		case "tr":
			if kind != "th" && kind != "td" {
				fail(spec.ErrType, tok.Span, "tr may only contain th or td, got %s", kind)
			}
		case "svg", "svg_g":
			if !isSvgElementKind(kind) {
				fail(spec.ErrType, tok.Span, "%s may only contain svg_* elements, got %s", parentKind, kind)
			}
		}
		if parentKind != "*" {
			if (kind == "thead" || kind == "tbody") && parentKind != "table" {
				fail(spec.ErrType, tok.Span, "%s may only appear inside table", kind)
			}
			if kind == "tr" && parentKind != "thead" && parentKind != "tbody" {
				fail(spec.ErrType, tok.Span, "tr may only appear inside thead or tbody")
			}
			if (kind == "th" || kind == "td") && parentKind != "tr" {
				fail(spec.ErrType, tok.Span, "%s may only appear inside tr", kind)
			}
			if isSvgElementKind(kind) && parentKind != "svg" && parentKind != "svg_g" {
				fail(spec.ErrType, tok.Span, "%s may only appear inside svg or svg_g", kind)
			}
		}
	}

	tag := kind
	attrs := map[string]any{}
	children := []any{}
	var pendingActions []pendingAction
	w := work{Bounds: Bounds{Elements: 1, Depth: 1, Steps: 1}, minRoots: 1, maxRoots: 1}
	if isSvgElementKind(kind) {
		w.SvgChildren = 1
	}

	allowed := map[string]bool{"class": true, "label": true}
	hasBody := false
	childParent := ""

	switch kind {
	case "group":
		tag = "div"
		attrs["role"] = "group"
		hasBody = true
	case "progress":
		allowed["value"] = true
		allowed["max"] = true
	case "button":
		attrs["type"] = "button"
		for _, k := range []string{"title", "text", "pressed", "disabled", "activate"} {
			allowed[k] = true
		}
		if v3 {
			allowed["expanded"] = true
		}
	case "image":
		tag = "span"
		attrs["role"] = "img"
		allowed["title"] = true
	case "text":
		tag = "span"
		allowed["value"] = true
		delete(allowed, "label")
	case "landmark":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		allowed["role"] = true
		hasBody = true
	case "heading":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["level"] = true
		allowed["value"] = true
	case "pre", "code":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["value"] = true
	case "status":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		tag = "div"
		attrs["role"] = "status"
		delete(allowed, "label")
		allowed["live"] = true
		allowed["atomic"] = true
		allowed["value"] = true
	case "disclosure":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		tag = "details"
		allowed["open"] = true
		allowed["summary"] = true
		allowed["toggle"] = true
		hasBody = true
	case "link":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		tag = "a"
		for _, k := range []string{"route", "params", "text", "title", "current", "external", "activate"} {
			allowed[k] = true
		}
	case "form":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		allowed["submit"] = true
		hasBody = true
	case "label":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["for_key"] = true
		allowed["text"] = true
	case "input":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		for _, k := range []string{"kind", "value", "placeholder", "min", "max", "step", "disabled", "input", "change", "submit"} {
			allowed[k] = true
		}
	case "select":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		for _, k := range []string{"value", "options", "disabled", "change"} {
			allowed[k] = true
		}
	case "checkbox":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		for _, k := range []string{"checked", "disabled", "change"} {
			allowed[k] = true
		}
	case "table":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		hasBody = true
		childParent = "table"
	case "thead", "tbody":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		hasBody = true
		childParent = kind
	case "tr":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["activate"] = true
		hasBody = true
		childParent = "tr"
	case "th":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"scope", "text", "sort", "activate"} {
			allowed[k] = true
		}
	case "td":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["colspan"] = true
		allowed["text"] = true
		hasBody = true
		childParent = "td"
	case "dialog":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		for _, k := range []string{"open", "modal", "dismiss"} {
			allowed[k] = true
		}
		hasBody = true
	case "svg":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		for _, k := range []string{"width", "height", "viewBox", "preserveAspectRatio", "hidden", "fill", "stroke", "strokeWidth", "opacity", "strokeLinecap", "strokeLinejoin"} {
			allowed[k] = true
		}
		hasBody = true
		childParent = "svg"
	case "svg_rect":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"x", "y", "width", "height", "rx", "ry", "fill", "stroke", "strokeWidth", "opacity"} {
			allowed[k] = true
		}
	case "svg_circle":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"cx", "cy", "r", "fill", "stroke", "strokeWidth", "opacity"} {
			allowed[k] = true
		}
	case "svg_line":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"x1", "y1", "x2", "y2", "stroke", "strokeWidth", "opacity", "strokeLinecap"} {
			allowed[k] = true
		}
	case "svg_path":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"d", "fill", "stroke", "strokeWidth", "opacity", "strokeLinecap", "strokeLinejoin"} {
			allowed[k] = true
		}
	case "svg_text":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"x", "y", "textAnchor", "fontSize", "fill", "opacity", "value"} {
			allowed[k] = true
		}
	case "svg_g":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		for _, k := range []string{"fill", "stroke", "strokeWidth", "opacity", "transform"} {
			allowed[k] = true
		}
		hasBody = true
		childParent = "svg_g"
	case "slot":
		if !v3 {
			fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
		}
		delete(allowed, "label")
		allowed["name"] = true
		allowed["param"] = true
	default:
		fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
	}

	// Opening and closing tags including the optional fixed role/type.
	w.HTMLBytes = 2*len(tag) + 5 + len(attrs)*16
	p.expect("(")
	p.skip()
	seen := map[string]bool{}
	maxProgress, maxValue := 0, 0

	var (
		landmarkRole             string
		headingLevel             int
		inputKind                string
		inputValueType           *typ
		inputValueSpan           spec.Span
		inputMinLit, inputMaxLit *int
		inputMinType             *typ
		inputMaxType             *typ
		inputMinSpan             spec.Span
		inputMaxSpan             spec.Span
		inputStepSpan            spec.Span
		inputPlaceholderSpan     spec.Span
		selectOptionsType        *typ
		selectOptionsSpan        spec.Span
		selectValueType          *typ
		selectValueSpan          spec.Span
		selectValueRaw           any
		linkTextType             *typ
		linkTextSpan             spec.Span
		svgHiddenLiteral         *bool
		slotNameVal              any
		optionWindowHigh         int
		optionRowBytes           int
	)

	for p.cur().Kind != spec.TokRParen {
		pt := p.cur()
		prop := p.ident(false)
		if !allowed[prop] || seen[prop] {
			fail(spec.ErrType, pt.Span, "duplicate or unsupported %s property %s", kind, prop)
		}
		seen[prop] = true
		p.expect("=")
		key := prop
		var value any
		var width int
		switch prop {
		case "class":
			v, n, steps := p.classes(env)
			value, width = v, n
			w.Steps += steps
		case "activate":
			pa := p.parseAction(env, prop, "activate", false)
			pendingActions = append(pendingActions, pa)
			key = "data-fari-slot"
			width = 2
		case "input", "change", "submit":
			pa := p.parseAction(env, prop, prop, kind == "input" || kind == "select" || kind == "checkbox")
			pendingActions = append(pendingActions, pa)
			key = ""
			width = 2
		case "dismiss":
			pa := p.parseAction(env, prop, "dismiss", false)
			pendingActions = append(pendingActions, pa)
			key = ""
			width = 2
		case "toggle":
			pa := p.parseAction(env, prop, "activate", true)
			pendingActions = append(pendingActions, pa)
			key = ""
			width = 2
		case "options":
			w.Steps++
			if p.cur().Kind == spec.TokIdentUpper {
				opTok := p.cur()
				opName := p.ident(true)
				ot := p.named(opName, opTok.Span, 0)
				if ot.kind != "enum" {
					fail(spec.ErrType, opTok.Span, "select options must be a Window or enum")
				}
				selectOptionsType = ot
				selectOptionsSpan = opTok.Span
				value = []any{"enum_options", opName}
				width = len(ot.cases) * 24
			} else {
				opSpan := p.cur().Span
				r := p.path(env)
				selectOptionsType = r.t
				selectOptionsSpan = opSpan
				if r.t.kind == "enum" {
					value = []any{"enum_options", r.t.wire}
					width = len(r.t.cases) * 24
				} else if r.t.kind == "window" {
					el := r.t.elem
					if el.kind != "record" {
						fail(spec.ErrType, opSpan, "select Window options element must be a record")
					}
					vf, hasV := el.fields["value"]
					lf, hasL := el.fields["label"]
					if !hasV || !hasL || (vf.kind != "ascii" && vf.kind != "utf8") || (lf.kind != "ascii" && lf.kind != "utf8") {
						fail(spec.ErrType, opSpan, "select option record requires text value and label fields")
					}
					if vf.high > p.limits.MaxLabel || lf.high > p.limits.MaxLabel {
						fail(spec.ErrBudget, opSpan, "select option text exceeds %d bytes", p.limits.MaxLabel)
					}
					if df, hasD := el.fields["disabled"]; hasD && df.kind != "bool" {
						fail(spec.ErrType, opSpan, "select option disabled field must be Bool")
					}
					value = []any{"get", r.path}
					optionWindowHigh = r.t.high
					optionRowBytes = 24 + 6*(vf.high+lf.high)
					width = optionWindowHigh * optionRowBytes
				} else {
					fail(spec.ErrType, opSpan, "select options must be a Window or enum")
				}
			}
		case "params":
			w.Steps++
			if p.cur().Kind == spec.TokString || p.cur().Kind == spec.TokInt || p.cur().Kind == spec.TokTrue || p.cur().Kind == spec.TokFalse {
				v, t := p.scalar(env)
				value = v
				width = sat(t.size)
			} else {
				r := p.path(env)
				value = []any{"get", r.path}
				width = sat(r.t.size)
			}
		default:
			var v any
			var t *typ
			if kind == "select" && prop == "value" && p.cur().Kind == spec.TokIdentUpper {
				eName := p.ident(true)
				v = eName
				t = &typ{kind: "enum_lit", wire: eName, size: len(eName) + 2}
			} else if kind == "link" && prop == "route" && p.cur().Kind == spec.TokIdentUpper {
				rTok := p.cur()
				rName := p.ident(true)
				foundEnum := false
				for defName, decl := range p.defs {
					if cd, ok := decl.(*spec.ChoiceDecl); ok {
						for _, vr := range cd.Variants {
							if vr.Name == rName && len(vr.Payload) == 0 {
								_ = p.named(defName, rTok.Span, 0)
								foundEnum = true
								break
							}
						}
					}
					if foundEnum {
						break
					}
				}
				if !foundEnum {
					fail(spec.ErrType, rTok.Span, "unknown route enum constructor %s", rName)
				}
				v = rName
				t = &typ{kind: "ascii", low: len(rName), high: len(rName), size: len(rName) + 2}
			} else {
				v, t = p.scalar(env)
			}
			value = v
			w.Steps++
			switch {
			case prop == "pressed" || prop == "disabled" || prop == "expanded" || prop == "atomic" || prop == "open" || prop == "modal" || prop == "current" || prop == "external" || prop == "checked" || prop == "hidden":
				if t.kind != "bool" {
					fail(spec.ErrType, pt.Span, "%s requires Bool", prop)
				}
				switch prop {
				case "pressed":
					key = "aria-pressed"
				case "expanded":
					key = "aria-expanded"
				case "atomic":
					key = "aria-atomic"
				case "current":
					key = "aria-current"
				case "hidden":
					if bLit, ok := v.(bool); ok {
						svgHiddenLiteral = &bLit
					}
				}
				width = 5
			case prop == "max" && kind == "progress":
				if t.kind != "range" {
					fail(spec.ErrType, pt.Span, "progress requires a range")
				}
				n, isLiteral := v.(int)
				if !isLiteral || n == 0 {
					fail(spec.ErrType, pt.Span, "progress max must be a positive integer literal")
				}
				maxProgress = n
				width = t.size
			case prop == "value" && kind == "progress":
				if t.kind != "range" {
					fail(spec.ErrType, pt.Span, "progress requires a range")
				}
				maxValue = t.high
				width = t.size
			case kind == "heading" && prop == "level":
				n, isLiteral := v.(int)
				if !isLiteral || t.kind != "range" || n < 1 || n > 6 {
					fail(spec.ErrBound, pt.Span, "heading level must be an integer literal 1..6")
				}
				headingLevel = n
				tag = "h" + strconv.Itoa(n)
				key = ""
			case kind == "landmark" && prop == "role":
				landmarkRole = p.checkLiteralChoice("role", v, t, pt.Span, "main", "nav", "header", "footer", "section", "article", "aside", "region", "search")
				if landmarkRole == "region" {
					tag = "section"
					attrs["role"] = "region"
				} else {
					tag = landmarkRole
				}
				key = ""
			case kind == "status" && prop == "live":
				live := p.checkLiteralChoice("live", v, t, pt.Span, "polite", "assertive")
				key = "aria-live"
				value = live
				width = len(live) + 4
			case kind == "input" && prop == "kind":
				inputKind = p.checkLiteralChoice("kind", v, t, pt.Span, "search", "text", "date", "range")
				key = "type"
				value = inputKind
				width = len(inputKind) + 4
			case kind == "input" && prop == "value":
				inputValueType = t
				inputValueSpan = pt.Span
				width = t.size
			case kind == "input" && (prop == "min" || prop == "max" || prop == "step"):
				if t.kind == "range" {
					if n, isLit := v.(int); isLit {
						switch prop {
						case "min":
							inputMinLit = &n
						case "max":
							inputMaxLit = &n
						case "step":
							if n == 0 {
								fail(spec.ErrBound, pt.Span, "input step must be positive")
							}
						}
					}
					width = t.size
				} else if (prop == "min" || prop == "max") && t.kind == "ascii" {
					if t.high > 10 {
						fail(spec.ErrBudget, pt.Span, "date %s exceeds 10 bytes", prop)
					}
					width = 6 * t.high
				} else {
					fail(spec.ErrType, pt.Span, "invalid type for input %s", prop)
				}
				switch prop {
				case "min":
					inputMinType = t
					inputMinSpan = pt.Span
				case "max":
					inputMaxType = t
					inputMaxSpan = pt.Span
				case "step":
					inputStepSpan = pt.Span
				}
			case kind == "input" && prop == "placeholder":
				inputPlaceholderSpan = pt.Span
				width = p.checkTextProp("placeholder", v, t, p.limits.MaxLabel, pt.Span, false, false)
			case kind == "select" && prop == "value":
				selectValueType = t
				selectValueSpan = pt.Span
				selectValueRaw = v
				width = t.size
			case kind == "link" && prop == "route":
				if t.kind == "enum" {
					for vName := range t.cases {
						if len(vName) > 64 || !routeToken.MatchString(vName) {
							fail(spec.ErrType, pt.Span, "invalid link route variant %q", vName)
						}
					}
					width = 64
				} else if t.kind == "ascii" {
					if t.low < 1 || t.high > 64 {
						fail(spec.ErrBudget, pt.Span, "route must be 1..64 ASCII bytes")
					}
					if s, ok := v.(string); ok && !routeToken.MatchString(s) {
						fail(spec.ErrType, pt.Span, "invalid link route %q", s)
					}
					width = 6 * t.high
				} else {
					fail(spec.ErrType, pt.Span, "link route requires Ascii or enum")
				}
			case kind == "label" && prop == "for_key":
				if t.kind != "ascii" || t.low < 1 || t.high > 64 {
					fail(spec.ErrType, pt.Span, "for_key requires nonempty ASCII up to 64 bytes")
				}
				key = "for"
				width = 6 * t.high
			case kind == "th" && prop == "scope":
				sc := p.checkLiteralChoice("scope", v, t, pt.Span, "col", "row")
				value = sc
				width = len(sc) + 4
			case kind == "th" && prop == "sort":
				if t.kind == "enum" {
					for vName := range t.cases {
						switch strings.ToLower(vName) {
						case "none", "ascending", "descending":
						default:
							fail(spec.ErrType, pt.Span, "unsupported sort enum variant %q", vName)
						}
					}
					width = 16
				} else if t.kind == "ascii" {
					if s, ok := v.(string); ok {
						p.checkLiteralChoice("sort", s, t, pt.Span, "none", "ascending", "descending")
					}
					width = 6 * min(t.high, 16)
				} else {
					fail(spec.ErrType, pt.Span, "th sort requires none|ascending|descending")
				}
			case kind == "td" && prop == "colspan":
				if t.kind != "range" || t.low < 1 || t.high > 64 {
					fail(spec.ErrBound, pt.Span, "td colspan must be in 1..64")
				}
				width = t.size
			case kind == "svg" && (prop == "width" || prop == "height"):
				if t.kind != "range" || t.low < 1 {
					fail(spec.ErrBound, pt.Span, "svg %s must be a positive integer", prop)
				}
				width = t.size
			case kind == "svg" && prop == "viewBox":
				if t.kind != "ascii" || t.low < 1 || t.high > 64 {
					fail(spec.ErrType, pt.Span, "svg viewBox requires nonempty ASCII up to 64 bytes")
				}
				if s, ok := v.(string); ok && !svgViewBoxRe.MatchString(strings.TrimSpace(s)) {
					fail(spec.ErrType, pt.Span, "invalid svg viewBox %q", s)
				}
				width = 6 * t.high
			case kind == "svg" && prop == "preserveAspectRatio":
				if t.kind != "ascii" || t.low < 1 || t.high > 64 {
					fail(spec.ErrType, pt.Span, "svg preserveAspectRatio requires nonempty ASCII up to 64 bytes")
				}
				if s, ok := v.(string); ok && !svgPARRe.MatchString(strings.TrimSpace(s)) {
					fail(spec.ErrType, pt.Span, "invalid svg preserveAspectRatio %q", s)
				}
				width = 6 * t.high
			case strings.HasPrefix(kind, "svg") && (prop == "x" || prop == "y" || prop == "x1" || prop == "y1" || prop == "x2" || prop == "y2" || prop == "cx" || prop == "cy"):
				width = p.checkSvgNumProp(prop, v, t, svgNumRe, pt.Span)
			case strings.HasPrefix(kind, "svg") && (prop == "r" || prop == "rx" || prop == "ry" || prop == "width" || prop == "height" || prop == "strokeWidth" || prop == "fontSize"):
				width = p.checkSvgNumProp(prop, v, t, svgNonNegNumRe, pt.Span)
			case strings.HasPrefix(kind, "svg") && prop == "opacity":
				width = p.checkSvgNumProp(prop, v, t, svgOpacityRe, pt.Span)
			case strings.HasPrefix(kind, "svg") && (prop == "fill" || prop == "stroke"):
				width = p.checkSvgPaintProp(prop, v, t, pt.Span)
			case strings.HasPrefix(kind, "svg") && prop == "strokeLinecap":
				value = p.checkLiteralChoice(prop, v, t, pt.Span, "butt", "round", "square")
				width = 10
			case strings.HasPrefix(kind, "svg") && prop == "strokeLinejoin":
				value = p.checkLiteralChoice(prop, v, t, pt.Span, "miter", "round", "bevel")
				width = 10
			case kind == "svg_path" && prop == "d":
				if t.kind != "ascii" || t.low < 1 || t.high > 1024 {
					fail(spec.ErrBudget, pt.Span, "svg_path d requires nonempty ASCII up to 1024 bytes")
				}
				if s, ok := v.(string); ok && !svgPathRe.MatchString(s) {
					fail(spec.ErrType, pt.Span, "invalid svg_path d command string")
				}
				width = 6 * t.high
			case kind == "svg_text" && prop == "textAnchor":
				value = p.checkLiteralChoice(prop, v, t, pt.Span, "start", "middle", "end")
				width = 10
			case kind == "svg_g" && prop == "transform":
				if t.kind != "ascii" || t.low < 1 || t.high > p.limits.MaxLabel {
					fail(spec.ErrType, pt.Span, "svg_g transform requires nonempty ASCII up to %d bytes", p.limits.MaxLabel)
				}
				if s, ok := v.(string); ok && !svgTransformRe.MatchString(strings.TrimSpace(s)) {
					fail(spec.ErrType, pt.Span, "invalid svg_g transform")
				}
				width = 6 * t.high
			case kind == "slot" && prop == "name":
				if t.kind != "ascii" || t.low < 1 || t.high > 64 {
					fail(spec.ErrType, pt.Span, "slot name requires nonempty ASCII up to 64 bytes")
				}
				if s, ok := v.(string); ok && !slotToken.MatchString(s) {
					fail(spec.ErrType, pt.Span, "invalid slot name %q", s)
				}
				slotNameVal = v
				key = ""
				width = 6 * t.high
			case kind == "slot" && prop == "param":
				if t.kind != "ascii" || t.low < 1 || t.high > 96 {
					fail(spec.ErrType, pt.Span, "slot param requires nonempty ASCII up to 96 bytes")
				}
				width = 6 * t.high
			default:
				maxTxt := p.limits.MaxLabel
				if v3 && (kind == "text" || kind == "pre" || kind == "code") && prop == "value" {
					maxTxt = p.limits.MaxText
				}
				requireNonEmpty := prop == "label" || (kind == "disclosure" && prop == "summary")
				checkBlank := prop == "label" || (kind == "disclosure" && prop == "summary")
				width = p.checkTextProp(prop, v, t, maxTxt, pt.Span, requireNonEmpty, checkBlank)
				if prop == "label" {
					key = "aria-label"
				}
				if prop == "text" || (prop == "value" && (kind == "text" || kind == "heading" || kind == "pre" || kind == "code" || kind == "status" || kind == "svg_text")) {
					if depth+1 >= p.limits.MaxDepth {
						fail(spec.ErrBudget, pt.Span, "text exceeds plan depth %d", p.limits.MaxDepth)
					}
					if kind == "link" && prop == "text" {
						linkTextType = t
						linkTextSpan = pt.Span
					}
					key = ""
					w.TextNodes++
					children = append(children, []any{"text", v})
				}
				if kind == "disclosure" && prop == "summary" {
					w.TextNodes++
				}
			}
		}
		if key != "" {
			w.HTMLBytes += len(key) + 4
			if prop != "activate" {
				attrs[key] = value
			}
		}
		w.HTMLBytes = sat(w.HTMLBytes + width)
		p.skip()
		if !p.take(",") {
			break
		}
		p.skip()
		if p.cur().Kind == spec.TokRParen {
			fail(spec.ErrSyntax, p.cur().Span, "expected property after comma")
		}
	}
	p.expect(")")

	// Required properties and cross-property validation.
	switch kind {
	case "group", "progress", "button", "image", "form", "table", "checkbox":
		if !seen["label"] {
			fail(spec.ErrType, tok.Span, "%s requires a label", kind)
		}
	case "disclosure":
		if !seen["label"] || !seen["open"] || !seen["summary"] || !seen["toggle"] {
			fail(spec.ErrType, tok.Span, "disclosure requires open, label, summary, and toggle")
		}
	case "dialog":
		if !seen["label"] || !seen["open"] || !seen["modal"] || !seen["dismiss"] {
			fail(spec.ErrType, tok.Span, "dialog requires open, modal, label, and dismiss")
		}
	case "landmark":
		if landmarkRole == "" {
			fail(spec.ErrType, tok.Span, "landmark requires role")
		}
	case "heading":
		if headingLevel == 0 || !seen["value"] {
			fail(spec.ErrType, tok.Span, "heading requires level and value")
		}
	case "text", "pre", "code":
		if !seen["value"] {
			fail(spec.ErrType, tok.Span, "%s requires a value", kind)
		}
	case "status":
		if !seen["live"] || !seen["value"] {
			fail(spec.ErrType, tok.Span, "status requires live and value")
		}
	case "link":
		if !seen["route"] || !seen["text"] {
			fail(spec.ErrType, tok.Span, "link requires route and text")
		}
		if !seen["label"] && linkTextType != nil && linkTextType.low == 0 {
			fail(spec.ErrType, linkTextSpan, "link requires nonempty text or label")
		}
	case "label":
		if !seen["for_key"] || !seen["text"] {
			fail(spec.ErrType, tok.Span, "label requires for_key and text")
		}
	case "th":
		if !seen["scope"] || !seen["text"] {
			fail(spec.ErrType, tok.Span, "th requires scope and text")
		}
	case "svg":
		if !seen["viewBox"] {
			fail(spec.ErrType, tok.Span, "svg requires viewBox")
		}
		isHidden := svgHiddenLiteral != nil && *svgHiddenLiteral
		if !isHidden && !seen["label"] {
			fail(spec.ErrType, tok.Span, "svg requires label unless hidden=true")
		}
	case "svg_rect":
		if !seen["x"] || !seen["y"] || !seen["width"] || !seen["height"] {
			fail(spec.ErrType, tok.Span, "svg_rect requires x, y, width, and height")
		}
	case "svg_circle":
		if !seen["cx"] || !seen["cy"] || !seen["r"] {
			fail(spec.ErrType, tok.Span, "svg_circle requires cx, cy, and r")
		}
	case "svg_line":
		if !seen["x1"] || !seen["y1"] || !seen["x2"] || !seen["y2"] {
			fail(spec.ErrType, tok.Span, "svg_line requires x1, y1, x2, and y2")
		}
	case "svg_path":
		if !seen["d"] {
			fail(spec.ErrType, tok.Span, "svg_path requires d")
		}
	case "svg_text":
		if !seen["x"] || !seen["y"] || !seen["value"] {
			fail(spec.ErrType, tok.Span, "svg_text requires x, y, and value")
		}
	case "slot":
		if !seen["name"] {
			fail(spec.ErrType, tok.Span, "slot requires name")
		}
	}

	if kind == "button" && !seen["activate"] {
		fail(spec.ErrType, tok.Span, "button requires activate")
	}
	if kind == "progress" && (!seen["value"] || !seen["max"] || maxValue > maxProgress) {
		fail(spec.ErrBound, tok.Span, "progress value must be bounded by max")
	}
	if kind == "form" && !seen["submit"] {
		fail(spec.ErrType, tok.Span, "form requires submit")
	}
	if kind == "checkbox" && (!seen["checked"] || !seen["change"]) {
		fail(spec.ErrType, tok.Span, "checkbox requires checked and change")
	}
	if kind == "input" {
		if !seen["kind"] || !seen["label"] || !seen["value"] {
			fail(spec.ErrType, tok.Span, "input requires kind, label, and value")
		}
		switch inputKind {
		case "range":
			if seen["placeholder"] {
				fail(spec.ErrType, inputPlaceholderSpan, "range input does not accept placeholder")
			}
			if inputValueType.kind != "range" {
				fail(spec.ErrType, inputValueSpan, "range input requires a Range value")
			}
			if seen["min"] && inputMinType.kind != "range" {
				fail(spec.ErrType, inputMinSpan, "range min must be integer")
			}
			if seen["max"] && inputMaxType.kind != "range" {
				fail(spec.ErrType, inputMaxSpan, "range max must be integer")
			}
			if inputMinLit != nil && inputMaxLit != nil && *inputMinLit > *inputMaxLit {
				fail(spec.ErrBound, inputMinSpan, "input min exceeds max")
			}
			if inputMinLit != nil && inputValueType.low < *inputMinLit {
				fail(spec.ErrBound, inputValueSpan, "input value lower bound %d below min %d", inputValueType.low, *inputMinLit)
			}
			if inputMaxLit != nil && inputValueType.high > *inputMaxLit {
				fail(spec.ErrBound, inputValueSpan, "input value upper bound %d exceeds max %d", inputValueType.high, *inputMaxLit)
			}
		case "date":
			if inputValueType.kind != "ascii" || inputValueType.high > 10 {
				fail(spec.ErrType, inputValueSpan, "date input requires Ascii up to 10 bytes")
			}
			if seen["step"] {
				fail(spec.ErrType, inputStepSpan, "date input does not support step")
			}
			if seen["min"] && inputMinType.kind != "ascii" {
				fail(spec.ErrType, inputMinSpan, "date min must be Ascii")
			}
			if seen["max"] && inputMaxType.kind != "ascii" {
				fail(spec.ErrType, inputMaxSpan, "date max must be Ascii")
			}
		case "search", "text":
			if inputValueType.kind != "ascii" && inputValueType.kind != "utf8" {
				fail(spec.ErrType, inputValueSpan, "%s input requires text value", inputKind)
			}
			if inputValueType.high > p.limits.MaxLabel {
				fail(spec.ErrBudget, inputValueSpan, "input value exceeds %d bytes", p.limits.MaxLabel)
			}
			if seen["min"] || seen["max"] || seen["step"] {
				fail(spec.ErrType, tok.Span, "%s input does not support min/max/step", inputKind)
			}
		}
	}
	if kind == "select" {
		if !seen["label"] || !seen["value"] || !seen["options"] || !seen["change"] {
			fail(spec.ErrType, tok.Span, "select requires label, value, options, and change")
		}
		if selectOptionsType.kind == "enum" {
			if selectValueType.kind == "enum_lit" {
				tagStr := selectValueRaw.(string)
				if _, ok := selectOptionsType.cases[tagStr]; !ok {
					fail(spec.ErrType, selectValueSpan, "unknown select option %s", tagStr)
				}
				selectValueType = selectOptionsType
			} else if selectValueType != selectOptionsType {
				fail(spec.ErrType, selectValueSpan, "select value must match enum options type")
			}
		} else {
			if selectValueType.kind != "ascii" && selectValueType.kind != "utf8" {
				fail(spec.ErrType, selectValueSpan, "select value must be text for Window options")
			}
			if selectValueType.high > p.limits.MaxLabel {
				fail(spec.ErrBudget, selectValueSpan, "select value exceeds %d bytes", p.limits.MaxLabel)
			}
		}
		if optionWindowHigh > 0 {
			w.Steps += optionWindowHigh
			w.HTMLBytes = sat(w.HTMLBytes + optionWindowHigh*optionRowBytes)
		}
		_ = selectOptionsSpan
	}

	// Validate pending actions and value sentinels.
	var actions [][]any
	for _, pa := range pendingActions {
		if pa.hasValue {
			var domValType *typ
			var domValExpr any
			switch kind {
			case "checkbox":
				domValType = boolean
				domValExpr = attrs["checked"]
			case "disclosure":
				domValType = boolean
				domValExpr = attrs["open"]
				pa.event = "change"
			case "input":
				domValType = inputValueType
				domValExpr = attrs["value"]
				if inputKind == "range" {
					if inputMinLit != nil && *inputMinLit < pa.targetType.low {
						fail(spec.ErrBound, pa.valueSpan, "input min %d below intent field lower bound %d", *inputMinLit, pa.targetType.low)
					}
					if inputMaxLit != nil && *inputMaxLit > pa.targetType.high {
						fail(spec.ErrBound, pa.valueSpan, "input max %d exceeds intent field upper bound %d", *inputMaxLit, pa.targetType.high)
					}
				}
			case "select":
				domValType = selectValueType
				domValExpr = attrs["value"]
			default:
				fail(spec.ErrType, pa.valueSpan, "element %s does not support value event sentinel", kind)
			}
			checkValueTypeFit(domValType, pa.targetType, pa.valueSpan, pa.valueField)
			pa.fields[pa.valueField] = []any{"value", domValExpr}
		}

		var actTuple []any
		if !v3 || (pa.event == "activate" && !pa.hasValue) {
			actTuple = []any{pa.intentName, pa.fields}
		} else if !pa.hasValue {
			actTuple = []any{pa.intentName, pa.fields, pa.event}
		} else {
			actTuple = []any{pa.intentName, pa.fields, pa.event, pa.valueField}
		}
		actions = append(actions, actTuple)
		w.Actions++
		if !v3 {
			w.BindingBytes = sat(w.BindingBytes + 40 + max(keyBytes, 16) + p.types[p.plan.Intent].size)
		} else {
			w.BindingBytes = sat(w.BindingBytes + 48 + max(keyBytes+4, 16) + p.types[p.plan.Intent].size)
		}
		w.Steps += pa.steps
		w.EventMask |= eventMaskBit(pa.event)
	}

	if hasBody {
		p.newline()
		allowEmpty := kind == "td" && seen["text"]
		body, b := p.blockOpt(env, depth+1, keyBytes, childParent, allowEmpty)
		p.expect("end")
		if kind == "td" && len(children) > 0 && len(body) > 0 {
			children = append(children, body...)
		} else if len(body) > 0 {
			children = body
		}
		if kind == "svg" {
			if b.SvgChildren > p.limits.MaxSvgChildren {
				fail(spec.ErrBudget, tok.Span, "svg children bound %d exceeds %d", b.SvgChildren, p.limits.MaxSvgChildren)
			}
		}
		w = w.sum(b)
		if kind == "svg" {
			w.SvgChildren = 0
		}
		w.minRoots, w.maxRoots = 1, 1
		w.Depth = b.Depth + 1
	}

	if kind == "slot" {
		return []any{"slot", slotNameVal, attrs}, w
	}

	node := []any{"el", tag, attrs, children}
	for _, a := range actions {
		node = append(node, a)
	}
	return node, w
}
