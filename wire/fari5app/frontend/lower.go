package frontend

import (
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Lower performs symbol resolution, generic specialization, type/effect/bound checking,
// closure defunctionalization, P2 await continuation extraction, lowering into *ir.Program,
// and independent verification via ir.Verify.
func Lower(f *File) (*ir.Program, ir.DiagList) {
	if f == nil {
		return nil, ir.DiagList{ir.NewDiag(ir.ErrSyntax, ir.Span{}, "cannot lower nil File")}
	}
	l := &lowerer{
		file:          f,
		prog:          ir.NewProgram(f.Module),
		astTypes:      make(map[string]TypeDecl, len(f.Types)),
		genericTypes:  make(map[string]TypeDecl),
		monoTypes:     make(map[string]string),
		variantOwner:  make(map[string][]string),
		arenaElems:    make(map[string]*ir.Type),
		fnDecls:       make(map[string]FuncDecl, len(f.Functions)),
		effectDecls:   make(map[string]EffectDecl, len(f.Effects)),
		actorDecls:    make(map[string]ActorDecl, len(f.Actors)),
		closureTags:   make(map[string]int),
	}
	l.prog.Source = f.Source
	l.applyProfile()
	l.lowerImports()
	l.indexDecls()
	l.lowerTypeDecls()
	l.lowerEffectDecls()
	l.lowerFuncSignatures()
	l.lowerActorSignatures()
	l.lowerFuncBodies()
	l.lowerStateMachine()
	l.lowerActorsAndSupervisors()
	l.lowerP4ToP7Specs()

	if l.diags.HasErrors() {
		return l.prog, l.diags.Sort()
	}
	if _, vdiags := ir.Verify(l.prog); vdiags.HasErrors() {
		l.diags.Add(vdiags...)
		return l.prog, l.diags.Sort()
	}
	return l.prog, nil
}

type lowerer struct {
	file         *File
	prog         *ir.Program
	diags        ir.DiagList
	astTypes     map[string]TypeDecl
	genericTypes map[string]TypeDecl
	monoTypes    map[string]string // mangled key -> specialized type name
	variantOwner map[string][]string
	arenaElems   map[string]*ir.Type
	fnDecls      map[string]FuncDecl
	effectDecls  map[string]EffectDecl
	actorDecls   map[string]ActorDecl
	closureTags  map[string]int
	awaitCounter int
	autoConts    []ir.ContinuationDecl
}

func (l *lowerer) addErr(code ir.DiagCode, sp ir.Span, format string, args ...any) {
	l.diags.Add(ir.NewDiag(code, sp, format, args...))
}

func (l *lowerer) applyProfile() {
	if l.file.Profile == nil {
		return
	}
	pr := l.file.Profile
	if pr.Name != "" {
		l.prog.Profile.Name = pr.Name
	}
	if pr.MaxLoopSteps != nil {
		l.prog.Profile.MaxLoopSteps = *pr.MaxLoopSteps
	}
	if pr.MaxAllocBytes != nil {
		l.prog.Profile.MaxAllocBytes = *pr.MaxAllocBytes
	}
	if pr.MaxCallDepth != nil {
		l.prog.Profile.MaxCallDepth = *pr.MaxCallDepth
	}
	if pr.MaxTypeNodes != nil {
		l.prog.Profile.MaxTypeNodes = *pr.MaxTypeNodes
	}
	if pr.MaxActors != nil {
		l.prog.Profile.MaxActors = *pr.MaxActors
	}
	if pr.MaxPendingTickets != nil {
		l.prog.Profile.MaxPendingTickets = *pr.MaxPendingTickets
	}
	if pr.AllowFloat64 != nil {
		l.prog.Profile.AllowFloat64 = *pr.AllowFloat64
	}
	if pr.FloatNaN != "" {
		l.prog.Profile.Float64.NaN = pr.FloatNaN
	}
	if pr.FloatInf != "" {
		l.prog.Profile.Float64.Inf = pr.FloatInf
	}
	if pr.FloatRounding != "" {
		l.prog.Profile.Float64.Rounding = pr.FloatRounding
	}
	if pr.RequireSerializableCheckpoints != nil {
		l.prog.Profile.RequireSerializableCheckpoints = *pr.RequireSerializableCheckpoints
	}
}

func (l *lowerer) lowerImports() {
	for _, imp := range l.file.Imports {
		l.prog.Imports = append(l.prog.Imports, ir.ImportPin{
			Module:          imp.Module,
			InterfaceDigest: imp.InterfaceDigest,
			SourceDigest:    imp.SourceDigest,
			Span:            imp.Span,
		})
	}
}

func (l *lowerer) indexDecls() {
	for _, td := range l.file.Types {
		if prev, dup := l.astTypes[td.Name]; dup {
			l.diags.Add(ir.NewDiag(ir.ErrKind, td.Span, "duplicate type declaration %q", td.Name).WithRelated(prev.Span, "previously declared here"))
			continue
		}
		l.astTypes[td.Name] = td
		if len(td.Params) > 0 {
			l.genericTypes[td.Name] = td
		}
		if td.Kind == DeclChoice && len(td.Params) == 0 {
			for _, v := range td.Variants {
				l.variantOwner[v.Name] = append(l.variantOwner[v.Name], td.Name)
			}
		}
	}
	for _, ef := range l.file.Effects {
		l.effectDecls[ef.Name] = ef
	}
	for _, fn := range l.file.Functions {
		l.fnDecls[fn.Name] = fn
	}
	for _, a := range l.file.Actors {
		l.actorDecls[a.Name] = a
	}
}

func (l *lowerer) lowerTypeDecls() {
	// Pre-register arena element types so Ref<arenaName> resolves cleanly.
	for _, td := range l.file.Types {
		if td.Kind == DeclArena {
			l.arenaElems[td.Name] = l.lowerType(td.ArenaElem, nil)
		}
	}
	for _, td := range l.file.Types {
		// Generic type templates are specialized on demand into concrete TypeDecls.
		if len(td.Params) > 0 {
			continue
		}
		body := l.lowerTypeDeclBody(td, nil)
		l.prog.Types = append(l.prog.Types, ir.TypeDecl{
			Name:   td.Name,
			Export: td.Export,
			Opaque: td.Opaque,
			Body:   body,
			Span:   td.Span,
		})
	}
}

func (l *lowerer) lowerTypeDeclBody(td TypeDecl, subst map[string]*ir.Type) *ir.Type {
	switch td.Kind {
	case DeclAlias:
		return l.lowerType(td.Body, subst)
	case DeclArena:
		el := l.lowerType(td.ArenaElem, subst)
		t := ir.TArena(td.Name, el, td.ArenaMax)
		t.Span = td.Span
		return t
	case DeclRecord:
		fields := make([]ir.FieldDecl, 0, len(td.Fields))
		for _, fl := range td.Fields {
			fields = append(fields, ir.FieldDecl{
				Name:          fl.Name,
				Type:          l.lowerType(fl.Type, subst),
				JsonName:      fl.JsonName,
				OmitIfMissing: fl.OmitIfMissing,
				Span:          fl.Span,
			})
		}
		t := ir.TRecord("", fields...)
		t.Span = td.Span
		return t
	case DeclChoice:
		variants := make([]ir.VariantDecl, 0, len(td.Variants))
		nextTag := uint32(1)
		for _, v := range td.Variants {
			tag := v.Tag
			if tag == 0 {
				tag = nextTag
			}
			nextTag = tag + 1
			fields := make([]ir.FieldDecl, 0, len(v.Fields))
			for _, fl := range v.Fields {
				fields = append(fields, ir.FieldDecl{
					Name: fl.Name,
					Type: l.lowerType(fl.Type, subst),
					Span: fl.Span,
				})
			}
			variants = append(variants, ir.VariantDecl{
				Name:   v.Name,
				Tag:    tag,
				Fields: fields,
				Span:   v.Span,
			})
		}
		t := ir.TChoice("", variants...)
		t.Span = td.Span
		return t
	default:
		return ir.TUnit()
	}
}

func (l *lowerer) monomorphizeGenericType(name string, argTypes []*ir.Type, sp ir.Span) *ir.Type {
	tmpl, ok := l.genericTypes[name]
	if !ok {
		return ir.TNamed(name, argTypes...)
	}
	if len(tmpl.Params) != len(argTypes) {
		l.addErr(ir.ErrType, sp, "generic type %q expects %d type argument(s), got %d", name, len(tmpl.Params), len(argTypes))
		return ir.TNamed(name)
	}
	parts := make([]string, len(argTypes))
	for i, a := range argTypes {
		parts[i] = sanitizeTypeName(a.String())
	}
	key := name + "__" + strings.Join(parts, "_")
	if specName, exists := l.monoTypes[key]; exists {
		t := ir.TNamed(specName)
		t.Span = sp
		return t
	}
	l.monoTypes[key] = key
	subst := make(map[string]*ir.Type, len(tmpl.Params))
	for i, p := range tmpl.Params {
		subst[p] = argTypes[i]
	}
	specDecl := tmpl
	specDecl.Name = key
	specDecl.Params = nil
	body := l.lowerTypeDeclBody(specDecl, subst)
	l.prog.Types = append(l.prog.Types, ir.TypeDecl{
		Name:   key,
		Export: tmpl.Export,
		Opaque: tmpl.Opaque,
		Body:   body,
		Span:   tmpl.Span,
	})
	t := ir.TNamed(key)
	t.Span = sp
	return t
}

func sanitizeTypeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func (l *lowerer) lowerType(te *TypeExpr, subst map[string]*ir.Type) *ir.Type {
	if te == nil {
		return ir.TUnit()
	}
	var out *ir.Type
	if te.IsTuple {
		elems := make([]*ir.Type, len(te.TupleElems))
		for i, e := range te.TupleElems {
			elems[i] = l.lowerType(e, subst)
		}
		out = ir.TTuple(elems...)
		out.Span = te.Span
		if te.Use != "" {
			out.Use = te.Use
		}
		return out
	}
	if te.IsClosure {
		params := make([]*ir.Type, len(te.Params))
		for i, p := range te.Params {
			params[i] = l.lowerType(p, subst)
		}
		ret := l.lowerType(te.Return, subst)
		out = ir.TClosure("", params, ret, ir.NewEffectRow(te.Effects...), 0, te.Once)
		out.Span = te.Span
		if te.Use != "" {
			out.Use = te.Use
		}
		return out
	}
	if subst != nil {
		if rep, ok := subst[te.Name]; ok && len(te.Args) == 0 && len(te.Nums) == 0 {
			cp := *rep
			cp.Span = te.Span
			if te.Use != "" {
				cp.Use = te.Use
			}
			return &cp
		}
	}

	switch te.Name {
	case "Unit":
		out = ir.TUnit()
	case "Never":
		out = ir.TNever()
	case "Bool":
		out = ir.TBool()
	case "Int8":
		out = ir.TInt8()
	case "Int16":
		out = ir.TInt16()
	case "Int32":
		out = ir.TInt32()
	case "Int64":
		out = ir.TInt64()
	case "UInt8":
		out = ir.TUInt8()
	case "UInt16":
		out = ir.TUInt16()
	case "UInt32":
		out = ir.TUInt32()
	case "UInt64":
		out = ir.TUInt64()
	case "Fixed":
		var scale, prec uint8
		rounding := ir.RoundHalfEven
		if len(te.Nums) >= 1 {
			scale = uint8(te.Nums[0])
		}
		if len(te.Nums) >= 2 {
			prec = uint8(te.Nums[1])
		}
		if len(te.Labels) >= 1 {
			rounding = ir.RoundingMode(te.Labels[0])
		}
		out = ir.TFixed(scale, prec, rounding)
	case "Float64":
		pol := l.prog.Profile.Float64
		if len(te.Labels) >= 1 {
			pol.NaN = ir.NaNPolicy(te.Labels[0])
		}
		if len(te.Labels) >= 2 {
			pol.Inf = ir.InfPolicy(te.Labels[1])
		}
		if len(te.Labels) >= 3 {
			pol.Rounding = ir.RoundingMode(te.Labels[2])
		}
		out = ir.TFloat64(pol)
	case "Timestamp":
		var unit ir.TimeUnit
		if len(te.Labels) >= 1 {
			unit = ir.TimeUnit(te.Labels[0])
		}
		out = ir.TTimestamp(unit)
	case "Duration":
		var unit ir.TimeUnit
		if len(te.Labels) >= 1 {
			unit = ir.TimeUnit(te.Labels[0])
		}
		out = ir.TDuration(unit)
	case "Utf8":
		var minB, maxB uint64
		if len(te.Nums) == 1 {
			maxB = te.Nums[0]
		} else if len(te.Nums) >= 2 {
			minB, maxB = te.Nums[0], te.Nums[1]
		}
		out = ir.TUtf8(minB, maxB)
	case "Bytes":
		var minB, maxB uint64
		if len(te.Nums) == 1 {
			maxB = te.Nums[0]
		} else if len(te.Nums) >= 2 {
			minB, maxB = te.Nums[0], te.Nums[1]
		}
		out = ir.TBytes(minB, maxB)
	case "Seq":
		var elem *ir.Type
		if len(te.Args) >= 1 {
			elem = l.lowerType(te.Args[0], subst)
		}
		var minL, maxL uint64
		if len(te.Nums) == 1 {
			maxL = te.Nums[0]
		} else if len(te.Nums) >= 2 {
			minL, maxL = te.Nums[0], te.Nums[1]
		}
		out = ir.TSeq(elem, minL, maxL)
	case "Map":
		var k, v *ir.Type
		if len(te.Args) >= 2 {
			k = l.lowerType(te.Args[0], subst)
			v = l.lowerType(te.Args[1], subst)
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TMap(k, v, mx)
	case "Set":
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TSet(el, mx)
	case "Queue":
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TQueue(el, mx)
	case "PQueue":
		var el, prio *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		if len(te.Args) >= 2 {
			prio = l.lowerType(te.Args[1], subst)
		}
		ord := ir.OrderAsc
		if len(te.Labels) >= 1 {
			ord = ir.SortOrder(te.Labels[0])
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TPQueue(el, prio, ord, mx)
	case "Arena":
		var aName string
		if len(te.Labels) >= 1 {
			aName = te.Labels[0]
		}
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TArena(aName, el, mx)
	case "Ref":
		var aName string
		if len(te.Labels) >= 1 {
			aName = te.Labels[0]
		}
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		} else if aEl, ok := l.arenaElems[aName]; ok {
			el = aEl
		} else if _, ok := l.astTypes[aName]; ok {
			el = ir.TNamed(aName)
		}
		out = ir.TRef(aName, el)
	case "Option":
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		out = ir.TOption(el)
	case "Result":
		var okT, errT *ir.Type
		if len(te.Args) >= 1 {
			okT = l.lowerType(te.Args[0], subst)
		}
		if len(te.Args) >= 2 {
			errT = l.lowerType(te.Args[1], subst)
		}
		out = ir.TResult(okT, errT)
	case "JsonValue":
		var d, n uint64
		if len(te.Nums) >= 2 {
			d, n = te.Nums[0], te.Nums[1]
		}
		out = ir.TJsonValue(d, n)
	case "JsonPresence":
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		out = ir.TJsonPresence(el)
	case "Ticket":
		var effName string
		if len(te.Labels) >= 1 {
			effName = te.Labels[0]
		}
		var resT *ir.Type
		if len(te.Args) >= 1 {
			resT = l.lowerType(te.Args[0], subst)
		}
		out = ir.TTicket(effName, resT)
	case "ActorRef":
		var aName string
		if len(te.Labels) >= 1 {
			aName = te.Labels[0]
		}
		var msgT, repT *ir.Type
		if len(te.Args) >= 2 {
			msgT = l.lowerType(te.Args[0], subst)
			repT = l.lowerType(te.Args[1], subst)
		}
		out = ir.TActorRef(aName, msgT, repT)
	case "Continuation":
		var cid string
		if len(te.Labels) >= 1 {
			cid = te.Labels[0]
		}
		var resT *ir.Type
		if len(te.Args) >= 1 {
			resT = l.lowerType(te.Args[0], subst)
		}
		out = ir.TContinuation(cid, resT)
	case "Channel":
		var el *ir.Type
		if len(te.Args) >= 1 {
			el = l.lowerType(te.Args[0], subst)
		}
		var mx uint64
		if len(te.Nums) >= 1 {
			mx = te.Nums[0]
		}
		out = ir.TChannel(el, mx)
	case "HostHandle":
		kind := "host"
		if len(te.Labels) >= 1 {
			kind = te.Labels[0]
		}
		out = ir.THostHandle(kind)
	default:
		if len(te.Args) > 0 {
			argTypes := make([]*ir.Type, len(te.Args))
			for i, a := range te.Args {
				argTypes[i] = l.lowerType(a, subst)
			}
			if _, isGen := l.genericTypes[te.Name]; isGen {
				return l.monomorphizeGenericType(te.Name, argTypes, te.Span)
			}
			out = ir.TNamed(te.Name, argTypes...)
		} else if te.Use != "" && l.prog.LookupType(te.Name) == nil && l.astTypes[te.Name].Name == "" {
			out = ir.TVar(te.Name, te.Use)
		} else {
			out = ir.TNamed(te.Name)
		}
	}
	out.Span = te.Span
	if te.Use != "" {
		out.Use = te.Use
	}
	return out
}

func (l *lowerer) resolveType(t *ir.Type) *ir.Type {
	seen := map[string]bool{}
	for t != nil && t.Kind == ir.TypeNamed && !seen[t.Name] {
		seen[t.Name] = true
		td := l.prog.LookupType(t.Name)
		if td == nil || td.Body == nil || td.Opaque {
			break
		}
		t = td.Body
	}
	return t
}

func (l *lowerer) lowerEffectDecls() {
	for _, ef := range l.file.Effects {
		l.prog.Effects = append(l.prog.Effects, ir.EffectDecl{
			Name:               ef.Name,
			Kind:               ef.Kind,
			RequestType:        l.lowerType(ef.RequestType, nil),
			ResultType:         l.lowerType(ef.ResultType, nil),
			RequiredCapability: ef.RequiredCapability,
			MaxCalls:           ef.MaxCalls,
			MaxRequestBytes:    ef.MaxRequestBytes,
			MaxResultBytes:     ef.MaxResultBytes,
			DeadlineMS:         ef.DeadlineMS,
			Retry:              ef.Retry,
			Delivery:           ef.Delivery,
			CompensatingEffect: ef.CompensatingEffect,
			Idempotent:         ef.Idempotent,
			Span:               ef.Span,
		})
	}
}

func (l *lowerer) lowerFuncSignatures() {
	for _, fn := range l.file.Functions {
		params := make([]ir.ParamDecl, 0, len(fn.Params))
		for _, p := range fn.Params {
			params = append(params, ir.ParamDecl{
				Name: p.Name,
				Type: l.lowerType(p.Type, nil),
				Span: p.Span,
			})
		}
		l.prog.Functions = append(l.prog.Functions, ir.FuncDecl{
			Name:       fn.Name,
			Export:     fn.Export,
			IsDecision: fn.IsDecision,
			Params:     params,
			Return:     l.lowerType(fn.Return, nil),
			Effects:    ir.NewEffectRow(fn.Effects...),
			MaxWork:    fn.MaxWork,
			Span:       fn.Span,
		})
	}
}

func (l *lowerer) lowerActorSignatures() {
	for _, a := range l.file.Actors {
		l.prog.Actors = append(l.prog.Actors, ir.ActorDecl{
			Name:            a.Name,
			Export:          a.Export,
			StateType:       l.lowerType(a.StateType, nil),
			MessageType:     l.lowerType(a.MessageType, nil),
			ReplyType:       l.lowerType(a.ReplyType, nil),
			MailboxLimit:    a.MailboxLimit,
			Backpressure:    a.Backpressure,
			PerSenderOrder:  a.PerSenderOrder,
			RestartEpochPin: a.RestartEpochPin,
			Effects:         ir.NewEffectRow(a.Effects...),
			Budget:          a.Budget,
			Span:            a.Span,
		})
	}
}

func (l *lowerer) lowerFuncBodies() {
	for i, fn := range l.file.Functions {
		l.awaitCounter = 0
		irFn := &l.prog.Functions[i]
		sc := newLowerScope(irFn.Name, irFn.Return, irFn.Effects)
		for _, p := range irFn.Params {
			sc.bind(p.Name, p.Type, false, p.Span)
		}
		if l.file.StateMachine != nil && l.file.StateMachine.StepFn == fn.Name {
			sc.recordAwaitConts = true
		}
		body, _ := l.lowerBlockAsExpr(sc, fn.Body, irFn.Return)
		irFn.Body = body
	}
}

func (l *lowerer) nextClosureTag(scopeName string) string {
	l.closureTags[scopeName]++
	return fmt.Sprintf("cl_%s_%d", scopeName, l.closureTags[scopeName])
}

func (l *lowerer) estimateTypeBytes(t *ir.Type, seen map[string]bool) uint64 {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case ir.TypeUnit, ir.TypeNever:
		return 0
	case ir.TypeBool, ir.TypeInt8, ir.TypeUInt8:
		return 1
	case ir.TypeInt16, ir.TypeUInt16:
		return 2
	case ir.TypeInt32, ir.TypeUInt32:
		return 4
	case ir.TypeInt64, ir.TypeUInt64, ir.TypeFloat64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration, ir.TypeRef:
		return 8
	case ir.TypeUtf8, ir.TypeBytes:
		return t.Max
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypePQueue, ir.TypeArena:
		el := l.estimateTypeBytes(t.Elem, seen)
		if el == 0 {
			el = 1
		}
		return t.Max * el
	case ir.TypeMap:
		kv := l.estimateTypeBytes(t.Key, seen) + l.estimateTypeBytes(t.Elem, seen)
		if kv == 0 {
			kv = 8
		}
		return t.Max * kv
	case ir.TypeTuple:
		var tot uint64
		for _, e := range t.Elems {
			tot += l.estimateTypeBytes(e, seen)
		}
		return tot
	case ir.TypeRecord:
		var tot uint64
		for _, fl := range t.Fields {
			tot += l.estimateTypeBytes(fl.Type, seen)
		}
		return tot
	case ir.TypeChoice:
		var best uint64
		for _, v := range t.Variants {
			var cur uint64 = 4
			for _, fl := range v.Fields {
				cur += l.estimateTypeBytes(fl.Type, seen)
			}
			if cur > best {
				best = cur
			}
		}
		return best
	case ir.TypeNamed:
		if seen[t.Name] {
			return 8
		}
		if td := l.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			defer delete(seen, t.Name)
			return l.estimateTypeBytes(td.Body, seen)
		}
		return 8
	default:
		return 8
	}
}

func (l *lowerer) containsHostHandle(t *ir.Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case ir.TypeHostHandle:
		return true
	case ir.TypeNamed:
		if seen[t.Name] {
			return false
		}
		if td := l.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			defer delete(seen, t.Name)
			return l.containsHostHandle(td.Body, seen)
		}
		return false
	case ir.TypeTuple:
		for _, e := range t.Elems {
			if l.containsHostHandle(e, seen) {
				return true
			}
		}
	case ir.TypeRecord:
		for _, f := range t.Fields {
			if l.containsHostHandle(f.Type, seen) {
				return true
			}
		}
	case ir.TypeChoice:
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if l.containsHostHandle(f.Type, seen) {
					return true
				}
			}
		}
	case ir.TypeOption, ir.TypeJsonPresence, ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypeArena, ir.TypeRef, ir.TypeTicket, ir.TypeContinuation, ir.TypeChannel:
		return l.containsHostHandle(t.Elem, seen)
	case ir.TypePQueue:
		return l.containsHostHandle(t.Elem, seen) || l.containsHostHandle(t.Priority, seen)
	case ir.TypeMap:
		return l.containsHostHandle(t.Key, seen) || l.containsHostHandle(t.Elem, seen)
	case ir.TypeResult:
		return l.containsHostHandle(t.Elem, seen) || l.containsHostHandle(t.Err, seen)
	case ir.TypeActorRef:
		return l.containsHostHandle(t.Msg, seen) || l.containsHostHandle(t.Reply, seen)
	}
	return false
}

func (l *lowerer) typeDiscipline(t *ir.Type, seen map[string]bool) ir.UseDiscipline {
	if t == nil {
		return ir.UseReusable
	}
	if t.Use != "" {
		return t.Use
	}
	switch t.Kind {
	case ir.TypeTicket, ir.TypeHostHandle:
		return ir.UseLinear
	case ir.TypeClosure:
		if t.Once {
			return ir.UseLinear
		}
		return ir.UseReusable
	case ir.TypeNamed:
		if seen[t.Name] {
			return ir.UseReusable
		}
		if td := l.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			defer delete(seen, t.Name)
			return l.typeDiscipline(td.Body, seen)
		}
	}
	return t.Discipline()
}

func sortedStrings(in []string) []string {
	cp := append([]string(nil), in...)
	sort.Strings(cp)
	return cp
}
