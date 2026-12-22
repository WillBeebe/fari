package ui

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildSharedSwiftUIProgram() *ir.Program {
	prog := ir.NewProgram("job_summary_swift")
	jobT := ir.TRecord("JobRow",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 64)},
		ir.FieldDecl{Name: "title", Type: ir.TUtf8(1, 128)},
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(1, 32)},
	)
	stateT := ir.TRecord("SummaryState",
		ir.FieldDecl{Name: "jobs", Type: ir.TSeq(ir.TNamed("JobRow"), 0, 64)},
		ir.FieldDecl{Name: "dialog_open", Type: ir.TBool()},
		ir.FieldDecl{Name: "banner", Type: ir.TUtf8(0, 128)},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "JobRow", Body: jobT},
		{Name: "SummaryState", Body: stateT},
	}

	prog.UIs = []ir.UISpec{{
		Name:          "job_summary",
		Interactive:   true,
		RootComponent: "SummaryRoot",
		EscapeHTML:    true,
		KeyboardNav:   true,
		ReducedMotion: true,
		Components: []ir.UIComponentSpec{{
			Name:          "SummaryRoot",
			StateType:     ir.TNamed("SummaryState"),
			KeyedPatching: true,
			InitExpr: &ir.Expr{
				Kind: ir.ExprRecord,
				Type: ir.TNamed("SummaryState"),
				Fields: []ir.FieldInit{
					{Name: "jobs", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: ir.TSeq(ir.TNamed("JobRow"), 0, 64)}},
					{Name: "dialog_open", Value: ir.EBool(false, ir.Span{})},
					{Name: "banner", Value: ir.EStr("Ready", 128, ir.Span{})},
				},
			},
			Derived: []ir.DerivedStateSpec{{
				Name:       "job_count",
				ResultType: ir.TUInt64(),
				Expr: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollSeqLen,
					Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}), Field: "jobs"},
					Type:   ir.TUInt64(),
				},
			}},
			Handlers: []ir.UIEventHandler{{
				EventName: "close_dialog",
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}),
					Fields: []ir.FieldInit{{Name: "dialog_open", Value: ir.EBool(false, ir.Span{})}},
					Type:   ir.TNamed("SummaryState"),
				},
			}},
			View: &ir.VNodeSpec{
				Kind:      ir.VNodeElement,
				Tag:       "main",
				AriaAttrs: map[string]string{"aria-label": "Job Summary"},
				Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeBoundText, Expr: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}), Field: "banner"}},
					{
						Kind: ir.VNodeTable,
						Table: &ir.TableSpec{
							Caption:    "Active Jobs",
							MaxRows:    64,
							RowsExpr:   &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}), Field: "jobs"},
							RowKeyExpr: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("row", ir.TNamed("JobRow"), ir.Span{}), Field: "id"},
							Columns: []ir.TableColumnSpec{
								{Key: "id", Header: "ID", Scope: "col"},
								{Key: "title", Header: "Title", Scope: "col"},
								{Key: "status", Header: "Status", Scope: "col"},
							},
						},
					},
					{
						Kind: ir.VNodeDialog,
						Dialog: &ir.DialogSpec{
							Title:        "Job Detail",
							OpenExpr:     &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}), Field: "dialog_open"},
							OnCloseEvent: "close_dialog",
							Modal:        true,
							FocusTrap:    true,
							Children:     []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "Inspector detail"}},
						},
					},
					{
						Kind: ir.VNodeForm,
						Form: &ir.FormSpec{
							OnSubmitEvent: "submit_job",
							SubmitLabel:   "Create Job",
							Fields: []ir.FormFieldSpec{
								{Name: "title", Label: "Title", InputType: "text", ValueType: ir.TUtf8(1, 64), Required: true},
								{Name: "notes", Label: "Notes", InputType: "textarea", ValueType: ir.TUtf8(0, 256)},
								{Name: "dry_run", Label: "Dry Run", InputType: "checkbox", ValueType: ir.TBool()},
							},
						},
					},
				},
			},
		}},
	}}
	return prog
}

func TestCompileSwiftUISharedSubset(t *testing.T) {
	prog := buildSharedSwiftUIProgram()
	out, err := CompileSwiftUI(prog, SwiftUIOptions{Namespace: "JobSummaryUI"})
	if err != nil {
		t.Fatalf("CompileSwiftUI failed: %v", err)
	}
	if !out.Admission.Admitted {
		t.Fatalf("expected caps.TargetSwiftUI admission")
	}
	src := string(out.Swift)
	for _, want := range []string{
		"import SwiftUI",
		"public enum JobSummaryUI: Sendable {",
		"public struct JobRow: Identifiable, Equatable, Codable, Sendable",
		"public struct SummaryState: Equatable, Codable, Sendable",
		"public struct SummaryRootView: View",
		"@Environment(\\.accessibilityReduceMotion) private var reduceMotion",
		"public var jobCount: UInt64 { UInt64(state.jobs.count) }",
		"ForEach(Array(state.jobs.prefix(64).enumerated())",
		`Text("Job Detail").font(.title2).accessibilityAddTraits(.isHeader)`,
		`TextField("Title", text: .constant(""))`,
		`TextEditor(text: .constant(""))`,
		`Toggle("Dry Run", isOn: .constant(false))`,
		`.accessibilityLabel("Job Summary")`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("SwiftUI output missing %q\n--- SWIFT ---\n%s", want, src)
		}
	}
}

func TestCompileSwiftUIRejectsNonSubsetFeatures(t *testing.T) {
	// 1. Reject VNodeSVG
	pSVG := buildSharedSwiftUIProgram()
	pSVG.UIs[0].Components[0].View.Children = append(pSVG.UIs[0].Components[0].View.Children, &ir.VNodeSpec{
		Kind: ir.VNodeSVG,
		SVG:  &ir.SVGSpec{Width: 200, Height: 100, ViewBox: "0 0 200 100", MaxElements: 64},
	})
	if _, err := CompileSwiftUI(pSVG, SwiftUIOptions{}); err == nil {
		t.Errorf("expected SwiftUI to reject VNodeSVG")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Errorf("expected ErrTarget for VNodeSVG, got %v", err)
	}

	// 2. Reject VNodeCanvas
	pCanvas := buildSharedSwiftUIProgram()
	pCanvas.UIs[0].Components[0].View.Children = append(pCanvas.UIs[0].Components[0].View.Children, &ir.VNodeSpec{
		Kind:   ir.VNodeCanvas,
		Canvas: &ir.CanvasSpec{Width: 200, Height: 100, MaxOps: 64},
	})
	if _, err := CompileSwiftUI(pCanvas, SwiftUIOptions{}); err == nil {
		t.Errorf("expected SwiftUI to reject VNodeCanvas")
	}

	// 3. Reject VNodeVirtualList
	pVL := buildSharedSwiftUIProgram()
	pVL.UIs[0].Components[0].View.Children = append(pVL.UIs[0].Components[0].View.Children, &ir.VNodeSpec{
		Kind: ir.VNodeVirtualList,
		VirtualList: &ir.VirtualListSpec{
			ItemsExpr:     &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("SummaryState"), ir.Span{}), Field: "jobs"},
			KeyExpr:       &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("item", ir.TNamed("JobRow"), ir.Span{}), Field: "id"},
			ItemVar:       "item",
			ItemHeightPX:  28,
			ViewportItems: 8,
			Overscan:      2,
			MaxItems:      64,
			Template:      &ir.VNodeSpec{Kind: ir.VNodeText, Text: "row"},
		},
	})
	if _, err := CompileSwiftUI(pVL, SwiftUIOptions{}); err == nil {
		t.Errorf("expected SwiftUI to reject VNodeVirtualList")
	}

	// 4. Reject UIStreamSpec
	pStream := buildSharedSwiftUIProgram()
	pStream.UIs[0].Streams = []ir.UIStreamSpec{{
		Name: "events", Transport: ir.StreamSSE, Channel: "jobs.events", QueueLimit: 16, SequenceOrdered: true,
	}}
	if _, err := CompileSwiftUI(pStream, SwiftUIOptions{}); err == nil {
		t.Errorf("expected SwiftUI to reject UIStreamSpec")
	}

	// 5. Reject StyleSheetSpec
	pCSS := buildSharedSwiftUIProgram()
	pCSS.UIs[0].Styles = []ir.StyleSheetSpec{{
		Name: "s", Scope: "sc", Rules: []ir.StyleRuleSpec{{Selector: ".x", Properties: map[string]string{"color": "red"}}},
	}}
	if _, err := CompileSwiftUI(pCSS, SwiftUIOptions{}); err == nil {
		t.Errorf("expected SwiftUI to reject StyleSheetSpec")
	}
}
