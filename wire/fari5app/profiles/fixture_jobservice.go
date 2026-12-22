package profiles

import "github.com/WillBeebe/fari/wire/fari5app/ir"

// DurableJobServiceProgram constructs the canonical P4 unified *ir.Program for a
// Durable Job Service covering all six application profiles (service, workflow,
// store, protocol, cli, client) from one single verified definition with zero
// Nexum dependency.
func DurableJobServiceProgram() *ir.Program {
	src := ir.NewSourceFile("durable_job_service.fari", []byte(
		"fari 5\nexport application durable_job_service\n// Unified P4 Durable Job Service (service + workflow + store + protocol + cli + client)\n",
	))
	sp := src.SpanOf(0, len(src.Bytes))

	prog := ir.NewProgram("durable_job_service")
	prog.Source = src
	prog.Metadata = map[string]string{
		"profile_suite": "p4-complete",
		"nexum_free":    "true",
	}

	// --- Shared Bounded Serializable Types ---
	// Note: TypeDecl carries the nominal name; anonymous Record/Choice bodies avoid
	// self-shadowing seen[Name] inside ir.IsSerializable when referenced via TNamed.
	jobStatusT := ir.TChoice("",
		ir.VariantDecl{Name: "Queued", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Running", Tag: 2, Span: sp},
		ir.VariantDecl{Name: "Completed", Tag: 3, Span: sp},
		ir.VariantDecl{Name: "Failed", Tag: 4, Span: sp},
		ir.VariantDecl{Name: "Cancelled", Tag: 5, Span: sp},
	)

	jobRecordT := ir.TRecord("",
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "idempotency_key", Type: ir.TUtf8(1, 128), Span: sp},
		ir.FieldDecl{Name: "payload", Type: ir.TUtf8(1, 1024), Span: sp},
		ir.FieldDecl{Name: "priority", Type: ir.TUInt32(), Span: sp},
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(1, 32), Span: sp},
		ir.FieldDecl{Name: "version", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "attempts", Type: ir.TUInt32(), Span: sp},
		ir.FieldDecl{Name: "schema_tag", Type: ir.TUtf8(1, 16), Span: sp},
		ir.FieldDecl{Name: "result", Type: ir.TUtf8(0, 1024), Span: sp},
		ir.FieldDecl{Name: "last_error", Type: ir.TUtf8(0, 512), Span: sp},
	)

	submitReqT := ir.TRecord("",
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "idempotency_key", Type: ir.TUtf8(1, 128), Span: sp},
		ir.FieldDecl{Name: "payload", Type: ir.TUtf8(1, 1024), Span: sp},
		ir.FieldDecl{Name: "priority", Type: ir.TUInt32(), Span: sp},
	)

	submitRespT := ir.TRecord("",
		ir.FieldDecl{Name: "job", Type: ir.TNamed("JobRecord"), Span: sp},
		ir.FieldDecl{Name: "deduplicated", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "store_revision", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "schema_version", Type: ir.TUtf8(1, 16), Span: sp},
	)

	getReqT := ir.TRecord("",
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64), Span: sp},
	)

	getRespT := ir.TRecord("",
		ir.FieldDecl{Name: "job", Type: ir.TNamed("JobRecord"), Span: sp},
		ir.FieldDecl{Name: "store_revision", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "schema_version", Type: ir.TUtf8(1, 16), Span: sp},
	)

	updateReqT := ir.TRecord("",
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "idempotency_key", Type: ir.TUtf8(1, 128), Span: sp},
		ir.FieldDecl{Name: "expected_version", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "next_status", Type: ir.TUtf8(1, 32), Span: sp},
		ir.FieldDecl{Name: "result", Type: ir.TUtf8(0, 1024), Span: sp},
		ir.FieldDecl{Name: "last_error", Type: ir.TUtf8(0, 512), Span: sp},
	)

	updateRespT := ir.TRecord("",
		ir.FieldDecl{Name: "job", Type: ir.TNamed("JobRecord"), Span: sp},
		ir.FieldDecl{Name: "deduplicated", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "store_revision", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "schema_version", Type: ir.TUtf8(1, 16), Span: sp},
	)

	listReqT := ir.TRecord("",
		ir.FieldDecl{Name: "status_filter", Type: ir.TUtf8(0, 32), Span: sp},
		ir.FieldDecl{Name: "limit", Type: ir.TUInt32(), Span: sp},
	)

	listRespT := ir.TRecord("",
		ir.FieldDecl{Name: "jobs", Type: ir.TSeq(ir.TNamed("JobRecord"), 0, 256), Span: sp},
		ir.FieldDecl{Name: "total", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "store_revision", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "schema_version", Type: ir.TUtf8(1, 16), Span: sp},
	)

	jobErrT := ir.TRecord("",
		ir.FieldDecl{Name: "code", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "message", Type: ir.TUtf8(1, 512), Span: sp},
		ir.FieldDecl{Name: "retryable", Type: ir.TBool(), Span: sp},
	)

	wfStateT := ir.TRecord("",
		ir.FieldDecl{Name: "job_id", Type: ir.TUtf8(1, 64), Span: sp},
		ir.FieldDecl{Name: "stage", Type: ir.TUtf8(1, 32), Span: sp},
		ir.FieldDecl{Name: "reserved", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "dispatched", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "completed", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "compensated", Type: ir.TBool(), Span: sp},
		ir.FieldDecl{Name: "attempts", Type: ir.TUInt32(), Span: sp},
	)

	prog.Types = []ir.TypeDecl{
		{Name: "JobStatus", Export: true, Body: jobStatusT, Span: sp},
		{Name: "JobRecord", Export: true, Body: jobRecordT, Span: sp},
		{Name: "SubmitJobRequest", Export: true, Body: submitReqT, Span: sp},
		{Name: "SubmitJobResponse", Export: true, Body: submitRespT, Span: sp},
		{Name: "GetJobRequest", Export: true, Body: getReqT, Span: sp},
		{Name: "GetJobResponse", Export: true, Body: getRespT, Span: sp},
		{Name: "UpdateJobRequest", Export: true, Body: updateReqT, Span: sp},
		{Name: "UpdateJobResponse", Export: true, Body: updateRespT, Span: sp},
		{Name: "ListJobsRequest", Export: true, Body: listReqT, Span: sp},
		{Name: "ListJobsResponse", Export: true, Body: listRespT, Span: sp},
		{Name: "JobError", Export: true, Body: jobErrT, Span: sp},
		{Name: "WorkflowJobState", Export: true, Body: wfStateT, Span: sp},
	}

	// --- Declared Host-Authorized Effects ---
	prog.Effects = []ir.EffectDecl{
		{
			Name:               "job_store_commit",
			Kind:               ir.EffStore,
			RequestType:        ir.TNamed("JobRecord"),
			ResultType:         ir.TUInt64(),
			RequiredCapability: "store.jobs.commit",
			MaxCalls:           64,
			MaxRequestBytes:    65536,
			MaxResultBytes:     4096,
			DeadlineMS:         5000,
			Retry: ir.RetryPolicy{
				MaxAttempts:      2,
				InitialBackoffMS: 10,
				MaxBackoffMS:     50,
				Backoff:          ir.BackoffFixed,
				IdempotentOnly:   true,
			},
			Delivery:   ir.DeliveryAtLeastOnceIdempotent,
			Idempotent: true,
			Span:       sp,
		},
		{
			Name:               "job_worker_dispatch",
			Kind:               ir.EffExternal,
			RequestType:        ir.TNamed("JobRecord"),
			ResultType:         ir.TUtf8(0, 1024),
			RequiredCapability: "worker.jobs.dispatch",
			MaxCalls:           16,
			MaxRequestBytes:    65536,
			MaxResultBytes:     65536,
			DeadlineMS:         15000,
			Retry: ir.RetryPolicy{
				MaxAttempts:      1,
				InitialBackoffMS: 0,
				MaxBackoffMS:     0,
				Backoff:          ir.BackoffFixed,
			},
			Delivery:           ir.DeliveryReconcileRequired,
			CompensatingEffect: "job_worker_cancel",
			Span:               sp,
		},
		{
			Name:               "job_worker_cancel",
			Kind:               ir.EffCompensate,
			RequestType:        ir.TUtf8(1, 64),
			ResultType:         ir.TBool(),
			RequiredCapability: "worker.jobs.cancel",
			MaxCalls:           16,
			MaxRequestBytes:    4096,
			MaxResultBytes:     4096,
			DeadlineMS:         5000,
			Retry: ir.RetryPolicy{
				MaxAttempts:      3,
				InitialBackoffMS: 10,
				MaxBackoffMS:     50,
				Backoff:          ir.BackoffExponential,
				IdempotentOnly:   true,
			},
			Delivery:   ir.DeliveryAtLeastOnceIdempotent,
			Idempotent: true,
			Span:       sp,
		},
	}

	// Helpers for building verified IR expressions.
	strLit := func(s string, minLen, maxLen uint64) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: s, Type: ir.TUtf8(minLen, maxLen), Span: sp}
	}
	fieldOf := func(vName string, vType *ir.Type, field string, fType *ir.Type) *ir.Expr {
		return &ir.Expr{
			Kind:   ir.ExprField,
			Target: ir.EVar(vName, vType, sp),
			Field:  field,
			Type:   fType,
			Span:   sp,
		}
	}

	// --- Compiled Pure & Workflow Transition IR Functions ---
	prog.Functions = []ir.FuncDecl{
		{
			Name:       "validate_priority",
			Export:     true,
			IsDecision: true,
			Params:     []ir.ParamDecl{{Name: "priority", Type: ir.TUInt32(), Span: sp}},
			Return:     ir.TBool(),
			Body: ir.EBinary(
				ir.OpLe,
				ir.EVar("priority", ir.TUInt32(), sp),
				ir.EUInt(100, ir.TUInt32(), sp),
				ir.TBool(),
				sp,
			),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:   "handle_submit_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("SubmitJobRequest"), Span: sp}},
			Return: ir.TNamed("SubmitJobResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "SubmitJobResponse",
				Type:     ir.TNamed("SubmitJobResponse"),
				Fields: []ir.FieldInit{
					{
						Name: "job",
						Value: &ir.Expr{
							Kind:     ir.ExprRecord,
							TypeName: "JobRecord",
							Type:     ir.TNamed("JobRecord"),
							Fields: []ir.FieldInit{
								{Name: "job_id", Value: fieldOf("req", ir.TNamed("SubmitJobRequest"), "job_id", ir.TUtf8(1, 64))},
								{Name: "idempotency_key", Value: fieldOf("req", ir.TNamed("SubmitJobRequest"), "idempotency_key", ir.TUtf8(1, 128))},
								{Name: "payload", Value: fieldOf("req", ir.TNamed("SubmitJobRequest"), "payload", ir.TUtf8(1, 1024))},
								{Name: "priority", Value: fieldOf("req", ir.TNamed("SubmitJobRequest"), "priority", ir.TUInt32())},
								{Name: "status", Value: strLit("queued", 1, 32)},
								{Name: "version", Value: ir.EUInt(1, ir.TUInt64(), sp)},
								{Name: "attempts", Value: ir.EUInt(0, ir.TUInt32(), sp)},
								{Name: "schema_tag", Value: strLit("v1", 1, 16)},
								{Name: "result", Value: strLit("", 0, 1024)},
								{Name: "last_error", Value: strLit("", 0, 512)},
							},
							Span: sp,
						},
					},
					{Name: "deduplicated", Value: ir.EBool(false, sp)},
					{Name: "store_revision", Value: ir.EUInt(1, ir.TUInt64(), sp)},
					{Name: "schema_version", Value: strLit("v1", 1, 16)},
				},
				Span: sp,
			},
			MaxWork: 32,
			Span:    sp,
		},
		{
			Name:   "handle_get_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("GetJobRequest"), Span: sp}},
			Return: ir.TNamed("GetJobResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "GetJobResponse",
				Type:     ir.TNamed("GetJobResponse"),
				Fields: []ir.FieldInit{
					{
						Name: "job",
						Value: &ir.Expr{
							Kind:     ir.ExprRecord,
							TypeName: "JobRecord",
							Type:     ir.TNamed("JobRecord"),
							Fields: []ir.FieldInit{
								{Name: "job_id", Value: fieldOf("req", ir.TNamed("GetJobRequest"), "job_id", ir.TUtf8(1, 64))},
								{Name: "idempotency_key", Value: strLit("default", 1, 128)},
								{Name: "payload", Value: strLit("{}", 1, 1024)},
								{Name: "priority", Value: ir.EUInt(1, ir.TUInt32(), sp)},
								{Name: "status", Value: strLit("queued", 1, 32)},
								{Name: "version", Value: ir.EUInt(1, ir.TUInt64(), sp)},
								{Name: "attempts", Value: ir.EUInt(0, ir.TUInt32(), sp)},
								{Name: "schema_tag", Value: strLit("v1", 1, 16)},
								{Name: "result", Value: strLit("", 0, 1024)},
								{Name: "last_error", Value: strLit("", 0, 512)},
							},
							Span: sp,
						},
					},
					{Name: "store_revision", Value: ir.EUInt(0, ir.TUInt64(), sp)},
					{Name: "schema_version", Value: strLit("v1", 1, 16)},
				},
				Span: sp,
			},
			MaxWork: 32,
			Span:    sp,
		},
		{
			Name:   "handle_update_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("UpdateJobRequest"), Span: sp}},
			Return: ir.TNamed("UpdateJobResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "UpdateJobResponse",
				Type:     ir.TNamed("UpdateJobResponse"),
				Fields: []ir.FieldInit{
					{
						Name: "job",
						Value: &ir.Expr{
							Kind:     ir.ExprRecord,
							TypeName: "JobRecord",
							Type:     ir.TNamed("JobRecord"),
							Fields: []ir.FieldInit{
								{Name: "job_id", Value: fieldOf("req", ir.TNamed("UpdateJobRequest"), "job_id", ir.TUtf8(1, 64))},
								{Name: "idempotency_key", Value: fieldOf("req", ir.TNamed("UpdateJobRequest"), "idempotency_key", ir.TUtf8(1, 128))},
								{Name: "payload", Value: strLit("{}", 1, 1024)},
								{Name: "priority", Value: ir.EUInt(1, ir.TUInt32(), sp)},
								{Name: "status", Value: fieldOf("req", ir.TNamed("UpdateJobRequest"), "next_status", ir.TUtf8(1, 32))},
								{
									Name: "version",
									Value: ir.EBinary(
										ir.OpAdd,
										fieldOf("req", ir.TNamed("UpdateJobRequest"), "expected_version", ir.TUInt64()),
										ir.EUInt(1, ir.TUInt64(), sp),
										ir.TUInt64(),
										sp,
									),
								},
								{Name: "attempts", Value: ir.EUInt(1, ir.TUInt32(), sp)},
								{Name: "schema_tag", Value: strLit("v1", 1, 16)},
								{Name: "result", Value: fieldOf("req", ir.TNamed("UpdateJobRequest"), "result", ir.TUtf8(0, 1024))},
								{Name: "last_error", Value: fieldOf("req", ir.TNamed("UpdateJobRequest"), "last_error", ir.TUtf8(0, 512))},
							},
							Span: sp,
						},
					},
					{Name: "deduplicated", Value: ir.EBool(false, sp)},
					{Name: "store_revision", Value: ir.EUInt(1, ir.TUInt64(), sp)},
					{Name: "schema_version", Value: strLit("v1", 1, 16)},
				},
				Span: sp,
			},
			MaxWork: 32,
			Span:    sp,
		},
		{
			Name:   "handle_list_jobs",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("ListJobsRequest"), Span: sp}},
			Return: ir.TNamed("ListJobsResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "ListJobsResponse",
				Type:     ir.TNamed("ListJobsResponse"),
				Fields: []ir.FieldInit{
					{Name: "jobs", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: ir.TSeq(ir.TNamed("JobRecord"), 0, 256), Span: sp}},
					{Name: "total", Value: ir.EUInt(0, ir.TUInt64(), sp)},
					{Name: "store_revision", Value: ir.EUInt(0, ir.TUInt64(), sp)},
					{Name: "schema_version", Value: strLit("v1", 1, 16)},
				},
				Span: sp,
			},
			MaxWork: 32,
			Span:    sp,
		},
		{
			Name:   "wf_reserve_slot",
			Export: true,
			Params: []ir.ParamDecl{{Name: "state", Type: ir.TNamed("WorkflowJobState"), Span: sp}},
			Return: ir.TNamed("WorkflowJobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecordUpdate,
				TypeName: "WorkflowJobState",
				Type:     ir.TNamed("WorkflowJobState"),
				Target:   ir.EVar("state", ir.TNamed("WorkflowJobState"), sp),
				Fields: []ir.FieldInit{
					{Name: "stage", Value: strLit("reserved", 1, 32)},
					{Name: "reserved", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
		{
			Name:   "wf_release_slot",
			Export: true,
			Params: []ir.ParamDecl{{Name: "state", Type: ir.TNamed("WorkflowJobState"), Span: sp}},
			Return: ir.TNamed("WorkflowJobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecordUpdate,
				TypeName: "WorkflowJobState",
				Type:     ir.TNamed("WorkflowJobState"),
				Target:   ir.EVar("state", ir.TNamed("WorkflowJobState"), sp),
				Fields: []ir.FieldInit{
					{Name: "stage", Value: strLit("slot_released", 1, 32)},
					{Name: "reserved", Value: ir.EBool(false, sp)},
					{Name: "compensated", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
		{
			Name:   "wf_execute_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "state", Type: ir.TNamed("WorkflowJobState"), Span: sp}},
			Return: ir.TNamed("WorkflowJobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecordUpdate,
				TypeName: "WorkflowJobState",
				Type:     ir.TNamed("WorkflowJobState"),
				Target:   ir.EVar("state", ir.TNamed("WorkflowJobState"), sp),
				Fields: []ir.FieldInit{
					{Name: "stage", Value: strLit("dispatched", 1, 32)},
					{Name: "dispatched", Value: ir.EBool(true, sp)},
					{
						Name: "attempts",
						Value: ir.EBinary(
							ir.OpAdd,
							fieldOf("state", ir.TNamed("WorkflowJobState"), "attempts", ir.TUInt32()),
							ir.EUInt(1, ir.TUInt32(), sp),
							ir.TUInt32(),
							sp,
						),
					},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
		{
			Name:   "wf_cancel_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "state", Type: ir.TNamed("WorkflowJobState"), Span: sp}},
			Return: ir.TNamed("WorkflowJobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecordUpdate,
				TypeName: "WorkflowJobState",
				Type:     ir.TNamed("WorkflowJobState"),
				Target:   ir.EVar("state", ir.TNamed("WorkflowJobState"), sp),
				Fields: []ir.FieldInit{
					{Name: "stage", Value: strLit("dispatch_cancelled", 1, 32)},
					{Name: "dispatched", Value: ir.EBool(false, sp)},
					{Name: "compensated", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
		{
			Name:   "wf_finalize_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "state", Type: ir.TNamed("WorkflowJobState"), Span: sp}},
			Return: ir.TNamed("WorkflowJobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecordUpdate,
				TypeName: "WorkflowJobState",
				Type:     ir.TNamed("WorkflowJobState"),
				Target:   ir.EVar("state", ir.TNamed("WorkflowJobState"), sp),
				Fields: []ir.FieldInit{
					{Name: "stage", Value: strLit("completed", 1, 32)},
					{Name: "completed", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
	}

	// --- Profile 1: Store (with explicit host-approved v1 -> v2 schema migration) ---
	prog.Stores = []ir.StoreSpec{
		{
			Name:    "job_store",
			Kind:    ir.StoreKV,
			Version: "v1",
			Entities: []ir.EntitySpec{
				{
					Name:              "jobs",
					KeyType:           ir.TUtf8(1, 64),
					ValueType:         ir.TNamed("JobRecord"),
					Indexes:           []string{"status", "priority"},
					UniqueConstraints: []string{"idempotency_key"},
					MaxRecords:        1024,
					Span:              sp,
				},
			},
			Transactions: []ir.TxPlanSpec{
				{Name: "tx_submit_job", Reads: []string{"jobs"}, Writes: []string{"jobs"}, ConflictKey: "idempotency_key", MaxOps: 4, Span: sp},
				{Name: "tx_update_job", Reads: []string{"jobs"}, Writes: []string{"jobs"}, ConflictKey: "version", MaxOps: 4, Span: sp},
				{Name: "tx_read_job", Reads: []string{"jobs"}, MaxOps: 2, Span: sp},
			},
			Migrations: []ir.MigrationSpec{
				{
					ID:                   "mig_v1_to_v2",
					FromVersion:          "v1",
					ToVersion:            "v2",
					RequiresHostApproval: true,
					Reversible:           true,
					Steps: []string{
						"set_schema_tag_v2",
						"normalize_priority_floor",
						"rebuild_status_index",
					},
					Span: sp,
				},
			},
			Span: sp,
		},
	}

	// --- Profile 2: Service ---
	prog.Services = []ir.ServiceSpec{
		{
			Name:     "job_service",
			Version:  "1.0.0",
			StoreRef: "job_store",
			Limits: ir.BudgetSpec{
				MaxSteps:       4096,
				MaxAllocBytes:  1 << 20,
				MaxOutputBytes: 2 << 20,
				Span:           sp,
			},
			Routes: []ir.RouteSpec{
				{
					Name:               "submit_job",
					Method:             "POST",
					Path:               "/v1/jobs",
					InputType:          ir.TNamed("SubmitJobRequest"),
					OutputType:         ir.TNamed("SubmitJobResponse"),
					ErrorType:          ir.TNamed("JobError"),
					HandlerFn:          "handle_submit_job",
					AuthRequirement:    "jobs:write",
					IdempotencyKeyExpr: "idempotency_key",
					Effects:            ir.NewEffectRow("job_store_commit"),
					Span:               sp,
				},
				{
					Name:            "get_job",
					Method:          "GET",
					Path:            "/v1/jobs/{job_id}",
					InputType:       ir.TNamed("GetJobRequest"),
					OutputType:      ir.TNamed("GetJobResponse"),
					ErrorType:       ir.TNamed("JobError"),
					HandlerFn:       "handle_get_job",
					AuthRequirement: "jobs:read",
					Span:            sp,
				},
				{
					Name:               "update_job",
					Method:             "PUT",
					Path:               "/v1/jobs/{job_id}",
					InputType:          ir.TNamed("UpdateJobRequest"),
					OutputType:         ir.TNamed("UpdateJobResponse"),
					ErrorType:          ir.TNamed("JobError"),
					HandlerFn:          "handle_update_job",
					AuthRequirement:    "jobs:write",
					IdempotencyKeyExpr: "idempotency_key",
					Effects:            ir.NewEffectRow("job_store_commit"),
					Span:               sp,
				},
				{
					Name:            "list_jobs",
					Method:          "GET",
					Path:            "/v1/jobs",
					InputType:       ir.TNamed("ListJobsRequest"),
					OutputType:      ir.TNamed("ListJobsResponse"),
					ErrorType:       ir.TNamed("JobError"),
					HandlerFn:       "handle_list_jobs",
					AuthRequirement: "jobs:read",
					Span:            sp,
				},
			},
			Span: sp,
		},
	}

	// --- Profile 3: Workflow ---
	prog.Workflows = []ir.WorkflowSpec{
		{
			Name:              "job_execution_workflow",
			InputType:         ir.TNamed("SubmitJobRequest"),
			StateType:         ir.TNamed("WorkflowJobState"),
			OutputType:        ir.TNamed("WorkflowJobState"),
			CompensationOrder: "reverse_sequential",
			Checkpoint: ir.CheckpointSchema{
				StateType:           ir.TNamed("WorkflowJobState"),
				PendingTicketsBound: 16,
				RequireExactPins:    true,
				AllowedMigrations:   []string{"mig_v1_to_v2"},
				Span:                sp,
			},
			Steps: []ir.WorkflowStepSpec{
				{
					Name:        "reserve_slot",
					Fn:          "wf_reserve_slot",
					Compensator: "wf_release_slot",
					Retry: ir.RetryPolicy{
						MaxAttempts:      2,
						InitialBackoffMS: 10,
						MaxBackoffMS:     50,
						Backoff:          ir.BackoffFixed,
						IdempotentOnly:   true,
					},
					TimeoutMS: 5000,
					Span:      sp,
				},
				{
					Name:        "execute_job",
					Fn:          "wf_execute_job",
					Compensator: "wf_cancel_job",
					Retry: ir.RetryPolicy{
						MaxAttempts:      3,
						InitialBackoffMS: 10,
						MaxBackoffMS:     100,
						Backoff:          ir.BackoffExponential,
						IdempotentOnly:   true,
					},
					TimeoutMS: 15000,
					Span:      sp,
				},
				{
					Name: "finalize_job",
					Fn:   "wf_finalize_job",
					Retry: ir.RetryPolicy{
						MaxAttempts:      2,
						InitialBackoffMS: 10,
						MaxBackoffMS:     50,
						Backoff:          ir.BackoffLinear,
						IdempotentOnly:   true,
					},
					TimeoutMS: 5000,
					Span:      sp,
				},
			},
			Span: sp,
		},
	}

	// --- Profile 4: Protocol ---
	prog.Protocols = []ir.ProtocolSpec{
		{
			Name:         "job_lifecycle_protocol",
			Roles:        []string{"client", "service", "worker"},
			InitialState: "init",
			Terminals:    []string{"completed", "failed", "cancelled"},
			Transitions: []ir.ProtocolTransition{
				{From: "init", Sender: "client", Receiver: "service", MessageName: "submit_job", PayloadType: ir.TNamed("SubmitJobRequest"), DeadlineMS: 5000, To: "queued", Span: sp},
				{From: "queued", Sender: "service", Receiver: "worker", MessageName: "start_job", PayloadType: ir.TNamed("UpdateJobRequest"), DeadlineMS: 10000, To: "running", Span: sp},
				{From: "queued", Sender: "client", Receiver: "service", MessageName: "cancel_job", PayloadType: ir.TNamed("UpdateJobRequest"), DeadlineMS: 5000, To: "cancelled", Span: sp},
				{From: "running", Sender: "worker", Receiver: "service", MessageName: "complete_job", PayloadType: ir.TNamed("UpdateJobRequest"), DeadlineMS: 30000, To: "completed", Span: sp},
				{From: "running", Sender: "worker", Receiver: "service", MessageName: "fail_job", PayloadType: ir.TNamed("UpdateJobRequest"), DeadlineMS: 30000, To: "failed", Span: sp},
				{From: "running", Sender: "client", Receiver: "service", MessageName: "cancel_job", PayloadType: ir.TNamed("UpdateJobRequest"), DeadlineMS: 5000, To: "cancelled", Span: sp},
			},
			Span: sp,
		},
	}

	// --- Profile 5: CLI ---
	prog.CLIs = []ir.CLISpec{
		{
			Name:    "jobctl",
			Summary: "CLI client for the Fari 5 Durable Job Service",
			Commands: []ir.CLICommandSpec{
				{
					Name:        "submit",
					Description: "Submit a durable job with an explicit idempotency key",
					Args: []ir.CLIArgSpec{
						{Name: "job_id", Type: ir.TUtf8(1, 64), Required: true, Help: "Unique job identifier", Span: sp},
					},
					Flags: []ir.CLIFlagSpec{
						{Name: "key", Short: "k", Type: ir.TUtf8(1, 128), Help: "Idempotency key", Span: sp},
						{Name: "payload", Short: "p", Type: ir.TUtf8(1, 1024), Default: "{}", Help: "Job payload", Span: sp},
						{Name: "priority", Short: "r", Type: ir.TUInt32(), Default: "10", Help: "Job priority (0..100)", Span: sp},
					},
					HandlerFn: "handle_submit_job",
					RouteRef:  "submit_job",
					Span:      sp,
				},
				{
					Name:        "get",
					Description: "Fetch a durable job by ID",
					Args: []ir.CLIArgSpec{
						{Name: "job_id", Type: ir.TUtf8(1, 64), Required: true, Help: "Job identifier", Span: sp},
					},
					HandlerFn: "handle_get_job",
					RouteRef:  "get_job",
					Span:      sp,
				},
				{
					Name:        "update",
					Description: "Update a job with optimistic version CAS",
					Args: []ir.CLIArgSpec{
						{Name: "job_id", Type: ir.TUtf8(1, 64), Required: true, Help: "Job identifier", Span: sp},
					},
					Flags: []ir.CLIFlagSpec{
						{Name: "key", Short: "k", Type: ir.TUtf8(1, 128), Help: "Idempotency key", Span: sp},
						{Name: "expected-version", Short: "v", Type: ir.TUInt64(), Default: "1", Help: "Expected CAS version", Span: sp},
						{Name: "status", Short: "s", Type: ir.TUtf8(1, 32), Help: "Next job status", Span: sp},
						{Name: "result", Type: ir.TUtf8(0, 1024), Default: "", Help: "Optional result payload", Span: sp},
						{Name: "error", Type: ir.TUtf8(0, 512), Default: "", Help: "Optional error detail", Span: sp},
					},
					HandlerFn: "handle_update_job",
					RouteRef:  "update_job",
					Span:      sp,
				},
				{
					Name:        "list",
					Description: "List durable jobs in deterministic key order",
					Flags: []ir.CLIFlagSpec{
						{Name: "status", Short: "s", Type: ir.TUtf8(0, 32), Default: "", Help: "Filter by status", Span: sp},
						{Name: "limit", Short: "l", Type: ir.TUInt32(), Default: "50", Help: "Maximum returned jobs", Span: sp},
					},
					HandlerFn: "handle_list_jobs",
					RouteRef:  "list_jobs",
					Span:      sp,
				},
			},
			Span: sp,
		},
	}

	// --- Profile 6: Client ---
	prog.Clients = []ir.ClientSpec{
		{
			Name:          "job_client",
			TargetService: "job_service",
			AuthScheme:    "bearer",
			Endpoints: []ir.ClientEndpointSpec{
				{
					Name:       "submit_job",
					RouteRef:   "submit_job",
					InputType:  ir.TNamed("SubmitJobRequest"),
					OutputType: ir.TNamed("SubmitJobResponse"),
					ErrorType:  ir.TNamed("JobError"),
					Retry: ir.RetryPolicy{
						MaxAttempts:      3,
						InitialBackoffMS: 5,
						MaxBackoffMS:     20,
						Backoff:          ir.BackoffExponential,
						IdempotentOnly:   true,
						RetryableErrors:  []string{"TRANSPORT_LOST_RESPONSE", "UNAVAILABLE"},
					},
					TimeoutMS: 5000,
					Span:      sp,
				},
				{
					Name:       "get_job",
					RouteRef:   "get_job",
					InputType:  ir.TNamed("GetJobRequest"),
					OutputType: ir.TNamed("GetJobResponse"),
					ErrorType:  ir.TNamed("JobError"),
					Retry: ir.RetryPolicy{
						MaxAttempts:      3,
						InitialBackoffMS: 5,
						MaxBackoffMS:     20,
						Backoff:          ir.BackoffFixed,
						IdempotentOnly:   true,
						RetryableErrors:  []string{"TRANSPORT_LOST_RESPONSE", "UNAVAILABLE"},
					},
					TimeoutMS: 3000,
					Span:      sp,
				},
				{
					Name:       "update_job",
					RouteRef:   "update_job",
					InputType:  ir.TNamed("UpdateJobRequest"),
					OutputType: ir.TNamed("UpdateJobResponse"),
					ErrorType:  ir.TNamed("JobError"),
					Retry: ir.RetryPolicy{
						MaxAttempts:      3,
						InitialBackoffMS: 5,
						MaxBackoffMS:     20,
						Backoff:          ir.BackoffExponential,
						IdempotentOnly:   true,
						RetryableErrors:  []string{"TRANSPORT_LOST_RESPONSE", "UNAVAILABLE"},
					},
					TimeoutMS: 5000,
					Span:      sp,
				},
				{
					Name:       "list_jobs",
					RouteRef:   "list_jobs",
					InputType:  ir.TNamed("ListJobsRequest"),
					OutputType: ir.TNamed("ListJobsResponse"),
					ErrorType:  ir.TNamed("JobError"),
					Retry: ir.RetryPolicy{
						MaxAttempts:      2,
						InitialBackoffMS: 5,
						MaxBackoffMS:     10,
						Backoff:          ir.BackoffFixed,
						IdempotentOnly:   true,
						RetryableErrors:  []string{"TRANSPORT_LOST_RESPONSE", "UNAVAILABLE"},
					},
					TimeoutMS: 3000,
					Span:      sp,
				},
			},
			Span: sp,
		},
	}

	return prog
}
