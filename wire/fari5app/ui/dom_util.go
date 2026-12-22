package ui

import (
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

var allowedTags = map[string]bool{
	// Semantic HTML5 containers & text
	"main": true, "header": true, "footer": true, "nav": true, "section": true,
	"article": true, "aside": true, "div": true, "span": true, "p": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"a": true, "button": true, "label": true, "small": true, "strong": true,
	"em": true, "code": true, "pre": true, "time": true, "output": true,
	"progress": true, "meter": true, "details": true, "summary": true,
	"table": true, "caption": true, "thead": true, "tbody": true, "tfoot": true,
	"tr": true, "th": true, "td": true, "dialog": true, "form": true,
	"fieldset": true, "legend": true, "input": true, "textarea": true,
	"select": true, "option": true, "canvas": true,
	// Safe SVG elements (explicitly excluding script, foreignObject, animate, use)
	"svg": true, "g": true, "rect": true, "circle": true, "ellipse": true,
	"line": true, "polyline": true, "polygon": true, "path": true,
	"text": true, "tspan": true, "title": true, "desc": true,
	"defs": true, "marker": true, "linearGradient": true, "stop": true,
}

func isAllowedHTMLOrSVGTag(tag string) bool {
	return allowedTags[tag]
}

func validateAttrName(name string, span ir.Span) error {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || !domIdentRe.MatchString(name) {
		return ir.NewDiag(ir.ErrSyntax, span, "invalid HTML/SVG attribute name %q", name)
	}
	if strings.HasPrefix(lower, "on") || lower == "srcdoc" || lower == "style" || isUnsafeJSKey(lower) {
		return ir.NewDiag(ir.ErrAuth, span, "forbidden unsafe attribute %q", name)
	}
	return nil
}

func validateAttrValue(name, value string, span ir.Span) error {
	lowerName := strings.ToLower(name)
	if lowerName == "href" || lowerName == "src" || lowerName == "action" || lowerName == "xlink:href" {
		if !isSafeLocalPath(value) {
			return ir.NewDiag(ir.ErrAuth, span, "unsafe URL %q in attribute %q (only local single-slash paths allowed)", value, name)
		}
	}
	return nil
}

func sanitizeDOMID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := b.String()
	if res == "" {
		return "id"
	}
	return res
}

func indexOfString(list []string, target string) int {
	for i, s := range list {
		if s == target {
			return i
		}
	}
	return -1
}
