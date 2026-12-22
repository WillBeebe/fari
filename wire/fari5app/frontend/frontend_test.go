package frontend

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func formatDiags(diags ir.DiagList) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Error())
		b.WriteByte('\n')
	}
	return b.String()
}

func compileMustPass(t *testing.T, name, src string) *CompileResult {
	t.Helper()
	res, diags := Compile(name, []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Compile(%s) failed unexpectedly:\n%s", name, formatDiags(diags))
	}
	if res == nil || res.Program == nil || res.Verify == nil {
		t.Fatalf("Compile(%s) returned nil program/verify without diagnostics", name)
	}
	return res
}

func assertFormatIdempotentAndDigestInvariant(t *testing.T, name, src string, orig *CompileResult) {
	t.Helper()
	fmt1, diags1 := Format([]byte(src))
	if diags1.HasErrors() {
		t.Fatalf("Format(%s) pass 1 failed:\n%s", name, formatDiags(diags1))
	}
	fmt2, diags2 := Format(fmt1)
	if diags2.HasErrors() {
		t.Fatalf("Format(%s) pass 2 failed:\n%s\nformatted:\n%s", name, formatDiags(diags2), string(fmt1))
	}
	if !bytes.Equal(fmt1, fmt2) {
		t.Fatalf("Format(%s) not idempotent:\n--- pass 1 ---\n%s\n--- pass 2 ---\n%s", name, string(fmt1), string(fmt2))
	}
	resFmt := compileMustPass(t, name+".fmt", string(fmt1))
	if resFmt.Verify.InterfaceDigest != orig.Verify.InterfaceDigest {
		t.Fatalf("Format(%s) changed InterfaceDigest: got %s want %s\nformatted:\n%s",
			name, resFmt.Verify.InterfaceDigest, orig.Verify.InterfaceDigest, string(fmt1))
	}
	if resFmt.Verify.PlanDigest != orig.Verify.PlanDigest {
		t.Fatalf("Format(%s) changed PlanDigest: got %s want %s\nformatted:\n%s",
			name, resFmt.Verify.PlanDigest, orig.Verify.PlanDigest, string(fmt1))
	}
}

func TestIsApplicationDistinguishesConversation(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{
			name: "standard application",
			src:  "fari 5\nexport application health_demo\n",
			want: true,
		},
		{
			name: "bom and leading comments",
			src:  "\xef\xbb\xbf# leading comment\n\n# second\nfari 5\n# between\nexport application bom_app\n",
			want: true,
		},
		{
			name: "conversation profile",
			src:  "fari 5\nexport conversation chat_demo\n",
			want: false,
		},
		{
			name: "legacy fari 4",
			src:  "fari 4\nexport application old_app\n",
			want: false,
		},
		{
			name: "empty source",
			src:  "   \n# comment only\n",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsApplication([]byte(tc.src)); got != tc.want {
				t.Fatalf("IsApplication(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestP1_1HealthFold64SampleFixture(t *testing.T) {
	const src = `fari 5
export application health_monitor

export choice Sample
    Healthy
    Fault
end

export decision consecutive_healthy(samples: Seq<Sample, 0, 64>) -> UInt8
    fold samples init 0 max_steps 64 |acc, s|
        match s
            Healthy -> if acc + 1 >= 3 then fold_break(3) else fold_continue(acc + 1) end
            Fault -> fold_continue(0)
        end
    end
end
`
	res := compileMustPass(t, "health_monitor.fari", src)
	if res.Program.Module != "health_monitor" {
		t.Fatalf("Program.Module = %q, want health_monitor", res.Program.Module)
	}
	if len(res.Program.Functions) != 1 || !res.Program.Functions[0].IsDecision || !res.Program.Functions[0].Export {
		t.Fatalf("expected exported decision consecutive_healthy, got %+v", res.Program.Functions)
	}
	ex := res.Verify.Explain
	if ex == nil {
		t.Fatalf("expected non-nil ExplainReport")
	}
	if len(ex.BoundedLoops) != 1 || ex.BoundedLoops[0].MaxSteps != 64 || !ex.BoundedLoops[0].EarlyExit {
		t.Fatalf("unexpected BoundedLoops report: %+v", ex.BoundedLoops)
	}
	if len(ex.Coverage) != 1 || !ex.Coverage[0].Exhaustive {
		t.Fatalf("expected exhaustive match coverage, got %+v", ex.Coverage)
	}
	if ex.Work.MaxCollectionCap < 64 {
		t.Fatalf("expected MaxCollectionCap >= 64, got %d", ex.Work.MaxCollectionCap)
	}
	if res.Verify.InterfaceDigest == "" || res.Verify.PlanDigest == "" {
		t.Fatalf("expected non-empty digests: iface=%q plan=%q", res.Verify.InterfaceDigest, res.Verify.PlanDigest)
	}
	assertFormatIdempotentAndDigestInvariant(t, "health_monitor.fari", src, res)
}

func TestP1CoreLanguageGenericsCollectionsAndClosures(t *testing.T) {
	const src = `fari 5
export application p1_core_suite

profile
    max_loop_steps 2048
    allow_float64 true
    float_nan canonical
    float_inf reject
    float_rounding half_even
end

export record Box<T>
    value: T
end

export type Pair<A, B> = (A, B)

export record Point
    x: Int64
    y: Int64
end

export choice Node
    Leaf(val: Int64)
    PairNode(left: Ref<NodeArena, Node>, right: Ref<NodeArena, Node>)
end

export choice Event
    Ping
    Metric(code: Int64, label: Utf8<0, 16>)
end

arena NodeArena<Node, 32>

pure fn double_i64(n: Int64) -> Int64
    n * 2
end

pure fn cmp_i64(a: Int64, b: Int64) -> Int8
    if a < b then
        -1i8
    else
        if a > b then 1i8 else 0i8 end
    end
end

export fn test_records_generics_and_early_return(p: Point, flag: Bool) -> Int64
    if flag then
        return p.x
    end
    let p2: Point = Point { ..p, y: p.y + 10 }
    let boxed: Box<Int64> = Box<Int64> { value: p2.y }
    let pr: Pair<Int64, Bool> = (boxed.value, true)
    let ev: Event = Event.Metric(7, "ok")
    let ev2: Event = Metric { code: 9, label: "hi" }
    let ev3: Event = Event.Ping
    let v1: Int64 = match ev
        Ping -> 0
        Metric(c, _) -> c
    end
    let v2: Int64 = match ev2
        Ping -> 0
        Metric { code: c, label: _ } -> c
    end
    let v3: Int64 = match ev3
        Ping -> 1
        Metric(_, _) -> 2
    end
    pr.0 + v1 + v2 + v3
end

export fn test_collections_and_free_aliases(xs: Seq<Int64, 1, 4>, ys: Seq<Int64, 1, 4>) -> UInt64
    let a: Seq<Int64, 2, 8> = seq_concat(xs, ys)
    let b: Seq<Int64, 2, 5> = xs.append(42)
    let c: Seq<Int64, 1, 1> = xs.slice(0, 1)
    let rev: Seq<Int64, 1, 4> = xs.reverse()
    let dist: Seq<Int64, 1, 4> = xs.distinct()
    let zipped: Seq<(Int64, Int64), 1, 4> = xs.zip(ys)
    let mapped: Seq<Int64, 1, 4> = xs.map(double_i64)
    let sorted: Seq<Int64, 1, 4> = xs.sort(cmp_i64)
    let sorted_key: Seq<Int64, 1, 4> = seq_sort(xs, order: desc, key: fn(v: Int64) -> Int64 => v)
    let m0: Map<Int64, Bool, 4> = map_new<Int64, Bool, 4>()
    let m1: Map<Int64, Bool, 5> = map_put(m0, 1, true)
    let m2: Map<Int64, Bool, 5> = m1.delete(1)
    let s0: Set<Int64, 4> = set_new<Int64, 4>()
    let s1: Set<Int64, 5> = s0.add(3)
    let s2: Set<Int64, 5> = s1.diff(s1)
    let q0: Queue<Int64, 4> = queue_new<Int64, 4>()
    let q1: Queue<Int64, 5> = q0.push(10)
    let pq0: PQueue<Int64, Int64, asc, 4> = pqueue_new<Int64, Int64, asc, 4>()
    let pq1: PQueue<Int64, Int64, asc, 5> = pq0.push(10, 1)
    let ar0: Arena<NodeArena, Node, 32> = arena_new<NodeArena, Node, 32>()
    let _ = a.len() + b.len() + c.len() + rev.len() + dist.len() + zipped.len() + mapped.len() + sorted.len() + sorted_key.len()
    let _ = m2.len() + s2.len() + q1.len() + pq1.len()
    ar0.len()
end

export fn test_strings_bytes_regex_json_time(s: Utf8<0, 16>, b: Bytes<0, 8>, j: JsonValue<8, 256>) -> Result<Int64, Unit>
    let s2: Utf8<0, 32> = s.concat(s)
    let bs: Bytes<0, 16> = s.to_bytes()
    let _u: Utf8<0, 16> = from_bytes(bs)?
    let b2: Bytes<0, 16> = b.concat(b)
    let hx: Utf8<0, 16> = b.hex_encode()
    let _db: Bytes<0, 8> = hex_decode(hx)?
    let matched: Bool = regex_match("^[a-z]+$", s2, max_input_bytes: 32, max_steps: 256)
    let _enc: Utf8<0, 4096> = json_encode(j)?
    let pres: JsonPresence<JsonValue<8, 256>> = j.presence_of("k")
    let pScore: Int64 = match pres
        Missing -> 0
        Null -> 1
        Present(_) -> 2
    end
    let t0: Timestamp<ms> = from_unix_millis(1000)
    let d0: Duration<ms> = duration_from_unit<ms>(50)
    let t1: Timestamp<ms> = t0.add(d0)
    let diff: Duration<ms> = t1.diff(t0)
    let _d2: Duration<ms> = diff.mul(2)
    let f: Float64<canonical, reject, half_even> = 1.5
    let fx: Fixed<2, 10, half_even> = fixed(125, 2)
    let _ = fx
    let base: Int64 = if matched && !is_nan(f) then t1.unix_millis() else 0 end
    let total: Int64 = repeat max_iters 4 with i: Int64 = 0, acc: Int64 = base
        if i >= 3 then
            break acc
        end
        continue(i + 1, acc + pScore + (b2.len() as Int64))
    end
    Ok(total)
end

export fn test_closures_and_defunctionalization(base: Int64, xs: Seq<Int64, 0, 8>) -> Int64
    let scale: Int64 = 3
    let adder = fn(x: Int64) -> Int64 do x + base * scale end
    let mapped: Seq<Int64, 0, 8> = xs.map(adder)
    let filtered: Seq<Int64, 0, 8> = mapped.filter(fn(v: Int64) -> Bool => v > base)
    let once_fn = once fn(z: Int64) -> Int64 do z + base end
    let out: Int64 = once_fn(10)
    out + (filtered.len() as Int64)
end
`
	res := compileMustPass(t, "p1_core_suite.fari", src)
	// Check generic monomorphization emitted Box__Int64 and Pair__Int64__Bool.
	if res.Program.LookupType("Box__Int64") == nil {
		t.Fatalf("expected monomorphized type Box__Int64")
	}
	if res.Program.LookupType("Pair__Int64_Bool") == nil {
		t.Fatalf("expected monomorphized type Pair__Int64_Bool")
	}
	// Check closure defunctionalization populated ClosureTag, Captures, and ClosureVariant metadata.
	fnCl := res.Program.LookupFunc("test_closures_and_defunctionalization")
	if fnCl == nil || fnCl.Body == nil {
		t.Fatalf("missing test_closures_and_defunctionalization")
	}
	var foundAdder, foundOnce bool
	for _, st := range fnCl.Body.Stmts {
		if st.Kind == ir.StmtLet && st.Value != nil && st.Value.Kind == ir.ExprMakeClosure {
			cl := st.Value
			if st.Name == "adder" {
				foundAdder = true
				if cl.ClosureTag == "" || len(cl.Captures) != 2 || cl.Type == nil || len(cl.Type.ClosureVariants) != 1 || len(cl.Type.ClosureVariants[0].EnvFields) != 2 || cl.Type.MaxEnvBytes != 16 {
					t.Fatalf("invalid defunctionalized adder closure: tag=%q captures=%d variants=%+v envBytes=%d",
						cl.ClosureTag, len(cl.Captures), cl.Type.ClosureVariants, cl.Type.MaxEnvBytes)
				}
			}
			if st.Name == "once_fn" {
				foundOnce = true
				if !cl.Once || cl.Type == nil || !cl.Type.Once {
					t.Fatalf("expected once_fn to have Once=true")
				}
			}
		}
	}
	if !foundAdder || !foundOnce {
		t.Fatalf("expected both adder and once_fn closures, got adder=%v once=%v", foundAdder, foundOnce)
	}
	assertFormatIdempotentAndDigestInvariant(t, "p1_core_suite.fari", src, res)
}

func TestP2ThroughP7FullApplicationProgram(t *testing.T) {
	const src = `fari 5
export application durable_job_app

profile
    max_loop_steps 1024
    max_actors 32
    max_pending_tickets 16
end

import "std/core" interface "sha256:0000"

export record JobReq
    id: Utf8<1, 32>
    payload: Utf8<0, 128>
end

export record JobState
    count: Int64
    last_id: Utf8<0, 32>
end

export record JobReply
    ok: Bool
    count: Int64
end

export record UIState
    open: Bool
    count: Int64
    filter: Utf8<0, 32>
end

export choice UIEvent
    Toggle
    Submit(text: Utf8<0, 32>)
end

effect run_job
    kind external
    request JobReq
    result JobReply
    capability "jobs.run"
    max_calls 16
    max_request_bytes 4096
    max_result_bytes 4096
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
    compensator undo_job
    retry max_attempts 2 backoff exponential initial_backoff 100 ms max_backoff 1000 ms idempotent_only true
end

effect undo_job
    kind compensate
    request JobReq
    result Unit
    capability "jobs.undo"
    max_calls 16
    max_request_bytes 4096
    max_result_bytes 64
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
end

effect log_store
    kind store
    request JobState
    result Unit
    capability "jobs.store"
    max_calls 16
    max_request_bytes 4096
    max_result_bytes 64
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
end

export fn init_sm(req: JobReq) -> JobState
    JobState { count: 0, last_id: req.id }
end

export fn step_sm(st: JobState, req: JobReq) -> JobState requires {await, external, checkpoint, compensate, run_job}
    defer compensate undo_job(req)
    let rep: JobReply = await run_job(req) timeout 2500 ms
    let next: JobState = JobState { count: st.count + rep.count, last_id: req.id }
    checkpoint(next)
    next
end

export fn run_workflow_step(req: JobReq) -> JobReply requires {external, await, compensate, clock, run_job}
    compensate undo_job(req) do
        retry max_attempts 3 backoff exponential initial_backoff 100 ms max_backoff 1000 ms idempotent_only true do
            deadline duration(3000, ms) do
                perform run_job(req)
            else
                JobReply { ok: false, count: 0 }
            end
        end
    end
end

export fn handle_route(req: JobReq) -> JobReply requires {external, run_job}
    perform run_job(req)
end

export fn validate_text(s: Utf8<0, 32>) -> Bool
    s.byte_len() > 0
end

export fn run_concurrency(req: JobReq) -> Int64 requires {spawn, send, await, external, clock, checkpoint, run_job}
    let w1: ActorRef<Worker, JobReq, JobReply> = spawn Worker(JobState { count: 0, last_id: "" })
    let w2: ActorRef<Worker, JobReq, JobReply> = spawn Worker(JobState { count: 1, last_id: "" })
    send(w1, req)
    let r1: JobReply = ask(w1, req)
    let raced: JobReply = race
        a -> ask(w1, req)
        b -> ask(w2, req)
    end
    let joined: (JobReply, JobReply) = join
        first -> ask(w1, req)
        second -> ask(w2, req)
    end
    let qres: Seq<JobReply, 1, 2> = quorum 1
        p1 -> ask(w1, req)
        p2 -> ask(w2, req)
    end
    let tk: Ticket<run_job, JobReply> = request run_job(req)
    let sel: Int64 = select
        arm ready from tk as v -> v.count
        else -> do
            cancel(tk)
            0
        end
    end
    let tk2: Ticket<run_job, JobReply> = request run_job(req)
    cancel(tk2)
    let tk3: Ticket<run_job, JobReply> = request run_job(req)
    let _rec: Result<JobReply, Unit> = reconcile(tk3, "op-1")
    let restored: JobState = restore<JobState>(b"snap")
    r1.count + raced.count + joined.0.count + (qres.len() as Int64) + sel + restored.count
end

export fn check_id_len(n: Int64) -> Bool
    n >= 0
end

state_machine
    init init_sm
    step step_sm
    input JobReq
    state JobState
    event JobReq
    reply JobState
    budget max_steps 64 max_calls 8 max_wall_time 10000 ms
    checkpoint state JobState pending_tickets 4 require_exact_pins true do
        counter processed: Int64
    end
    continuation manual_resume on run_job(rep: JobReply)
        capture saved: Int64
        body
            saved + rep.count
    end
end

export actor Worker
    state JobState
    init JobState { count: 0, last_id: "" }
    message JobReq
    reply JobReply
    mailbox_limit 16
    backpressure reject
    per_sender_order true
    requires {external, run_job}
    on handle_req(msg: JobReq) requires {external, run_job}
        let rep: JobReply = perform run_job(msg)
        rep
    end
end

export supervisor JobSup
    strategy one_for_one
    max_restarts 3
    window 60000 ms
    epoch_increment true
    on_exhausted escalate
    child primary actor Worker restart permanent shutdown 5000 ms
end

store JobsDB
    kind relational
    version "2"
    entity jobs key Utf8<1, 32> value JobState max_records 1000 index last_id unique id
    transaction create_job reads jobs writes jobs max_ops 4
    migration m1_2 from "1" to "2" host_approval true reversible true step "add index"
end

service JobsService
    version "1.0.0"
    store JobsDB
    limits max_calls 64 max_wall_time 5000 ms
    route submit POST "/jobs" input JobReq output JobReply handler handle_route auth "bearer" idempotency_key "req.id" requires {external}
end

workflow JobPipeline
    input JobReq
    state JobState
    output JobReply
    checkpoint state JobState pending_tickets 4 require_exact_pins true
    compensation_order reverse
    step exec fn run_workflow_step compensator undo_job retry max_attempts 2 backoff fixed initial_backoff 50 ms max_backoff 200 ms idempotent_only true timeout 5000 ms
end

protocol JobProto
    roles client, server
    initial Idle
    terminals Done
    transition Idle -> Done client to server Submit: JobReq deadline 3000 ms
end

cli jobs_cli
    summary "Manage durable jobs"
    command run description "Submit a job" handler handle_route route submit arg id: Utf8<1, 32> required flag verbose: Bool short "v" default "false"
end

client JobsClient
    service JobsService
    auth "bearer"
    endpoint submit route submit input JobReq output JobReply retry max_attempts 2 backoff linear initial_backoff 100 ms max_backoff 500 ms idempotent_only true timeout 3000 ms
end

ui JobsUI
    interactive true
    root Dashboard
    escape_html true
    keyboard_nav true
    reduced_motion true
    route "/" component Dashboard title "Jobs"
    stream job_events sse "/events" event UIEvent queue_limit 64 ordered true reconnect 1000 ms
    style base_css scope ".panel" reduced_motion true
        token "gap" "8px"
        rule ".panel" { "display": "grid", "gap": "8px" }
    end
    component Dashboard
        state UIState
        init UIState { open: false, count: 0, filter: "" }
        event UIEvent
        keyed_patching true
        prop title: Utf8<0, 32>
        derived label: Utf8<0, 32> = state.filter
        on Toggle(ev: UIEvent)
            UIState { open: !state.open, count: state.count + 1, filter: state.filter }
        end
        view
            element "main" class "panel" on click -> Toggle aria "role" "main" do
                text "Jobs Dashboard"
                virtual_list item row item_height 32 viewport 20 overscan 4 max_items 500
                    text "row"
                end
                table caption "Recent Jobs" max_rows 100
                    column id "ID"
                end
                dialog title "Details" open state.open on_close Toggle
                    text "Job Details"
                end
                form on_submit Submit
                    field filter: Utf8<0, 32> required
                end
                svg width 320 height 180 max_elements 64 view_box "0 0 320 180"
                canvas width 320 height 180 max_ops 128
            end
    end
end

generator gen_count
    kind int_range
    output Int64
    min_int 0
    max_int 100
end

property prop_non_negative
    forall n: Int64 from gen_count
    precondition n >= 0
    invariant check_id_len(n)
    max_cases 50
    shrink_max_steps 32
    virtual_clock true
    differential true
end

scenario scen_happy_path
    entry init_sm
    seed 42
    virtual_clock_init 1000
    event at 100 ms submit 1
    fault at 200 delay ticket "run_job" delay 50 ms
    assert ok_check true "baseline invariant"
    differential true
end
`
	res := compileMustPass(t, "durable_job_app.fari", src)
	if res.Program.StateMachine == nil {
		t.Fatalf("expected lowered StateMachine")
	}
	// Verify both explicit manual_resume AND auto-extracted await continuation exist!
	var hasManual, hasAuto bool
	for _, c := range res.Program.StateMachine.Continuations {
		if c.ID == "manual_resume" {
			hasManual = true
		}
		if strings.HasPrefix(c.ID, "await_run_job_") {
			hasAuto = true
		}
	}
	if !hasManual || !hasAuto {
		t.Fatalf("expected both explicit and auto-extracted await continuations, got %+v", res.Program.StateMachine.Continuations)
	}
	if len(res.Program.Actors) != 1 || len(res.Program.Supervisors) != 1 ||
		len(res.Program.Services) != 1 || len(res.Program.Workflows) != 1 ||
		len(res.Program.Stores) != 1 || len(res.Program.Protocols) != 1 ||
		len(res.Program.CLIs) != 1 || len(res.Program.Clients) != 1 ||
		len(res.Program.UIs) != 1 || len(res.Program.Generators) != 1 ||
		len(res.Program.Properties) != 1 || len(res.Program.Scenarios) != 1 {
		t.Fatalf("missing lowered P2-P7 specs in program")
	}
	if len(res.Program.Services[0].Routes) != 1 || res.Program.Services[0].Routes[0].IdempotencyKeyExpr != "req.id" {
		t.Fatalf("expected service route idempotency_key \"req.id\", got %+v", res.Program.Services[0].Routes)
	}
	assertFormatIdempotentAndDigestInvariant(t, "durable_job_app.fari", src, res)
	fmtBytes, _ := Format([]byte(src))
	if !strings.Contains(string(fmtBytes), `idempotency_key "req.id"`) {
		t.Fatalf("Format() dropped route idempotency_key:\n%s", string(fmtBytes))
	}
	resFmt := compileMustPass(t, "durable_job_app.fmt.fari", string(fmtBytes))
	if resFmt.Program.Services[0].Routes[0].IdempotencyKeyExpr != "req.id" {
		t.Fatalf("re-parsed formatted service route lost idempotency_key: %+v", resFmt.Program.Services[0].Routes[0])
	}
}

func TestNegativeDiagnosticsExactSpans(t *testing.T) {
	type negCase struct {
		name     string
		file     string
		src      string
		wantCode ir.DiagCode
		wantLine int
		wantSub  string
	}
	cases := []negCase{
		{
			name:     "malformed syntax missing fari 5 header",
			file:     "bad_hdr.fari",
			src:      "export application oops\n",
			wantCode: ir.ErrSyntax,
			wantLine: 1,
			wantSub:  "fari 5",
		},
		{
			name:     "export conversation rejected by app frontend",
			file:     "conv.fari",
			src:      "fari 5\nexport conversation my_chat\n",
			wantCode: ir.ErrSyntax,
			wantLine: 2,
			wantSub:  "application",
		},
		{
			name:     "unclosed function block",
			file:     "unclosed.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    1\n",
			wantCode: ir.ErrSyntax,
			wantLine: 5,
			wantSub:  "end",
		},
		{
			name:     "unterminated string literal",
			file:     "unterm.fari",
			src:      "fari 5\nexport application a\nfn f() -> Utf8<0, 8>\n    \"unterminated\nend\n",
			wantCode: ir.ErrSyntax,
			wantLine: 4,
			wantSub:  "unterminated",
		},
		{
			name:     "non-exhaustive match missing variant",
			file:     "nonexh.fari",
			src:      "fari 5\nexport application a\nchoice S\n    A\n    B\nend\nfn f(x: S) -> Int64\n    match x\n        A -> 1\n    end\nend\n",
			wantCode: ir.ErrCover,
			wantLine: 8,
			wantSub:  "non-exhaustive",
		},
		{
			name:     "guarded match arm without unguarded fallback",
			file:     "guarded.fari",
			src:      "fari 5\nexport application a\nchoice S\n    A\n    B\nend\nfn f(x: S, ok: Bool) -> Int64\n    match x\n        A when ok -> 1\n        B -> 2\n    end\nend\n",
			wantCode: ir.ErrCover,
			wantLine: 8,
			wantSub:  "non-exhaustive",
		},
		{
			name:     "shadowed match arm",
			file:     "shadow.fari",
			src:      "fari 5\nexport application a\nchoice S\n    A\n    B\nend\nfn f(x: S) -> Int64\n    match x\n        _ -> 1\n        A -> 2\n    end\nend\n",
			wantCode: ir.ErrShadow,
			wantLine: 10,
			wantSub:  "unreachable",
		},
		{
			name:     "undeclared effect in pure fn",
			file:     "eff_pure.fari",
			src:      "fari 5\nexport application a\neffect ping\n    kind external\n    request Int64\n    result Int64\n    delivery at_least_once_idempotent\n    idempotent true\nend\npure fn f(x: Int64) -> Int64\n    perform ping(x)\nend\n",
			wantCode: ir.ErrEffect,
			wantLine: 11,
			wantSub:  "ping",
		},
		{
			name:     "effectful function called from pure fn",
			file:     "eff_call.fari",
			src:      "fari 5\nexport application a\neffect ping\n    kind external\n    request Int64\n    result Int64\n    delivery at_least_once_idempotent\n    idempotent true\nend\nfn do_ping(x: Int64) -> Int64 requires {external}\n    perform ping(x)\nend\npure fn caller(x: Int64) -> Int64\n    do_ping(x)\nend\n",
			wantCode: ir.ErrEffect,
			wantLine: 14,
			wantSub:  "external",
		},
		{
			name:     "escaping HostHandle captured by closure",
			file:     "escape_cl.fari",
			src:      "fari 5\nexport application a\nfn f(h: HostHandle<conn>) -> Int64\n    let cl = fn(x: Int64) -> Int64 do\n        let _ = h\n        x\n    end\n    cl(1)\nend\n",
			wantCode: ir.ErrEscape,
			wantLine: 5,
			wantSub:  "host handle",
		},
		{
			name:     "HostHandle in serializable checkpoint schema",
			file:     "ck_host.fari",
			src:      "fari 5\nexport application a\nrecord BadState\n    h: HostHandle<conn>\nend\nfn init_s(h: HostHandle<conn>) -> BadState\n    BadState { h: h }\nend\nfn step_s(s: BadState, x: Int64) -> BadState\n    s\nend\nstate_machine\n    init init_s\n    step step_s\n    state BadState\n    checkpoint state BadState require_exact_pins true\nend\n",
			wantCode: ir.ErrSerializable,
			wantLine: 16,
			wantSub:  "serializable",
		},
		{
			name:     "unbounded Seq capacity 0",
			file:     "seq_zero.fari",
			src:      "fari 5\nexport application a\nfn f(xs: Seq<Int64, 0>) -> UInt64\n    xs.len()\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 3,
			wantSub:  "Seq",
		},
		{
			name:     "zero max_steps in fold",
			file:     "fold_zero.fari",
			src:      "fari 5\nexport application a\nfn f(xs: Seq<Int64, 0, 4>) -> Int64\n    fold xs init 0 max_steps 0 |acc, x|\n        fold_continue(acc + x)\n    end\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "MaxSteps",
		},
		{
			name:     "narrower plain seq_concat bound rejected",
			file:     "concat_narrow.fari",
			src:      "fari 5\nexport application a\nfn f(a: Seq<Bool, 1, 1>, b: Seq<Bool, 1, 1>) -> Seq<Bool, 0, 1>\n    a.concat(b)\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "seq_concat",
		},
		{
			name:     "narrower plain seq_append bound rejected",
			file:     "append_narrow.fari",
			src:      "fari 5\nexport application a\nfn f(a: Seq<Bool, 1, 1>) -> Seq<Bool, 0, 1>\n    a.append(true)\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "seq_append",
		},
		{
			name:     "narrower plain seq_slice bound rejected",
			file:     "slice_narrow.fari",
			src:      "fari 5\nexport application a\nfn f(a: Seq<Bool, 2, 2>) -> Seq<Bool, 0, 1>\n    a.slice(0, 2)\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "seq_slice",
		},
		{
			name:     "map_new with zero capacity rejected",
			file:     "map_zero.fari",
			src:      "fari 5\nexport application a\nfn f() -> Map<Int64, Bool, 0>\n    map_new<Int64, Bool, 0>()\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "Capacity",
		},
		{
			name:     "quorum K exceeds branch count",
			file:     "quorum_k.fari",
			src:      "fari 5\nexport application a\nfn f() -> Seq<Int64, 0, 2>\n    quorum 3\n        b1 -> 1\n        b2 -> 2\n    end\nend\n",
			wantCode: ir.ErrBound,
			wantLine: 4,
			wantSub:  "quorum",
		},
		{
			name:     "double-use linear Ticket rejected",
			file:     "double_ticket.fari",
			src:      "fari 5\nexport application a\neffect ping\n    kind external\n    request Int64\n    result Int64\n    delivery at_least_once_idempotent\n    idempotent true\nend\nfn f(tk: Ticket<ping, Int64>) -> Unit requires {await}\n    cancel(tk)\n    cancel(tk)\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 12,
			wantSub:  "consumed",
		},
		{
			name:     "Once closure rejected in seq_sort",
			file:     "once_sort.fari",
			src:      "fari 5\nexport application a\nfn f(xs: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n    let cmp = once fn(a: Int64, b: Int64) -> Int8 do 0i8 end\n    xs.sort(cmp)\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 5,
			wantSub:  "Once",
		},
		{
			name:     "Once closure rejected in seq_map",
			file:     "once_map.fari",
			src:      "fari 5\nexport application a\nfn f(xs: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n    let step = once fn(a: Int64) -> Int64 do a end\n    xs.map(step)\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 5,
			wantSub:  "Once",
		},
		{
			name:     "reusable closure capturing linear Ticket rejected",
			file:     "reusable_cap_linear.fari",
			src:      "fari 5\nexport application a\neffect ping\n    kind external\n    request Int64\n    result Int64\n    delivery at_least_once_idempotent\n    idempotent true\nend\nfn f(tk: Ticket<ping, Int64>) -> Unit requires {await}\n    let cl = fn() -> Unit do cancel(tk) end\n    cl()\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 11,
			wantSub:  "reusable closure",
		},
		{
			name:     "non-arena recursive record rejected",
			file:     "rec_type.fari",
			src:      "fari 5\nexport application a\nrecord BadNode\n    next: Option<BadNode>\nend\n",
			wantCode: ir.ErrRecur,
			wantLine: 4,
			wantSub:  "recursive",
		},
		{
			name:     "unbounded recursive function rejected",
			file:     "rec_fn.fari",
			src:      "fari 5\nexport application a\nfn loop_forever(n: Int64) -> Int64\n    loop_forever(n - 1)\nend\n",
			wantCode: ir.ErrRecur,
			wantLine: 3,
			wantSub:  "recursive",
		},
		{
			name:     "Float64 without profile opt-in rejected",
			file:     "no_float.fari",
			src:      "fari 5\nexport application a\nfn f(x: Float64<canonical, reject, half_even>) -> Float64<canonical, reject, half_even>\n    x\nend\n",
			wantCode: ir.ErrFloat,
			wantLine: 3,
			wantSub:  "Float64",
		},
		{
			name:     "time unit mismatch ms vs s rejected",
			file:     "time_unit.fari",
			src:      "fari 5\nexport application a\nfn f(t: Timestamp<ms>, d: Duration<s>) -> Timestamp<ms>\n    t.add(d)\nend\n",
			wantCode: ir.ErrUnit,
			wantLine: 4,
			wantSub:  "unit",
		},
		{
			name:     "store migration without host approval rejected",
			file:     "mig_unauth.fari",
			src:      "fari 5\nexport application a\nstore DB\n    kind kv\n    version \"2\"\n    entity items key Utf8<1, 8> value Int64 max_records 10\n    migration m1 from \"1\" to \"2\" host_approval false reversible true\nend\n",
			wantCode: ir.ErrAuth,
			wantLine: 7,
			wantSub:  "host approval",
		},
		{
			name:     "static SSR UI cannot declare streams",
			file:     "ssr_stream.fari",
			src:      "fari 5\nexport application a\nui StaticApp\n    interactive false\n    root Home\n    stream live sse \"/s\" event Int64 queue_limit 4\n    component Home\n        view\n            text \"hello\"\n    end\nend\n",
			wantCode: ir.ErrEffect,
			wantLine: 6,
			wantSub:  "stream",
		},
		{
			name:     "undefined variable reports exact scope span",
			file:     "undef.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    missing_var + 1\nend\n",
			wantCode: ir.ErrScope,
			wantLine: 4,
			wantSub:  "missing_var",
		},
		{
			name:     "seq_sort combining comparator and key rejected",
			file:     "sort_conflict.fari",
			src:      "fari 5\nexport application a\nfn cmp(a: Int64, b: Int64) -> Int8\n    0i8\nend\nfn f(xs: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n    xs.sort(cmp, key: fn(v: Int64) -> Int64 => v)\nend\n",
			wantCode: ir.ErrSyntax,
			wantLine: 7,
			wantSub:  "key_fn",
		},
		{
			name:     "unexpected named argument rejected",
			file:     "bad_named.fari",
			src:      "fari 5\nexport application a\nfn add1(x: Int64) -> Int64\n    x + 1\nend\nfn f() -> Int64\n    add1(1, bogus: 2)\nend\n",
			wantCode: ir.ErrType,
			wantLine: 7,
			wantSub:  "bogus",
		},
		{
			name:     "assigning to immutable let rejected",
			file:     "immut.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    let x: Int64 = 1\n    x = 2\n    x\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 5,
			wantSub:  "immutable",
		},
		{
			name:     "unconsumed linear Ticket before scope exit rejected",
			file:     "unconsumed_tk.fari",
			src:      "fari 5\nexport application a\neffect ping\n    kind external\n    request Int64\n    result Int64\n    capability \"p\"\n    max_calls 4\n    max_request_bytes 64\n    max_result_bytes 64\n    deadline 1000 ms\n    delivery at_least_once_idempotent\n    idempotent true\nend\nfn f(tk: Ticket<ping, Int64>) -> Unit\n    ()\nend\n",
			wantCode: ir.ErrUse,
			wantLine: 15,
			wantSub:  "never consumed",
		},
		{
			name:     "unknown method on Int64 rejected",
			file:     "bad_method.fari",
			src:      "fari 5\nexport application a\nfn f(x: Int64) -> Int64\n    x.nonexistent()\nend\n",
			wantCode: ir.ErrType,
			wantLine: 4,
			wantSub:  "unknown method",
		},
		{
			name:     "positional argument to map_new rejected",
			file:     "map_ctor_arg.fari",
			src:      "fari 5\nexport application a\nfn f() -> Map<Int64, Bool, 4>\n    map_new<Int64, Bool, 4>(99)\nend\n",
			wantCode: ir.ErrType,
			wantLine: 4,
			wantSub:  "expects 0 arguments",
		},
		{
			name:     "duplicate comparator in seq_sort rejected",
			file:     "dup_sort.fari",
			src:      "fari 5\nexport application a\nfn cmp(a: Int64, b: Int64) -> Int8\n    0i8\nend\nfn f(xs: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n    xs.sort(cmp, by: cmp)\nend\n",
			wantCode: ir.ErrType,
			wantLine: 7,
			wantSub:  "duplicate comparator",
		},
		{
			name:     "invalid lexer character reports exact line and col",
			file:     "bad_char.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    $\nend\n",
			wantCode: ir.ErrSyntax,
			wantLine: 4,
			wantSub:  "unexpected character",
		},
		{
			name:     "if without else in value position rejected",
			file:     "if_no_else.fari",
			src:      "fari 5\nexport application a\nfn f(b: Bool) -> Int64\n    if b then 1 end\nend\n",
			wantCode: ir.ErrType,
			wantLine: 4,
			wantSub:  "without else",
		},
		{
			name:     "static SSR UI cannot declare event handlers",
			file:     "ssr_handler.fari",
			src:      "fari 5\nexport application a\nchoice Ev\n    Click\nend\nui StaticApp\n    interactive false\n    root Home\n    component Home\n        state Int64\n        event Ev\n        on Click(e: Ev)\n            state + 1\n        end\n        view\n            text \"hello\"\n    end\nend\n",
			wantCode: ir.ErrEffect,
			wantLine: 9,
			wantSub:  "handler",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := Compile(tc.file, []byte(tc.src))
			if !diags.HasErrors() {
				t.Fatalf("expected error %s at %s:%d, got no errors", tc.wantCode, tc.file, tc.wantLine)
			}
			var matched bool
			for _, d := range diags {
				if d.Code != tc.wantCode {
					continue
				}
				if d.Span.File != tc.file {
					continue
				}
				if d.Span.Start.Line != tc.wantLine || d.Span.Start.Col <= 0 {
					continue
				}
				if tc.wantSub != "" && !strings.Contains(strings.ToLower(d.Message), strings.ToLower(tc.wantSub)) {
					continue
				}
				matched = true
				break
			}
			if !matched {
				t.Fatalf("expected diagnostic code=%s at %s:%d (col>0) containing %q, got:\n%s",
					tc.wantCode, tc.file, tc.wantLine, tc.wantSub, formatDiags(diags))
			}
		})
	}
}

func TestFormatAndSpanEdgeCases(t *testing.T) {
	const src = `fari 5
export application edge_cases

export fn nested_generics_and_precedence(
    m: Option<Seq<Map<Utf8<1, 8>, Int64, 4>, 0, 2>>,
    a: Int64,
    b: Int64,
    c: Int64
) -> Int64
    let n: Int64 = (a + b) * c - (a - (b + c))
    let hex_v: UInt16 = 0x00FFu16
    let sep_v: Int64 = 1_000_000
    let msg: Utf8<0, 32> = "line1\nline2\t\"ok\"\\"
    let raw: Bytes<0, 16> = b"abc\x00"
    let _ = msg.byte_len() + raw.len()
    let band: Int64 = match n
        0..10 -> 1
        11..100 -> 2
        _ -> 3
    end
    let opt_v: Int64 = match m
        Some(xs) -> xs.len() as Int64
        None -> 0
    end
    band + opt_v + (hex_v as Int64) + sep_v
end
`
	res := compileMustPass(t, "edge_cases.fari", src)
	assertFormatIdempotentAndDigestInvariant(t, "edge_cases.fari", src, res)
}

func TestFormatPrecedenceAndRoundTrip(t *testing.T) {
	const src = `fari 5
export application prec_roundtrip

export record Vec2
    x: Int64
    y: Int64
end

export fn check_precedence(
    a: Int64,
    b: Int64,
    u1: UInt8,
    u2: UInt8,
    f1: Bool,
    f2: Bool,
    p1: Vec2,
    p2: Vec2,
    t1: (Int64, Int64),
    t2: (Int64, Int64)
) -> Result<Int64, Unit>
    let n1: Int64 = -(a + b)
    let n2: Int64 = -(-a)
    let n3: Int64 = -(u1 as Int64)
    let n4: Int64 = (u1 + u2) as Int64
    let n5: Int64 = -a as Int64
    let b1: Bool = !(f1 || f2)
    let px: Int64 = (if b1 then p1 else p2 end).x
    let t0: Int64 = (if f1 then t1 else t2 end).0
    let cl: Int64 = (fn(z: Int64) -> Int64 => z + 1)(n4)
    let okv: Int64 = (if f2 then Ok(n1) else Ok(n2) end)?
    Ok(n1 + n2 + n3 + n4 + n5 + px + t0 + cl + okv)
end
`
	res := compileMustPass(t, "prec_roundtrip.fari", src)
	assertFormatIdempotentAndDigestInvariant(t, "prec_roundtrip.fari", src, res)
	formatted, diags := Format([]byte(src))
	if diags.HasErrors() {
		t.Fatalf("Format failed:\n%s", formatDiags(diags))
	}
	out := string(formatted)
	for _, want := range []string{
		"-(a + b)",
		"-(-a)",
		"-(u1 as Int64)",
		"(u1 + u2) as Int64",
		"!(f1 || f2)",
		").x",
		").0",
		")?",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("formatted output missing required parenthesized form %q:\n%s", want, out)
		}
	}
}

func TestBranchingAwaitUniqueContinuationIDs(t *testing.T) {
	const src = `fari 5
export application branching_await

export choice Mode
    Fast
    Slow
end

export record Req
    id: Int64
    flag: Bool
    mode: Mode
end

export record St
    total: Int64
end

effect work
    kind external
    request Req
    result Int64
    capability "work.run"
    max_calls 16
    max_request_bytes 1024
    max_result_bytes 64
    deadline 5000 ms
    delivery at_least_once_idempotent
    idempotent true
end

export fn init_st(r: Req) -> St
    St { total: r.id }
end

export fn step_st(st: St, r: Req) -> St requires {await, external, work}
    let a: Int64 = if r.flag then
        await work(r) timeout 1000 ms
    else
        await work(r) timeout 2000 ms
    end
    let b: Int64 = match r.mode
        Fast -> await work(r) timeout 500 ms
        Slow -> await work(r) timeout 3000 ms
    end
    St { total: st.total + a + b }
end

state_machine
    init init_st
    step step_st
    input Req
    state St
    event Req
    reply St
    budget max_steps 64 max_calls 8 max_wall_time 10000 ms
    checkpoint state St pending_tickets 4 require_exact_pins true
end
`
	res := compileMustPass(t, "branching_await.fari", src)
	if res.Program.StateMachine == nil {
		t.Fatalf("expected StateMachine")
	}
	conts := res.Program.StateMachine.Continuations
	if len(conts) != 4 {
		t.Fatalf("expected 4 unique auto-extracted await continuations, got %d: %+v", len(conts), conts)
	}
	seen := make(map[string]bool, len(conts))
	for _, c := range conts {
		if seen[c.ID] {
			t.Fatalf("duplicate continuation ID %q in %+v", c.ID, conts)
		}
		seen[c.ID] = true
	}
	for _, wantID := range []string{"await_work_1", "await_work_2", "await_work_3", "await_work_4"} {
		if !seen[wantID] {
			t.Fatalf("expected continuation ID %q, got %+v", wantID, conts)
		}
	}
	assertFormatIdempotentAndDigestInvariant(t, "branching_await.fari", src, res)
}

func TestRepeatContinueInferredNarrowIntType(t *testing.T) {
	const src = `fari 5
export application repeat_types

export fn sum_u16(limit: UInt8) -> UInt16
    repeat outer max_iters 8 with i: UInt8 = 0, acc: UInt16 = 0
        if i >= limit then
            break @outer acc
        end
        continue @outer(i + 1, acc + 2)
    end
end
`
	res := compileMustPass(t, "repeat_types.fari", src)
	assertFormatIdempotentAndDigestInvariant(t, "repeat_types.fari", src, res)
}

func TestFrontendHardeningRegressions(t *testing.T) {
	t.Run("positive_neg_literal_cmp_and_neg_fixed", func(t *testing.T) {
		const src = `fari 5
export application neg_lits

export pure fn check(x: Int32) -> (Bool, Fixed<2, 10, half_even>)
    let eq: Bool = -1 == x
    let fx: Fixed<2, 10, half_even> = fixed(-125, 2)
    (eq, fx)
end
`
		res := compileMustPass(t, "neg_lits.fari", src)
		assertFormatIdempotentAndDigestInvariant(t, "neg_lits.fari", src, res)
	})

	negCases := []struct {
		name     string
		file     string
		src      string
		wantCode ir.DiagCode
		wantSub  string
	}{
		{
			name:     "excess_arg_utf8_trim",
			file:     "bad_trim_arg.fari",
			src:      "fari 5\nexport application a\nfn f(s: Utf8<0, 8>) -> Utf8<0, 8>\n    s.trim(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "expects 0 argument",
		},
		{
			name:     "excess_arg_seq_len",
			file:     "bad_seq_len.fari",
			src:      "fari 5\nexport application a\nfn f(xs: Seq<Int64, 0, 4>) -> UInt64\n    xs.len(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "expects 0 argument",
		},
		{
			name:     "missing_arg_map_put",
			file:     "bad_map_put.fari",
			src:      "fari 5\nexport application a\nfn f(m: Map<Int64, Int64, 4>) -> Map<Int64, Int64, 5>\n    m.put(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "expects 2 argument",
		},
		{
			name:     "excess_arg_option_is_some",
			file:     "bad_is_some.fari",
			src:      "fari 5\nexport application a\nfn f(o: Option<Int64>) -> Bool\n    o.is_some(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "expects 0 argument",
		},
		{
			name:     "bad_fixed_arity",
			file:     "bad_fixed.fari",
			src:      "fari 5\nexport application a\nfn f() -> Fixed<2>\n    fixed(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "fixed expects 2",
		},
		{
			name:     "bad_duration_unit",
			file:     "bad_dur_unit.fari",
			src:      "fari 5\nexport application a\nfn f() -> Duration<ms>\n    duration(10, yrs)\nend\n",
			wantCode: ir.ErrUnit,
			wantSub:  "ns, us, ms, or s",
		},
		{
			name:     "bad_move_non_ident",
			file:     "bad_move.fari",
			src:      "fari 5\nexport application a\nfn f(x: Int64) -> Int64\n    move(x + 1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "identifier",
		},
		{
			name:     "unexpected_type_args_on_fn",
			file:     "bad_fn_targs.fari",
			src:      "fari 5\nexport application a\nfn id(x: Int64) -> Int64\n    x\nend\nfn f() -> Int64\n    id<Int64>(1)\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "does not accept type arguments",
		},
		{
			name:     "record_update_nominal_mismatch",
			file:     "bad_rec_upd.fari",
			src:      "fari 5\nexport application a\nrecord A\n    x: Int64\nend\nrecord B\n    x: Int64\nend\nfn f(v: A) -> B\n    B { ..v, x: 2 }\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "mismatches",
		},
		{
			name:     "ambiguous_unqualified_choice_variant",
			file:     "ambig_variant.fari",
			src:      "fari 5\nexport application a\nchoice C1\n    Same\nend\nchoice C2\n    Same\nend\nfn f() -> Int64\n    let _ = Same\n    1\nend\n",
			wantCode: ir.ErrType,
			wantSub:  "ambiguous choice variant",
		},
		{
			name:     "mutual_recursion_partial_max_work_rejected",
			file:     "bad_mutual_work.fari",
			src:      "fari 5\nexport application a\nfn ping(n: Int64) -> Int64 max_work 4\n    if n <= 0 then 0 else pong(n - 1) end\nend\nfn pong(n: Int64) -> Int64\n    ping(n)\nend\n",
			wantCode: ir.ErrRecur,
			wantSub:  "MaxWork",
		},
		{
			name:     "missing_statement_separator_rejected",
			file:     "no_sep.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    let x = 1 let y = 2\n    x + y\nend\n",
			wantCode: ir.ErrSyntax,
			wantSub:  "expected newline or ';'",
		},
		{
			name:     "duplicate_profile_and_invalid_pure_modifier",
			file:     "dup_prof.fari",
			src:      "fari 5\nexport application a\nprofile name \"p1\"\nprofile name \"p2\"\npure actor W\n    state Int64\n    mailbox_limit 4\nend\n",
			wantCode: ir.ErrSyntax,
			wantSub:  "duplicate profile",
		},
		{
			name:     "duration_seconds_uint64_overflow",
			file:     "dur_ovf.fari",
			src:      "fari 5\nexport application a\neffect e\n    kind external\n    request Int64\n    result Int64\n    capability \"c\"\n    max_calls 1\n    max_request_bytes 8\n    max_result_bytes 8\n    deadline 18446744073709552 s\n    delivery at_least_once_idempotent\n    idempotent true\nend\n",
			wantCode: ir.ErrSyntax,
			wantSub:  "overflows uint64 milliseconds",
		},
		{
			name:     "uint32_field_overflow_rejected",
			file:     "u32_ovf.fari",
			src:      "fari 5\nexport application a\nui U\n    interactive true\n    root Home\n    component Home\n        state Int64\n        view\n            virtual_list item x item_height 4294967296 max_items 10\n                text \"a\"\n            end\n    end\nend\n",
			wantCode: ir.ErrSyntax,
			wantSub:  "uint32 maximum",
		},
		{
			name:     "deep_parenthesized_expr_bounded",
			file:     "deep_parens.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    " + strings.Repeat("(", 320) + "1" + strings.Repeat(")", 320) + "\nend\n",
			wantCode: ir.ErrLimit,
			wantSub:  "nesting depth",
		},
		{
			name:     "deep_unary_chain_bounded",
			file:     "deep_unary.fari",
			src:      "fari 5\nexport application a\nfn f() -> Int64\n    " + strings.Repeat("-", 320) + "1\nend\n",
			wantCode: ir.ErrLimit,
			wantSub:  "nesting depth",
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := Compile(tc.file, []byte(tc.src))
			if !diags.HasErrors() || !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected %s for %s, got diags=%v", tc.wantCode, tc.name, diags)
			}
			var found bool
			for _, d := range diags {
				if d.Code == tc.wantCode && d.Span.Start.Line > 0 && strings.Contains(strings.ToLower(d.Message), strings.ToLower(tc.wantSub)) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected diagnostic %s containing %q with valid line span for %s, got %v", tc.wantCode, tc.wantSub, tc.name, diags)
			}
		})
	}
}

func TestAllExampleFariFilesCompileAndVerify(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "examples", "*.fari"))
	if err != nil {
		t.Fatalf("glob examples: %v", err)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatalf("expected at least one .fari example file in ../examples")
	}
	for _, p := range paths {
		name := filepath.Base(p)
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			res := compileMustPass(t, name, string(raw))
			assertFormatIdempotentAndDigestInvariant(t, name, string(raw), res)
		})
	}
}

func TestFrontendLinearConsumeThenShadowRegressions(t *testing.T) {
	const effHeader = `fari 5
export application linear_shadow

effect e
    kind await
    request Int64
    result Int64
    capability "e"
    max_calls 4
    max_request_bytes 32
    max_result_bytes 32
    deadline 500 ms
    delivery at_least_once_idempotent
    idempotent true
end
`

	t.Run("positive_if_branch_consume_then_shadow", func(t *testing.T) {
		src := effHeader + `
export fn consume_branch(flag: Bool, tk: Ticket<e, Int64>) -> Unit requires {await}
    if flag then
        cancel(tk)
        let tk: Int64 = 1
        ()
    else
        cancel(tk)
    end
end
`
		res := compileMustPass(t, "if_consume_shadow.fari", src)
		assertFormatIdempotentAndDigestInvariant(t, "if_consume_shadow.fari", src, res)
	})

	t.Run("positive_deadline_without_else_consume_then_shadow", func(t *testing.T) {
		src := effHeader + `
export fn consume_deadline(tk: Ticket<e, Int64>) -> Unit requires {await, clock}
    deadline duration(10, ms) do
        cancel(tk)
        let tk: Int64 = 1
        ()
    end
end
`
		res := compileMustPass(t, "deadline_consume_shadow.fari", src)
		assertFormatIdempotentAndDigestInvariant(t, "deadline_consume_shadow.fari", src, res)
	})

	negCases := []struct {
		name    string
		file    string
		src     string
		wantSub string
	}{
		{
			name: "do_block_consume_then_shadow_double_use_rejected",
			file: "do_double_use.fari",
			src: effHeader + `
fn double_use(tk: Ticket<e, Int64>) -> Unit requires {await}
    let _ = do
        cancel(tk)
        let tk: Int64 = 1
        ()
    end
    cancel(tk)
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "deadline_without_else_consume_then_shadow_double_use_rejected",
			file: "deadline_double_use.fari",
			src: effHeader + `
fn double_use_deadline(tk: Ticket<e, Int64>) -> Unit requires {await, clock}
    let _ = deadline duration(10, ms) do
        cancel(tk)
        let tk: Int64 = 1
        ()
    end
    cancel(tk)
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "if_branch_consume_then_shadow_inconsistent_else_rejected",
			file: "if_shadow_inconsistent.fari",
			src: effHeader + `
fn mismatch_branch(flag: Bool, tk: Ticket<e, Int64>) -> Unit requires {await}
    if flag then
        cancel(tk)
        let tk: Int64 = 1
        ()
    else
        ()
    end
end
`,
			wantSub: "consistently across all branches",
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := Compile(tc.file, []byte(tc.src))
			if !diags.HasErrors() || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got diags=%v", tc.name, diags)
			}
			var found bool
			for _, d := range diags {
				if d.Code == ir.ErrUse && d.Span.Start.Line > 0 && strings.Contains(strings.ToLower(d.Message), strings.ToLower(tc.wantSub)) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected F5-USE containing %q with valid span for %s, got %v", tc.wantSub, tc.name, diags)
			}
		})
	}
}

func TestFrontendLinearControlFlowGuardRetryShortCircuit(t *testing.T) {
	const header = `fari 5
export application linear_ctrl

effect e
    kind await
    request Int64
    result Int64
    capability "e"
    max_calls 4
    max_request_bytes 32
    max_result_bytes 32
    deadline 500 ms
    delivery at_least_once_idempotent
    idempotent true
end

fn spend(tk: Ticket<e, Int64>) -> Bool requires {await}
    cancel(tk)
    true
end

fn use_af(a: affine Int64) -> Int64
    a
end
`

	posCases := []struct {
		name string
		file string
		src  string
	}{
		{
			name: "guard_clause_early_return_after_cancel",
			file: "guard_clause_ok.fari",
			src: header + `
export fn guard_ok(stop: Bool, tk: Ticket<e, Int64>) -> Unit requires {await}
    if stop then
        cancel(tk)
        return ()
    end
    cancel(tk)
end
`,
		},
		{
			name: "match_diverging_arm_excluded_from_merge",
			file: "match_diverge_ok.fari",
			src: header + `
export fn match_ok(x: Int64, tk: Ticket<e, Int64>) -> Unit requires {await}
    match x
        0 -> do
            cancel(tk)
            return ()
        end
        _ -> ()
    end
    cancel(tk)
end
`,
		},
		{
			name: "select_diverging_arm_excluded_from_merge",
			file: "select_diverge_ok.fari",
			src: header + `
export fn select_ok(ch: Channel<Int64, 4>, tk: Ticket<e, Int64>) -> Unit requires {await}
    let _ = select
        arm a from ch as v -> do
            cancel(tk)
            return ()
        end
        else -> ()
    end
    cancel(tk)
end
`,
		},
		{
			name: "deadline_else_diverging_body_excluded_from_merge",
			file: "deadline_diverge_ok.fari",
			src: header + `
export fn deadline_ok(tk: Ticket<e, Int64>) -> Unit requires {await, clock}
    let _ = deadline duration(10, ms) do
        cancel(tk)
        return ()
    else
        ()
    end
    cancel(tk)
end
`,
		},
		{
			name: "propagate_after_consuming_ticket",
			file: "propagate_ok.fari",
			src: header + `
export fn prop_ok(r: Result<Int64, Utf8<0, 32>>, tk: Ticket<e, Int64>) -> Result<Int64, Utf8<0, 32>> requires {await}
    cancel(tk)
    let v = r?
    Ok(v)
end
`,
		},
		{
			name: "repeat_break_consumes_local_and_preserves_outer",
			file: "repeat_break_ok.fari",
			src: header + `
export fn repeat_ok(flag: Bool, outer: Ticket<e, Int64>) -> Unit requires {await, e}
    let _ = repeat max_iters 3 with i: Int64 = 0
        let local: Ticket<e, Int64> = request e(1)
        if flag then
            cancel(local)
            break ()
        end
        cancel(local)
        continue(i + 1)
    end
    cancel(outer)
end
`,
		},
		{
			name: "retry_single_attempt_and_multi_attempt_local",
			file: "retry_ok.fari",
			src: header + `
export fn retry_single_ok(tk: Ticket<e, Int64>) -> Unit requires {await}
    retry max_attempts 1 initial_backoff 0 ms max_backoff 0 ms backoff fixed do
        cancel(tk)
    end
end

export fn retry_multi_local_ok(outer: Ticket<e, Int64>) -> Unit requires {await, e}
    let _ = retry max_attempts 2 initial_backoff 10 ms max_backoff 50 ms backoff fixed idempotent_only true do
        let local: Ticket<e, Int64> = request e(1)
        cancel(local)
    end
    cancel(outer)
end
`,
		},
		{
			name: "race_first_branch_diverges_and_cancel_ok",
			file: "race_diverge_ok.fari",
			src: header + `
export fn ok_race_last_ret(x: Int64) -> Int64 ! {await, e}
    let v = race
        b -> x
        a -> do
            return 0i64
        end
    end
    let tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    v
end

export fn ok_race_first_ret(x: Int64) -> Int64 ! {await, e}
    let v = race
        a -> do
            return 0i64
        end
        b -> x
    end
    let tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    v
end

export fn ok_race_all_ret(x: Int64) -> Int64 ! {await}
    race
        a -> do
            return x
        end
        b -> do
            return 0i64
        end
    end
end
`,
		},
		{
			name: "quorum_first_branch_diverges_and_cancel_ok",
			file: "quorum_diverge_ok.fari",
			src: header + `
export fn ok_quorum(x: Int64) -> Int64 ! {await, e}
    let q = quorum 1
        a -> do
            return 0i64
        end
        b -> x
    end
    let tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    q.len() as Int64
end

export fn ok_quorum_result(x: Int64) -> Result<Seq<Int64, 1, 2>, Utf8<0, 32>> ! {await, e}
    let q: Result<Seq<Int64, 1, 2>, Utf8<0, 32>> = quorum 1
        a -> do
            return Ok([0i64])
        end
        b -> x
    end
    let tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    q
end
`,
		},
		{
			name: "single_branch_and_branch_local_race_quorum_linear_ok",
			file: "race_quorum_outer_ok.fari",
			src: header + `
export fn ok_single_race(tk: Ticket<e, Int64>) -> Unit ! {await}
    race
        only -> cancel(tk)
    end
end

export fn ok_single_quorum(tk: Ticket<e, Int64>) -> Seq<Unit, 1, 1> ! {await}
    quorum 1
        only -> cancel(tk)
    end
end

export fn ok_multi_race_local_and_post_outer(tk: Ticket<e, Int64>) -> Unit ! {await, e}
    let _ = race
        fast -> ()
        slow -> do
            let loc: Ticket<e, Int64> = request e(1)
            cancel(loc)
        end
    end
    cancel(tk)
end

export fn ok_multi_quorum_local_and_post_outer(tk: Ticket<e, Int64>) -> Seq<Unit, 1, 2> ! {await, e}
    let q: Seq<Unit, 1, 2> = quorum 1
        fast -> ()
        slow -> do
            let loc: Ticket<e, Int64> = request e(1)
            cancel(loc)
        end
    end
    cancel(tk)
    q
end
`,
		},
		{
			name: "single_branch_diverging_quorum_and_mut_reassign_ok",
			file: "single_quorum_and_mut_ok.fari",
			src: header + `
export fn ok_single_quorum_diverge_direct(tk: Ticket<e, Int64>) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            cancel(tk)
            return Ok([0i64])
        end
    end
    q
end

export fn ok_single_quorum_diverge_branched(c: Bool, tk: Ticket<e, Int64>) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([0i64])
            else
                cancel(tk)
                return Ok([1i64])
            end
        end
    end
    q
end

export fn ok_single_quorum_loop_outer_kept(tk: Ticket<e, Int64>) -> Unit ! {await}
    let _ = repeat max_iters 2 with i: Int64 = 0
        let _q: Result<Seq<Unit, 1, 1>, Utf8<0, 32>> = quorum 1
            only -> do
                break ()
            end
        end
        break ()
    end
    cancel(tk)
end

export fn ok_single_race_and_quorum_mut_reassign(x: Int64) -> Unit ! {await, e}
    let mut tk1: Ticket<e, Int64> = request e(x)
    cancel(tk1)
    let _ = race
        only -> do
            tk1 = request e(x)
            ()
        end
    end
    cancel(tk1)

    let mut tk2: Ticket<e, Int64> = request e(x)
    cancel(tk2)
    let _q: Seq<Unit, 1, 1> = quorum 1
        only -> do
            tk2 = request e(x)
            ()
        end
    end
    cancel(tk2)
end

export fn ok_multi_race_shadow_consumed(tk: Ticket<e, Int64>) -> Unit ! {await}
    cancel(tk)
    race
        fast -> ()
        slow -> do
            let tk: Int64 = 1
            ()
        end
    end
end
`,
		},
		{
			name: "match_pure_guard_and_short_circuit_lhs_consume",
			file: "guard_and_lhs_ok.fari",
			src: header + `
export fn match_guard_ok(x: Int64, ok: Bool, tk: Ticket<e, Int64>) -> Unit requires {await}
    match x
        0 when ok -> cancel(tk)
        _ -> cancel(tk)
    end
end

export fn and_lhs_ok(flag: Bool, tk: Ticket<e, Int64>) -> Bool requires {await}
    spend(tk) && flag
end

export fn or_lhs_ok(flag: Bool, tk: Ticket<e, Int64>) -> Bool requires {await}
    spend(tk) || flag
end
`,
		},
		{
			name: "gen2_single_race_mixed_and_branch_local_roundtrip_ok",
			file: "gen2_concurrent_ok.fari",
			src: header + `
export fn ok_single_race_mixed_if(c: Bool, tk: Ticket<e, Int64>) -> Int64 ! {await}
    let r: Int64 = race
        only -> do
            if c then
                cancel(tk)
                return 10i64
            end
            20i64
        end
    end
    cancel(tk)
    r
end

export fn ok_multi_race_branch_local_mixed_and_roundtrip(c: Bool, x: Int64) -> Int64 ! {await, e}
    race
        a -> do
            let mut loc: Ticket<e, Int64> = request e(x)
            cancel(loc)
            loc = request e(x)
            if c then
                cancel(loc)
                return 10i64
            end
            cancel(loc)
            20i64
        end
        b -> 30i64
    end
end

export fn ok_single_quorum_both_arms_consume_and_roundtrip(c: Bool, x: Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    let _ = race
        only -> do
            cancel(tk)
            tk = request e(x)
            ()
        end
    end
    quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([1i64])
            else
                cancel(tk)
                2i64
            end
        end
    end
end
`,
		},
	}

	for _, tc := range posCases {
		t.Run("positive_"+tc.name, func(t *testing.T) {
			res := compileMustPass(t, tc.file, tc.src)
			assertFormatIdempotentAndDigestInvariant(t, tc.file, tc.src, res)
		})
	}

	negCases := []struct {
		name    string
		file    string
		src     string
		wantSub string
	}{
		{
			name: "early_return_leaks_ticket",
			file: "early_return_leak.fari",
			src: header + `
fn leak_ret(stop: Bool, tk: Ticket<e, Int64>) -> Unit requires {await}
    if stop then
        return ()
    end
    cancel(tk)
end
`,
			wantSub: "not consumed before return",
		},
		{
			name: "propagate_leaks_ticket",
			file: "propagate_leak.fari",
			src: header + `
fn leak_prop(r: Result<Int64, Utf8<0, 32>>, tk: Ticket<e, Int64>) -> Result<Int64, Utf8<0, 32>> requires {await}
    let v = r?
    cancel(tk)
    Ok(v)
end
`,
			wantSub: "not consumed before",
		},
		{
			name: "repeat_break_leaks_local_ticket",
			file: "repeat_break_leak.fari",
			src: header + `
fn leak_break(flag: Bool) -> Unit requires {await, e}
    let _ = repeat max_iters 3 with i: Int64 = 0
        let local: Ticket<e, Int64> = request e(1)
        if flag then
            break ()
        end
        cancel(local)
        continue(i + 1)
    end
    ()
end
`,
			wantSub: "not consumed before break",
		},
		{
			name: "repeat_continue_leaks_local_ticket",
			file: "repeat_cont_leak.fari",
			src: header + `
fn leak_cont(flag: Bool) -> Unit requires {await, e}
    let _ = repeat max_iters 3 with i: Int64 = 0
        let local: Ticket<e, Int64> = request e(1)
        if flag then
            continue(i + 1)
        end
        cancel(local)
        break ()
    end
    ()
end
`,
			wantSub: "not consumed before continue",
		},
		{
			name: "retry_multi_attempt_consumes_outer_ticket",
			file: "retry_outer_bad.fari",
			src: header + `
fn retry_bad(tk: Ticket<e, Int64>) -> Unit requires {await}
    retry max_attempts 2 initial_backoff 10 ms max_backoff 50 ms backoff fixed idempotent_only true do
        cancel(tk)
    end
end
`,
			wantSub: "inside bounded loop",
		},
		{
			name: "match_guard_consumes_outer_ticket",
			file: "match_guard_bad.fari",
			src: header + `
fn guard_bad(x: Int64, tk: Ticket<e, Int64>) -> Unit requires {await}
    match x
        0 when spend(tk) -> ()
        _ -> cancel(tk)
    end
end
`,
			wantSub: "outside guard",
		},
		{
			name: "select_guard_consumes_outer_ticket",
			file: "select_guard_bad.fari",
			src: header + `
fn select_guard_bad(ch: Channel<Int64, 4>, tk: Ticket<e, Int64>) -> Unit requires {await}
    select
        arm a from ch as v when spend(tk) -> ()
        else -> cancel(tk)
    end
end
`,
			wantSub: "outside guard",
		},
		{
			name: "short_circuit_and_rhs_consumes_ticket",
			file: "and_rhs_bad.fari",
			src: header + `
fn and_bad(flag: Bool, tk: Ticket<e, Int64>) -> Bool requires {await}
    flag && spend(tk)
end
`,
			wantSub: "consistently across all branches",
		},
		{
			name: "short_circuit_or_rhs_consumes_ticket",
			file: "or_rhs_bad.fari",
			src: header + `
fn or_bad(flag: Bool, tk: Ticket<e, Int64>) -> Bool requires {await}
    flag || spend(tk)
end
`,
			wantSub: "consistently across all branches",
		},
		{
			name: "race_branch_return_still_catches_ticket_leak",
			file: "race_ret_leak.fari",
			src: header + `
fn leak_race(x: Int64) -> Int64 ! {await, e}
    let v = race
        b -> x
        a -> do
            return 0i64
        end
    end
    let tk: Ticket<e, Int64> = request e(x)
    v
end
`,
			wantSub: "never consumed",
		},
		{
			name: "quorum_branch_return_still_catches_ticket_leak",
			file: "quorum_ret_leak.fari",
			src: header + `
fn leak_quorum(x: Int64) -> Seq<Int64, 1, 2> ! {await, e}
    let q = quorum 1
        b -> x
        a -> do
            return [0i64]
        end
    end
    let tk: Ticket<e, Int64> = request e(x)
    q
end
`,
			wantSub: "never consumed",
		},
		{
			name: "repeat_race_branch_break_still_catches_ticket_leak",
			file: "repeat_race_break_leak.fari",
			src: header + `
fn leak_race_break(x: Int64) -> Int64 ! {await, e}
    repeat max_iters 2 with i: Int64 = 0
        let v = race
            b -> x
            a -> do
                break 0i64
            end
        end
        let tk: Ticket<e, Int64> = request e(x)
        break v
    end
end
`,
			wantSub: "not consumed before break",
		},
		{
			name: "race_double_consume_across_branches_rejected",
			file: "race_double_use.fari",
			src: header + `
fn race_double(tk: Ticket<e, Int64>) -> Unit ! {await}
    race
        a -> cancel(tk)
        b -> cancel(tk)
    end
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "race_multi_branch_outer_linear_fast_then_slow_rejected",
			file: "race_outer_fast_slow.fari",
			src: header + `
fn leak_race_outer(tk: Ticket<e, Int64>) -> Unit ! {await}
    race
        fast -> ()
        slow -> cancel(tk)
    end
end
`,
			wantSub: "competing branches may cancel",
		},
		{
			name: "race_multi_branch_outer_linear_slow_then_fast_rejected",
			file: "race_outer_slow_fast.fari",
			src: header + `
fn leak_race_outer_rev(tk: Ticket<e, Int64>) -> Unit ! {await}
    race
        slow -> cancel(tk)
        fast -> ()
    end
end
`,
			wantSub: "competing branches may cancel",
		},
		{
			name: "quorum_multi_branch_outer_linear_fast_then_slow_rejected",
			file: "quorum_outer_fast_slow.fari",
			src: header + `
fn leak_quorum_outer(tk: Ticket<e, Int64>) -> Seq<Unit, 1, 2> ! {await}
    quorum 1
        fast -> ()
        slow -> cancel(tk)
    end
end
`,
			wantSub: "competing branches may cancel",
		},
		{
			name: "quorum_multi_branch_outer_linear_slow_then_fast_rejected",
			file: "quorum_outer_slow_fast.fari",
			src: header + `
fn leak_quorum_outer_rev(tk: Ticket<e, Int64>) -> Seq<Unit, 1, 2> ! {await}
    quorum 1
        slow -> cancel(tk)
        fast -> ()
    end
end
`,
			wantSub: "competing branches may cancel",
		},
		{
			name: "single_branch_diverging_quorum_direct_double_consume_rejected",
			file: "single_quorum_direct_double.fari",
			src: header + `
fn double_quorum_direct(tk: Ticket<e, Int64>) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            cancel(tk)
            return Ok([0i64])
        end
    end
    cancel(tk)
    q
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "single_branch_diverging_quorum_branched_if_double_consume_rejected",
			file: "single_quorum_branched_double.fari",
			src: header + `
fn double_quorum_branched(c: Bool, tk: Ticket<e, Int64>) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([0i64])
            else
                cancel(tk)
                return Ok([1i64])
            end
        end
    end
    cancel(tk)
    q
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "race_mut_outer_linear_reassign_fast_then_slow_rejected",
			file: "race_mut_fast_slow.fari",
			src: header + `
fn race_mut_bad(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    let _ = race
        fast -> ()
        slow -> do
            tk = request e(x)
            ()
        end
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "race_mut_outer_linear_reassign_slow_then_fast_rejected",
			file: "race_mut_slow_fast.fari",
			src: header + `
fn race_mut_bad_rev(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    let _ = race
        slow -> do
            tk = request e(x)
            ()
        end
        fast -> ()
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "race_mut_outer_linear_reassign_sibling_consume_rejected",
			file: "race_mut_sibling.fari",
			src: header + `
fn race_mut_sibling(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    race
        slow -> do
            tk = request e(x)
            ()
        end
        fast -> cancel(tk)
    end
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "quorum_mut_outer_linear_reassign_fast_then_slow_rejected",
			file: "quorum_mut_fast_slow.fari",
			src: header + `
fn quorum_mut_bad(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    let _q: Seq<Unit, 1, 2> = quorum 1
        fast -> ()
        slow -> do
            tk = request e(x)
            ()
        end
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "quorum_mut_outer_linear_reassign_slow_then_fast_rejected",
			file: "quorum_mut_slow_fast.fari",
			src: header + `
fn quorum_mut_bad_rev(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    let _q: Seq<Unit, 1, 2> = quorum 1
        slow -> do
            tk = request e(x)
            ()
        end
        fast -> ()
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "quorum_mut_outer_linear_reassign_sibling_consume_rejected",
			file: "quorum_mut_sibling.fari",
			src: header + `
fn quorum_mut_sibling(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    cancel(tk)
    let _q: Seq<Unit, 1, 2> = quorum 1
        slow -> do
            tk = request e(x)
            ()
        end
        fast -> cancel(tk)
    end
    ()
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "single_quorum_all_div_match_affine_post_use_rejected",
			file: "quorum_all_div_match_af.fari",
			src: header + `
fn quorum_all_div_match_af(c: Bool, af: affine Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> match c
            true -> do
                let _ = use_af(af)
                return Ok([1i64])
            end
            false -> do
                return Ok([2i64])
            end
        end
    end
    let _ = use_af(af)
    q
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "single_quorum_all_div_select_affine_post_use_rejected",
			file: "quorum_all_div_select_af.fari",
			src: header + `
fn quorum_all_div_select_af(ch: Channel<Int64, 4>, af: affine Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> select
            arm a from ch as v -> do
                let _ = use_af(af)
                return Ok([v])
            end
            else -> do
                return Ok([2i64])
            end
        end
    end
    let _ = use_af(af)
    q
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "single_quorum_mixed_if_linear_rejected",
			file: "quorum_mixed_if_tk.fari",
			src: header + `
fn quorum_mixed_if_tk(c: Bool, tk: Ticket<e, Int64>) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([1i64])
            end
            2i64
        end
    end
    cancel(tk)
    q
end
`,
			wantSub: "consistently across all branches",
		},
		{
			name: "multi_race_mixed_match_linear_rejected",
			file: "race_mixed_match_tk.fari",
			src: header + `
fn race_mixed_match_tk(c: Bool, tk: Ticket<e, Int64>) -> Int64 ! {await}
    let r: Int64 = race
        a -> match c
            true -> do
                cancel(tk)
                return 1i64
            end
            false -> 2i64
        end
        b -> 3i64
    end
    cancel(tk)
    r
end
`,
			wantSub: "identically across match arms",
		},
		{
			name: "multi_race_mixed_select_affine_post_use_rejected",
			file: "race_mixed_select_af.fari",
			src: header + `
fn race_mixed_select_af(ch: Channel<Int64, 4>, af: affine Int64) -> Int64 ! {await}
    let r: Int64 = race
        a -> select
            arm x from ch as v -> do
                let _ = use_af(af)
                return v
            end
            else -> 2i64
        end
        b -> 3i64
    end
    let _ = use_af(af)
    r
end
`,
			wantSub: "already been consumed",
		},
		{
			name: "multi_race_unconsumed_mut_linear_roundtrip_rejected",
			file: "race_roundtrip_tk.fari",
			src: header + `
fn race_roundtrip_tk(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    let _ = race
        a -> do
            cancel(tk)
            tk = request e(x)
            ()
        end
        b -> ()
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "multi_quorum_unconsumed_mut_linear_roundtrip_rejected",
			file: "quorum_roundtrip_tk.fari",
			src: header + `
fn quorum_roundtrip_tk(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    let _q: Seq<Unit, 1, 2> = quorum 1
        a -> do
            cancel(tk)
            tk = request e(x)
            ()
        end
        b -> ()
    end
    cancel(tk)
end
`,
			wantSub: "cannot reassign outer linear",
		},
		{
			name: "multi_race_unconsumed_mut_affine_roundtrip_rejected",
			file: "race_roundtrip_af.fari",
			src: header + `
fn race_roundtrip_af(a1: affine Int64, a2: affine Int64) -> Int64 ! {await}
    let mut af: affine Int64 = a1
    let _ = race
        a -> do
            let _ = use_af(af)
            af = a2
            ()
        end
        b -> ()
    end
    use_af(af)
end
`,
			wantSub: "cannot reassign outer affine",
		},
		{
			name: "multi_quorum_unconsumed_mut_affine_roundtrip_rejected",
			file: "quorum_roundtrip_af.fari",
			src: header + `
fn quorum_roundtrip_af(a1: affine Int64, a2: affine Int64) -> Int64 ! {await}
    let mut af: affine Int64 = a1
    let _q: Seq<Unit, 1, 2> = quorum 1
        a -> do
            let _ = use_af(af)
            af = a2
            ()
        end
        b -> ()
    end
    use_af(af)
end
`,
			wantSub: "cannot reassign outer affine",
		},
	}

	for _, tc := range negCases {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			_, diags := Compile(tc.file, []byte(tc.src))
			if !diags.HasErrors() || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got diags=%v", tc.name, diags)
			}
			var found bool
			for _, d := range diags {
				if d.Code == ir.ErrUse && d.Span.Start.Line > 0 && strings.Contains(strings.ToLower(d.Message), strings.ToLower(tc.wantSub)) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected F5-USE containing %q with valid span for %s, got %v", tc.wantSub, tc.name, diags)
			}
		})
	}
}
