package emitotp

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) selectExpr(ex *ir.Expr, pre *[]string) string {
	if len(ex.SelectArms) == 0 {
		return e.fail(ex.Span, "select requires at least one arm")
	}
	rawMuts := make(map[string]bool)
	for _, arm := range ex.SelectArms {
		armSh := map[string]bool{}
		if arm.BindVar != "" {
			armSh[arm.BindVar] = true
		}
		collectAssignedExpr(arm.Guard, armSh, rawMuts)
		collectAssignedExpr(arm.Body, armSh, rawMuts)
	}
	collectAssignedExpr(ex.Else, nil, rawMuts)
	muts := e.filterOuterMuts(rawMuts)
	preMutVals := e.mutVarExprs(muts)

	var clauses []string
	for i, arm := range ex.SelectArms {
		if arm.Source != nil && arm.Source.Type != nil {
			if rt := e.resolveType(arm.Source.Type); rt != nil && rt.Kind == ir.TypeChannel {
				return e.fail(arm.Span, "select over Channel source %q is unsupported on erlang_otp", arm.Name)
			}
		}
		outer := maps.Clone(e.vars)
		outerT := maps.Clone(e.varTypes)
		src := e.expr(arm.Source, false)
		bv := e.freshVar("Sel")
		armShadow := map[string]bool{}
		var popLoop func()
		if arm.BindVar != "" {
			popLoop = e.pushLoopShadows(arm.BindVar)
			armShadow[arm.BindVar] = true
			bv = e.bind(arm.BindVar)
			if srcT := e.resolveType(e.exprTypeOf(arm.Source)); srcT != nil {
				if srcT.Kind == ir.TypeActorRef {
					e.varTypes[arm.BindVar] = srcT.Reply
				} else if srcT.Elem != nil {
					e.varTypes[arm.BindVar] = srcT.Elem
				}
			}
		}
		var guardPre []string
		guardExpr := ""
		if arm.Guard != nil {
			guardExpr = e.emitExpr(arm.Guard, false, &guardPre)
		}
		var bodyPre []string
		bodyRes := e.emitExpr(arm.Body, false, &bodyPre)
		endMuts := e.mutVarExprsShadowed(muts, outer, armShadow)
		if popLoop != nil {
			popLoop()
		}
		var body string
		if len(muts) > 0 {
			body = wrapPrelude(bodyPre, fmt.Sprintf("{%s, [%s]}", bodyRes, strings.Join(endMuts, ", ")))
		} else {
			body = wrapPrelude(bodyPre, bodyRes)
		}
		if arm.Guard != nil {
			body = wrapPrelude(guardPre, fmt.Sprintf("(case %s of true -> %s; false -> throw(fari_select_skip) end)", guardExpr, body))
		}
		clauses = append(clauses, fmt.Sprintf("{%d, %s, fun() -> %s end, fun(%s) -> %s end}", i+1, otpAtom(arm.Name), src, bv, body))
		e.vars = outer
		e.varTypes = outerT
	}
	elseFn := "undefined"
	if ex.Else != nil {
		outer := maps.Clone(e.vars)
		outerT := maps.Clone(e.varTypes)
		var elsePre []string
		elseRes := e.emitExpr(ex.Else, false, &elsePre)
		endMuts := e.mutVarExprs(muts)
		e.vars = outer
		e.varTypes = outerT
		if len(muts) > 0 {
			elseFn = fmt.Sprintf("fun() -> %s end", wrapPrelude(elsePre, fmt.Sprintf("{%s, [%s]}", elseRes, strings.Join(endMuts, ", "))))
		} else {
			elseFn = fmt.Sprintf("fun() -> %s end", wrapPrelude(elsePre, elseRes))
		}
	}
	tieBreak := "order"
	if ex.TieBreak == "name" {
		tieBreak = "name"
	}
	wrapRes := false
	errVal := "ok"
	if rt := e.resolveType(ex.Type); rt != nil && rt.Kind == ir.TypeResult {
		wrapRes = true
		errVal = e.makeErrorErl(rt.Err, "E-SELECT-EMPTY", "select failed")
	}
	call := fmt.Sprintf("fari_select([%s], %s, %s, %s, %t, %s)", strings.Join(clauses, ", "), otpDeadlineArg(ex.DeadlineMS), elseFn, tieBreak, wrapRes, errVal)
	if len(muts) == 0 {
		return call
	}
	resVar := e.freshVar("SelR")
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	if ex.Else == nil && wrapRes {
		// On timeout/empty without else when Result-typed, fari_select returns {err, Reason}; preserve preMutVals.
		errV := e.freshVar("SelErr")
		selPairV := e.freshVar("SelPair")
		*pre = append(*pre, fmt.Sprintf("{%s, [%s]} = case %s of {err, _} = %s -> {%s, [%s]}; %s -> %s end",
			resVar, strings.Join(outMuts, ", "), call, errV, errV, strings.Join(preMutVals, ", "), selPairV, selPairV))
		return resVar
	}
	*pre = append(*pre, fmt.Sprintf("{%s, [%s]} = %s", resVar, strings.Join(outMuts, ", "), call))
	return resVar
}

// readyArg lists the 1-based branches whose results are taken first, in order.
func (e *emitter) readyArg(ex *ir.Expr) string {
	ready := ir.ReadyBranches(e.prog, ex)
	out := make([]string, len(ready))
	for i, idx := range ready {
		out[i] = strconv.Itoa(idx + 1)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func (e *emitter) raceExpr(ex *ir.Expr, pre *[]string) string {
	fns := make([]string, len(ex.Branches))
	rt := e.resolveType(ex.Type)
	outIsResult := rt != nil && rt.Kind == ir.TypeResult
	branchesAreResult := false
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
		if br.Expr != nil {
			if bt := e.resolveType(e.exprTypeOf(br.Expr)); bt != nil && bt.Kind == ir.TypeResult {
				branchesAreResult = true
			}
		}
	}
	// Decision #306: A normally returned Result::Err(e) is a legitimate typed value and WINS the race.
	// Only wrap winning value in {ok, Val} if outer race type is Result<T, E> while branches return bare T.
	wrapOuterResult := outIsResult && !branchesAreResult
	return fmt.Sprintf("fari_race([%s], %s, %s, %t)", strings.Join(fns, ", "), e.readyArg(ex), otpDeadlineArg(ex.DeadlineMS), wrapOuterResult)
}

func (e *emitter) joinExpr(ex *ir.Expr, pre *[]string) string {
	fns := make([]string, len(ex.Branches))
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
	}
	rt := e.resolveType(ex.Type)
	wrapRes := rt != nil && rt.Kind == ir.TypeResult
	errVal := e.resultErrErl(ex.Type, "E-CANCELLED", "join failed")
	elemRT := rt
	if wrapRes && rt.Elem != nil {
		elemRT = e.resolveType(rt.Elem)
	}
	asSeq := elemRT != nil && elemRT.Kind == ir.TypeSeq
	return fmt.Sprintf("fari_join([%s], %s, %t, %t, %s)", strings.Join(fns, ", "), otpDeadlineArg(ex.DeadlineMS), asSeq, wrapRes, errVal)
}

func (e *emitter) quorumExpr(ex *ir.Expr, pre *[]string) string {
	fns := make([]string, len(ex.Branches))
	unwrapBranchResult := false
	rt := e.resolveType(ex.Type)
	wrapResult := rt != nil && rt.Kind == ir.TypeResult
	errVal := e.resultErrErl(ex.Type, "E-QUORUM-FAILED", ir.QuorumFailure(ex))
	seqT := rt
	if wrapResult && rt.Elem != nil {
		seqT = e.resolveType(rt.Elem)
	}
	elemNotResult := true
	if seqT != nil && seqT.Elem != nil {
		if et := e.resolveType(seqT.Elem); et != nil && et.Kind == ir.TypeResult {
			elemNotResult = false
		}
	}
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
		if elemNotResult && br.Expr != nil {
			if bt := e.resolveType(e.exprTypeOf(br.Expr)); bt != nil && bt.Kind == ir.TypeResult {
				unwrapBranchResult = true
			}
		}
	}
	tieBreak := "arrival"
	if ex.TieBreak == "branch_order" {
		tieBreak = "branch_order"
	}
	return fmt.Sprintf("fari_quorum(%d, [%s], %s, %s, %s, %t, %t, %s)", ex.Quorum, strings.Join(fns, ", "), e.readyArg(ex), otpDeadlineArg(ex.DeadlineMS), tieBreak, unwrapBranchResult, wrapResult, errVal)
}

func (e *emitter) performExpr(ex *ir.Expr, pre *[]string) string {
	ef := e.effects[ex.Effect]
	if ef == nil {
		return e.fail(ex.Span, "perform references undeclared effect %q", ex.Effect)
	}
	req := "ok"
	if ex.Value != nil {
		req = e.emitExpr(ex.Value, false, pre)
	} else if len(ex.Args) > 0 {
		req = e.emitExpr(ex.Args[0], false, pre)
	}
	dlMS := maxUint64(ex.TimeoutMS, ef.DeadlineMS)
	deliv := string(ef.Delivery)
	if deliv == "" {
		deliv = "at_most_once"
	}
	rt := e.resolveType(ex.Type)
	if rt != nil && rt.Kind == ir.TypeTicket {
		return fmt.Sprintf("fari_perform_ticket(%s, %s, %s, %d, %d, %d, %s, %t, %s)",
			otpAtom(ef.Name), otpBinary(ef.RequiredCapability), req, ef.MaxRequestBytes, ef.MaxResultBytes,
			dlMS, otpAtom(deliv), ef.Idempotent, otpBinary(ex.ContinuationID))
	}
	call := fmt.Sprintf("fari_perform(%s, %s, %s, %d, %d, %d, %s, %t)",
		otpAtom(ef.Name), otpBinary(ef.RequiredCapability), req, ef.MaxRequestBytes, ef.MaxResultBytes,
		dlMS, otpAtom(deliv), ef.Idempotent)
	if rt != nil && rt.Kind == ir.TypeResult {
		effOk := e.freshVar("EffOk")
		effErr := e.freshVar("EffErr")
		effV := e.freshVar("EffVal")
		effR := e.freshVar("EffR")
		fallbackErr := e.makeErrorErl(rt.Err, "E-EFFECT", "effect failed")
		errRt := e.resolveType(rt.Err)
		catchArm := fmt.Sprintf("{err, %s}", fallbackErr)
		if errRt == nil || errRt.Kind == ir.TypeUtf8 {
			catchArm = fmt.Sprintf("case is_binary(%s) of true -> {err, %s}; false -> {err, %s} end", effR, effR, fallbackErr)
		}
		return fmt.Sprintf("(try case %s of {ok, %s} -> {ok, %s}; {err, %s} -> {err, %s}; %s -> {ok, %s} end catch error:{fari_effect_error, _, %s} -> %s end)",
			call, effOk, effOk, effErr, effErr, effV, effV, effR, catchArm)
	}
	return call
}

func (e *emitter) checkpointExpr(ex *ir.Expr, pre *[]string) string {
	valExpr := e.emitExpr(ex.Value, false, pre)
	rt := e.resolveType(ex.Type)
	isRes := rt != nil && rt.Kind == ir.TypeResult
	okT := rt
	if isRes {
		okT = e.resolveType(rt.Elem)
	}
	if okT != nil {
		switch okT.Kind {
		case ir.TypeBytes:
			res := fmt.Sprintf("term_to_binary({fari_ckpt, source_sha256(), interface_sha256(), plan_sha256(), %s})", valExpr)
			if isRes {
				return "{ok, " + res + "}"
			}
			return res
		case ir.TypeUnit:
			if isRes {
				return fmt.Sprintf("begin _ = %s, {ok, ok} end", valExpr)
			}
			return fmt.Sprintf("begin _ = %s, ok end", valExpr)
		}
	}
	if isRes {
		return fmt.Sprintf("{ok, %s}", valExpr)
	}
	return valExpr
}

func (e *emitter) restoreExpr(ex *ir.Expr, pre *[]string) string {
	valExpr := e.emitExpr(ex.Value, false, pre)
	rt := e.resolveType(ex.Type)
	isRes := rt != nil && rt.Kind == ir.TypeResult
	stateT := rt
	if isRes {
		stateT = e.resolveType(rt.Elem)
	}
	if ex.ExpectedPins != nil {
		var mismatches []string
		if ex.ExpectedPins.SourceDigest != "" && ex.ExpectedPins.SourceDigest != e.verify.SourceDigest {
			mismatches = append(mismatches, "source_digest_mismatch")
		}
		if ex.ExpectedPins.InterfaceDigest != "" && ex.ExpectedPins.InterfaceDigest != e.verify.InterfaceDigest {
			mismatches = append(mismatches, "interface_digest_mismatch")
		}
		if ex.ExpectedPins.PlanDigest != "" && ex.ExpectedPins.PlanDigest != e.verify.PlanDigest {
			mismatches = append(mismatches, "plan_digest_mismatch")
		}
		if len(mismatches) > 0 {
			if isRes {
				return fmt.Sprintf("begin _ = %s, {err, %s} end", valExpr, e.resultErrErl(ex.Type, "E-PIN-MISMATCH", mismatches[0]))
			}
			return fmt.Sprintf("begin _ = %s, erlang:error({fari_restore_error, %s}) end", valExpr, otpAtom(mismatches[0]))
		}
	}
	srcT := e.resolveType(e.exprTypeOf(ex.Value))
	pinErr := e.resultErrErl(ex.Type, "E-PIN-MISMATCH", "version_pin_mismatch")
	invErr := e.resultErrErl(ex.Type, "E-CHECKPOINT-INVALID", "invalid_checkpoint")
	var innerExpr string
	switch {
	case srcT != nil && srcT.Kind == ir.TypeBytes:
		stV := e.freshVar("RstSt")
		ssV := e.freshVar("RstSrc")
		isV := e.freshVar("RstIntf")
		psV := e.freshVar("RstPlan")
		innerExpr = fmt.Sprintf("(try binary_to_term(%s, [safe]) of {fari_ckpt, %s, %s, %s, %s} -> case %s =:= source_sha256() andalso %s =:= interface_sha256() andalso %s =:= plan_sha256() of true -> {ok, %s}; false -> {err, %s} end; _ -> {err, %s} catch _:_ -> {err, %s} end)",
			valExpr, ssV, isV, psV, stV, ssV, isV, psV, stV, pinErr, invErr, invErr)
	case srcT != nil && srcT.Kind == ir.TypeUtf8:
		spec := "any"
		if stateT != nil {
			spec = e.jsonTypeSpec(stateT, ex.Span, true, map[string]bool{})
		}
		innerExpr = fmt.Sprintf("fari_json_decode(%s, %s, %s)", valExpr, spec, invErr)
	default:
		ckV := e.freshVar("CkRec")
		stV := e.freshVar("CkSt")
		innerExpr = fmt.Sprintf("(begin %s = %s, case is_map(%s) andalso maps:is_key(state, %s) andalso (maps:get(source_sha256, %s, source_sha256()) =/= source_sha256() orelse maps:get(interface_sha256, %s, interface_sha256()) =/= interface_sha256() orelse maps:get(plan_sha256, %s, plan_sha256()) =/= plan_sha256()) of true -> {err, %s}; false -> %s = case is_map(%s) andalso maps:is_key(state, %s) of true -> maps:get(state, %s); false -> %s end, {ok, %s} end end)",
			ckV, valExpr, ckV, ckV, ckV, ckV, ckV, pinErr, stV, ckV, ckV, ckV, ckV, stV)
	}
	if isRes {
		return innerExpr
	}
	okV := e.freshVar("RstOk")
	errV := e.freshVar("RstErr")
	return fmt.Sprintf("(case %s of {ok, %s} -> %s; {err, %s} -> erlang:error({fari_restore_error, %s}) end)", innerExpr, okV, okV, errV, errV)
}

func (e *emitter) reconcileExpr(ex *ir.Expr, pre *[]string) string {
	outKind := "plain"
	if rt := e.resolveType(ex.Type); rt != nil {
		switch rt.Kind {
		case ir.TypeResult:
			outKind = "result"
		case ir.TypeOption:
			outKind = "option"
		}
	}
	errVal := e.resultErrErl(ex.Type, "E-DELIVERY-UNCERTAIN", "reconcile uncertain")
	ops := e.operands(pre, ex.Target, ex.Value)
	return fmt.Sprintf("fari_reconcile(%s, %s, %s, %s)", ops[0], ops[1], outKind, errVal)
}

func (e *emitter) deadlineExpr(ex *ir.Expr, pre *[]string) string {
	dlVal := e.emitExpr(ex.Value, false, pre)
	dlT := e.resolveType(e.exprTypeOf(ex.Value))
	dlMSExpr := dlVal
	if dlT != nil {
		switch dlT.Kind {
		case ir.TypeDuration:
			u := dlT.Unit
			if !u.Valid() {
				u = ir.TimeMS
			}
			dlMSExpr = fmt.Sprintf("fari_time_scale(%s, %s, ms)", dlVal, otpAtom(string(u)))
		case ir.TypeTimestamp:
			u := dlT.Unit
			if !u.Valid() {
				u = ir.TimeMS
			}
			dlMSExpr = fmt.Sprintf("(fari_time_scale(%s, %s, ms) - erlang:system_time(millisecond))", dlVal, otpAtom(string(u)))
		}
	}
	outRT := e.resolveType(ex.Type)
	bodyRT := e.resolveType(e.exprTypeOf(ex.Body))
	wrapSuccess := "none"
	timeoutKind := "plain"
	if ex.Else == nil && outRT != nil {
		switch outRT.Kind {
		case ir.TypeOption:
			timeoutKind = "option"
			if bodyRT == nil || bodyRT.Kind != ir.TypeOption {
				wrapSuccess = "option"
			}
		case ir.TypeResult:
			timeoutKind = "result"
			if bodyRT == nil || bodyRT.Kind != ir.TypeResult {
				wrapSuccess = "result"
			}
		}
	}

	timeoutErr := e.resultErrErl(ex.Type, "E-DEADLINE-EXCEEDED", "deadline exceeded")
	rawMuts := make(map[string]bool)
	collectAssignedExpr(ex.Body, nil, rawMuts)
	collectAssignedExpr(ex.Else, nil, rawMuts)
	muts := e.filterOuterMuts(rawMuts)
	if len(muts) == 0 {
		elseFn := "undefined"
		if ex.Else != nil {
			elseFn = fmt.Sprintf("fun() -> %s end", e.expr(ex.Else, false))
		}
		return fmt.Sprintf("fari_deadline(%s, fun() -> %s end, %s, %s, %s, %s)",
			dlMSExpr, e.expr(ex.Body, false), elseFn, wrapSuccess, timeoutKind, timeoutErr)
	}

	preMutVals := e.mutVarExprs(muts)
	outer := maps.Clone(e.vars)
	outerT := maps.Clone(e.varTypes)
	var bodyPre []string
	bodyRes := e.emitExpr(ex.Body, false, &bodyPre)
	bodyMuts := e.mutVarExprs(muts)
	bodyFn := fmt.Sprintf("fun() -> %s end", wrapPrelude(bodyPre, fmt.Sprintf("{%s, [%s]}", bodyRes, strings.Join(bodyMuts, ", "))))

	elseFn := "undefined"
	if ex.Else != nil {
		e.vars = maps.Clone(outer)
		e.varTypes = maps.Clone(outerT)
		var elsePre []string
		elseRes := e.emitExpr(ex.Else, false, &elsePre)
		elseMuts := e.mutVarExprs(muts)
		elseFn = fmt.Sprintf("fun() -> %s end", wrapPrelude(elsePre, fmt.Sprintf("{%s, [%s]}", elseRes, strings.Join(elseMuts, ", "))))
	}
	e.vars = outer
	e.varTypes = outerT

	resVar := e.freshVar("DlR")
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	*pre = append(*pre, fmt.Sprintf("{%s, [%s]} = fari_deadline_state(%s, [%s], %s, %s, %s, %s, %s)",
		resVar, strings.Join(outMuts, ", "), dlMSExpr, strings.Join(preMutVals, ", "), bodyFn, elseFn, wrapSuccess, timeoutKind, timeoutErr))
	return resVar
}

func (e *emitter) retryExpr(ex *ir.Expr, pre *[]string) string {
	maxAtt := uint64(1)
	initMS := uint64(0)
	maxMS := uint64(0)
	backoffKind := "fixed"
	idempOnly := true
	var retryList []string
	if ex.RetryPolicy != nil {
		if ex.RetryPolicy.MaxAttempts > 0 {
			maxAtt = ex.RetryPolicy.MaxAttempts
		}
		initMS = ex.RetryPolicy.InitialBackoffMS
		maxMS = ex.RetryPolicy.MaxBackoffMS
		if ex.RetryPolicy.Backoff != "" {
			backoffKind = string(ex.RetryPolicy.Backoff)
		}
		if maxAtt > 1 && !ex.RetryPolicy.IdempotentOnly {
			idempOnly = false
		}
		for _, re := range ex.RetryPolicy.RetryableErrors {
			retryList = append(retryList, otpBinary(re))
		}
	}
	muts := e.assignedOuterVarsExpr(ex.Body, nil)
	if len(muts) == 0 {
		return fmt.Sprintf("fari_retry(%d, {%s, %d, %d}, %t, [%s], fun() -> %s end)",
			maxAtt, otpAtom(backoffKind), initMS, maxMS, idempOnly, strings.Join(retryList, ", "), e.expr(ex.Body, false))
	}
	preMutVals := e.mutVarExprs(muts)
	outer := maps.Clone(e.vars)
	outerT := maps.Clone(e.varTypes)
	mutParamVars := make([]string, len(muts))
	for i, name := range muts {
		mutParamVars[i] = e.bind(name)
	}
	var bodyPre []string
	bodyRes := e.emitExpr(ex.Body, false, &bodyPre)
	endMuts := e.mutVarExprs(muts)
	e.vars = outer
	e.varTypes = outerT

	bodyFn := fmt.Sprintf("fun([%s]) -> %s end",
		strings.Join(mutParamVars, ", "),
		wrapPrelude(bodyPre, fmt.Sprintf("{%s, [%s]}", bodyRes, strings.Join(endMuts, ", "))))
	resVar := e.freshVar("RetR")
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	*pre = append(*pre, fmt.Sprintf("{%s, [%s]} = fari_retry_state(%d, {%s, %d, %d}, %t, [%s], [%s], %s)",
		resVar, strings.Join(outMuts, ", "), maxAtt, otpAtom(backoffKind), initMS, maxMS, idempOnly,
		strings.Join(retryList, ", "), strings.Join(preMutVals, ", "), bodyFn))
	return resVar
}

func (e *emitter) compensateExpr(ex *ir.Expr, pre *[]string) string {
	compCall := e.compensatorCall(ex.Compensator, ex.CompArg, ex.Span, pre)
	*pre = append(*pre, fmt.Sprintf("fari_push_comp(fun() -> %s end)", compCall))
	return e.emitExpr(ex.Value, false, pre)
}

func (e *emitter) compensatorCall(name string, argExpr *ir.Expr, sp ir.Span, pre *[]string) string {
	argV := "ok"
	if argExpr != nil {
		argV = e.emitExpr(argExpr, false, pre)
	}
	if ef := e.effects[name]; ef != nil {
		deliv := string(ef.Delivery)
		if deliv == "" {
			deliv = "at_most_once"
		}
		return fmt.Sprintf("fari_perform(%s, %s, %s, %d, %d, %d, %s, %t)",
			otpAtom(ef.Name), otpBinary(ef.RequiredCapability), argV, ef.MaxRequestBytes, ef.MaxResultBytes,
			ef.DeadlineMS, otpAtom(deliv), ef.Idempotent)
	}
	if fn := e.funcs[name]; fn != nil {
		if len(fn.Params) == 0 {
			return fmt.Sprintf("f_%s()", fn.Name)
		}
		return fmt.Sprintf("f_%s(%s)", fn.Name, argV)
	}
	return e.fail(sp, "compensator %q is undeclared", name)
}

func (e *emitter) castExpr(ex *ir.Expr, pre *[]string) string {
	vExpr := e.emitExpr(ex.Value, false, pre)
	srcT := e.resolveType(e.exprTypeOf(ex.Value))
	dstRaw := e.resolveType(ex.Type)
	if dstRaw == nil {
		return vExpr
	}
	isRes := dstRaw.Kind == ir.TypeResult
	dstT := dstRaw
	if isRes {
		dstT = e.resolveType(dstRaw.Elem)
	}
	if dstT == nil {
		return e.fail(ex.Span, "cast missing target type")
	}
	if dstT.Kind == ir.TypeFloat64 || (srcT != nil && srcT.Kind == ir.TypeFloat64) {
		return e.fail(ex.Span, "Float64 cast is unsupported on erlang_otp")
	}
	if srcT != nil && e.typesEqual(srcT, dstT) {
		if isRes {
			return "{ok, " + vExpr + "}"
		}
		return vExpr
	}
	if srcT != nil && ((srcT.Kind == ir.TypeDuration && dstT.Kind == ir.TypeDuration) || (srcT.Kind == ir.TypeTimestamp && dstT.Kind == ir.TypeTimestamp)) {
		fromU := srcT.Unit
		toU := dstT.Unit
		if fromU.Valid() && toU.Valid() {
			if isRes {
				return fmt.Sprintf("fari_time_cast(%s, %s, %s, %s)", vExpr, otpAtom(string(fromU)), otpAtom(string(toU)),
					e.resultErrErl(ex.Type, "E-BOUNDS", "cast_bounds"))
			}
			return fmt.Sprintf("fari_time_scale(%s, %s, %s)", vExpr, otpAtom(string(fromU)), otpAtom(string(toU)))
		}
	}
	if srcT != nil && srcT.Kind == ir.TypeUtf8 && dstT.Kind == ir.TypeBytes {
		bv := e.freshVar("CastB")
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "cast_bounds")
		return fmt.Sprintf("(begin %s = %s, case byte_size(%s) >= %d andalso byte_size(%s) =< %d of true -> %s; false -> %s end end)",
			bv, vExpr, bv, dstT.Min, bv, dstT.Max,
			func() string {
				if isRes {
					return "{ok, " + bv + "}"
				}
				return bv
			}(),
			func() string {
				if isRes {
					return "{err, " + errVal + "}"
				}
				return "erlang:error({fari_cast_bounds, bytes})"
			}())
	}
	if srcT != nil && srcT.Kind == ir.TypeBytes && dstT.Kind == ir.TypeUtf8 {
		bv := e.freshVar("CastU")
		failArm := "erlang:error({fari_cast_utf8, invalid_utf8})"
		if isRes {
			failArm = "{err, " + e.resultErrErl(ex.Type, "E-INVALID-UTF8", "invalid_utf8") + "}"
		}
		okVal := bv
		if isRes {
			okVal = "{ok, " + bv + "}"
		}
		return fmt.Sprintf("(case unicode:characters_to_binary(%s, utf8, utf8) of %s when is_binary(%s), byte_size(%s) >= %d, byte_size(%s) =< %d -> %s; _ -> %s end)",
			vExpr, bv, bv, bv, dstT.Min, bv, dstT.Max, okVal, failArm)
	}
	if dstT.Kind == ir.TypeFixed {
		rnd := string(ex.Rounding)
		if rnd == "" {
			rnd = string(dstT.Rounding)
		}
		if rnd == "" {
			rnd = string(ir.RoundHalfEven)
		}
		pol := string(ex.Overflow)
		if pol == "" {
			pol = string(ir.OverflowChecked)
		}
		errVal := e.resultErrErl(ex.Type, "E-OVERFLOW", "cast_fixed_overflow")
		return fmt.Sprintf("fari_cast_fixed(%s, %d, %d, %s, %s, %t, %s)", vExpr, dstT.Scale, dstT.Precision, otpAtom(rnd), otpAtom(pol), isRes, errVal)
	}
	if minV, maxV, ok := intRangeForType(dstT); ok {
		errVal := e.resultErrErl(ex.Type, "E-OVERFLOW", "cast_overflow")
		if srcT != nil && srcT.Kind == ir.TypeFixed {
			rnd := string(ex.Rounding)
			if rnd == "" {
				rnd = string(srcT.Rounding)
			}
			if rnd == "" {
				rnd = string(ir.RoundHalfEven)
			}
			return fmt.Sprintf("fari_cast_fixed_to_int(%s, %s, %s, %s, %t, %s)", vExpr, minV, maxV, otpAtom(rnd), isRes, errVal)
		}
		return fmt.Sprintf("fari_cast_int(%s, %s, %s, %t, %s)", vExpr, minV, maxV, isRes, errVal)
	}
	if isRes {
		return "{ok, " + vExpr + "}"
	}
	return vExpr
}

func (e *emitter) exprTypeOf(ex *ir.Expr) *ir.Type {
	if ex == nil {
		return nil
	}
	if ex.Type != nil {
		return ex.Type
	}
	switch ex.Kind {
	case ir.ExprConst:
		switch ex.ConstKind {
		case ir.ConstBool:
			return ir.TBool()
		case ir.ConstInt:
			return ir.TInt64()
		case ir.ConstUInt:
			return ir.TUInt64()
		case ir.ConstString:
			return ir.TUtf8(0, uint64(len(ex.StrVal)))
		case ir.ConstBytes:
			return ir.TBytes(0, uint64(len(ex.BytesVal)))
		case ir.ConstFixed:
			return ir.TFixed(ex.Scale, 0, ex.Rounding)
		case ir.ConstTimestamp:
			return ir.TTimestamp(ex.TimeUnit)
		case ir.ConstDuration:
			return ir.TDuration(ex.TimeUnit)
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		return e.varTypes[ex.Name]
	case ir.ExprField:
		if tt := e.resolveType(e.exprTypeOf(ex.Target)); tt != nil && tt.Kind == ir.TypeRecord {
			for _, f := range tt.Fields {
				if f.Name == ex.Field {
					return f.Type
				}
			}
		}
	case ir.ExprUnary:
		if ex.Value != nil {
			return e.exprTypeOf(ex.Value)
		}
		if len(ex.Args) > 0 {
			return e.exprTypeOf(ex.Args[0])
		}
	case ir.ExprBinary:
		if ex.Left != nil {
			return e.exprTypeOf(ex.Left)
		}
	case ir.ExprCall:
		if fn := e.funcs[ex.Name]; fn != nil {
			return fn.Return
		}
	case ir.ExprPerform:
		if ef := e.effects[ex.Effect]; ef != nil {
			return ef.ResultType
		}
	case ir.ExprBlock:
		if ex.Body != nil {
			return e.exprTypeOf(ex.Body)
		}
		if ex.Value != nil {
			return e.exprTypeOf(ex.Value)
		}
		return ir.TUnit()
	case ir.ExprLet:
		if ex.Body != nil {
			return e.exprTypeOf(ex.Body)
		}
		return ir.TUnit()
	case ir.ExprIf:
		if ex.Then != nil {
			if tt := e.exprTypeOf(ex.Then); tt != nil && tt.Kind != ir.TypeNever {
				return tt
			}
		}
		if ex.Else != nil {
			return e.exprTypeOf(ex.Else)
		}
	case ir.ExprMatch:
		for _, arm := range ex.Arms {
			if bt := e.exprTypeOf(arm.Body); bt != nil && bt.Kind != ir.TypeNever {
				return bt
			}
		}
	case ir.ExprRecord:
		if ex.TypeName != "" {
			return ir.TNamed(ex.TypeName)
		}
	case ir.ExprRecordUpdate:
		return e.exprTypeOf(ex.Target)
	case ir.ExprChoice:
		if ex.TypeName != "" {
			return ir.TNamed(ex.TypeName)
		}
	case ir.ExprTupleIndex:
		if tt := e.resolveType(e.exprTypeOf(ex.Target)); tt != nil && tt.Kind == ir.TypeTuple && int(ex.Index) < len(tt.Elems) {
			return tt.Elems[ex.Index]
		}
	case ir.ExprOptionSome:
		return ir.TOption(e.exprTypeOf(ex.Value))
	case ir.ExprResultOk:
		return ir.TResult(e.exprTypeOf(ex.Value), nil)
	case ir.ExprResultErr:
		return ir.TResult(nil, e.exprTypeOf(ex.Value))
	}
	return nil
}

func (e *emitter) choiceVariantFields(typeName string, hintType *ir.Type, variantName string) ([]ir.FieldDecl, bool) {
	var chT *ir.Type
	if hintType != nil {
		if r := e.resolveType(hintType); r != nil && r.Kind == ir.TypeChoice {
			chT = r
		}
	}
	if chT == nil && typeName != "" {
		if r := e.resolveType(e.types[typeName]); r != nil && r.Kind == ir.TypeChoice {
			chT = r
		}
	}
	if chT != nil {
		for _, vr := range chT.Variants {
			if vr.Name == variantName {
				return vr.Fields, true
			}
		}
		return nil, false
	}
	// Fallback: search declared Choice types for a unique variant matching variantName.
	var matched []ir.FieldDecl
	matches := 0
	for _, td := range e.prog.Types {
		if r := e.resolveType(td.Body); r != nil && r.Kind == ir.TypeChoice {
			for _, vr := range r.Variants {
				if vr.Name == variantName {
					matched = vr.Fields
					matches++
					break
				}
			}
		}
	}
	if matches == 1 {
		return matched, true
	}
	return nil, false
}

func intRangeForType(t *ir.Type) (minV string, maxV string, ok bool) {
	if t == nil {
		return "", "", false
	}
	switch t.Kind {
	case ir.TypeInt8:
		return "-128", "127", true
	case ir.TypeInt16:
		return "-32768", "32767", true
	case ir.TypeInt32:
		return "-2147483648", "2147483647", true
	case ir.TypeInt64:
		return "-9223372036854775808", "9223372036854775807", true
	case ir.TypeUInt8:
		return "0", "255", true
	case ir.TypeUInt16:
		return "0", "65535", true
	case ir.TypeUInt32:
		return "0", "4294967295", true
	case ir.TypeUInt64:
		return "0", "18446744073709551615", true
	default:
		return "", "", false
	}
}

func intBitsForType(t *ir.Type) (bits int, signed bool, ok bool) {
	if t == nil {
		return 0, false, false
	}
	switch t.Kind {
	case ir.TypeInt8:
		return 8, true, true
	case ir.TypeInt16:
		return 16, true, true
	case ir.TypeInt32:
		return 32, true, true
	case ir.TypeInt64:
		return 64, true, true
	case ir.TypeUInt8:
		return 8, false, true
	case ir.TypeUInt16:
		return 16, false, true
	case ir.TypeUInt32:
		return 32, false, true
	case ir.TypeUInt64:
		return 64, false, true
	default:
		return 0, false, false
	}
}

func otpDeadlineArg(ms uint64) string {
	if ms == 0 {
		return "infinity"
	}
	return fmt.Sprintf("%d", ms)
}

func (e *emitter) resultErrErl(resType *ir.Type, code, msg string) string {
	rt := e.resolveType(resType)
	if rt != nil && rt.Kind == ir.TypeResult {
		return e.makeErrorErl(rt.Err, code, msg)
	}
	return "ok"
}

// makeErrorErl emits an Erlang term conforming to errType, matching eval/validate.go:makeErrorValue.
func (e *emitter) makeErrorErl(errType *ir.Type, code, msg string) string {
	return e.makeErrorErlDepth(errType, code, msg, 0)
}

func (e *emitter) makeErrorErlDepth(errType *ir.Type, code, msg string, depth int) string {
	if depth > 8 {
		return "ok"
	}
	rt := e.resolveType(errType)
	if rt == nil {
		return "ok"
	}
	full := msg
	if code != "" {
		full = code + ": " + msg
	}
	switch rt.Kind {
	case ir.TypeUnit:
		return "ok"
	case ir.TypeUtf8:
		s := full
		if rt.Max > 0 && uint64(len(s)) > rt.Max {
			s = truncateUTF8BytesOTP(s, int(rt.Max))
		}
		if uint64(len(s)) < rt.Min {
			s += strings.Repeat(" ", int(rt.Min)-len(s))
		}
		return otpBinary(s)
	case ir.TypeBytes:
		b := []byte(full)
		if rt.Max > 0 && uint64(len(b)) > rt.Max {
			b = b[:rt.Max]
		}
		if uint64(len(b)) < rt.Min {
			pad := make([]byte, int(rt.Min)-len(b))
			b = append(b, pad...)
		}
		return otpRawBytes(b)
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return "-1"
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return "1"
	case ir.TypeBool:
		return "false"
	case ir.TypeChoice:
		if len(rt.Variants) == 0 {
			return "ok"
		}
		v := rt.Variants[0]
		if len(v.Fields) == 0 {
			return otpAtom(v.Name)
		}
		parts := make([]string, 0, len(v.Fields)+1)
		parts = append(parts, otpAtom(v.Name))
		for _, f := range v.Fields {
			parts = append(parts, e.makeErrorErlDepth(f.Type, code, msg, depth+1))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case ir.TypeRecord:
		parts := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			parts[i] = fmt.Sprintf("%s => %s", otpAtom(f.Name), e.makeErrorErlDepth(f.Type, code, msg, depth+1))
		}
		return "#{" + strings.Join(parts, ", ") + "}"
	default:
		return "ok"
	}
}

func truncateUTF8BytesOTP(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return s[:n]
}
