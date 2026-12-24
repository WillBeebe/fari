package ui

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/cssw5"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/uiw5"
)

func TestWave5UIPolicyCapBoundariesAndInvalidUTF8(t *testing.T) {
	// Scope ident (doc.go:56 cap 64)
	if !isValidScopeIdent("a" + strings.Repeat("b", 63)) {
		t.Fatal("expected 64-byte scope ident to be valid")
	}
	for _, bad := range []string{"", "1abc", "a" + strings.Repeat("b", 64), "a\xffb", "aé"} {
		if isValidScopeIdent(bad) {
			t.Fatalf("expected invalid scope ident %q to be rejected", bad)
		}
	}

	// DOM ident (doc.go:57 cap 128)
	if !isValidDOMIdent("_a:" + strings.Repeat("z", 125)) {
		t.Fatal("expected 128-byte DOM ident to be valid")
	}
	for _, bad := range []string{"", "0a", "_" + strings.Repeat("z", 128), "data-\xff"} {
		if isValidDOMIdent(bad) {
			t.Fatalf("expected invalid DOM ident %q to be rejected", bad)
		}
	}

	// Class ident (doc.go:58 cap 64)
	if !isValidClassIdent("_" + strings.Repeat("c", 63)) {
		t.Fatal("expected 64-byte class ident to be valid")
	}
	for _, bad := range []string{"", "9cls", "a:b", "_" + strings.Repeat("c", 64), "cls\xff"} {
		if isValidClassIdent(bad) {
			t.Fatalf("expected invalid class ident %q to be rejected", bad)
		}
	}

	// Unsafe JS keys (doc.go:68-70)
	for _, k := range []string{"__proto__", "constructor", "prototype"} {
		if !isUnsafeJSKey(k) {
			t.Fatalf("expected %q to be unsafe JS key", k)
		}
	}
	for _, k := range []string{"", "safe", "__proto__x", strings.Repeat("a", 40), "\xff"} {
		if isUnsafeJSKey(k) {
			t.Fatalf("expected %q not to be unsafe JS key", k)
		}
	}

	// Local paths (doc.go:73-94 cap 256, including Unicode ToLower & invalid UTF-8 parity)
	if !isSafeLocalPath("/") {
		t.Fatal("expected '/' to be safe local path")
	}
	if !isSafeLocalPath("/" + strings.Repeat("a", 255)) {
		t.Fatal("expected 256-byte local path to be safe")
	}
	if !isSafeLocalPath("/a/.../b?q=..") {
		t.Fatal("expected triple-dot segment and query '..' to be safe")
	}
	if !isSafeLocalPath("/raw/\xff/ok") {
		t.Fatal("expected 5f8549f parity for non-UTF-8 local path without traversal or scheme")
	}
	for _, bad := range []string{
		"",
		"relative/path",
		"/" + strings.Repeat("a", 256), // cap+1 = 257
		"//cdn.example.com/a.js",
		"/a/./b",
		"/a/../b",
		"/.",
		"/..",
		"/a/..?x=1",
		"/a/javascript:alert(1)",
		"/a/DATA:text/html",
		"/a/HTTP://x",
		"/a/HtTpS://x",
		"/a b",
		"/a\\b",
		"/a\nb",
	} {
		if isSafeLocalPath(bad) {
			t.Fatalf("expected unsafe local path %q to be rejected", bad)
		}
	}

	// Allowed HTML5 + SVG tag allowlist (dom_util.go:9-27, exact 70 tags)
	wantTags := strings.Fields(`
		main header footer nav section article aside div span p
		h1 h2 h3 h4 h5 h6 ul ol li dl dt dd a button label small strong
		em code pre time output progress meter details summary
		table caption thead tbody tfoot tr th td dialog form
		fieldset legend input textarea select option canvas
		svg g rect circle ellipse line polyline polygon path
		text tspan title desc defs marker linearGradient stop
	`)
	if len(wantTags) != 70 {
		t.Fatalf("expected 70 canonical tags, got %d", len(wantTags))
	}
	for _, tag := range wantTags {
		if !isAllowedHTMLOrSVGTag(tag) {
			t.Fatalf("expected tag %q to be allowed", tag)
		}
	}
	for _, bad := range []string{"", "script", "foreignObject", "animate", "use", "iframe", "lineargradient", "DIV", strings.Repeat("a", 33), "div\xff"} {
		if isAllowedHTMLOrSVGTag(bad) {
			t.Fatalf("expected tag %q to be disallowed", bad)
		}
	}

	// Attribute validation (dom_util.go:33-52)
	if err := validateAttrName("data-item_1", ir.Span{}); err != nil {
		t.Fatalf("unexpected error for valid attr: %v", err)
	}
	if err := validateAttrName("xlink:href", ir.Span{}); err != nil {
		t.Fatalf("unexpected error for valid svg attr: %v", err)
	}
	for _, synBad := range []string{"", "1bad", "bad name", strings.Repeat("a", 129), "a\xff"} {
		err := validateAttrName(synBad, ir.Span{})
		var d *ir.Diag
		if !errors.As(err, &d) || d.Code != ir.ErrSyntax {
			t.Fatalf("validateAttrName(%q) = %v, want ErrSyntax", synBad, err)
		}
	}
	for _, authBad := range []string{"onclick", "ONLOAD", "on", "srcdoc", "SRCDOC", "style", "Style", "__proto__", "constructor", "prototype"} {
		err := validateAttrName(authBad, ir.Span{})
		var d *ir.Diag
		if !errors.As(err, &d) || d.Code != ir.ErrAuth {
			t.Fatalf("validateAttrName(%q) = %v, want ErrAuth", authBad, err)
		}
	}
	for _, urlAttr := range []string{"href", "HREF", "src", "SRC", "action", "xlink:href", "XLINK:HREF"} {
		if err := validateAttrValue(urlAttr, "https://evil.example/x", ir.Span{}); err == nil {
			t.Fatalf("expected URL attr %q with external URL to fail", urlAttr)
		}
		if err := validateAttrValue(urlAttr, "/ok/path", ir.Span{}); err != nil {
			t.Fatalf("expected URL attr %q with safe local path to pass, got %v", urlAttr, err)
		}
	}

	// sanitizeDOMID (dom_util.go:54-68): empty, multi-byte UTF-8 rune count, 512/513 cap, invalid UTF-8
	if got := sanitizeDOMID(""); got != "id" {
		t.Fatalf("sanitizeDOMID(\"\") = %q, want \"id\"", got)
	}
	if got := sanitizeDOMID("aé🚀b"); got != "a__b" {
		t.Fatalf("sanitizeDOMID multi-byte rune parity: got %q, want \"a__b\"", got)
	}
	in512 := strings.Repeat("x", 512)
	if got := sanitizeDOMID(in512); got != in512 {
		t.Fatalf("sanitizeDOMID(512) mismatch: len=%d", len(got))
	}
	in513 := strings.Repeat("x", 512) + "!"
	if got := sanitizeDOMID(in513); got != strings.Repeat("x", 512)+"_" {
		t.Fatalf("sanitizeDOMID(513 fallback) mismatch: len=%d", len(got))
	}
	if got := sanitizeDOMID("a\xffb"); got != "a_b" {
		t.Fatalf("sanitizeDOMID invalid UTF-8 parity: got %q, want \"a_b\"", got)
	}
}

func TestWave5VirtualWindowAndLISBoundaries(t *testing.T) {
	// VirtualWindow defaults, clamping, and Int64 overflow safety
	w0 := ComputeVirtualWindow(-5, 0, -100, 0, 0, -2)
	if w0.TotalItems != 0 || w0.ItemHeightPX != 32 || w0.ViewportItems != 10 || w0.Overscan != 0 || w0.MaxItems != 1024 {
		t.Fatalf("unexpected default VirtualWindow: %+v", w0)
	}
	w1 := ComputeVirtualWindow(5000, 100, 999999, 40, 10, 2)
	if w1.TotalItems != 100 || w1.ScrollTopPX != 3600 || w1.StartIndex != 88 || w1.EndIndex != 100 || w1.TopSpacerPX != 3520 || w1.BottomSpacerPX != 0 {
		t.Fatalf("unexpected clamped VirtualWindow: %+v", w1)
	}
	// Extreme Int64 inputs must never panic or trap; must match fallback identically.
	wOvf := ComputeVirtualWindow(math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64)
	wRef := computeVirtualWindowFallback(math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64)
	if wOvf != wRef {
		t.Fatalf("overflow VirtualWindow drift: got %+v, want %+v", wOvf, wRef)
	}

	// ComputeLIS empty, all-negative, exact 512 cap, 513 fallback, deterministic parity
	if got := ComputeLIS(nil); got != nil {
		t.Fatalf("ComputeLIS(nil) = %#v, want nil", got)
	}
	if got := ComputeLIS([]int{-1, -2, -3}); got == nil || len(got) != 0 {
		t.Fatalf("ComputeLIS(all neg) = %#v, want non-nil empty slice", got)
	}
	seq512 := make([]int, 512)
	for i := range seq512 {
		seq512[i] = (i*37 + 13) % 97
		if i%11 == 0 {
			seq512[i] = -1
		}
	}
	if got, want := ComputeLIS(seq512), computeLISFallback(seq512); !reflect.DeepEqual(got, want) {
		t.Fatalf("ComputeLIS(512) drift:\ngot:  %v\nwant: %v", got, want)
	}
	seq513 := append(append([]int(nil), seq512...), 999)
	if got, want := ComputeLIS(seq513), computeLISFallback(seq513); !reflect.DeepEqual(got, want) {
		t.Fatalf("ComputeLIS(513 fallback) drift:\ngot:  %v\nwant: %v", got, want)
	}
}

func TestWave5GraphLayoutDeterminismCyclesAndCaps(t *testing.T) {
	// Empty graph
	empty, err := LayoutGraph(nil, nil, GraphLayoutOptions{})
	if err != nil {
		t.Fatalf("empty LayoutGraph error: %v", err)
	}
	if empty.Width != 216 || empty.Height != 100 || empty.CycleFound || len(empty.Nodes) != 0 {
		t.Fatalf("unexpected empty graph layout: %+v", empty)
	}

	// Self-loop + parallel edges + cycle
	nodes := []GraphNodeInput{
		{ID: "c", Label: "C", Status: "completed"},
		{ID: "a", Label: "A", Status: "running"},
		{ID: "b", Label: "B", Status: "failed", Provisional: true},
		{ID: "d", Label: "D", Status: "cancelled"},
	}
	edges := []GraphEdgeInput{
		{From: "a", To: "b", Label: "e2"},
		{From: "a", To: "b", Label: "e1"},
		{From: "b", To: "c"},
		{From: "c", To: "b"},
		{From: "d", To: "d"},
		{From: "missing", To: "a"},
	}
	gl, err := LayoutGraph(nodes, edges, DefaultGraphLayoutOptions())
	if err != nil {
		t.Fatalf("cycle/self-loop LayoutGraph failed: %v", err)
	}
	if !gl.CycleFound {
		t.Fatal("expected CycleFound=true for self-loop and 2-cycle")
	}
	if len(gl.Nodes) != 4 || len(gl.Edges) != 5 {
		t.Fatalf("unexpected counts: nodes=%d edges=%d", len(gl.Nodes), len(gl.Edges))
	}
	// Node "a" has inDeg 0 (layer 0) and relaxes edge a->b setting layer[b]=1; cycle nodes b,c,d then get maxL+1 = 2 (exact 5f8549f parity).
	if gl.Nodes[0].ID != "a" || gl.Nodes[0].Layer != 0 || gl.Nodes[0].Row != 0 {
		t.Fatalf("expected node 'a' at (0,0), got %+v", gl.Nodes[0])
	}
	for i, wantID := range []string{"b", "c", "d"} {
		pn := gl.Nodes[i+1]
		if pn.ID != wantID || pn.Layer != 2 || pn.Row != i {
			t.Fatalf("expected cycle node %q at (2,%d), got %+v", wantID, i, pn)
		}
	}

	// Exact cap (512 nodes, 2048 edges) succeeds; cap+1 fails with ErrBound.
	capNodes := make([]GraphNodeInput, MaxGraphNodes)
	for i := range capNodes {
		capNodes[i] = GraphNodeInput{ID: fmt.Sprintf("n%03d", i), Label: "N", Status: "queued"}
	}
	capEdges := make([]GraphEdgeInput, MaxGraphEdges)
	for i := range capEdges {
		u := i % (MaxGraphNodes - 1)
		v := u + 1
		capEdges[i] = GraphEdgeInput{From: capNodes[u].ID, To: capNodes[v].ID}
	}
	if glCap, err := LayoutGraph(capNodes, capEdges, DefaultGraphLayoutOptions()); err != nil || len(glCap.Nodes) != MaxGraphNodes {
		t.Fatalf("expected exact 512/2048 cap to succeed, got err=%v nodes=%d", err, len(glCap.Nodes))
	}
	if _, err := LayoutGraph(append(capNodes, GraphNodeInput{ID: "extra"}), nil, DefaultGraphLayoutOptions()); err == nil {
		t.Fatal("expected 513 nodes to fail ErrBound")
	}
	if _, err := LayoutGraph(capNodes, append(capEdges, GraphEdgeInput{From: "n000", To: "n001"}), DefaultGraphLayoutOptions()); err == nil {
		t.Fatal("expected 2049 edges to fail ErrBound")
	}

	// Status colors edge cases (oversized & invalid UTF-8)
	if f, s := graphStatusColors(strings.Repeat("x", 40), false); f != "#1e293b" || s != "#475569" {
		t.Fatalf("unexpected oversized status colors: %q %q", f, s)
	}
	if f, s := graphStatusColors("\xff", true); f != "#3b2f10" || s != "#f59e0b" {
		t.Fatalf("unexpected invalid UTF-8 provisional colors: %q %q", f, s)
	}
}

func TestWave5StreamVisibilityAndInterruptionRecovery(t *testing.T) {
	// Spec validation
	if _, err := NewStreamController(ir.UIStreamSpec{Name: "s", Transport: ir.StreamSSE, QueueLimit: 0}); err == nil {
		t.Fatal("expected QueueLimit=0 to fail")
	}
	if _, err := NewStreamController(ir.UIStreamSpec{Name: "s", Transport: ir.StreamTransport("grpc"), QueueLimit: 4}); err == nil {
		t.Fatal("expected invalid transport to fail")
	}
	ws, err := NewStreamController(ir.UIStreamSpec{Name: "ws_live", Transport: ir.StreamWS, QueueLimit: 4, SequenceOrdered: true})
	if err != nil {
		t.Fatalf("expected StreamWS ('websocket') to succeed: %v", err)
	}

	// Track externally visible committed state.
	var visible []uint64
	commitErr := errors.New("transient commit failure")

	// Phase 1: Interrupt BEFORE state becomes visible (commitFn fails on seq 2; seq 3 buffered out-of-order).
	if ok, r := ws.Enqueue(StreamEvent{Seq: 1, Epoch: 1}); !ok {
		t.Fatalf("enqueue seq 1 failed: %s", r)
	}
	if ok, r := ws.Enqueue(StreamEvent{Seq: 3, Epoch: 1}); !ok {
		t.Fatalf("enqueue seq 3 failed: %s", r)
	}
	if ok, r := ws.Enqueue(StreamEvent{Seq: 2, Epoch: 1}); !ok {
		t.Fatalf("enqueue seq 2 failed: %s", r)
	}
	committed, err := ws.Drain(func(ev StreamEvent) error {
		if ev.Seq == 2 {
			return commitErr // Interruption right before seq 2 becomes visible
		}
		visible = append(visible, ev.Seq)
		return nil
	})
	if !errors.Is(err, commitErr) {
		t.Fatalf("expected commitErr, got %v", err)
	}
	if len(committed) != 1 || committed[0].Seq != 1 || ws.Stats().LastCommittedSeq != 1 {
		t.Fatalf("visibility invariant broken before commit: committed=%+v stats=%+v", committed, ws.Stats())
	}

	// Disconnect discards uncommitted buffered frames; Reconnect returns resume cursor 2.
	ws.Disconnect()
	if ok, reason := ws.Enqueue(StreamEvent{Seq: 2, Epoch: 1}); ok || reason != "disconnected" {
		t.Fatalf("expected disconnected rejection, got ok=%v reason=%q", ok, reason)
	}
	resume := ws.Reconnect(2)
	if resume != 2 || ws.Stats().Epoch != 2 || ws.Stats().ReorderLen != 0 {
		t.Fatalf("unexpected reconnect state: resume=%d stats=%+v", resume, ws.Stats())
	}

	// Stale epoch frame from epoch 1 is rejected cleanly.
	if ok, reason := ws.Enqueue(StreamEvent{Seq: 2, Epoch: 1}); ok || reason != "stale_epoch" {
		t.Fatalf("expected stale_epoch rejection, got ok=%v reason=%q", ok, reason)
	}

	// Redeliver seq 2 and seq 3 on epoch 2 -> commits cleanly.
	ws.Enqueue(StreamEvent{Seq: 2, Epoch: 2})
	ws.Enqueue(StreamEvent{Seq: 3, Epoch: 2})
	committed, err = ws.Drain(func(ev StreamEvent) error {
		visible = append(visible, ev.Seq)
		return nil
	})
	if err != nil || len(committed) != 2 || ws.Stats().LastCommittedSeq != 3 {
		t.Fatalf("recovery drain failed: committed=%+v err=%v stats=%+v", committed, err, ws.Stats())
	}

	// Phase 2: Interrupt AFTER commit becomes visible (LastCommittedSeq == 3).
	ws.Disconnect()
	resume2 := ws.Reconnect(2) // newEpoch <= curEpoch must still advance epoch to 3
	if resume2 != 4 || ws.Stats().Epoch != 3 {
		t.Fatalf("expected epoch=3 resume=4, got epoch=%d resume=%d", ws.Stats().Epoch, resume2)
	}
	// Redelivering already-committed seq 2 & 3 on epoch 3 must be deduplicated idempotently!
	ws.Enqueue(StreamEvent{Seq: 2, Epoch: 3})
	ws.Enqueue(StreamEvent{Seq: 3, Epoch: 3})
	ws.Enqueue(StreamEvent{Seq: 4, Epoch: 3})
	committed, err = ws.Drain(func(ev StreamEvent) error {
		visible = append(visible, ev.Seq)
		return nil
	})
	if err != nil || len(committed) != 1 || committed[0].Seq != 4 {
		t.Fatalf("post-commit recovery failed: committed=%+v err=%v", committed, err)
	}
	if !reflect.DeepEqual(visible, []uint64{1, 2, 3, 4}) {
		t.Fatalf("final visible sequence inconsistent: %v", visible)
	}
	if ws.Stats().DuplicatesIgnored != 2 {
		t.Fatalf("expected 2 duplicates ignored, got %d", ws.Stats().DuplicatesIgnored)
	}

	// MaxUint64 boundary in uiw5.TryDecideStreamReconnect must never trap.
	rdec, err := uiw5.TryDecideStreamReconnect(false, math.MaxUint64, math.MaxUint64, 1)
	if err != nil || !rdec.Overflow {
		t.Fatalf("expected MaxUint64 reconnect overflow flag without trap, got dec=%+v err=%v", rdec, err)
	}
}

func TestWave5CSSPolicyParityAndBoundaries(t *testing.T) {
	// Verify every single allowed CSS property from 5f8549f css.go:59-95
	allProps := strings.Fields(`
		accent-color align-content align-items align-self animation animation-delay animation-direction animation-duration
		animation-fill-mode animation-iteration-count animation-name animation-play-state
		animation-timing-function appearance aspect-ratio backdrop-filter background background-color
		background-image background-position background-repeat background-size border border-bottom
		border-bottom-color border-bottom-left-radius border-bottom-right-radius border-bottom-style
		border-bottom-width border-collapse border-color border-inline border-inline-end border-inline-start
		border-left border-left-color border-left-style border-left-width border-radius border-right
		border-right-color border-right-style border-right-width border-spacing border-style border-top
		border-top-color border-top-left-radius border-top-right-radius border-top-style
		border-top-width border-width bottom box-shadow box-sizing caption-side caret-color clear clip clip-path color
		color-scheme column-count column-fill column-gap column-rule column-rule-color column-rule-style
		column-rule-width column-span column-width columns contain contain-intrinsic-size container
		container-name container-type content content-visibility cursor display empty-cells field-sizing fill
		fill-opacity filter flex flex-basis flex-direction flex-flow flex-grow flex-shrink flex-wrap float font
		font-family font-size font-style font-synthesis font-variant-ligatures font-variant-numeric font-weight
		gap grid grid-area grid-auto-columns grid-auto-flow grid-auto-rows grid-column grid-column-end
		grid-column-start grid-row grid-row-end grid-row-start grid-template grid-template-areas
		grid-template-columns grid-template-rows height image-rendering inset inset-block inset-block-end
		inset-block-start inset-inline inset-inline-end inset-inline-start isolation justify-content
		justify-items justify-self left letter-spacing line-height list-style margin margin-block
		margin-block-end margin-block-start margin-bottom margin-inline margin-inline-end margin-inline-start
		margin-left margin-right margin-top max-height max-width min-height min-width object-fit opacity order
		outline outline-color outline-offset outline-style outline-width overflow overflow-anchor overflow-wrap
		overflow-x overflow-y overscroll-behavior overscroll-behavior-x overscroll-behavior-y padding
		padding-block padding-block-end padding-block-start padding-bottom padding-inline padding-inline-end
		padding-inline-start padding-left padding-right padding-top place-content place-items place-self
		pointer-events position resize right rotate row-gap rx ry scale scroll-behavior scroll-margin
		scroll-margin-block scroll-margin-bottom scroll-margin-inline scroll-margin-left scroll-margin-right
		scroll-margin-top scroll-padding scroll-padding-block scroll-padding-bottom scroll-padding-inline
		scroll-padding-left scroll-padding-right scroll-padding-top scroll-snap-align scroll-snap-stop
		scroll-snap-type scrollbar-color scrollbar-gutter scrollbar-width shape-rendering stop-color
		stop-opacity stroke stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-opacity
		stroke-width tab-size table-layout text-align text-decoration text-overflow text-shadow text-transform
		text-underline-offset text-wrap top touch-action transform transform-box transform-origin transition
		transition-delay transition-duration transition-property transition-timing-function user-select
		vector-effect vertical-align visibility white-space width will-change word-break word-spacing
		writing-mode z-index
	`)
	for _, prop := range allProps {
		got, ok := normalizeCSSProperty(prop)
		if !ok || got != prop {
			t.Fatalf("normalizeCSSProperty(%q) = (%q, %v), want (%q, true)", prop, got, ok, prop)
		}
		under := strings.ReplaceAll(prop, "-", "_")
		gotU, okU := normalizeCSSProperty(under)
		if !okU || gotU != prop {
			t.Fatalf("normalizeCSSProperty(%q) = (%q, %v), want (%q, true)", under, gotU, okU, prop)
		}
	}
	for _, vp := range []string{"webkit_appearance", "-webkit-appearance", "webkit-backdrop-filter", "-webkit-line-clamp"} {
		got, ok := normalizeCSSProperty(vp)
		if !ok || !strings.HasPrefix(got, "-webkit-") {
			t.Fatalf("vendor prop %q failed: got (%q, %v)", vp, got, ok)
		}
	}
	if got, ok := normalizeTokenName("--" + strings.Repeat("a", 128)); !ok || len(got) != 130 {
		t.Fatalf("expected 130-byte custom prop to succeed, got (%d, %v)", len(got), ok)
	}
	if _, ok := normalizeTokenName("--" + strings.Repeat("a", 129)); ok {
		t.Fatal("expected 131-byte custom prop to fail")
	}

	// CSS local asset path cap 256 vs 257
	if !validCSSLocalAssetPath("/" + strings.Repeat("a", 255)) {
		t.Fatal("expected 256-byte CSS asset path to succeed")
	}
	if validCSSLocalAssetPath("/" + strings.Repeat("a", 256)) {
		t.Fatal("expected 257-byte CSS asset path to fail")
	}

	// CSS value: printable UTF-8, bidi/NEL rejection, depth 32 vs 33, >4096 fallback
	if !validCSSValue(`"héllo 🚀 日本語"`) {
		t.Fatal("expected printable UTF-8 quoted CSS value to pass")
	}
	for _, bad := range []string{
		`"bad\u202e"`,
		"\"bidi\u202eoverride\"",
		"\"nel\u0085ctrl\"", // rejected by unicode.IsPrint
		"url('https://evil.example/x.png')",
		"url('/a/../b.png')",
		"expression(alert(1))",
		"image-set('/a.png' 1x)",
		"calc(" + strings.Repeat("(", 32) + "1px" + strings.Repeat(")", 32) + ")", // depth 33
	} {
		if validCSSValue(bad) {
			t.Fatalf("expected unsafe CSS value %q to be rejected", bad)
		}
	}
	longValidVal := `"` + strings.Repeat("a", 4200) + `"`
	if !validCSSValue(longValidVal) {
		t.Fatal("expected >4096-byte valid CSS value fallback to succeed")
	}

	// Selector depth 8 accepted, depth 9 rejected, cap 4096 vs 4097
	sel8 := strings.Repeat(":is(", 8) + "div" + strings.Repeat(")", 8)
	sel9 := strings.Repeat(":is(", 9) + "div" + strings.Repeat(")", 9)
	if !validCSSSelector(sel8) {
		t.Fatalf("expected selector depth 8 to pass: %s", sel8)
	}
	if validCSSSelector(sel9) {
		t.Fatalf("expected selector depth 9 to fail: %s", sel9)
	}
	if !validCSSSelector("a" + strings.Repeat("b", 4095)) {
		t.Fatal("expected 4096-byte selector to pass")
	}
	if validCSSSelector("a" + strings.Repeat("b", 4096)) {
		t.Fatal("expected 4097-byte selector to fail")
	}

	// Keyframe selector boundaries without float
	for _, okKF := range []string{"from, to", "0%, 50.25%, 100%", "100.000%", strings.Repeat(" ", 0) + "0%," + strings.Repeat(" ", 1050) + "100%"} {
		if !validCSSKeyframeSelector(okKF) {
			t.Fatalf("expected keyframe selector len=%d to pass", len(okKF))
		}
	}
	for _, badKF := range []string{"", "100.001%", "101%", "-1%", "50.%"} {
		if validCSSKeyframeSelector(badKF) {
			t.Fatalf("expected invalid keyframe selector %q to fail", badKF)
		}
	}

	// Scope prefix boundary including invalid UTF-8 parity (:root\xff must NOT match :root)
	if got := scopeCSSSelector(":root.dark, html > body, :root\xff", "s1"); got != `[data-fari-scope="s1"].dark, [data-fari-scope="s1"] > body, [data-fari-scope="s1"] :root`+"\xff" {
		t.Fatalf("unexpected scopeCSSSelector result: %q", got)
	}

	// Hex escape boundaries
	if r, ok := parseCSSHexEscape("1F600"); !ok || r != '😀' {
		t.Fatalf("parseCSSHexEscape(1F600) = (%U, %v)", r, ok)
	}
	for _, badHex := range []string{"", "D800", "202E", "0085", "ZZZZ", "00110000"} {
		if r, ok := parseCSSHexEscape(badHex); ok {
			t.Fatalf("expected bad hex escape %q to fail, got %U", badHex, r)
		}
	}

	// Strip line comment >4096 fallback and quoted '#'
	if got := stripLineComment(`content = "a#b \"#c" # trailing`); got != `content = "a#b \"#c"` {
		t.Fatalf("stripLineComment got %q", got)
	}
	longLine := `content = "` + strings.Repeat("x", 4100) + `" # cmt`
	if got := stripLineComment(longLine); got != `content = "`+strings.Repeat("x", 4100)+`"` {
		t.Fatalf("stripLineComment long fallback mismatch: len=%d", len(got))
	}

	// Split selector list >128 parts preserves all parts verbatim
	many := make([]string, 135)
	for i := range many {
		many[i] = fmt.Sprintf(".c%d", i)
	}
	gotParts := splitCSSSelectorList(strings.Join(many, ", "))
	if !reflect.DeepEqual(gotParts, many) {
		t.Fatalf("splitCSSSelectorList(135 parts) len=%d, want 135", len(gotParts))
	}
}

func FuzzWave5UIPolicyNoPanic(f *testing.F) {
	f.Add("div", "/assets/app.png", ":is(.a, .b[data-x='1'])", int64(100), int64(32))
	f.Add("\xff\xfe", "//evil/..", "url('javascript:alert(1)')", int64(math.MaxInt64), int64(-1))
	f.Add(":root\xff", "/a/../b", `"bidi`+"\u202e"+`"`, int64(0), int64(0))
	f.Fuzz(func(t *testing.T, s1, s2, s3 string, n1, n2 int64) {
		_ = isValidScopeIdent(s1)
		_ = isValidDOMIdent(s1)
		_ = isValidClassIdent(s1)
		_ = isUnsafeJSKey(s1)
		_ = isSafeLocalPath(s2)
		_ = isAllowedHTMLOrSVGTag(s1)
		_ = validateAttrName(s1, ir.Span{})
		_ = validateAttrValue(s1, s2, ir.Span{})
		_ = sanitizeDOMID(s1)
		_ = ComputeVirtualWindow(int(n1), int(n2), int(n1), int(n2), int(n1), int(n2))

		_ = isCSSIdent(s1)
		_ = isFariIdent(s1)
		_ = isCSSCustomProp(s1)
		_, _ = normalizeTokenName(s1)
		_, _ = normalizeCSSProperty(s1)
		_ = validCSSLocalAssetPath(s2)
		_ = validCSSValue(s3)
		_ = validCSSMedia(s3)
		_ = validCSSContainer(s3)
		_ = validCSSSelector(s3)
		_ = splitCSSSelectorList(s3)
		_ = scopeCSSSelector(s3, "sc")
		_ = stripLineComment(s3)
		_, _ = parseCSSHexEscape(s1)
		_ = validCSSLayerName(s1)
		_ = validCSSKeyframeName(s1)
		_ = validCSSKeyframeSelector(s3)
		_ = validCSSPropertySyntax(s3)

		// Direct Try* entrypoints must never panic regardless of invalid UTF-8 or oversize.
		if _, err := uiw5.TryIsValidScopeIdent(s1); err != nil {
			_ = err.Error()
		}
		if _, err := cssw5.TryValidCssSelector(s3); err != nil {
			_ = err.Error()
		}
	})
}
