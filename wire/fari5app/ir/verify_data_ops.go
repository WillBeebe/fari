package ir

import "regexp"

func (vs *verifyState) collectOperands(ctx *checkCtx, e *Expr, label string, includeValue bool) ([]*Expr, []*Type, bool) {
	var exprs []*Expr
	var types []*Type
	ok := true
	if e.Target != nil {
		exprs = append(exprs, e.Target)
		t := vs.checkExpr(ctx, e.Target)
		if t == nil {
			ok = false
		}
		types = append(types, t)
	}
	if includeValue && e.Value != nil {
		exprs = append(exprs, e.Value)
		t := vs.checkExpr(ctx, e.Value)
		if t == nil {
			ok = false
		}
		types = append(types, t)
	}
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s argument %d must not be nil", label, i))
			ok = false
			continue
		}
		exprs = append(exprs, a)
		t := vs.checkExpr(ctx, a)
		if t == nil {
			ok = false
		}
		types = append(types, t)
	}
	return exprs, types, ok
}

func (vs *verifyState) checkStringOpExpr(ctx *checkCtx, e *Expr) *Type {
	exprs, types, ok := vs.collectOperands(ctx, e, "string op "+string(e.StringOp), true)
	requireCount := func(want int) bool {
		if len(exprs) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "string op %s expects %d operand(s), got %d", e.StringOp, want, len(exprs)))
			return false
		}
		return ok
	}
	requireUtf8 := func(idx int) *Type {
		r := vs.resolveType(types[idx])
		if r == nil || r.Kind != TypeUtf8 {
			vs.addDiag(NewDiag(ErrType, exprs[idx].Span, "string op %s operand %d must be Utf8, got %s", e.StringOp, idx, types[idx]))
			return nil
		}
		return r
	}

	switch e.StringOp {
	case StrByteLen, StrScalarLen:
		if !requireCount(1) || requireUtf8(0) == nil {
			return nil
		}
		return TUInt64()
	case StrByteAt:
		if !requireCount(2) || requireUtf8(0) == nil {
			return nil
		}
		if !IsUInt(vs.resolveType(types[1])) {
			vs.addDiag(NewDiag(ErrType, exprs[1].Span, "string op byte_at index must be unsigned integer, got %s", types[1]))
			return nil
		}
		return TOption(TUInt8())
	case StrScalarAt:
		if !requireCount(2) || requireUtf8(0) == nil {
			return nil
		}
		if !IsUInt(vs.resolveType(types[1])) {
			vs.addDiag(NewDiag(ErrType, exprs[1].Span, "string op scalar_at index must be unsigned integer, got %s", types[1]))
			return nil
		}
		return TOption(TUInt32())
	case StrByteSlice, StrScalarSlice:
		if !requireCount(3) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil {
			return nil
		}
		if !IsUInt(vs.resolveType(types[1])) || !IsUInt(vs.resolveType(types[2])) {
			vs.addDiag(NewDiag(ErrType, e.Span, "string op %s indices must be unsigned integers, got (%s, %s)", e.StringOp, types[1], types[2]))
			return nil
		}
		var worstMax uint64
		if e.StringOp == StrByteSlice {
			var okSlice bool
			_, worstMax, okSlice = vs.provenSliceBounds(0, s.Max, exprs[1], exprs[2], e.Span, "string byte_slice")
			if !okSlice {
				return nil
			}
		} else {
			// Scalar indices measure Unicode scalar values (up to 4 UTF-8 bytes each).
			hasStart := exprs[1].Kind == ExprConst && exprs[1].ConstKind == ConstUInt
			hasEnd := exprs[2].Kind == ExprConst && exprs[2].ConstKind == ConstUInt
			if hasStart && hasEnd {
				if exprs[1].UintVal > exprs[2].UintVal {
					vs.addDiag(NewDiag(ErrBound, e.Span, "string scalar_slice constant range [%d:%d] is inverted", exprs[1].UintVal, exprs[2].UintVal))
					return nil
				}
				scalars := exprs[2].UintVal - exprs[1].UintVal
				if maxBytes, okMul := mulUint64Checked(scalars, 4); okMul && maxBytes < s.Max {
					worstMax = maxBytes
				} else {
					worstMax = s.Max
				}
			} else if hasEnd {
				if maxBytes, okMul := mulUint64Checked(exprs[2].UintVal, 4); okMul && maxBytes < s.Max {
					worstMax = maxBytes
				} else {
					worstMax = s.Max
				}
			} else {
				worstMax = s.Max
			}
		}
		defMax := worstMax
		if defMax == 0 {
			defMax = 1
		}
		def := TUtf8(0, defMax)
		return vs.checkBoundedOutput(e, def, worstMax, false,
			func(res *Type) bool { return res.Kind == TypeUtf8 },
			func(res *Type) bool { return res.Min == 0 },
			"string "+string(e.StringOp),
		)
	case StrTrim:
		if !requireCount(1) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil {
			return nil
		}
		return TUtf8(0, s.Max)
	case StrToBytes:
		if !requireCount(1) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil {
			return nil
		}
		return TBytes(s.Min, s.Max)
	case StrFromBytes:
		if !requireCount(1) {
			return nil
		}
		b := vs.resolveType(types[0])
		if b == nil || b.Kind != TypeBytes {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "string op from_bytes requires Bytes operand, got %s", types[0]))
			return nil
		}
		def := TResult(TUtf8(b.Min, b.Max), TUnit())
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil || res.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "string op from_bytes must return Result<Utf8,E>, got %s", e.Type))
			return nil
		}
		okT := vs.resolveType(res.Elem)
		if okT == nil || okT.Kind != TypeUtf8 || okT.Max == 0 || okT.Max < b.Min {
			vs.addDiag(NewDiag(ErrType, e.Span, "string op from_bytes ok type must be compatible Utf8, got %s", res.Elem))
			return nil
		}
		return e.Type
	case StrContains, StrStartsWith, StrEndsWith, StrEq:
		if !requireCount(2) || requireUtf8(0) == nil || requireUtf8(1) == nil {
			return nil
		}
		return TBool()
	case StrSplit:
		if !requireCount(2) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil || requireUtf8(1) == nil {
			return nil
		}
		worstMax, okMax := addUint64Checked(s.Max, 1)
		def := TSeq(TUtf8(0, s.Max), 0, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				if res.Kind != TypeSeq {
					return false
				}
				el := vs.resolveType(res.Elem)
				return el != nil && el.Kind == TypeUtf8 && el.Max > 0
			},
			func(res *Type) bool {
				el := vs.resolveType(res.Elem)
				return res.Min == 0 && el != nil && el.Min == 0 && el.Max >= s.Max
			},
			"string split",
		)
	case StrJoin:
		if !requireCount(2) {
			return nil
		}
		seqT := vs.resolveType(types[0])
		if seqT == nil || seqT.Kind != TypeSeq {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "string op join requires Seq<Utf8> first operand, got %s", types[0]))
			return nil
		}
		elT := vs.resolveType(seqT.Elem)
		if elT == nil || elT.Kind != TypeUtf8 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "string op join requires Seq<Utf8> elements, got %s", seqT.Elem))
			return nil
		}
		sep := requireUtf8(1)
		if sep == nil {
			return nil
		}
		var minOut, worstMax uint64
		overflow := false
		if seqT.Max > 0 {
			elemsBytes, ok1 := mulUint64Checked(seqT.Max, elT.Max)
			sepsBytes, ok2 := mulUint64Checked(seqT.Max-1, sep.Max)
			total, ok3 := addUint64Checked(elemsBytes, sepsBytes)
			if !ok1 || !ok2 || !ok3 {
				overflow = true
			} else {
				worstMax = total
			}
		}
		if seqT.Min > 0 {
			elemsMin, ok1 := mulUint64Checked(seqT.Min, elT.Min)
			sepsMin, ok2 := mulUint64Checked(seqT.Min-1, sep.Min)
			totalMin, ok3 := addUint64Checked(elemsMin, sepsMin)
			if !ok1 || !ok2 || !ok3 {
				overflow = true
			} else {
				minOut = totalMin
			}
		}
		defMax := worstMax
		if defMax == 0 {
			defMax = 1
		}
		def := TUtf8(minOut, defMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool { return res.Kind == TypeUtf8 },
			func(res *Type) bool { return res.Min <= minOut },
			"string join",
		)
	case StrConcat:
		if !requireCount(2) {
			return nil
		}
		a := requireUtf8(0)
		b := requireUtf8(1)
		if a == nil || b == nil {
			return nil
		}
		worstMax, okMax := addUint64Checked(a.Max, b.Max)
		minOut, okMin := addUint64Checked(a.Min, b.Min)
		overflow := !okMax || !okMin
		def := TUtf8(minOut, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool { return res.Kind == TypeUtf8 },
			func(res *Type) bool { return res.Min <= minOut },
			"string concat",
		)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown string op %q", e.StringOp))
		return nil
	}
}

func (vs *verifyState) checkBytesOpExpr(ctx *checkCtx, e *Expr) *Type {
	exprs, types, ok := vs.collectOperands(ctx, e, "bytes op "+string(e.BytesOp), true)
	requireCount := func(want int) bool {
		if len(exprs) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "bytes op %s expects %d operand(s), got %d", e.BytesOp, want, len(exprs)))
			return false
		}
		return ok
	}
	requireBytes := func(idx int) *Type {
		r := vs.resolveType(types[idx])
		if r == nil || r.Kind != TypeBytes {
			vs.addDiag(NewDiag(ErrType, exprs[idx].Span, "bytes op %s operand %d must be Bytes, got %s", e.BytesOp, idx, types[idx]))
			return nil
		}
		return r
	}

	switch e.BytesOp {
	case BytesLen:
		if !requireCount(1) || requireBytes(0) == nil {
			return nil
		}
		return TUInt64()
	case BytesAt:
		if !requireCount(2) || requireBytes(0) == nil {
			return nil
		}
		if !IsUInt(vs.resolveType(types[1])) {
			vs.addDiag(NewDiag(ErrType, exprs[1].Span, "bytes_at index must be unsigned integer, got %s", types[1]))
			return nil
		}
		return TOption(TUInt8())
	case BytesEq:
		if !requireCount(2) || requireBytes(0) == nil || requireBytes(1) == nil {
			return nil
		}
		return TBool()
	case BytesSlice:
		if !requireCount(3) {
			return nil
		}
		b := requireBytes(0)
		if b == nil {
			return nil
		}
		if !IsUInt(vs.resolveType(types[1])) || !IsUInt(vs.resolveType(types[2])) {
			vs.addDiag(NewDiag(ErrType, e.Span, "bytes_slice indices must be unsigned integers, got (%s, %s)", types[1], types[2]))
			return nil
		}
		provenMin, worstMax, okSlice := vs.provenSliceBounds(b.Min, b.Max, exprs[1], exprs[2], e.Span, "bytes_slice")
		if !okSlice {
			return nil
		}
		defMax := worstMax
		if defMax == 0 {
			defMax = 1
		}
		def := TBytes(provenMin, defMax)
		return vs.checkBoundedOutput(e, def, worstMax, false,
			func(res *Type) bool { return res.Kind == TypeBytes },
			func(res *Type) bool { return res.Min <= provenMin },
			"bytes_slice",
		)
	case BytesConcat:
		if !requireCount(2) {
			return nil
		}
		a := requireBytes(0)
		b := requireBytes(1)
		if a == nil || b == nil {
			return nil
		}
		worstMax, okMax := addUint64Checked(a.Max, b.Max)
		minOut, okMin := addUint64Checked(a.Min, b.Min)
		overflow := !okMax || !okMin
		def := TBytes(minOut, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool { return res.Kind == TypeBytes },
			func(res *Type) bool { return res.Min <= minOut },
			"bytes_concat",
		)
	case BytesHexEncode:
		if !requireCount(1) {
			return nil
		}
		b := requireBytes(0)
		if b == nil {
			return nil
		}
		worstMax, okMax := mulUint64Checked(b.Max, 2)
		minOut, okMin := mulUint64Checked(b.Min, 2)
		overflow := !okMax || !okMin
		def := TUtf8(minOut, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool { return res.Kind == TypeUtf8 },
			func(res *Type) bool { return res.Min <= minOut },
			"bytes_hex_encode",
		)
	case BytesHexDecode:
		if !requireCount(1) {
			return nil
		}
		s := vs.resolveType(types[0])
		if s == nil || s.Kind != TypeUtf8 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "bytes_hex_decode requires Utf8 operand, got %s", types[0]))
			return nil
		}
		maxB := s.Max / 2
		if maxB == 0 {
			maxB = 1
		}
		def := TResult(TBytes(0, maxB), TUnit())
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil || res.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "bytes_hex_decode must return Result<Bytes,E>, got %s", e.Type))
			return nil
		}
		okT := vs.resolveType(res.Elem)
		if okT == nil || okT.Kind != TypeBytes || okT.Max == 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "bytes_hex_decode ok type must be Bytes, got %s", res.Elem))
			return nil
		}
		return e.Type
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown bytes op %q", e.BytesOp))
		return nil
	}
}

func (vs *verifyState) checkRegexOpExpr(ctx *checkCtx, e *Expr) *Type {
	var compiled *regexp.Regexp
	if e.Pattern == "" {
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "bounded regex operation requires non-empty pattern"))
	} else if re, err := regexp.Compile(e.Pattern); err != nil {
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "invalid regex pattern %q: %v", e.Pattern, err))
	} else {
		compiled = re
	}
	if e.MaxInputBytes == 0 || e.MaxSteps == 0 {
		vs.addDiag(NewDiag(ErrBound, e.Span, "regex operation requires positive MaxInputBytes and MaxSteps bounds"))
	} else if e.MaxSteps > vs.prog.Profile.MaxLoopSteps {
		vs.addDiag(NewDiag(ErrBound, e.Span, "regex MaxSteps (%d) exceeds profile ceiling (%d)", e.MaxSteps, vs.prog.Profile.MaxLoopSteps))
	}
	vs.trackSteps(e.MaxSteps)

	exprs, types, ok := vs.collectOperands(ctx, e, "regex op "+string(e.RegexOp), true)
	requireCount := func(want int) bool {
		if len(exprs) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "regex op %s expects %d operand(s), got %d", e.RegexOp, want, len(exprs)))
			return false
		}
		return ok
	}
	requireUtf8 := func(idx int) *Type {
		r := vs.resolveType(types[idx])
		if r == nil || r.Kind != TypeUtf8 {
			vs.addDiag(NewDiag(ErrType, exprs[idx].Span, "regex op %s operand %d must be Utf8, got %s", e.RegexOp, idx, types[idx]))
			return nil
		}
		return r
	}

	switch e.RegexOp {
	case RegexMatch:
		if !requireCount(1) || requireUtf8(0) == nil {
			return nil
		}
		return TBool()
	case RegexFind:
		if !requireCount(1) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil {
			return nil
		}
		def := TOption(TUtf8(0, s.Max))
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil {
			return nil
		}
		if res.Kind == TypeResult {
			opt := vs.resolveType(res.Elem)
			if opt != nil && opt.Kind == TypeOption {
				el := vs.resolveType(opt.Elem)
				if el != nil && el.Kind == TypeUtf8 && el.Max > 0 {
					return e.Type
				}
			}
			vs.addDiag(NewDiag(ErrType, e.Span, "regex_find result must wrap Option<Utf8>, got %s", e.Type))
			return nil
		}
		if res.Kind != TypeOption {
			vs.addDiag(NewDiag(ErrType, e.Span, "regex_find must return Option<Utf8>, got %s", e.Type))
			return nil
		}
		el := vs.resolveType(res.Elem)
		if el == nil || el.Kind != TypeUtf8 || el.Max == 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "regex_find option element must be Utf8, got %s", res.Elem))
			return nil
		}
		if el.Min != 0 || el.Max < s.Max {
			vs.addDiag(NewDiag(ErrBound, e.Span, "regex_find plain Option<Utf8> max %d is narrower than input max %d; widen or wrap in Result", el.Max, s.Max))
			return nil
		}
		return e.Type
	case RegexCapture:
		if !requireCount(1) {
			return nil
		}
		s := requireUtf8(0)
		if s == nil {
			return nil
		}
		groups := uint64(1)
		if compiled != nil {
			groups = uint64(compiled.NumSubexp() + 1)
		}
		def := TOption(TSeq(TUtf8(0, s.Max), 0, groups))
		if e.Type == nil {
			return def
		}
		checkCaptureSeq := func(t *Type, enforcePlainBounds bool) (shapeOK bool, boundsOK bool) {
			rs := vs.resolveType(t)
			if rs == nil || rs.Kind != TypeSeq || rs.Max == 0 {
				return false, false
			}
			el := vs.resolveType(rs.Elem)
			if el == nil {
				return false, false
			}
			var utfT *Type
			if el.Kind == TypeUtf8 && el.Max > 0 {
				utfT = el
			} else if el.Kind == TypeOption {
				inner := vs.resolveType(el.Elem)
				if inner != nil && inner.Kind == TypeUtf8 && inner.Max > 0 {
					utfT = inner
				}
			}
			if utfT == nil {
				return false, false
			}
			if !enforcePlainBounds {
				return true, true
			}
			return true, rs.Min == 0 && rs.Max >= groups && utfT.Min == 0 && utfT.Max >= s.Max
		}
		res := vs.resolveType(e.Type)
		if res == nil {
			return nil
		}
		if res.Kind == TypeResult {
			inner := vs.resolveType(res.Elem)
			if inner != nil {
				if sh, _ := checkCaptureSeq(inner, false); sh {
					return e.Type
				}
				if inner.Kind == TypeOption {
					if sh, _ := checkCaptureSeq(inner.Elem, false); sh {
						return e.Type
					}
				}
			}
			vs.addDiag(NewDiag(ErrType, e.Span, "regex_capture result must wrap Option<Seq<Utf8>> or Seq<Utf8>, got %s", e.Type))
			return nil
		}
		targetSeq := res
		if res.Kind == TypeOption {
			targetSeq = vs.resolveType(res.Elem)
		}
		if sh, bk := checkCaptureSeq(targetSeq, true); sh {
			if !bk {
				vs.addDiag(NewDiag(ErrBound, e.Span, "regex_capture plain output bounds are narrower than (%d groups, %d bytes); widen or wrap in Result", groups, s.Max))
				return nil
			}
			return e.Type
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "regex_capture return type must be Option<Seq<Utf8>> or Seq<Utf8>, got %s", e.Type))
		return nil
	case RegexReplace:
		if !requireCount(2) {
			return nil
		}
		s := requireUtf8(0)
		r := requireUtf8(1)
		if s == nil || r == nil {
			return nil
		}
		p1, ok1 := addUint64Checked(s.Max, 1)
		m1, ok2 := mulUint64Checked(p1, r.Max)
		worstMax, ok3 := addUint64Checked(m1, s.Max)
		overflow := !ok1 || !ok2 || !ok3
		def := TUtf8(0, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool { return res.Kind == TypeUtf8 },
			func(res *Type) bool { return res.Min == 0 },
			"regex_replace",
		)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown regex op %q", e.RegexOp))
		return nil
	}
}

func (vs *verifyState) checkJsonOpExpr(ctx *checkCtx, e *Expr) *Type {
	exprs, types, ok := vs.collectOperands(ctx, e, "json op "+string(e.JsonOp), true)
	switch e.JsonOp {
	case JsonEncode:
		if len(exprs) != 1 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_encode expects 1 operand, got %d", len(exprs)))
			return nil
		}
		if !ok {
			return nil
		}
		if serOK, reason := IsSerializable(vs.prog, types[0]); !serOK {
			vs.addDiag(NewDiag(ErrSerializable, exprs[0].Span, "json_encode operand is not serializable: %s", reason))
			return nil
		}
		if bad, reason := ContainsMillion8Type(vs.prog, types[0]); bad {
			vs.addDiag(NewDiag(ErrSerializable, exprs[0].Span, "json_encode rejected: %s", reason))
			return nil
		}
		def := TResult(TUtf8(0, 4096), TUnit())
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil || res.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_encode must return Result<Utf8|Bytes,E> for bounded output capacity, got %s", e.Type))
			return nil
		}
		okT := vs.resolveType(res.Elem)
		if okT == nil || (okT.Kind != TypeUtf8 && okT.Kind != TypeBytes) || okT.Max == 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_encode result ok type must be bounded Utf8 or Bytes, got %s", res.Elem))
			return nil
		}
		if e.Capacity > 0 && e.Capacity > okT.Max {
			vs.addDiag(NewDiag(ErrBound, e.Span, "json_encode capacity %d exceeds result type max %d", e.Capacity, okT.Max))
			return nil
		}
		return e.Type
	case JsonDecode:
		if len(exprs) != 1 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_decode expects 1 operand, got %d", len(exprs)))
			return nil
		}
		if !ok {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || (r0.Kind != TypeUtf8 && r0.Kind != TypeBytes && r0.Kind != TypeJsonValue) {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "json_decode requires Utf8, Bytes, or JsonValue operand, got %s", types[0]))
			return nil
		}
		if e.Type == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_decode requires explicit Result<T,E> type annotation"))
			return nil
		}
		res := vs.resolveType(e.Type)
		if res == nil || res.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_decode must return Result<T,E>, got %s", e.Type))
			return nil
		}
		if rOk := vs.resolveType(res.Elem); rOk != nil && rOk.Kind == TypeNever {
			vs.addDiag(NewDiag(ErrType, e.Span, "json_decode target type cannot be Never"))
			return nil
		}
		if serOK, reason := IsSerializable(vs.prog, res.Elem); !serOK {
			vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_decode target type is not serializable: %s", reason))
			return nil
		}
		if bad, reason := ContainsMillion8Type(vs.prog, res.Elem); bad {
			vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_decode rejected: %s", reason))
			return nil
		}
		return e.Type
	case JsonPresenceOf, JsonGetField:
		wantOps := 2
		if e.Field != "" {
			wantOps = 1
		}
		if len(exprs) != wantOps {
			vs.addDiag(NewDiag(ErrType, e.Span, "json op %s requires target JsonValue and field name", e.JsonOp))
			return nil
		}
		if !ok {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeJsonValue {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "json op %s requires JsonValue target, got %s", e.JsonOp, types[0]))
			return nil
		}
		if wantOps == 2 {
			r1 := vs.resolveType(types[1])
			if r1 == nil || r1.Kind != TypeUtf8 {
				vs.addDiag(NewDiag(ErrType, exprs[1].Span, "json op %s field name must be Utf8, got %s", e.JsonOp, types[1]))
				return nil
			}
		}
		def := TJsonPresence(TJsonValue(r0.MaxDepth, r0.Max))
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil {
			return nil
		}
		if e.JsonOp == JsonPresenceOf {
			if res.Kind != TypeJsonPresence {
				vs.addDiag(NewDiag(ErrType, e.Span, "json_presence_of must return JsonPresence<T>, got %s", e.Type))
				return nil
			}
			if res.Elem != nil {
				if serOK, reason := IsSerializable(vs.prog, res.Elem); !serOK {
					vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_presence_of element type is not serializable: %s", reason))
					return nil
				}
				if bad, reason := ContainsMillion8Type(vs.prog, res.Elem); bad {
					vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_presence_of rejected: %s", reason))
					return nil
				}
			}
			return e.Type
		}
		// JsonGetField may return JsonPresence<T>, Option<T>, or JsonValue (with serializable T).
		if res.Kind == TypeJsonValue || res.Kind == TypeJsonPresence || res.Kind == TypeOption {
			if res.Elem != nil {
				if serOK, reason := IsSerializable(vs.prog, res.Elem); !serOK {
					vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_get_field element type is not serializable: %s", reason))
					return nil
				}
				if bad, reason := ContainsMillion8Type(vs.prog, res.Elem); bad {
					vs.addDiag(NewDiag(ErrSerializable, e.Span, "json_get_field rejected: %s", reason))
					return nil
				}
			}
			return e.Type
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "json_get_field must return JsonPresence<T>, Option<T>, or JsonValue, got %s", e.Type))
		return nil
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown json op %q", e.JsonOp))
		return nil
	}
}

func (vs *verifyState) checkTimeOpExpr(ctx *checkCtx, e *Expr) *Type {
	exprs, types, ok := vs.collectOperands(ctx, e, "time op "+string(e.TimeOp), true)
	requireCount := func(want int) bool {
		if len(exprs) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "time op %s expects %d operand(s), got %d", e.TimeOp, want, len(exprs)))
			return false
		}
		return ok
	}

	switch e.TimeOp {
	case TimeUnixMillis:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeTimestamp {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "time_unix_millis requires Timestamp operand, got %s", types[0]))
			return nil
		}
		return TInt64()
	case TimeFromUnixMS:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || !IsInt(r0) {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "time_from_unix_millis requires integer operand, got %s", types[0]))
			return nil
		}
		unit := e.TimeUnit
		if unit != "" && !unit.Valid() {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "time_from_unix_millis invalid TimeUnit %q", unit))
			return nil
		}
		if e.Type != nil {
			if rt := vs.resolveType(e.Type); rt != nil && rt.Kind == TypeTimestamp {
				if unit != "" && rt.Unit != unit {
					vs.addDiag(NewDiag(ErrUnit, e.Span, "time_from_unix_millis unit %q mismatches type unit %q", unit, rt.Unit))
					return nil
				}
				if unit == "" && rt.Unit.Valid() {
					unit = rt.Unit
				}
			}
		}
		if unit == "" {
			unit = TimeMS
		}
		return TTimestamp(unit)
	case TimeAdd:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeTimestamp || r1.Kind != TypeDuration {
			vs.addDiag(NewDiag(ErrType, e.Span, "time_add expects (Timestamp, Duration), got (%s, %s)", types[0], types[1]))
			return nil
		}
		if r0.Unit != r1.Unit {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "time_add unit mismatch: Timestamp<%s> vs Duration<%s>", r0.Unit, r1.Unit))
			return nil
		}
		return TTimestamp(r0.Unit)
	case TimeSub:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeTimestamp || (r1.Kind != TypeTimestamp && r1.Kind != TypeDuration) {
			vs.addDiag(NewDiag(ErrType, e.Span, "time_sub expects (Timestamp, Timestamp|Duration), got (%s, %s)", types[0], types[1]))
			return nil
		}
		if r0.Unit != r1.Unit {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "time_sub unit mismatch: %s vs %s", r0.Unit, r1.Unit))
			return nil
		}
		if r1.Kind == TypeDuration {
			return TTimestamp(r0.Unit)
		}
		return TDuration(r0.Unit)
	case TimeDiff:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeTimestamp || r1.Kind != TypeTimestamp {
			vs.addDiag(NewDiag(ErrType, e.Span, "time_diff expects (Timestamp, Timestamp), got (%s, %s)", types[0], types[1]))
			return nil
		}
		if r0.Unit != r1.Unit {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "time_diff unit mismatch: %s vs %s", r0.Unit, r1.Unit))
			return nil
		}
		return TDuration(r0.Unit)
	case TimeCompare:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != r1.Kind || (r0.Kind != TypeTimestamp && r0.Kind != TypeDuration) {
			vs.addDiag(NewDiag(ErrType, e.Span, "time_compare expects matching Timestamp or Duration operands, got (%s, %s)", types[0], types[1]))
			return nil
		}
		if r0.Unit != r1.Unit {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "time_compare unit mismatch: %s vs %s", r0.Unit, r1.Unit))
			return nil
		}
		return TInt8()
	case DurationAdd, DurationSub:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeDuration || r1.Kind != TypeDuration {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s expects (Duration, Duration), got (%s, %s)", e.TimeOp, types[0], types[1]))
			return nil
		}
		if r0.Unit != r1.Unit {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "%s unit mismatch: Duration<%s> vs Duration<%s>", e.TimeOp, r0.Unit, r1.Unit))
			return nil
		}
		return TDuration(r0.Unit)
	case DurationMul:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeDuration || !IsInt(r1) {
			vs.addDiag(NewDiag(ErrType, e.Span, "duration_mul expects (Duration, Int), got (%s, %s)", types[0], types[1]))
			return nil
		}
		return TDuration(r0.Unit)
	case DurationDiv:
		if !requireCount(2) {
			return nil
		}
		r0, r1 := vs.resolveType(types[0]), vs.resolveType(types[1])
		if r0 == nil || r1 == nil || r0.Kind != TypeDuration {
			vs.addDiag(NewDiag(ErrType, e.Span, "duration_div expects Duration first operand, got %s", types[0]))
			return nil
		}
		if IsInt(r1) {
			if exprs[1].Kind == ExprConst && ((exprs[1].ConstKind == ConstInt && exprs[1].IntVal == 0) || (exprs[1].ConstKind == ConstUInt && exprs[1].UintVal == 0)) {
				vs.addDiag(NewDiag(ErrBound, exprs[1].Span, "constant division by zero in duration_div"))
			}
			return TDuration(r0.Unit)
		}
		if r1.Kind == TypeDuration {
			if r0.Unit != r1.Unit {
				vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_div unit mismatch: Duration<%s> vs Duration<%s>", r0.Unit, r1.Unit))
				return nil
			}
			if exprs[1].Kind == ExprConst && exprs[1].ConstKind == ConstDuration && exprs[1].IntVal == 0 {
				vs.addDiag(NewDiag(ErrBound, exprs[1].Span, "constant division by zero in duration_div"))
			}
			return TInt64()
		}
		vs.addDiag(NewDiag(ErrType, exprs[1].Span, "duration_div divisor must be integer or Duration, got %s", types[1]))
		return nil
	case DurationToUnit:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeDuration {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "duration_to_unit requires Duration operand, got %s", types[0]))
			return nil
		}
		if e.TimeUnit != "" && !e.TimeUnit.Valid() {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_to_unit invalid target TimeUnit %q", e.TimeUnit))
			return nil
		}
		if e.Type != nil {
			rt := vs.resolveType(e.Type)
			if rt != nil && rt.Kind == TypeDuration {
				if !rt.Unit.Valid() {
					vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_to_unit target Duration has invalid unit %q", rt.Unit))
					return nil
				}
				if e.TimeUnit != "" && e.TimeUnit != rt.Unit {
					vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_to_unit target unit %q mismatches type unit %q", e.TimeUnit, rt.Unit))
					return nil
				}
				return TDuration(rt.Unit)
			}
		}
		if !e.TimeUnit.Valid() {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_to_unit requires explicit target TimeUnit (ns|us|ms|s) when returning Int64"))
			return nil
		}
		return TInt64()
	case DurationFromUnit:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || !IsInt(r0) {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "duration_from_unit requires integer operand, got %s", types[0]))
			return nil
		}
		unit := e.TimeUnit
		if unit == "" && e.Type != nil {
			if rt := vs.resolveType(e.Type); rt != nil && rt.Kind == TypeDuration {
				unit = rt.Unit
			}
		}
		if !unit.Valid() {
			vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_from_unit requires valid TimeUnit (ns|us|ms|s), got %q", unit))
			return nil
		}
		if e.Type != nil {
			if rt := vs.resolveType(e.Type); rt != nil && rt.Kind == TypeDuration && e.TimeUnit != "" && rt.Unit != e.TimeUnit {
				vs.addDiag(NewDiag(ErrUnit, e.Span, "duration_from_unit unit %q mismatches type unit %q", e.TimeUnit, rt.Unit))
				return nil
			}
		}
		return TDuration(unit)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown time op %q", e.TimeOp))
		return nil
	}
}

func (vs *verifyState) checkCallExpr(ctx *checkCtx, e *Expr) *Type {
	argTypes := make([]*Type, len(e.Args))
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "call to %q argument %d must not be nil", e.Name, i))
			continue
		}
		argTypes[i] = vs.checkExpr(ctx, a)
	}
	callee := vs.prog.LookupFunc(e.Name)
	if callee == nil {
		vs.addDiag(NewDiag(ErrScope, e.Span, "call to undeclared function %q", e.Name))
		return nil
	}
	if ctx.fn != nil {
		vs.callGraph[ctx.fn.Name] = append(vs.callGraph[ctx.fn.Name], callee.Name)
		if !callee.Effects.SubsetOf(ctx.fn.Effects) {
			vs.addDiag(NewDiag(ErrEffect, e.Span, "function %s (%s) cannot call %s requiring effects %s",
				ctx.fn.Name, ctx.fn.Effects.String(), callee.Name, callee.Effects.String()))
		}
	}
	if len(e.Args) != len(callee.Params) {
		vs.addDiag(NewDiag(ErrType, e.Span, "call to %s expected %d args, got %d", callee.Name, len(callee.Params), len(e.Args)))
	} else {
		for i, a := range e.Args {
			at := argTypes[i]
			if a != nil && (callee.Params[i].Type == nil || (at != nil && !vs.exprFitsType(a, at, callee.Params[i].Type))) {
				expStr := "<nil>"
				if callee.Params[i].Type != nil {
					expStr = callee.Params[i].Type.String()
				}
				infStr := "<nil>"
				if at != nil {
					infStr = at.String()
				}
				vs.addDiag(NewDiag(ErrType, a.Span, "argument %d (%s) to %s type mismatch", i, callee.Params[i].Name, callee.Name).
					WithExpectedInferred(expStr, infStr))
			}
		}
	}
	return callee.Return
}

func (vs *verifyState) checkMakeClosureExpr(ctx *checkCtx, e *Expr) *Type {
	vs.closures++
	if e.ClosureTag == "" {
		vs.addDiag(NewDiag(ErrEscape, e.Span, "closure must be defunctionalized with an explicit non-empty ClosureTag"))
	}

	var annotClosure *Type
	if e.Type != nil {
		rct := vs.resolveType(e.Type)
		if rct == nil || rct.Kind != TypeClosure {
			vs.addDiag(NewDiag(ErrType, e.Span, "make_closure requires Closure type annotation, got %s", e.Type))
		} else {
			annotClosure = rct
			if rct.Once != e.Once {
				vs.addDiag(NewDiag(ErrType, e.Span, "make_closure Once=%v mismatches Closure type Once=%v", e.Once, rct.Once))
			}
			if rct.ClosureTag != "" && e.ClosureTag != "" && rct.ClosureTag != e.ClosureTag {
				vs.addDiag(NewDiag(ErrType, e.Span, "make_closure tag %q mismatches Closure type tag %q", e.ClosureTag, rct.ClosureTag))
			}
		}
	}

	seenCaps := make(map[string]bool, len(e.Captures))
	capTypes := make([]*Type, len(e.Captures))
	for i, c := range e.Captures {
		if c.Name == "" || seenCaps[c.Name] {
			vs.addDiag(NewDiag(ErrKind, c.Span, "invalid or duplicate capture %q in closure %s", c.Name, e.ClosureTag))
		}
		seenCaps[c.Name] = true
		if c.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "closure %s capture %q requires non-nil value", e.ClosureTag, c.Name))
			continue
		}
		ct := vs.checkExpr(ctx, c.Value)
		effT := ct
		if c.Type != nil {
			vs.checkType(c.Type, c.Span, "closure."+e.ClosureTag+".capture."+c.Name, map[string]bool{})
			if ct != nil && !vs.exprFitsType(c.Value, ct, c.Type) {
				vs.addDiag(NewDiag(ErrType, c.Span, "closure %s capture %q type mismatch", e.ClosureTag, c.Name).
					WithExpectedInferred(c.Type.String(), ct.String()))
			}
			effT = c.Type
		}
		capTypes[i] = effT
		if effT != nil {
			if vs.containsHostHandle(effT) {
				vs.addDiag(NewDiag(ErrEscape, c.Span, "closure %s cannot capture host handle %q", e.ClosureTag, c.Name))
			}
			if !e.Once && vs.typeDiscipline(effT) != UseReusable {
				vs.addDiag(NewDiag(ErrUse, c.Span, "reusable closure %s cannot capture %s value %q", e.ClosureTag, vs.typeDiscipline(effT), c.Name))
			}
		}
	}

	seenParams := make(map[string]bool, len(e.Params))
	paramTypes := make([]*Type, len(e.Params))
	for i, p := range e.Params {
		if p.Name == "" || seenParams[p.Name] {
			vs.addDiag(NewDiag(ErrKind, p.Span, "invalid or duplicate param %q in closure %s", p.Name, e.ClosureTag))
		}
		seenParams[p.Name] = true
		vs.checkType(p.Type, p.Span, "closure."+e.ClosureTag+".param."+p.Name, map[string]bool{})
		paramTypes[i] = p.Type
	}
	if annotClosure != nil {
		if len(e.Params) != len(annotClosure.Params) {
			vs.addDiag(NewDiag(ErrType, e.Span, "closure %s declares %d params, but type expects %d", e.ClosureTag, len(e.Params), len(annotClosure.Params)))
		} else {
			for i, pt := range paramTypes {
				if pt != nil && annotClosure.Params[i] != nil && !vs.typesMatch(pt, annotClosure.Params[i]) {
					vs.addDiag(NewDiag(ErrType, e.Params[i].Span, "closure %s param %d (%s) type mismatch", e.ClosureTag, i, e.Params[i].Name).
						WithExpectedInferred(annotClosure.Params[i].String(), pt.String()))
				}
			}
		}
	}

	if e.Body == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "closure %s requires non-nil Body", e.ClosureTag))
		return nil
	}

	var clEffects EffectRow
	var clRet *Type
	if annotClosure != nil {
		clEffects = annotClosure.Effects
		clRet = annotClosure.Return
	}
	clCtx := &checkCtx{
		fn: &FuncDecl{
			Name:    "closure:" + e.ClosureTag,
			Effects: clEffects,
			Return:  clRet,
		},
		vars:        make(map[string]*varBinding, len(e.Captures)+len(e.Params)),
		labels:      make(map[string]bool),
		labelFrames: make(map[string]*repeatFrame),
	}
	for i, c := range e.Captures {
		ct := capTypes[i]
		clCtx.vars[c.Name] = &varBinding{
			id:   vs.allocBindID(),
			typ:  ct,
			use:  vs.typeDiscipline(ct),
			span: c.Span,
		}
	}
	for _, p := range e.Params {
		clCtx.vars[p.Name] = &varBinding{
			id:   vs.allocBindID(),
			typ:  p.Type,
			use:  vs.typeDiscipline(p.Type),
			span: p.Span,
		}
	}
	bodyT := vs.checkExpr(clCtx, e.Body)
	vs.checkUnconsumedLocalLinear(nil, clCtx)

	if annotClosure != nil {
		if bodyT != nil && annotClosure.Return != nil && !vs.exprFitsType(e.Body, bodyT, annotClosure.Return) {
			vs.addDiag(NewDiag(ErrType, e.Body.Span, "closure %s body return type mismatch", e.ClosureTag).
				WithExpectedInferred(annotClosure.Return.String(), bodyT.String()))
		}
		return e.Type
	}
	if e.Type != nil {
		return nil
	}
	if bodyT == nil {
		return nil
	}
	return TClosure(e.ClosureTag, paramTypes, bodyT, nil, 0, e.Once)
}

func (vs *verifyState) checkCallClosureExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Target == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "call_closure requires non-nil closure target"))
		for i, a := range e.Args {
			if a == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "call_closure argument %d must not be nil", i))
				continue
			}
			vs.checkExpr(ctx, a)
		}
		return nil
	}
	ct := vs.checkExpr(ctx, e.Target)
	argTypes := make([]*Type, len(e.Args))
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "call_closure argument %d must not be nil", i))
			continue
		}
		argTypes[i] = vs.checkExpr(ctx, a)
	}
	rct := vs.resolveType(ct)
	if rct == nil || rct.Kind != TypeClosure {
		vs.addDiag(NewDiag(ErrType, e.Span, "call_closure target must be Closure, got %s", ct))
		return nil
	}
	if len(e.Args) != len(rct.Params) {
		vs.addDiag(NewDiag(ErrType, e.Span, "call_closure expected %d args, got %d", len(rct.Params), len(e.Args)))
	} else {
		for i, a := range e.Args {
			at := argTypes[i]
			if a != nil && (rct.Params[i] == nil || (at != nil && !vs.exprFitsType(a, at, rct.Params[i]))) {
				expStr := "<nil>"
				if rct.Params[i] != nil {
					expStr = rct.Params[i].String()
				}
				infStr := "<nil>"
				if at != nil {
					infStr = at.String()
				}
				vs.addDiag(NewDiag(ErrType, a.Span, "call_closure argument %d type mismatch", i).
					WithExpectedInferred(expStr, infStr))
			}
		}
	}
	if ctx.fn != nil && !rct.Effects.SubsetOf(ctx.fn.Effects) {
		vs.addDiag(NewDiag(ErrEffect, e.Span, "closure call requires effects %s not allowed in %s (%s)",
			rct.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
	}
	return rct.Return
}
