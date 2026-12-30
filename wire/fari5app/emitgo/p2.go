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
	f5errors := e.useImport("f5errors", "errors")
	f5sha := e.useImport("f5sha", "crypto/sha256")
	f5hex := e.useImport("f5hex", "encoding/hex")
	f5slices := e.useImport("f5slices", "slices")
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
		SchemaVersion:   FariSchemaVersion,
		CompilerProfile: FariCompilerProfile,
	}
}

type F5PendingTicket struct {
	ID             string ` + "`json:\"id\"`" + `
	Effect         string ` + "`json:\"effect\"`" + `
	Capability     string ` + "`json:\"capability,omitempty\"`" + `
	Request        ` + f5json + `.RawMessage ` + "`json:\"request,omitempty\"`" + `
	ContinuationID string ` + "`json:\"continuation_id,omitempty\"`" + `
	OperationID    string ` + "`json:\"operation_id,omitempty\"`" + `
	Epoch          uint64 ` + "`json:\"epoch,omitempty\"`" + `
	Status         string ` + "`json:\"status,omitempty\"`" + `
	Reason         string ` + "`json:\"reason,omitempty\"`" + `
	Done           bool   ` + "`json:\"done\"`" + `
}

type F5ContinuationFrame struct {
	ID            string ` + "`json:\"id\"`" + `
	TicketID      string ` + "`json:\"ticket_id,omitempty\"`" + `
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
	Kind        string ` + "`json:\"kind\"`" + `
	TicketID    string ` + "`json:\"ticket_id,omitempty\"`" + `
	OperationID string ` + "`json:\"operation_id,omitempty\"`" + `
	Effect      string ` + "`json:\"effect,omitempty\"`" + `
	Epoch       uint64 ` + "`json:\"epoch,omitempty\"`" + `
	Reason      string ` + "`json:\"reason,omitempty\"`" + `
	EventJSON   ` + f5json + `.RawMessage ` + "`json:\"event_json,omitempty\"`" + `
	Response    ` + f5json + `.RawMessage ` + "`json:\"response,omitempty\"`" + `
	Err         string ` + "`json:\"err,omitempty\"`" + `
}

// F5EffectHost performs effects. Each request names the capability it needs. A host
// that also has a method HasCapability(name string) bool is asked before a request
// or ticket is recorded, so an effect it does not allow never starts.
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

`)
	if len(e.prog.Effects) == 0 {
		b.WriteString("var f5EffectSpecs = map[string]F5EffectSpec{}\n\n")
	}

	b.WriteString(`type F5PreDispatchRefusalError struct {
	Reason string
}

func (e F5PreDispatchRefusalError) Error() string {
	if e.Reason == "" { return "pre-dispatch refused" }
	return e.Reason
}

func f5IsPreDispatchRefusal(err error) bool {
	if err == nil { return false }
	var v F5PreDispatchRefusalError
	var p *F5PreDispatchRefusalError
	return ` + f5errors + `.As(err, &v) || (` + f5errors + `.As(err, &p) && p != nil)
}

var errF5UncommittedTicket = ` + f5errors + `.New("cannot await uncommitted ticket before step commit")

type f5TicketState[T any] struct {
	mu        ` + f5sync + `.Mutex
	staged    ` + f5atomic + `.Bool
	cancelled ` + f5atomic + `.Bool
	closeOnce ` + f5sync + `.Once
	doneCh    chan struct{}
	ready     bool
	val       T
	err       error
}

func (s *f5TicketState[T]) closeDone() {
	if s == nil { return }
	s.closeOnce.Do(func() {
		if s.doneCh != nil { close(s.doneCh) }
	})
}

type F5Ticket[T any] struct {
	ID     string ` + "`json:\"id\"`" + `
	Effect string ` + "`json:\"effect\"`" + `
	doneCh chan struct{}
	state  *f5TicketState[T]
	cancel ` + f5ctx + `.CancelFunc
	rt     *f5Runtime
}

func (t F5Ticket[T]) DoneCh() <-chan struct{} { return t.doneCh }
func (t F5Ticket[T]) IsStaged() bool          { return t.state != nil && t.state.staged.Load() }
func (t F5Ticket[T]) IsCancelled() bool       { return t.state != nil && t.state.cancelled.Load() }
func (t F5Ticket[T]) Cancel()                 { t.cancelWithReason("explicit_cancel") }
func (t F5Ticket[T]) cancelWithReason(reason string) {
	if reason == "" { reason = "explicit_cancel" }
	canCancel := true
	if t.rt != nil && t.ID != "" {
		canCancel = t.rt.cancelTicketInRuntime(t.ID, reason)
	} else if t.cancel != nil {
		t.cancel()
	}
	if !canCancel { return }
	if t.state != nil {
		t.state.mu.Lock()
		if !t.state.ready {
			t.state.cancelled.Store(true)
			t.state.staged.Store(false)
			t.state.err = ` + f5ctx + `.Canceled
			t.state.ready = true
			t.state.mu.Unlock()
			t.state.closeDone()
			return
		}
		t.state.mu.Unlock()
	}
}
func (t F5Ticket[T]) Await() (T, error) {
	if t.state != nil && t.state.staged.Load() {
		var zero T
		return zero, errF5UncommittedTicket
	}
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
	if !a.handle.restartEpochPin { exp = 0 }
	_, err := a.handle.Enqueue(ctx, exp, msg, false)
	return err
}

func (a F5ActorRef[M, R]) Ask(ctx ` + f5ctx + `.Context, msg M) (R, error) {
	var zero R
	if a.handle == nil { return zero, ` + f5fmt + `.Errorf("nil actor ref") }
	exp := a.Epoch
	if !a.handle.restartEpochPin { exp = 0 }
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

func f5MatchPins(got, target F5VersionPins, requireNonZero bool) bool {
	if requireNonZero {
		return got == target
	}
	if target.SourceDigest != "" && got.SourceDigest != target.SourceDigest { return false }
	if target.InterfaceDigest != "" && got.InterfaceDigest != target.InterfaceDigest { return false }
	if target.PlanDigest != "" && got.PlanDigest != target.PlanDigest { return false }
	if target.SchemaVersion != "" && got.SchemaVersion != target.SchemaVersion { return false }
	if target.CompilerProfile != "" && got.CompilerProfile != target.CompilerProfile { return false }
	return target != (F5VersionPins{})
}

type f5ExprCheckpointEnvelope struct {
	Schema string ` + "`json:\"schema\"`" + `
	Pins   F5VersionPins ` + "`json:\"pins\"`" + `
	State  ` + f5json + `.RawMessage ` + "`json:\"state\"`" + `
	Digest string ` + "`json:\"digest\"`" + `
}

func f5SealExprCheckpoint(stateRaw []byte) ([]byte, error) {
	env := f5ExprCheckpointEnvelope{
		Schema: "fari.checkpoint/1",
		Pins:   F5CurrentPins(),
		State:  stateRaw,
	}
	canon, err := ` + f5json + `.Marshal(env)
	if err != nil { return nil, err }
	env.Digest = f5HashHex(canon)
	return ` + f5json + `.Marshal(env)
}

func f5OpenExprCheckpoint(raw []byte, expectedPins *F5VersionPins) ([]byte, error) {
	var env f5ExprCheckpointEnvelope
	if err := ` + f5json + `.Unmarshal(raw, &env); err != nil { return nil, err }
	if env.Schema != "fari.checkpoint/1" {
		return nil, ` + f5fmt + `.Errorf("unsupported checkpoint schema %q", env.Schema)
	}
	if env.Digest == "" {
		return nil, ` + f5fmt + `.Errorf("checkpoint missing digest")
	}
	wantDig := env.Digest
	env.Digest = ""
	canon, err := ` + f5json + `.Marshal(env)
	if err != nil { return nil, err }
	if f5HashHex(canon) != wantDig {
		return nil, ` + f5fmt + `.Errorf("checkpoint digest mismatch (tampered)")
	}
	cur := F5CurrentPins()
	if !f5MatchPins(env.Pins, cur, true) {
		return nil, ` + f5fmt + `.Errorf("checkpoint version pin mismatch")
	}
	if expectedPins != nil && !f5MatchPins(env.Pins, *expectedPins, false) {
		return nil, ` + f5fmt + `.Errorf("checkpoint expected version pin mismatch")
	}
	return env.State, nil
}

func f5ActivePendingCount(pts []F5PendingTicket) uint64 {
	var n uint64
	for _, pt := range pts {
		if !pt.Done { n++ }
	}
	return n
}

func f5RemoveContinuationByTicket(frames []F5ContinuationFrame, tid string) []F5ContinuationFrame {
	if tid == "" || len(frames) == 0 { return frames }
	out := frames[:0]
	for _, fr := range frames {
		if fr.TicketID != tid {
			out = append(out, fr)
		}
	}
	return out
}

func f5CloneEventMap(m map[string][]F5RecordedEvent) map[string][]F5RecordedEvent {
	if m == nil { return nil }
	out := make(map[string][]F5RecordedEvent, len(m))
	for k, v := range m {
		out[k] = ` + f5slices + `.Clone(v)
	}
	return out
}

type f5StagedLaunch struct {
	ticketID string
	launch   func()
}

type f5StagedEffect struct {
	ticketID   string
	opID       string
	effect     string
	capability string
	contID     string
	epoch      uint64
	reqRaw     []byte
	run        func() error
}

type f5SharedState struct {
	wg                  ` + f5sync + `.WaitGroup
	mu                  ` + f5sync + `.Mutex
	replayMode          bool
	replayFeed          map[string][]F5RecordedEvent
	replayReconcile     map[string][]F5RecordedEvent
	inStep              bool
	hasStepObs          bool
	stepObsFeed         map[string][]F5RecordedEvent
	stepObsReconcile    map[string][]F5RecordedEvent
	stepReservedTickets map[string]bool
	forbidHostCalls     ` + f5atomic + `.Uint64
	effectCalls         map[string]uint64
	hasCallBudget       bool
	remainingCalls      uint64
	epoch               uint64
	ticketSeq           uint64
	actorCount          ` + f5atomic + `.Int64
	maxActors           int64
	recorded            []F5RecordedEvent
	stepRecorded        []F5RecordedEvent
	pending             []F5PendingTicket
	continuations       []F5ContinuationFrame
	ticketCancels       map[string]func()
	stepCancels         []func()
	stagedLaunches      []f5StagedLaunch
	stagedEffects       []f5StagedEffect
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
			effectCalls:   make(map[string]uint64),
			epoch:         1,
			ticketCancels: make(map[string]func()),
			maxActors:     int64(` + fmt.Sprintf("%d", maxActors) + `),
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

func (rt *f5Runtime) hasMatchingOutcomeLocked(feed map[string][]F5RecordedEvent, effect, tid, opID string) bool {
	q := feed[effect]
	for _, ev := range q {
		if ev.TicketID != "" && ev.TicketID == tid { return true }
		if opID != "" && ev.OperationID != "" && ev.OperationID == opID { return true }
		if ev.TicketID == "" && ev.OperationID == "" { return true }
	}
	return false
}

// authorizeEffect refuses an effect the host may not perform. Replay and supplied
// observations never reach a host, so they need none.
func (rt *f5Runtime) authorizeEffect(spec F5EffectSpec) error {
	if spec.Capability == "" { return nil }
	rt.shared.mu.Lock()
	replayed := rt.shared.replayMode || rt.shared.inStep && rt.shared.hasStepObs
	rt.shared.mu.Unlock()
	if replayed { return nil }
	if rt.host != nil {
		lister, ok := rt.host.(interface{ HasCapability(name string) bool })
		if !ok || lister.HasCapability(spec.Capability) { return nil }
	}
	return ` + f5fmt + `.Errorf("E-EFFECT-UNAUTH: effect %s requires host capability %q", spec.Name, spec.Capability)
}

func (rt *f5Runtime) reserveTicketEffect(spec F5EffectSpec, reqVal any, contID string, capRaw []byte, cancelFn func()) (string, string, []byte, error) {
	reqRaw, err := ` + f5json + `.Marshal(reqVal)
	if err != nil { return "", "", nil, err }
	if spec.MaxRequestBytes > 0 && uint64(len(reqRaw)) > spec.MaxRequestBytes {
		return "", "", nil, ` + f5fmt + `.Errorf("effect %s request %d bytes exceeds max %d", spec.Name, len(reqRaw), spec.MaxRequestBytes)
	}
	if err := rt.authorizeEffect(spec); err != nil { return "", "", nil, err }
	rt.shared.mu.Lock()
	defer rt.shared.mu.Unlock()
	if rt.shared.hasCallBudget {
		if rt.shared.remainingCalls == 0 {
			return "", "", nil, ` + f5fmt + `.Errorf("effect %s exceeded state machine RemainingCalls budget", spec.Name)
		}
		rt.shared.remainingCalls--
	}
	calls := rt.shared.effectCalls[spec.Name] + 1
	if spec.MaxCalls > 0 && calls > spec.MaxCalls {
		if rt.shared.hasCallBudget {
			rt.shared.remainingCalls++
		}
		return "", "", nil, ` + f5fmt + `.Errorf("effect %s exceeded MaxCalls %d", spec.Name, spec.MaxCalls)
	}
	rt.shared.effectCalls[spec.Name] = calls
	rt.shared.ticketSeq++
	seq := rt.shared.ticketSeq
	ep := rt.shared.epoch
	if ep == 0 { ep = 1 }
	tid := ` + f5fmt + `.Sprintf("tk_%d", seq)
	opID := ` + f5fmt + `.Sprintf("op-%s-%d-%d", spec.Name, ep, seq)
	rt.shared.pending = append(rt.shared.pending, F5PendingTicket{
		ID:             tid,
		Effect:         spec.Name,
		Capability:     spec.Capability,
		Request:        ` + f5slices + `.Clone(reqRaw),
		ContinuationID: contID,
		OperationID:    opID,
		Epoch:          ep,
		Status:         "pending_intent",
	})
	if rt.shared.inStep {
		if rt.shared.stepReservedTickets == nil { rt.shared.stepReservedTickets = make(map[string]bool) }
		rt.shared.stepReservedTickets[tid] = true
	}
	if contID != "" {
		rt.shared.continuations = append(rt.shared.continuations, F5ContinuationFrame{
			ID:            contID,
			TicketID:      tid,
			PendingEffect: spec.Name,
			Captures:      ` + f5slices + `.Clone(capRaw),
		})
	}
	if cancelFn != nil {
		if rt.shared.ticketCancels == nil { rt.shared.ticketCancels = make(map[string]func()) }
		rt.shared.ticketCancels[tid] = cancelFn
		rt.shared.stepCancels = append(rt.shared.stepCancels, func() {
			cancelFn()
			rt.shared.mu.Lock()
			delete(rt.shared.ticketCancels, tid)
			rt.shared.mu.Unlock()
		})
	}
	return tid, opID, reqRaw, nil
}

func (rt *f5Runtime) cancelTicketInRuntime(tid, reason string) bool {
	if rt == nil || rt.shared == nil || tid == "" { return true }
	rt.shared.mu.Lock()
	var effectName string
	var wasPendingIntent bool
	for i := range rt.shared.pending {
		if rt.shared.pending[i].ID == tid {
			if rt.shared.pending[i].Status == "settled" {
				rt.shared.mu.Unlock()
				return false
			}
			wasPendingIntent = rt.shared.pending[i].Status == "pending_intent"
			effectName = rt.shared.pending[i].Effect
			rt.shared.pending[i].Done = true
			rt.shared.pending[i].Status = "cancelled"
			rt.shared.pending[i].Reason = reason
			break
		}
	}
	wasStaged := false
	if len(rt.shared.stagedLaunches) > 0 {
		kept := rt.shared.stagedLaunches[:0]
		for _, sl := range rt.shared.stagedLaunches {
			if sl.ticketID == tid {
				wasStaged = true
				continue
			}
			kept = append(kept, sl)
		}
		rt.shared.stagedLaunches = kept
	}
	if wasStaged && wasPendingIntent {
		if effectName != "" && rt.shared.effectCalls[effectName] > 0 {
			rt.shared.effectCalls[effectName]--
		}
		if rt.shared.hasCallBudget {
			rt.shared.remainingCalls++
		}
	}
	rt.shared.continuations = f5RemoveContinuationByTicket(rt.shared.continuations, tid)
	cf := rt.shared.ticketCancels[tid]
	delete(rt.shared.ticketCancels, tid)
	rt.shared.mu.Unlock()
	if cf != nil { cf() }
	return true
}

func (rt *f5Runtime) dispatchOrStageTicket(spec F5EffectSpec, tid, opID string, markStaged func(bool), runTicket func()) {
	rt.shared.mu.Lock()
	if rt.shared.replayMode {
		rt.shared.mu.Unlock()
		markStaged(false)
		runTicket()
		return
	}
	if rt.shared.inStep {
		if rt.shared.hasStepObs && rt.hasMatchingOutcomeLocked(rt.shared.stepObsFeed, spec.Name, tid, opID) {
			rt.shared.mu.Unlock()
			markStaged(false)
			runTicket()
			return
		}
		markStaged(true)
		rt.shared.stagedLaunches = append(rt.shared.stagedLaunches, f5StagedLaunch{
			ticketID: tid,
			launch: func() {
				markStaged(false)
				rt.shared.wg.Add(1)
				go func() {
					defer rt.shared.wg.Done()
					runTicket()
				}()
			},
		})
		rt.shared.mu.Unlock()
		return
	}
	rt.shared.mu.Unlock()
	markStaged(false)
	rt.shared.wg.Add(1)
	go func() {
		defer rt.shared.wg.Done()
		runTicket()
	}()
}

func (rt *f5Runtime) consumeReplayOutcome(feed map[string][]F5RecordedEvent, effect, tid, opID string) (F5RecordedEvent, bool) {
	q := feed[effect]
	if len(q) == 0 { return F5RecordedEvent{}, false }
	idx := -1
	for i, ev := range q {
		if ev.TicketID != "" && ev.TicketID == tid { idx = i; break }
		if opID != "" && ev.OperationID != "" && ev.OperationID == opID { idx = i; break }
	}
	if idx < 0 {
		for i, ev := range q {
			if ev.TicketID == "" && ev.OperationID == "" { idx = i; break }
		}
	}
	if idx < 0 { return F5RecordedEvent{}, false }
	rec := q[idx]
	feed[effect] = append(q[:idx], q[idx+1:]...)
	return rec, true
}

func (rt *f5Runtime) tryReplayReconcile(tid, effect, opID string) (F5EffectResponse, error, bool) {
	if rt == nil || rt.shared == nil { return F5EffectResponse{}, nil, false }
	rt.shared.mu.Lock()
	if !rt.shared.replayMode {
		rt.shared.mu.Unlock()
		return F5EffectResponse{}, nil, false
	}
	rec, ok := rt.consumeReplayOutcome(rt.shared.replayReconcile, effect, tid, opID)
	if !ok {
		rec, ok = rt.consumeReplayOutcome(rt.shared.replayFeed, effect, tid, opID)
	}
	rt.shared.mu.Unlock()
	if !ok {
		return F5EffectResponse{}, ` + f5fmt + `.Errorf("replay missing recorded reconcile outcome for ticket %s", tid), true
	}
	if rec.Err != "" {
		return F5EffectResponse{Err: rec.Err}, nil, true
	}
	if spec, ok := f5EffectSpecs[effect]; ok && spec.MaxResultBytes > 0 && uint64(len(rec.Response)) > spec.MaxResultBytes {
		return F5EffectResponse{}, ` + f5fmt + `.Errorf("effect %s reconcile replay result %d bytes exceeds max %d", effect, len(rec.Response), spec.MaxResultBytes), true
	}
	return F5EffectResponse{Payload: rec.Response}, nil, true
}

func (rt *f5Runtime) reconcileEffect(tid, effect, opID string, errIn error) (F5EffectResponse, error, bool) {
	if rt == nil || rt.shared == nil { return F5EffectResponse{}, nil, false }
	if errIn == errF5UncommittedTicket {
		return F5EffectResponse{}, errIn, true
	}
	if rr, re, handled := rt.tryReplayReconcile(tid, effect, opID); handled {
		return rr, re, true
	}
	rt.shared.mu.Lock()
	if rt.shared.inStep {
		if rt.shared.hasStepObs {
			rec, ok := rt.consumeReplayOutcome(rt.shared.stepObsReconcile, effect, tid, opID)
			if !ok {
				rec, ok = rt.consumeReplayOutcome(rt.shared.stepObsFeed, effect, tid, opID)
			}
			rt.shared.mu.Unlock()
			if !ok {
				return F5EffectResponse{}, ` + f5fmt + `.Errorf("missing supplied reconcile observation for ticket %s", tid), true
			}
			if rec.Err != "" {
				return F5EffectResponse{Err: rec.Err}, nil, true
			}
			if spec, ok := f5EffectSpecs[effect]; ok && spec.MaxResultBytes > 0 && uint64(len(rec.Response)) > spec.MaxResultBytes {
				return F5EffectResponse{}, ` + f5fmt + `.Errorf("effect %s reconcile observation %d bytes exceeds max %d", effect, len(rec.Response), spec.MaxResultBytes), true
			}
			return F5EffectResponse{Payload: rec.Response}, nil, true
		}
		rt.shared.mu.Unlock()
		return F5EffectResponse{}, ` + f5fmt + `.Errorf("live reconcile for effect %s cannot execute before Step commit; use StepWithObservations or ReplayStateMachine", effect), true
	}
	rt.shared.mu.Unlock()
	if rt.host == nil {
		return F5EffectResponse{}, nil, false
	}
	rr, re := rt.host.ReconcileEffect(rt.ctx, F5EffectRequest{TicketID: tid, Effect: effect, OperationID: opID})
	if re != nil {
		return F5EffectResponse{}, re, true
	}
	if rr.Err != "" {
		return F5EffectResponse{Err: rr.Err}, nil, true
	}
	if spec, ok := f5EffectSpecs[effect]; ok && spec.MaxResultBytes > 0 && uint64(len(rr.Payload)) > spec.MaxResultBytes {
		return F5EffectResponse{}, ` + f5fmt + `.Errorf("effect %s reconcile result %d bytes exceeds max %d", effect, len(rr.Payload), spec.MaxResultBytes), true
	}
	rt.shared.mu.Lock()
	curEp := rt.shared.epoch
	if curEp == 0 { curEp = 1 }
	rt.shared.recorded = append(rt.shared.recorded, F5RecordedEvent{Kind: "reconcile", TicketID: tid, OperationID: opID, Effect: effect, Epoch: curEp, Response: rr.Payload})
	rt.shared.mu.Unlock()
	return rr, nil, true
}

func (rt *f5Runtime) performEffectDiscarded(ctx ` + f5ctx + `.Context, spec F5EffectSpec, reqVal any, overrideTimeoutMS uint64, contID string, capRaw []byte) error {
	reqRaw, err := ` + f5json + `.Marshal(reqVal)
	if err != nil { return err }
	if spec.MaxRequestBytes > 0 && uint64(len(reqRaw)) > spec.MaxRequestBytes {
		return ` + f5fmt + `.Errorf("effect %s request %d bytes exceeds max %d", spec.Name, len(reqRaw), spec.MaxRequestBytes)
	}
	if err := rt.authorizeEffect(spec); err != nil { return err }
	rt.shared.mu.Lock()
	if rt.shared.inStep {
		if !rt.shared.replayMode && rt.shared.hasStepObs && rt.hasMatchingOutcomeLocked(rt.shared.stepObsFeed, spec.Name, "", "") {
			rt.shared.mu.Unlock()
			_, err := rt.performEffectReserved(ctx, spec, "", "", reqRaw, nil, overrideTimeoutMS, contID, false, true)
			return err
		}
		if rt.shared.hasCallBudget {
			if rt.shared.remainingCalls == 0 {
				rt.shared.mu.Unlock()
				return ` + f5fmt + `.Errorf("effect %s exceeded state machine RemainingCalls budget", spec.Name)
			}
			rt.shared.remainingCalls--
		}
		calls := rt.shared.effectCalls[spec.Name] + 1
		if spec.MaxCalls > 0 && calls > spec.MaxCalls {
			if rt.shared.hasCallBudget {
				rt.shared.remainingCalls++
			}
			rt.shared.mu.Unlock()
			return ` + f5fmt + `.Errorf("effect %s exceeded MaxCalls %d", spec.Name, spec.MaxCalls)
		}
		rt.shared.effectCalls[spec.Name] = calls
		curEpoch := rt.shared.epoch
		if curEpoch == 0 { curEpoch = 1 }
		rt.shared.ticketSeq++
		tid := ` + f5fmt + `.Sprintf("tk_%d", rt.shared.ticketSeq)
		opID := ` + f5fmt + `.Sprintf("op-%s-%d-%d", spec.Name, curEpoch, rt.shared.ticketSeq)
		if rt.shared.stepReservedTickets == nil { rt.shared.stepReservedTickets = make(map[string]bool) }
		rt.shared.stepReservedTickets[tid] = true
		if contID != "" {
			rt.shared.continuations = append(rt.shared.continuations, F5ContinuationFrame{
				ID:            contID,
				TicketID:      tid,
				PendingEffect: spec.Name,
				Captures:      ` + f5slices + `.Clone(capRaw),
			})
		}
		reqCopy := ` + f5slices + `.Clone(reqRaw)
		rt.shared.stagedEffects = append(rt.shared.stagedEffects, f5StagedEffect{
			ticketID:   tid,
			opID:       opID,
			effect:     spec.Name,
			capability: spec.Capability,
			contID:     contID,
			epoch:      curEpoch,
			reqRaw:     reqCopy,
			run: func() error {
				_, err := rt.performEffectReserved(ctx, spec, tid, opID, reqCopy, nil, overrideTimeoutMS, contID, true, true)
				return err
			},
		})
		rt.shared.mu.Unlock()
		return nil
	}
	rt.shared.mu.Unlock()
	_, err = rt.performEffectReserved(ctx, spec, "", "", reqRaw, nil, overrideTimeoutMS, contID, false, false)
	return err
}

func (rt *f5Runtime) performEffect(ctx ` + f5ctx + `.Context, spec F5EffectSpec, reqVal any, outDst any, overrideTimeoutMS uint64, contID string) (string, error) {
	reqRaw, err := ` + f5json + `.Marshal(reqVal)
	if err != nil { return "", err }
	if spec.MaxRequestBytes > 0 && uint64(len(reqRaw)) > spec.MaxRequestBytes {
		return "", ` + f5fmt + `.Errorf("effect %s request %d bytes exceeds max %d", spec.Name, len(reqRaw), spec.MaxRequestBytes)
	}
	if err := rt.authorizeEffect(spec); err != nil { return "", err }
	return rt.performEffectReserved(ctx, spec, "", "", reqRaw, outDst, overrideTimeoutMS, contID, false, false)
}

func (rt *f5Runtime) recordOutcomeLocked(stageRecorded bool, ev F5RecordedEvent) {
	if stageRecorded {
		rt.shared.stepRecorded = append(rt.shared.stepRecorded, ev)
		return
	}
	rt.shared.recorded = append(rt.shared.recorded, ev)
}

func (rt *f5Runtime) performEffectReserved(ctx ` + f5ctx + `.Context, spec F5EffectSpec, presetTID, presetOpID string, reqRaw []byte, outDst any, overrideTimeoutMS uint64, contID string, alreadyReserved bool, stageRecorded bool) (string, error) {
	rt.shared.mu.Lock()
	tid := presetTID
	opID := presetOpID
	curEpoch := rt.shared.epoch
	if curEpoch == 0 { curEpoch = 1 }
	if !alreadyReserved {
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
		if tid == "" {
			rt.shared.ticketSeq++
			tid = ` + f5fmt + `.Sprintf("tk_%d", rt.shared.ticketSeq)
			opID = ` + f5fmt + `.Sprintf("op-%s-%d-%d", spec.Name, curEpoch, rt.shared.ticketSeq)
		} else if opID == "" {
			opID = ` + f5fmt + `.Sprintf("op-%s-%d-%s", spec.Name, curEpoch, tid)
		}
	}
	if rt.shared.replayMode {
		rec, ok := rt.consumeReplayOutcome(rt.shared.replayFeed, spec.Name, tid, opID)
		rt.shared.mu.Unlock()
		if !ok {
			return tid, ` + f5fmt + `.Errorf("replay missing recorded outcome for effect %s", spec.Name)
		}
		if rec.Err != "" { return tid, ` + f5fmt + `.Errorf("%s", rec.Err) }
		if spec.MaxResultBytes > 0 && uint64(len(rec.Response)) > spec.MaxResultBytes {
			return tid, ` + f5fmt + `.Errorf("effect %s replay result %d bytes exceeds max %d", spec.Name, len(rec.Response), spec.MaxResultBytes)
		}
		if outDst != nil && len(rec.Response) > 0 {
			if err := ` + f5json + `.Unmarshal(rec.Response, outDst); err != nil { return tid, err }
		}
		return tid, nil
	}
	if rt.shared.inStep {
		if rt.shared.hasStepObs && (!alreadyReserved || rt.shared.stepReservedTickets[tid]) {
			if rec, ok := rt.consumeReplayOutcome(rt.shared.stepObsFeed, spec.Name, tid, opID); ok {
				rt.shared.mu.Unlock()
				if rec.Err != "" { return tid, ` + f5fmt + `.Errorf("%s", rec.Err) }
				if spec.MaxResultBytes > 0 && uint64(len(rec.Response)) > spec.MaxResultBytes {
					return tid, ` + f5fmt + `.Errorf("effect %s observation result %d bytes exceeds max %d", spec.Name, len(rec.Response), spec.MaxResultBytes)
				}
				if outDst != nil && len(rec.Response) > 0 {
					if err := ` + f5json + `.Unmarshal(rec.Response, outDst); err != nil { return tid, err }
				}
				return tid, nil
			}
			if !alreadyReserved {
				rt.shared.mu.Unlock()
				return tid, ` + f5fmt + `.Errorf("missing supplied observation for inline synchronous effect %s during StepWithObservations", spec.Name)
			}
		} else if !alreadyReserved {
			rt.shared.mu.Unlock()
			return tid, ` + f5fmt + `.Errorf("inline value-consuming synchronous effect %s cannot execute live before Step commit; use Ticket<...> effect, discarded statement effect, or StepWithObservations / ReplayStateMachine", spec.Name)
		}
	}
	rt.shared.mu.Unlock()

	if ctx.Err() != nil {
		return tid, ctx.Err()
	}
	if rt.host == nil {
		return tid, ` + f5fmt + `.Errorf("effect %s invoked without configured F5EffectHost", spec.Name)
	}

	dl := spec.DeadlineMS
	if overrideTimeoutMS > 0 && (dl == 0 || overrideTimeoutMS < dl) { dl = overrideTimeoutMS }
	attempts := spec.MaxAttempts
	if attempts == 0 { attempts = 1 }
	if attempts > 1 && spec.Delivery == "at_most_once" && !spec.Idempotent { attempts = 1 }

	req := F5EffectRequest{TicketID: tid, Effect: spec.Name, Capability: spec.Capability, OperationID: opID, Payload: reqRaw}
	var lastErr error
	var resp F5EffectResponse
	for att := uint64(0); att < attempts; att++ {
		if ctx.Err() != nil {
			return tid, ctx.Err()
		}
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
		if f5IsPreDispatchRefusal(lastErr) || ctx.Err() != nil { break }
	}
	if lastErr != nil {
		rt.shared.mu.Lock()
		rt.recordOutcomeLocked(stageRecorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, OperationID: opID, Effect: spec.Name, Epoch: curEpoch, Err: lastErr.Error()})
		rt.shared.mu.Unlock()
		return tid, lastErr
	}
	if resp.Err != "" {
		rt.shared.mu.Lock()
		rt.recordOutcomeLocked(stageRecorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, OperationID: opID, Effect: spec.Name, Epoch: curEpoch, Err: resp.Err})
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
	rt.recordOutcomeLocked(stageRecorded, F5RecordedEvent{Kind: "effect_result", TicketID: tid, OperationID: opID, Effect: spec.Name, Epoch: curEpoch, Response: resp.Payload})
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
