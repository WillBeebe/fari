package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// enforcing MaxTypeNesting (including transparent alias expansion) and MaxTypeNodes.
func (c *checker) resolveTypeExpr(te spec.TypeExpr, k *staticEnv, depth int) spec.Type {
	if te == nil {
		return nil
	}
	if depth >= c.prof.MaxTypeNesting {
		c.addDiag(spec.NewDiag(
			spec.ErrLimit,
			te.TypeSpan(),
			"type nesting depth exceeds profile cap %d",
			c.prof.MaxTypeNesting,
		))
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
	if !c.chargeTypeNode(1, te.TypeSpan()) {
		return &spec.TPrim{Kind: spec.PrimUnit}
	}

	switch x := te.(type) {
	case *spec.LabeledTypeExpr:
		inner := c.resolveTypeExpr(x.Inner, k, depth+1)
		lbl := c.resolveLabelAST(x.Label, k)
		return spec.WrapLabel(inner, lbl)

	case *spec.TupleTypeExpr:
		if len(x.Elems) == 0 {
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		if len(x.Elems) == 1 {
			return c.resolveTypeExpr(x.Elems[0], k, depth+1)
		}
		elems := make([]spec.Type, len(x.Elems))
		for i, e := range x.Elems {
			elems[i] = c.resolveTypeExpr(e, k, depth+1)
		}
		return &spec.TTuple{Elems: elems}

	case *spec.RecordTypeExpr:
		fields := make([]spec.RowField, 0, len(x.Fields))
		for _, f := range x.Fields {
			ft := c.resolveTypeExpr(f.Type, k, depth+1)
			// Structural rows range over copyable data fields (Chapter 01).
			if ft != nil && !c.typeSatisfiesPredicate(ft, spec.PredData) {
				c.addDiag(spec.NewDiag(
					spec.ErrKind,
					f.Span,
					"structural record field %q has non-Data type %s",
					f.Name, ft,
				))
			}
			fields = append(fields, spec.RowField{Name: f.Name, Type: ft})
		}
		sorted, dup := spec.SortRowFields(fields)
		if dup != "" {
			c.addDiag(spec.NewDiag(spec.ErrRow, x.Span, "duplicate record field %q", dup))
			return &spec.TRecord{Fields: fields, Tail: x.Tail}
		}
		if x.Tail != "" {
			b, ok := k.lookupVar(x.Tail)
			if !ok || b.Kind.Tag != spec.KindRow {
				c.addDiag(spec.NewDiag(spec.ErrKind, x.Span, "row tail %q must be bound with kind Row", x.Tail))
			} else {
				for _, f := range sorted {
					k.addLacks(x.Tail, f.Name)
				}
			}
		}
		return &spec.TRecord{Fields: sorted, Tail: x.Tail}

	case *spec.FnTypeExpr:
		params := make([]spec.Type, len(x.Params))
		for i, p := range x.Params {
			params[i] = c.resolveTypeExpr(p, k, depth+1)
		}
		ret := c.resolveTypeExpr(x.Ret, k, depth+1)
		eff := spec.PureEffects()
		if x.Effects != nil {
			eff = c.resolveEffectRow(x.Effects, k)
		}
		return &spec.TFn{
			Once:    x.Once,
			Params:  params,
			Ret:     ret,
			Effects: eff,
		}

	case *spec.ExistsTypeExpr:
		kd, ok := c.resolveKind(x.Binder.Kind)
		if !ok {
			kd = spec.Kind{Tag: spec.KindNat}
		}
		b := spec.Binder{Name: x.Binder.Name, Kind: kd, Span: x.Binder.Span}
		sub := k.clone()
		sub.addBinder(b)
		where := c.resolvePredicates(x.Where, sub)
		body := c.resolveTypeExpr(x.Body, sub, depth+1)
		return &spec.TExists{
			Binder: b,
			Where:  where,
			Body:   body,
		}

	case *spec.NamedTypeExpr:
		return c.resolveNamedType(x, k, depth)

	default:
		c.addDiag(spec.NewDiag(spec.ErrType, te.TypeSpan(), "unsupported type expression %T", te))
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
}

func (c *checker) resolveNamedType(x *spec.NamedTypeExpr, k *staticEnv, depth int) spec.Type {
	name := x.Name

	// 1. Static type variable in K.
	if x.Module == "" && len(x.Args) == 0 {
		if b, ok := k.lookupVar(name); ok {
			if b.Kind.Tag != spec.KindType && b.Kind.Tag != spec.KindData {
				c.addDiag(spec.NewDiag(
					spec.ErrKind,
					x.Span,
					"static variable %q has kind %s, expected Type",
					name, b.Kind,
				))
				return &spec.TPrim{Kind: spec.PrimUnit}
			}
			preds := map[spec.PredicateKind]bool{}
			for pk, v := range k.preds[name] {
				preds[pk] = v
			}
			use := spec.UseLinear
			if b.Kind.Tag == spec.KindData || preds[spec.PredData] || preds[spec.PredCopy] {
				use = spec.UseReusable
			} else if preds[spec.PredDrop] {
				use = spec.UseAffine
			}
			_, isSkolem := k.skolems[name]
			return &spec.TVar{
				Name:       name,
				Kind:       b.Kind,
				Use:        use,
				Predicates: preds,
				Skolem:     isSkolem,
			}
		}
	}

	// 1b. Issuer-owned custody nominals cannot be shadowed by user declarations in go_custody.
	if c.prof.Target == spec.TargetGoCustody && x.Module == "" && spec.IsReservedCustodyType(name) {
		return c.resolveBuiltinType(x, k, depth)
	}

	// 2. User-defined transparent alias or opaque type.
	if td, ok := c.typeDecls[name]; ok && x.Module == "" {
		def := c.typeDefs[name]
		if len(x.Args) != len(def.Params) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				x.Span,
				"type %s expects %d static arguments, got %d",
				name, len(def.Params), len(x.Args),
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		args := make([]spec.StaticVal, len(def.Params))
		sub := newSubstMap()
		for i, p := range def.Params {
			sv, ok := c.resolveStaticArg(x.Args[i], p.Kind, k, depth+1)
			if ok {
				args[i] = sv
				sub.bind(p.Name, sv)
			}
		}
		if td.Opaque {
			return &spec.TNominal{
				ID:      def.ID,
				Opaque:  true,
				Args:    args,
				Derives: clonePredMap(def.Derives),
				Use:     opaqueUseFromDerives(def.Derives),
			}
		}
		// Transparent alias expansion with cycle detection + DAG-budgeted node & nesting caps.
		if c.typeNodes > c.prof.MaxTypeNodes {
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		if c.aliasExpanding[name] {
			c.addDiag(spec.NewDiag(
				spec.ErrRecur,
				x.Span,
				"cyclic transparent type alias expansion involving %q",
				name,
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		if depth+1 >= c.prof.MaxTypeNesting {
			c.addDiag(spec.NewDiag(
				spec.ErrLimit,
				x.Span,
				"transparent alias expansion %q exceeds type nesting cap %d",
				name, c.prof.MaxTypeNesting,
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		c.aliasExpanding[name] = true
		defer delete(c.aliasExpanding, name)
		body := def.Body
		if body == nil {
			ak := newStaticEnv(c.protocolDefs)
			for _, b := range def.Params {
				ak.addBinder(b)
			}
			body = c.resolveTypeExpr(td.Body, ak, depth+1)
			def.Body = body
		}
		if body == nil {
			return nil
		}
		remBudget := c.prof.MaxTypeNodes - c.typeNodes
		if remBudget < 0 {
			remBudget = 0
		}
		var expanded spec.Type
		var expandedNodes int
		var expandedDepth int
		if len(def.Params) == 0 {
			// Parameterless transparent alias: preserve DAG sharing while charging exact
			// unrolled tree size in O(V+E) time via pointer-memoized DAG budgeting.
			expanded = body
			expandedNodes = dagCountTypeNodesBudgeted(body, remBudget+1)
			expandedDepth = dagTypeNesting(body)
		} else {
			var exceededDepth bool
			expanded, expandedNodes, expandedDepth, exceededDepth = c.applySubstDAGBudgeted(sub, body, depth, remBudget+1)
			if exceededDepth {
				c.addDiag(spec.NewDiag(
					spec.ErrLimit,
					x.Span,
					"expanded type %q exceeds type nesting cap %d",
					name, c.prof.MaxTypeNesting,
				))
				return &spec.TPrim{Kind: spec.PrimUnit}
			}
		}
		if expandedDepth+depth > c.prof.MaxTypeNesting {
			c.addDiag(spec.NewDiag(
				spec.ErrLimit,
				x.Span,
				"expanded type %q exceeds type nesting cap %d",
				name, c.prof.MaxTypeNesting,
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		if !c.chargeTypeNode(expandedNodes, x.Span) {
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		// Verify no duplicate labels were introduced by substituting a Row into a TRecord.
		c.validateSubstitutedRows(expanded, x.Span)
		return expanded
	}

	// 3. User-defined nominal record.
	if def, ok := c.recordDefs[name]; ok && x.Module == "" {
		if len(x.Args) != len(def.Params) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				x.Span,
				"record %s expects %d static arguments, got %d",
				name, len(def.Params), len(x.Args),
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		args := make([]spec.StaticVal, len(def.Params))
		for i, p := range def.Params {
			sv, ok := c.resolveStaticArg(x.Args[i], p.Kind, k, depth+1)
			if ok {
				args[i] = sv
			}
		}
		return &spec.TNominal{
			ID:      def.ID,
			Opaque:  false,
			Args:    args,
			Derives: clonePredMap(def.Derives),
			Use:     def.Use,
		}
	}

	// 4. User-defined nominal choice.
	if def, ok := c.choiceDefs[name]; ok && x.Module == "" {
		if len(x.Args) != len(def.Params) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				x.Span,
				"choice %s expects %d static arguments, got %d",
				name, len(def.Params), len(x.Args),
			))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		args := make([]spec.StaticVal, len(def.Params))
		for i, p := range def.Params {
			sv, ok := c.resolveStaticArg(x.Args[i], p.Kind, k, depth+1)
			if ok {
				args[i] = sv
			}
		}
		return &spec.TNominal{
			ID:      def.ID,
			Opaque:  false,
			Args:    args,
			Derives: clonePredMap(def.Derives),
			Use:     def.Use,
		}
	}

	// 5. Built-in type constructors.
	return c.resolveBuiltinType(x, k, depth)
}

// dagCountTypeNodesBudgeted computes the unrolled structural node count of t
// in O(unique DAG nodes) time by memoizing per-pointer sizes, saturating at limit.
func dagCountTypeNodesBudgeted(t spec.Type, limit int) int {
	if t == nil || limit <= 0 {
		return 0
	}
	memo := map[spec.Type]int{}
	addCap := func(a, b int) int {
		if a >= limit || b >= limit || a+b >= limit {
			return limit
		}
		return a + b
	}
	var walk func(spec.Type) int
	walk = func(cur spec.Type) int {
		if cur == nil {
			return 0
		}
		cur = spec.Deref(cur)
		if cur == nil {
			return 0
		}
		if v, ok := memo[cur]; ok {
			return v
		}
		// Guard against cycles if any malformed pointer graph exists.
		memo[cur] = limit
		sum := 1
		switch x := cur.(type) {
		case *spec.TSeq:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TTuple:
			for _, e := range x.Elems {
				sum = addCap(sum, walk(e))
				if sum >= limit {
					break
				}
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				sum = addCap(sum, walk(f.Type))
				if sum >= limit {
					break
				}
			}
		case *spec.TOption:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TResult:
			sum = addCap(sum, walk(x.Ok))
			sum = addCap(sum, walk(x.Err))
		case *spec.TNominal:
			for _, a := range x.Args {
				if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
					sum = addCap(sum, walk(a.Type))
				} else if a.Kind.Tag == spec.KindRow {
					sum = addCap(sum, walk(a.Row))
				} else {
					sum = addCap(sum, 1)
				}
				if sum >= limit {
					break
				}
			}
		case *spec.TFn:
			sum = addCap(sum, walk(x.Ret))
			for _, p := range x.Params {
				sum = addCap(sum, walk(p))
				if sum >= limit {
					break
				}
			}
		case *spec.TExists:
			sum = addCap(sum, walk(x.Body))
		case *spec.TLabeled:
			sum = addCap(sum, walk(x.Inner))
		case *spec.TIndex:
			sum = addCap(sum, walk(x.Key))
			sum = addCap(sum, walk(x.Value))
		case *spec.TSet:
			sum = addCap(sum, walk(x.Key))
		case *spec.TTree:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TTicket:
			sum = addCap(sum, walk(x.Payload))
		case *spec.TRound:
			sum = addCap(sum, walk(x.Payload))
		case *spec.TReply:
			sum = addCap(sum, walk(x.Payload))
		case *spec.TSnapshot:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TPatch:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TEvent:
			sum = addCap(sum, walk(x.Elem))
		case *spec.TCodec:
			sum = addCap(sum, walk(x.Elem))
			sum = addCap(sum, walk(x.Alphabet))
		case *spec.TPreserved:
			sum = addCap(sum, walk(x.Elem))
		}
		memo[cur] = sum
		return sum
	}
	return walk(t)
}

// dagTypeNesting computes the maximum nesting depth of t in O(unique DAG nodes) time.
func dagTypeNesting(t spec.Type) int {
	if t == nil {
		return 0
	}
	memo := map[spec.Type]int{}
	var walk func(spec.Type) int
	walk = func(cur spec.Type) int {
		if cur == nil {
			return 0
		}
		cur = spec.Deref(cur)
		if cur == nil {
			return 0
		}
		if v, ok := memo[cur]; ok {
			return v
		}
		memo[cur] = 0
		maxChild := 0
		bump := func(ch spec.Type) {
			if d := walk(ch); d > maxChild {
				maxChild = d
			}
		}
		switch x := cur.(type) {
		case *spec.TSeq:
			bump(x.Elem)
		case *spec.TTuple:
			for _, e := range x.Elems {
				bump(e)
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				bump(f.Type)
			}
		case *spec.TOption:
			bump(x.Elem)
		case *spec.TResult:
			bump(x.Ok)
			bump(x.Err)
		case *spec.TNominal:
			for _, a := range x.Args {
				if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
					bump(a.Type)
				} else if a.Kind.Tag == spec.KindRow {
					bump(a.Row)
				}
			}
		case *spec.TFn:
			for _, p := range x.Params {
				bump(p)
			}
			bump(x.Ret)
		case *spec.TExists:
			bump(x.Body)
		case *spec.TLabeled:
			bump(x.Inner)
		case *spec.TIndex:
			bump(x.Key)
			bump(x.Value)
		case *spec.TSet:
			bump(x.Key)
		case *spec.TTree:
			bump(x.Elem)
		case *spec.TTicket:
			bump(x.Payload)
		case *spec.TRound:
			bump(x.Payload)
		case *spec.TReply:
			bump(x.Payload)
		case *spec.TSnapshot:
			bump(x.Elem)
		case *spec.TPatch:
			bump(x.Elem)
		case *spec.TEvent:
			bump(x.Elem)
		case *spec.TCodec:
			bump(x.Elem)
			bump(x.Alphabet)
		case *spec.TPreserved:
			bump(x.Elem)
		}
		res := 1 + maxChild
		memo[cur] = res
		return res
	}
	return walk(t)
}

// applySubstDAGBudgeted pre-estimates the substituted DAG node count and nesting
// depth in O(unique DAG nodes) time BEFORE materializing sub.applyType(body),
// preventing exponential memory blowup on diamond parameterized type aliases.
func (c *checker) applySubstDAGBudgeted(sub *substMap, body spec.Type, baseDepth, limit int) (spec.Type, int, int, bool) {
	type est struct {
		nodes int
		depth int
	}
	argEst := make(map[string]est, len(sub.Types))
	for name, ty := range sub.Types {
		argEst[name] = est{
			nodes: dagCountTypeNodesBudgeted(ty, limit),
			depth: dagTypeNesting(ty),
		}
	}
	rowEst := make(map[string]est, len(sub.Rows))
	for name, r := range sub.Rows {
		rowEst[name] = est{
			nodes: dagCountTypeNodesBudgeted(r, limit),
			depth: dagTypeNesting(r),
		}
	}

	memo := map[spec.Type]est{}
	addCap := func(a, b int) int {
		if a >= limit || b >= limit || a+b >= limit {
			return limit
		}
		return a + b
	}
	maxNest := c.prof.MaxTypeNesting
	var estimate func(spec.Type) est
	estimate = func(cur spec.Type) est {
		if cur == nil {
			return est{}
		}
		cur = spec.Deref(cur)
		if cur == nil {
			return est{}
		}
		if e, ok := memo[cur]; ok {
			return e
		}
		memo[cur] = est{nodes: limit, depth: maxNest + 1}
		res := est{nodes: 1, depth: 1}
		mergeChild := func(ch est) {
			res.nodes = addCap(res.nodes, ch.nodes)
			if ch.depth+1 > res.depth {
				res.depth = ch.depth + 1
			}
		}
		switch x := cur.(type) {
		case *spec.TVar:
			if ae, ok := argEst[x.Name]; ok {
				res = ae
			}
		case *spec.TSeq:
			mergeChild(estimate(x.Elem))
		case *spec.TTuple:
			for _, el := range x.Elems {
				mergeChild(estimate(el))
				if res.nodes >= limit {
					break
				}
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				mergeChild(estimate(f.Type))
				if res.nodes >= limit {
					break
				}
			}
			if x.Tail != "" {
				if re, ok := rowEst[x.Tail]; ok {
					res.nodes = addCap(res.nodes, re.nodes)
					if re.depth > res.depth {
						res.depth = re.depth
					}
				}
			}
		case *spec.TOption:
			mergeChild(estimate(x.Elem))
		case *spec.TResult:
			mergeChild(estimate(x.Ok))
			mergeChild(estimate(x.Err))
		case *spec.TNominal:
			for _, a := range x.Args {
				switch a.Kind.Tag {
				case spec.KindType, spec.KindData:
					mergeChild(estimate(a.Type))
				case spec.KindRow:
					mergeChild(estimate(a.Row))
				default:
					res.nodes = addCap(res.nodes, 1)
				}
				if res.nodes >= limit {
					break
				}
			}
		case *spec.TFn:
			for _, p := range x.Params {
				mergeChild(estimate(p))
				if res.nodes >= limit {
					break
				}
			}
			mergeChild(estimate(x.Ret))
		case *spec.TExists:
			mergeChild(estimate(x.Body))
		case *spec.TLabeled:
			mergeChild(estimate(x.Inner))
		case *spec.TIndex:
			mergeChild(estimate(x.Key))
			mergeChild(estimate(x.Value))
		case *spec.TSet:
			mergeChild(estimate(x.Key))
		case *spec.TTree:
			mergeChild(estimate(x.Elem))
		case *spec.TTicket:
			mergeChild(estimate(x.Payload))
		case *spec.TRound:
			mergeChild(estimate(x.Payload))
		case *spec.TReply:
			mergeChild(estimate(x.Payload))
		case *spec.TSnapshot:
			mergeChild(estimate(x.Elem))
		case *spec.TPatch:
			mergeChild(estimate(x.Elem))
		case *spec.TEvent:
			mergeChild(estimate(x.Elem))
		case *spec.TCodec:
			mergeChild(estimate(x.Elem))
			mergeChild(estimate(x.Alphabet))
		case *spec.TPreserved:
			mergeChild(estimate(x.Elem))
		}
		memo[cur] = res
		return res
	}

	e := estimate(body)
	if e.depth+baseDepth > maxNest {
		return &spec.TPrim{Kind: spec.PrimUnit}, e.nodes, e.depth, true
	}
	if e.nodes >= limit {
		return &spec.TPrim{Kind: spec.PrimUnit}, e.nodes, e.depth, false
	}
	// Within budget: materialize with pointer-memoized DAG sharing so repeated
	// subtrees in body do not duplicate work.
	expanded := applySubstDAG(sub, body)
	return expanded, e.nodes, e.depth, false
}

func applySubstDAG(sub *substMap, t spec.Type) spec.Type {
	if sub == nil || t == nil {
		return t
	}
	cache := map[spec.Type]spec.Type{}
	var walk func(spec.Type) spec.Type
	walk = func(cur spec.Type) spec.Type {
		if cur == nil {
			return nil
		}
		cur = spec.Deref(cur)
		if cur == nil {
			return nil
		}
		if res, ok := cache[cur]; ok {
			return res
		}
		var out spec.Type
		switch x := cur.(type) {
		case *spec.TTuple:
			elems := make([]spec.Type, len(x.Elems))
			for i, el := range x.Elems {
				elems[i] = walk(el)
			}
			out = &spec.TTuple{Elems: elems}
		case *spec.TSeq:
			out = &spec.TSeq{Elem: walk(x.Elem), Low: sub.applyNat(x.Low), High: sub.applyNat(x.High)}
		case *spec.TOption:
			out = &spec.TOption{Elem: walk(x.Elem)}
		case *spec.TResult:
			out = &spec.TResult{Ok: walk(x.Ok), Err: walk(x.Err)}
		case *spec.TLabeled:
			out = spec.WrapLabel(walk(x.Inner), sub.applyLabel(x.Label))
		case *spec.TExists:
			// Preserve capture-avoidance from substMap.applyType for binders.
			out = sub.applyType(x)
		default:
			out = sub.applyType(cur)
		}
		cache[cur] = out
		return out
	}
	return walk(t)
}

func (c *checker) validateSubstitutedRows(t spec.Type, span spec.Span) {
	c.validateSubstitutedRowsVisited(t, span, map[spec.Type]bool{})
}

func (c *checker) validateSubstitutedRowsVisited(t spec.Type, span spec.Span, seen map[spec.Type]bool) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	if t == nil || seen[t] {
		return
	}
	seen[t] = true
	switch x := t.(type) {
	case *spec.TRecord:
		for i := 1; i < len(x.Fields); i++ {
			if x.Fields[i].Name == x.Fields[i-1].Name {
				c.addDiag(spec.NewDiag(
					spec.ErrRow,
					span,
					"duplicate row label %q after row instantiation",
					x.Fields[i].Name,
				))
				break
			}
		}
		for _, f := range x.Fields {
			c.validateSubstitutedRowsVisited(f.Type, span, seen)
		}
	case *spec.TTuple:
		for _, e := range x.Elems {
			c.validateSubstitutedRowsVisited(e, span, seen)
		}
	case *spec.TSeq:
		c.validateSubstitutedRowsVisited(x.Elem, span, seen)
	case *spec.TOption:
		c.validateSubstitutedRowsVisited(x.Elem, span, seen)
	case *spec.TResult:
		c.validateSubstitutedRowsVisited(x.Ok, span, seen)
		c.validateSubstitutedRowsVisited(x.Err, span, seen)
	case *spec.TFn:
		for _, p := range x.Params {
			c.validateSubstitutedRowsVisited(p, span, seen)
		}
		c.validateSubstitutedRowsVisited(x.Ret, span, seen)
	case *spec.TLabeled:
		c.validateSubstitutedRowsVisited(x.Inner, span, seen)
	}
}

func (c *checker) resolveBuiltinType(x *spec.NamedTypeExpr, k *staticEnv, depth int) spec.Type {
	kindType := spec.Kind{Tag: spec.KindType}
	kindData := spec.Kind{Tag: spec.KindData}
	kindNat := spec.Kind{Tag: spec.KindNat}
	kindDim := spec.Kind{Tag: spec.KindDim}
	kindScope := spec.Kind{Tag: spec.KindScope}

	checkArity := func(want int) bool {
		if len(x.Args) != want {
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Span, "%s expects %d static argument(s), got %d", x.Name, want, len(x.Args)))
			return false
		}
		return true
	}

	if c.prof.Target == spec.TargetGoCustody && isGoCustodyForbiddenBuiltinType(x.Name) {
		c.addDiag(spec.NewDiag(spec.ErrTarget, x.Span, "type %q is forbidden under the go_custody target", x.Name))
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
	if spec.IsReservedCustodyType(x.Name) {
		if c.prof.Target != spec.TargetGoCustody {
			c.addDiag(spec.NewDiag(spec.ErrTarget, x.Span, "custody type %q requires the go_custody target", x.Name))
			return &spec.TPrim{Kind: spec.PrimUnit}
		}
		switch x.Name {
		case "ModulusBits":
			checkArity(0)
			return spec.NewRange(spec.NatConst(spec.CustodyMinModulusBits), spec.NatConst(spec.CustodyMaxModulusBits))
		case "Authorities":
			checkArity(0)
			return spec.NewRange(spec.NatConst(spec.CustodyMinAuthorities), spec.NatConst(spec.CustodyMaxAuthorities))
		}
		if cs, ok := spec.LookupCustodyType(x.Name); ok {
			var scope spec.ScopeID
			if cs.Scoped {
				if !checkArity(1) {
					return custodyNominalOrUnit(cs.Name, "")
				}
				sc, okS := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1)
				if !okS || sc.Scope == "" {
					c.addDiag(spec.NewDiag(spec.ErrScope, x.Span, "custody type %s requires an explicit Scope argument", cs.Name))
					return custodyNominalOrUnit(cs.Name, "")
				}
				scope = sc.Scope
			} else {
				checkArity(0)
			}
			return custodyNominalOrUnit(cs.Name, scope)
		}
	}

	switch x.Name {
	case "Unit":
		checkArity(0)
		return &spec.TPrim{Kind: spec.PrimUnit}
	case "Never":
		checkArity(0)
		return &spec.TPrim{Kind: spec.PrimNever}
	case "Bool":
		checkArity(0)
		return &spec.TPrim{Kind: spec.PrimBool}
	case "Token":
		checkArity(0)
		return &spec.TPrim{Kind: spec.PrimToken}
	case "Glyph":
		if !checkArity(1) {
			return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
		}
		sv, ok := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		if !ok {
			return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
		}
		v, isConst := sv.Nat.IsConst()
		if !isConst || (v.Int64() != 16 && v.Int64() != 64) {
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Args[0].Span, "Glyph alphabet must be 16 or 64, got %s", sv.Nat))
			return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
		}
		return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: int(v.Int64())}

	case "UInt":
		checkArity(0)
		return spec.NewUInt()
	case "Share":
		checkArity(0)
		return &spec.TQuantity{Dim: spec.DimBase(spec.DimBasePercent), Low: spec.NatConst(0), High: spec.NatConst(100)}
	case "Range":
		if !checkArity(2) {
			return spec.NewUInt()
		}
		lo, ok1 := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok1 || !ok2 {
			return spec.NewUInt()
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return spec.NewRange(lo.Nat, hi.Nat)
	case "Percent":
		if len(x.Args) == 0 {
			return &spec.TQuantity{Dim: spec.DimBase(spec.DimBasePercent), Low: spec.NatConst(0), High: spec.NatConst(^uint64(0))}
		}
		if !checkArity(2) {
			return &spec.TQuantity{Dim: spec.DimBase(spec.DimBasePercent), Low: spec.NatConst(0), High: spec.NatConst(100)}
		}
		lo, ok1 := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok1 || !ok2 {
			return &spec.TQuantity{Dim: spec.DimBase(spec.DimBasePercent), Low: spec.NatConst(0), High: spec.NatConst(100)}
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return &spec.TQuantity{Dim: spec.DimBase(spec.DimBasePercent), Low: lo.Nat, High: hi.Nat}
	case "Quantity":
		if !checkArity(3) {
			return spec.NewUInt()
		}
		dm, ok0 := c.resolveStaticArg(x.Args[0], kindDim, k, depth+1)
		lo, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		if !ok0 || !ok1 || !ok2 {
			return spec.NewUInt()
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return &spec.TQuantity{Dim: dm.Dim, Low: lo.Nat, High: hi.Nat}

	case "Fin":
		if !checkArity(1) {
			return &spec.TFin{N: spec.NatConst(0)}
		}
		n, ok := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		if !ok {
			return &spec.TFin{N: spec.NatConst(0)}
		}
		return &spec.TFin{N: n.Nat}

	case "Seq":
		if !checkArity(3) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		el, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		lo, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		if !ok0 || !ok1 || !ok2 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return &spec.TSeq{Elem: el.Type, Low: lo.Nat, High: hi.Nat}

	case "Vec":
		if !checkArity(2) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		el, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		n, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok0 || !ok1 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		return &spec.TSeq{Elem: el.Type, Low: n.Nat, High: n.Nat}

	case "Window":
		if !checkArity(2) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		el, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		n, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok0 || !ok1 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		return &spec.TSeq{Elem: el.Type, Low: spec.NatConst(0), High: n.Nat}

	case "NonEmpty":
		if !checkArity(2) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(1), High: spec.NatConst(1)}
		}
		el, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		n, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok0 || !ok1 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(1), High: spec.NatConst(1)}
		}
		c.checkIntervalBounds(spec.NatConst(1), n.Nat, x.Span)
		return &spec.TSeq{Elem: el.Type, Low: spec.NatConst(1), High: n.Nat}

	case "Bytes", "Ascii", "Utf8":
		if !checkArity(2) {
			return &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		lo, ok1 := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok1 || !ok2 {
			return &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		bk := spec.BytesRaw
		if x.Name == "Ascii" {
			bk = spec.BytesAscii
		} else if x.Name == "Utf8" {
			bk = spec.BytesUtf8
		}
		return &spec.TBytes{Kind: bk, Low: lo.Nat, High: hi.Nat}

	case "Text":
		if !checkArity(1) {
			return &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		hi, ok := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		if !ok {
			return &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		return &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: hi.Nat}

	case "Word":
		if !checkArity(3) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		alp, ok0 := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		lo, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		if !ok0 || !ok1 || !ok2 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		av, isConst := alp.Nat.IsConst()
		if !isConst || (av.Int64() != 16 && av.Int64() != 64) {
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Args[0].Span, "Word alphabet must be 16 or 64, got %s", alp.Nat))
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}, Low: lo.Nat, High: hi.Nat}
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return &spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: int(av.Int64())},
			Low:  lo.Nat,
			High: hi.Nat,
		}

	case "Tokens":
		if !checkArity(2) {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimToken}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		lo, ok1 := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		hi, ok2 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok1 || !ok2 {
			return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimToken}, Low: spec.NatConst(0), High: spec.NatConst(0)}
		}
		c.checkIntervalBounds(lo.Nat, hi.Nat, x.Span)
		return &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimToken}, Low: lo.Nat, High: hi.Nat}

	case "Option":
		if !checkArity(1) {
			return &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		}
		el, ok := c.resolveStaticArg(x.Args[0], kindType, k, depth+1)
		if !ok {
			return &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		}
		return &spec.TOption{Elem: el.Type}

	case "Result":
		if !checkArity(2) {
			return &spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimUnit}, Err: &spec.TPrim{Kind: spec.PrimUnit}}
		}
		okT, ok1 := c.resolveStaticArg(x.Args[0], kindType, k, depth+1)
		errT, ok2 := c.resolveStaticArg(x.Args[1], kindType, k, depth+1)
		if !ok1 || !ok2 {
			return &spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimUnit}, Err: &spec.TPrim{Kind: spec.PrimUnit}}
		}
		return &spec.TResult{Ok: okT.Type, Err: errT.Type}

	case "Index":
		if !checkArity(3) {
			return &spec.TIndex{Key: spec.NewUInt(), Value: &spec.TPrim{Kind: spec.PrimUnit}, Cap: spec.NatConst(0)}
		}
		kt, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		vt, ok1 := c.resolveStaticArg(x.Args[1], kindData, k, depth+1)
		capN, ok2 := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		if !ok0 || !ok1 || !ok2 {
			return &spec.TIndex{Key: spec.NewUInt(), Value: &spec.TPrim{Kind: spec.PrimUnit}, Cap: spec.NatConst(0)}
		}
		if !c.typeSatisfiesPredicate(kt.Type, spec.PredOrd) {
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Args[0].Span, "Index key type %s must satisfy Ord", kt.Type))
		}
		return &spec.TIndex{Key: kt.Type, Value: vt.Type, Cap: capN.Nat}

	case "Set":
		if !checkArity(2) {
			return &spec.TSet{Key: spec.NewUInt(), Cap: spec.NatConst(0)}
		}
		kt, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		capN, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		if !ok0 || !ok1 {
			return &spec.TSet{Key: spec.NewUInt(), Cap: spec.NatConst(0)}
		}
		if !c.typeSatisfiesPredicate(kt.Type, spec.PredOrd) {
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Args[0].Span, "Set element type %s must satisfy Ord", kt.Type))
		}
		return &spec.TSet{Key: kt.Type, Cap: capN.Nat}

	case "Tree":
		if !checkArity(3) {
			return &spec.TTree{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Depth: spec.NatConst(0), Nodes: spec.NatConst(0)}
		}
		el, ok0 := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		dp, ok1 := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		nd, ok2 := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		if !ok0 || !ok1 || !ok2 {
			return &spec.TTree{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Depth: spec.NatConst(0), Nodes: spec.NatConst(0)}
		}
		return &spec.TTree{Elem: el.Type, Depth: dp.Nat, Nodes: nd.Nat}

	case "Instant":
		if !checkArity(1) {
			return &spec.TInstant{}
		}
		sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1)
		if !ok {
			return &spec.TInstant{}
		}
		return &spec.TInstant{Clock: sc.Scope}

	case "Ref":
		r := &spec.TRef{Low: spec.NatConst(0), High: spec.NatConst(uint64(c.prof.Wire.StreamSymbols))}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				r.Circuit = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			r.FrameID = staticArgRawName(x.Args[1])
		}
		if len(x.Args) >= 3 {
			r.Sender = staticArgRawName(x.Args[2])
		}
		if len(x.Args) >= 4 {
			r.Kind = staticArgRawName(x.Args[3])
		}
		if len(x.Args) >= 6 {
			if lo, ok := c.resolveStaticArg(x.Args[4], kindNat, k, depth+1); ok {
				r.Low = lo.Nat
			}
			if hi, ok := c.resolveStaticArg(x.Args[5], kindNat, k, depth+1); ok {
				r.High = hi.Nat
			}
		}
		return r

	case "Answer":
		a := &spec.TAnswer{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				a.Circuit = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			a.FrameID = staticArgRawName(x.Args[1])
		}
		if len(x.Args) >= 3 {
			a.Peer = staticArgRawName(x.Args[2])
		}
		return a

	case "Tail":
		tl := &spec.TTail{AccLen: spec.NatConst(0)}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				tl.Circuit = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			tl.Sender = staticArgRawName(x.Args[1])
		}
		if len(x.Args) >= 3 {
			tl.FrameID = staticArgRawName(x.Args[2])
		}
		if len(x.Args) >= 4 {
			if n, ok := c.resolveStaticArg(x.Args[3], kindNat, k, depth+1); ok {
				tl.AccLen = n.Nat
			}
		}
		return tl

	case "Endpoint":
		ep := &spec.TEndpoint{}
		switch len(x.Args) {
		case 0:
			return ep
		case 2:
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				ep.Circuit = sc.Scope
			}
			ep.State = staticArgRawName(x.Args[1])
		case 3:
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				ep.Circuit = sc.Scope
			}
			ep.Protocol = staticArgRawName(x.Args[1])
			if sv, ok := c.resolveStaticArg(x.Args[2], spec.Kind{Tag: spec.KindState, Protocol: ep.Protocol}, k, depth+1); ok {
				ep.State = sv.State
			}
		case 4:
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				ep.Circuit = sc.Scope
			}
			ep.Protocol = staticArgRawName(x.Args[1])
			ep.Role = staticArgRawName(x.Args[2])
			if sv, ok := c.resolveStaticArg(x.Args[3], spec.Kind{Tag: spec.KindState, Protocol: ep.Protocol}, k, depth+1); ok {
				ep.State = sv.State
			}
		default:
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Span, "Endpoint expects 2 to 4 static arguments, got %d", len(x.Args)))
		}
		return ep

	case "Actor":
		ac := &spec.TActor{Mode: "serial"}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				ac.Mesh = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			ac.Role = staticArgRawName(x.Args[1])
		}
		if len(x.Args) >= 3 {
			ac.Mode = staticArgRawName(x.Args[2])
		}
		return ac

	case "Ticket":
		tk := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		switch len(x.Args) {
		case 0:
			return tk
		case 1:
			if pt, ok := c.resolveStaticArg(x.Args[0], kindType, k, depth+1); ok {
				tk.Payload = pt.Type
			}
		case 2:
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				tk.Mesh = sc.Scope
			}
			if pt, ok := c.resolveStaticArg(x.Args[1], kindType, k, depth+1); ok {
				tk.Payload = pt.Type
			}
		case 5:
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				tk.Mesh = sc.Scope
			}
			tk.ID = staticArgRawName(x.Args[1])
			tk.From = staticArgRawName(x.Args[2])
			tk.To = staticArgRawName(x.Args[3])
			if pt, ok := c.resolveStaticArg(x.Args[4], kindType, k, depth+1); ok {
				tk.Payload = pt.Type
			}
		default:
			c.addDiag(spec.NewDiag(spec.ErrKind, x.Span, "Ticket expects 0, 1, 2, or 5 static arguments, got %d", len(x.Args)))
		}
		return tk

	case "Round":
		rd := &spec.TRound{N: spec.NatConst(0), Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		if len(x.Args) == 6 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				rd.Mesh = sc.Scope
			}
			rd.ID = staticArgRawName(x.Args[1])
			rd.From = staticArgRawName(x.Args[2])
			rd.Pool = staticArgRawName(x.Args[3])
			if n, ok := c.resolveStaticArg(x.Args[4], kindNat, k, depth+1); ok {
				rd.N = n.Nat
			}
			if pt, ok := c.resolveStaticArg(x.Args[5], kindType, k, depth+1); ok {
				rd.Payload = pt.Type
			}
		} else if len(x.Args) == 2 {
			if n, ok := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1); ok {
				rd.N = n.Nat
			}
			if pt, ok := c.resolveStaticArg(x.Args[1], kindType, k, depth+1); ok {
				rd.Payload = pt.Type
			}
		}
		return rd

	case "Reply":
		rp := &spec.TReply{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		if len(x.Args) == 5 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				rp.Mesh = sc.Scope
			}
			rp.ID = staticArgRawName(x.Args[1])
			rp.From = staticArgRawName(x.Args[2])
			rp.To = staticArgRawName(x.Args[3])
			if pt, ok := c.resolveStaticArg(x.Args[4], kindType, k, depth+1); ok {
				rp.Payload = pt.Type
			}
		} else if len(x.Args) == 1 {
			if pt, ok := c.resolveStaticArg(x.Args[0], kindType, k, depth+1); ok {
				rp.Payload = pt.Type
			}
		}
		return rp

	case "Tally":
		tl := &spec.TTally{N: spec.NatConst(0)}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				tl.RoundID = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			if n, ok := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1); ok {
				tl.N = n.Nat
			}
		}
		return tl

	case "WritePermit", "CommitPermit", "SendPermit", "ReleasePermit":
		if c.prof.Target == spec.TargetGoCustody && len(x.Args) == 0 {
			c.addDiag(spec.NewDiag(spec.ErrScope, x.Span, "%s requires an explicit Scope argument under go_custody", x.Name))
		}
		pm := &spec.TPermit{Kind: x.Name, Audience: spec.PublicLabel()}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				pm.Scope = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			if lb, ok := c.resolveStaticArg(x.Args[1], spec.Kind{Tag: spec.KindLabel}, k, depth+1); ok {
				pm.Audience = lb.Label
			}
		}
		return pm

	case "Writer":
		w := &spec.TWriter{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				w.Scope = sc.Scope
			}
		}
		return w
	case "Owner":
		o := &spec.TOwner{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				o.Scope = sc.Scope
			}
		}
		return o
	case "Start":
		s := &spec.TStart{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				s.Scope = sc.Scope
			}
		}
		return s
	case "Proposal":
		p := &spec.TProposal{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				p.Scope = sc.Scope
			}
		}
		return p
	case "Head":
		h := &spec.THead{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				h.Scope = sc.Scope
			}
		}
		return h
	case "Credential":
		cr := &spec.TCredential{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				cr.Scope = sc.Scope
			}
		}
		return cr
	case "Reservation":
		rs := &spec.TReservation{}
		if len(x.Args) >= 1 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				rs.PlanID = sc.Scope
			}
		}
		if len(x.Args) >= 2 {
			if n, ok := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1); ok {
				if v, isConst := n.Nat.IsConst(); isConst && v.IsUint64() {
					rs.Cap = v.Uint64()
				}
			}
		}
		return rs

	case "Snapshot":
		sn := &spec.TSnapshot{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		if len(x.Args) == 3 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				sn.Scope = sc.Scope
			}
			sn.Rev = staticArgRawName(x.Args[1])
			if el, ok := c.resolveStaticArg(x.Args[2], kindType, k, depth+1); ok {
				sn.Elem = el.Type
			}
		}
		return sn

	case "Patch":
		pt := &spec.TPatch{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		if len(x.Args) == 4 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				pt.Scope = sc.Scope
			}
			pt.From = staticArgRawName(x.Args[1])
			pt.To = staticArgRawName(x.Args[2])
			if el, ok := c.resolveStaticArg(x.Args[3], kindType, k, depth+1); ok {
				pt.Elem = el.Type
			}
		}
		return pt

	case "Event":
		ev := &spec.TEvent{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		if len(x.Args) == 3 {
			if sc, ok := c.resolveStaticArg(x.Args[0], kindScope, k, depth+1); ok {
				ev.Scope = sc.Scope
			}
			ev.ID = staticArgRawName(x.Args[1])
			if el, ok := c.resolveStaticArg(x.Args[2], kindType, k, depth+1); ok {
				ev.Elem = el.Type
			}
		}
		return ev

	case "SourceScore", "Performance", "PayloadScore", "Mix":
		checkArity(0)
		return &spec.TAudio{Kind: x.Name}
	case "PCM":
		if !checkArity(3) {
			return &spec.TAudio{Kind: "PCM", Rate: spec.NatConst(32000), Channels: spec.NatConst(2), Frames: spec.NatConst(0)}
		}
		rt, _ := c.resolveStaticArg(x.Args[0], kindNat, k, depth+1)
		ch, _ := c.resolveStaticArg(x.Args[1], kindNat, k, depth+1)
		fr, _ := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		return &spec.TAudio{Kind: "PCM", Rate: rt.Nat, Channels: ch.Nat, Frames: fr.Nat}

	case "Codec":
		if !checkArity(4) {
			return &spec.TCodec{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Alphabet: &spec.TPrim{Kind: spec.PrimToken}}
		}
		el, _ := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		al, _ := c.resolveStaticArg(x.Args[1], kindType, k, depth+1)
		lo, _ := c.resolveStaticArg(x.Args[2], kindNat, k, depth+1)
		hi, _ := c.resolveStaticArg(x.Args[3], kindNat, k, depth+1)
		return &spec.TCodec{Elem: el.Type, Alphabet: al.Type, Low: lo.Nat, High: hi.Nat}

	case "Preserved":
		if !checkArity(2) {
			return &spec.TPreserved{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		}
		el, _ := c.resolveStaticArg(x.Args[0], kindData, k, depth+1)
		return &spec.TPreserved{Elem: el.Type, DescID: staticArgRawName(x.Args[1])}

	case "DecodedEvent":
		kind := ""
		if len(x.Args) >= 1 {
			kind = staticArgRawName(x.Args[0])
		}
		return &spec.TDecodedEvent{Kind: kind}

	case "SimulatedReceipt":
		kind := ""
		if len(x.Args) >= 1 {
			kind = staticArgRawName(x.Args[0])
		}
		return &spec.TSimulatedReceipt{Kind: kind}

	case "RangeError", "DecodeFault", "CommitError", "Refusal", "Lesson",
		"CaptureDecision", "VerifiedEvent", "Written", "Interrupted", "Sealed", "Partial", "Line":
		// Built-in prelude nominal types when not explicitly declared in module.
		return builtinNominalType(x.Name)
	}

	c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "unknown type %q", x.Name))
	return &spec.TPrim{Kind: spec.PrimUnit}
}

func builtinNominalType(name string) *spec.TNominal {
	derives := map[spec.PredicateKind]bool{
		spec.PredData: true,
		spec.PredCopy: true,
		spec.PredDrop: true,
		spec.PredEq:   true,
	}
	use := spec.UseReusable
	if name == "VerifiedEvent" || name == "Written" || name == "Interrupted" || name == "Sealed" || name == "Partial" {
		derives = map[spec.PredicateKind]bool{}
		if name == "Written" {
			use = spec.UseLinear
		}
	}
	return &spec.TNominal{
		ID:      spec.NominalID{Module: "prelude", Name: name},
		Opaque:  name == "Line",
		Derives: derives,
		Use:     use,
	}
}

func (c *checker) checkIntervalBounds(lo, hi spec.NatExpr, span spec.Span) {
	if !lo.CheckCoeffBits(c.prof.MaxCoeffBits) || !hi.CheckCoeffBits(c.prof.MaxCoeffBits) {
		c.addDiag(spec.NewDiag(spec.ErrLimit, span, "interval coefficient exceeds %d bits", c.prof.MaxCoeffBits))
		return
	}
	if !isValidUInt64Bound(lo) || !isValidUInt64Bound(hi) {
		c.addDiag(spec.NewDiag(spec.ErrBound, span, "interval bound out of UInt64 range 0..2^64-1"))
		return
	}
	lv, lok := lo.IsConst()
	hv, hok := hi.IsConst()
	if lok && hok && lv.Cmp(hv) > 0 {
		c.addDiag(spec.NewDiag(spec.ErrBound, span, "invalid interval: lower bound %s exceeds upper bound %s", lv, hv))
	}
}
