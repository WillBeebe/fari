package eval

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// EvalOptions configures a single EvalFunc invocation.
type EvalOptions struct {
	Limits       *Limits
	ClockMS      int64
	Capabilities map[string]bool
	EffectStub   EffectStubFunc
	ActorSystem  *ActorSystem
	Schedule     *OrchestrationSchedule
	ReplayMode   bool
	// Verified is the result of ir.Verify on this same, unchanged program.
	// Callers that make many calls set it to avoid verifying before each one.
	Verified *ir.VerifyResult
	// OnStep observes each expression evaluated after its budget check.
	OnStep func(ir.Span)
}

// EffectStubFunc optionally supplies deterministic effect responses during standalone
// EvalFunc evaluation (never invoked during P2 offline Replay).
type EffectStubFunc func(req EffectRequest) (Value, error)

// EvalResult returns the deterministic output, resource usage, and provenance digests of EvalFunc.
type EvalResult struct {
	Value           Value                `json:"value"`
	Usage           Usage                `json:"usage"`
	SourceDigest    string               `json:"source_digest"`
	InterfaceDigest string               `json:"interface_digest"`
	PlanDigest      string               `json:"plan_digest"`
	Effects         []EffectRequest      `json:"effects,omitempty"`
	Compensations   []CompensationRecord `json:"compensations,omitempty"`
	Events          []OrchestrationEvent `json:"events,omitempty"`
}

// CompensationRecord records a separately authorized compensation invoked on failure/cancel.
type CompensationRecord struct {
	Compensator string  `json:"compensator"`
	Arg         Value   `json:"arg,omitempty"`
	HasArg      bool    `json:"has_arg,omitempty"`
	Authorized  bool    `json:"authorized"`
	Executed    bool    `json:"executed"`
	Reason      string  `json:"reason,omitempty"`
	Error       string  `json:"error,omitempty"`
	Span        ir.Span `json:"span,omitempty"`
}

// EvalFunc independently verifies prog via ir.Verify, recursively validates all arguments
// against the declared parameter types and bounds BEFORE evaluating a single step, and
// evaluates fnName directly on the verified IR with exact budget enforcement.
func EvalFunc(prog *ir.Program, fnName string, args []Value, opts *EvalOptions) (EvalResult, error) {
	if prog == nil {
		return EvalResult{}, newErr(ErrInvalidProgram, ir.Span{}, "program is nil")
	}
	var vr *ir.VerifyResult
	var diags ir.DiagList
	if opts != nil && opts.Verified != nil {
		vr = opts.Verified
	} else {
		vr, diags = ir.Verify(prog)
	}
	if diags.HasErrors() || !vr.Valid {
		return EvalResult{}, &EvalError{
			Code:    ErrInvalidProgram,
			Message: fmt.Sprintf("program %q failed IR verification: %s", prog.Module, diags.Error()),
			Diags:   diags,
		}
	}
	fn := prog.LookupFunc(fnName)
	if fn == nil {
		return EvalResult{}, newErr(ErrScope, ir.Span{}, "function %q not found in module %q", fnName, prog.Module)
	}
	if fn.Body == nil {
		return EvalResult{}, newErr(ErrInvalidProgram, fn.Span, "function %q has nil body", fnName)
	}
	if len(args) != len(fn.Params) {
		return EvalResult{}, newErr(ErrInvalidInput, fn.Span, "function %q expects %d argument(s), got %d", fnName, len(fn.Params), len(args))
	}

	lim := LimitsFromProfile(prog.Profile, nil)
	if opts != nil && opts.Limits != nil {
		lim = MergeLimits(lim, opts.Limits)
	}

	// Pre-evaluation boundary validation: validate ALL arguments (including suffixes,
	// lengths, element invariants, UTF-8, numeric ranges, Float64 policies) BEFORE
	// executing a single expression step (Usage.Steps == 0 on failure).
	validatedArgs := make([]Value, len(args))
	var inputBytes uint64
	for i, p := range fn.Params {
		nv, err := ValidateValue(prog, p.Type, args[i], "param."+p.Name, p.Span)
		if err != nil {
			return EvalResult{
				SourceDigest:    vr.SourceDigest,
				InterfaceDigest: vr.InterfaceDigest,
				PlanDigest:      vr.PlanDigest,
			}, err
		}
		validatedArgs[i] = nv
		inputBytes += nv.ApproxBytes()
	}
	if lim.MaxAllocBytes > 0 && inputBytes > lim.MaxAllocBytes {
		return EvalResult{
			SourceDigest:    vr.SourceDigest,
			InterfaceDigest: vr.InterfaceDigest,
			PlanDigest:      vr.PlanDigest,
		}, newErr(ErrMemoryExceeded, fn.Span, "input arguments size %d bytes exceeds MaxAllocBytes %d", inputBytes, lim.MaxAllocBytes)
	}

	sess := newEvalSession(prog, lim, opts)
	if err := sess.budget.chargeAlloc(inputBytes, fn.Span); err != nil {
		return EvalResult{
			Usage:           sess.budget.usage,
			SourceDigest:    vr.SourceDigest,
			InterfaceDigest: vr.InterfaceDigest,
			PlanDigest:      vr.PlanDigest,
		}, err
	}

	val, err := sess.callFunction(fn, validatedArgs, fn.Span)
	if err != nil {
		return EvalResult{
			Usage:           sess.budget.usage,
			SourceDigest:    vr.SourceDigest,
			InterfaceDigest: vr.InterfaceDigest,
			PlanDigest:      vr.PlanDigest,
			Effects:         sess.emittedEffects,
			Compensations:   sess.compensations,
			Events:          sess.orchEvents,
		}, err
	}

	// Validate return value against declared return type & output byte limit.
	if fn.Return != nil {
		nv, verr := ValidateValue(prog, fn.Return, val, "return."+fn.Name, fn.Span)
		if verr != nil {
			return EvalResult{
				Usage:           sess.budget.usage,
				SourceDigest:    vr.SourceDigest,
				InterfaceDigest: vr.InterfaceDigest,
				PlanDigest:      vr.PlanDigest,
			}, newErr(ErrInvalidOutput, fn.Span, "function %q return validation failed: %v", fnName, verr)
		}
		val = nv
	}
	if err := sess.budget.chargeOutput(val.ApproxBytes(), fn.Span); err != nil {
		return EvalResult{
			Usage:           sess.budget.usage,
			SourceDigest:    vr.SourceDigest,
			InterfaceDigest: vr.InterfaceDigest,
			PlanDigest:      vr.PlanDigest,
		}, err
	}

	return EvalResult{
		Value:           val,
		Usage:           sess.budget.usage,
		SourceDigest:    vr.SourceDigest,
		InterfaceDigest: vr.InterfaceDigest,
		PlanDigest:      vr.PlanDigest,
		Effects:         sess.emittedEffects,
		Compensations:   sess.compensations,
		Events:          sess.orchEvents,
	}, nil
}

// --- Internal Evaluation Session, Environments & Control Signals ---

type ctrlKind int

const (
	ctrlNone ctrlKind = iota
	ctrlReturn
	ctrlPropagate
	ctrlFoldBreak
	ctrlFoldContinue
	ctrlBreak
	ctrlContinue
)

type ctrlSignal struct {
	kind  ctrlKind
	label string
	val   Value
	args  []Value
}

func (c *ctrlSignal) Error() string {
	return fmt.Sprintf("internal control signal %d", c.kind)
}

type runtimeBinding struct {
	val      Value
	typ      *ir.Type
	use      ir.UseDiscipline
	mutable  bool
	consumed bool
	span     ir.Span
}

type envFrame struct {
	parent *envFrame
	vars   map[string]*runtimeBinding
}

func newEnvFrame(parent *envFrame) *envFrame {
	return &envFrame{
		parent: parent,
		vars:   make(map[string]*runtimeBinding),
	}
}

func (f *envFrame) lookup(name string) (*runtimeBinding, bool) {
	for cur := f; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[name]; ok {
			return b, true
		}
	}
	return nil, false
}

func (f *envFrame) define(name string, v Value, typ *ir.Type, mutable bool, sp ir.Span) {
	use := ir.UseReusable
	if typ != nil {
		use = typ.Discipline()
	} else if v.Kind == ValTicket || v.Kind == ValHostHandle || (v.Kind == ValClosure && v.Closure != nil && v.Closure.Once) {
		use = ir.UseLinear
	}
	f.vars[name] = &runtimeBinding{
		val:     v,
		typ:     typ,
		use:     use,
		mutable: mutable,
		span:    sp,
	}
}

type deferredComp struct {
	compensator string
	arg         Value
	hasArg      bool
	span        ir.Span
}

type evalSession struct {
	prog           *ir.Program
	budget         *budgetTracker
	clockMS        int64
	deadlineMS     int64
	hasDeadline    bool
	capabilities   map[string]bool
	effectStub     EffectStubFunc
	emittedEffects []EffectRequest
	effectCallCnt  map[string]uint64
	nextOpSeq      uint64
	epoch          uint64
	deferStack     [][]deferredComp
	compensations  []CompensationRecord
	orchEvents     []OrchestrationEvent
	actors         *ActorSystem
	schedule       *OrchestrationSchedule
	machine        *Machine // non-nil when running inside a P2 Machine step
	cancelled      bool
	cancelReason   string
	replayMode     bool
	onStep         func(ir.Span)
}

func newEvalSession(prog *ir.Program, lim Limits, opts *EvalOptions) *evalSession {
	s := &evalSession{
		prog:          prog,
		budget:        newBudgetTracker(lim),
		effectCallCnt: make(map[string]uint64),
		epoch:         1,
	}
	if opts != nil {
		s.clockMS = opts.ClockMS
		if len(opts.Capabilities) > 0 {
			s.capabilities = make(map[string]bool, len(opts.Capabilities))
			for k, v := range opts.Capabilities {
				s.capabilities[k] = v
			}
		}
		s.effectStub = opts.EffectStub
		s.actors = opts.ActorSystem
		s.schedule = opts.Schedule
		s.replayMode = opts.ReplayMode
		s.onStep = opts.OnStep
	}
	return s
}

func (ev *evalSession) pushCompScope() {
	ev.deferStack = append(ev.deferStack, nil)
}

func (ev *evalSession) registerDefer(dc deferredComp) {
	if len(ev.deferStack) == 0 {
		ev.deferStack = append(ev.deferStack, nil)
	}
	idx := len(ev.deferStack) - 1
	ev.deferStack[idx] = append(ev.deferStack[idx], dc)
}

func (ev *evalSession) popCompScope(runOnFail bool, reason string) {
	if len(ev.deferStack) == 0 {
		return
	}
	top := ev.deferStack[len(ev.deferStack)-1]
	ev.deferStack = ev.deferStack[:len(ev.deferStack)-1]
	if !runOnFail || len(top) == 0 {
		return
	}
	// Run registered compensators in strict reverse-sequential (LIFO) order.
	for i := len(top) - 1; i >= 0; i-- {
		ev.runCompensation(top[i], reason)
	}
}

func (ev *evalSession) runCompensation(dc deferredComp, reason string) {
	rec := CompensationRecord{
		Compensator: dc.compensator,
		Arg:         dc.arg.Clone(),
		HasArg:      dc.hasArg,
		Reason:      reason,
		Span:        dc.span,
	}
	if ef := ev.prog.LookupEffect(dc.compensator); ef != nil {
		if !ev.hasCapability(ef.RequiredCapability) {
			rec.Authorized = false
			rec.Executed = false
			rec.Error = fmt.Sprintf("missing capability %q for compensating effect %q", ef.RequiredCapability, ef.Name)
			ev.compensations = append(ev.compensations, rec)
			return
		}
		rec.Authorized = true
		ev.nextOpSeq++
		req := EffectRequest{
			TicketID:     fmt.Sprintf("comp-%d-%d", ev.epoch, ev.nextOpSeq),
			OperationID:  fmt.Sprintf("op-comp-%d-%d", ev.epoch, ev.nextOpSeq),
			Effect:       ef.Name,
			Capability:   ef.RequiredCapability,
			Request:      dc.arg.Clone(),
			Epoch:        ev.epoch,
			Attempt:      1,
			Delivery:     ef.Delivery,
			Idempotent:   ef.Idempotent,
			DeadlineMS:   ef.DeadlineMS,
			Compensation: true,
		}
		if ev.machine != nil {
			if allowed, reason := ev.machine.checkHostAuthority(ef.Name, ef.RequiredCapability, req); !allowed {
				rec.Authorized = false
				rec.Executed = false
				rec.Error = fmt.Sprintf("host refused compensating effect %q: %s", ef.Name, reason)
				ev.compensations = append(ev.compensations, rec)
				return
			}
		}
		ev.emittedEffects = append(ev.emittedEffects, req)
		if ev.machine == nil && !ev.replayMode && ev.effectStub != nil {
			if _, err := ev.effectStub(req); err != nil {
				rec.Error = err.Error()
			}
		}
		rec.Executed = true
		ev.compensations = append(ev.compensations, rec)
		return
	}
	if fn := ev.prog.LookupFunc(dc.compensator); fn != nil {
		rec.Authorized = true
		var args []Value
		if dc.hasArg {
			args = []Value{dc.arg.Clone()}
		}
		if _, err := ev.callFunction(fn, args, dc.span); err != nil {
			rec.Error = err.Error()
		} else {
			rec.Executed = true
		}
		ev.compensations = append(ev.compensations, rec)
		return
	}
	rec.Error = fmt.Sprintf("undeclared compensator %q", dc.compensator)
	ev.compensations = append(ev.compensations, rec)
}

func (ev *evalSession) hasCapability(capName string) bool {
	if capName == "" {
		return true
	}
	if ev.capabilities == nil {
		return false
	}
	return ev.capabilities[capName]
}

func (ev *evalSession) checkDeadline(sp ir.Span) error {
	if ev.cancelled {
		return newErr(ErrCancelled, sp, "execution cancelled: %s", ev.cancelReason)
	}
	if ev.hasDeadline && ev.clockMS > ev.deadlineMS {
		return newErr(ErrDeadlineExceeded, sp, "virtual clock %dms exceeded deadline %dms", ev.clockMS, ev.deadlineMS)
	}
	return nil
}

func (ev *evalSession) callFunction(fn *ir.FuncDecl, args []Value, sp ir.Span) (Value, error) {
	if err := ev.budget.enterCall(fn.Name, fn.MaxWork, sp); err != nil {
		return Value{}, err
	}
	defer ev.budget.leaveCall()

	if err := ev.budget.chargeSteps("call", 1, sp); err != nil {
		return Value{}, err
	}

	env := newEnvFrame(nil)
	for i, p := range fn.Params {
		env.define(p.Name, args[i].Clone(), p.Type, false, p.Span)
	}
	ev.pushCompScope()
	val, err := ev.evalExpr(env, fn.Body)
	if err != nil {
		if sig, ok := err.(*ctrlSignal); ok {
			switch sig.kind {
			case ctrlReturn:
				ev.popCompScope(false, "")
				return sig.val, nil
			case ctrlPropagate:
				// Result::Err unwinds to function return; run compensators on error!
				ev.popCompScope(true, "result_err_propagate")
				return sig.val, nil
			}
		}
		ev.popCompScope(true, err.Error())
		return Value{}, err
	}
	if val.Kind == ValResult && !val.IsOk {
		ev.popCompScope(true, "result_err_return")
	} else {
		ev.popCompScope(false, "")
	}
	return val, nil
}

func (ev *evalSession) invokeClosure(cl *ClosureVal, args []Value, sp ir.Span) (Value, error) {
	if cl == nil {
		return Value{}, newErr(ErrTypeMismatch, sp, "cannot invoke nil closure")
	}
	if cl.Once {
		if cl.Consumed {
			return Value{}, newErr(ErrLinearViolation, sp, "Once closure %q has already been invoked", cl.Tag)
		}
		cl.Consumed = true
	}
	if len(args) != len(cl.Params) {
		return Value{}, newErr(ErrTypeMismatch, sp, "closure %q expects %d args, got %d", cl.Tag, len(cl.Params), len(args))
	}
	if err := ev.budget.enterCall("closure:"+cl.Tag, 0, sp); err != nil {
		return Value{}, err
	}
	defer ev.budget.leaveCall()

	if err := ev.budget.chargeSteps("call_closure", 1, sp); err != nil {
		return Value{}, err
	}

	env := newEnvFrame(nil)
	for _, capB := range cl.Captures {
		env.define(capB.Name, capB.Value.Clone(), nil, false, sp)
	}
	for i, p := range cl.Params {
		env.define(p.Name, args[i].Clone(), p.Type, false, p.Span)
	}
	ev.pushCompScope()
	val, err := ev.evalExpr(env, cl.Body)
	if err != nil {
		if sig, ok := err.(*ctrlSignal); ok {
			switch sig.kind {
			case ctrlReturn:
				ev.popCompScope(false, "")
				return sig.val, nil
			case ctrlPropagate:
				ev.popCompScope(true, "result_err_propagate")
				return sig.val, nil
			}
		}
		ev.popCompScope(true, err.Error())
		return Value{}, err
	}
	ev.popCompScope(false, "")
	return val, nil
}

func (ev *evalSession) resolveCallable(env *envFrame, clExpr *ir.Expr, fnName string, sp ir.Span) (func([]Value, ir.Span) (Value, error), error) {
	if clExpr != nil {
		clVal, err := ev.evalExpr(env, clExpr)
		if err != nil {
			return nil, err
		}
		if clVal.Kind != ValClosure || clVal.Closure == nil {
			return nil, newErr(ErrTypeMismatch, sp, "expected closure, got %s", clVal.Kind)
		}
		return func(args []Value, callSp ir.Span) (Value, error) {
			return ev.invokeClosure(clVal.Closure, args, callSp)
		}, nil
	}
	if fnName != "" {
		fn := ev.prog.LookupFunc(fnName)
		if fn == nil {
			return nil, newErr(ErrScope, sp, "undeclared function %q", fnName)
		}
		return func(args []Value, callSp ir.Span) (Value, error) {
			return ev.callFunction(fn, args, callSp)
		}, nil
	}
	return nil, newErr(ErrTypeMismatch, sp, "callable requires closure or function name")
}

func (ev *evalSession) evalExpr(env *envFrame, e *ir.Expr) (Value, error) {
	if e == nil {
		return UnitVal(), nil
	}
	if err := ev.checkDeadline(e.Span); err != nil {
		return Value{}, err
	}
	if err := ev.budget.chargeSteps(string(e.Kind), 1, e.Span); err != nil {
		return Value{}, err
	}
	if ev.onStep != nil {
		ev.onStep(e.Span)
	}

	switch e.Kind {
	case ir.ExprConst:
		return ev.evalConst(e)
	case ir.ExprVar, ir.ExprMove:
		b, ok := env.lookup(e.Name)
		if !ok {
			return Value{}, newErr(ErrScope, e.Span, "undefined variable %q", e.Name)
		}
		if b.use == ir.UseLinear || b.use == ir.UseAffine {
			if b.consumed {
				return Value{}, newErr(ErrLinearViolation, e.Span, "%s variable %q already consumed", b.use, e.Name)
			}
			b.consumed = true
		}
		return b.val.Clone(), nil
	case ir.ExprCopy:
		b, ok := env.lookup(e.Name)
		if !ok {
			return Value{}, newErr(ErrScope, e.Span, "undefined variable %q", e.Name)
		}
		if b.use != ir.UseReusable {
			return Value{}, newErr(ErrLinearViolation, e.Span, "cannot copy %s variable %q", b.use, e.Name)
		}
		return b.val.Clone(), nil
	case ir.ExprDrop:
		b, ok := env.lookup(e.Name)
		if !ok {
			return Value{}, newErr(ErrScope, e.Span, "undefined variable %q", e.Name)
		}
		if b.use == ir.UseLinear {
			return Value{}, newErr(ErrLinearViolation, e.Span, "cannot drop linear variable %q", e.Name)
		}
		b.consumed = true
		return UnitVal(), nil
	case ir.ExprLet:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		var bindT *ir.Type
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			bindT = e.TypeArgs[0]
		}
		if e.Body != nil {
			child := newEnvFrame(env)
			child.define(e.Name, v, bindT, e.Mutable, e.Span)
			return ev.evalExpr(child, e.Body)
		}
		env.define(e.Name, v, bindT, e.Mutable, e.Span)
		return UnitVal(), nil
	case ir.ExprBlock:
		return ev.evalBlock(env, e)
	case ir.ExprIf:
		cond, err := ev.evalExpr(env, e.Cond)
		if err != nil {
			return Value{}, err
		}
		if cond.Kind != ValBool {
			return Value{}, newErr(ErrTypeMismatch, e.Cond.Span, "if condition must be Bool, got %s", cond.Kind)
		}
		if cond.BoolVal {
			return ev.evalExpr(newEnvFrame(env), e.Then)
		}
		if e.Else == nil {
			return UnitVal(), nil
		}
		return ev.evalExpr(newEnvFrame(env), e.Else)
	case ir.ExprMatch:
		scrutExpr := e.Target
		if scrutExpr == nil {
			scrutExpr = e.Value
		}
		return ev.evalMatch(env, scrutExpr, e.Arms, e.Span)
	case ir.ExprReturn:
		v := UnitVal()
		if e.Value != nil {
			var err error
			v, err = ev.evalExpr(env, e.Value)
			if err != nil {
				return Value{}, err
			}
		}
		return Value{}, &ctrlSignal{kind: ctrlReturn, val: v}
	case ir.ExprTuple:
		elems := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			elems[i] = v
		}
		res := TupleVal(elems...)
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.ExprTupleIndex:
		t, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return Value{}, err
		}
		if t.Kind != ValTuple || e.Index < 0 || e.Index >= len(t.Elems) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "tuple index %d out of bounds", e.Index)
		}
		return t.Elems[e.Index].Clone(), nil
	case ir.ExprRecord:
		return ev.evalRecordLit(env, e)
	case ir.ExprRecordUpdate:
		return ev.evalRecordUpdate(env, e)
	case ir.ExprField:
		t, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return Value{}, err
		}
		v, ok := t.Field(e.Field)
		if !ok {
			return Value{}, newErr(ErrScope, e.Span, "field %q not found on %s", e.Field, t.TypeName)
		}
		return v.Clone(), nil
	case ir.ExprChoice:
		return ev.evalChoiceLit(env, e)
	case ir.ExprOptionSome:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return OptionSome(v), nil
	case ir.ExprOptionNone:
		return OptionNone(), nil
	case ir.ExprOptionIsSome:
		t, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return Value{}, err
		}
		return BoolVal(t.IsSome), nil
	case ir.ExprOptionUnwrapOr:
		t, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return Value{}, err
		}
		fallback, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		if t.IsSome && t.Inner != nil {
			return t.Inner.Clone(), nil
		}
		return fallback, nil
	case ir.ExprResultOk:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return ResultOk(v), nil
	case ir.ExprResultErr:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return ResultErr(v), nil
	case ir.ExprPropagate:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		if v.Kind != ValResult || v.Inner == nil {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "`?` requires Result, got %s", v.Kind)
		}
		if v.IsOk {
			return v.Inner.Clone(), nil
		}
		return Value{}, &ctrlSignal{kind: ctrlPropagate, val: v}
	case ir.ExprJsonLit:
		return ev.evalJsonLit(env, e)
	case ir.ExprJsonOp:
		return ev.evalJsonOp(env, e)
	case ir.ExprUnary:
		argExpr := e.Value
		if argExpr == nil && len(e.Args) > 0 {
			argExpr = e.Args[0]
		}
		v, err := ev.evalExpr(env, argExpr)
		if err != nil {
			return Value{}, err
		}
		return evalUnary(ev.prog, e.UnaryOp, e.Overflow, v, e.Span)
	case ir.ExprBinary:
		return ev.evalBinary(env, e)
	case ir.ExprCast:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return evalCastValue(ev.prog, v, e.Type, e.Overflow, e.Rounding, e.Span)
	case ir.ExprFold:
		return ev.evalFold(env, e)
	case ir.ExprFoldContinue:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return Value{}, &ctrlSignal{kind: ctrlFoldContinue, val: v}
	case ir.ExprFoldBreak:
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return Value{}, err
		}
		return Value{}, &ctrlSignal{kind: ctrlFoldBreak, val: v}
	case ir.ExprRepeat:
		return ev.evalRepeatExpr(env, e)
	case ir.ExprBreak:
		v := UnitVal()
		if e.Value != nil {
			var err error
			v, err = ev.evalExpr(env, e.Value)
			if err != nil {
				return Value{}, err
			}
		}
		return Value{}, &ctrlSignal{kind: ctrlBreak, label: e.Label, val: v}
	case ir.ExprContinue:
		args := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			args[i] = v
		}
		return Value{}, &ctrlSignal{kind: ctrlContinue, label: e.Label, args: args}
	case ir.ExprSeqLit:
		return ev.evalSeqLit(env, e)
	case ir.ExprCollectionOp:
		return ev.evalCollectionOp(env, e)
	case ir.ExprStringOp:
		return ev.evalStringOp(env, e)
	case ir.ExprBytesOp:
		return ev.evalBytesOp(env, e)
	case ir.ExprRegexOp:
		return ev.evalRegexOp(env, e)
	case ir.ExprTimeOp:
		return ev.evalTimeOp(env, e)
	case ir.ExprMillion8Op:
		return ev.evalMillion8Op(env, e)
	case ir.ExprCall:
		fn := ev.prog.LookupFunc(e.Name)
		if fn == nil {
			return Value{}, newErr(ErrScope, e.Span, "undeclared function %q", e.Name)
		}
		args := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			args[i] = v
		}
		return ev.callFunction(fn, args, e.Span)
	case ir.ExprMakeClosure:
		caps := make([]NamedValue, len(e.Captures))
		for i, c := range e.Captures {
			cv, err := ev.evalExpr(env, c.Value)
			if err != nil {
				return Value{}, err
			}
			caps[i] = NamedValue{Name: c.Name, Value: cv}
		}
		cl := &ClosureVal{
			Tag:      e.ClosureTag,
			Params:   append([]ir.ParamDecl(nil), e.Params...),
			Captures: caps,
			Body:     e.Body,
			Type:     e.Type,
			Once:     e.Once,
		}
		v := Value{Kind: ValClosure, Closure: cl}
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return v, nil
	case ir.ExprCallClosure:
		target, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return Value{}, err
		}
		if target.Kind != ValClosure || target.Closure == nil {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "call_closure target is %s, not Closure", target.Kind)
		}
		args := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			args[i] = v
		}
		return ev.invokeClosure(target.Closure, args, e.Span)

	// P2 Effects, Checkpoints, Restore & Reconcile.
	case ir.ExprPerform:
		return ev.evalPerform(env, e)
	case ir.ExprCheckpoint:
		return ev.evalCheckpointExpr(env, e)
	case ir.ExprRestore:
		return ev.evalRestoreExpr(env, e)
	case ir.ExprReconcile:
		return ev.evalReconcileExpr(env, e)

	// P3 Actors & Orchestration.
	case ir.ExprSpawn, ir.ExprSend, ir.ExprAsk, ir.ExprSelect, ir.ExprRace,
		ir.ExprJoin, ir.ExprQuorum, ir.ExprDeadline, ir.ExprRetry,
		ir.ExprCompensate, ir.ExprCancel:
		return ev.evalOrchestration(env, e)

	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unsupported expression kind %q", e.Kind)
	}
}

func (ev *evalSession) evalConst(e *ir.Expr) (Value, error) {
	rt := resolveNamed(ev.prog, e.Type)
	switch e.ConstKind {
	case ir.ConstUnit:
		return UnitVal(), nil
	case ir.ConstBool:
		return BoolVal(e.BoolVal), nil
	case ir.ConstInt:
		k := ir.TypeInt64
		if rt != nil && ir.IsSignedInt(rt) {
			k = rt.Kind
		}
		if !signedFitsWidth(e.IntVal, k) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "int literal %d out of range for %s", e.IntVal, k)
		}
		return IntValWithKind(e.IntVal, k), nil
	case ir.ConstUInt:
		k := ir.TypeUInt64
		if rt != nil && ir.IsUInt(rt) {
			k = rt.Kind
		}
		if !unsignedFitsWidth(e.UintVal, k) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "uint literal %d out of range for %s", e.UintVal, k)
		}
		return UIntValWithKind(e.UintVal, k), nil
	case ir.ConstFixed:
		scale := e.Scale
		var prec uint8
		rm := ir.RoundHalfEven
		if rt != nil && rt.Kind == ir.TypeFixed {
			scale = rt.Scale
			prec = rt.Precision
			if rt.Rounding != "" {
				rm = rt.Rounding
			}
		}
		if prec > 0 && !fixedFitsPrecision(e.IntVal, prec) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "fixed literal %s exceeds precision %d", formatFixed(e.IntVal, scale), prec)
		}
		return FixedVal(e.IntVal, scale, prec, rm), nil
	case ir.ConstFloat64:
		fp := ev.prog.Profile.Float64
		if rt != nil && rt.Kind == ir.TypeFloat64 && rt.Float != nil {
			fp = *rt.Float
		}
		return checkFloatResult(ev.prog, e.FloatVal, fp, e.Span, "const_float64")
	case ir.ConstTimestamp:
		u := e.TimeUnit
		if u == "" && rt != nil && rt.Kind == ir.TypeTimestamp {
			u = rt.Unit
		}
		return TimestampVal(e.IntVal, u), nil
	case ir.ConstDuration:
		u := e.TimeUnit
		if u == "" && rt != nil && rt.Kind == ir.TypeDuration {
			u = rt.Unit
		}
		return DurationVal(e.IntVal, u), nil
	case ir.ConstString:
		v := StringVal(e.StrVal)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return v, nil
	case ir.ConstBytes:
		v := BytesVal(e.BytesVal)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return v, nil
	case ir.ConstMillion8:
		if len(e.Million8IDs) != million8cat.Lanes {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "million8 constant requires %d lanes, got %d", million8cat.Lanes, len(e.Million8IDs))
		}
		var ids [million8cat.Lanes]uint32
		var w million8cat.Word
		for i, id := range e.Million8IDs {
			mid := million8cat.ID(id)
			if !mid.Valid() {
				return Value{}, newErr(ErrBoundsViolation, e.Span, "million8 constant lane %d ID %d out of range [0, %d]", i, id, million8cat.MaxID)
			}
			ids[i] = id
			w[i] = mid
		}
		if err := w.Validate(); err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "invalid million8 constant: %v", err)
		}
		schema := million8cat.SchemaRaw
		if rt != nil && rt.Kind == ir.TypeMillion8 && rt.Name != "" {
			schema = rt.Name
		}
		v := Million8Val(schema, ids)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return v, nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown constant kind %q", e.ConstKind)
	}
}

func (ev *evalSession) evalBinary(env *envFrame, e *ir.Expr) (Value, error) {
	// Short-circuit boolean operators.
	if e.BinOp == ir.OpAnd {
		lv, err := ev.evalExpr(env, e.Left)
		if err != nil {
			return Value{}, err
		}
		if !lv.BoolVal {
			return BoolVal(false), nil
		}
		rv, err := ev.evalExpr(env, e.Right)
		if err != nil {
			return Value{}, err
		}
		return BoolVal(rv.BoolVal), nil
	}
	if e.BinOp == ir.OpOr {
		lv, err := ev.evalExpr(env, e.Left)
		if err != nil {
			return Value{}, err
		}
		if lv.BoolVal {
			return BoolVal(true), nil
		}
		rv, err := ev.evalExpr(env, e.Right)
		if err != nil {
			return Value{}, err
		}
		return BoolVal(rv.BoolVal), nil
	}
	lv, err := ev.evalExpr(env, e.Left)
	if err != nil {
		return Value{}, err
	}
	rv, err := ev.evalExpr(env, e.Right)
	if err != nil {
		return Value{}, err
	}
	return evalBinaryValues(ev.prog, e.BinOp, e.Overflow, e.Rounding, lv, rv, e.Span)
}
