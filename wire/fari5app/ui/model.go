package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// FocusState captures keyboard navigation, roving focus, and modal dialog
// focus-trap/restoration state identically in Go SSR and JS runtime.
type FocusState struct {
	ActiveKey     string `json:"active_key,omitempty"`
	RestoreKey    string `json:"restore_key,omitempty"`
	DialogOpen    bool   `json:"dialog_open"`
	DialogTrapped bool   `json:"dialog_trapped"`
	FocusIndex    int    `json:"focus_index"`
}

// MemoryBounds captures observable bounded-memory ceilings and live utilization.
type MemoryBounds struct {
	RenderedNodes     int `json:"rendered_nodes"`
	VirtualVisible    int `json:"virtual_visible"`
	VirtualTotal      int `json:"virtual_total"`
	MaxStreamIngress  int `json:"max_stream_ingress"`
	MaxStreamReorder  int `json:"max_stream_reorder"`
	RetainedLogEvents int `json:"retained_log_events"`
}

// TableCellView is one evaluated cell inside an accessible TableView.
type TableCellView struct {
	ColKey string `json:"col_key"`
	Text   string `json:"text"`
}

// TableRowView is one keyed row inside an accessible TableView.
type TableRowView struct {
	Key   string          `json:"key"`
	Cells []TableCellView `json:"cells"`
}

// TableColumnView describes an accessible table header cell.
type TableColumnView struct {
	Key     string `json:"key"`
	Header  string `json:"header"`
	Scope   string `json:"scope"`
	SortKey string `json:"sort_key,omitempty"`
}

// TableView is the canonical evaluated representation of VNodeTable.
type TableView struct {
	Caption   string            `json:"caption"`
	Columns   []TableColumnView `json:"columns"`
	Rows      []TableRowView    `json:"rows"`
	MaxRows   uint64            `json:"max_rows"`
	Truncated bool              `json:"truncated,omitempty"`
}

// DialogView is the canonical evaluated representation of VNodeDialog.
type DialogView struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Open         bool   `json:"open"`
	Modal        bool   `json:"modal"`
	FocusTrap    bool   `json:"focus_trap"`
	OnCloseEvent string `json:"on_close_event"`
}

// FormFieldView is one evaluated accessible form input/textarea/select/checkbox.
type FormFieldView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label"`
	InputType   string `json:"input_type"`
	Value       string `json:"value"`
	Required    bool   `json:"required,omitempty"`
	Error       string `json:"error,omitempty"`
	ValidatorFn string `json:"validator_fn,omitempty"`
}

// FormView is the canonical evaluated representation of VNodeForm.
type FormView struct {
	OnSubmitEvent string          `json:"on_submit_event"`
	SubmitLabel   string          `json:"submit_label"`
	Fields        []FormFieldView `json:"fields"`
	Valid         bool            `json:"valid"`
}

// VirtualWindow captures exact integer-arithmetic virtual list window metrics.
type VirtualWindow struct {
	TotalItems     int `json:"total_items"`
	StartIndex     int `json:"start_index"`
	EndIndex       int `json:"end_index"`
	VisibleCount   int `json:"visible_count"`
	ItemHeightPX   int `json:"item_height_px"`
	ViewportItems  int `json:"viewport_items"`
	Overscan       int `json:"overscan"`
	ScrollTopPX    int `json:"scroll_top_px"`
	TopSpacerPX    int `json:"top_spacer_px"`
	BottomSpacerPX int `json:"bottom_spacer_px"`
	TotalHeightPX  int `json:"total_height_px"`
	MaxItems       int `json:"max_items"`
}

// VirtualListView is the canonical evaluated representation of VNodeVirtualList.
type VirtualListView struct {
	Window VirtualWindow `json:"window"`
	Items  []*ViewNode   `json:"items"`
}

// SVGView is the canonical evaluated representation of VNodeSVG.
type SVGView struct {
	Width       uint32       `json:"width"`
	Height      uint32       `json:"height"`
	ViewBox     string       `json:"view_box"`
	MaxElements uint64       `json:"max_elements"`
	Graph       *GraphLayout `json:"graph,omitempty"`
}

// CanvasView is the canonical evaluated representation of VNodeCanvas.
type CanvasView struct {
	Width  uint32         `json:"width"`
	Height uint32         `json:"height"`
	MaxOps uint64         `json:"max_ops"`
	Ops    []CanvasDrawOp `json:"ops"`
}

// ViewNode is the canonical evaluated UI tree node shared between Go SSR,
// keyed DOM patch diffing, and the JS interactive runtime.
type ViewNode struct {
	Kind        string            `json:"kind"` // element, text, table, dialog, form, virtual_list, svg, canvas
	Tag         string            `json:"tag,omitempty"`
	Key         string            `json:"key,omitempty"`
	Text        string            `json:"text,omitempty"`
	Classes     []string          `json:"classes,omitempty"`
	Attrs       map[string]string `json:"attrs,omitempty"`
	AriaAttrs   map[string]string `json:"aria_attrs,omitempty"`
	Events      map[string]string `json:"events,omitempty"`
	Children    []*ViewNode       `json:"children,omitempty"`
	Table       *TableView        `json:"table,omitempty"`
	Dialog      *DialogView       `json:"dialog,omitempty"`
	Form        *FormView         `json:"form,omitempty"`
	VirtualList *VirtualListView  `json:"virtual_list,omitempty"`
	SVG         *SVGView          `json:"svg,omitempty"`
	Canvas      *CanvasView       `json:"canvas,omitempty"`
}

// Clone returns a deep copy of n.
func (n *ViewNode) Clone() *ViewNode {
	if n == nil {
		return nil
	}
	cp := *n
	if n.Classes != nil {
		cp.Classes = append([]string(nil), n.Classes...)
	}
	if n.Attrs != nil {
		cp.Attrs = make(map[string]string, len(n.Attrs))
		for k, v := range n.Attrs {
			cp.Attrs[k] = v
		}
	}
	if n.AriaAttrs != nil {
		cp.AriaAttrs = make(map[string]string, len(n.AriaAttrs))
		for k, v := range n.AriaAttrs {
			cp.AriaAttrs[k] = v
		}
	}
	if n.Events != nil {
		cp.Events = make(map[string]string, len(n.Events))
		for k, v := range n.Events {
			cp.Events[k] = v
		}
	}
	if n.Children != nil {
		cp.Children = make([]*ViewNode, len(n.Children))
		for i, ch := range n.Children {
			cp.Children[i] = ch.Clone()
		}
	}
	if n.Table != nil {
		tv := *n.Table
		tv.Columns = append([]TableColumnView(nil), n.Table.Columns...)
		tv.Rows = make([]TableRowView, len(n.Table.Rows))
		for i, r := range n.Table.Rows {
			tv.Rows[i] = TableRowView{Key: r.Key, Cells: append([]TableCellView(nil), r.Cells...)}
		}
		cp.Table = &tv
	}
	if n.Dialog != nil {
		dv := *n.Dialog
		cp.Dialog = &dv
	}
	if n.Form != nil {
		fv := *n.Form
		fv.Fields = append([]FormFieldView(nil), n.Form.Fields...)
		cp.Form = &fv
	}
	if n.VirtualList != nil {
		vl := *n.VirtualList
		vl.Items = make([]*ViewNode, len(n.VirtualList.Items))
		for i, it := range n.VirtualList.Items {
			vl.Items[i] = it.Clone()
		}
		cp.VirtualList = &vl
	}
	if n.SVG != nil {
		sv := *n.SVG
		if n.SVG.Graph != nil {
			gl := *n.SVG.Graph
			gl.Nodes = append([]PlacedNode(nil), n.SVG.Graph.Nodes...)
			gl.Edges = append([]PlacedEdge(nil), n.SVG.Graph.Edges...)
			gl.CanvasOps = append([]CanvasDrawOp(nil), n.SVG.Graph.CanvasOps...)
			sv.Graph = &gl
		}
		cp.SVG = &sv
	}
	if n.Canvas != nil {
		cv := *n.Canvas
		cv.Ops = append([]CanvasDrawOp(nil), n.Canvas.Ops...)
		cp.Canvas = &cv
	}
	return &cp
}

// ViewModel is the complete canonical UI state + rendered tree snapshot used
// for Go SSR rendering and cross-target differential verification against JS.
type ViewModel struct {
	ABI           string                 `json:"abi"`
	UIName        string                 `json:"ui_name"`
	Component     string                 `json:"component"`
	Interactive   bool                   `json:"interactive"`
	Scope         string                 `json:"scope,omitempty"`
	ReducedMotion bool                   `json:"reduced_motion"`
	KeyboardNav   bool                   `json:"keyboard_nav"`
	Focus         FocusState             `json:"focus"`
	State         map[string]any         `json:"state"`
	Derived       map[string]any         `json:"derived"`
	Streams       map[string]StreamStats `json:"streams,omitempty"`
	Root          *ViewNode              `json:"root"`
	Memory        MemoryBounds           `json:"memory"`
}

// ComputeVirtualWindow computes the exact integer bounded window for a virtualized list.
func ComputeVirtualWindow(totalRaw, maxItems, scrollTopPX, itemHeightPX, viewportItems, overscan int) VirtualWindow {
	if itemHeightPX <= 0 {
		itemHeightPX = 32
	}
	if viewportItems <= 0 {
		viewportItems = 10
	}
	if overscan < 0 {
		overscan = 0
	}
	if maxItems <= 0 {
		maxItems = 1024
	}
	total := totalRaw
	if total > maxItems {
		total = maxItems
	}
	if total < 0 {
		total = 0
	}
	if scrollTopPX < 0 {
		scrollTopPX = 0
	}
	totalHeight := total * itemHeightPX
	maxScroll := totalHeight - viewportItems*itemHeightPX
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scrollTopPX > maxScroll {
		scrollTopPX = maxScroll
	}
	firstVisible := scrollTopPX / itemHeightPX
	startIdx := firstVisible - overscan
	if startIdx < 0 {
		startIdx = 0
	}
	endIdx := firstVisible + viewportItems + overscan
	if endIdx > total {
		endIdx = total
	}
	if endIdx < startIdx {
		endIdx = startIdx
	}
	return VirtualWindow{
		TotalItems:     total,
		StartIndex:     startIdx,
		EndIndex:       endIdx,
		VisibleCount:   endIdx - startIdx,
		ItemHeightPX:   itemHeightPX,
		ViewportItems:  viewportItems,
		Overscan:       overscan,
		ScrollTopPX:    scrollTopPX,
		TopSpacerPX:    startIdx * itemHeightPX,
		BottomSpacerPX: (total - endIdx) * itemHeightPX,
		TotalHeightPX:  totalHeight,
		MaxItems:       maxItems,
	}
}

// Engine executes a verified ir.UISpec in Go (for static SSR, stateful SSR,
// form validation, stream handling, keyboard/focus management, and diffing).
type Engine struct {
	prog          *ir.Program
	uiSpec        ir.UISpec
	rootComp      ir.UIComponentSpec
	components    map[string]ir.UIComponentSpec
	state         Value
	derived       map[string]Value
	streams       map[string]*StreamController
	focus         FocusState
	reducedMotion bool
	scrollTopPX   int
	formValues    map[string]map[string]string // formEvent -> fieldName -> rawValue
	formErrors    map[string]map[string]string // formEvent -> fieldName -> errMsg
	lastView      *ViewNode
	scope         string
	interactive   bool
}

// NewEngine initializes a deterministic Go UI execution engine for uiName (or the first UI in prog).
func NewEngine(prog *ir.Program, uiName string, opts CompileOptions) (*Engine, error) {
	if prog == nil {
		return nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "program must not be nil")
	}
	spec, err := selectUISpec(prog, uiName)
	if err != nil {
		return nil, err
	}
	if spec.Interactive && !opts.AllowInteractive {
		return nil, ir.NewDiag(ir.ErrTarget, spec.Span, "interactive UI %q requires explicit CompileOptions.AllowInteractive=true opt-in", spec.Name)
	}
	comps := make(map[string]ir.UIComponentSpec, len(spec.Components))
	for _, c := range spec.Components {
		comps[c.Name] = c
	}
	rootComp, ok := comps[spec.RootComponent]
	if !ok && len(spec.Components) > 0 {
		rootComp = spec.Components[0]
	}
	scope := ""
	if len(spec.Styles) > 0 && spec.Styles[0].Scope != "" {
		scope = spec.Styles[0].Scope
	}

	eng := &Engine{
		prog:          prog,
		uiSpec:        spec,
		rootComp:      rootComp,
		components:    comps,
		derived:       make(map[string]Value),
		streams:       make(map[string]*StreamController),
		reducedMotion: spec.ReducedMotion,
		formValues:    make(map[string]map[string]string),
		formErrors:    make(map[string]map[string]string),
		scope:         scope,
		interactive:   spec.Interactive && opts.AllowInteractive,
	}

	// Evaluate initial component state.
	ev := NewEvaluator(prog)
	if rootComp.InitExpr != nil {
		initVal, err := ev.Eval(rootComp.InitExpr, map[string]Value{})
		if err != nil {
			return nil, err
		}
		eng.state = initVal
	} else {
		eng.state = VRecord(map[string]Value{})
	}

	// Initialize explicit host-supplied bounded stream channels.
	for _, st := range spec.Streams {
		ctrl, err := NewStreamController(st)
		if err != nil {
			return nil, err
		}
		eng.streams[st.Name] = ctrl
	}

	if err := eng.recomputeDerived(); err != nil {
		return nil, err
	}
	return eng, nil
}

// State returns a clone of the current component state.
func (eng *Engine) State() Value {
	return eng.state.Clone()
}

// SetState replaces state directly (useful for SSR hydration or testing) and recomputes derived values.
func (eng *Engine) SetState(v Value) error {
	eng.state = v.Clone()
	return eng.recomputeDerived()
}

// SetScrollTop updates virtual list scroll position (clamped during render).
func (eng *Engine) SetScrollTop(px int) {
	if px < 0 {
		px = 0
	}
	eng.scrollTopPX = px
}

// SetReducedMotion updates the runtime reduced-motion preference.
func (eng *Engine) SetReducedMotion(enabled bool) {
	eng.reducedMotion = enabled
}

// Stream returns the named bounded stream controller, if declared.
func (eng *Engine) Stream(name string) (*StreamController, bool) {
	sc, ok := eng.streams[name]
	return sc, ok
}

// DrainStream drains queued events from the named stream channel in order and
// applies each committed event to handlerEvent, updating state and derived values.
func (eng *Engine) DrainStream(streamName, handlerEvent string) ([]StreamEvent, error) {
	sc, ok := eng.streams[streamName]
	if !ok {
		return nil, ir.NewDiag(ir.ErrScope, eng.uiSpec.Span, "unknown stream %q", streamName)
	}
	committed, err := sc.Drain(func(ev StreamEvent) error {
		if handlerEvent == "" || !eng.hasHandler(handlerEvent) {
			return nil
		}
		evVal := VRecord(map[string]Value{
			"seq":            VInt(int64(ev.Seq)),
			"epoch":          VInt(int64(ev.Epoch)),
			"event_id":       VStr(ev.EventID),
			"kind":           VStr(ev.Kind),
			"job_id":         VStr(ev.JobID),
			"provisional":    VBool(ev.Provisional),
			"supersedes_seq": VInt(int64(ev.SupersedesSeq)),
			"timestamp_ms":   VInt(ev.TimestampMS),
			"payload":        ev.Payload.Clone(),
		})
		return eng.Dispatch(handlerEvent, evVal)
	})
	if err != nil {
		return committed, err
	}
	return committed, eng.recomputeDerived()
}

// Dispatch invokes a declared UIEventHandler on the root component, updating
// state and recomputing memoized derived values.
func (eng *Engine) Dispatch(eventName string, param Value) error {
	if !eng.interactive {
		return ir.NewDiag(ir.ErrEffect, eng.uiSpec.Span, "cannot dispatch interactive event %q on static SSR UI %q", eventName, eng.uiSpec.Name)
	}
	for _, h := range eng.rootComp.Handlers {
		if h.EventName != eventName {
			continue
		}
		ev := NewEvaluator(eng.prog)
		env := map[string]Value{
			"state": eng.state.Clone(),
		}
		for dk, dv := range eng.derived {
			env[dk] = dv.Clone()
		}
		if h.ParamName != "" {
			env[h.ParamName] = param.Clone()
		}
		nextState, err := ev.Eval(h.Body, env)
		if err != nil {
			return err
		}
		eng.state = nextState
		eng.syncFocusFromState()
		return eng.recomputeDerived()
	}
	return ir.NewDiag(ir.ErrScope, eng.rootComp.Span, "unknown UI event handler %q on component %q", eventName, eng.rootComp.Name)
}

// HandleKeyboard processes deterministic keyboard navigation & dialog focus trap
// intents identically to the JS interactive runtime.
func (eng *Engine) HandleKeyboard(key string, shift bool, focusableKeys []string, dialogFocusKeys []string) error {
	if !eng.uiSpec.KeyboardNav {
		return nil
	}
	if eng.focus.DialogOpen {
		if key == "Escape" {
			eng.focus.DialogOpen = false
			eng.focus.DialogTrapped = false
			eng.focus.ActiveKey = eng.focus.RestoreKey
			if eng.hasHandler("close_dialog") {
				return eng.Dispatch("close_dialog", VUnit())
			}
			return nil
		}
		if key == "Tab" && eng.focus.DialogTrapped && len(dialogFocusKeys) > 0 {
			cur := indexOfString(dialogFocusKeys, eng.focus.ActiveKey)
			if shift {
				if cur <= 0 {
					cur = len(dialogFocusKeys) - 1
				} else {
					cur--
				}
			} else {
				if cur < 0 || cur >= len(dialogFocusKeys)-1 {
					cur = 0
				} else {
					cur++
				}
			}
			eng.focus.ActiveKey = dialogFocusKeys[cur]
			eng.focus.FocusIndex = cur
			return nil
		}
		return nil
	}

	if len(focusableKeys) == 0 {
		return nil
	}
	cur := indexOfString(focusableKeys, eng.focus.ActiveKey)
	switch key {
	case "ArrowDown":
		if cur < 0 {
			cur = 0
		} else if cur+1 < len(focusableKeys) {
			cur++
		}
		eng.focus.ActiveKey = focusableKeys[cur]
		eng.focus.FocusIndex = cur
		if eng.hasHandler("select_job") {
			return eng.Dispatch("select_job", VStr(eng.focus.ActiveKey))
		}
	case "ArrowUp":
		if cur <= 0 {
			cur = 0
		} else {
			cur--
		}
		eng.focus.ActiveKey = focusableKeys[cur]
		eng.focus.FocusIndex = cur
		if eng.hasHandler("select_job") {
			return eng.Dispatch("select_job", VStr(eng.focus.ActiveKey))
		}
	case "Home":
		eng.focus.ActiveKey = focusableKeys[0]
		eng.focus.FocusIndex = 0
		if eng.hasHandler("select_job") {
			return eng.Dispatch("select_job", VStr(eng.focus.ActiveKey))
		}
	case "End":
		last := len(focusableKeys) - 1
		eng.focus.ActiveKey = focusableKeys[last]
		eng.focus.FocusIndex = last
		if eng.hasHandler("select_job") {
			return eng.Dispatch("select_job", VStr(eng.focus.ActiveKey))
		}
	case "Enter", " ":
		if eng.focus.ActiveKey != "" {
			eng.focus.RestoreKey = eng.focus.ActiveKey
			eng.focus.DialogOpen = true
			eng.focus.DialogTrapped = true
			if len(dialogFocusKeys) > 0 {
				eng.focus.ActiveKey = dialogFocusKeys[0]
				eng.focus.FocusIndex = 0
			}
			if eng.hasHandler("open_dialog") {
				return eng.Dispatch("open_dialog", VStr(eng.focus.RestoreKey))
			}
		}
	}
	return nil
}

// ValidateAndSubmitForm validates a form against Field.ValueType bounds and
// optional ValidatorFn, recording field errors on failure or dispatching OnSubmitEvent.
func (eng *Engine) ValidateAndSubmitForm(formSpec *ir.FormSpec, values map[string]string) (bool, map[string]string, error) {
	if formSpec == nil {
		return false, nil, ir.NewDiag(ir.ErrSyntax, ir.Span{}, "form spec is nil")
	}
	errs := make(map[string]string)
	clean := make(map[string]string, len(formSpec.Fields))
	typedRec := make(map[string]Value, len(formSpec.Fields))

	for _, f := range formSpec.Fields {
		if isUnsafeJSKey(f.Name) {
			return false, nil, ir.NewDiag(ir.ErrSyntax, f.Span, "forbidden form field name %q", f.Name)
		}
		raw := strings.TrimSpace(values[f.Name])
		clean[f.Name] = raw
		if f.Required && raw == "" {
			errs[f.Name] = fmt.Sprintf("%s is required", f.Label)
			continue
		}
		val, fieldErr := parseAndValidateFieldValue(f, raw)
		if fieldErr != "" {
			errs[f.Name] = fieldErr
			continue
		}
		if f.ValidatorFn != "" && eng.prog != nil {
			if fn := eng.prog.LookupFunc(f.ValidatorFn); fn != nil {
				ev := NewEvaluator(eng.prog)
				res, err := ev.callFunc(fn, []Value{val}, f.Span)
				if err != nil {
					return false, nil, err
				}
				if res.Kind == ValBool && !res.Bool {
					errs[f.Name] = fmt.Sprintf("%s failed validation", f.Label)
					continue
				}
			}
		}
		typedRec[f.Name] = val
	}

	eng.formValues[formSpec.OnSubmitEvent] = clean
	eng.formErrors[formSpec.OnSubmitEvent] = errs
	if len(errs) > 0 {
		return false, errs, nil
	}
	if eng.interactive && formSpec.OnSubmitEvent != "" && eng.hasHandler(formSpec.OnSubmitEvent) {
		if err := eng.Dispatch(formSpec.OnSubmitEvent, VRecord(typedRec)); err != nil {
			return false, errs, err
		}
	}
	return true, errs, nil
}

func parseAndValidateFieldValue(f ir.FormFieldSpec, raw string) (Value, string) {
	switch f.InputType {
	case "checkbox":
		return VBool(raw == "true" || raw == "1" || raw == "on"), ""
	case "number":
		if raw == "" {
			return VInt(0), ""
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return VUnit(), fmt.Sprintf("%s must be a valid integer", f.Label)
		}
		return VInt(n), ""
	default:
		if !utf8.ValidString(raw) {
			return VUnit(), fmt.Sprintf("%s must be valid UTF-8", f.Label)
		}
		if f.ValueType != nil && f.ValueType.Kind == ir.TypeUtf8 {
			if f.ValueType.Min > 0 && uint64(len(raw)) < f.ValueType.Min {
				return VUnit(), fmt.Sprintf("%s must be at least %d bytes", f.Label, f.ValueType.Min)
			}
			if f.ValueType.Max > 0 && uint64(len(raw)) > f.ValueType.Max {
				return VUnit(), fmt.Sprintf("%s exceeds max length %d bytes", f.Label, f.ValueType.Max)
			}
		}
		return VStr(raw), ""
	}
}

func (eng *Engine) hasHandler(name string) bool {
	for _, h := range eng.rootComp.Handlers {
		if h.EventName == name {
			return true
		}
	}
	return false
}

func (eng *Engine) syncFocusFromState() {
	if eng.state.Kind != ValRecord {
		return
	}
	if d, ok := eng.state.Record["dialog_open"]; ok && d.Kind == ValBool {
		eng.focus.DialogOpen = d.Bool
		if !d.Bool {
			eng.focus.DialogTrapped = false
		}
	}
	if sel, ok := eng.state.Record["selected_job_id"]; ok && sel.Kind == ValStr && sel.Str != "" && !eng.focus.DialogOpen {
		eng.focus.ActiveKey = sel.Str
	}
}

func (eng *Engine) recomputeDerived() error {
	ev := NewEvaluator(eng.prog)
	env := map[string]Value{"state": eng.state.Clone()}
	next := make(map[string]Value, len(eng.rootComp.Derived))
	for _, d := range eng.rootComp.Derived {
		val, err := ev.Eval(d.Expr, env)
		if err != nil {
			return err
		}
		next[d.Name] = val
		env[d.Name] = val
	}
	eng.derived = next
	return nil
}

// RenderViewModel evaluates the root component into a canonical ViewModel
// and returns both the ViewModel and an incremental keyed PatchPlan from the
// previous render (if any).
func (eng *Engine) RenderViewModel() (*ViewModel, *PatchPlan, error) {
	if err := eng.recomputeDerived(); err != nil {
		return nil, nil, err
	}
	env := map[string]Value{"state": eng.state.Clone()}
	for k, v := range eng.derived {
		env[k] = v.Clone()
	}
	mem := &MemoryBounds{}
	rootNode, err := eng.evalVNode(eng.rootComp.View, env, 0, mem)
	if err != nil {
		return nil, nil, err
	}

	var plan *PatchPlan
	if eng.lastView != nil && eng.rootComp.KeyedPatching {
		plan, err = DiffViewTrees(eng.lastView, rootNode, eng.focus.ActiveKey)
		if err != nil {
			return nil, nil, err
		}
	}
	eng.lastView = rootNode.Clone()

	statePlain := map[string]any{}
	if m, ok := eng.state.ToPlain().(map[string]any); ok {
		statePlain = m
		if logs, ok := eng.state.Record["replay_log"]; ok && logs.Kind == ValSeq {
			mem.RetainedLogEvents = len(logs.Seq)
		}
	}
	derivedPlain := make(map[string]any, len(eng.derived))
	for k, v := range eng.derived {
		derivedPlain[k] = v.ToPlain()
	}

	var streamStats map[string]StreamStats
	if len(eng.streams) > 0 {
		streamStats = make(map[string]StreamStats, len(eng.streams))
		for k, sc := range eng.streams {
			st := sc.Stats()
			streamStats[k] = st
			if st.IngressLen > mem.MaxStreamIngress {
				mem.MaxStreamIngress = st.IngressLen
			}
			if st.ReorderLen > mem.MaxStreamReorder {
				mem.MaxStreamReorder = st.ReorderLen
			}
		}
	}

	vm := &ViewModel{
		ABI:           ABI,
		UIName:        eng.uiSpec.Name,
		Component:     eng.rootComp.Name,
		Interactive:   eng.interactive,
		Scope:         eng.scope,
		ReducedMotion: eng.reducedMotion,
		KeyboardNav:   eng.uiSpec.KeyboardNav,
		Focus:         eng.focus,
		State:         statePlain,
		Derived:       derivedPlain,
		Streams:       streamStats,
		Root:          rootNode,
		Memory:        *mem,
	}
	return vm, plan, nil
}

func (eng *Engine) evalVNode(spec *ir.VNodeSpec, env map[string]Value, depth int, mem *MemoryBounds) (*ViewNode, error) {
	if spec == nil {
		return nil, nil
	}
	if depth > MaxDOMDepth {
		return nil, ir.NewDiag(ir.ErrLimit, spec.Span, "UI VNode nesting depth exceeds %d", MaxDOMDepth)
	}
	ev := NewEvaluator(eng.prog)
	mem.RenderedNodes++

	evalAttrs := func() (map[string]string, error) {
		if len(spec.Attrs) == 0 {
			return nil, nil
		}
		out := make(map[string]string, len(spec.Attrs))
		keys := make([]string, 0, len(spec.Attrs))
		for k := range spec.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := validateAttrName(k, spec.Span); err != nil {
				return nil, err
			}
			v, err := ev.Eval(spec.Attrs[k], env)
			if err != nil {
				return nil, err
			}
			sv := v.String()
			if err := validateAttrValue(k, sv, spec.Span); err != nil {
				return nil, err
			}
			out[k] = sv
		}
		return out, nil
	}

	copyAria := func() map[string]string {
		if len(spec.AriaAttrs) == 0 {
			return nil
		}
		out := make(map[string]string, len(spec.AriaAttrs))
		for k, v := range spec.AriaAttrs {
			out[k] = v
		}
		return out
	}

	copyEvents := func() map[string]string {
		if !eng.interactive || len(spec.Events) == 0 {
			return nil
		}
		out := make(map[string]string, len(spec.Events))
		for k, v := range spec.Events {
			out[k] = v
		}
		return out
	}

	var keyStr string
	if spec.KeyExpr != nil && spec.Kind != ir.VNodeKeyedEach {
		kv, err := ev.Eval(spec.KeyExpr, env)
		if err != nil {
			return nil, err
		}
		keyStr = kv.String()
		if keyStr == "" || isUnsafeJSKey(keyStr) {
			return nil, ir.NewDiag(ir.ErrBound, spec.Span, "invalid VNode key %q", keyStr)
		}
	}

	switch spec.Kind {
	case ir.VNodeText:
		return &ViewNode{Kind: "text", Text: spec.Text}, nil

	case ir.VNodeBoundText:
		v, err := ev.Eval(spec.Expr, env)
		if err != nil {
			return nil, err
		}
		return &ViewNode{Kind: "text", Text: v.String()}, nil

	case ir.VNodeElement:
		tag := spec.Tag
		if tag == "" {
			tag = "div"
		}
		if !isAllowedHTMLOrSVGTag(tag) {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "disallowed HTML/SVG tag %q", tag)
		}
		attrs, err := evalAttrs()
		if err != nil {
			return nil, err
		}
		node := &ViewNode{
			Kind:      "element",
			Tag:       tag,
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			Attrs:     attrs,
			AriaAttrs: copyAria(),
			Events:    copyEvents(),
		}
		for _, ch := range spec.Children {
			cNodes, err := eng.evalVNodeList(ch, env, depth+1, mem)
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, cNodes...)
		}
		return node, nil

	case ir.VNodeIf:
		cv, err := ev.Eval(spec.Cond, env)
		if err != nil {
			return nil, err
		}
		branch := spec.Else
		if cv.Bool {
			branch = spec.Children
		}
		wrap := &ViewNode{Kind: "element", Tag: "div", Key: keyStr, Classes: append([]string(nil), spec.Classes...)}
		for _, ch := range branch {
			cNodes, err := eng.evalVNodeList(ch, env, depth+1, mem)
			if err != nil {
				return nil, err
			}
			wrap.Children = append(wrap.Children, cNodes...)
		}
		return wrap, nil

	case ir.VNodeKeyedEach:
		itemsVal, err := ev.Eval(spec.ItemsExpr, env)
		if err != nil {
			return nil, err
		}
		tag := spec.Tag
		if tag == "" {
			tag = "div"
		}
		if !isAllowedHTMLOrSVGTag(tag) {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "disallowed keyed_each container tag %q", tag)
		}
		wrap := &ViewNode{
			Kind:      "element",
			Tag:       tag,
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			AriaAttrs: copyAria(),
		}
		seenKeys := make(map[string]bool, len(itemsVal.Seq))
		for _, item := range itemsVal.Seq {
			itemEnv := cloneEnv(env)
			if spec.ItemVar != "" {
				itemEnv[spec.ItemVar] = item.Clone()
			}
			kv, err := ev.Eval(spec.KeyExpr, itemEnv)
			if err != nil {
				return nil, err
			}
			ik := kv.String()
			if ik == "" || isUnsafeJSKey(ik) || seenKeys[ik] {
				return nil, ir.NewDiag(ir.ErrBound, spec.Span, "invalid or duplicate keyed_each key %q", ik)
			}
			seenKeys[ik] = true
			for _, tmpl := range spec.Children {
				cn, err := eng.evalVNode(tmpl, itemEnv, depth+1, mem)
				if err != nil {
					return nil, err
				}
				if cn != nil {
					if cn.Key == "" {
						cn.Key = ik
					}
					wrap.Children = append(wrap.Children, cn)
				}
			}
		}
		return wrap, nil

	case ir.VNodeTable:
		if spec.Table == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "table node missing TableSpec")
		}
		rowsVal, err := ev.Eval(spec.Table.RowsExpr, env)
		if err != nil {
			return nil, err
		}
		cols := make([]TableColumnView, len(spec.Table.Columns))
		for i, c := range spec.Table.Columns {
			sc := c.Scope
			if sc == "" {
				sc = "col"
			}
			cols[i] = TableColumnView{Key: c.Key, Header: c.Header, Scope: sc, SortKey: c.SortKey}
		}
		maxR := int(spec.Table.MaxRows)
		truncated := false
		limit := len(rowsVal.Seq)
		if limit > maxR {
			limit = maxR
			truncated = true
		}
		rows := make([]TableRowView, 0, limit)
		seenKeys := make(map[string]bool, limit)
		for i := 0; i < limit; i++ {
			rowItem := rowsVal.Seq[i]
			rowEnv := cloneEnv(env)
			rowEnv["row"] = rowItem.Clone()
			rowEnv["item"] = rowItem.Clone()
			rkVal, err := ev.Eval(spec.Table.RowKeyExpr, rowEnv)
			if err != nil {
				return nil, err
			}
			rk := rkVal.String()
			if rk == "" || isUnsafeJSKey(rk) || seenKeys[rk] {
				return nil, ir.NewDiag(ir.ErrBound, spec.Span, "invalid or duplicate table row key %q", rk)
			}
			seenKeys[rk] = true
			cells := make([]TableCellView, len(spec.Table.Columns))
			for j, col := range spec.Table.Columns {
				var txt string
				if col.Cell != nil {
					cv, err := ev.Eval(col.Cell, rowEnv)
					if err != nil {
						return nil, err
					}
					txt = cv.String()
				} else if rowItem.Kind == ValRecord {
					if fv, ok := rowItem.Record[col.Key]; ok {
						txt = fv.String()
					}
				}
				cells[j] = TableCellView{ColKey: col.Key, Text: txt}
			}
			rows = append(rows, TableRowView{Key: rk, Cells: cells})
		}
		return &ViewNode{
			Kind:      "table",
			Tag:       "table",
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			AriaAttrs: copyAria(),
			Table: &TableView{
				Caption:   spec.Table.Caption,
				Columns:   cols,
				Rows:      rows,
				MaxRows:   spec.Table.MaxRows,
				Truncated: truncated,
			},
		}, nil

	case ir.VNodeDialog:
		if spec.Dialog == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "dialog node missing DialogSpec")
		}
		openVal := VBool(eng.focus.DialogOpen)
		if spec.Dialog.OpenExpr != nil {
			var err error
			openVal, err = ev.Eval(spec.Dialog.OpenExpr, env)
			if err != nil {
				return nil, err
			}
		}
		eng.focus.DialogOpen = openVal.Bool
		if openVal.Bool && spec.Dialog.FocusTrap {
			eng.focus.DialogTrapped = true
		} else if !openVal.Bool {
			eng.focus.DialogTrapped = false
		}
		dlgID := "dialog_" + sanitizeDOMID(spec.Dialog.Title)
		node := &ViewNode{
			Kind:      "dialog",
			Tag:       "dialog",
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			AriaAttrs: copyAria(),
			Dialog: &DialogView{
				ID:           dlgID,
				Title:        spec.Dialog.Title,
				Open:         openVal.Bool,
				Modal:        spec.Dialog.Modal,
				FocusTrap:    spec.Dialog.FocusTrap,
				OnCloseEvent: spec.Dialog.OnCloseEvent,
			},
		}
		if openVal.Bool {
			for _, ch := range spec.Dialog.Children {
				cn, err := eng.evalVNodeList(ch, env, depth+1, mem)
				if err != nil {
					return nil, err
				}
				node.Children = append(node.Children, cn...)
			}
		}
		return node, nil

	case ir.VNodeForm:
		if spec.Form == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "form node missing FormSpec")
		}
		vals := eng.formValues[spec.Form.OnSubmitEvent]
		errs := eng.formErrors[spec.Form.OnSubmitEvent]
		fields := make([]FormFieldView, len(spec.Form.Fields))
		allValid := true
		for i, f := range spec.Form.Fields {
			inType := f.InputType
			if inType == "" {
				inType = "text"
			}
			fe := ""
			if errs != nil {
				fe = errs[f.Name]
				if fe != "" {
					allValid = false
				}
			}
			val := ""
			if vals != nil {
				val = vals[f.Name]
			}
			fields[i] = FormFieldView{
				ID:          "field_" + sanitizeDOMID(spec.Form.OnSubmitEvent+"_"+f.Name),
				Name:        f.Name,
				Label:       f.Label,
				InputType:   inType,
				Value:       val,
				Required:    f.Required,
				Error:       fe,
				ValidatorFn: f.ValidatorFn,
			}
		}
		submitLabel := spec.Form.SubmitLabel
		if submitLabel == "" {
			submitLabel = "Submit"
		}
		return &ViewNode{
			Kind:      "form",
			Tag:       "form",
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			AriaAttrs: copyAria(),
			Form: &FormView{
				OnSubmitEvent: spec.Form.OnSubmitEvent,
				SubmitLabel:   submitLabel,
				Fields:        fields,
				Valid:         allValid,
			},
		}, nil

	case ir.VNodeVirtualList:
		if spec.VirtualList == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "virtual_list node missing VirtualListSpec")
		}
		vl := spec.VirtualList
		itemsVal, err := ev.Eval(vl.ItemsExpr, env)
		if err != nil {
			return nil, err
		}
		scrollTop := eng.scrollTopPX
		if eng.state.Kind == ValRecord {
			if stv, ok := eng.state.Record["scroll_top_px"]; ok && stv.Kind == ValInt {
				scrollTop = int(stv.Int)
			}
		}
		win := ComputeVirtualWindow(
			len(itemsVal.Seq),
			int(vl.MaxItems),
			scrollTop,
			int(vl.ItemHeightPX),
			int(vl.ViewportItems),
			int(vl.Overscan),
		)
		mem.VirtualVisible += win.VisibleCount
		mem.VirtualTotal += win.TotalItems

		rendered := make([]*ViewNode, 0, win.VisibleCount)
		seenKeys := make(map[string]bool, win.VisibleCount)
		for i := win.StartIndex; i < win.EndIndex; i++ {
			itemEnv := cloneEnv(env)
			if vl.ItemVar != "" {
				itemEnv[vl.ItemVar] = itemsVal.Seq[i].Clone()
			}
			itemEnv["index"] = VInt(int64(i))
			kv, err := ev.Eval(vl.KeyExpr, itemEnv)
			if err != nil {
				return nil, err
			}
			ik := kv.String()
			if ik == "" || isUnsafeJSKey(ik) || seenKeys[ik] {
				return nil, ir.NewDiag(ir.ErrBound, spec.Span, "invalid or duplicate virtual_list key %q", ik)
			}
			seenKeys[ik] = true
			if vl.Template != nil {
				rn, err := eng.evalVNode(vl.Template, itemEnv, depth+1, mem)
				if err != nil {
					return nil, err
				}
				if rn != nil {
					rn.Key = ik
					rendered = append(rendered, rn)
				}
			}
		}
		return &ViewNode{
			Kind:        "virtual_list",
			Tag:         "div",
			Key:         keyStr,
			Classes:     append([]string(nil), spec.Classes...),
			AriaAttrs:   copyAria(),
			VirtualList: &VirtualListView{Window: win, Items: rendered},
		}, nil

	case ir.VNodeSVG:
		if spec.SVG == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "svg node missing SVGSpec")
		}
		attrs, err := evalAttrs()
		if err != nil {
			return nil, err
		}
		svgView := &SVGView{
			Width:       spec.SVG.Width,
			Height:      spec.SVG.Height,
			ViewBox:     spec.SVG.ViewBox,
			MaxElements: spec.SVG.MaxElements,
		}
		// Compute deterministic graph layout if state provides jobs/edges for this SVG.
		if gLayout, ok, err := eng.tryBuildStateGraphLayout(int(spec.SVG.MaxElements), MaxCanvasOpsDefault); err != nil {
			return nil, err
		} else if ok {
			svgView.Graph = gLayout
			if svgView.ViewBox == "" {
				svgView.ViewBox = gLayout.ViewBox
			}
		}
		node := &ViewNode{
			Kind:      "svg",
			Tag:       "svg",
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			Attrs:     attrs,
			AriaAttrs: copyAria(),
			SVG:       svgView,
		}
		elemBudget := int(spec.SVG.MaxElements)
		for _, el := range spec.SVG.Elements {
			cNodes, err := eng.evalVNodeList(el, env, depth+1, mem)
			if err != nil {
				return nil, err
			}
			for _, cn := range cNodes {
				if len(node.Children) >= elemBudget {
					break
				}
				node.Children = append(node.Children, cn)
			}
		}
		return node, nil

	case ir.VNodeCanvas:
		if spec.Canvas == nil {
			return nil, ir.NewDiag(ir.ErrSyntax, spec.Span, "canvas node missing CanvasSpec")
		}
		attrs, err := evalAttrs()
		if err != nil {
			return nil, err
		}
		ops := make([]CanvasDrawOp, 0)
		if gLayout, ok, err := eng.tryBuildStateGraphLayout(MaxGraphNodes, int(spec.Canvas.MaxOps)); err != nil {
			return nil, err
		} else if ok {
			ops = gLayout.CanvasOps
		}
		if spec.Canvas.DrawExpr != nil {
			dv, err := ev.Eval(spec.Canvas.DrawExpr, env)
			if err != nil {
				return nil, err
			}
			if dv.Kind == ValSeq {
				for _, opVal := range dv.Seq {
					if uint64(len(ops)) >= spec.Canvas.MaxOps {
						break
					}
					ops = append(ops, canvasOpFromValue(opVal))
				}
			}
		}
		return &ViewNode{
			Kind:      "canvas",
			Tag:       "canvas",
			Key:       keyStr,
			Classes:   append([]string(nil), spec.Classes...),
			Attrs:     attrs,
			AriaAttrs: copyAria(),
			Canvas: &CanvasView{
				Width:  spec.Canvas.Width,
				Height: spec.Canvas.Height,
				MaxOps: spec.Canvas.MaxOps,
				Ops:    ops,
			},
		}, nil

	case ir.VNodeComponent:
		childComp, ok := eng.components[spec.Component]
		if !ok {
			return nil, ir.NewDiag(ir.ErrScope, spec.Span, "unknown child UI component %q", spec.Component)
		}
		childEnv := cloneEnv(env)
		if childComp.InitExpr != nil {
			iv, err := ev.Eval(childComp.InitExpr, env)
			if err != nil {
				return nil, err
			}
			childEnv["state"] = iv
		}
		for k, ae := range spec.Attrs {
			v, err := ev.Eval(ae, env)
			if err != nil {
				return nil, err
			}
			childEnv[k] = v
		}
		return eng.evalVNode(childComp.View, childEnv, depth+1, mem)

	default:
		return nil, ir.NewDiag(ir.ErrKind, spec.Span, "unsupported VNode kind %q", spec.Kind)
	}
}

func (eng *Engine) evalVNodeList(spec *ir.VNodeSpec, env map[string]Value, depth int, mem *MemoryBounds) ([]*ViewNode, error) {
	if spec == nil {
		return nil, nil
	}
	if spec.Kind == ir.VNodeIf {
		ev := NewEvaluator(eng.prog)
		cv, err := ev.Eval(spec.Cond, env)
		if err != nil {
			return nil, err
		}
		branch := spec.Else
		if cv.Bool {
			branch = spec.Children
		}
		var out []*ViewNode
		for _, ch := range branch {
			sub, err := eng.evalVNodeList(ch, env, depth+1, mem)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
		}
		return out, nil
	}
	n, err := eng.evalVNode(spec, env, depth, mem)
	if err != nil || n == nil {
		return nil, err
	}
	return []*ViewNode{n}, nil
}

func (eng *Engine) tryBuildStateGraphLayout(maxElems, maxOps int) (*GraphLayout, bool, error) {
	if eng.state.Kind != ValRecord {
		return nil, false, nil
	}
	jobsVal, ok := eng.state.Record["jobs"]
	if !ok || jobsVal.Kind != ValSeq {
		return nil, false, nil
	}
	nodes := make([]GraphNodeInput, 0, len(jobsVal.Seq))
	edges := make([]GraphEdgeInput, 0, len(jobsVal.Seq))
	for _, jv := range jobsVal.Seq {
		if jv.Kind != ValRecord {
			continue
		}
		id := jv.Record["id"].String()
		if id == "" {
			continue
		}
		label := jv.Record["title"].String()
		if label == "" {
			label = id
		}
		status := jv.Record["status"].String()
		prov := jv.Record["provisional"].Bool
		prog := int(jv.Record["progress"].Int)
		nodes = append(nodes, GraphNodeInput{
			ID:          id,
			Label:       label,
			Status:      status,
			Provisional: prov,
			Progress:    prog,
		})
		if parent := jv.Record["parent_id"].String(); parent != "" {
			edges = append(edges, GraphEdgeInput{From: parent, To: id})
		}
	}
	opts := DefaultGraphLayoutOptions()
	opts.MaxElements = maxElems
	opts.MaxOps = maxOps
	gl, err := LayoutGraph(nodes, edges, opts)
	if err != nil {
		return nil, false, err
	}
	return gl, true, nil
}

func canvasOpFromValue(v Value) CanvasDrawOp {
	if v.Kind != ValRecord {
		return CanvasDrawOp{Op: "rect"}
	}
	return CanvasDrawOp{
		Op:     v.Record["op"].String(),
		X:      int(v.Record["x"].Int),
		Y:      int(v.Record["y"].Int),
		W:      int(v.Record["w"].Int),
		H:      int(v.Record["h"].Int),
		Fill:   v.Record["fill"].String(),
		Stroke: v.Record["stroke"].String(),
		Text:   v.Record["text"].String(),
		Key:    v.Record["key"].String(),
	}
}

func selectUISpec(prog *ir.Program, uiName string) (ir.UISpec, error) {
	if len(prog.UIs) == 0 {
		return ir.UISpec{}, ir.NewDiag(ir.ErrScope, ir.Span{}, "program %q declares no UISpec", prog.Module)
	}
	if uiName == "" {
		return prog.UIs[0], nil
	}
	for _, u := range prog.UIs {
		if u.Name == uiName {
			return u, nil
		}
	}
	return ir.UISpec{}, ir.NewDiag(ir.ErrScope, ir.Span{}, "UI %q not found in program %q", uiName, prog.Module)
}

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
