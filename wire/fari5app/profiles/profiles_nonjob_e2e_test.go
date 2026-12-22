package profiles

import (
	"os"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// orderLedgerFariSource is a complete non-job P4 application written in Fari 5
// surface syntax, deliberately structured without any "job" or integer "version"
// fixture conventions:
//   - OrderEntry uses string "version" ("rev-1") so store CAS uses RecordVersions
//   - Unique constraint on "sku" + secondary indexes on "sku" and "state"
//   - Static route /v1/orders/summary declared AFTER /v1/orders/{order_id} to test
//     route specificity precedence
//   - Pure Fari functions with `let` blocks (ExprBlock) and conditional branches
//   - Full workflow with compensators and step timeout
const orderLedgerFariSource = `fari 5

export application order_ledger

profile
    name "order_ledger_p4"
    max_loop_steps 1024
    max_alloc_bytes 1048576
    max_call_depth 32
    max_type_nodes 16384
    max_actors 16
    max_pending_tickets 32
    allow_float64 false
    require_serializable_checkpoints true
end

export choice PaymentMethod
    Card
    Wire
end

export record OrderEntry
    order_id: Utf8<1, 64>
    idempotency_key: Utf8<1, 128>
    sku: Utf8<1, 32>
    version: Utf8<1, 16>
    state: Utf8<1, 32>
    qty: UInt32
    unit_cents: UInt64
    total_cents: UInt64
    schema_tag: Utf8<1, 16>
end

export record CreateOrderRequest
    order_id: Utf8<1, 64>
    idempotency_key: Utf8<1, 128>
    sku: Utf8<1, 32>
    qty: UInt32
    unit_cents: UInt64
end

export record CreateOrderResponse
    order: OrderEntry
    store_revision: UInt64
end

export record OrderSummaryRequest
    window: Utf8<1, 32>
end

export record OrderSummaryResponse
    label: Utf8<1, 32>
    count: UInt64
end

export record GetOrderRequest
    order_id: Utf8<1, 64>
end

export record GetOrderResponse
    order: OrderEntry
    store_revision: UInt64
end

export record UpdateOrderRequest
    order_id: Utf8<1, 64>
    idempotency_key: Utf8<1, 128>
    next_state: Utf8<1, 32>
    next_version: Utf8<1, 16>
end

export record UpdateOrderResponse
    order: OrderEntry
    store_revision: UInt64
end

export record DeleteOrderRequest
    order_id: Utf8<1, 64>
    idempotency_key: Utf8<1, 128>
end

export record DeleteOrderResponse
    deleted: Bool
    store_revision: UInt64
end

export record ListOrdersRequest
    sku: Utf8<0, 32>
    dry_run: Bool
    limit: UInt32
end

export record ListOrdersResponse
    orders: Seq<OrderEntry, 0, 128>
    total: UInt64
end

export record LedgerError
    code: Utf8<1, 64>
    message: Utf8<1, 512>
    retryable: Bool
end

export record FulfillmentState
    order_id: Utf8<1, 64>
    step_tag: Utf8<1, 32>
    allocated: Bool
    paid: Bool
    dispatched: Bool
    compensated: Bool
end

effect ledger_commit
    kind store
    request OrderEntry
    result UInt64
    capability "store.ledger.commit"
    max_calls 64
    max_request_bytes 65536
    max_result_bytes 4096
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
    retry max_attempts 2 initial_backoff 5 ms max_backoff 20 ms backoff fixed idempotent_only true
end

export fn compute_total_cents(qty: UInt32, unit_cents: UInt64) -> UInt64
    let count: UInt64 = if qty == 0u32 then 1u64 else qty as UInt64 end
    count * unit_cents
end

export fn unused_ui_mapper(xs: Seq<UInt64, 0, 8>) -> Seq<UInt64, 0, 8>
    seq_map(xs, fn(x: UInt64) -> UInt64 do x + 1u64 end)
end

export fn handle_create_order(req: CreateOrderRequest) -> CreateOrderResponse
    let total: UInt64 = compute_total_cents(req.qty, req.unit_cents)
    CreateOrderResponse {
        order: OrderEntry {
            order_id: req.order_id,
            idempotency_key: req.idempotency_key,
            sku: req.sku,
            version: "rev-1",
            state: "created",
            qty: req.qty,
            unit_cents: req.unit_cents,
            total_cents: total,
            schema_tag: "v1"
        },
        store_revision: 1u64
    }
end

export fn handle_order_summary(req: OrderSummaryRequest) -> OrderSummaryResponse
    OrderSummaryResponse {
        label: if req.window == "default" then "summary" else req.window end,
        count: 0u64
    }
end

export fn handle_get_order(req: GetOrderRequest) -> GetOrderResponse
    GetOrderResponse {
        order: OrderEntry {
            order_id: req.order_id,
            idempotency_key: "read",
            sku: "default-sku",
            version: "rev-1",
            state: "created",
            qty: 1u32,
            unit_cents: 100u64,
            total_cents: 100u64,
            schema_tag: "v1"
        },
        store_revision: 0u64
    }
end

export fn handle_update_order(req: UpdateOrderRequest) -> UpdateOrderResponse
    UpdateOrderResponse {
        order: OrderEntry {
            order_id: req.order_id,
            idempotency_key: req.idempotency_key,
            sku: "default-sku",
            version: req.next_version,
            state: req.next_state,
            qty: 1u32,
            unit_cents: 100u64,
            total_cents: 100u64,
            schema_tag: "v1"
        },
        store_revision: 1u64
    }
end

export fn handle_delete_order(req: DeleteOrderRequest) -> DeleteOrderResponse
    DeleteOrderResponse {
        deleted: true,
        store_revision: 1u64
    }
end

export fn handle_list_orders(req: ListOrdersRequest) -> ListOrdersResponse
    ListOrdersResponse {
        orders: [],
        total: 0u64
    }
end

export fn wf_allocate_stock(st: FulfillmentState) -> FulfillmentState
    FulfillmentState {
        ..st,
        step_tag: "allocated",
        allocated: true
    }
end

export fn wf_release_stock(st: FulfillmentState) -> FulfillmentState
    FulfillmentState {
        ..st,
        step_tag: "stock_released",
        allocated: false,
        compensated: true
    }
end

export fn wf_capture_payment(st: FulfillmentState) -> FulfillmentState
    FulfillmentState {
        ..st,
        step_tag: "paid",
        paid: true
    }
end

export fn wf_void_payment(st: FulfillmentState) -> FulfillmentState
    FulfillmentState {
        ..st,
        step_tag: "payment_voided",
        paid: false,
        compensated: true
    }
end

export fn wf_dispatch_parcel(st: FulfillmentState) -> FulfillmentState
    FulfillmentState {
        ..st,
        step_tag: "dispatched",
        dispatched: true
    }
end

store ledger_store
    kind kv
    version "v1"
    entity orders key Utf8<1, 64> value OrderEntry max_records 256 index sku index state unique sku
    transaction tx_create_order reads orders writes orders conflict_key "idempotency_key" max_ops 4
    transaction tx_update_order reads orders writes orders max_ops 4
    transaction tx_delete_order reads orders writes orders max_ops 4
    migration mig_v1_to_v2 from "v1" to "v2" host_approval true reversible true step "upgrade_order_tag"
end

service ledger_service
    version "1.0.0"
    store ledger_store
    limits max_steps 1024 max_alloc_bytes 1048576 max_output_bytes 1048576
    route get_order GET "/v1/orders/{order_id}" input GetOrderRequest output GetOrderResponse error LedgerError handler handle_get_order auth "orders:read"
    route order_summary GET "/v1/orders/summary" input OrderSummaryRequest output OrderSummaryResponse error LedgerError handler handle_order_summary auth "orders:read"
    route create_order POST "/v1/orders" input CreateOrderRequest output CreateOrderResponse error LedgerError handler handle_create_order auth "orders:write" idempotency_key "idempotency_key" requires {ledger_commit}
    route update_order PUT "/v1/orders/{order_id}" input UpdateOrderRequest output UpdateOrderResponse error LedgerError handler handle_update_order auth "orders:write" idempotency_key "idempotency_key" requires {ledger_commit}
    route delete_order DELETE "/v1/orders/{order_id}" input DeleteOrderRequest output DeleteOrderResponse error LedgerError handler handle_delete_order auth "orders:write" idempotency_key "idempotency_key" requires {ledger_commit}
    route list_orders GET "/v1/orders" input ListOrdersRequest output ListOrdersResponse error LedgerError handler handle_list_orders auth "orders:read"
end

workflow order_fulfillment
    input CreateOrderRequest
    state FulfillmentState
    output FulfillmentState
    checkpoint state FulfillmentState pending_tickets 8 require_exact_pins true do
        allow_migration "mig_v1_to_v2"
    end
    compensation_order reverse_sequential
    step allocate_stock fn wf_allocate_stock compensator wf_release_stock retry max_attempts 1 initial_backoff 0 ms max_backoff 0 ms backoff fixed idempotent_only true timeout 1000 ms
    step capture_payment fn wf_capture_payment compensator wf_void_payment retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 20 ms
    step dispatch_parcel fn wf_dispatch_parcel retry max_attempts 1 initial_backoff 0 ms max_backoff 0 ms backoff fixed idempotent_only true timeout 1000 ms
end

protocol settlement_protocol
    roles buyer, warehouse, carrier
    initial created
    terminals settled, cancelled
    transition created -> allocated buyer to warehouse reserve: CreateOrderRequest deadline 5000 ms
    transition allocated -> settled warehouse to carrier ship: UpdateOrderRequest deadline 5000 ms
    transition created -> cancelled buyer to warehouse cancel_early: UpdateOrderRequest deadline 5000 ms
    transition allocated -> cancelled warehouse to carrier cancel_mid: UpdateOrderRequest deadline 5000 ms
end

cli ledgerctl
    summary "CLI client for Order Ledger"
    command create description "Create an order" handler handle_create_order route create_order arg order_id: Utf8<1, 64> required flag key: Utf8<1, 128> short "k" flag sku: Utf8<1, 32> short "s" flag qty: UInt32 default "1" flag unit_cents: UInt64 default "100"
    command summary description "Show order summary" handler handle_order_summary route order_summary flag window: Utf8<1, 32> default "summary"
    command get description "Get order by ID" handler handle_get_order route get_order arg order_id: Utf8<1, 64> required
    command list description "List orders" handler handle_list_orders route list_orders flag sku: Utf8<0, 32> default "" flag dry_run: Bool short "d" default "false" flag limit: UInt32 short "l" default "20"
end

client ledger_client
    service ledger_service
    auth "bearer"
    endpoint create_order route create_order input CreateOrderRequest output CreateOrderResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
    endpoint order_summary route order_summary input OrderSummaryRequest output OrderSummaryResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
    endpoint get_order route get_order input GetOrderRequest output GetOrderResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
    endpoint update_order route update_order input UpdateOrderRequest output UpdateOrderResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
    endpoint delete_order route delete_order input DeleteOrderRequest output DeleteOrderResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
    endpoint list_orders route list_orders input ListOrdersRequest output ListOrdersResponse error LedgerError retry max_attempts 2 initial_backoff 5 ms max_backoff 10 ms backoff fixed idempotent_only true timeout 3000 ms
end
`

func compileNonJobOrderLedgerProgram(t *testing.T) *ir.Program {
	t.Helper()
	cr, diags := frontend.Compile("order_ledger.fari", []byte(orderLedgerFariSource))
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(order_ledger.fari) failed:\n%s", diags.Error())
	}
	prog := cr.Program

	// Augment with IR features beyond static .fari syntax to verify full P4 coverage:
	// 1) Custom JsonName on a unique/indexed field (order_note json:"note_wire")
	// 2) Unit health route + Option query param route + inline type validation route
	// 3) Unreferenced non-P4 helper function containing ExprFold (skipped by referencedP4Funcs)
	// 4) Named type conversion in CLI->Client adapter
	sp := ir.Span{}
	if prog.Source != nil {
		sp = prog.Source.SpanOf(0, 0)
	}
	prog.Types = append(prog.Types,
		ir.TypeDecl{
			Name: "SearchFilterRequest",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "tag_opt", JsonName: "tag_wire", Type: ir.TOption(ir.TUtf8(1, 32)), OmitIfMissing: true, Span: sp},
				ir.FieldDecl{Name: "min_qty", JsonName: "min_qty", Type: ir.TOption(ir.TUInt32()), OmitIfMissing: true, Span: sp},
				ir.FieldDecl{Name: "active_only", JsonName: "active_only", Type: ir.TOption(ir.TBool()), OmitIfMissing: true, Span: sp},
			),
			Span: sp,
		},
		ir.TypeDecl{
			Name: "SearchFilterResponse",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "matched_tag", Type: ir.TUtf8(0, 32), Span: sp},
				ir.FieldDecl{Name: "has_min", Type: ir.TBool(), Span: sp},
			),
			Span: sp,
		},
		ir.TypeDecl{
			Name: "NamedWindow",
			Body: ir.TUtf8(1, 32),
			Span: sp,
		},
	)
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name:    "handle_ping_unit",
			Export:  true,
			Params:  nil,
			Return:  ir.TUnit(),
			Body:    &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		ir.FuncDecl{
			Name:   "handle_search_opt",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("SearchFilterRequest"), Span: sp}},
			Return: ir.TNamed("SearchFilterResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "SearchFilterResponse",
				Type:     ir.TNamed("SearchFilterResponse"),
				Fields: []ir.FieldInit{
					{Name: "matched_tag", Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "ok", Type: ir.TUtf8(0, 32), Span: sp}},
					{Name: "has_min", Value: ir.EBool(true, sp)},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
	)
	prog.Services[0].Routes = append(prog.Services[0].Routes,
		ir.RouteSpec{
			Name:       "ping_unit",
			Method:     "GET",
			Path:       "/v1/health",
			InputType:  ir.TUnit(),
			OutputType: ir.TUnit(),
			ErrorType:  ir.TNamed("LedgerError"),
			HandlerFn:  "handle_ping_unit",
			Span:       sp,
		},
		ir.RouteSpec{
			Name:            "search_opt",
			Method:          "GET",
			Path:            "/v1/search",
			InputType:       ir.TNamed("SearchFilterRequest"),
			OutputType:      ir.TNamed("SearchFilterResponse"),
			ErrorType:       ir.TNamed("LedgerError"),
			HandlerFn:       "handle_search_opt",
			AuthRequirement: "orders:read",
			Span:            sp,
		},
	)
	prog.Clients[0].Endpoints = append(prog.Clients[0].Endpoints,
		ir.ClientEndpointSpec{
			Name:       "ping_unit",
			RouteRef:   "ping_unit",
			InputType:  ir.TUnit(),
			OutputType: ir.TUnit(),
			Retry:      ir.RetryPolicy{MaxAttempts: 2, InitialBackoffMS: 1, MaxBackoffMS: 5, Backoff: ir.BackoffFixed, IdempotentOnly: true},
			TimeoutMS:  1000,
			Span:       sp,
		},
		ir.ClientEndpointSpec{
			Name:       "search_opt",
			RouteRef:   "search_opt",
			InputType:  ir.TNamed("SearchFilterRequest"),
			OutputType: ir.TNamed("SearchFilterResponse"),
			Retry:      ir.RetryPolicy{MaxAttempts: 2, InitialBackoffMS: 1, MaxBackoffMS: 5, Backoff: ir.BackoffFixed, IdempotentOnly: true},
			TimeoutMS:  1000,
			Span:       sp,
		},
	)
	prog.CLIs[0].Commands = append(prog.CLIs[0].Commands,
		ir.CLICommandSpec{
			Name:        "search",
			Description: "Search orders with optional filters",
			HandlerFn:   "handle_search_opt",
			RouteRef:    "search_opt",
			Flags: []ir.CLIFlagSpec{
				{Name: "tag_opt", Type: ir.TOption(ir.TUtf8(1, 32)), Span: sp},
				{Name: "min_qty", Type: ir.TOption(ir.TUInt32()), Span: sp},
				{Name: "active_only", Type: ir.TOption(ir.TBool()), Span: sp},
			},
			Span: sp,
		},
	)
	// Also test NamedWindow named-string flag mapping compatible with OrderSummaryRequest.window.
	for i := range prog.CLIs[0].Commands {
		if prog.CLIs[0].Commands[i].Name == "summary" {
			prog.CLIs[0].Commands[i].Flags[0].Type = ir.TNamed("NamedWindow")
		}
	}

	if res, vDiags := ir.Verify(prog); vDiags.HasErrors() || !res.Valid {
		t.Fatalf("augmented order_ledger ir.Verify failed:\n%s", vDiags.Error())
	}
	if rep, cDiags := caps.Admit(prog, caps.TargetGoApp); cDiags.HasErrors() || !rep.Admitted {
		t.Fatalf("augmented order_ledger caps.Admit failed:\n%s", cDiags.Error())
	}
	return prog
}

func TestNonJobOrderLedgerCompiledEndToEnd(t *testing.T) {
	prog := compileNonJobOrderLedgerProgram(t)
	bundle, diags := Generate(prog, Options{PackageName: "orderledger", RequireAll: true})
	if diags.HasErrors() {
		t.Fatalf("Generate(order_ledger) failed:\n%s", diags.Error())
	}

	modDir := t.TempDir()
	writeStandaloneGoMod(t, modDir, "example.com/orderledger")
	if err := bundle.WriteToDir(modDir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}

	// Verify zero non-stdlib and zero Nexum dependencies.
	depsOut, err := runOfflineGo(modDir, "list", "-deps", "-f", "{{.ImportPath}}\t{{.Standard}}", ".")
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, depsOut)
	}
	for _, line := range strings.Split(strings.TrimSpace(depsOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		dep := parts[0]
		isStd := len(parts) == 2 && parts[1] == "true"
		if dep == "example.com/orderledger" {
			continue
		}
		if strings.Contains(strings.ToLower(dep), "nexum") || !isStd {
			t.Fatalf("non-stdlib or nexum dependency leaked into order_ledger module: %q", line)
		}
	}

	// Verify JS & TS client output contains Option/Unit/escaped path logic without Go pointer leaks.
	mjs := string(bundle.ByPath["client.mjs"].Content)
	assertBalancedDelimiters(t, "order_ledger client.mjs", mjs)
	for _, want := range []string{"class LedgerClient", "async searchOpt(input)", "async pingUnit(input)", "resp.status === 429"} {
		if !strings.Contains(mjs, want) {
			t.Fatalf("order_ledger client.mjs missing %q", want)
		}
	}

	if err := os.WriteFile(modDir+"/nonjob_driver_test.go", []byte(generatedNonJobDriverTest), 0o644); err != nil {
		t.Fatalf("write nonjob_driver_test.go: %v", err)
	}

	vetOut, err := runOfflineGo(modDir, "vet", "./...")
	if err != nil {
		t.Fatalf("order_ledger go vet failed: %v\n%s", err, vetOut)
	}
	testOut, err := runOfflineGo(modDir, "test", "-v", "-race", "-count=1", "./...")
	if err != nil {
		t.Fatalf("order_ledger go test -race failed: %v\n%s", err, testOut)
	}
	t.Logf("Non-job Order Ledger E2E output:\n%s", testOut)
}

const generatedNonJobDriverTest = `package orderledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type ledgerAuth struct{}

func (ledgerAuth) Authenticate(_ context.Context, req AuthRequest) (AuthPrincipal, error) {
	if req.Credential == "Bearer all-scopes" {
		return AuthPrincipal{Subject: "tester", Scopes: []string{"orders:read", "orders:write"}, Authenticated: true}, nil
	}
	return AuthPrincipal{}, NewAppError(ErrCodeUnauthorized, 401, false, "unauthorized")
}

type ledgerCreds struct{}

func (ledgerCreds) Credential(_ context.Context, _ string) (string, error) {
	return "Bearer all-scopes", nil
}

type memStoreBackend struct {
	mu   sync.Mutex
	snap *StoreSnapshot
}

func (b *memStoreBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snap == nil {
		return nil, nil
	}
	return cloneStoreSnapshot(b.snap)
}

func (b *memStoreBackend) CommitAtomic(_ context.Context, expectedRev uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := uint64(0)
	if b.snap != nil {
		cur = b.snap.Revision
	}
	if cur != expectedRev {
		return NewAppError(ErrCodeConflict, 409, false, "cas mismatch")
	}
	cp, err := cloneStoreSnapshot(next)
	if err != nil {
		return err
	}
	b.snap = cp
	return nil
}

type fileWFStore struct {
	mu  sync.Mutex
	dir string
}

func (s *fileWFStore) SaveWorkflowCheckpoint(_ context.Context, id string, raw []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.WriteFile(filepath.Join(s.dir, id+".json"), raw, 0o600)
}

func (s *fileWFStore) LoadWorkflowCheckpoint(_ context.Context, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, NewAppError(ErrCodeNotFound, 404, false, "checkpoint %q not found", id)
	}
	return raw, err
}

func TestStoreNonVersionCASDeleteIndexAndOperationIdempotency(t *testing.T) {
	ctx := context.Background()
	tracer := NewTraceRecorder()
	st, err := NewLedgerStore(&memStoreBackend{}, tracer)
	if err != nil {
		t.Fatalf("NewLedgerStore: %v", err)
	}

	rec1 := OrderEntry{
		OrderID:        "ord-1",
		IdempotencyKey: "k-1",
		Sku:            "sku-alpha",
		Version:        "rev-1",
		State:          "created",
		Qty:            2,
		UnitCents:      500,
		TotalCents:     1000,
		SchemaTag:      "v1",
	}
	_, dedup, rev, _, err := st.CreateOrders(ctx, rec1.OrderID, rec1, "k-create-1", CanonicalDigest(rec1))
	if err != nil || dedup || rev != 1 {
		t.Fatalf("CreateOrders initial failed: rev=%d dedup=%v err=%v", rev, dedup, err)
	}

	// Exact replay returns deduplicated=true cleanly.
	_, dedupReplay, revReplay, _, err := st.CreateOrders(ctx, rec1.OrderID, rec1, "k-create-1", CanonicalDigest(rec1))
	if err != nil || !dedupReplay || revReplay != 1 {
		t.Fatalf("CreateOrders idempotent replay failed: rev=%d dedup=%v err=%v", revReplay, dedupReplay, err)
	}

	// Same idempotency key with DIFFERENT operation name must be rejected!
	if _, _, _, err := st.DeleteOrders(ctx, rec1.OrderID, 1, "k-create-1", CanonicalDigest("del-1")); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT for cross-operation reuse of key, got %v", err)
	}

	// Unique constraint violation on SKU for a different key.
	rec2 := rec1
	rec2.OrderID = "ord-2"
	rec2.IdempotencyKey = "k-2"
	if _, _, _, _, err := st.CreateOrders(ctx, rec2.OrderID, rec2, "k-create-2", CanonicalDigest(rec2)); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT on duplicate unique sku, got %v", err)
	}

	// Secondary index lookup FindOrdersBySku (RecordVersions CAS handled non-integer Version cleanly).
	bySKU, _, _, err := st.FindOrdersBySku(ctx, "sku-alpha")
	if err != nil || len(bySKU) != 1 || bySKU[0].Version != "rev-1" {
		t.Fatalf("FindOrdersBySku failed: got=%+v err=%v", bySKU, err)
	}

	// CAS update using RecordVersions (since OrderEntry.Version is string, not uint64!).
	updater := func(cur OrderEntry, _ string) (OrderEntry, error) {
		cur.Version = "rev-2"
		cur.State = "settled"
		return cur, nil
	}
	// Stale expectedVersion=99 must fail CAS.
	if _, _, _, _, err := st.UpdateOrders(ctx, rec1.OrderID, 99, updater, "k-upd-bad", CanonicalDigest("upd-bad")); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT on stale record revision, got %v", err)
	}
	updated, _, _, _, err := st.UpdateOrders(ctx, rec1.OrderID, 1, updater, "k-upd-1", CanonicalDigest("upd-1"))
	if err != nil || updated.Version != "rev-2" {
		t.Fatalf("CAS update with expectedVersion=1 failed: updated=%+v err=%v", updated, err)
	}

	// Checkpoint duplicate rejection & cross-store rejection.
	if _, err := st.CreateCheckpoint(ctx, "cp-1", nil); err != nil {
		t.Fatalf("CreateCheckpoint: %v", err)
	}
	if _, err := st.CreateCheckpoint(ctx, "cp-1", nil); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT for duplicate checkpoint id, got %v", err)
	}
	if _, err := st.RollbackToCheckpoint(ctx, &StoreCheckpoint{CheckpointID: "foreign", StoreName: "other_store", Pins: CurrentVersionPins("v1")}, CurrentVersionPins("v1")); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("expected INCOMPATIBLE_CHECKPOINT for foreign store checkpoint, got %v", err)
	}

	// DeleteOrders with stale CAS fails; valid CAS (RecordVersions=2) succeeds and replays idempotently.
	if _, _, _, err := st.DeleteOrders(ctx, rec1.OrderID, 1, "k-del-bad", CanonicalDigest("del-bad")); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT on DeleteOrders stale version, got %v", err)
	}
	dedupDel, delRev, _, err := st.DeleteOrders(ctx, rec1.OrderID, 2, "k-del-1", CanonicalDigest("del-1"))
	if err != nil || dedupDel || delRev == 0 {
		t.Fatalf("DeleteOrders failed: dedup=%v rev=%d err=%v", dedupDel, delRev, err)
	}
	if dedupDel2, rev2, _, err := st.DeleteOrders(ctx, rec1.OrderID, 999, "k-del-1", CanonicalDigest("del-1")); err != nil || !dedupDel2 || rev2 != delRev {
		t.Fatalf("DeleteOrders idempotent replay failed: dedup=%v rev=%d err=%v", dedupDel2, rev2, err)
	}
	if _, _, _, err := st.GetOrders(ctx, rec1.OrderID); AppErrorCode(err) != ErrCodeNotFound {
		t.Fatalf("expected NOT_FOUND after delete, got %v", err)
	}
}

func TestServiceSpecificityURLUnescapeUnitOptionAndClientParity(t *testing.T) {
	ctx := context.Background()
	tracer := NewTraceRecorder()
	svc, err := NewLedgerService(DefaultLedgerServiceHandlers{}, ledgerAuth{}, tracer)
	if err != nil {
		t.Fatalf("NewLedgerService: %v", err)
	}

	srv := httptest.NewServer(svc.HTTPHandler())
	defer srv.Close()

	client, err := NewLedgerClient(NewHTTPClientTransport(srv.URL, srv.Client()), ledgerCreds{}, tracer, nil)
	if err != nil {
		t.Fatalf("NewLedgerClient: %v", err)
	}

	// 1. Static route /v1/orders/summary must beat /v1/orders/{order_id} even though get_order was declared first.
	sumResp, err := client.OrderSummary(ctx, OrderSummaryRequest{Window: "daily"})
	if err != nil || sumResp.Label != "daily" {
		t.Fatalf("OrderSummary route precedence failed: resp=%+v err=%v", sumResp, err)
	}

	// 2. Path escaping round-trip through real HTTP server & url.PathUnescape.
	escapedID := "ord/2026 alpha"
	gotOrder, err := client.GetOrder(ctx, GetOrderRequest{OrderID: escapedID})
	if err != nil || gotOrder.Order.OrderID != escapedID {
		t.Fatalf("GetOrder URL unescape failed: got=%q want=%q err=%v", gotOrder.Order.OrderID, escapedID, err)
	}

	// 3. Unit route works with empty body & unit response.
	if _, err := client.PingUnit(ctx, struct{}{}); err != nil {
		t.Fatalf("PingUnit over HTTP failed: %v", err)
	}

	// 4. Option query params serialize dereferenced values (no 0xc000... pointer leak).
	tag := "winter"
	qty := uint32(5)
	active := true
	inProcClient, _ := NewLedgerClient(NewLedgerServiceInProcessTransport(svc), ledgerCreds{}, tracer, nil)
	var seenQuery map[string]string
	probeTransport := probeQueryTransport{inner: NewLedgerServiceInProcessTransport(svc), captured: &seenQuery}
	probeClient, _ := NewLedgerClient(probeTransport, ledgerCreds{}, tracer, nil)
	sResp, err := probeClient.SearchOpt(ctx, SearchFilterRequest{TagOpt: &tag, MinQty: &qty, ActiveOnly: &active})
	if err != nil || sResp.MatchedTag != "ok" {
		t.Fatalf("SearchOpt failed: resp=%+v err=%v", sResp, err)
	}
	if seenQuery["tag_wire"] != "winter" || seenQuery["min_qty"] != "5" || seenQuery["active_only"] != "true" {
		t.Fatalf("Option query parameter leaked pointer or wrong format: %v", seenQuery)
	}

	// 5. Missing/empty path param rejected client-side without hitting transport.
	if _, err := inProcClient.GetOrder(ctx, GetOrderRequest{OrderID: ""}); AppErrorCode(err) != ErrCodeValidation {
		t.Fatalf("expected VALIDATION_ERROR on empty path param, got %v", err)
	}

	// 6. Cancelled caller context stops retries immediately.
	cancCtx, cancel := context.WithCancel(ctx)
	var attempts int
	retTransport := cancelAfterFirstTransport{cancel: cancel, calls: &attempts}
	retClient, _ := NewLedgerClient(retTransport, ledgerCreds{}, tracer, nil)
	_, _ = retClient.PingUnit(cancCtx, struct{}{})
	if attempts != 1 {
		t.Fatalf("expected retry loop to stop after context cancellation on attempt 1, got %d attempts", attempts)
	}

	// 7. Also verify pure compiled ExprBlock function FnComputeTotalCents (and checked overflow!).
	if got := FnComputeTotalCents(0, 250); got != 250 {
		t.Fatalf("FnComputeTotalCents(0, 250) = %d, want 250", got)
	}
	if got := FnComputeTotalCents(4, 250); got != 1000 {
		t.Fatalf("FnComputeTotalCents(4, 250) = %d, want 1000", got)
	}
	// Overflow on POST /v1/orders (qty=2 * unit_cents=2^63) MUST return HTTP 400, NOT 200 with total_cents=0!
	ovResp := svc.Dispatch(ctx, DispatchRequest{
		Method:     "POST",
		Path:       "/v1/orders",
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"order_id\":\"ord-ov\",\"idempotency_key\":\"k-ov\",\"sku\":\"s-ov\",\"qty\":2,\"unit_cents\":9223372036854775808}"),
	})
	if ovResp.Status != 400 || ovResp.Error == nil || ovResp.Error.Code != ErrCodeValidation {
		t.Fatalf("expected 400 VALIDATION_ERROR on UInt64 overflow in POST /v1/orders, got status=%d body=%s", ovResp.Status, string(ovResp.Body))
	}

	// 8. Authorization/target split checks: path param ALWAYS wins; conflicting query or body MUST return 400!
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "DELETE",
		Path:       "/v1/orders/ord-1",
		Query:      map[string]string{"order_id": "ord-2", "idempotency_key": "k-del"},
		Credential: "Bearer all-scopes",
	}); r.Status != 400 {
		t.Fatalf("expected 400 on DELETE /v1/orders/ord-1?order_id=ord-2 conflict, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "GET",
		Path:       "/v1/orders/ord-1",
		Query:      map[string]string{"order_id": "ord-2"},
		Credential: "Bearer all-scopes",
	}); r.Status != 400 {
		t.Fatalf("expected 400 on GET /v1/orders/ord-1?order_id=ord-2 conflict, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "GET",
		Path:       "/v1/orders/ord-1",
		Query:      map[string]string{"order_id": "ord-1"},
		Credential: "Bearer all-scopes",
	}); r.Status != 200 {
		t.Fatalf("expected 200 on matching GET /v1/orders/ord-1?order_id=ord-1, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "PUT",
		Path:       "/v1/orders/ord-1",
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"order_id\":\"ord-2\",\"idempotency_key\":\"k-u\",\"next_state\":\"done\",\"next_version\":\"rev-2\"}"),
	}); r.Status != 400 {
		t.Fatalf("expected 400 on PUT body order_id conflict with path, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "PUT",
		Path:       "/v1/orders/ord-1",
		Query:      map[string]string{"order_id": "ord-2"},
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"order_id\":\"ord-1\",\"idempotency_key\":\"k-u\",\"next_state\":\"done\",\"next_version\":\"rev-2\"}"),
	}); r.Status != 400 {
		t.Fatalf("expected 400 on PUT query order_id conflict with path, got status=%d body=%s", r.Status, string(r.Body))
	}
	// PUT omitting path field in body must bind authorized path value cleanly (200).
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "PUT",
		Path:       "/v1/orders/ord-1",
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"idempotency_key\":\"k-u\",\"next_state\":\"done\",\"next_version\":\"rev-2\"}"),
	}); r.Status != 200 || !strings.Contains(string(r.Body), "\"order_id\":\"ord-1\"") {
		t.Fatalf("expected 200 targeting ord-1 when PUT omits order_id in body, got status=%d body=%s", r.Status, string(r.Body))
	}

	// 8b. Missing required query parameter on DELETE / GET must return HTTP 400; optional Option query params may be omitted (200).
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "DELETE",
		Path:       "/v1/orders/ord-1",
		Credential: "Bearer all-scopes",
	}); r.Status != 400 || !strings.Contains(string(r.Body), "missing required query parameter") {
		t.Fatalf("expected 400 missing required query parameter on DELETE /v1/orders/ord-1 without idempotency_key, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "GET",
		Path:       "/v1/orders",
		Credential: "Bearer all-scopes",
	}); r.Status != 400 || !strings.Contains(string(r.Body), "missing required query parameter") {
		t.Fatalf("expected 400 missing required query parameter on GET /v1/orders without query params, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "GET",
		Path:       "/v1/search",
		Credential: "Bearer all-scopes",
	}); r.Status != 200 {
		t.Fatalf("expected 200 on GET /v1/search when all Option query params are omitted, got status=%d body=%s", r.Status, string(r.Body))
	}

	// 9. Missing required JSON fields & null required fields must return 400 (matching eval/json_ops.go).
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "POST",
		Path:       "/v1/orders",
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"order_id\":\"ord-partial\"}"),
	}); r.Status != 400 || !strings.Contains(string(r.Body), "missing required JSON field") {
		t.Fatalf("expected 400 missing required JSON field on partial POST, got status=%d body=%s", r.Status, string(r.Body))
	}
	if r := svc.Dispatch(ctx, DispatchRequest{
		Method:     "POST",
		Path:       "/v1/orders",
		Credential: "Bearer all-scopes",
		Body:       []byte("{\"order_id\":\"ord-n\",\"idempotency_key\":\"k-n\",\"sku\":\"s-n\",\"qty\":null,\"unit_cents\":100}"),
	}); r.Status != 400 {
		t.Fatalf("expected 400 on null required integer field, got status=%d body=%s", r.Status, string(r.Body))
	}
}

type probeQueryTransport struct {
	inner    ClientTransport
	captured *map[string]string
}

func (p probeQueryTransport) Do(ctx context.Context, req TransportRequest) (TransportResponse, error) {
	*p.captured = req.Query
	return p.inner.Do(ctx, req)
}

type cancelAfterFirstTransport struct {
	cancel context.CancelFunc
	calls  *int
}

func (t cancelAfterFirstTransport) Do(_ context.Context, _ TransportRequest) (TransportResponse, error) {
	*t.calls++
	t.cancel()
	return TransportResponse{Status: 503}, nil
}

func TestWorkflowTimeoutAndMidCompensationCrashRecovery(t *testing.T) {
	ctx := context.Background()
	wfStore := &fileWFStore{dir: t.TempDir()}
	tracer := NewTraceRecorder()

	// Step 2 sleeps past TimeoutMS (20ms); compensator void_payment succeeds,
	// then compensator release_stock crashes on first attempt, persisting
	// WorkflowCompensating. Resuming must ONLY finish release_stock!
	var allocCalls, voidCalls, releaseCalls int
	h1 := DefaultOrderFulfillmentHandlers()
	h1.StepAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		allocCalls++
		st.Allocated = true
		return st, nil
	}
	h1.StepCapturePayment = func(sctx context.Context, st FulfillmentState) (FulfillmentState, error) {
		select {
		case <-time.After(80 * time.Millisecond):
			return st, nil
		case <-sctx.Done():
			return st, sctx.Err()
		}
	}
	h1.CompensateAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		releaseCalls++
		if releaseCalls == 1 {
			return st, NewAppError(ErrCodeUnavailable, 503, true, "simulated crash during release_stock compensation")
		}
		st.Allocated = false
		st.Compensated = true
		return st, nil
	}

	r1 := NewOrderFulfillmentRunner(h1, wfStore, tracer, nil)
	cp1, err := r1.Start(ctx, "wf-midcomp-1", FulfillmentState{OrderID: "ord-9", StepTag: "init"}, "v1")
	if err == nil || cp1.Status != WorkflowCompensating {
		t.Fatalf("expected WorkflowCompensating after mid-compensation crash, got status=%q err=%v", cp1.Status, err)
	}
	if allocCalls != 1 || releaseCalls != 1 || voidCalls != 0 {
		t.Fatalf("unexpected call counts before crash recovery: alloc=%d release=%d", allocCalls, releaseCalls)
	}

	// Simulate process restart and load persisted checkpoint.
	h2 := DefaultOrderFulfillmentHandlers()
	h2.StepAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		t.Fatalf("allocate_stock must NOT re-execute during compensation resume")
		return st, nil
	}
	h2.CompensateCapturePayment = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		t.Fatalf("void_payment was not completed forward step and must NOT run")
		return st, nil
	}
	h2.CompensateAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		releaseCalls++
		st.Allocated = false
		st.Compensated = true
		return st, nil
	}
	r2 := NewOrderFulfillmentRunner(h2, wfStore, tracer, nil)
	loaded, err := r2.LoadCheckpoint(ctx, "wf-midcomp-1")
	if err != nil {
		t.Fatalf("LoadCheckpoint: %v", err)
	}
	resumed, err := r2.Resume(ctx, loaded, CurrentVersionPins("v1"))
	if AppErrorCode(err) != ErrCodeConflict || resumed.Status != WorkflowCompensated || releaseCalls != 2 || len(resumed.CompensatedSteps) != 1 || resumed.CompensatedSteps[0] != "allocate_stock" {
		t.Fatalf("mid-compensation resume failed: status=%q releaseCalls=%d comp=%v err=%v", resumed.Status, releaseCalls, resumed.CompensatedSteps, err)
	}

	// Non-retryable compensator error transitions to WorkflowFailed and rejects subsequent Resume cleanly.
	permHandlers := DefaultOrderFulfillmentHandlers()
	permHandlers.StepCapturePayment = h1.StepCapturePayment
	permHandlers.CompensateAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		return st, NewAppError(ErrCodeValidation, 400, false, "permanent compensator failure")
	}
	rFail := NewOrderFulfillmentRunner(permHandlers, wfStore, tracer, nil)
	failedCP, failErr := rFail.Start(ctx, "wf-permfail-1", FulfillmentState{OrderID: "ord-10", StepTag: "init"}, "v1")
	if failErr == nil || failedCP.Status != WorkflowFailed {
		t.Fatalf("expected WorkflowFailed on permanent compensator error, got status=%q err=%v", failedCP.Status, failErr)
	}
	if _, err := rFail.Resume(ctx, failedCP, CurrentVersionPins("v1")); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("expected INCOMPATIBLE_CHECKPOINT when resuming terminal failed workflow, got %v", err)
	}

	// Nil compensator handler MUST return error and end WorkflowFailed (NEVER skip and end WorkflowCompensated!).
	nilCompHandlers := DefaultOrderFulfillmentHandlers()
	nilCompHandlers.StepCapturePayment = h1.StepCapturePayment
	nilCompHandlers.CompensateAllocateStock = nil
	rNilComp := NewOrderFulfillmentRunner(nilCompHandlers, wfStore, tracer, nil)
	nilCP, nilErr := rNilComp.Start(ctx, "wf-nilcomp-1", FulfillmentState{OrderID: "ord-11", StepTag: "init"}, "v1")
	if nilErr == nil || AppErrorCode(nilErr) != ErrCodeInternal || nilCP.Status != WorkflowFailed {
		t.Fatalf("expected INTERNAL_ERROR and WorkflowFailed for nil compensator, got status=%q err=%v", nilCP.Status, nilErr)
	}

	// Persist error BEFORE compensation must abort without invoking any compensator!
	failBeforeCompStore := &failingWFStore{inner: wfStore, failOnCall: 3} // 1:start, 2:after step 0, 3:pre-compensation persist
	var compRanAfterPersistErr bool
	persistHandlers := DefaultOrderFulfillmentHandlers()
	persistHandlers.StepCapturePayment = h1.StepCapturePayment
	persistHandlers.CompensateAllocateStock = func(_ context.Context, st FulfillmentState) (FulfillmentState, error) {
		compRanAfterPersistErr = true
		return st, nil
	}
	rPersPre := NewOrderFulfillmentRunner(persistHandlers, failBeforeCompStore, tracer, nil)
	if _, perr := rPersPre.Start(ctx, "wf-pers-pre", FulfillmentState{OrderID: "ord-12", StepTag: "init"}, "v1"); perr == nil || compRanAfterPersistErr {
		t.Fatalf("expected pre-compensation persist error to prevent compensator execution: err=%v compRan=%v", perr, compRanAfterPersistErr)
	}

	// Persist error DURING compensation (after compensator ran) must propagate error and NOT end WorkflowCompensated!
	failDuringCompStore := &failingWFStore{inner: wfStore, failOnCall: 4} // 1:start, 2:step0, 3:pre-comp, 4:after comp0
	rPersMid := NewOrderFulfillmentRunner(persistHandlers, failDuringCompStore, tracer, nil)
	midCP, midErr := rPersMid.Start(ctx, "wf-pers-mid", FulfillmentState{OrderID: "ord-13", StepTag: "init"}, "v1")
	if midErr == nil || midCP.Status == WorkflowCompensated {
		t.Fatalf("expected mid-compensation persist error to fail instead of reporting WorkflowCompensated: status=%q err=%v", midCP.Status, midErr)
	}

	// Verify Protocol Restore pin rejection.
	proto := NewSettlementProtocolMachine("sess-1", tracer)
	rawSnap, err := proto.Snapshot("v1")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var snapObj ProtocolSnapshot
	if err := json.Unmarshal(rawSnap, &snapObj); err != nil {
		t.Fatalf("Unmarshal ProtocolSnapshot: %v", err)
	}
	snapObj.Pins.PlanDigest = "tampered"
	tamperedRaw, _ := CanonicalJSON(snapObj)
	if err := proto.Restore(tamperedRaw); AppErrorCode(err) != ErrCodeIncompatibleCheckpoint {
		t.Fatalf("expected INCOMPATIBLE_CHECKPOINT on protocol restore with wrong pin, got %v", err)
	}
}

type failingWFStore struct {
	inner      WorkflowCheckpointStore
	calls      int
	failOnCall int
}

func (f *failingWFStore) SaveWorkflowCheckpoint(ctx context.Context, id string, raw []byte) error {
	f.calls++
	if f.calls == f.failOnCall {
		return NewAppError(ErrCodeUnavailable, 503, true, "simulated checkpoint persist failure on call %d", f.calls)
	}
	return f.inner.SaveWorkflowCheckpoint(ctx, id, raw)
}

func (f *failingWFStore) LoadWorkflowCheckpoint(ctx context.Context, id string) ([]byte, error) {
	return f.inner.LoadWorkflowCheckpoint(ctx, id)
}

func TestCLIAdapterOptionFlagsBundledHelpAndNilWriters(t *testing.T) {
	ctx := context.Background()
	tracer := NewTraceRecorder()
	svc, err := NewLedgerService(DefaultLedgerServiceHandlers{}, ledgerAuth{}, tracer)
	if err != nil {
		t.Fatalf("NewLedgerService: %v", err)
	}
	client, _ := NewLedgerClient(NewLedgerServiceInProcessTransport(svc), ledgerCreds{}, tracer, nil)

	runner := NewLedgerctlCLI(NewLedgerctlCLILedgerClientAdapter(client), tracer)

	// Command-specific --help succeeds cleanly (exit code 0) even with nil readers/writers.
	if code := runner.Run(ctx, []string{"list", "--help"}, nil, nil, nil); code != 0 {
		t.Fatalf("Run list --help exit code = %d, want 0", code)
	}

	var out, errBuf bytes.Buffer
	if code := runner.Run(ctx, []string{"summary", "--help"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("Run summary --help exit code = %d (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Show order summary") {
		t.Fatalf("expected command summary in --help output, got %q", out.String())
	}

	// CLI->Client adapter with Option flags & NamedWindow type conversion!
	out.Reset()
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"summary", "--window", "hourly"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("CLI summary via NamedWindow adapter exit code = %d (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "\"hourly\"") {
		t.Fatalf("expected hourly label in CLI output, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"search", "--tag_opt", "sale", "--min_qty", "3", "--active_only=true"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("CLI search with Option flags exit code = %d (stderr=%q)", code, errBuf.String())
	}
	if code := runner.Run(ctx, []string{"search", "--active_only=false"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("CLI search with --active_only=false exit code = %d (stderr=%q)", code, errBuf.String())
	}

	// Bundled short boolean+value flag error check: -dz where z is unknown must fail cleanly.
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"list", "-dz"}, nil, &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "z") {
		t.Fatalf("expected non-zero exit code & unknown flag error on -dz, code=%d stderr=%q", code, errBuf.String())
	}
	// Bundled non-boolean flag -dl must be rejected explicitly; unbundled -d -l 5 and -d -l5 must succeed.
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"list", "-dl", "5"}, nil, &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "cannot be bundled") {
		t.Fatalf("expected non-boolean bundling error on -dl, code=%d stderr=%q", code, errBuf.String())
	}
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"list", "-d", "-l", "5"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("unbundled short flags -d -l 5 failed: code=%d stderr=%q", code, errBuf.String())
	}
	errBuf.Reset()
	if code := runner.Run(ctx, []string{"list", "-d", "-l5"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("short value-attached flag -l5 failed: code=%d stderr=%q", code, errBuf.String())
	}

	// Client invalid HTTP header/status 429 tolerance check ensures compile stability of client error decoder.
	ae429 := decodeClientError(http.StatusTooManyRequests, nil)
	if !ae429.Retryable || ae429.Code != ErrCodeUnavailable {
		t.Fatalf("expected retryable UNAVAILABLE on 429, got %+v", ae429)
	}
}
`
