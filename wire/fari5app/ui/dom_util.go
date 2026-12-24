package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/uiw5"
)

func isAllowedHTMLOrSVGTag(tag string) bool {
	if len(tag) == 0 || len(tag) > 32 || !utf8.ValidString(tag) {
		return false
	}
	ok, err := uiw5.TryIsAllowedHtmlOrSvgTag(tag)
	return err == nil && ok
}

func validateAttrName(name string, span ir.Span) error {
	if len(name) == 0 || len(name) > 128 || !utf8.ValidString(name) {
		return ir.NewDiag(ir.ErrSyntax, span, "invalid HTML/SVG attribute name %q", name)
	}
	verdict, err := uiw5.TryClassifyAttrName(name)
	if err != nil {
		return ir.NewDiag(ir.ErrSyntax, span, "invalid HTML/SVG attribute name %q", name)
	}
	switch verdict.Tag {
	case "AttrOk":
		return nil
	case "AttrForbiddenUnsafe":
		return ir.NewDiag(ir.ErrAuth, span, "forbidden unsafe attribute %q", name)
	default:
		return ir.NewDiag(ir.ErrSyntax, span, "invalid HTML/SVG attribute name %q", name)
	}
}

func validateAttrValue(name, value string, span ir.Span) error {
	lowerName := strings.ToLower(name)
	if len(lowerName) > 32 || !utf8.ValidString(lowerName) {
		return nil
	}
	isURL, err := uiw5.TryIsUrlAttrName(lowerName)
	if err != nil {
		return ir.NewDiag(ir.ErrAuth, span, "unsafe URL %q in attribute %q (only local single-slash paths allowed)", value, name)
	}
	if isURL && !isSafeLocalPath(value) {
		return ir.NewDiag(ir.ErrAuth, span, "unsafe URL %q in attribute %q (only local single-slash paths allowed)", value, name)
	}
	return nil
}

func sanitizeDOMID(s string) string {
	if len(s) <= 512 && utf8.ValidString(s) {
		res, err := uiw5.TrySanitizeDomId(s)
		if err == nil && res.Ok {
			return res.Value
		}
	}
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
