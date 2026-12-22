package eval

import (
	"bytes"
	"encoding/hex"
	"math"
	"math/big"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (ev *evalSession) collectDataOperands(env *envFrame, e *ir.Expr) ([]Value, error) {
	var vals []Value
	if e.Target != nil {
		v, err := ev.evalExpr(env, e.Target)
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	if e.Value != nil {
		v, err := ev.evalExpr(env, e.Value)
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	for _, a := range e.Args {
		v, err := ev.evalExpr(env, a)
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	return vals, nil
}

// --- String Ops ---

func (ev *evalSession) evalStringOp(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("str_"+string(e.StringOp), 1, e.Span); err != nil {
		return Value{}, err
	}
	ops, err := ev.collectDataOperands(env, e)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}
	wrapStr := func(s string, opName string) (Value, error) {
		if !utf8.ValidString(s) {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrInvalidUTF8, opName+" invalid UTF-8")), nil
			}
			return Value{}, newErr(ErrInvalidUTF8, e.Span, "%s produced invalid UTF-8", opName)
		}
		n := uint64(len(s))
		if okRT != nil && okRT.Kind == ir.TypeUtf8 {
			if (okRT.Max > 0 && n > okRT.Max) || n < okRT.Min {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" byte length out of bounds")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "%s byte length %d outside [%d, %d]", opName, n, okRT.Min, okRT.Max)
			}
		}
		if e.Capacity > 0 && n > e.Capacity {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" exceeds capacity")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "%s byte length %d exceeds capacity %d", opName, n, e.Capacity)
		}
		v := StringVal(s)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(v), nil
		}
		return v, nil
	}

	switch e.StringOp {
	case ir.StrByteLen:
		return UInt64Val(uint64(len(ops[0].StrVal))), nil
	case ir.StrScalarLen:
		return UInt64Val(uint64(utf8.RuneCountInString(ops[0].StrVal))), nil
	case ir.StrByteAt:
		idx := ops[1].UintVal
		if idx >= uint64(len(ops[0].StrVal)) {
			return OptionNone(), nil
		}
		return OptionSome(UInt8Val(ops[0].StrVal[idx])), nil
	case ir.StrScalarAt:
		idx := ops[1].UintVal
		var cur uint64
		for _, r := range ops[0].StrVal {
			if cur == idx {
				return OptionSome(UInt32Val(uint32(r))), nil
			}
			cur++
		}
		return OptionNone(), nil
	case ir.StrByteSlice:
		s := ops[0].StrVal
		start, end := ops[1].UintVal, ops[2].UintVal
		if start > end {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "byte_slice inverted range")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "byte_slice range [%d:%d] inverted", start, end)
		}
		n := uint64(len(s))
		if start > n {
			start = n
		}
		if end > n {
			end = n
		}
		sub := s[start:end]
		return wrapStr(sub, "byte_slice")
	case ir.StrScalarSlice:
		runes := []rune(ops[0].StrVal)
		start, end := ops[1].UintVal, ops[2].UintVal
		if start > end {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "scalar_slice inverted range")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "scalar_slice range [%d:%d] inverted", start, end)
		}
		n := uint64(len(runes))
		if start > n {
			start = n
		}
		if end > n {
			end = n
		}
		return wrapStr(string(runes[start:end]), "scalar_slice")
	case ir.StrSplit:
		parts := strings.Split(ops[0].StrVal, ops[1].StrVal)
		capLim := uint64(len(ops[0].StrVal)) + 1
		var elemMax uint64
		if okRT != nil && okRT.Kind == ir.TypeSeq {
			if okRT.Max > 0 {
				capLim = okRT.Max
			}
			if el := resolveNamed(ev.prog, okRT.Elem); el != nil && el.Kind == ir.TypeUtf8 {
				elemMax = el.Max
			}
		}
		if e.Capacity > 0 && e.Capacity < capLim {
			capLim = e.Capacity
		}
		if uint64(len(parts)) > capLim {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "split parts exceed capacity")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "split produced %d parts exceeding max %d", len(parts), capLim)
		}
		elems := make([]Value, len(parts))
		for i, p := range parts {
			if elemMax > 0 && uint64(len(p)) > elemMax {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "split part exceeds Utf8 max")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "split part %d length %d exceeds max %d", i, len(p), elemMax)
			}
			elems[i] = StringVal(p)
		}
		res := Value{Kind: ValSeq, Cap: capLim, Elems: elems}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(res), nil
		}
		return res, nil
	case ir.StrJoin:
		seq := ops[0]
		sep := ops[1].StrVal
		parts := make([]string, len(seq.Elems))
		for i, el := range seq.Elems {
			parts[i] = el.StrVal
		}
		return wrapStr(strings.Join(parts, sep), "join")
	case ir.StrContains:
		return BoolVal(strings.Contains(ops[0].StrVal, ops[1].StrVal)), nil
	case ir.StrStartsWith:
		return BoolVal(strings.HasPrefix(ops[0].StrVal, ops[1].StrVal)), nil
	case ir.StrEndsWith:
		return BoolVal(strings.HasSuffix(ops[0].StrVal, ops[1].StrVal)), nil
	case ir.StrTrim:
		return wrapStr(strings.TrimSpace(ops[0].StrVal), "trim")
	case ir.StrToBytes:
		b := []byte(ops[0].StrVal)
		v := BytesVal(b)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return v, nil
	case ir.StrFromBytes:
		var errT *ir.Type
		if outRT != nil {
			errT = outRT.Err
		}
		raw := ops[0].BytesVal
		if !utf8.Valid(raw) {
			return ResultErr(makeErrorValue(ev.prog, errT, ErrInvalidUTF8, "invalid UTF-8 bytes")), nil
		}
		s := string(raw)
		if okRT != nil && okRT.Kind == ir.TypeUtf8 {
			n := uint64(len(s))
			if (okRT.Max > 0 && n > okRT.Max) || n < okRT.Min {
				return ResultErr(makeErrorValue(ev.prog, errT, ErrBoundsViolation, "from_bytes length out of bounds")), nil
			}
		}
		v := StringVal(s)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return ResultOk(v), nil
	case ir.StrConcat:
		return wrapStr(ops[0].StrVal+ops[1].StrVal, "concat")
	case ir.StrEq:
		return BoolVal(ops[0].StrVal == ops[1].StrVal), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown string op %q", e.StringOp)
	}
}

// --- Bytes Ops ---

func (ev *evalSession) evalBytesOp(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("bytes_"+string(e.BytesOp), 1, e.Span); err != nil {
		return Value{}, err
	}
	ops, err := ev.collectDataOperands(env, e)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}

	wrapBytes := func(b []byte, opName string) (Value, error) {
		n := uint64(len(b))
		if okRT != nil && okRT.Kind == ir.TypeBytes {
			if (okRT.Max > 0 && n > okRT.Max) || n < okRT.Min {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" length out of bounds")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "%s length %d outside [%d, %d]", opName, n, okRT.Min, okRT.Max)
			}
		}
		if e.Capacity > 0 && n > e.Capacity {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" exceeds capacity")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "%s length %d exceeds capacity %d", opName, n, e.Capacity)
		}
		v := BytesVal(b)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(v), nil
		}
		return v, nil
	}

	switch e.BytesOp {
	case ir.BytesLen:
		return UInt64Val(uint64(len(ops[0].BytesVal))), nil
	case ir.BytesAt:
		idx := ops[1].UintVal
		if idx >= uint64(len(ops[0].BytesVal)) {
			return OptionNone(), nil
		}
		return OptionSome(UInt8Val(ops[0].BytesVal[idx])), nil
	case ir.BytesEq:
		return BoolVal(bytes.Equal(ops[0].BytesVal, ops[1].BytesVal)), nil
	case ir.BytesSlice:
		start, end := ops[1].UintVal, ops[2].UintVal
		if start > end {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "bytes_slice inverted range")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "bytes_slice range [%d:%d] inverted", start, end)
		}
		n := uint64(len(ops[0].BytesVal))
		if start > n {
			start = n
		}
		if end > n {
			end = n
		}
		return wrapBytes(ops[0].BytesVal[start:end], "bytes_slice")
	case ir.BytesConcat:
		out := make([]byte, 0, len(ops[0].BytesVal)+len(ops[1].BytesVal))
		out = append(out, ops[0].BytesVal...)
		out = append(out, ops[1].BytesVal...)
		return wrapBytes(out, "bytes_concat")
	case ir.BytesHexEncode:
		s := hex.EncodeToString(ops[0].BytesVal)
		n := uint64(len(s))
		if okRT != nil && okRT.Kind == ir.TypeUtf8 {
			if (okRT.Max > 0 && n > okRT.Max) || n < okRT.Min {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "hex_encode length out of bounds")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "hex_encode length %d outside [%d, %d]", n, okRT.Min, okRT.Max)
			}
		}
		v := StringVal(s)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(v), nil
		}
		return v, nil
	case ir.BytesHexDecode:
		var errT *ir.Type
		if outRT != nil {
			errT = outRT.Err
		}
		dec, err := hex.DecodeString(ops[0].StrVal)
		if err != nil {
			return ResultErr(makeErrorValue(ev.prog, errT, ErrInvalidInput, "invalid hex string")), nil
		}
		return wrapBytes(dec, "bytes_hex_decode")
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown bytes op %q", e.BytesOp)
	}
}

// --- Bounded Regex Ops ---

func (ev *evalSession) evalRegexOp(env *envFrame, e *ir.Expr) (Value, error) {
	ops, err := ev.collectDataOperands(env, e)
	if err != nil {
		return Value{}, err
	}
	re, err := regexp.Compile(e.Pattern)
	if err != nil {
		return Value{}, newErr(ErrRegexBound, e.Span, "invalid regex pattern %q: %v", e.Pattern, err)
	}
	input := ops[0].StrVal
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}

	inBytes := uint64(len(input))
	if e.MaxInputBytes > 0 && inBytes > e.MaxInputBytes {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrRegexBound, "regex input exceeds MaxInputBytes")), nil
		}
		return Value{}, newErr(ErrRegexBound, e.Span, "regex input bytes %d exceeds MaxInputBytes %d", inBytes, e.MaxInputBytes)
	}
	stepCost := inBytes + 1
	if e.MaxSteps > 0 && stepCost > e.MaxSteps {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrRegexBound, "regex steps exceed MaxSteps")), nil
		}
		return Value{}, newErr(ErrRegexBound, e.Span, "regex steps %d exceeds MaxSteps %d", stepCost, e.MaxSteps)
	}
	if err := ev.budget.chargeSteps("regex", stepCost, e.Span); err != nil {
		return Value{}, err
	}

	switch e.RegexOp {
	case ir.RegexMatch:
		return BoolVal(re.MatchString(input)), nil
	case ir.RegexFind:
		loc := re.FindStringIndex(input)
		if loc == nil {
			if isResult {
				return ResultOk(OptionNone()), nil
			}
			return OptionNone(), nil
		}
		matched := input[loc[0]:loc[1]]
		if okRT != nil && okRT.Kind == ir.TypeOption {
			if el := resolveNamed(ev.prog, okRT.Elem); el != nil && el.Kind == ir.TypeUtf8 && el.Max > 0 && uint64(len(matched)) > el.Max {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "regex_find match exceeds Utf8 max")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "regex_find match length %d exceeds max %d", len(matched), el.Max)
			}
		}
		res := OptionSome(StringVal(matched))
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(res), nil
		}
		return res, nil
	case ir.RegexCapture:
		subLocs := re.FindStringSubmatchIndex(input)
		wantOption := okRT == nil || okRT.Kind == ir.TypeOption
		seqT := okRT
		if seqT != nil && seqT.Kind == ir.TypeOption {
			seqT = resolveNamed(ev.prog, seqT.Elem)
		}
		elemIsOpt := false
		var elemMax uint64
		var seqMax uint64
		if seqT != nil && seqT.Kind == ir.TypeSeq {
			seqMax = seqT.Max
			el := resolveNamed(ev.prog, seqT.Elem)
			if el != nil && el.Kind == ir.TypeOption {
				elemIsOpt = true
				el = resolveNamed(ev.prog, el.Elem)
			}
			if el != nil && el.Kind == ir.TypeUtf8 {
				elemMax = el.Max
			}
		}
		if subLocs == nil {
			if wantOption {
				if isResult {
					return ResultOk(OptionNone()), nil
				}
				return OptionNone(), nil
			}
			empty := Value{Kind: ValSeq, Cap: seqMax}
			if isResult {
				return ResultOk(empty), nil
			}
			return empty, nil
		}
		groups := len(subLocs) / 2
		if seqMax > 0 && uint64(groups) > seqMax {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "regex_capture group count exceeds Seq max")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "regex_capture groups %d exceeds Seq max %d", groups, seqMax)
		}
		elems := make([]Value, groups)
		for i := 0; i < groups; i++ {
			lo, hi := subLocs[2*i], subLocs[2*i+1]
			if lo < 0 || hi < 0 {
				if elemIsOpt {
					elems[i] = OptionNone()
				} else {
					elems[i] = StringVal("")
				}
				continue
			}
			seg := input[lo:hi]
			if elemMax > 0 && uint64(len(seg)) > elemMax {
				if isResult {
					return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "regex_capture group exceeds Utf8 max")), nil
				}
				return Value{}, newErr(ErrBoundsViolation, e.Span, "regex_capture group %d len %d exceeds max %d", i, len(seg), elemMax)
			}
			if elemIsOpt {
				elems[i] = OptionSome(StringVal(seg))
			} else {
				elems[i] = StringVal(seg)
			}
		}
		seqVal := Value{Kind: ValSeq, Cap: seqMax, Elems: elems}
		if err := ev.budget.chargeAlloc(seqVal.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		var out Value = seqVal
		if wantOption {
			out = OptionSome(seqVal)
		}
		if isResult {
			return ResultOk(out), nil
		}
		return out, nil
	case ir.RegexReplace:
		repl := ops[1].StrVal
		replaced := re.ReplaceAllString(input, repl)
		n := uint64(len(replaced))
		if okRT != nil && okRT.Kind == ir.TypeUtf8 && okRT.Max > 0 && n > okRT.Max {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "regex_replace exceeds Utf8 max")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "regex_replace length %d exceeds max %d", n, okRT.Max)
		}
		v := StringVal(replaced)
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(v), nil
		}
		return v, nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown regex op %q", e.RegexOp)
	}
}


// --- Explicit-Unit Time & Duration Ops ---

func timeUnitNanos(u ir.TimeUnit) (int64, bool) {
	switch u {
	case ir.TimeNS:
		return 1, true
	case ir.TimeUS:
		return 1_000, true
	case ir.TimeMS:
		return 1_000_000, true
	case ir.TimeS:
		return 1_000_000_000, true
	default:
		return 0, false
	}
}

func convertTimeUnit(v int64, from, to ir.TimeUnit, sp ir.Span) (int64, error) {
	if from == to {
		return v, nil
	}
	fn, ok1 := timeUnitNanos(from)
	tn, ok2 := timeUnitNanos(to)
	if !ok1 || !ok2 {
		return 0, newErr(ErrTypeMismatch, sp, "invalid time unit conversion %q -> %q", from, to)
	}
	b := big.NewInt(v)
	if fn >= tn {
		factor := fn / tn
		res := new(big.Int).Mul(b, big.NewInt(factor))
		if !res.IsInt64() {
			return 0, newErr(ErrOverflow, sp, "time unit conversion %d %s -> %s overflows Int64", v, from, to)
		}
		return res.Int64(), nil
	}
	factor := tn / fn
	res := new(big.Int).Quo(b, big.NewInt(factor))
	return res.Int64(), nil
}

func (ev *evalSession) evalTimeOp(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("time_"+string(e.TimeOp), 1, e.Span); err != nil {
		return Value{}, err
	}
	ops, err := ev.collectDataOperands(env, e)
	if err != nil {
		return Value{}, err
	}
	checkedAdd64 := func(a, b int64) (int64, error) {
		res := new(big.Int).Add(big.NewInt(a), big.NewInt(b))
		if !res.IsInt64() {
			return 0, newErr(ErrOverflow, e.Span, "time arithmetic add overflow")
		}
		return res.Int64(), nil
	}
	checkedSub64 := func(a, b int64) (int64, error) {
		res := new(big.Int).Sub(big.NewInt(a), big.NewInt(b))
		if !res.IsInt64() {
			return 0, newErr(ErrOverflow, e.Span, "time arithmetic sub overflow")
		}
		return res.Int64(), nil
	}

	switch e.TimeOp {
	case ir.TimeUnixMillis:
		ms, err := convertTimeUnit(ops[0].IntVal, ops[0].TimeUnit, ir.TimeMS, e.Span)
		if err != nil {
			return Value{}, err
		}
		return Int64Val(ms), nil
	case ir.TimeFromUnixMS:
		var ms int64
		if ops[0].Kind == ValInt {
			ms = ops[0].IntVal
		} else {
			if ops[0].UintVal > math.MaxInt64 {
				return Value{}, newErr(ErrOverflow, e.Span, "time_from_unix_millis uint64 exceeds Int64")
			}
			ms = int64(ops[0].UintVal)
		}
		unit := e.TimeUnit
		if unit == "" && e.Type != nil {
			if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeTimestamp {
				unit = rt.Unit
			}
		}
		if unit == "" {
			unit = ir.TimeMS
		}
		converted, err := convertTimeUnit(ms, ir.TimeMS, unit, e.Span)
		if err != nil {
			return Value{}, err
		}
		return TimestampVal(converted, unit), nil
	case ir.TimeAdd:
		sum, err := checkedAdd64(ops[0].IntVal, ops[1].IntVal)
		if err != nil {
			return Value{}, err
		}
		return TimestampVal(sum, ops[0].TimeUnit), nil
	case ir.TimeSub:
		diff, err := checkedSub64(ops[0].IntVal, ops[1].IntVal)
		if err != nil {
			return Value{}, err
		}
		if ops[1].Kind == ValDuration {
			return TimestampVal(diff, ops[0].TimeUnit), nil
		}
		return DurationVal(diff, ops[0].TimeUnit), nil
	case ir.TimeDiff:
		diff, err := checkedSub64(ops[0].IntVal, ops[1].IntVal)
		if err != nil {
			return Value{}, err
		}
		return DurationVal(diff, ops[0].TimeUnit), nil
	case ir.TimeCompare:
		if ops[0].IntVal < ops[1].IntVal {
			return Int8Val(-1), nil
		}
		if ops[0].IntVal > ops[1].IntVal {
			return Int8Val(1), nil
		}
		return Int8Val(0), nil
	case ir.DurationAdd:
		sum, err := checkedAdd64(ops[0].IntVal, ops[1].IntVal)
		if err != nil {
			return Value{}, err
		}
		return DurationVal(sum, ops[0].TimeUnit), nil
	case ir.DurationSub:
		diff, err := checkedSub64(ops[0].IntVal, ops[1].IntVal)
		if err != nil {
			return Value{}, err
		}
		return DurationVal(diff, ops[0].TimeUnit), nil
	case ir.DurationMul:
		var rhs *big.Int
		if ops[1].Kind == ValInt {
			rhs = big.NewInt(ops[1].IntVal)
		} else {
			rhs = new(big.Int).SetUint64(ops[1].UintVal)
		}
		prod := new(big.Int).Mul(big.NewInt(ops[0].IntVal), rhs)
		if !prod.IsInt64() {
			return Value{}, newErr(ErrOverflow, e.Span, "duration_mul overflow")
		}
		return DurationVal(prod.Int64(), ops[0].TimeUnit), nil
	case ir.DurationDiv:
		if ops[1].Kind == ValDuration {
			if ops[1].IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, e.Span, "duration_div by zero duration")
			}
			q := new(big.Int).Quo(big.NewInt(ops[0].IntVal), big.NewInt(ops[1].IntVal))
			if !q.IsInt64() {
				return Value{}, newErr(ErrOverflow, e.Span, "duration_div overflow")
			}
			return Int64Val(q.Int64()), nil
		}
		var rhs *big.Int
		if ops[1].Kind == ValInt {
			if ops[1].IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, e.Span, "duration_div by zero")
			}
			rhs = big.NewInt(ops[1].IntVal)
		} else {
			if ops[1].UintVal == 0 {
				return Value{}, newErr(ErrDivByZero, e.Span, "duration_div by zero")
			}
			rhs = new(big.Int).SetUint64(ops[1].UintVal)
		}
		q := new(big.Int).Quo(big.NewInt(ops[0].IntVal), rhs)
		if !q.IsInt64() {
			return Value{}, newErr(ErrOverflow, e.Span, "duration_div overflow")
		}
		return DurationVal(q.Int64(), ops[0].TimeUnit), nil
	case ir.DurationToUnit:
		targetUnit := e.TimeUnit
		wantDuration := false
		if e.Type != nil {
			if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeDuration {
				wantDuration = true
				if targetUnit == "" {
					targetUnit = rt.Unit
				}
			}
		}
		if targetUnit == "" {
			targetUnit = ops[0].TimeUnit
		}
		converted, err := convertTimeUnit(ops[0].IntVal, ops[0].TimeUnit, targetUnit, e.Span)
		if err != nil {
			return Value{}, err
		}
		if wantDuration {
			return DurationVal(converted, targetUnit), nil
		}
		return Int64Val(converted), nil
	case ir.DurationFromUnit:
		var v int64
		if ops[0].Kind == ValInt {
			v = ops[0].IntVal
		} else {
			if ops[0].UintVal > math.MaxInt64 {
				return Value{}, newErr(ErrOverflow, e.Span, "duration_from_unit uint64 exceeds Int64")
			}
			v = int64(ops[0].UintVal)
		}
		unit := e.TimeUnit
		if unit == "" && e.Type != nil {
			if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeDuration {
				unit = rt.Unit
			}
		}
		return DurationVal(v, unit), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown time op %q", e.TimeOp)
	}
}
