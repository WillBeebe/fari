package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// buildJobInspectorProgram constructs the P4/P5 Durable Job Service Live Graph &
// Replay Inspector as a fully verified Fari 5 Application IR program.
func buildJobInspectorProgram(interactive bool) *ir.Program {
	prog := ir.NewProgram("durable_job_inspector")
	sp := ir.Span{File: "job_inspector.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}

	payloadT := ir.TRecord("StreamPayload",
		ir.FieldDecl{Name: "title", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "parent_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "progress", Type: ir.TInt64()},
		ir.FieldDecl{Name: "summary", Type: ir.TUtf8(0, 128)},
	)
	streamEvT := ir.TRecord("StreamEventRec",
		ir.FieldDecl{Name: "seq", Type: ir.TInt64()},
		ir.FieldDecl{Name: "epoch", Type: ir.TInt64()},
		ir.FieldDecl{Name: "event_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "kind", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "provisional", Type: ir.TBool()},
		ir.FieldDecl{Name: "supersedes_seq", Type: ir.TInt64()},
		ir.FieldDecl{Name: "timestamp_ms", Type: ir.TInt64()},
		ir.FieldDecl{Name: "payload", Type: ir.TNamed("StreamPayload")},
	)
	jobT := ir.TRecord("JobNode",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "title", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "provisional", Type: ir.TBool()},
		ir.FieldDecl{Name: "progress", Type: ir.TInt64()},
		ir.FieldDecl{Name: "preview_text", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "parent_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "updated_seq", Type: ir.TInt64()},
	)
	replayT := ir.TRecord("ReplayEntry",
		ir.FieldDecl{Name: "event_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "seq", Type: ir.TInt64()},
		ir.FieldDecl{Name: "epoch", Type: ir.TInt64()},
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "kind", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "summary", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "provisional", Type: ir.TBool()},
	)
	formSubmitT := ir.TRecord("NewJobForm",
		ir.FieldDecl{Name: "title", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "priority", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "notes", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "dry_run", Type: ir.TBool()},
	)
	stateT := ir.TRecord("InspectorState",
		ir.FieldDecl{Name: "jobs", Type: ir.TSeq(ir.TNamed("JobNode"), 0, 64)},
		ir.FieldDecl{Name: "replay_log", Type: ir.TSeq(ir.TNamed("ReplayEntry"), 0, 128)},
		ir.FieldDecl{Name: "selected_job_id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "dialog_open", Type: ir.TBool()},
		ir.FieldDecl{Name: "scroll_top_px", Type: ir.TInt64()},
		ir.FieldDecl{Name: "status_banner", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "last_seq", Type: ir.TInt64()},
	)

	prog.Types = []ir.TypeDecl{
		{Name: "StreamPayload", Body: payloadT, Span: sp},
		{Name: "StreamEventRec", Body: streamEvT, Span: sp},
		{Name: "JobNode", Body: jobT, Span: sp},
		{Name: "ReplayEntry", Body: replayT, Span: sp},
		{Name: "NewJobForm", Body: formSubmitT, Span: sp},
		{Name: "InspectorState", Body: stateT, Span: sp},
	}

	tJob := ir.TNamed("JobNode")
	tJobSeq := ir.TSeq(tJob, 0, 64)
	tJobSeq65 := ir.TSeq(tJob, 0, 65)
	tReplay := ir.TNamed("ReplayEntry")
	tReplaySeq := ir.TSeq(tReplay, 0, 128)
	tReplaySeq129 := ir.TSeq(tReplay, 0, 129)
	tState := ir.TNamed("InspectorState")
	tEv := ir.TNamed("StreamEventRec")
	tPayload := ir.TNamed("StreamPayload")
	tForm := ir.TNamed("NewJobForm")

	field := func(target *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: target, Field: name, Type: typ, Span: sp}
	}
	eqStr := func(a, b *ir.Expr) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrEq, Target: a, Args: []*ir.Expr{b}, Type: ir.TBool(), Span: sp}
	}

	// Pure shared validator function: rejects titles starting with "BAD:".
	validateTitleFn := ir.FuncDecl{
		Name:   "validate_job_title",
		Export: true,
		Params: []ir.ParamDecl{{Name: "title", Type: ir.TUtf8(0, 128), Span: sp}},
		Return: ir.TBool(),
		Body: &ir.Expr{
			Kind:    ir.ExprUnary,
			UnaryOp: ir.OpNot,
			Value: &ir.Expr{
				Kind:     ir.ExprStringOp,
				StringOp: ir.StrStartsWith,
				Target:   ir.EVar("title", ir.TUtf8(0, 128), sp),
				Args:     []*ir.Expr{ir.EStr("BAD:", 128, sp)},
				Type:     ir.TBool(),
				Span:     sp,
			},
			Type: ir.TBool(),
			Span: sp,
		},
		Span: sp,
	}

	// Pure bounded fold helper: counts jobs with a matching status.
	countByStatusFn := ir.FuncDecl{
		Name: "count_jobs_by_status",
		Params: []ir.ParamDecl{
			{Name: "jobs", Type: tJobSeq, Span: sp},
			{Name: "want", Type: ir.TUtf8(0, 32), Span: sp},
		},
		Return: ir.TInt64(),
		Body: &ir.Expr{
			Kind:     ir.ExprFold,
			Target:   ir.EVar("jobs", tJobSeq, sp),
			Init:     ir.EInt(0, ir.TInt64(), sp),
			AccVar:   "acc",
			ElemVar:  "j",
			MaxSteps: 64,
			Step: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: eqStr(field(ir.EVar("j", tJob, sp), "status", ir.TUtf8(0, 32)), ir.EVar("want", ir.TUtf8(0, 32), sp)),
				Then: &ir.Expr{
					Kind:  ir.ExprBinary,
					BinOp: ir.OpAdd,
					Left:  ir.EVar("acc", ir.TInt64(), sp),
					Right: ir.EInt(1, ir.TInt64(), sp),
					Type:  ir.TInt64(),
					Span:  sp,
				},
				Else: ir.EVar("acc", ir.TInt64(), sp),
				Type: ir.TInt64(),
				Span: sp,
			},
			Type: ir.TInt64(),
			Span: sp,
		},
		Span: sp,
	}

	// Pure bounded fold helper: counts jobs currently showing provisional previews.
	countProvisionalFn := ir.FuncDecl{
		Name:   "count_provisional_jobs",
		Params: []ir.ParamDecl{{Name: "jobs", Type: tJobSeq, Span: sp}},
		Return: ir.TInt64(),
		Body: &ir.Expr{
			Kind:     ir.ExprFold,
			Target:   ir.EVar("jobs", tJobSeq, sp),
			Init:     ir.EInt(0, ir.TInt64(), sp),
			AccVar:   "acc",
			ElemVar:  "j",
			MaxSteps: 64,
			Step: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: field(ir.EVar("j", tJob, sp), "provisional", ir.TBool()),
				Then: &ir.Expr{
					Kind:  ir.ExprBinary,
					BinOp: ir.OpAdd,
					Left:  ir.EVar("acc", ir.TInt64(), sp),
					Right: ir.EInt(1, ir.TInt64(), sp),
					Type:  ir.TInt64(),
					Span:  sp,
				},
				Else: ir.EVar("acc", ir.TInt64(), sp),
				Type: ir.TInt64(),
				Span: sp,
			},
			Type: ir.TInt64(),
			Span: sp,
		},
		Span: sp,
	}

	// Pure helper: bounded ring append for replay_log (capped at 128 items).
	appendBoundedLogFn := ir.FuncDecl{
		Name: "append_bounded_log",
		Params: []ir.ParamDecl{
			{Name: "logs", Type: tReplaySeq, Span: sp},
			{Name: "entry", Type: tReplay, Span: sp},
		},
		Return: tReplaySeq,
		Body: &ir.Expr{
			Kind: ir.ExprLet,
			Name: "grown",
			Value: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqAppend,
				Target: ir.EVar("logs", tReplaySeq, sp),
				Args:   []*ir.Expr{ir.EVar("entry", tReplay, sp)},
				Type:   tReplaySeq129,
				Span:   sp,
			},
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: &ir.Expr{
					Kind:  ir.ExprBinary,
					BinOp: ir.OpGt,
					Left: &ir.Expr{
						Kind:   ir.ExprCollectionOp,
						CollOp: ir.CollSeqLen,
						Target: ir.EVar("grown", tReplaySeq129, sp),
						Type:   ir.TUInt64(),
						Span:   sp,
					},
					Right: ir.EUInt(128, ir.TUInt64(), sp),
					Type:  ir.TBool(),
					Span:  sp,
				},
				Then: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollSeqSlice,
					Target: ir.EVar("grown", tReplaySeq129, sp),
					Args:   []*ir.Expr{ir.EUInt(1, ir.TUInt64(), sp), ir.EUInt(129, ir.TUInt64(), sp)},
					Type:   tReplaySeq,
					Span:   sp,
				},
				Else: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollSeqSlice,
					Target: ir.EVar("grown", tReplaySeq129, sp),
					Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(128, ir.TUInt64(), sp)},
					Type:   tReplaySeq,
					Span:   sp,
				},
				Type: tReplaySeq,
				Span: sp,
			},
			Type: tReplaySeq,
			Span: sp,
		},
		Span: sp,
	}

	// Pure helper: updates one job given a stream event (enforcing cancellation finality
	// and provisional preview replacement).
	updateOneJobFn := ir.FuncDecl{
		Name: "update_one_job",
		Params: []ir.ParamDecl{
			{Name: "j", Type: tJob, Span: sp},
			{Name: "ev", Type: tEv, Span: sp},
		},
		Return: tJob,
		Body: &ir.Expr{
			Kind: ir.ExprIf,
			Cond: eqStr(field(ir.EVar("j", tJob, sp), "id", ir.TUtf8(0, 64)), field(ir.EVar("ev", tEv, sp), "job_id", ir.TUtf8(0, 64))),
			Then: &ir.Expr{
				// Terminal cancellation invariant: once cancelled, ignore late provisional or progress updates.
				Kind: ir.ExprIf,
				Cond: eqStr(field(ir.EVar("j", tJob, sp), "status", ir.TUtf8(0, 32)), ir.EStr("cancelled", 32, sp)),
				Then: ir.EVar("j", tJob, sp),
				Else: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EVar("j", tJob, sp),
					Fields: []ir.FieldInit{
						{Name: "status", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "status", ir.TUtf8(0, 32))},
						{Name: "provisional", Value: field(ir.EVar("ev", tEv, sp), "provisional", ir.TBool())},
						{Name: "progress", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "progress", ir.TInt64())},
						{Name: "preview_text", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "summary", ir.TUtf8(0, 128))},
						{Name: "updated_seq", Value: field(ir.EVar("ev", tEv, sp), "seq", ir.TInt64())},
					},
					Type: tJob,
					Span: sp,
				},
				Type: tJob,
				Span: sp,
			},
			Else: ir.EVar("j", tJob, sp),
			Type: tJob,
			Span: sp,
		},
		Span: sp,
	}

	// Pure helper: applies a committed stream event to InspectorState.
	applyStreamEventFn := ir.FuncDecl{
		Name: "apply_stream_event",
		Params: []ir.ParamDecl{
			{Name: "st", Type: tState, Span: sp},
			{Name: "ev", Type: tEv, Span: sp},
		},
		Return: tState,
		Body: &ir.Expr{
			Kind: ir.ExprLet,
			Name: "next_jobs",
			Value: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: eqStr(field(ir.EVar("ev", tEv, sp), "kind", ir.TUtf8(0, 64)), ir.EStr("job_submitted", 64, sp)),
				Then: &ir.Expr{
					Kind: ir.ExprLet,
					Name: "grown_jobs",
					Value: &ir.Expr{
						Kind:   ir.ExprCollectionOp,
						CollOp: ir.CollSeqAppend,
						Target: field(ir.EVar("st", tState, sp), "jobs", tJobSeq),
						Args: []*ir.Expr{{
							Kind: ir.ExprRecord,
							Type: tJob,
							Fields: []ir.FieldInit{
								{Name: "id", Value: field(ir.EVar("ev", tEv, sp), "job_id", ir.TUtf8(0, 64))},
								{Name: "title", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "title", ir.TUtf8(0, 128))},
								{Name: "status", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "status", ir.TUtf8(0, 32))},
								{Name: "provisional", Value: field(ir.EVar("ev", tEv, sp), "provisional", ir.TBool())},
								{Name: "progress", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "progress", ir.TInt64())},
								{Name: "preview_text", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "summary", ir.TUtf8(0, 128))},
								{Name: "parent_id", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "parent_id", ir.TUtf8(0, 64))},
								{Name: "updated_seq", Value: field(ir.EVar("ev", tEv, sp), "seq", ir.TInt64())},
							},
							Span: sp,
						}},
						Type: tJobSeq65,
						Span: sp,
					},
					Body: &ir.Expr{
						Kind:   ir.ExprCollectionOp,
						CollOp: ir.CollSeqSlice,
						Target: ir.EVar("grown_jobs", tJobSeq65, sp),
						Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(64, ir.TUInt64(), sp)},
						Type:   tJobSeq,
						Span:   sp,
					},
					Type: tJobSeq,
					Span: sp,
				},
				Else: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollSeqMap,
					Target: field(ir.EVar("st", tState, sp), "jobs", tJobSeq),
					Closure: &ir.Expr{
						Kind:       ir.ExprMakeClosure,
						ClosureTag: "map_job",
						Once:       false,
						Captures:   []ir.CaptureBinding{{Name: "ev", Type: tEv, Value: ir.EVar("ev", tEv, sp), Span: sp}},
						Params:     []ir.ParamDecl{{Name: "j", Type: tJob, Span: sp}},
						Body: &ir.Expr{
							Kind: ir.ExprCall,
							Name: "update_one_job",
							Args: []*ir.Expr{ir.EVar("j", tJob, sp), ir.EVar("ev", tEv, sp)},
							Type: tJob,
							Span: sp,
						},
						Type: ir.TClosure("map_job", []*ir.Type{tJob}, tJob, nil, 1024, false),
						Span: sp,
					},
					Type: tJobSeq,
					Span: sp,
				},
				Type: tJobSeq,
				Span: sp,
			},
			Body: &ir.Expr{
				Kind:   ir.ExprRecordUpdate,
				Target: ir.EVar("st", tState, sp),
				Fields: []ir.FieldInit{
					{Name: "jobs", Value: ir.EVar("next_jobs", tJobSeq, sp)},
					{Name: "replay_log", Value: &ir.Expr{
						Kind: ir.ExprCall,
						Name: "append_bounded_log",
						Args: []*ir.Expr{
							field(ir.EVar("st", tState, sp), "replay_log", tReplaySeq),
							{
								Kind: ir.ExprRecord,
								Type: tReplay,
								Fields: []ir.FieldInit{
									{Name: "event_id", Value: field(ir.EVar("ev", tEv, sp), "event_id", ir.TUtf8(0, 64))},
									{Name: "seq", Value: field(ir.EVar("ev", tEv, sp), "seq", ir.TInt64())},
									{Name: "epoch", Value: field(ir.EVar("ev", tEv, sp), "epoch", ir.TInt64())},
									{Name: "job_id", Value: field(ir.EVar("ev", tEv, sp), "job_id", ir.TUtf8(0, 64))},
									{Name: "kind", Value: field(ir.EVar("ev", tEv, sp), "kind", ir.TUtf8(0, 64))},
									{Name: "summary", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "summary", ir.TUtf8(0, 128))},
									{Name: "provisional", Value: field(ir.EVar("ev", tEv, sp), "provisional", ir.TBool())},
								},
								Span: sp,
							},
						},
						Type: tReplaySeq,
						Span: sp,
					}},
					{Name: "status_banner", Value: field(field(ir.EVar("ev", tEv, sp), "payload", tPayload), "summary", ir.TUtf8(0, 128))},
					{Name: "last_seq", Value: field(ir.EVar("ev", tEv, sp), "seq", ir.TInt64())},
				},
				Type: tState,
				Span: sp,
			},
			Type: tState,
			Span: sp,
		},
		Span: sp,
	}

	prog.Functions = []ir.FuncDecl{
		validateTitleFn,
		countByStatusFn,
		countProvisionalFn,
		appendBoundedLogFn,
		updateOneJobFn,
		applyStreamEventFn,
	}

	// Initial state includes adversarial XSS payloads in job titles to test SSR & JS escaping from step 0!
	initJobs := &ir.Expr{
		Kind: ir.ExprSeqLit,
		Type: tJobSeq,
		Args: []*ir.Expr{
			{
				Kind: ir.ExprRecord, Type: tJob, Span: sp,
				Fields: []ir.FieldInit{
					{Name: "id", Value: ir.EStr("job-a", 64, sp)},
					{Name: "title", Value: ir.EStr(`Ingest </script><script>alert(1)</script>`, 128, sp)},
					{Name: "status", Value: ir.EStr("completed", 32, sp)},
					{Name: "provisional", Value: ir.EBool(false, sp)},
					{Name: "progress", Value: ir.EInt(100, ir.TInt64(), sp)},
					{Name: "preview_text", Value: ir.EStr("Finalized", 128, sp)},
					{Name: "parent_id", Value: ir.EStr("", 64, sp)},
					{Name: "updated_seq", Value: ir.EInt(0, ir.TInt64(), sp)},
				},
			},
			{
				Kind: ir.ExprRecord, Type: tJob, Span: sp,
				Fields: []ir.FieldInit{
					{Name: "id", Value: ir.EStr("job-b", 64, sp)},
					{Name: "title", Value: ir.EStr(`Verify "><img src=x onerror=alert(1)>`, 128, sp)},
					{Name: "status", Value: ir.EStr("running", 32, sp)},
					{Name: "provisional", Value: ir.EBool(false, sp)},
					{Name: "progress", Value: ir.EInt(20, ir.TInt64(), sp)},
					{Name: "preview_text", Value: ir.EStr("Running checks", 128, sp)},
					{Name: "parent_id", Value: ir.EStr("job-a", 64, sp)},
					{Name: "updated_seq", Value: ir.EInt(0, ir.TInt64(), sp)},
				},
			},
		},
		Span: sp,
	}

	initExpr := &ir.Expr{
		Kind: ir.ExprRecord,
		Type: tState,
		Fields: []ir.FieldInit{
			{Name: "jobs", Value: initJobs},
			{Name: "replay_log", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: tReplaySeq, Span: sp}},
			{Name: "selected_job_id", Value: ir.EStr("job-a", 64, sp)},
			{Name: "dialog_open", Value: ir.EBool(false, sp)},
			{Name: "scroll_top_px", Value: ir.EInt(0, ir.TInt64(), sp)},
			{Name: "status_banner", Value: ir.EStr("Inspector initialized", 128, sp)},
			{Name: "last_seq", Value: ir.EInt(0, ir.TInt64(), sp)},
		},
		Span: sp,
	}

	stVar := ir.EVar("state", tState, sp)
	derived := []ir.DerivedStateSpec{
		{
			Name:       "total_jobs",
			ResultType: ir.TUInt64(),
			Expr:       &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: field(stVar, "jobs", tJobSeq), Type: ir.TUInt64(), Span: sp},
			Span:       sp,
		},
		{
			Name:       "completed_count",
			ResultType: ir.TInt64(),
			Expr:       &ir.Expr{Kind: ir.ExprCall, Name: "count_jobs_by_status", Args: []*ir.Expr{field(stVar, "jobs", tJobSeq), ir.EStr("completed", 32, sp)}, Type: ir.TInt64(), Span: sp},
			Span:       sp,
		},
		{
			Name:       "cancelled_count",
			ResultType: ir.TInt64(),
			Expr:       &ir.Expr{Kind: ir.ExprCall, Name: "count_jobs_by_status", Args: []*ir.Expr{field(stVar, "jobs", tJobSeq), ir.EStr("cancelled", 32, sp)}, Type: ir.TInt64(), Span: sp},
			Span:       sp,
		},
		{
			Name:       "provisional_count",
			ResultType: ir.TInt64(),
			Expr:       &ir.Expr{Kind: ir.ExprCall, Name: "count_provisional_jobs", Args: []*ir.Expr{field(stVar, "jobs", tJobSeq)}, Type: ir.TInt64(), Span: sp},
			Span:       sp,
		},
		{
			Name:       "log_count",
			ResultType: ir.TUInt64(),
			Expr:       &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: field(stVar, "replay_log", tReplaySeq), Type: ir.TUInt64(), Span: sp},
			Span:       sp,
		},
	}

	var handlers []ir.UIEventHandler
	var streams []ir.UIStreamSpec
	if interactive {
		handlers = []ir.UIEventHandler{
			{
				EventName: "stream_event",
				ParamName: "ev",
				ParamType: tEv,
				Body: &ir.Expr{
					Kind: ir.ExprCall,
					Name: "apply_stream_event",
					Args: []*ir.Expr{stVar, ir.EVar("ev", tEv, sp)},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
			{
				EventName: "select_job",
				ParamName: "job_id",
				ParamType: ir.TUtf8(0, 64),
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{Name: "selected_job_id", Value: ir.EVar("job_id", ir.TUtf8(0, 64), sp)}},
					Type:   tState,
					Span:   sp,
				},
				Span: sp,
			},
			{
				EventName: "open_dialog",
				ParamName: "job_id",
				ParamType: ir.TUtf8(0, 64),
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{
						{Name: "selected_job_id", Value: ir.EVar("job_id", ir.TUtf8(0, 64), sp)},
						{Name: "dialog_open", Value: ir.EBool(true, sp)},
					},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
			{
				EventName: "close_dialog",
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{Name: "dialog_open", Value: ir.EBool(false, sp)}},
					Type:   tState,
					Span:   sp,
				},
				Span: sp,
			},
			{
				EventName: "reverse_jobs",
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name: "jobs",
						Value: &ir.Expr{
							Kind:   ir.ExprCollectionOp,
							CollOp: ir.CollSeqReverse,
							Target: field(stVar, "jobs", tJobSeq),
							Type:   tJobSeq,
							Span:   sp,
						},
					}},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
			{
				EventName: "submit_job",
				ParamName: "form",
				ParamType: tForm,
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{
						{Name: "status_banner", Value: field(ir.EVar("form", tForm, sp), "title", ir.TUtf8(0, 128))},
					},
					Type: tState,
					Span: sp,
				},
				Span: sp,
			},
		}
		streams = []ir.UIStreamSpec{
			{
				Name:            "job_events",
				Transport:       ir.StreamSSE,
				Channel:         "jobs.events",
				EventType:       tEv,
				QueueLimit:      32,
				SequenceOrdered: true,
				ReconnectMS:     500,
				Span:            sp,
			},
			{
				Name:            "graph_sync",
				Transport:       ir.StreamWS,
				Channel:         "jobs.graph",
				EventType:       tEv,
				QueueLimit:      32,
				SequenceOrdered: true,
				ReconnectMS:     500,
				Span:            sp,
			},
		}
	}

	view := &ir.VNodeSpec{
		Kind:      ir.VNodeElement,
		Tag:       "main",
		Classes:   []string{"inspector-shell"},
		AriaAttrs: map[string]string{"aria-label": "Durable Job Graph and Replay Inspector"},
		Children: []*ir.VNodeSpec{
			{
				Kind:    ir.VNodeElement,
				Tag:     "header",
				Classes: []string{"inspector-header"},
				Children: []*ir.VNodeSpec{
					{Kind: ir.VNodeElement, Tag: "h1", Children: []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "Durable Job Graph & Replay Inspector"}}},
					{Kind: ir.VNodeComponent, Component: "InspectorBadge", Span: sp},
					{Kind: ir.VNodeElement, Tag: "p", Classes: []string{"banner"}, AriaAttrs: map[string]string{"aria-live": "polite"}, Children: []*ir.VNodeSpec{
						{Kind: ir.VNodeBoundText, Expr: field(stVar, "status_banner", ir.TUtf8(0, 128))},
					}},
				},
			},
			{
				Kind:    ir.VNodeTable,
				Classes: []string{"job-table"},
				Table: &ir.TableSpec{
					Caption:    "Durable Job Execution Table",
					RowsExpr:   field(stVar, "jobs", tJobSeq),
					RowKeyExpr: field(ir.EVar("row", tJob, sp), "id", ir.TUtf8(0, 64)),
					MaxRows:    64,
					Columns: []ir.TableColumnSpec{
						{Key: "id", Header: "Job ID", Scope: "col"},
						{Key: "title", Header: "Title", Scope: "col"},
						{Key: "status", Header: "Status", Scope: "col"},
						{Key: "progress", Header: "Progress", Scope: "col"},
						{Key: "preview_text", Header: "Preview", Scope: "col"},
					},
					Span: sp,
				},
			},
			{
				Kind:      ir.VNodeSVG,
				Classes:   []string{"job-dag-svg"},
				AriaAttrs: map[string]string{"aria-label": "Live Job Dependency Graph"},
				SVG: &ir.SVGSpec{
					Width:       720,
					Height:      320,
					MaxElements: 512,
					Span:        sp,
				},
			},
			{
				Kind:      ir.VNodeCanvas,
				Classes:   []string{"job-dag-canvas"},
				AriaAttrs: map[string]string{"aria-label": "Live Job Canvas Graph"},
				Canvas: &ir.CanvasSpec{
					Width:  720,
					Height: 320,
					MaxOps: 1024,
					Span:   sp,
				},
			},
			{
				Kind:      ir.VNodeVirtualList,
				Classes:   []string{"replay-list"},
				AriaAttrs: map[string]string{"aria-label": "Replay Event Log"},
				VirtualList: &ir.VirtualListSpec{
					ItemsExpr:     field(stVar, "replay_log", tReplaySeq),
					KeyExpr:       field(ir.EVar("entry", tReplay, sp), "event_id", ir.TUtf8(0, 64)),
					ItemVar:       "entry",
					ItemHeightPX:  28,
					ViewportItems: 8,
					Overscan:      2,
					MaxItems:      128,
					Template: &ir.VNodeSpec{
						Kind:    ir.VNodeElement,
						Tag:     "div",
						Classes: []string{"replay-row"},
						Children: []*ir.VNodeSpec{
							{Kind: ir.VNodeBoundText, Expr: field(ir.EVar("entry", tReplay, sp), "summary", ir.TUtf8(0, 128))},
						},
					},
					Span: sp,
				},
			},
			{
				Kind:    ir.VNodeForm,
				Classes: []string{"submit-job-form"},
				Form: &ir.FormSpec{
					OnSubmitEvent: "submit_job",
					SubmitLabel:   "Queue Job",
					Fields: []ir.FormFieldSpec{
						{Name: "title", Label: "Job Title", InputType: "text", ValueType: ir.TUtf8(3, 128), ValidatorFn: "validate_job_title", Required: true, Span: sp},
						{Name: "priority", Label: "Priority", InputType: "select", ValueType: ir.TUtf8(1, 32), Span: sp},
						{Name: "notes", Label: "Operator Notes", InputType: "textarea", ValueType: ir.TUtf8(0, 128), Span: sp},
						{Name: "dry_run", Label: "Dry Run", InputType: "checkbox", ValueType: ir.TBool(), Span: sp},
					},
					Span: sp,
				},
			},
			{
				Kind:    ir.VNodeDialog,
				Classes: []string{"job-detail-dialog"},
				Dialog: &ir.DialogSpec{
					Title:        "Job Replay Details",
					OpenExpr:     field(stVar, "dialog_open", ir.TBool()),
					OnCloseEvent: "close_dialog",
					Modal:        true,
					FocusTrap:    true,
					Children: []*ir.VNodeSpec{
						{Kind: ir.VNodeElement, Tag: "p", Children: []*ir.VNodeSpec{
							{Kind: ir.VNodeBoundText, Expr: field(stVar, "selected_job_id", ir.TUtf8(0, 64))},
						}},
					},
					Span: sp,
				},
			},
		},
		Span: sp,
	}

	style := ir.StyleSheetSpec{
		Name:                 "inspector_css",
		Scope:                "job_inspector",
		ReducedMotionSupport: true,
		Tokens: map[string]string{
			"surface": "#0b1120",
			"glyph":   `"✓ →"`,
		},
		Rules: []ir.StyleRuleSpec{
			{
				Selector: ".inspector-shell",
				Properties: map[string]string{
					"display":          "grid",
					"place-content":    "start stretch",
					"columns":          "2 320px",
					"writing-mode":     "horizontal-tb",
					"scroll-snap-type": "y mandatory",
				},
				Span: sp,
			},
			{
				Selector: ".replay-row",
				Properties: map[string]string{
					"scroll-snap-align": "start",
					"place-self":        "stretch start",
				},
				Span: sp,
			},
			{
				Selector: "&:hover",
				Properties: map[string]string{
					"background-color": "#1e293b",
				},
				Span: sp,
			},
		},
		Span: sp,
	}

	prog.UIs = []ir.UISpec{{
		Name:          "durable_job_inspector",
		Interactive:   interactive,
		RootComponent: "JobInspector",
		Components: []ir.UIComponentSpec{
			{
				Name:          "JobInspector",
				StateType:     tState,
				InitExpr:      initExpr,
				Derived:       derived,
				Handlers:      handlers,
				View:          view,
				KeyedPatching: true,
				Span:          sp,
			},
			{
				Name:          "InspectorBadge",
				StateType:     ir.TUtf8(0, 32),
				InitExpr:      ir.EStr("P5-LIVE", 32, sp),
				KeyedPatching: true,
				View: &ir.VNodeSpec{
					Kind:    ir.VNodeElement,
					Tag:     "span",
					Classes: []string{"badge"},
					Children: []*ir.VNodeSpec{
						{Kind: ir.VNodeBoundText, Expr: ir.EVar("state", ir.TUtf8(0, 32), sp)},
					},
					Span: sp,
				},
				Span: sp,
			},
		},
		Streams:       streams,
		Styles:        []ir.StyleSheetSpec{style},
		Routes:        []ir.UIRouteSpec{{Path: "/", Component: "JobInspector", Title: "Durable Job Graph & Replay Inspector", Span: sp}},
		EscapeHTML:    true,
		KeyboardNav:   true,
		ReducedMotion: false,
		Span:          sp,
	}}
	return prog
}

func TestStaticSSRScriptSrcNoneAndInteractiveOptInGate(t *testing.T) {
	// 1. Static SSR compiles with script-src 'none', zero <script>, zero client JS, and full XSS escaping.
	staticProg := buildJobInspectorProgram(false)
	out, err := CompileWebUI(staticProg, CompileOptions{})
	if err != nil {
		t.Fatalf("CompileWebUI(static): %v", err)
	}
	if out.Interactive {
		t.Fatalf("expected Interactive=false")
	}
	if !strings.Contains(out.CSP, "script-src 'none'") {
		t.Fatalf("static SSR CSP missing script-src 'none': %q", out.CSP)
	}
	if len(out.ClientJS) != 0 || out.ClientJSPath != "" {
		t.Fatalf("static SSR unexpectedly emitted ClientJS")
	}
	htmlStr := string(out.HTML)
	if strings.Contains(htmlStr, "<script") || strings.Contains(htmlStr, "<img") {
		t.Fatalf("static SSR HTML contains unescaped <script> or <img> tag:\n%s", htmlStr)
	}
	if strings.Contains(htmlStr, "data-fari-on-") || strings.Contains(htmlStr, "data-fari-submit=") || strings.Contains(htmlStr, "data-fari-action=") {
		t.Fatalf("static SSR HTML contains interactive event attributes:\n%s", htmlStr)
	}
	for _, want := range []string{
		`script-src &#39;none&#39;`,
		`<caption>Durable Job Execution Table</caption>`,
		`<th scope="col">Job ID</th>`,
		`Ingest &lt;/script&gt;&lt;script&gt;alert(1)&lt;/script&gt;`,
		`Verify &#34;&gt;&lt;img src=x onerror=alert(1)&gt;`,
		`<textarea id="field_submit_job_notes" name="notes"`,
		`<dialog id="dialog_Job_Replay_Details" role="dialog"`,
		`data-fari-virtual="true"`,
		`<svg width="720" height="320"`,
		`<canvas width="720" height="320"`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("static SSR HTML missing %q", want)
		}
	}

	// 2. Interactive UI MUST fail closed when AllowInteractive is false.
	interProg := buildJobInspectorProgram(true)
	if _, err := CompileWebUI(interProg, CompileOptions{AllowInteractive: false}); err == nil {
		t.Fatalf("expected CompileWebUI to reject Interactive=true without AllowInteractive=true")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for missing AllowInteractive opt-in, got %v", err)
	}

	// 3. Unescaped HTML UI MUST fail closed.
	badEscape := buildJobInspectorProgram(false)
	badEscape.UIs[0].EscapeHTML = false
	if _, err := CompileWebUI(badEscape, CompileOptions{}); err == nil {
		t.Fatalf("expected CompileWebUI to reject EscapeHTML=false")
	}

	// 4. Interactive opt-in emits clean ES2022 JS with ZERO forbidden primitives or network escape hatches.
	interOut, err := CompileWebUI(interProg, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI(interactive): %v", err)
	}
	if !interOut.Interactive || len(interOut.ClientJS) == 0 {
		t.Fatalf("expected interactive ClientJS output")
	}
	if !strings.Contains(interOut.CSP, "script-src 'self'") || strings.Contains(interOut.CSP, "unsafe-inline") || strings.Contains(interOut.CSP, "unsafe-eval") {
		t.Fatalf("weak interactive CSP: %q", interOut.CSP)
	}
	jsSrc := string(interOut.ClientJS)
	for _, forbidden := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write",
		"eval(", "new Function(", "fetch(", "XMLHttpRequest", "new EventSource", "new WebSocket",
	} {
		if strings.Contains(jsSrc, forbidden) {
			t.Fatalf("emitted interactive ClientJS contains forbidden primitive %q", forbidden)
		}
	}

	// 5. Verify TargetWebUI admits the full interactive program while TargetSwiftUI rejects it.
	if adm, diags := caps.Admit(interProg, caps.TargetWebUI); !adm.Admitted || diags.HasErrors() {
		t.Fatalf("TargetWebUI failed to admit inspector program: %v", diags)
	}
	if adm, _ := caps.Admit(interProg, caps.TargetSwiftUI); adm.Admitted {
		t.Fatalf("expected TargetSwiftUI to reject inspector program with SVG/Canvas/VirtualList/Streams/CSS")
	}
}

func makeStreamEv(seq, epoch uint64, kind, jobID, title, parentID, status, summary string, progress int64, provisional bool, supersedes uint64) StreamEvent {
	return StreamEvent{
		Seq:           seq,
		Epoch:         epoch,
		EventID:       fmt.Sprintf("ev-%d-%d", epoch, seq),
		Kind:          kind,
		JobID:         jobID,
		Provisional:   provisional,
		SupersedesSeq: supersedes,
		TimestampMS:   int64(1700000000000 + seq*100),
		Payload: VRecord(map[string]Value{
			"title":     VStr(title),
			"parent_id": VStr(parentID),
			"status":    VStr(status),
			"progress":  VInt(progress),
			"summary":   VStr(summary),
		}),
	}
}

func TestEndToEndLiveJobGraphAndReplayInspectorGoSSRvsGJS(t *testing.T) {
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		if _, statErr := os.Stat("/usr/bin/gjs"); statErr == nil {
			gjsPath = "/usr/bin/gjs"
		} else {
			t.Fatalf("required /usr/bin/gjs runtime not found: %v", err)
		}
	}

	prog := buildJobInspectorProgram(true)
	compiled, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI: %v", err)
	}

	// Run identical 13-stage scenario in Go SSR Engine and collect canonical ViewModels.
	eng, err := NewEngine(prog, "durable_job_inspector", CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	sseStream, ok := eng.Stream("job_events")
	if !ok {
		t.Fatalf("missing job_events SSE stream")
	}
	wsStream, ok := eng.Stream("graph_sync")
	if !ok {
		t.Fatalf("missing graph_sync WS stream")
	}

	type checkpoint struct {
		Stage string     `json:"stage"`
		VM    *ViewModel `json:"vm"`
	}
	var goCheckpoints []checkpoint
	captureGo := func(stage string) *PatchPlan {
		vm, plan, err := eng.RenderViewModel()
		if err != nil {
			t.Fatalf("Go RenderViewModel(%s): %v", stage, err)
		}
		goCheckpoints = append(goCheckpoints, checkpoint{Stage: stage, VM: vm})
		return plan
	}

	// Stage 0: Initial state
	captureGo("00_initial")

	// Stage 1: Normal SSE events (seq 1..3)
	ev1 := makeStreamEv(1, 1, "job_submitted", "job-c", "Compile Stage", "job-b", "queued", "Queued job-c", 0, false, 0)
	ev2 := makeStreamEv(2, 1, "job_started", "job-c", "Compile Stage", "job-b", "running", "Started job-c", 25, false, 0)
	ev3 := makeStreamEv(3, 1, "job_progress", "job-b", "", "", "running", "job-b at 60%", 60, false, 0)
	sseStream.Enqueue(ev1)
	sseStream.Enqueue(ev2)
	sseStream.Enqueue(ev3)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("01_normal_stream")

	// Stage 1b: Explicit WebSocket stream channel (graph_sync) delivers independent graph sync event
	wsEv1 := makeStreamEv(1, 1, "job_progress", "job-b", "", "", "running", "WS graph sync tick", 65, false, 0)
	wsEv1.EventID = "ws-1-1"
	wsStream.Enqueue(wsEv1)
	if _, err := eng.DrainStream("graph_sync", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("01b_ws_stream_sync")

	// Stage 2: Out-of-order (seq 5 before seq 4 -> buffered; then seq 4 arrives -> both commit in order!)
	ev5 := makeStreamEv(5, 1, "job_progress", "job-c", "", "", "running", "job-c at 75%", 75, false, 0)
	ev4 := makeStreamEv(4, 1, "job_progress", "job-c", "", "", "running", "job-c at 50%", 50, false, 0)
	sseStream.Enqueue(ev5)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("02a_ooo_buffered")
	sseStream.Enqueue(ev4)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("02b_ooo_flushed")

	// Stage 3: Interruption BEFORE commit visibility + Reconnect(epoch=2)
	ev7pre := makeStreamEv(7, 1, "job_progress", "job-c", "", "", "running", "job-c at 90%", 90, false, 0)
	sseStream.Enqueue(ev7pre)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	sseStream.Disconnect()
	resume2 := sseStream.Reconnect(2)
	if resume2 != 6 {
		t.Fatalf("expected resume cursor 6 after pre-commit disconnect, got %d", resume2)
	}
	// Stale epoch=1 event must be ignored.
	sseStream.Enqueue(makeStreamEv(6, 1, "job_progress", "job-c", "", "", "running", "stale", 1, false, 0))
	ev6 := makeStreamEv(6, 2, "job_submitted", "job-d", "Publish Artifact", "job-c", "queued", "Queued job-d", 0, false, 0)
	ev7 := makeStreamEv(7, 2, "job_progress", "job-c", "", "", "running", "job-c at 90%", 90, false, 0)
	sseStream.Enqueue(ev6)
	sseStream.Enqueue(ev7)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("03_reconnect_pre_commit")

	// Stage 4: Interruption AFTER commit visibility + Reconnect(epoch=3) with duplicate replay (seq 7, 8, 9)
	ev8 := makeStreamEv(8, 2, "job_completed", "job-c", "", "", "completed", "job-c completed", 100, false, 0)
	sseStream.Enqueue(ev8)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	sseStream.Disconnect()
	resume3 := sseStream.Reconnect(3)
	if resume3 != 9 {
		t.Fatalf("expected resume cursor 9 after post-commit disconnect, got %d", resume3)
	}
	// Replay seq 7, 8 (duplicates) + fresh seq 9.
	sseStream.Enqueue(makeStreamEv(7, 3, "job_progress", "job-c", "", "", "running", "dup7", 90, false, 0))
	sseStream.Enqueue(makeStreamEv(8, 3, "job_completed", "job-c", "", "", "completed", "dup8", 100, false, 0))
	ev9 := makeStreamEv(9, 3, "job_started", "job-d", "", "", "running", "Started job-d", 10, false, 0)
	sseStream.Enqueue(ev9)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("04_reconnect_post_commit_dedup")

	// Stage 5: Corrected preview (seq 10 provisional -> seq 11 authoritative replacement)
	ev10 := makeStreamEv(10, 3, "job_preview", "job-d", "", "", "provisional", "Preview: 55% (est)", 55, true, 0)
	sseStream.Enqueue(ev10)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("05a_provisional_preview")

	ev11 := makeStreamEv(11, 3, "job_completed", "job-d", "", "", "completed", "Corrected: 100% verified", 100, false, 10)
	sseStream.Enqueue(ev11)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("05b_corrected_preview")

	// Stage 6: Cancellation + late provisional suppression on cancelled job-b
	ev12 := makeStreamEv(12, 3, "job_cancelled", "job-b", "", "", "cancelled", "Cancelled job-b", 60, false, 0)
	ev13 := makeStreamEv(13, 3, "job_preview", "job-b", "", "", "provisional", "Late zombie preview", 99, true, 0)
	sseStream.Enqueue(ev12)
	sseStream.Enqueue(ev13)
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("06_cancelled_and_late_suppressed")

	// Stage 7: Keyboard nav + Modal dialog focus trap + Escape focus restore
	jobKeys := []string{"job-a", "job-b", "job-c", "job-d"}
	dlgKeys := []string{"dlg-summary", "dlg-close"}
	if err := eng.HandleKeyboard("ArrowDown", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	if err := eng.HandleKeyboard("Enter", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	if err := eng.HandleKeyboard("Tab", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	captureGo("07a_dialog_focus_trap")
	if err := eng.HandleKeyboard("Escape", false, jobKeys, dlgKeys); err != nil {
		t.Fatal(err)
	}
	captureGo("07b_dialog_escape_restore")

	// Stage 8: Keyed list reorder while focused on job-b
	if err := eng.Dispatch("reverse_jobs", VUnit()); err != nil {
		t.Fatal(err)
	}
	reorderPlan := captureGo("08_keyed_reorder_focus")
	if reorderPlan == nil || !reorderPlan.PreservedFocus || reorderPlan.ActiveFocusKey != "job-b" {
		t.Fatalf("expected keyed reorder to preserve focus on job-b, got plan=%+v", reorderPlan)
	}

	// Stage 9: Shared client/server form validation (invalid empty, invalid validator, valid with XSS payload)
	var formSpec *ir.FormSpec
	for _, ch := range prog.UIs[0].Components[0].View.Children {
		if ch.Form != nil {
			formSpec = ch.Form
		}
	}
	ok1, errs1, err := eng.ValidateAndSubmitForm(formSpec, map[string]string{"title": "", "priority": "high", "notes": "hello", "dry_run": "true"})
	if err != nil || ok1 || errs1["title"] == "" {
		t.Fatalf("expected empty title validation error, got ok=%v errs=%v err=%v", ok1, errs1, err)
	}
	ok2, errs2, err := eng.ValidateAndSubmitForm(formSpec, map[string]string{"title": "BAD:injected", "priority": "med", "notes": "n", "dry_run": "false"})
	if err != nil || ok2 || errs2["title"] == "" {
		t.Fatalf("expected validator_fn rejection for BAD:, got ok=%v errs=%v err=%v", ok2, errs2, err)
	}
	captureGo("09a_form_invalid")

	ok3, errs3, err := eng.ValidateAndSubmitForm(formSpec, map[string]string{
		"title":    `Safe <script>alert("xss")</script> Job`,
		"priority": "high",
		"notes":    `Textarea line 1 & <b>escaped</b>`,
		"dry_run":  "true",
	})
	if err != nil || !ok3 || len(errs3) != 0 {
		t.Fatalf("expected valid form submission, got ok=%v errs=%v err=%v", ok3, errs3, err)
	}
	captureGo("09b_form_valid")

	// Stage 10: Reduced motion toggle
	eng.SetReducedMotion(true)
	captureGo("10_reduced_motion")

	// Stage 11: Bounded memory & virtual list stress (200 stream events + 40-event single burst overflow + scroll)
	seqCursor := uint64(14)
	for batch := 0; batch < 10; batch++ {
		for j := 0; j < 20; j++ {
			sseStream.Enqueue(makeStreamEv(seqCursor, 3, "job_progress", "job-a", "", "", "completed", fmt.Sprintf("Log #%d", seqCursor), 100, false, 0))
			seqCursor++
		}
		if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
			t.Fatal(err)
		}
	}
	// Overflow burst: 40 events at once into QueueLimit=32 -> 8 dropped deterministically!
	for j := 0; j < 40; j++ {
		sseStream.Enqueue(makeStreamEv(seqCursor, 3, "job_progress", "job-a", "", "", "completed", fmt.Sprintf("Burst #%d", seqCursor), 100, false, 0))
		seqCursor++
	}
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	eng.SetScrollTop(280)
	captureGo("11_bounded_memory_virtual_scroll")

	// Stage 12: Cancel stream channel -> late deliveries rejected cleanly
	sseStream.Cancel()
	sseStream.Enqueue(makeStreamEv(9999, 3, "job_progress", "job-a", "", "", "failed", "After cancel", 0, false, 0))
	if _, err := eng.DrainStream("job_events", "stream_event"); err != nil {
		t.Fatal(err)
	}
	captureGo("12_stream_cancelled")

	// Verify final Go SSR HTML escaping on XSS banner/title/notes!
	finalVM := goCheckpoints[len(goCheckpoints)-1].VM
	finalHTML, err := RenderHTMLDocument(finalVM, HTMLDocumentOptions{Title: "Inspector", JSPath: compiled.ClientJSPath, CSP: compiled.CSP})
	if err != nil {
		t.Fatalf("RenderHTMLDocument(final): %v", err)
	}
	finalHTMLStr := string(finalHTML)
	if strings.Contains(finalHTMLStr, "<script>alert") || strings.Contains(finalHTMLStr, "<img src=x") || strings.Contains(finalHTMLStr, "<b>escaped</b>") {
		t.Fatalf("unescaped XSS found in final Go SSR HTML")
	}
	if !strings.Contains(finalHTMLStr, `data-reduced-motion="true"`) {
		t.Fatalf("final Go SSR HTML missing data-reduced-motion=true")
	}

	// Verify Go memory bounds invariants!
	if finalVM.Memory.RetainedLogEvents > 128 {
		t.Fatalf("Go replay log exceeded bounded cap 128: got %d", finalVM.Memory.RetainedLogEvents)
	}
	if finalVM.Memory.VirtualVisible > 12 {
		t.Fatalf("Go virtual list rendered too many visible items (want <= 12): got %d", finalVM.Memory.VirtualVisible)
	}
	if finalVM.Streams["job_events"].DroppedCount != 8 {
		t.Fatalf("expected exactly 8 dropped overflow events, got %d", finalVM.Streams["job_events"].DroppedCount)
	}

	// Now execute the EXACT SAME 13-stage scenario in /usr/bin/gjs -m against compiled.ClientJS!
	jsDir := t.TempDir()
	appPath := filepath.Join(jsDir, "app.mjs")
	if err := os.WriteFile(appPath, compiled.ClientJS, 0600); err != nil {
		t.Fatal(err)
	}

	harnessJS := `
import * as mod from './app.mjs';

// Minimal zero-innerHTML, namespace-aware W3C DOM implementation to prove real DOM patching,
// SVG namespace fidelity (createElementNS), node identity reuse, focus retention, XSS textContent safety,
// and bounded DOM node counts in gjs.
const HTML_NS = 'http://www.w3.org/1999/xhtml';
const SVG_NS = 'http://www.w3.org/2000/svg';

class MiniNode {
  constructor(tagName, text, namespaceURI) {
    this.tagName = tagName;
    this.namespaceURI = namespaceURI || null;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
    this._text = text || '';
    this._focused = false;
  }
  get textContent() { return this._text; }
  set textContent(v) { this._text = String(v); }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.childNodes.push(child);
    return child;
  }
  insertBefore(child, ref) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    if (!ref) { this.childNodes.push(child); return child; }
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) this.childNodes.push(child);
    else this.childNodes.splice(idx, 0, child);
    return child;
  }
  removeChild(child) {
    const idx = this.childNodes.indexOf(child);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    child.parentNode = null;
    return child;
  }
  focus() {
    doc.activeElement = this;
    this._focused = true;
  }
}

const doc = {
  activeElement: null,
  createElement: (tag) => new MiniNode(String(tag).toUpperCase(), '', HTML_NS),
  createElementNS: (ns, tag) => new MiniNode(ns === SVG_NS ? String(tag) : String(tag).toUpperCase(), '', ns),
  createTextNode: (txt) => new MiniNode('#TEXT', String(txt), null),
};

function findFirstByTag(node, tagLower) {
  if (!node) return null;
  if (node.tagName && node.tagName.toLowerCase() === tagLower) return node;
  for (const ch of (node.childNodes || [])) {
    const f = findFirstByTag(ch, tagLower);
    if (f) return f;
  }
  return null;
}

function assertSVGSubtreeNamespaces(rootDom, expectedNodes, expectedEdges) {
  const svg = findFirstByTag(rootDom, 'svg');
  if (!svg) throw new Error('missing root <svg> element in DOM');
  if (svg.namespaceURI !== SVG_NS) {
    throw new Error('root <svg> has wrong namespaceURI: ' + svg.namespaceURI);
  }
  let rectCount = 0;
  let textCount = 0;
  let pathCount = 0;
  let groupCount = 0;
  function walk(node) {
    for (const ch of (node.childNodes || [])) {
      if (ch.tagName === '#TEXT') continue;
      if (ch.namespaceURI !== SVG_NS) {
        throw new Error('SVG descendant <' + ch.tagName + '> has non-SVG namespaceURI: ' + ch.namespaceURI);
      }
      const lower = ch.tagName.toLowerCase();
      if (lower === 'rect') rectCount++;
      if (lower === 'text') textCount++;
      if (lower === 'path') pathCount++;
      if (lower === 'g') groupCount++;
      walk(ch);
    }
  }
  walk(svg);
  if (rectCount < expectedNodes || textCount < expectedNodes) {
    throw new Error('expected >= ' + expectedNodes + ' SVG rect/text nodes, got rect=' + rectCount + ' text=' + textCount);
  }
  if (pathCount < expectedEdges) {
    throw new Error('expected >= ' + expectedEdges + ' SVG path edges, got path=' + pathCount);
  }
  if (groupCount < 2 + expectedNodes) {
    throw new Error('expected SVG <g> groups for edges/nodes, got ' + groupCount);
  }
  const mainEl = findFirstByTag(rootDom, 'main');
  if (!mainEl || mainEl.namespaceURI !== HTML_NS) {
    throw new Error('expected HTML <main> namespaceURI=' + HTML_NS + ', got ' + (mainEl && mainEl.namespaceURI));
  }
}

function findByKey(node, key) {
  if (!node) return null;
  if (node.attrs && node.attrs['data-fari-key'] === key) return node;
  for (const ch of (node.childNodes || [])) {
    const f = findByKey(ch, key);
    if (f) return f;
  }
  return null;
}

function mkEv(seq, epoch, kind, job_id, title, parent_id, status, summary, progress, provisional, supersedes_seq) {
  return {
    seq, epoch,
    event_id: 'ev-' + epoch + '-' + seq,
    kind, job_id, provisional, supersedes_seq,
    timestamp_ms: 1700000000000 + seq * 100,
    payload: { title, parent_id, status, progress, summary },
  };
}

// Verify strict JSON & prototype-pollution defenses inside gjs.
for (const bad of ['{"__proto__":{"pwn":1}}', '{"a":{"constructor":{"prototype":{"pwn":1}}}}', '{"x":1,"x":2}']) {
  let caught = false;
  try { mod.parseStrictJSON(bad); } catch { caught = true; }
  if (!caught) throw new Error('parseStrictJSON accepted ' + bad);
}
if (({}).pwn !== undefined) throw new Error('prototype polluted');

const rootContainer = doc.createElement('div');
const app = mod.createApp();
const checkpoints = [];
function snap(stage) {
  checkpoints.push({ stage, vm: app.getViewModel() });
}

// Stage 0
app.mount(rootContainer, doc);
assertSVGSubtreeNamespaces(app.getRootDOM(), 2, 1);
snap('00_initial');

// Stage 1: Normal SSE events
app.enqueueStream('job_events', mkEv(1, 1, 'job_submitted', 'job-c', 'Compile Stage', 'job-b', 'queued', 'Queued job-c', 0, false, 0));
app.enqueueStream('job_events', mkEv(2, 1, 'job_started', 'job-c', 'Compile Stage', 'job-b', 'running', 'Started job-c', 25, false, 0));
app.enqueueStream('job_events', mkEv(3, 1, 'job_progress', 'job-b', '', '', 'running', 'job-b at 60%', 60, false, 0));
app.drainStream('job_events', 'stream_event');
snap('01_normal_stream');

// Stage 1b: WebSocket stream channel (graph_sync)
const wsEv1 = mkEv(1, 1, 'job_progress', 'job-b', '', '', 'running', 'WS graph sync tick', 65, false, 0);
wsEv1.event_id = 'ws-1-1';
app.enqueueStream('graph_sync', wsEv1);
app.drainStream('graph_sync', 'stream_event');
snap('01b_ws_stream_sync');

// Stage 2: Out-of-order
app.enqueueStream('job_events', mkEv(5, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 75%', 75, false, 0));
app.drainStream('job_events', 'stream_event');
snap('02a_ooo_buffered');
app.enqueueStream('job_events', mkEv(4, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 50%', 50, false, 0));
app.drainStream('job_events', 'stream_event');
snap('02b_ooo_flushed');

// Stage 3: Interruption BEFORE commit visibility + Reconnect(epoch=2)
app.enqueueStream('job_events', mkEv(7, 1, 'job_progress', 'job-c', '', '', 'running', 'job-c at 90%', 90, false, 0));
app.drainStream('job_events', 'stream_event');
app.disconnectStream('job_events');
const resume2 = app.reconnectStream('job_events', 2);
if (resume2 !== 6) throw new Error('expected resume2=6 got ' + resume2);
app.enqueueStream('job_events', mkEv(6, 1, 'job_progress', 'job-c', '', '', 'running', 'stale', 1, false, 0));
app.enqueueStream('job_events', mkEv(6, 2, 'job_submitted', 'job-d', 'Publish Artifact', 'job-c', 'queued', 'Queued job-d', 0, false, 0));
app.enqueueStream('job_events', mkEv(7, 2, 'job_progress', 'job-c', '', '', 'running', 'job-c at 90%', 90, false, 0));
app.drainStream('job_events', 'stream_event');
snap('03_reconnect_pre_commit');

// Stage 4: Interruption AFTER commit visibility + Reconnect(epoch=3) with duplicates
app.enqueueStream('job_events', mkEv(8, 2, 'job_completed', 'job-c', '', '', 'completed', 'job-c completed', 100, false, 0));
app.drainStream('job_events', 'stream_event');
app.disconnectStream('job_events');
const resume3 = app.reconnectStream('job_events', 3);
if (resume3 !== 9) throw new Error('expected resume3=9 got ' + resume3);
app.enqueueStream('job_events', mkEv(7, 3, 'job_progress', 'job-c', '', '', 'running', 'dup7', 90, false, 0));
app.enqueueStream('job_events', mkEv(8, 3, 'job_completed', 'job-c', '', '', 'completed', 'dup8', 100, false, 0));
app.enqueueStream('job_events', mkEv(9, 3, 'job_started', 'job-d', '', '', 'running', 'Started job-d', 10, false, 0));
app.drainStream('job_events', 'stream_event');
snap('04_reconnect_post_commit_dedup');

// Stage 5: Corrected preview
app.enqueueStream('job_events', mkEv(10, 3, 'job_preview', 'job-d', '', '', 'provisional', 'Preview: 55% (est)', 55, true, 0));
app.drainStream('job_events', 'stream_event');
snap('05a_provisional_preview');
app.enqueueStream('job_events', mkEv(11, 3, 'job_completed', 'job-d', '', '', 'completed', 'Corrected: 100% verified', 100, false, 10));
app.drainStream('job_events', 'stream_event');
snap('05b_corrected_preview');

// Stage 6: Cancellation + late provisional suppression
app.enqueueStream('job_events', mkEv(12, 3, 'job_cancelled', 'job-b', '', '', 'cancelled', 'Cancelled job-b', 60, false, 0));
app.enqueueStream('job_events', mkEv(13, 3, 'job_preview', 'job-b', '', '', 'provisional', 'Late zombie preview', 99, true, 0));
app.drainStream('job_events', 'stream_event');
snap('06_cancelled_and_late_suppressed');

// Stage 7: Keyboard nav + modal focus trap + Escape focus restore
const jobKeys = ['job-a', 'job-b', 'job-c', 'job-d'];
const dlgKeys = ['dlg-summary', 'dlg-close'];
app.handleKeyboard('ArrowDown', false, jobKeys, dlgKeys);
app.handleKeyboard('Enter', false, jobKeys, dlgKeys);
app.handleKeyboard('Tab', false, jobKeys, dlgKeys);
snap('07a_dialog_focus_trap');
app.handleKeyboard('Escape', false, jobKeys, dlgKeys);
snap('07b_dialog_escape_restore');

// Stage 8: Keyed reorder while focused on job-b -> verify exact DOM node identity preserved!
const rowBefore = findByKey(app.getRootDOM(), 'job-b');
if (!rowBefore) throw new Error('job-b row not found in DOM before reorder');
rowBefore.focus();
app.dispatch('reverse_jobs', null);
const rowAfter = findByKey(app.getRootDOM(), 'job-b');
if (rowBefore !== rowAfter) throw new Error('keyed reorder destroyed DOM node identity for job-b');
if (doc.activeElement !== rowBefore) throw new Error('keyed reorder lost focus on job-b DOM node');
snap('08_keyed_reorder_focus');

// Stage 9: Shared form validation
const f1 = app.validateAndSubmitForm('submit_job', { title: '', priority: 'high', notes: 'hello', dry_run: 'true' });
if (f1.ok) throw new Error('expected empty title rejection');
const f2 = app.validateAndSubmitForm('submit_job', { title: 'BAD:injected', priority: 'med', notes: 'n', dry_run: 'false' });
if (f2.ok) throw new Error('expected validator_fn rejection for BAD:');
snap('09a_form_invalid');
const f3 = app.validateAndSubmitForm('submit_job', {
  title: 'Safe <script>alert("xss")</script> Job',
  priority: 'high',
  notes: 'Textarea line 1 & <b>escaped</b>',
  dry_run: 'true',
});
if (!f3.ok) throw new Error('expected valid form submission');
snap('09b_form_valid');

// Stage 10: Reduced motion
app.setReducedMotion(true);
if (rootContainer.getAttribute('data-reduced-motion') !== 'true') throw new Error('missing data-reduced-motion=true');
snap('10_reduced_motion');

// Stage 11: Bounded memory & virtual list stress
let seqCursor = 14;
for (let batch = 0; batch < 10; batch++) {
  for (let j = 0; j < 20; j++) {
    app.enqueueStream('job_events', mkEv(seqCursor, 3, 'job_progress', 'job-a', '', '', 'completed', 'Log #' + seqCursor, 100, false, 0));
    seqCursor++;
  }
  app.drainStream('job_events', 'stream_event');
}
for (let j = 0; j < 40; j++) {
  app.enqueueStream('job_events', mkEv(seqCursor, 3, 'job_progress', 'job-a', '', '', 'completed', 'Burst #' + seqCursor, 100, false, 0));
  seqCursor++;
}
app.drainStream('job_events', 'stream_event');
app.setScrollTop(280);
snap('11_bounded_memory_virtual_scroll');

// Stage 12: Cancel stream
app.cancelStream('job_events');
app.enqueueStream('job_events', mkEv(9999, 3, 'job_progress', 'job-a', '', '', 'failed', 'After cancel', 0, false, 0));
app.drainStream('job_events', 'stream_event');
assertSVGSubtreeNamespaces(app.getRootDOM(), 4, 3);
snap('12_stream_cancelled');

const metrics = app.getPatchMetrics();
if (!(metrics.reusedNodes > 0)) throw new Error('expected reused DOM nodes > 0');
if (!(metrics.preservedFocusCount > 0)) throw new Error('expected preservedFocusCount > 0');
if (!(metrics.domNodeCount < 250)) throw new Error('DOM node count grew unbounded: ' + metrics.domNodeCount);

print(JSON.stringify({ checkpoints, metrics }));
`
	harnessPath := filepath.Join(jsDir, "harness.mjs")
	if err := os.WriteFile(harnessPath, []byte(harnessJS), 0600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(gjsPath, "-m", harnessPath)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs execution failed: %v\n--- OUTPUT ---\n%s", err, string(outBytes))
	}

	var gjsResult struct {
		Checkpoints []checkpoint `json:"checkpoints"`
		Metrics     struct {
			TotalMoves          int `json:"totalMoves"`
			TotalCreates        int `json:"totalCreates"`
			TotalRemoves        int `json:"totalRemoves"`
			ReusedNodes         int `json:"reusedNodes"`
			PreservedFocusCount int `json:"preservedFocusCount"`
			DOMNodeCount        int `json:"domNodeCount"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(outBytes, &gjsResult); err != nil {
		t.Fatalf("failed to parse gjs JSON output: %v\nraw:\n%s", err, string(outBytes))
	}

	if len(gjsResult.Checkpoints) != len(goCheckpoints) {
		t.Fatalf("checkpoint count mismatch: go=%d js=%d", len(goCheckpoints), len(gjsResult.Checkpoints))
	}

	// Assert EXACT canonical ViewModel parity between Go SSR and gjs JS runtime at EVERY stage!
	for i := range goCheckpoints {
		goCP := goCheckpoints[i]
		jsCP := gjsResult.Checkpoints[i]
		if goCP.Stage != jsCP.Stage {
			t.Fatalf("stage %d name mismatch: go=%q js=%q", i, goCP.Stage, jsCP.Stage)
		}
		goJSON, err := json.Marshal(goCP.VM)
		if err != nil {
			t.Fatal(err)
		}
		// Normalize Go ViewModel via JSON round-trip so integer types match unmarshaled JSON numbers.
		var goNorm ViewModel
		if err := json.Unmarshal(goJSON, &goNorm); err != nil {
			t.Fatal(err)
		}
		goCanon, _ := json.Marshal(goNorm)
		jsCanon, _ := json.Marshal(jsCP.VM)
		if !reflect.DeepEqual(goNorm, *jsCP.VM) || string(goCanon) != string(jsCanon) {
			t.Fatalf("ViewModel MISMATCH at stage %s:\n--- GO ---\n%s\n--- JS (gjs) ---\n%s",
				goCP.Stage, string(goCanon), string(jsCanon))
		}
	}

	t.Logf("E2E Parity PASSED across all %d stages (Go SSR == JS runtime in %s); JS DOM metrics: moves=%d reused=%d preservedFocus=%d domNodes=%d",
		len(goCheckpoints), gjsPath, gjsResult.Metrics.TotalMoves, gjsResult.Metrics.ReusedNodes,
		gjsResult.Metrics.PreservedFocusCount, gjsResult.Metrics.DOMNodeCount)
}
