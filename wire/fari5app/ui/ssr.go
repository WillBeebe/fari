package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// CompileOptions configures P5 Web UI compilation.
type CompileOptions struct {
	UIName           string
	AllowInteractive bool   // Explicit opt-in required whenever UISpec.Interactive == true
	Title            string // Optional HTML <title> override
	MountPrefix      string // Optional safe single-slash mount prefix (e.g. "/inspector")
}

// WebUIOutput contains all compiled, content-addressed artifacts for a P5 Web UI.
type WebUIOutput struct {
	ABI              string                `json:"abi"`
	UIName           string                `json:"ui_name"`
	RootComponent    string                `json:"root_component"`
	Interactive      bool                  `json:"interactive"`
	CSP              string                `json:"csp"`
	Scope            string                `json:"scope,omitempty"`
	HTML             []byte                `json:"-"`
	HTMLSHA256       string                `json:"html_sha256"`
	CSS              []byte                `json:"-"`
	CSSPath          string                `json:"css_path,omitempty"`
	CSSSHA256        string                `json:"css_sha256,omitempty"`
	ClientJS         []byte                `json:"-"`
	ClientJSPath     string                `json:"client_js_path,omitempty"`
	ClientJSSHA256   string                `json:"client_js_sha256,omitempty"`
	InitialViewModel *ViewModel            `json:"initial_view_model"`
	Admission        *caps.AdmissionReport `json:"admission"`
	Verify           *ir.VerifyResult      `json:"verify"`
	Files            map[string][]byte     `json:"-"`
}

// CompileWebUI verifies prog, enforces TargetWebUI capability admission and
// explicit interactive opt-in, compiles scoped extended stylesheets, evaluates
// initial static SSR HTML + canonical ViewModel, and (only when Interactive=true
// AND AllowInteractive=true) emits the opt-in ES2022 interactive runtime bundle.
func CompileWebUI(prog *ir.Program, opts CompileOptions) (*WebUIOutput, error) {
	if prog == nil {
		return nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "program must not be nil")
	}
	vRes, vDiags := ir.Verify(prog)
	if vDiags.HasErrors() {
		return nil, vDiags.Err()
	}
	spec, err := selectUISpec(prog, opts.UIName)
	if err != nil {
		return nil, err
	}
	projected := projectProgramForUI(prog, spec)
	adm, aDiags := caps.Admit(projected, caps.TargetWebUI)
	if aDiags.HasErrors() {
		return nil, aDiags.Err()
	}
	if opts.MountPrefix != "" && !isSafeLocalPath(opts.MountPrefix) {
		return nil, ir.NewDiag(ir.ErrAuth, spec.Span, "unsafe MountPrefix %q", opts.MountPrefix)
	}
	if spec.Interactive && !opts.AllowInteractive {
		return nil, ir.NewDiag(ir.ErrTarget, spec.Span, "UI %q requires explicit CompileOptions.AllowInteractive=true opt-in", spec.Name)
	}
	if !spec.EscapeHTML {
		return nil, ir.NewDiag(ir.ErrAuth, spec.Span, "UI %q must enable EscapeHTML=true (unescaped HTML output is forbidden)", spec.Name)
	}

	// Validate all component VNodes for security (safe tags, attrs, URLs, form fields).
	for _, c := range spec.Components {
		if err := validateVNodeSecurity(c.View); err != nil {
			return nil, err
		}
	}

	// Compile all declared scoped extended stylesheets.
	var cssBytes []byte
	var cssSHA, cssPath string
	if len(spec.Styles) > 0 {
		compiledCSS, err := CompileStyleSheets(spec.Styles)
		if err != nil {
			return nil, err
		}
		cssBytes = compiledCSS.CSS
		cssSHA = compiledCSS.SHA256
		if len(cssBytes) > 0 {
			cssPath = opts.MountPrefix + "/style." + cssSHA[:12] + ".css"
		}
	}

	// Run Go SSR engine to materialize the initial canonical ViewModel.
	eng, err := NewEngine(projected, spec.Name, opts)
	if err != nil {
		return nil, err
	}
	vm, _, err := eng.RenderViewModel()
	if err != nil {
		return nil, err
	}

	interactive := spec.Interactive && opts.AllowInteractive
	csp := StaticSSRCSP
	var clientJS []byte
	var jsSHA, jsPath string
	if interactive {
		csp = InteractiveCSP
		clientJS, err = EmitClientJS(projected, spec, cssSHA)
		if err != nil {
			return nil, err
		}
		jsSHA = sha256Hex(clientJS)
		jsPath = opts.MountPrefix + "/app." + jsSHA[:12] + ".mjs"
	}

	title := opts.Title
	if title == "" {
		if len(spec.Routes) > 0 && spec.Routes[0].Title != "" {
			title = spec.Routes[0].Title
		} else {
			title = spec.Name
		}
	}

	htmlBytes, err := RenderHTMLDocument(vm, HTMLDocumentOptions{
		Title:    title,
		CSSPath:  cssPath,
		JSPath:   jsPath,
		CSP:      csp,
		EmbedCSS: false,
	})
	if err != nil {
		return nil, err
	}

	files := map[string][]byte{
		"index.html": htmlBytes,
	}
	if len(cssBytes) > 0 {
		files[strings.TrimPrefix(cssPath, opts.MountPrefix+"/")] = cssBytes
	}
	if len(clientJS) > 0 {
		files[strings.TrimPrefix(jsPath, opts.MountPrefix+"/")] = clientJS
	}

	return &WebUIOutput{
		ABI:              ABI,
		UIName:           spec.Name,
		RootComponent:    spec.RootComponent,
		Interactive:      interactive,
		CSP:              csp,
		Scope:            vm.Scope,
		HTML:             htmlBytes,
		HTMLSHA256:       sha256Hex(htmlBytes),
		CSS:              cssBytes,
		CSSPath:          cssPath,
		CSSSHA256:        cssSHA,
		ClientJS:         clientJS,
		ClientJSPath:     jsPath,
		ClientJSSHA256:   jsSHA,
		InitialViewModel: vm,
		Admission:        adm,
		Verify:           vRes,
		Files:            files,
	}, nil
}

// HTMLDocumentOptions controls static/interactive HTML5 serialization.
type HTMLDocumentOptions struct {
	Title    string
	CSSPath  string
	JSPath   string // Must be empty when vm.Interactive == false
	CSP      string
	EmbedCSS bool
}

// RenderHTMLDocument serializes a canonical ViewModel into a complete, strictly
// escaped HTML5 document. When vm.Interactive == false, zero <script> tags or
// event handler attributes are emitted and CSP enforces script-src 'none'.
func RenderHTMLDocument(vm *ViewModel, opts HTMLDocumentOptions) ([]byte, error) {
	if vm == nil {
		return nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "ViewModel must not be nil")
	}
	if !vm.Interactive && opts.JSPath != "" {
		return nil, ir.NewDiag(ir.ErrAuth, ir.Span{}, "static SSR document forbids JSPath %q", opts.JSPath)
	}
	if opts.CSSPath != "" && !isSafeLocalPath(opts.CSSPath) {
		return nil, ir.NewDiag(ir.ErrAuth, ir.Span{}, "unsafe CSSPath %q", opts.CSSPath)
	}
	if opts.JSPath != "" && !isSafeLocalPath(opts.JSPath) {
		return nil, ir.NewDiag(ir.ErrAuth, ir.Span{}, "unsafe JSPath %q", opts.JSPath)
	}
	csp := opts.CSP
	if csp == "" {
		if vm.Interactive {
			csp = InteractiveCSP
		} else {
			csp = StaticSSRCSP
		}
	}
	if !vm.Interactive && !strings.Contains(csp, "script-src 'none'") {
		return nil, ir.NewDiag(ir.ErrAuth, ir.Span{}, "static SSR CSP must enforce script-src 'none'")
	}

	var b bytes.Buffer
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n")
	b.WriteString("  <meta charset=\"utf-8\">\n")
	b.WriteString("  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "  <meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(csp))
	fmt.Fprintf(&b, "  <title>%s</title>\n", html.EscapeString(opts.Title))
	if opts.CSSPath != "" {
		fmt.Fprintf(&b, "  <link rel=\"stylesheet\" href=\"%s\">\n", html.EscapeString(opts.CSSPath))
	}
	b.WriteString("</head>\n<body>\n")

	b.WriteString("<div id=\"fari-root\"")
	if vm.Scope != "" {
		fmt.Fprintf(&b, " data-fari-scope=\"%s\"", html.EscapeString(vm.Scope))
	}
	if vm.ReducedMotion {
		b.WriteString(" data-reduced-motion=\"true\"")
	} else {
		b.WriteString(" data-reduced-motion=\"false\"")
	}
	if vm.KeyboardNav {
		b.WriteString(" data-keyboard-nav=\"true\"")
	}
	if vm.Focus.ActiveKey != "" {
		fmt.Fprintf(&b, " data-active-focus=\"%s\"", html.EscapeString(vm.Focus.ActiveKey))
	}
	b.WriteString(">\n")

	if err := renderViewNodeHTML(&b, vm.Root, vm.Interactive, 0); err != nil {
		return nil, err
	}

	b.WriteString("\n</div>\n")
	if vm.Interactive && opts.JSPath != "" {
		fmt.Fprintf(&b, "<script type=\"module\" src=\"%s\"></script>\n", html.EscapeString(opts.JSPath))
	}
	b.WriteString("</body>\n</html>\n")

	if b.Len() > MaxHTMLOutputBytes {
		return nil, ir.NewDiag(ir.ErrLimit, ir.Span{}, "rendered HTML exceeds %d bytes", MaxHTMLOutputBytes)
	}
	return b.Bytes(), nil
}

// RenderFragmentHTML serializes a ViewNode subtree into escaped HTML5.
func RenderFragmentHTML(node *ViewNode, interactive bool) ([]byte, error) {
	var b bytes.Buffer
	if err := renderViewNodeHTML(&b, node, interactive, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func renderViewNodeHTML(b *bytes.Buffer, n *ViewNode, interactive bool, depth int) error {
	if n == nil {
		return nil
	}
	if depth > MaxDOMDepth {
		return ir.NewDiag(ir.ErrLimit, ir.Span{}, "HTML render depth exceeds %d", MaxDOMDepth)
	}
	if b.Len() > MaxHTMLOutputBytes {
		return ir.NewDiag(ir.ErrLimit, ir.Span{}, "HTML output exceeds byte limit")
	}

	switch n.Kind {
	case "text":
		b.WriteString(html.EscapeString(n.Text))
		return nil

	case "table":
		if n.Table == nil {
			return nil
		}
		b.WriteString("<table")
		writeCommonAttrs(b, n, interactive)
		b.WriteByte('>')
		if n.Table.Caption != "" {
			fmt.Fprintf(b, "<caption>%s</caption>", html.EscapeString(n.Table.Caption))
		}
		b.WriteString("<thead><tr>")
		for _, col := range n.Table.Columns {
			fmt.Fprintf(b, "<th scope=\"%s\"", html.EscapeString(col.Scope))
			if col.SortKey != "" {
				fmt.Fprintf(b, " data-sort-key=\"%s\" aria-sort=\"none\"", html.EscapeString(col.SortKey))
			}
			fmt.Fprintf(b, ">%s</th>", html.EscapeString(col.Header))
		}
		b.WriteString("</tr></thead><tbody>")
		for _, row := range n.Table.Rows {
			fmt.Fprintf(b, "<tr data-fari-key=\"%s\" tabindex=\"0\">", html.EscapeString(row.Key))
			for _, cell := range row.Cells {
				fmt.Fprintf(b, "<td data-col=\"%s\">%s</td>", html.EscapeString(cell.ColKey), html.EscapeString(cell.Text))
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</tbody></table>")
		return nil

	case "dialog":
		if n.Dialog == nil {
			return nil
		}
		titleID := n.Dialog.ID + "-title"
		fmt.Fprintf(b, "<dialog id=\"%s\" role=\"dialog\" aria-labelledby=\"%s\"", html.EscapeString(n.Dialog.ID), html.EscapeString(titleID))
		if n.Dialog.Modal {
			b.WriteString(" aria-modal=\"true\"")
		} else {
			b.WriteString(" aria-modal=\"false\"")
		}
		if n.Dialog.FocusTrap {
			b.WriteString(" data-focus-trap=\"true\"")
		}
		if n.Dialog.Open {
			b.WriteString(" open")
		}
		writeCommonAttrs(b, n, interactive)
		b.WriteByte('>')
		fmt.Fprintf(b, "<h2 id=\"%s\">%s</h2>", html.EscapeString(titleID), html.EscapeString(n.Dialog.Title))
		for _, ch := range n.Children {
			if err := renderViewNodeHTML(b, ch, interactive, depth+1); err != nil {
				return err
			}
		}
		if interactive && n.Dialog.OnCloseEvent != "" {
			fmt.Fprintf(b, "<button type=\"button\" data-fari-action=\"%s\">Close</button>", html.EscapeString(n.Dialog.OnCloseEvent))
		}
		b.WriteString("</dialog>")
		return nil

	case "form":
		if n.Form == nil {
			return nil
		}
		b.WriteString("<form")
		if interactive && n.Form.OnSubmitEvent != "" {
			fmt.Fprintf(b, " data-fari-submit=\"%s\"", html.EscapeString(n.Form.OnSubmitEvent))
		}
		writeCommonAttrs(b, n, interactive)
		b.WriteString(" novalidate>")
		for _, f := range n.Form.Fields {
			errID := f.ID + "-err"
			b.WriteString("<div class=\"form-field\">")
			fmt.Fprintf(b, "<label for=\"%s\">%s</label>", html.EscapeString(f.ID), html.EscapeString(f.Label))
			switch f.InputType {
			case "textarea":
				fmt.Fprintf(b, "<textarea id=\"%s\" name=\"%s\"", html.EscapeString(f.ID), html.EscapeString(f.Name))
				writeFieldAccessibilityAttrs(b, f, errID)
				fmt.Fprintf(b, ">%s</textarea>", html.EscapeString(f.Value))
			case "select":
				fmt.Fprintf(b, "<select id=\"%s\" name=\"%s\"", html.EscapeString(f.ID), html.EscapeString(f.Name))
				writeFieldAccessibilityAttrs(b, f, errID)
				b.WriteByte('>')
				fmt.Fprintf(b, "<option value=\"%s\" selected>%s</option>", html.EscapeString(f.Value), html.EscapeString(f.Value))
				b.WriteString("</select>")
			case "checkbox":
				fmt.Fprintf(b, "<input id=\"%s\" name=\"%s\" type=\"checkbox\"", html.EscapeString(f.ID), html.EscapeString(f.Name))
				if f.Value == "true" || f.Value == "1" || f.Value == "on" {
					b.WriteString(" checked")
				}
				writeFieldAccessibilityAttrs(b, f, errID)
				b.WriteByte('>')
			default:
				inType := f.InputType
				if inType != "text" && inType != "number" {
					inType = "text"
				}
				fmt.Fprintf(b, "<input id=\"%s\" name=\"%s\" type=\"%s\" value=\"%s\"",
					html.EscapeString(f.ID), html.EscapeString(f.Name), html.EscapeString(inType), html.EscapeString(f.Value))
				writeFieldAccessibilityAttrs(b, f, errID)
				b.WriteByte('>')
			}
			if f.Error != "" {
				fmt.Fprintf(b, "<span id=\"%s\" role=\"alert\" class=\"field-error\">%s</span>", html.EscapeString(errID), html.EscapeString(f.Error))
			}
			b.WriteString("</div>")
		}
		fmt.Fprintf(b, "<button type=\"submit\">%s</button></form>", html.EscapeString(n.Form.SubmitLabel))
		return nil

	case "virtual_list":
		if n.VirtualList == nil {
			return nil
		}
		w := n.VirtualList.Window
		fmt.Fprintf(b, "<div role=\"list\" aria-rowcount=\"%d\" data-fari-virtual=\"true\" data-start-index=\"%d\" data-end-index=\"%d\" data-total-height-px=\"%d\"",
			w.TotalItems, w.StartIndex, w.EndIndex, w.TotalHeightPX)
		writeCommonAttrs(b, n, interactive)
		b.WriteByte('>')
		fmt.Fprintf(b, "<div data-fari-spacer=\"top\" data-height-px=\"%d\" aria-hidden=\"true\"></div>", w.TopSpacerPX)
		for _, it := range n.VirtualList.Items {
			if err := renderViewNodeHTML(b, it, interactive, depth+1); err != nil {
				return err
			}
		}
		fmt.Fprintf(b, "<div data-fari-spacer=\"bottom\" data-height-px=\"%d\" aria-hidden=\"true\"></div>", w.BottomSpacerPX)
		b.WriteString("</div>")
		return nil

	case "svg":
		if n.SVG == nil {
			return nil
		}
		fmt.Fprintf(b, "<svg width=\"%d\" height=\"%d\" viewBox=\"%s\" role=\"img\"",
			n.SVG.Width, n.SVG.Height, html.EscapeString(n.SVG.ViewBox))
		writeCommonAttrs(b, n, interactive)
		b.WriteByte('>')
		if n.SVG.Graph != nil {
			b.WriteString("<g class=\"graph-edges\">")
			for _, e := range n.SVG.Graph.Edges {
				fmt.Fprintf(b, "<path data-fari-edge=\"%s\" d=\"%s\" fill=\"none\" stroke=\"#64748b\"/>",
					html.EscapeString(e.From+"->"+e.To), html.EscapeString(e.PathD))
			}
			b.WriteString("</g><g class=\"graph-nodes\">")
			for _, gn := range n.SVG.Graph.Nodes {
				fill, stroke := graphStatusColors(gn.Status, gn.Provisional)
				fmt.Fprintf(b, "<g class=\"graph-node\" data-fari-key=\"%s\" data-status=\"%s\" data-provisional=\"%t\">",
					html.EscapeString(gn.ID), html.EscapeString(gn.Status), gn.Provisional)
				fmt.Fprintf(b, "<rect x=\"%d\" y=\"%d\" width=\"%d\" height=\"%d\" rx=\"8\" fill=\"%s\" stroke=\"%s\"/>",
					gn.X, gn.Y, gn.Width, gn.Height, fill, stroke)
				fmt.Fprintf(b, "<text x=\"%d\" y=\"%d\" fill=\"#f8fafc\">%s</text>",
					gn.X+12, gn.Y+30, html.EscapeString(gn.Label))
				b.WriteString("</g>")
			}
			b.WriteString("</g>")
		}
		for _, ch := range n.Children {
			if err := renderViewNodeHTML(b, ch, interactive, depth+1); err != nil {
				return err
			}
		}
		b.WriteString("</svg>")
		return nil

	case "canvas":
		if n.Canvas == nil {
			return nil
		}
		opsJSON, _ := json.Marshal(n.Canvas.Ops)
		fmt.Fprintf(b, "<canvas width=\"%d\" height=\"%d\" role=\"img\" data-fari-canvas-ops=\"%s\"",
			n.Canvas.Width, n.Canvas.Height, html.EscapeString(string(opsJSON)))
		writeCommonAttrs(b, n, interactive)
		b.WriteString("></canvas>")
		return nil

	default:
		tag := n.Tag
		if tag == "" {
			tag = "div"
		}
		if !isAllowedHTMLOrSVGTag(tag) {
			return ir.NewDiag(ir.ErrSyntax, ir.Span{}, "disallowed HTML tag %q", tag)
		}
		fmt.Fprintf(b, "<%s", tag)
		writeCommonAttrs(b, n, interactive)
		b.WriteByte('>')
		for _, ch := range n.Children {
			if err := renderViewNodeHTML(b, ch, interactive, depth+1); err != nil {
				return err
			}
		}
		fmt.Fprintf(b, "</%s>", tag)
		return nil
	}
}

func writeFieldAccessibilityAttrs(b *bytes.Buffer, f FormFieldView, errID string) {
	if f.Required {
		b.WriteString(" required aria-required=\"true\"")
	}
	if f.Error != "" {
		fmt.Fprintf(b, " aria-invalid=\"true\" aria-describedby=\"%s\"", html.EscapeString(errID))
	}
}

func writeCommonAttrs(b *bytes.Buffer, n *ViewNode, interactive bool) {
	if n.Key != "" {
		fmt.Fprintf(b, " data-fari-key=\"%s\"", html.EscapeString(n.Key))
	}
	if len(n.Classes) > 0 {
		fmt.Fprintf(b, " class=\"%s\"", html.EscapeString(strings.Join(n.Classes, " ")))
	}
	if len(n.Attrs) > 0 {
		keys := make([]string, 0, len(n.Attrs))
		for k := range n.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(b, " %s=\"%s\"", html.EscapeString(k), html.EscapeString(n.Attrs[k]))
		}
	}
	if len(n.AriaAttrs) > 0 {
		keys := make([]string, 0, len(n.AriaAttrs))
		for k := range n.AriaAttrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(b, " %s=\"%s\"", html.EscapeString(k), html.EscapeString(n.AriaAttrs[k]))
		}
	}
	if interactive && len(n.Events) > 0 {
		keys := make([]string, 0, len(n.Events))
		for k := range n.Events {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(b, " data-fari-on-%s=\"%s\"", html.EscapeString(k), html.EscapeString(n.Events[k]))
		}
	}
}

func validateVNodeSecurity(n *ir.VNodeSpec) error {
	if n == nil {
		return nil
	}
	if (n.Kind == ir.VNodeElement || n.Kind == ir.VNodeKeyedEach) && n.Tag != "" && !isAllowedHTMLOrSVGTag(n.Tag) {
		return ir.NewDiag(ir.ErrAuth, n.Span, "disallowed HTML/SVG tag %q", n.Tag)
	}
	for _, cls := range n.Classes {
		if !classIdentRe.MatchString(cls) {
			return ir.NewDiag(ir.ErrSyntax, n.Span, "invalid CSS class name %q", cls)
		}
	}
	if len(n.Attrs) > 0 {
		attrKeys := make([]string, 0, len(n.Attrs))
		for k := range n.Attrs {
			attrKeys = append(attrKeys, k)
		}
		sort.Strings(attrKeys)
		for _, k := range attrKeys {
			if err := validateAttrName(k, n.Span); err != nil {
				return err
			}
			if n.Kind != ir.VNodeComponent {
				if ae := n.Attrs[k]; ae != nil && ae.Kind == ir.ExprConst && ae.ConstKind == ir.ConstString {
					if err := validateAttrValue(k, ae.StrVal, ae.Span); err != nil {
						return err
					}
				}
			}
		}
	}
	for k := range n.AriaAttrs {
		lower := strings.ToLower(k)
		if lower != "role" && !strings.HasPrefix(lower, "aria-") {
			return ir.NewDiag(ir.ErrSyntax, n.Span, "invalid ARIA attribute %q", k)
		}
	}
	if n.Form != nil {
		for _, f := range n.Form.Fields {
			switch f.InputType {
			case "", "text", "number", "select", "checkbox", "textarea":
			default:
				return ir.NewDiag(ir.ErrSyntax, f.Span, "unsupported form input_type %q", f.InputType)
			}
		}
	}
	for _, ch := range n.Children {
		if err := validateVNodeSecurity(ch); err != nil {
			return err
		}
	}
	for _, ch := range n.Else {
		if err := validateVNodeSecurity(ch); err != nil {
			return err
		}
	}
	if n.Dialog != nil {
		for _, ch := range n.Dialog.Children {
			if err := validateVNodeSecurity(ch); err != nil {
				return err
			}
		}
	}
	if n.SVG != nil {
		for _, ch := range n.SVG.Elements {
			if err := validateVNodeSecurity(ch); err != nil {
				return err
			}
		}
	}
	if n.VirtualList != nil && n.VirtualList.Template != nil {
		if err := validateVNodeSecurity(n.VirtualList.Template); err != nil {
			return err
		}
	}
	return nil
}
