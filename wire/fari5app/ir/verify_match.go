package ir

import "fmt"

func (vs *verifyState) checkMatchExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Target != nil && e.Value != nil {
		vs.checkExpr(ctx.clone(), e.Value)
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "match expression cannot specify both Target and Value scrutinees"))
	}
	scrut := e.Target
	if scrut == nil {
		scrut = e.Value
	}
	return vs.checkMatchCommon(ctx, scrut, e.Arms, e.Span, true)
}

func constPatKey(e *Expr) (string, bool) {
	if e == nil || e.Kind != ExprConst {
		return "", false
	}
	switch e.ConstKind {
	case ConstUnit:
		return "unit", true
	case ConstBool:
		return fmt.Sprintf("bool:%v", e.BoolVal), true
	case ConstInt:
		return fmt.Sprintf("int:%d", e.IntVal), true
	case ConstUInt:
		return fmt.Sprintf("uint:%d", e.UintVal), true
	case ConstString:
		return "str:" + e.StrVal, true
	case ConstMillion8:
		if len(e.Million8IDs) == 8 {
			return fmt.Sprintf("million8:%06d,%06d,%06d,%06d,%06d,%06d,%06d,%06d",
				e.Million8IDs[0], e.Million8IDs[1], e.Million8IDs[2], e.Million8IDs[3],
				e.Million8IDs[4], e.Million8IDs[5], e.Million8IDs[6], e.Million8IDs[7]), true
		}
		return "", false
	default:
		return "", false
	}
}

func (vs *verifyState) checkMatchCommon(ctx *checkCtx, scrut *Expr, arms []MatchArm, sp Span, needValue bool) *Type {
	if scrut == nil {
		vs.addDiag(NewDiag(ErrType, sp, "match expression requires non-nil scrutinee"))
		return nil
	}
	scrutT := vs.checkExpr(ctx, scrut)
	if len(arms) == 0 {
		vs.addDiag(NewDiag(ErrCover, sp, "match expression must have at least one arm"))
		return nil
	}
	var retT *Type
	hasCatchAll := false
	hasGuard := false
	coveredVariants := make(map[string]bool)
	coveredBool := map[bool]bool{}
	coveredConsts := make(map[string]bool)
	coveredOpt := map[string]bool{}
	coveredRes := map[string]bool{}
	coveredJson := map[JsonKind]bool{}
	coveredJsonValue := false

	rScrut := vs.resolveType(scrutT)
	armConsume := newArmConsumeState()

	for i, arm := range arms {
		if hasCatchAll {
			vs.addDiag(NewDiag(ErrShadow, arm.Span, "unreachable match arm %d shadowed by earlier catch-all", i))
		}
		if arm.Pattern == nil || arm.Body == nil {
			vs.addDiag(NewDiag(ErrType, sp, "match arm %d requires non-nil Pattern and Body", i))
			continue
		}
		armCtx := ctx.clone()
		vs.bindPattern(armCtx, arm.Pattern, rScrut)

		if arm.Guard != nil {
			hasGuard = true
			guardCtx := armCtx.clone()
			if vs.nextBindID > guardCtx.guardMaxID {
				guardCtx.guardMaxID = vs.nextBindID
			}
			gt := vs.checkExpr(guardCtx, arm.Guard)
			vs.checkUnconsumedLocalLinear(armCtx, guardCtx)
			if rgt := vs.resolveType(gt); gt != nil && (rgt == nil || rgt.Kind != TypeBool) {
				vs.addDiag(NewDiag(ErrType, arm.Guard.Span, "match guard must be Bool, got %s", gt))
			}
			if guardCtx.diverged {
				armCtx.diverged = true
			}
		} else {
			nested := hasNestedConstraints(arm.Pattern)
			switch arm.Pattern.Kind {
			case PatWildcard, PatVar:
				hasCatchAll = true
			case PatConst:
				if arm.Pattern.Const != nil {
					if arm.Pattern.Const.ConstKind == ConstBool {
						if coveredBool[arm.Pattern.Const.BoolVal] {
							vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate Bool match arm for %v", arm.Pattern.Const.BoolVal))
						}
						coveredBool[arm.Pattern.Const.BoolVal] = true
					} else if k, ok := constPatKey(arm.Pattern.Const); ok {
						if coveredConsts[k] {
							vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate constant match arm %s", k))
						}
						coveredConsts[k] = true
					}
				}
			case PatSome:
				if !nested {
					if coveredOpt["some"] {
						vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded Some match arm"))
					}
					coveredOpt["some"] = true
				}
			case PatNone:
				if coveredOpt["none"] {
					vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded None match arm"))
				}
				coveredOpt["none"] = true
			case PatOk:
				if !nested {
					if coveredRes["ok"] {
						vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded Ok match arm"))
					}
					coveredRes["ok"] = true
				}
			case PatErr:
				if !nested {
					if coveredRes["err"] {
						vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded Err match arm"))
					}
					coveredRes["err"] = true
				}
			case PatChoice:
				if !nested {
					if coveredVariants[arm.Pattern.Name] {
						vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded match arm for variant %q", arm.Pattern.Name))
					}
					coveredVariants[arm.Pattern.Name] = true
				}
			case PatJsonPresence:
				if !nested {
					if arm.Pattern.Name == "value" {
						if coveredJsonValue {
							vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded JsonPresence value match arm"))
						}
						coveredJsonValue = true
					} else if arm.Pattern.JsonState != "" {
						if coveredJson[arm.Pattern.JsonState] {
							vs.addDiag(NewDiag(ErrShadow, arm.Span, "duplicate unguarded JsonPresence %q match arm", arm.Pattern.JsonState))
						}
						coveredJson[arm.Pattern.JsonState] = true
					}
				}
			}
		}

		bt := vs.checkExpr(armCtx, arm.Body)
		vs.checkUnconsumedLocalLinear(ctx, armCtx)
		if needValue {
			if retT == nil || vs.resolveType(retT).Kind == TypeNever {
				retT = bt
			} else if bt != nil && !vs.typesMatch(retT, bt) {
				vs.addDiag(NewDiag(ErrType, arm.Span, "match arm %d return type mismatch", i).WithExpectedInferred(retT.String(), bt.String()))
			}
		}
		vs.recordArmConsumption(ctx, armConsume, armCtx, arm.Span)
	}

	vs.finishArmConsumption(ctx, armConsume)

	exhaustive := hasCatchAll
	if !exhaustive && rScrut != nil {
		switch rScrut.Kind {
		case TypeUnit:
			exhaustive = coveredConsts["unit"]
		case TypeBool:
			exhaustive = coveredBool[true] && coveredBool[false]
		case TypeOption:
			exhaustive = coveredOpt["some"] && coveredOpt["none"]
		case TypeResult:
			exhaustive = coveredRes["ok"] && coveredRes["err"]
		case TypeJsonPresence:
			hasValue := coveredJsonValue || (coveredJson[JsonBool] && coveredJson[JsonNumber] && coveredJson[JsonString] && coveredJson[JsonArray] && coveredJson[JsonObject])
			exhaustive = coveredJson[JsonMissing] && coveredJson[JsonNull] && hasValue
		case TypeChoice:
			exhaustive = len(rScrut.Variants) > 0
			for _, v := range rScrut.Variants {
				if !coveredVariants[v.Name] {
					exhaustive = false
					break
				}
			}
		}
	}
	if !exhaustive {
		vs.addDiag(NewDiag(ErrCover, sp, "non-exhaustive match on scrutinee type %s", scrutT))
	}
	vs.coverage = append(vs.coverage, CoverageSummary{
		Function: ctx.scopeName(), Arms: len(arms), HasGuard: hasGuard, Exhaustive: exhaustive, Span: sp,
	})
	return retT
}

func hasNestedConstraints(p *Pattern) bool {
	if p == nil {
		return false
	}
	for _, s := range p.Sub {
		if s != nil && s.Kind != PatWildcard && s.Kind != PatVar {
			return true
		}
	}
	for _, f := range p.Fields {
		if f.Pattern != nil && f.Pattern.Kind != PatWildcard && f.Pattern.Kind != PatVar {
			return true
		}
	}
	return false
}

type armConsumeState struct {
	prevLiveCtx    *checkCtx
	prevAnyCtx     *checkCtx
	checkedArms    int
	anyLiveConsume map[string]bool
	anyAllConsume  map[string]bool
}

func newArmConsumeState() *armConsumeState {
	return &armConsumeState{
		anyLiveConsume: make(map[string]bool),
		anyAllConsume:  make(map[string]bool),
	}
}

func (vs *verifyState) recordArmConsumption(parent *checkCtx, st *armConsumeState, armCtx *checkCtx, sp Span) {
	st.checkedArms++
	for name, pb := range parent.vars {
		if pb.use != UseLinear && pb.use != UseAffine {
			continue
		}
		if armCtx.isBindingConsumed(name, pb) {
			st.anyAllConsume[name] = true
			if !armCtx.diverged {
				st.anyLiveConsume[name] = true
			}
		}
	}
	if st.prevAnyCtx != nil {
		vs.mergeLinearAcrossMatchArms(parent, st.prevAnyCtx, armCtx, sp, true)
	} else {
		st.prevAnyCtx = armCtx
	}
	if !armCtx.diverged {
		if st.prevLiveCtx != nil {
			vs.mergeLinearAcrossMatchArms(parent, st.prevLiveCtx, armCtx, sp, false)
		} else {
			st.prevLiveCtx = armCtx
		}
	}
}

func (vs *verifyState) finishArmConsumption(parent *checkCtx, st *armConsumeState) {
	if st.prevLiveCtx != nil {
		for name, pb := range parent.vars {
			if pb.use != UseLinear && pb.use != UseAffine {
				continue
			}
			consumed := st.anyLiveConsume[name]
			if parent.isConcurrentOuter(pb) {
				consumed = st.anyAllConsume[name]
			}
			if consumed {
				pb.consumed = true
			} else if pb.consumed {
				pb.consumed = false
			}
		}
	} else if st.checkedArms > 0 {
		for name, pb := range parent.vars {
			if pb.use == UseLinear || pb.use == UseAffine {
				if st.anyAllConsume[name] {
					pb.consumed = true
				}
			}
		}
		parent.diverged = true
	}
}

func (vs *verifyState) mergeLinearAcrossMatchArms(parent, a, b *checkCtx, sp Span, concurrentOuterOnly bool) {
	for _, name := range sortedVarNames(parent.vars) {
		pb := parent.vars[name]
		if pb.use != UseLinear {
			continue
		}
		if parent.isConcurrentOuter(pb) != concurrentOuterOnly {
			continue
		}
		consA := a.isBindingConsumed(name, pb)
		consB := b.isBindingConsumed(name, pb)
		if consA != consB {
			vs.addDiag(NewDiag(ErrUse, sp, "linear value %q must be consumed identically across match arms", name))
		}
	}
}

func (vs *verifyState) bindPattern(ctx *checkCtx, p *Pattern, scrutT *Type) {
	if p == nil {
		return
	}
	if vs.patDepth >= maxVerifyDepth {
		vs.addDiag(NewDiag(ErrLimit, p.Span, "pattern nesting depth exceeds limit %d", maxVerifyDepth))
		return
	}
	if vs.activePats[p] {
		vs.addDiag(NewDiag(ErrRecur, p.Span, "cyclic pattern pointer reference"))
		return
	}
	vs.activePats[p] = true
	vs.patDepth++
	defer func() {
		vs.patDepth--
		delete(vs.activePats, p)
	}()
	rScrut := vs.resolveType(scrutT)
	switch p.Kind {
	case PatWildcard:
		if rScrut != nil && vs.typeDiscipline(rScrut) == UseLinear {
			vs.addDiag(NewDiag(ErrUse, p.Span, "wildcard pattern cannot discard linear value of type %s", scrutT))
		}
		return
	case PatVar:
		if p.Name == "" {
			vs.addDiag(NewDiag(ErrSyntax, p.Span, "variable pattern requires non-empty name"))
			return
		}
		if prev, ok := ctx.vars[p.Name]; ok {
			if prev.use == UseLinear && !prev.consumed {
				vs.addDiag(NewDiag(ErrUse, p.Span, "pattern binding %q overwrites unconsumed linear value", p.Name).WithRelated(prev.span, "bound here"))
			} else {
				ctx.recordShadowedConsumed(prev)
			}
		}
		ctx.vars[p.Name] = &varBinding{
			id:        vs.allocBindID(),
			typ:       scrutT,
			use:       vs.typeDiscipline(scrutT),
			span:      p.Span,
			loopDepth: ctx.loopDepth,
		}
	case PatConst:
		if p.Const == nil || p.Const.Kind != ExprConst {
			vs.addDiag(NewDiag(ErrType, p.Span, "constant pattern requires non-nil constant literal"))
			return
		}
		ct := vs.checkExpr(ctx, p.Const)
		if rScrut != nil {
			if !IsEq(vs.prog, rScrut) {
				vs.addDiag(NewDiag(ErrType, p.Span, "constant pattern requires Eq-capable scrutinee, got %s", scrutT))
				return
			}
			if ct != nil && !vs.exprFitsType(p.Const, ct, rScrut) {
				vs.addDiag(NewDiag(ErrType, p.Span, "constant pattern type mismatch").
					WithExpectedInferred(scrutT.String(), ct.String()))
			}
		}
	case PatRange:
		if p.Low == nil || p.High == nil || p.Low.Kind != ExprConst || p.High.Kind != ExprConst {
			vs.addDiag(NewDiag(ErrType, p.Span, "range pattern requires constant Low and High bounds"))
			return
		}
		lt := vs.checkExpr(ctx, p.Low)
		ht := vs.checkExpr(ctx, p.High)
		if rScrut != nil {
			if !IsOrderedKey(vs.prog, rScrut) {
				vs.addDiag(NewDiag(ErrType, p.Span, "range pattern requires ordered scrutinee type, got %s", scrutT))
				return
			}
			if lt != nil && !vs.exprFitsType(p.Low, lt, rScrut) {
				vs.addDiag(NewDiag(ErrType, p.Low.Span, "range pattern low bound type mismatch").
					WithExpectedInferred(scrutT.String(), lt.String()))
			}
			if ht != nil && !vs.exprFitsType(p.High, ht, rScrut) {
				vs.addDiag(NewDiag(ErrType, p.High.Span, "range pattern high bound type mismatch").
					WithExpectedInferred(scrutT.String(), ht.String()))
			}
		}
		if p.Low.ConstKind == ConstInt && p.High.ConstKind == ConstInt && p.Low.IntVal > p.High.IntVal {
			vs.addDiag(NewDiag(ErrBound, p.Span, "range pattern inverted: %d > %d", p.Low.IntVal, p.High.IntVal))
		}
		if p.Low.ConstKind == ConstUInt && p.High.ConstKind == ConstUInt && p.Low.UintVal > p.High.UintVal {
			vs.addDiag(NewDiag(ErrBound, p.Span, "range pattern inverted: %d > %d", p.Low.UintVal, p.High.UintVal))
		}
	case PatTuple:
		if rScrut == nil || rScrut.Kind != TypeTuple {
			vs.addDiag(NewDiag(ErrType, p.Span, "tuple pattern requires Tuple scrutinee, got %s", scrutT))
			return
		}
		if len(p.Sub) != len(rScrut.Elems) {
			vs.addDiag(NewDiag(ErrType, p.Span, "tuple pattern expects %d elements, got %d", len(rScrut.Elems), len(p.Sub)))
			return
		}
		for i, s := range p.Sub {
			if s == nil {
				vs.addDiag(NewDiag(ErrType, p.Span, "tuple pattern element %d must not be nil", i))
				continue
			}
			vs.bindPattern(ctx, s, rScrut.Elems[i])
		}
	case PatRecord:
		if rScrut == nil || rScrut.Kind != TypeRecord {
			vs.addDiag(NewDiag(ErrType, p.Span, "record pattern requires Record scrutinee, got %s", scrutT))
			return
		}
		if p.TypeName != "" && !vs.matchesTypeName(scrutT, p.TypeName) {
			vs.addDiag(NewDiag(ErrType, p.Span, "record pattern type %q mismatches scrutinee %s", p.TypeName, scrutT))
		}
		fMap := make(map[string]*Type, len(rScrut.Fields))
		for _, f := range rScrut.Fields {
			fMap[f.Name] = f.Type
		}
		seen := make(map[string]bool, len(p.Fields))
		for _, fp := range p.Fields {
			if fp.Name == "" {
				vs.addDiag(NewDiag(ErrKind, fp.Span, "record pattern field name must not be empty"))
			} else if seen[fp.Name] {
				vs.addDiag(NewDiag(ErrKind, fp.Span, "duplicate field %q in record pattern", fp.Name))
			}
			seen[fp.Name] = true
			ft, ok := fMap[fp.Name]
			if !ok {
				vs.addDiag(NewDiag(ErrType, fp.Span, "unknown field %q in record pattern for %s", fp.Name, rScrut.Name))
				continue
			}
			if fp.Pattern == nil {
				vs.addDiag(NewDiag(ErrType, fp.Span, "record pattern field %q requires non-nil sub-pattern", fp.Name))
				continue
			}
			vs.bindPattern(ctx, fp.Pattern, ft)
		}
		for _, f := range rScrut.Fields {
			if !seen[f.Name] && vs.typeDiscipline(f.Type) == UseLinear {
				vs.addDiag(NewDiag(ErrUse, p.Span, "record pattern must bind linear field %q (%s)", f.Name, f.Type))
			}
		}
	case PatSome:
		if rScrut == nil || rScrut.Kind != TypeOption {
			vs.addDiag(NewDiag(ErrType, p.Span, "Some pattern requires Option scrutinee, got %s", scrutT))
			return
		}
		if len(p.Sub) != 1 || p.Sub[0] == nil {
			vs.addDiag(NewDiag(ErrType, p.Span, "Some pattern requires exactly 1 non-nil inner pattern"))
			return
		}
		vs.bindPattern(ctx, p.Sub[0], rScrut.Elem)
	case PatNone:
		if rScrut == nil || rScrut.Kind != TypeOption {
			vs.addDiag(NewDiag(ErrType, p.Span, "None pattern requires Option scrutinee, got %s", scrutT))
			return
		}
		if len(p.Sub) != 0 {
			vs.addDiag(NewDiag(ErrType, p.Span, "None pattern takes no sub-patterns"))
		}
	case PatOk:
		if rScrut == nil || rScrut.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, p.Span, "Ok pattern requires Result scrutinee, got %s", scrutT))
			return
		}
		if len(p.Sub) != 1 || p.Sub[0] == nil {
			vs.addDiag(NewDiag(ErrType, p.Span, "Ok pattern requires exactly 1 non-nil inner pattern"))
			return
		}
		vs.bindPattern(ctx, p.Sub[0], rScrut.Elem)
	case PatErr:
		if rScrut == nil || rScrut.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, p.Span, "Err pattern requires Result scrutinee, got %s", scrutT))
			return
		}
		if len(p.Sub) != 1 || p.Sub[0] == nil {
			vs.addDiag(NewDiag(ErrType, p.Span, "Err pattern requires exactly 1 non-nil inner pattern"))
			return
		}
		vs.bindPattern(ctx, p.Sub[0], rScrut.Err)
	case PatJsonPresence:
		if rScrut == nil || rScrut.Kind != TypeJsonPresence {
			vs.addDiag(NewDiag(ErrType, p.Span, "JsonPresence pattern requires JsonPresence scrutinee, got %s", scrutT))
			return
		}
		switch {
		case p.JsonState == JsonMissing || p.JsonState == JsonNull:
			if len(p.Sub) != 0 {
				vs.addDiag(NewDiag(ErrType, p.Span, "JsonPresence %s pattern takes no sub-patterns", p.JsonState))
			}
		case p.Name == "value" || p.JsonState == JsonBool || p.JsonState == JsonNumber || p.JsonState == JsonString || p.JsonState == JsonArray || p.JsonState == JsonObject:
			if len(p.Sub) > 1 {
				vs.addDiag(NewDiag(ErrType, p.Span, "JsonPresence value pattern accepts at most 1 sub-pattern"))
				return
			}
			if len(p.Sub) == 1 {
				if p.Sub[0] == nil {
					vs.addDiag(NewDiag(ErrType, p.Span, "JsonPresence value sub-pattern must not be nil"))
					return
				}
				vs.bindPattern(ctx, p.Sub[0], rScrut.Elem)
			}
		default:
			vs.addDiag(NewDiag(ErrType, p.Span, "invalid JsonPresence pattern state %q / name %q", p.JsonState, p.Name))
		}
	case PatChoice:
		if rScrut == nil || rScrut.Kind != TypeChoice {
			vs.addDiag(NewDiag(ErrType, p.Span, "choice pattern %q requires Choice scrutinee, got %s", p.Name, scrutT))
			return
		}
		if p.TypeName != "" && rScrut.Name != "" && p.TypeName != rScrut.Name {
			vs.addDiag(NewDiag(ErrType, p.Span, "choice pattern type %q mismatches scrutinee %q", p.TypeName, rScrut.Name))
		}
		if p.TypeName != "" && !vs.matchesTypeName(scrutT, p.TypeName) {
			vs.addDiag(NewDiag(ErrType, p.Span, "choice pattern type %q mismatches scrutinee %s", p.TypeName, scrutT))
		}
		var found *VariantDecl
		for i := range rScrut.Variants {
			if rScrut.Variants[i].Name == p.Name {
				found = &rScrut.Variants[i]
				break
			}
		}
		if found == nil {
			vs.addDiag(NewDiag(ErrType, p.Span, "unknown variant %q for choice %s", p.Name, rScrut.Name))
			return
		}
		if len(p.Sub) > 0 && len(p.Fields) > 0 {
			vs.addDiag(NewDiag(ErrSyntax, p.Span, "choice pattern %q cannot mix positional Sub and named Fields", p.Name))
			return
		}
		if len(p.Sub) == 0 && len(p.Fields) == 0 && len(found.Fields) > 0 {
			for _, vf := range found.Fields {
				if vs.typeDiscipline(vf.Type) == UseLinear {
					vs.addDiag(NewDiag(ErrUse, p.Span, "choice pattern %s.%s must bind linear field %q (%s)", rScrut.Name, p.Name, vf.Name, vf.Type))
				}
			}
		}
		if len(p.Sub) > 0 {
			if len(p.Sub) != len(found.Fields) {
				vs.addDiag(NewDiag(ErrType, p.Span, "choice pattern %s.%s expects %d positional sub-patterns, got %d", rScrut.Name, p.Name, len(found.Fields), len(p.Sub)))
				return
			}
			for i, s := range p.Sub {
				if s == nil {
					vs.addDiag(NewDiag(ErrType, p.Span, "choice pattern %s.%s sub-pattern %d must not be nil", rScrut.Name, p.Name, i))
					continue
				}
				vs.bindPattern(ctx, s, found.Fields[i].Type)
			}
		}
		if len(p.Fields) > 0 {
			fMap := make(map[string]*Type, len(found.Fields))
			for _, vf := range found.Fields {
				fMap[vf.Name] = vf.Type
			}
			seen := make(map[string]bool, len(p.Fields))
			for _, fp := range p.Fields {
				if fp.Name == "" {
					vs.addDiag(NewDiag(ErrKind, fp.Span, "choice pattern field name must not be empty in %s.%s", rScrut.Name, p.Name))
				} else if seen[fp.Name] {
					vs.addDiag(NewDiag(ErrKind, fp.Span, "duplicate field %q in choice pattern %s.%s", fp.Name, rScrut.Name, p.Name))
				}
				seen[fp.Name] = true
				vt, ok := fMap[fp.Name]
				if !ok {
					vs.addDiag(NewDiag(ErrType, fp.Span, "unknown field %q on variant %s.%s", fp.Name, rScrut.Name, p.Name))
					continue
				}
				if fp.Pattern == nil {
					vs.addDiag(NewDiag(ErrType, fp.Span, "choice pattern field %q requires non-nil sub-pattern", fp.Name))
					continue
				}
				vs.bindPattern(ctx, fp.Pattern, vt)
			}
			for _, vf := range found.Fields {
				if !seen[vf.Name] && vs.typeDiscipline(vf.Type) == UseLinear {
					vs.addDiag(NewDiag(ErrUse, p.Span, "choice pattern %s.%s must bind linear field %q (%s)", rScrut.Name, p.Name, vf.Name, vf.Type))
				}
			}
		}
	default:
		vs.addDiag(NewDiag(ErrKind, p.Span, "unknown pattern kind %q", p.Kind))
	}
}
