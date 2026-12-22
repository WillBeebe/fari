package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) buildP2P3RuntimeSection() string {
	var b strings.Builder
	f5ctx := e.useImport("f5ctx", "context")
	f5sync := e.useImport("f5sync", "sync")
	f5atomic := e.useImport("f5atomic", "sync/atomic")
	f5time := e.useImport("f5time", "time")
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")
	f5sha := e.useImport("f5sha", "crypto/sha256")
	f5hex := e.useImport("f5hex", "encoding/hex")
	e.useHelper("trap")
	e.useHelper("option")
	e.useHelper("result")

	maxActors := e.prog.Profile.MaxActors
	if maxActors <= 0 {
		maxActors = int(ir.DefaultMaxActors)
	}

	b.WriteString(`type F5Limits struct {
	MaxSteps          uint64 ` + "`json:\"max_steps\"`" + `
	MaxCalls          uint64 ` + "`json:\"max_calls,omitempty\"`" + `
	MaxPendingTickets uint64 ` + "`json:\"max_pending_tickets,omitempty\"`" + `
	MaxWallTimeMS     uint64 ` + "`json:\"max_wall_time_ms,omitempty\"`" + `
}

type F5Budget struct {
	RemainingSteps uint64 ` + "`json:\"remaining_steps\"`" + `
	RemainingCalls uint64 ` + "`json:\"remaining_calls,omitempty\"`" + `
}

type F5VersionPins struct {
	SourceDigest    string ` + "`json:\"source_digest,omitempty\"`" + `
	InterfaceDigest string ` + "`json:\"interface_digest,omitempty\"`" + `
	PlanDigest      string ` + "`json:\"plan_digest,omitempty\"`" + `
	SchemaVersion   string ` + "`json:\"schema_version,omitempty\"`" + `
	CompilerProfile string ` + "`json:\"compiler_profile,omitempty\"`" + `
}

func F5CurrentPins() F5VersionPins {
	return F5VersionPins{
		SourceDigest:    FariSourceDigest,
		InterfaceDigest: FariInterfaceDigest,
		PlanDigest:      FariPlanDigest,
		CompilerProfile: FariTarget,
	}
}

type F5PendingTicket struct {
	ID             string ` + "`json:\"id\"`" + `
	Effect         string ` + "`json:\"effect\"`" + `
	ContinuationID string ` + "`json:\"continuation_id,omitempty\"`" + `
	OperationID    string ` + "`json:\"operation_id,omitempty\"`" + `
	Done           bool   ` + "`json:\"done\"`" + `
}

type F5ContinuationFrame struct {
	ID            string ` + "`json:\"id\"`" + `
	PendingEffect string ` + "`json:\"pending_effect,omitempty\"`" + `
	Captures      ` + f5json + `.RawMessage ` + "`json:\"captures,omitempty\"`" + `
}

type F5EffectRequest struct {
	TicketID    string ` + "`json:\"ticket_id\"`" + `
	Effect      string ` + "`json:\"effect\"`" + `
	Capability  string ` + "`json:\"capability\"`" + `
	OperationID string ` + "`json:\"operation_id,omitempty\"`" + `
	Payload     ` + f5json + `.RawMessage ` + "`json:\"payload\"`" + `
}

type F5EffectResponse struct {
	Payload ` + f5json + `.RawMessage ` + "`json:\"payload,omitempty\"`" + `
	Err     string ` + "`json:\"err,omitempty\"`" + `
}

type F5RecordedEvent struct {
	Kind      string ` + "`json:\"kind\"`" + `
	TicketID  string ` + "`json:\"ticket_id,omitempty\"`" + `
	Effect    string ` + "`json:\"effect,omitempty\"`" + `
	EventJSON ` + f5json + `.RawMessage ` + "`json:\"event_json,omitempty\"`" + `
	Response  ` + f5json + `.RawMessage ` + "`json:\"response,omitempty\"`" + `
	Err       string ` + "`json:\"err,omitempty\"`" + `
}

type F5EffectHost interface {
	CallEffect(ctx ` + f5ctx + `.Context, req F5EffectRequest) (F5EffectResponse, error)
	ReconcileEffect(ctx ` + f5ctx + `.Context, req F5EffectRequest) (F5EffectResponse, error)
}

type F5EffectSpec struct {
	Name            string
	Capability      string
	MaxCalls        uint64
	MaxRequestBytes uint64
	MaxResultBytes  uint64
	DeadlineMS      uint64
	Delivery        string
	Idempotent      bool
	MaxAttempts     uint64
	InitBackoffMS   uint64
	MaxBackoffMS    uint64
	Backoff         string
}

type f5TicketState[T any] struct {
	mu    ` + f5sync + `.Mutex
	ready bool
	val   T
	err   error
}

type F5Ticket[T any] struct {
	ID     string ` + "`json:\"id\"`" + `
	Effect string ` + "`json:\"effect\"`" + `
	doneCh chan struct{}
	state  *f5TicketState[T]
	cancel ` + f5ctx + `.CancelFunc
}

func (t F5Ticket[T]) DoneCh() <-chan struct{} { return t.doneCh }
func (t F5Ticket[T]) Cancel()                 { if t.cancel != nil { t.cancel() } }
func (t F5Ticket[T]) Await() (T, error) {
	if t.doneCh != nil { <-t.doneCh }
	if t.state == nil {
		var zero T
		return zero, nil
	}
	t.state.mu.Lock()
	defer t.state.mu.Unlock()
	return t.state.val, t.state.err
}

type F5Continuation[T any] struct {
	ID            string ` + "`json:\"id\"`" + `
	PendingEffect string ` + "`json:\"pending_effect\"`" + `
	cancel        ` + f5ctx + `.CancelFunc
}

func (c F5Continuation[T]) Cancel() { if c.cancel != nil { c.cancel() } }

type F5Channel[T any] struct {
	ch     chan T
	closed *` + f5atomic + `.Bool
}

func F5NewChannel[T any](maxCap uint64) F5Channel[T] {
	c := int(maxCap)
	if c <= 0 { c = 1 }
	return F5Channel[T]{ch: make(chan T, c), closed: &` + f5atomic + `.Bool{}}
}

func (c F5Channel[T]) Ch() <-chan T { return c.ch }
func (c F5Channel[T]) Send(ctx ` + f5ctx + `.Context, v T) bool {
	if c.ch == nil || (c.closed != nil && c.closed.Load()) { return false }
	select {
	case c.ch <- v:
		return true
	case <-ctx.Done():
		return false
	}
}
func (c F5Channel[T]) Close() {
	if c.ch != nil && c.closed != nil && c.closed.CompareAndSwap(false, true) {
		close(c.ch)
	}
}

type f5MailboxItem[M, R any] struct {
	msg   M
	reply chan f5ActorReply[R]
}

type f5ActorReply[R any] struct {
	val R
	err error
}

type f5ActorHandle[M, R any] struct {
	mu              ` + f5sync + `.Mutex
	cond            *` + f5sync + `.Cond
	queue           []f5MailboxItem[M, R]
	limit           uint64
	backpressure    string
	restartEpochPin bool
	epoch           uint64
	closed          bool
	cancel          ` + f5ctx + `.CancelFunc
	readyNotify     chan R
}

func newF5ActorHandle[M, R any](limit uint64, bp string, epochPin bool, epoch uint64, cancel ` + f5ctx + `.CancelFunc) *f5ActorHandle[M, R] {
	h := &f5ActorHandle[M, R]{
		limit:           limit,
		backpressure:    bp,
		restartEpochPin: epochPin,
		epoch:           epoch,
		cancel:          cancel,
		readyNotify:     make(chan R, max(1, int(limit))),
	}
	h.cond = ` + f5sync + `.NewCond(&h.mu)
	return h
}

func (h *f5ActorHandle[M, R]) Enqueue(ctx ` + f5ctx + `.Context, expectedEpoch uint64, msg M, wantReply bool) (chan f5ActorReply[R], error) {
	var repCh chan f5ActorReply[R]
	if wantReply { repCh = make(chan f5ActorReply[R], 1) }
	h.mu.Lock()
	for {
		if h.closed {
			h.mu.Unlock()
			return nil, ` + f5fmt + `.Errorf("actor stopped")
		}
		if expectedEpoch != 0 && h.epoch != expectedEpoch {
			cur := h.epoch
			h.mu.Unlock()
			return nil, ` + f5fmt + `.Errorf("stale actor epoch %d (live %d)", expectedEpoch, cur)
		}
		if uint64(len(h.queue)) < h.limit {
			h.queue = append(h.queue, f5MailboxItem[M, R]{msg: msg, reply: repCh})
			h.cond.Signal()
			h.mu.Unlock()
			return repCh, nil
		}
		switch h.backpressure {
		case "drop_newest":
			h.mu.Unlock()
			if wantReply { return nil, ` + f5fmt + `.Errorf("actor mailbox full: drop_newest") }
			return nil, nil
		case "bounded_buffer", "block_fail":
			if ctx.Err() != nil {
				h.mu.Unlock()
				return nil, ctx.Err()
			}
			waitDone := make(chan struct{})
			go func() {
				select {
				case <-ctx.Done():
					h.mu.Lock()
					h.cond.Broadcast()
					h.mu.Unlock()
				case <-waitDone:
				}
			}()
			h.cond.Wait()
			close(waitDone)
			if ctx.Err() != nil {
				h.mu.Unlock()
				return nil, ctx.Err()
			}
		default:
			h.mu.Unlock()
			return nil, ` + f5fmt + `.Errorf("actor mailbox full (limit %d): reject", h.limit)
		}
	}
}

func (h *f5ActorHandle[M, R]) Dequeue() (f5MailboxItem[M, R], bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.queue) == 0 && !h.closed { h.cond.Wait() }
	if len(h.queue) == 0 { return f5MailboxItem[M, R]{}, false }
	it := h.queue[0]
	copy(h.queue, h.queue[1:])
	h.queue = h.queue[:len(h.queue)-1]
	h.cond.Broadcast()
	return it, true
}

func (h *f5ActorHandle[M, R]) Close() {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		for _, it := range h.queue {
			if it.reply != nil { it.reply <- f5ActorReply[R]{err: ` + f5fmt + `.Errorf("actor closed")} }
		}
		h.queue = nil
		h.cond.Broadcast()
	}
	h.mu.Unlock()
	if h.cancel != nil { h.cancel() }
}

type F5ActorRef[M, R any] struct {
	ID     string ` + "`json:\"id\"`" + `
	Epoch  uint64 ` + "`json:\"epoch\"`" + `
	Actor  string ` + "`json:\"actor\"`" + `
	handle *f5ActorHandle[M, R]
}

func (a F5ActorRef[M, R]) Send(ctx ` + f5ctx + `.Context, msg M) error {
	if a.handle == nil { return ` + f5fmt + `.Errorf("nil actor ref") }
	exp := a.Epoch
	if !a.handle.restartEpochPin && a.Epoch == 0 { exp = 0 }
	_, err := a.handle.Enqueue(ctx, exp, msg, false)
	return err
}

func (a F5ActorRef[M, R]) Ask(ctx ` + f5ctx + `.Context, msg M) (R, error) {
	var zero R
	if a.handle == nil { return zero, ` + f5fmt + `.Errorf("nil actor ref") }
	exp := a.Epoch
	if !a.handle.restartEpochPin && a.Epoch == 0 { exp = 0 }
	ch, err := a.handle.Enqueue(ctx, exp, msg, true)
	if err != nil { return zero, err }
	select {
	case rep := <-ch:
		return rep.val, rep.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func (a F5ActorRef[M, R]) Cancel() {
	if a.handle != nil { a.handle.Close() }
}

func f5HashHex(b []byte) string {
	s := ` + f5sha + `.Sum256(b)
	return ` + f5hex + `.EncodeToString(s[:])
}

type f5SharedState struct {
	wg             ` + f5sync + `.WaitGroup
	mu             ` + f5sync + `.Mutex
	replayMode     bool
	replayFeed     map[string][]F5RecordedEvent
	effectCalls    map[string]uint64
	hasCallBudget  bool
	remainingCalls uint64
	ticketSeq      uint64
	actorCount     ` + f5atomic + `.Int64
	maxActors      int64
	recorded       []F5RecordedEvent
	pending        []F5PendingTicket
}

type f5Runtime struct {
	ctx    ` + f5ctx + `.Context
	cancel ` + f5ctx + `.CancelFunc
	host   F5EffectHost
	shared *f5SharedState
}

func newF5Runtime(host F5EffectHost) *f5Runtime {
	ctx, cancel := ` + f5ctx + `.WithCancel(` + f5ctx + `.Background())
	return &f5Runtime{
		ctx:    ctx,
		cancel: cancel,
		host:   host,
		shared: &f5SharedState{
			effectCalls: make(map[string]uint64),
			maxActors:   int64(` + fmt.Sprintf("%d", maxActors) + `),
		},
	}
}

func (rt *f5Runtime) CloneContext(ctx ` + f5ctx + `.Context) *f5Runtime {
	if rt == nil {
		nr := newF5Runtime(nil)
		nr.ctx = ctx
		return nr
	}
	return &f5Runtime{ctx: ctx, cancel: rt.cancel, host: rt.host, shared: rt.shared}
}

func (rt *f5Runtime) Close() {
	if rt != nil {
		if rt.cancel != nil { rt.cancel() }
		if rt.shared != nil { rt.shared.wg.Wait() }
	}
}

func (rt *f5Runtime) nextTicketID() string {
	rt.shared.mu.Lock()
	defer rt.shared.mu.Unlock()
	rt.shared.ticketSeq++
	return ` + f5fmt + `.Sprintf("tk_%d", rt.shared.ticketSeq)
}

func (rt *f5Runtime) performEffect(ctx ` + f5ctx + `.Context, spec F5EffectSpec, reqVal any, outDst any, overrideTimeoutMS uint64, contID string) (string, error) {
	reqRaw, err := ` + f5json + `.Marshal(reqVal)
	if err != nil { return "", err }
	if spec.MaxRequestBytes > 0 && uint64(len(reqRaw)) > spec.MaxRequestBytes {
		return "", ` + f5fmt + `.Errorf("effect %s request %d bytes exceeds max %d", spec.Name, len(reqRaw), spec.MaxRequestBytes)
	}
	rt.shared.mu.Lock()
	if rt.shared.hasCallBudget {
		if rt.shared.remainingCalls == 0 {
			rt.shared.mu.Unlock()
			return "", ` + f5fmt + `.Errorf("effect %s exceeded state machine RemainingCalls budget", spec.Name)
		}
		rt.shared.remainingCalls--
	}
	calls := rt.shared.effectCalls[spec.Name] + 1
	if spec.MaxCalls > 0 && calls > spec.MaxCalls {
		if rt.shared.hasCallBudget {
			rt.shared.remainingCalls++
		}
		rt.shared.mu.Unlock()
		return "", ` + f5fmt + `.Errorf("effect %s exceeded MaxCalls %d", spec.Name, spec.MaxCalls)
	}
	rt.shared.effectCalls[spec.Name] = calls
	rt.shared.ticketSeq++
	tid := ` + f5fmt + `.Sprintf("tk_%d", rt.shared.ticketSeq)
	if rt.shared.replayMode {
		q := rt.shared.replayFeed[spec.Name]
		if len(q) == 0 {
			rt.shared.mu.Unlock()
			return tid, ` + f5fmt + `.Errorf("replay missing recorded outcome for effect %s", spec.Name)
		}
		rec := q[0]
		rt.shared.replayFeed[spec.Name] = q[1:]
		rt.shared.mu.Unlock()
		if rec.Err != "" { return tid, ` + f5fmt + `.Errorf("%s", rec.Err) }
		if outDst != nil && len(rec.Response) > 0 {
			if err := ` + f5json + `.Unmarshal(rec.Response, outDst); err != nil { return tid, err }
		}
		return tid, nil
	}
	rt.shared.mu.Unlock()

	if rt.host == nil {
		return tid, ` + f5fmt + `.Errorf("effect %s invoked without configured F5EffectHost", spec.Name)
	}

	dl := spec.DeadlineMS
	if overrideTimeoutMS > 0 && (dl == 0 || overrideTimeoutMS < dl) { dl = overrideTimeoutMS }
	attempts := spec.MaxAttempts
	if attempts == 0 { attempts = 1 }
	if attempts > 1 && spec.Delivery == "at_most_once" && !spec.Idempotent { attempts = 1 }

	req := F5EffectRequest{TicketID: tid, Effect: spec.Name, Capability: spec.Capability, Payload: reqRaw}
	var lastErr error
	var resp F5EffectResponse
	for att := uint64(0); att < attempts; att++ {
		if att > 0 {
			delay := f5ComputeBackoff(spec.InitBackoffMS, spec.MaxBackoffMS, spec.Backoff, att)
			if delay > 0 {
				tm := ` + f5time + `.NewTimer(delay)
				select {
				case <-tm.C:
				case <-ctx.Done():
					tm.Stop()
					return tid, ctx.Err()
				}
			}
		}
		actx := ctx
		var acancel ` + f5ctx + `.CancelFunc
		if dl > 0 {
			actx, acancel = ` + f5ctx + `.WithTimeout(ctx, ` + f5time + `.Duration(dl)*` + f5time + `.Millisecond)
		}
		resp, lastErr = rt.host.CallEffect(actx, req)
		if acancel != nil { acancel() }
		if lastErr == nil && resp.Err == "" { break }
		if ctx.Err() != nil { break }
	}
	if lastErr != nil {
		rt.shared.mu.Lock()
		rt.shared.recorded = append(rt.shared.recorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, Effect: spec.Name, Err: lastErr.Error()})
		rt.shared.mu.Unlock()
		return tid, lastErr
	}
	if resp.Err != "" {
		rt.shared.mu.Lock()
		rt.shared.recorded = append(rt.shared.recorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, Effect: spec.Name, Err: resp.Err})
		rt.shared.mu.Unlock()
		return tid, ` + f5fmt + `.Errorf("%s", resp.Err)
	}
	if spec.MaxResultBytes > 0 && uint64(len(resp.Payload)) > spec.MaxResultBytes {
		return tid, ` + f5fmt + `.Errorf("effect %s result %d bytes exceeds max %d", spec.Name, len(resp.Payload), spec.MaxResultBytes)
	}
	if outDst != nil && len(resp.Payload) > 0 {
		if err := ` + f5json + `.Unmarshal(resp.Payload, outDst); err != nil { return tid, err }
	}
	rt.shared.mu.Lock()
	rt.shared.recorded = append(rt.shared.recorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, Effect: spec.Name, Response: resp.Payload})
	rt.shared.mu.Unlock()
	_ = contID
	return tid, nil
}

func f5ComputeBackoff(initMS, maxMS uint64, kind string, attempt uint64) ` + f5time + `.Duration {
	if initMS == 0 { return 0 }
	var ms uint64
	switch kind {
	case "linear":
		ms = initMS * attempt
	case "exponential":
		ms = initMS << min(attempt-1, 30)
	default:
		ms = initMS
	}
	if maxMS > 0 && ms > maxMS { ms = maxMS }
	return ` + f5time + `.Duration(ms) * ` + f5time + `.Millisecond
}

`)
	return b.String()
}

func (e *emitter) emitP2AndP3() {
	if len(e.prog.Effects) > 0 || e.prog.StateMachine != nil || len(e.prog.Actors) > 0 || len(e.prog.Supervisors) > 0 {
		e.needsP2P3Runtime = true
	}
	if len(e.prog.Effects) > 0 {
		e.emitEffectsTableAndHost()
	}
	if e.prog.StateMachine != nil {
		e.emitStateMachine()
	}
	for i := range e.prog.Actors {
		e.emitActorDecl(&e.prog.Actors[i])
	}
	for i := range e.prog.Supervisors {
		e.emitSupervisorDecl(&e.prog.Supervisors[i])
	}
}

func (e *emitter) emitEffectsTableAndHost() {
	f5ctx := e.useImport("f5ctx", "context")
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")

	var b strings.Builder
	b.WriteString("var f5EffectSpecs = map[string]F5EffectSpec{\n")
	for _, ef := range e.prog.Effects {
		fmt.Fprintf(&b, "\t%q: {Name: %q, Capability: %q, MaxCalls: %d, MaxRequestBytes: %d, MaxResultBytes: %d, DeadlineMS: %d, Delivery: %q, Idempotent: %v, MaxAttempts: %d, InitBackoffMS: %d, MaxBackoffMS: %d, Backoff: %q},\n",
			ef.Name, ef.Name, ef.RequiredCapability, ef.MaxCalls, ef.MaxRequestBytes, ef.MaxResultBytes, ef.DeadlineMS,
			string(ef.Delivery), ef.Idempotent, ef.Retry.MaxAttempts, ef.Retry.InitialBackoffMS, ef.Retry.MaxBackoffMS, string(ef.Retry.Backoff))
	}
	b.WriteString("}\n\n")

	b.WriteString("type F5EffectHandlers struct {\n")
	for _, ef := range e.prog.Effects {
		reqGo := e.goType(ef.RequestType)
		resGo := e.goType(ef.ResultType)
		fnField := "On" + toExportedIdent(ef.Name)
		fmt.Fprintf(&b, "\t%s func(ctx %s.Context, req %s) (%s, error)\n", fnField, f5ctx, reqGo, resGo)
	}
	b.WriteString("\tOnReconcile func(ctx " + f5ctx + ".Context, req F5EffectRequest) (F5EffectResponse, error)\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (h *F5EffectHandlers) CallEffect(ctx %s.Context, req F5EffectRequest) (F5EffectResponse, error) {\n", f5ctx)
	b.WriteString("\tswitch req.Effect {\n")
	for _, ef := range e.prog.Effects {
		reqGo := e.goType(ef.RequestType)
		fnField := "On" + toExportedIdent(ef.Name)
		fmt.Fprintf(&b, "\tcase %q:\n", ef.Name)
		fmt.Fprintf(&b, "\t\tif h.%s == nil { return F5EffectResponse{}, %s.Errorf(\"missing handler for effect %s\") }\n", fnField, f5fmt, ef.Name)
		fmt.Fprintf(&b, "\t\tvar r %s\n", reqGo)
		fmt.Fprintf(&b, "\t\tif len(req.Payload) > 0 { if err := %s.Unmarshal(req.Payload, &r); err != nil { return F5EffectResponse{}, err } }\n", f5json)
		fmt.Fprintf(&b, "\t\tout, err := h.%s(ctx, r)\n", fnField)
		b.WriteString("\t\tif err != nil { return F5EffectResponse{}, err }\n")
		fmt.Fprintf(&b, "\t\tb, err := %s.Marshal(out)\n", f5json)
		b.WriteString("\t\treturn F5EffectResponse{Payload: b}, err\n")
	}
	b.WriteString("\tdefault:\n")
	fmt.Fprintf(&b, "\t\treturn F5EffectResponse{}, %s.Errorf(\"undeclared effect %%q\", req.Effect)\n\t}\n}\n\n", f5fmt)

	fmt.Fprintf(&b, "func (h *F5EffectHandlers) ReconcileEffect(ctx %s.Context, req F5EffectRequest) (F5EffectResponse, error) {\n", f5ctx)
	b.WriteString("\tif h.OnReconcile != nil { return h.OnReconcile(ctx, req) }\n")
	fmt.Fprintf(&b, "\treturn F5EffectResponse{}, %s.Errorf(\"no reconcile handler configured\")\n}\n\n", f5fmt)

	e.p2p3Buf.WriteString(b.String())
}

func (e *emitter) emitStateMachine() {
	sm := e.prog.StateMachine
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")
	f5slices := e.useImport("f5slices", "slices")
	f5ctx := e.useImport("f5ctx", "context")
	f5strconv := e.useImport("f5strconv", "strconv")
	f5strings := e.useImport("f5strings", "strings")
	e.needsP2P3Runtime = true

	inputT := sm.InputType
	if inputT == nil {
		inputT = ir.TUnit()
	}
	eventT := sm.EventType
	if eventT == nil {
		eventT = ir.TUnit()
	}
	replyT := sm.ReplyType
	if replyT == nil {
		replyT = ir.TUnit()
	}
	stateGo := e.goType(sm.StateType)
	ckptStateGo := stateGo
	if sm.Checkpoint.StateType != nil {
		ckptStateGo = e.goType(sm.Checkpoint.StateType)
	}
	inputGo := e.goType(inputT)
	eventGo := e.goType(eventT)
	replyGo := e.goType(replyT)

	var b strings.Builder
	fmt.Fprintf(&b, "type F5Checkpoint struct {\n")
	fmt.Fprintf(&b, "\tABI            string                `json:\"abi\"`\n")
	fmt.Fprintf(&b, "\tPins           F5VersionPins         `json:\"pins\"`\n")
	fmt.Fprintf(&b, "\tState          %s                    `json:\"state\"`\n", ckptStateGo)
	fmt.Fprintf(&b, "\tStepCount      uint64                `json:\"step_count\"`\n")
	fmt.Fprintf(&b, "\tRemainingSteps uint64                `json:\"remaining_steps\"`\n")
	fmt.Fprintf(&b, "\tMaxCalls       uint64                `json:\"max_calls,omitempty\"`\n")
	fmt.Fprintf(&b, "\tRemainingCalls uint64                `json:\"remaining_calls,omitempty\"`\n")
	fmt.Fprintf(&b, "\tPendingTickets []F5PendingTicket     `json:\"pending_tickets,omitempty\"`\n")
	fmt.Fprintf(&b, "\tContinuations  []F5ContinuationFrame `json:\"continuations,omitempty\"`\n")
	fmt.Fprintf(&b, "\tCounters       map[string]int64      `json:\"counters,omitempty\"`\n")
	fmt.Fprintf(&b, "\tDigest         string                `json:\"digest\"`\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func f5SealCheckpoint(c *F5Checkpoint) error {\n")
	b.WriteString("\tc.Digest = \"\"\n")
	fmt.Fprintf(&b, "\traw, err := %s.Marshal(c)\n", f5json)
	b.WriteString("\tif err != nil { return err }\n")
	b.WriteString("\tc.Digest = f5HashHex(raw)\n\treturn nil\n}\n\n")

	fmt.Fprintf(&b, "type F5StepOutcome struct {\n\tState %s\n\tReply %s\n\tStepCount uint64\n\tRemainingSteps uint64\n\tPendingTickets []F5PendingTicket\n}\n\n",
		stateGo, replyGo)
	fmt.Fprintf(&b, "type F5ReplayResult struct {\n\tFinalState %s\n\tStepsExecuted uint64\n\tExternalHostInvocations uint64\n\tCheckpoint F5Checkpoint\n}\n\n",
		stateGo)

	fmt.Fprintf(&b, "type F5StateMachine struct {\n")
	fmt.Fprintf(&b, "\tState          %s\n", stateGo)
	fmt.Fprintf(&b, "\tLimits         F5Limits\n")
	fmt.Fprintf(&b, "\tBudget         F5Budget\n")
	fmt.Fprintf(&b, "\tPins           F5VersionPins\n")
	fmt.Fprintf(&b, "\tStepCount      uint64\n")
	fmt.Fprintf(&b, "\tPendingTickets []F5PendingTicket\n")
	fmt.Fprintf(&b, "\tContinuations  []F5ContinuationFrame\n")
	fmt.Fprintf(&b, "\tCounters       map[string]int64\n")
	fmt.Fprintf(&b, "\trt             *f5Runtime\n")
	b.WriteString("}\n\n")

	for _, cont := range sm.Continuations {
		cFn := fmt.Sprintf("f5Cont_%s", toSafeFrag(cont.ID))
		resT := cont.ResumeType
		if resT == nil {
			resT = ir.TUnit()
		}
		var capTypeDecls []string
		for _, lf := range cont.LiveCaptures {
			capTypeDecls = append(capTypeDecls, fmt.Sprintf("%s %s `json:%q`", toExportedIdent(lf.Name), e.goType(lf.Type), lf.Name))
		}
		fmt.Fprintf(&b, "func %s(f5rt *f5Runtime, capJSON %s.RawMessage, resJSON %s.RawMessage) (any, error) {\n\t_ = f5rt\n\tf5Depth := 0\n\t_ = f5Depth\n", cFn, f5json, f5json)
		cScope := newLexScope(nil)
		if len(capTypeDecls) > 0 {
			fmt.Fprintf(&b, "\tvar caps struct {\n\t\t%s\n\t}\n", strings.Join(capTypeDecls, "\n\t\t"))
			fmt.Fprintf(&b, "\tif len(capJSON) > 0 { if err := %s.Unmarshal(capJSON, &caps); err != nil { return nil, err } }\n", f5json)
			for _, lf := range cont.LiveCaptures {
				lb := cScope.declare(e, lf.Name, lf.Type, false)
				lb.goVar = "caps." + toExportedIdent(lf.Name)
			}
		}
		if cont.ResumeParam != "" {
			rb := cScope.declare(e, cont.ResumeParam, resT, false)
			fmt.Fprintf(&b, "\tvar %s %s\n", rb.goVar, e.goType(resT))
			fmt.Fprintf(&b, "\tif len(resJSON) > 0 { if err := %s.Unmarshal(resJSON, &%s); err != nil { return nil, err } }\n\t_ = %s\n", f5json, rb.goVar, rb.goVar)
		}
		if cont.Body != nil {
			ec := &exprCompiler{em: e, fn: &ir.FuncDecl{Name: "continuation:" + cont.ID, Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffCheckpoint)), Return: ir.TUnit()}, hasRT: true, out: &b}
			bt := ec.exprType(cScope, cont.Body)
			rv := fmt.Sprintf("_contV_%d", e.allocID())
			fmt.Fprintf(&b, "\tvar %s %s\n", rv, e.goType(bt))
			_ = ec.emitExprTo(cScope, rv, cont.Body, bt)
			fmt.Fprintf(&b, "\treturn %s, nil\n", rv)
		} else {
			b.WriteString("\treturn F5Unit{}, nil\n")
		}
		b.WriteString("}\n\n")
	}

	initFn := e.prog.LookupFunc(sm.InitFn)
	fmt.Fprintf(&b, "func InitStateMachine(input %s, limits F5Limits, host F5EffectHost) (_ *F5StateMachine, err error) {\n", inputGo)
	b.WriteString("\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok { err = te; return }\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	if vFn := e.ensureValidator(inputT); vFn != "" {
		fmt.Fprintf(&b, "\tif err := %s(input); err != nil { return nil, err }\n", vFn)
	}
	fmt.Fprintf(&b, "\tif limits.MaxSteps == 0 { limits.MaxSteps = %d }\n", sm.Budget.MaxSteps)
	fmt.Fprintf(&b, "\tif limits.MaxSteps > %d { return nil, %s.Errorf(\"limits.MaxSteps %%d exceeds spec max %d\", limits.MaxSteps) }\n",
		sm.Budget.MaxSteps, f5fmt, sm.Budget.MaxSteps)
	if sm.Budget.MaxCalls > 0 {
		fmt.Fprintf(&b, "\tif limits.MaxCalls == 0 { limits.MaxCalls = %d }\n", sm.Budget.MaxCalls)
		fmt.Fprintf(&b, "\tif limits.MaxCalls > %d { return nil, %s.Errorf(\"limits.MaxCalls %%d exceeds spec max %d\", limits.MaxCalls) }\n",
			sm.Budget.MaxCalls, f5fmt, sm.Budget.MaxCalls)
	}
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif limits.MaxPendingTickets == 0 { limits.MaxPendingTickets = %d }\n", sm.Checkpoint.PendingTicketsBound)
		fmt.Fprintf(&b, "\tif limits.MaxPendingTickets > %d { return nil, %s.Errorf(\"limits.MaxPendingTickets %%d exceeds bound %d\", limits.MaxPendingTickets) }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	b.WriteString("\trt := newF5Runtime(host)\n")
	b.WriteString("\tif limits.MaxCalls > 0 { rt.shared.mu.Lock(); rt.shared.hasCallBudget = true; rt.shared.remainingCalls = limits.MaxCalls; rt.shared.mu.Unlock() }\n")
	fmt.Fprintf(&b, "\tinitState, initErr := %s\n", e.emitSMInitCall(initFn, sm))
	b.WriteString("\tif initErr != nil { rt.Close(); return nil, initErr }\n")
	b.WriteString("\tremCalls := limits.MaxCalls\n")
	b.WriteString("\tif limits.MaxCalls > 0 { rt.shared.mu.Lock(); remCalls = rt.shared.remainingCalls; rt.shared.mu.Unlock() }\n")
	b.WriteString("\treturn &F5StateMachine{\n\t\tState: initState,\n\t\tLimits: limits,\n\t\tBudget: F5Budget{RemainingSteps: limits.MaxSteps, RemainingCalls: remCalls},\n\t\tPins: F5CurrentPins(),\n\t\tCounters: make(map[string]int64),\n\t\trt: rt,\n\t}, nil\n}\n\n")

	stepFn := e.prog.LookupFunc(sm.StepFn)
	fmt.Fprintf(&b, "func (m *F5StateMachine) Step(admittedEvent %s, remainingBudget *F5Budget) (out F5StepOutcome, err error) {\n", eventGo)
	b.WriteString("\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok { err = te; return }\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	if vFn := e.ensureValidator(eventT); vFn != "" {
		fmt.Fprintf(&b, "\tif err := %s(admittedEvent); err != nil { return out, err }\n", vFn)
	}
	b.WriteString("\tif remainingBudget != nil { m.Budget = *remainingBudget }\n")
	b.WriteString("\tif m.rt != nil && m.rt.shared != nil {\n\t\tm.rt.shared.mu.Lock()\n\t\tif m.Limits.MaxCalls > 0 || (remainingBudget != nil && remainingBudget.RemainingCalls > 0) {\n\t\t\tm.rt.shared.hasCallBudget = true\n\t\t\tm.rt.shared.remainingCalls = m.Budget.RemainingCalls\n\t\t}\n\t\tm.rt.shared.mu.Unlock()\n\t}\n")
	fmt.Fprintf(&b, "\tif m.Budget.RemainingSteps == 0 { return out, %s.Errorf(\"budget exhausted: remaining steps == 0\") }\n", f5fmt)
	b.WriteString("\tm.Budget.RemainingSteps--\n\tm.StepCount++\n")
	fmt.Fprintf(&b, "\tptBound := uint64(%d)\n\tif m.Limits.MaxPendingTickets > 0 && (ptBound == 0 || m.Limits.MaxPendingTickets < ptBound) { ptBound = m.Limits.MaxPendingTickets }\n", sm.Checkpoint.PendingTicketsBound)
	fmt.Fprintf(&b, "\tif ptBound > 0 && uint64(len(m.PendingTickets)) > ptBound { return out, %s.Errorf(\"pending tickets %%d exceeds bound %%d\", len(m.PendingTickets), ptBound) }\n", f5fmt)
	fmt.Fprintf(&b, "\tnextState, replyVal, stepErr := %s\n", e.emitSMStepCall(stepFn, sm))
	b.WriteString("\tif m.rt != nil && m.rt.shared != nil {\n\t\tm.rt.shared.mu.Lock()\n\t\tm.PendingTickets = append(m.PendingTickets[:0], m.rt.shared.pending...)\n\t\tif m.rt.shared.hasCallBudget { m.Budget.RemainingCalls = m.rt.shared.remainingCalls }\n\t\tm.rt.shared.mu.Unlock()\n\t}\n")
	b.WriteString("\tif remainingBudget != nil { *remainingBudget = m.Budget }\n")
	b.WriteString("\tif stepErr != nil { return out, stepErr }\n")
	fmt.Fprintf(&b, "\tif ptBound > 0 && uint64(len(m.PendingTickets)) > ptBound { return out, %s.Errorf(\"pending tickets %%d exceeds bound %%d\", len(m.PendingTickets), ptBound) }\n", f5fmt)
	b.WriteString("\tm.State = nextState\n")
	fmt.Fprintf(&b, "\treturn F5StepOutcome{State: m.State, Reply: replyVal, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, nil\n}\n\n", f5slices)

	fmt.Fprintf(&b, "func (m *F5StateMachine) Resume(contID string, resumeValJSON []byte) (any, error) {\n")
	b.WriteString("\tfound := -1\n\tfor i, fr := range m.Continuations { if fr.ID == contID { found = i; break } }\n")
	fmt.Fprintf(&b, "\tif found < 0 { return nil, %s.Errorf(\"unknown or inactive continuation %%q\", contID) }\n", f5fmt)
	b.WriteString("\tfr := m.Continuations[found]\n\t_ = fr\n\tswitch contID {\n")
	for _, cont := range sm.Continuations {
		cFn := fmt.Sprintf("f5Cont_%s", toSafeFrag(cont.ID))
		fmt.Fprintf(&b, "\tcase %q:\n\t\tout, err := %s(m.rt, fr.Captures, resumeValJSON)\n", cont.ID, cFn)
		b.WriteString("\t\tif err != nil { return nil, err }\n\t\tm.Continuations = append(m.Continuations[:found], m.Continuations[found+1:]...)\n\t\treturn out, nil\n")
	}
	fmt.Fprintf(&b, "\tdefault:\n\t\treturn nil, %s.Errorf(\"undeclared continuation %%q\", contID)\n\t}\n}\n\n", f5fmt)

	fmt.Fprintf(&b, "func (m *F5StateMachine) Checkpoint() ([]byte, error) {\n")
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif uint64(len(m.PendingTickets)) > %d { return nil, %s.Errorf(\"pending tickets exceed bound %d\") }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	fmt.Fprintf(&b, "\tck := F5Checkpoint{\n\t\tABI: FariABI,\n\t\tPins: F5CurrentPins(),\n\t\tState: m.State,\n\t\tStepCount: m.StepCount,\n\t\tRemainingSteps: m.Budget.RemainingSteps,\n\t\tMaxCalls: m.Limits.MaxCalls,\n\t\tRemainingCalls: m.Budget.RemainingCalls,\n\t\tPendingTickets: %s.Clone(m.PendingTickets),\n\t\tContinuations: %s.Clone(m.Continuations),\n\t\tCounters: m.Counters,\n\t}\n",
		f5slices, f5slices)
	b.WriteString("\tif err := f5SealCheckpoint(&ck); err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\treturn %s.Marshal(ck)\n}\n\n", f5json)

	fmt.Fprintf(&b, "func RestoreStateMachine(raw []byte, expectedPins *F5VersionPins, host F5EffectHost) (*F5StateMachine, error) {\n\tvar ck F5Checkpoint\n")
	fmt.Fprintf(&b, "\tif err := %s.Unmarshal(raw, &ck); err != nil { return nil, err }\n", f5json)
	fmt.Fprintf(&b, "\tif ck.ABI != FariABI { return nil, %s.Errorf(\"checkpoint ABI mismatch: got %%q want %%q\", ck.ABI, FariABI) }\n", f5fmt)
	b.WriteString("\twantDig := ck.Digest\n\tvar checkCk F5Checkpoint = ck\n\tif err := f5SealCheckpoint(&checkCk); err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\tif wantDig == \"\" || checkCk.Digest != wantDig { return nil, %s.Errorf(\"checkpoint digest mismatch (tampered)\") }\n", f5fmt)
	b.WriteString("\tcur := F5CurrentPins()\n\tpinTarget := cur\n\tif expectedPins != nil { pinTarget = *expectedPins }\n")
	fmt.Fprintf(&b, "\tif (pinTarget.SourceDigest != \"\" && ck.Pins.SourceDigest != pinTarget.SourceDigest) || (pinTarget.InterfaceDigest != \"\" && ck.Pins.InterfaceDigest != pinTarget.InterfaceDigest) || (pinTarget.PlanDigest != \"\" && ck.Pins.PlanDigest != pinTarget.PlanDigest) || ck.Pins.SourceDigest != cur.SourceDigest || ck.Pins.InterfaceDigest != cur.InterfaceDigest || ck.Pins.PlanDigest != cur.PlanDigest {\n")
	fmt.Fprintf(&b, "\t\treturn nil, %s.Errorf(\"checkpoint version pin mismatch\")\n\t}\n", f5fmt)
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif uint64(len(ck.PendingTickets)) > %d { return nil, %s.Errorf(\"restored pending tickets %%d exceeds bound %d\", len(ck.PendingTickets)) }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	b.WriteString("\trt := newF5Runtime(host)\n\tctrs := ck.Counters\n\tif ctrs == nil { ctrs = make(map[string]int64) }\n")
	fmt.Fprintf(&b, "\trt.shared.mu.Lock()\n\trt.shared.pending = %s.Clone(ck.PendingTickets)\n\tmaxSeq := uint64(len(ck.PendingTickets))\n\tfor _, pt := range ck.PendingTickets {\n\t\tif %s.HasPrefix(pt.ID, \"tk_\") {\n\t\t\tif n, err := %s.ParseUint(%s.TrimPrefix(pt.ID, \"tk_\"), 10, 64); err == nil && n > maxSeq { maxSeq = n }\n\t\t}\n\t}\n\trt.shared.ticketSeq = maxSeq\n\tif ck.MaxCalls > 0 { rt.shared.hasCallBudget = true; rt.shared.remainingCalls = ck.RemainingCalls }\n\trt.shared.mu.Unlock()\n",
		f5slices, f5strings, f5strconv, f5strings)
	fmt.Fprintf(&b, "\treturn &F5StateMachine{\n\t\tState: ck.State,\n\t\tLimits: F5Limits{MaxSteps: %d, MaxCalls: ck.MaxCalls, MaxPendingTickets: %d},\n\t\tBudget: F5Budget{RemainingSteps: ck.RemainingSteps, RemainingCalls: ck.RemainingCalls},\n\t\tPins: ck.Pins,\n\t\tStepCount: ck.StepCount,\n\t\tPendingTickets: ck.PendingTickets,\n\t\tContinuations: ck.Continuations,\n\t\tCounters: ctrs,\n\t\trt: rt,\n\t}, nil\n}\n\n",
		sm.Budget.MaxSteps, sm.Checkpoint.PendingTicketsBound)

	fmt.Fprintf(&b, "type f5ForbidHost struct{}\nfunc (f5ForbidHost) CallEffect(_ %s.Context, req F5EffectRequest) (F5EffectResponse, error) { return F5EffectResponse{}, %s.Errorf(\"forbidden live effect %%q during replay\", req.Effect) }\nfunc (f5ForbidHost) ReconcileEffect(_ %s.Context, req F5EffectRequest) (F5EffectResponse, error) { return F5EffectResponse{}, %s.Errorf(\"forbidden live reconcile %%q during replay\", req.Effect) }\n\n",
		f5ctx, f5fmt, f5ctx, f5fmt)

	fmt.Fprintf(&b, "func ReplayStateMachine(checkpointRaw []byte, expectedPins *F5VersionPins, events []F5RecordedEvent) (*F5ReplayResult, error) {\n")
	b.WriteString("\tm, err := RestoreStateMachine(checkpointRaw, expectedPins, f5ForbidHost{})\n\tif err != nil { return nil, err }\n\tdefer m.Close()\n")
	b.WriteString("\tm.rt.shared.mu.Lock()\n\tm.rt.shared.replayMode = true\n\tm.rt.shared.replayFeed = make(map[string][]F5RecordedEvent)\n")
	b.WriteString("\tfor _, ev := range events {\n\t\tif ev.Kind == \"effect_result\" {\n\t\t\tm.rt.shared.replayFeed[ev.Effect] = append(m.rt.shared.replayFeed[ev.Effect], ev)\n\t\t}\n\t}\n\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\tvar steps uint64\n\tfor _, ev := range events {\n\t\tif ev.Kind != \"event\" && ev.Kind != \"\" { continue }\n")
	fmt.Fprintf(&b, "\t\tvar admitted %s\n", eventGo)
	fmt.Fprintf(&b, "\t\tif len(ev.EventJSON) > 0 { if err := %s.Unmarshal(ev.EventJSON, &admitted); err != nil { return nil, err } }\n", f5json)
	b.WriteString("\t\tif _, err := m.Step(admitted, nil); err != nil { return nil, err }\n\t\tsteps++\n\t}\n")
	b.WriteString("\tckRaw, err := m.Checkpoint()\n\tif err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\tvar ck F5Checkpoint\n\t_ = %s.Unmarshal(ckRaw, &ck)\n", f5json)
	b.WriteString("\treturn &F5ReplayResult{FinalState: m.State, StepsExecuted: steps, ExternalHostInvocations: 0, Checkpoint: ck}, nil\n}\n\n")
	b.WriteString("func (m *F5StateMachine) Close() { if m != nil && m.rt != nil { m.rt.Close() } }\n\n")

	e.p2p3Buf.WriteString(b.String())
}

func (e *emitter) emitSMInitCall(fn *ir.FuncDecl, sm *ir.StateMachineSpec) string {
	stateGo := e.goType(sm.StateType)
	callee := e.implFuncName(fn.Name)
	var args []string
	if !fn.Effects.IsPure() {
		args = append(args, "rt")
	}
	args = append(args, "0")
	if len(fn.Params) >= 1 && sm.InputType != nil {
		args = append(args, "input")
	}
	if len(fn.Params) >= 2 {
		args = append(args, "limits")
	}
	call := fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", "))
	retR := e.resolveAlias(fn.Return)
	if retR != nil && retR.Kind == ir.TypeResult {
		e.useImport("f5fmt", "fmt")
		return fmt.Sprintf("func() (%s, error) { r := %s; if !r.Ok { return *new(%s), f5fmt.Errorf(\"init failed: %%v\", r.Err) }; return r.Val, nil }()",
			stateGo, call, stateGo)
	}
	return fmt.Sprintf("func() (%s, error) { return %s, nil }()", stateGo, call)
}

func (e *emitter) emitSMStepCall(fn *ir.FuncDecl, sm *ir.StateMachineSpec) string {
	stateGo := e.goType(sm.StateType)
	replyT := sm.ReplyType
	if replyT == nil {
		replyT = ir.TUnit()
	}
	replyGo := e.goType(replyT)
	callee := e.implFuncName(fn.Name)
	var args []string
	if !fn.Effects.IsPure() {
		args = append(args, "m.rt")
	}
	args = append(args, "0")
	switch len(fn.Params) {
	case 1:
		p0 := e.resolveAlias(fn.Params[0].Type)
		if e.canonicalTypeKey(p0) == e.canonicalTypeKey(sm.StateType) {
			args = append(args, "m.State")
		} else {
			args = append(args, "admittedEvent")
		}
	case 2:
		args = append(args, "m.State", "admittedEvent")
	case 3:
		args = append(args, "m.State", "admittedEvent", "m.Budget")
	}
	call := fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", "))
	retR := e.resolveAlias(fn.Return)
	f5fmt := e.useImport("f5fmt", "fmt")

	isPair := func(t *ir.Type) bool {
		rt := e.resolveAlias(t)
		return rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 2 && sm.ReplyType != nil
	}

	if retR != nil && retR.Kind == ir.TypeResult {
		if isPair(retR.Elem) {
			return fmt.Sprintf("func() (%s, %s, error) { r := %s; if !r.Ok { return m.State, *new(%s), %s.Errorf(\"step failed: %%v\", r.Err) }; return r.Val.F0, r.Val.F1, nil }()",
				stateGo, replyGo, call, replyGo, f5fmt)
		}
		return fmt.Sprintf("func() (%s, %s, error) { r := %s; if !r.Ok { return m.State, *new(%s), %s.Errorf(\"step failed: %%v\", r.Err) }; return r.Val, %s, nil }()",
			stateGo, replyGo, call, replyGo, f5fmt, e.zeroExpr(replyT))
	}
	if isPair(retR) {
		return fmt.Sprintf("func() (%s, %s, error) { r := %s; return r.F0, r.F1, nil }()", stateGo, replyGo, call)
	}
	return fmt.Sprintf("func() (%s, %s, error) { return %s, %s, nil }()", stateGo, replyGo, call, e.zeroExpr(replyT))
}

func (c *exprCompiler) emitP2ExprTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.needsP2P3Runtime = true
	c.em.useHelper("p2p3types")
	rtOut := c.em.resolveAlias(targetType)
	switch e.Kind {
	case ir.ExprPerform:
		reqExpr := e.Value
		if reqExpr == nil && len(e.Args) > 0 {
			reqExpr = e.Args[0]
		}
		reqV := "F5Unit{}"
		if reqExpr != nil {
			v, term := c.emitExpr(scope, reqExpr)
			if term {
				return true
			}
			reqV = v
		}
		if rtOut != nil && rtOut.Kind == ir.TypeTicket {
			f5ctx := c.em.useImport("f5ctx", "context")
			resGo := c.em.goType(rtOut.Elem)
			tkVar := fmt.Sprintf("_tk_%d", c.em.allocID())
			doneVar := fmt.Sprintf("_tkDone_%d", c.em.allocID())
			stVar := fmt.Sprintf("_tkState_%d", c.em.allocID())
			fmt.Fprintf(c.out, "var %s F5Ticket[%s]\n{\n", tkVar, resGo)
			fmt.Fprintf(c.out, "\ttctx, tcancel := %s.WithCancel(f5rt.ctx)\n", f5ctx)
			fmt.Fprintf(c.out, "\t%s := make(chan struct{})\n", doneVar)
			fmt.Fprintf(c.out, "\t%s := &f5TicketState[%s]{}\n", stVar, resGo)
			fmt.Fprintf(c.out, "\t%s = F5Ticket[%s]{ID: f5rt.nextTicketID(), Effect: %q, doneCh: %s, state: %s, cancel: tcancel}\n",
				tkVar, resGo, e.Effect, doneVar, stVar)
			fmt.Fprintf(c.out, "\tf5rt.shared.mu.Lock(); f5rt.shared.pending = append(f5rt.shared.pending, F5PendingTicket{ID: %s.ID, Effect: %q, ContinuationID: %q}); f5rt.shared.mu.Unlock()\n",
				tkVar, e.Effect, e.ContinuationID)
			fmt.Fprintf(c.out, "\tf5rt.shared.wg.Add(1)\n\tgo func() {\n\t\tdefer f5rt.shared.wg.Done()\n\t\tdefer tcancel()\n\t\tdefer close(%s)\n\t\tvar res %s\n", doneVar, resGo)
			fmt.Fprintf(c.out, "\t\t_, err := f5rt.performEffect(tctx, f5EffectSpecs[%q], %s, &res, %d, %q)\n",
				e.Effect, reqV, e.TimeoutMS, e.ContinuationID)
			fmt.Fprintf(c.out, "\t\t%s.mu.Lock(); %s.val = res; %s.err = err; %s.ready = true; %s.mu.Unlock()\n\t}()\n}\n", stVar, stVar, stVar, stVar, stVar)
			fmt.Fprintf(c.out, "%s = %s\n", target, tkVar)
			return false
		}
		resVar := fmt.Sprintf("_effRes_%d", c.em.allocID())
		errVar := fmt.Sprintf("_effErr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\n", resVar, c.em.goType(targetType))
		fmt.Fprintf(c.out, "_, %s := f5rt.performEffect(f5rt.ctx, f5EffectSpecs[%q], %s, &%s, %d, %q)\n",
			errVar, e.Effect, reqV, resVar, e.TimeoutMS, e.ContinuationID)
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", errVar, string(ir.ErrEffect), errVar)
		fmt.Fprintf(c.out, "%s = %s\n", target, resVar)
		return false

	case ir.ExprCheckpoint:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		isRes := rtOut != nil && rtOut.Kind == ir.TypeResult
		okT := rtOut
		if isRes {
			okT = c.em.resolveAlias(rtOut.Elem)
		}
		switch okT.Kind {
		case ir.TypeBytes:
			f5json := c.em.useImport("f5json", "encoding/json")
			rawV := fmt.Sprintf("_ckB_%d", c.em.allocID())
			errV := fmt.Sprintf("_ckE_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s, %s := %s.Marshal(%s)\n", rawV, errV, f5json, v)
			if isRes {
				fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[[]byte, %s]{Ok: false, Err: %s} } else { %s = F5Result[[]byte, %s]{Ok: true, Val: %s} }\n",
					errV, target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "checkpoint failed"),
					target, c.em.goType(rtOut.Err), rawV)
			} else {
				fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n", errV, string(ir.ErrSerializable), errV, target, rawV)
			}
		case ir.TypeUnit:
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[F5Unit, %s]{Ok: true, Val: F5Unit{}}\n", target, c.em.goType(rtOut.Err))
			} else {
				fmt.Fprintf(c.out, "_ = %s\n%s = F5Unit{}\n", v, target)
			}
		default:
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), v)
			} else {
				fmt.Fprintf(c.out, "%s = %s\n", target, v)
			}
		}
		return false

	case ir.ExprRestore:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		isRes := rtOut != nil && rtOut.Kind == ir.TypeResult
		stateT := rtOut
		if isRes {
			stateT = c.em.resolveAlias(rtOut.Elem)
		}
		pinErr := ""
		if e.ExpectedPins != nil {
			if e.ExpectedPins.SourceDigest != "" && e.ExpectedPins.SourceDigest != c.em.sourceDigest {
				pinErr = "source digest pin mismatch"
			} else if e.ExpectedPins.InterfaceDigest != "" && e.ExpectedPins.InterfaceDigest != c.em.interfaceDigest {
				pinErr = "interface digest pin mismatch"
			} else if e.ExpectedPins.PlanDigest != "" && e.ExpectedPins.PlanDigest != c.em.planDigest {
				pinErr = "plan digest pin mismatch"
			}
		}
		if pinErr != "" {
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, pinErr))
				return false
			}
			fmt.Fprintf(c.out, "panic(F5TrapError{Code: %q, Message: %q})\n", string(ir.ErrProtocol), pinErr)
			return false
		}
		srcT := c.em.resolveAlias(c.exprType(scope, e.Value))
		outV := fmt.Sprintf("_rst_%d", c.em.allocID())
		errV := fmt.Sprintf("_rstE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\nvar %s error\n", outV, c.em.goType(stateT), errV)
		f5json := c.em.useImport("f5json", "encoding/json")
		if srcT.Kind == ir.TypeBytes || srcT.Kind == ir.TypeUtf8 {
			fmt.Fprintf(c.out, "%s = %s.Unmarshal([]byte(%s), &%s)\n", errV, f5json, v, outV)
		} else {
			fmt.Fprintf(c.out, "if rb, me := %s.Marshal(%s); me != nil { %s = me } else { %s = %s.Unmarshal(rb, &%s) }\n", f5json, v, errV, errV, f5json, outV)
		}
		if isRes {
			fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[%s, %s]{Ok: false, Err: %s} } else { %s = F5Result[%s, %s]{Ok: true, Val: %s} }\n",
				errV, target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "restore failed"),
				target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), outV)
		} else {
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n", errV, string(ir.ErrProtocol), errV, target, outV)
		}
		return false

	case ir.ExprReconcile:
		tkV, term1 := c.emitExpr(scope, e.Target)
		if term1 {
			return true
		}
		opV, term2 := c.emitExpr(scope, e.Value)
		if term2 {
			return true
		}
		resGo := c.em.goType(rtOut.Elem)
		valVar := fmt.Sprintf("_recV_%d", c.em.allocID())
		errVar := fmt.Sprintf("_recE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := %s.Await()\n", valVar, errVar, tkV)
		if rtOut.Kind == ir.TypeResult {
			f5fmt := c.em.useImport("f5fmt", "fmt")
			f5json := c.em.useImport("f5json", "encoding/json")
			fmt.Fprintf(c.out, "if %s != nil && f5rt != nil && f5rt.host != nil {\n", errVar)
			fmt.Fprintf(c.out, "\tif rr, re := f5rt.host.ReconcileEffect(f5rt.ctx, F5EffectRequest{TicketID: %s.ID, Effect: %s.Effect, OperationID: %s.Sprint(%s)}); re == nil && rr.Err == \"\" {\n", tkV, tkV, f5fmt, opV)
			fmt.Fprintf(c.out, "\t\tif len(rr.Payload) > 0 { %s = %s.Unmarshal(rr.Payload, &%s) } else { %s = nil }\n\t}\n}\n", errVar, f5json, valVar, errVar)
			fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[%s, %s]{Ok: false, Err: %s} } else { %s = F5Result[%s, %s]{Ok: true, Val: %s} }\n",
				errVar, target, resGo, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "reconcile failed"),
				target, resGo, c.em.goType(rtOut.Err), valVar)
		} else if rtOut.Kind == ir.TypeOption {
			fmt.Fprintf(c.out, "_ = %s\nif %s != nil { %s = F5Option[%s]{Some: false} } else { %s = F5Option[%s]{Some: true, Val: %s} }\n",
				opV, errVar, target, resGo, target, resGo, valVar)
		} else {
			fmt.Fprintf(c.out, "_ = %s\nif %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n",
				opV, errVar, string(ir.ErrEffect), errVar, target, valVar)
		}
		return false
	}
	return false
}
