package interp

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/bits"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (rt *Runtime) evalPrim(e *spec.IRPrim) (stepOutcome, error) {
	// Debit primitive work table cost if configured on profile.
	if rt.mod != nil {
		if pc, ok := rt.mod.Profile.PrimitiveCostOf(e.Op); ok && pc.Steps > 1 {
			if err := rt.debitSteps(pc.Steps-1, e.Span); err != nil {
				return stepOutcome{}, err
			}
		}
	}

	// inspect performs a non-escaping read-only loan when given a variable directly (04-resources.md:15).
	if e.Op == "inspect" && len(e.Args) == 1 {
		var name string
		switch a := e.Args[0].(type) {
		case *spec.IRVar:
			name = a.Name
		case *spec.IRCopy:
			name = a.Name
		}
		if name != "" {
			if err := rt.step(e.Args[0].IRSpan()); err != nil {
				return stepOutcome{}, err
			}
			ent, ok := rt.env.lookup(name)
			if !ok {
				return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in inspect", name)
			}
			if ent.moved {
				orig, _, _ := firstNonReusableOrigin(ent.val)
				return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "use of moved variable %q in inspect", name).WithOrigin(string(orig))
			}
			return normalOutcome(StringVal(ent.val.String())), nil
		}
	}

	// Evaluate arguments left-to-right. The checker assumes the left
	// condition when proving that the right operand is safe to evaluate.
	args := make([]Value, 0, len(e.Args))
	for _, a := range e.Args {
		out, err := rt.eval(a)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(args, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		if len(e.Args) == 2 && len(args) == 0 && out.val.Kind == ValBool {
			switch e.Op {
			case "and", "&&":
				if !out.val.Bool {
					return normalOutcome(BoolVal(false)), nil
				}
			case "or", "||":
				if out.val.Bool {
					return normalOutcome(BoolVal(true)), nil
				}
			}
		}
		args = append(args, out.val)
	}

	switch e.Op {
	// --- Arithmetic & logical ---
	case "+", "add":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if math.MaxUint64-a.Uint < b.Uint {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "uint64 overflow in %s", e.Op)
		}
		return normalOutcome(QuantityVal(a.Uint+b.Uint, a.Dim)), nil

	case "-", "sub":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if a.Uint < b.Uint {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "uint64 underflow in %s", e.Op)
		}
		return normalOutcome(QuantityVal(a.Uint-b.Uint, a.Dim)), nil

	case "*", "mul":
		a, b, err := expectTwoUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if a.Uint != 0 && b.Uint > math.MaxUint64/a.Uint {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "uint64 overflow in %s", e.Op)
		}
		return normalOutcome(QuantityVal(a.Uint*b.Uint, a.Dim.Mul(b.Dim))), nil

	case "/", "div":
		a, b, err := expectTwoUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if b.Uint == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "division by zero")
		}
		return normalOutcome(QuantityVal(a.Uint/b.Uint, a.Dim.Div(b.Dim))), nil

	case "%", "mod":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if b.Uint == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "modulo by zero")
		}
		return normalOutcome(QuantityVal(a.Uint%b.Uint, a.Dim)), nil

	case "checked_add":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if math.MaxUint64-a.Uint < b.Uint {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "Overflow", 0))), nil
		}
		return normalOutcome(OkVal(QuantityVal(a.Uint+b.Uint, a.Dim))), nil

	case "checked_sub":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if a.Uint < b.Uint {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "Underflow", 1))), nil
		}
		return normalOutcome(OkVal(QuantityVal(a.Uint-b.Uint, a.Dim))), nil

	case "checked_mul":
		a, b, err := expectTwoUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if a.Uint != 0 && b.Uint > math.MaxUint64/a.Uint {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "Overflow", 0))), nil
		}
		return normalOutcome(OkVal(QuantityVal(a.Uint*b.Uint, a.Dim.Mul(b.Dim)))), nil

	case "checked_div":
		a, b, err := expectTwoUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if b.Uint == 0 {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "DivideByZero", 2))), nil
		}
		return normalOutcome(OkVal(QuantityVal(a.Uint/b.Uint, a.Dim.Div(b.Dim)))), nil

	case "checked_percent":
		a, b, err := expectTwoSameDimUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if b.Uint == 0 {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "DivideByZero", 2))), nil
		}
		hi, lo := bits.Mul64(a.Uint, 100)
		if hi >= b.Uint {
			return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "Overflow", 0))), nil
		}
		pct, _ := bits.Div64(hi, lo, b.Uint)
		return normalOutcome(OkVal(QuantityVal(pct, spec.DimBase(spec.DimBasePercent)))), nil

	case "percent_of", "checked_percent_of":
		// floor(p * x / 100) with wide 128-bit intermediate, preserving x.Dim (03-bounds.md:38,46,49; T03-10).
		p, x, err := expectTwoUints(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		if !p.Dim.IsPercent() {
			return stepOutcome{}, spec.NewDiag(spec.ErrUnit, e.Span, "%s left operand must have Percent dimension, got %s", e.Op, p.Dim)
		}
		hi, lo := bits.Mul64(p.Uint, x.Uint)
		if hi >= 100 {
			if e.Op == "checked_percent_of" {
				return normalOutcome(ErrVal(CtorVal(spec.NominalID{Name: "ArithError"}, "Overflow", 0))), nil
			}
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "uint64 overflow in percent_of")
		}
		q, _ := bits.Div64(hi, lo, 100)
		res := QuantityVal(q, x.Dim)
		if e.Op == "checked_percent_of" {
			return normalOutcome(OkVal(res)), nil
		}
		return normalOutcome(res), nil

	case "==", "eq":
		if len(args) != 2 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		return normalOutcome(BoolVal(args[0].Equal(args[1]))), nil

	case "!=":
		if len(args) != 2 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "!= expects 2 args")
		}
		return normalOutcome(BoolVal(!args[0].Equal(args[1]))), nil

	case "<", "<=", ">", ">=":
		order, err := rt.compareOrdered(e.Op, args, e.Span)
		if err != nil {
			return stepOutcome{}, err
		}
		var res bool
		switch e.Op {
		case "<":
			res = order < 0
		case "<=":
			res = order <= 0
		case ">":
			res = order > 0
		case ">=":
			res = order >= 0
		}
		return normalOutcome(BoolVal(res)), nil

	case "and", "&&":
		if len(args) != 2 || args[0].Kind != ValBool || args[1].Kind != ValBool {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 Bool args", e.Op)
		}
		return normalOutcome(BoolVal(args[0].Bool && args[1].Bool)), nil

	case "or", "||":
		if len(args) != 2 || args[0].Kind != ValBool || args[1].Kind != ValBool {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 Bool args", e.Op)
		}
		return normalOutcome(BoolVal(args[0].Bool || args[1].Bool)), nil

	case "not", "!":
		if len(args) != 1 || args[0].Kind != ValBool {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 1 Bool arg", e.Op)
		}
		return normalOutcome(BoolVal(!args[0].Bool)), nil

	// --- Collections ---
	case "len":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "len expects 1 arg")
		}
		switch args[0].Kind {
		case ValList:
			return normalOutcome(UintVal(uint64(len(args[0].Elems)))), nil
		case ValBytes:
			return normalOutcome(UintVal(uint64(len(args[0].Bytes)))), nil
		case ValString:
			return normalOutcome(UintVal(uint64(len(args[0].Str)))), nil
		case ValGlyphWord:
			return normalOutcome(UintVal(uint64(len(args[0].Glyphs)))), nil
		default:
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "len unsupported on %s", args[0].Kind)
		}

	case "head":
		if len(args) != 1 || args[0].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "head expects 1 List arg")
		}
		if len(args[0].Elems) == 0 {
			return normalOutcome(NoneVal()), nil
		}
		if err := rt.discardTempValues(args[0].Elems[1:], e.Span); err != nil {
			return stepOutcome{}, err
		}
		return normalOutcome(SomeVal(args[0].Elems[0])), nil

	case "first_of":
		if len(args) != 1 || args[0].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "first_of expects 1 List arg")
		}
		if len(args[0].Elems) == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "first_of on empty list")
		}
		if err := rt.discardTempValues(args[0].Elems[1:], e.Span); err != nil {
			return stepOutcome{}, err
		}
		return normalOutcome(args[0].Elems[0]), nil

	case "at":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "at expects (List, Uint)")
		}
		idx := args[1].Uint
		if idx >= uint64(len(args[0].Elems)) {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "index %d out of bounds (len %d)", idx, len(args[0].Elems))
		}
		return normalOutcome(args[0].Elems[idx]), nil

	case "get":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "get expects (List, Uint)")
		}
		idx := args[1].Uint
		if idx >= uint64(len(args[0].Elems)) {
			return normalOutcome(NoneVal()), nil
		}
		return normalOutcome(SomeVal(args[0].Elems[idx])), nil

	case "append":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "append expects (List, List)")
		}
		out := make([]Value, 0, len(args[0].Elems)+len(args[1].Elems))
		out = append(out, args[0].Elems...)
		out = append(out, args[1].Elems...)
		rt.cost.AllocBytes += uint64(len(out) * 8)
		return normalOutcome(ListVal(out...)), nil

	case "map":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValClosure {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "map expects (List, Closure)")
		}
		if args[1].Closure == nil || args[1].Closure.Once {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "map requires a reusable Fn closure")
		}
		out := make([]Value, 0, len(args[0].Elems))
		for _, el := range args[0].Elems {
			res, err := rt.callClosure(args[1], []Value{el}, e.Span)
			if err != nil || res.exit.Tag != spec.ExitNormal {
				return res, err
			}
			out = append(out, res.val)
		}
		return normalOutcome(ListVal(out...)), nil

	case "filter":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValClosure {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "filter expects (List, Closure)")
		}
		if args[1].Closure == nil || args[1].Closure.Once {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "filter requires a reusable Fn closure")
		}
		out := make([]Value, 0)
		for _, el := range args[0].Elems {
			res, err := rt.callClosure(args[1], []Value{el}, e.Span)
			if err != nil || res.exit.Tag != spec.ExitNormal {
				return res, err
			}
			if res.val.Kind == ValBool && res.val.Bool {
				out = append(out, el)
			}
		}
		return normalOutcome(ListVal(out...)), nil

	case "partition":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValClosure {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "partition expects (List, Closure)")
		}
		if args[1].Closure == nil || args[1].Closure.Once {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "partition requires a reusable Fn closure")
		}
		var yes, no []Value
		for _, el := range args[0].Elems {
			res, err := rt.callClosure(args[1], []Value{el}, e.Span)
			if err != nil || res.exit.Tag != spec.ExitNormal {
				return res, err
			}
			if res.val.Kind == ValBool && res.val.Bool {
				yes = append(yes, el)
			} else {
				no = append(no, el)
			}
		}
		return normalOutcome(TupleVal(ListVal(yes...), ListVal(no...))), nil

	case "zip":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "zip expects (List, List)")
		}
		if len(args[0].Elems) != len(args[1].Elems) {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "zip length mismatch: %d != %d", len(args[0].Elems), len(args[1].Elems))
		}
		out := make([]Value, len(args[0].Elems))
		for i := range args[0].Elems {
			out[i] = TupleVal(args[0].Elems[i], args[1].Elems[i])
		}
		return normalOutcome(ListVal(out...)), nil

	case "zip_checked":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "zip_checked expects (List, List)")
		}
		if len(args[0].Elems) != len(args[1].Elems) {
			return normalOutcome(NoneVal()), nil
		}
		out := make([]Value, len(args[0].Elems))
		for i := range args[0].Elems {
			out[i] = TupleVal(args[0].Elems[i], args[1].Elems[i])
		}
		return normalOutcome(SomeVal(ListVal(out...))), nil

	case "zip_shortest":
		if len(args) != 2 || args[0].Kind != ValList || args[1].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "zip_shortest expects (List, List)")
		}
		n := len(args[0].Elems)
		if len(args[1].Elems) < n {
			n = len(args[1].Elems)
		}
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			out[i] = TupleVal(args[0].Elems[i], args[1].Elems[i])
		}
		return normalOutcome(ListVal(out...)), nil

	case "freeze":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "freeze expects 1 arg")
		}
		var n uint64
		switch args[0].Kind {
		case ValList:
			n = uint64(len(args[0].Elems))
		case ValGlyphWord:
			n = uint64(len(args[0].Glyphs))
		default:
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "freeze expects 1 Seq arg, got %s", args[0].Kind)
		}
		inner := args[0]
		return normalOutcome(Value{
			Kind:       ValExistential,
			Witness:    spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(n)},
			Inner:      &inner,
			Label:      inner.Label,
			Provenance: ProvenanceSimulated,
		}), nil

	case "fields":
		if len(args) != 1 || args[0].Kind != ValRecord {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "fields expects 1 Record arg")
		}
		return normalOutcome(RecordVal(args[0].Fields).WithLabel(args[0].Label)), nil

	case "narrow":
		if len(args) < 1 || args[0].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "narrow expects (Uint, low?, high?)")
		}
		v := args[0].Uint
		if len(args) >= 3 && args[1].Kind == ValUint && args[2].Kind == ValUint {
			if v < args[1].Uint || v > args[2].Uint {
				return normalOutcome(NoneVal()), nil
			}
		}
		return normalOutcome(SomeVal(args[0])), nil

	// --- Equality & text ---
	case "same_tokens":
		if len(args) != 2 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "same_tokens expects 2 args")
		}
		return normalOutcome(BoolVal(args[0].Equal(args[1]))), nil

	case "same_receipt", "same_source":
		if len(args) != 2 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		return normalOutcome(BoolVal(args[0].Equal(args[1]))), nil

	case "contains":
		if len(args) != 2 || args[0].Kind != ValString || args[1].Kind != ValString {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "contains expects (String, String)")
		}
		return normalOutcome(BoolVal(strings.Contains(args[0].Str, args[1].Str))), nil

	case "contains_question":
		if len(args) != 1 || args[0].Kind != ValString {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "contains_question expects 1 String arg")
		}
		return normalOutcome(BoolVal(strings.Contains(args[0].Str, "?"))), nil

	case "line":
		parts := make([]string, len(args))
		for i, a := range args {
			if a.Kind == ValString {
				parts[i] = a.Str
			} else {
				parts[i] = a.String()
			}
		}
		return normalOutcome(StringVal(strings.Join(parts, " "))), nil

	case "parse_line":
		if len(args) != 1 || args[0].Kind != ValString {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "parse_line expects 1 String arg")
		}
		toks := strings.Fields(args[0].Str)
		out := make([]Value, len(toks))
		for i, t := range toks {
			out[i] = StringVal(t)
		}
		return normalOutcome(ListVal(out...)), nil

	// --- Conversation & tally (T05-24..T05-27) ---
	case "any":
		// T05-24: any returns Some(winner) even when winner is an empty refer.
		// T05-25: any deadline with no winner and no terminal fault returns None.
		if len(args) != 1 || args[0].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "any expects 1 List arg")
		}
		for _, el := range args[0].Elems {
			if el.Kind == ValCtor && el.Variant == "None" {
				continue
			}
			if el.Kind == ValCtor && el.Variant == "Some" && len(el.Elems) == 1 {
				return normalOutcome(el), nil
			}
			// A direct verified value (including empty string/bytes/glyphs) wins.
			return normalOutcome(SomeVal(el)), nil
		}
		return normalOutcome(NoneVal()), nil

	case "all":
		if len(args) != 1 || args[0].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "all expects 1 List arg")
		}
		out := make([]Value, 0, len(args[0].Elems))
		for _, el := range args[0].Elems {
			if el.Kind == ValCtor && el.Variant == "None" {
				return normalOutcome(NoneVal()), nil
			}
			if el.Kind == ValCtor && el.Variant == "Some" && len(el.Elems) == 1 {
				out = append(out, el.Elems[0])
			} else {
				out = append(out, el)
			}
		}
		return normalOutcome(SomeVal(ListVal(out...))), nil

	case "tally":
		// Builds TallyData from a list of Option<String> or String/Record entries.
		// None = missing; Some("") = received non-vote (e.g. empty which); Some(w) = valid vote w.
		if len(args) != 1 || args[0].Kind != ValList {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "tally expects 1 List arg")
		}
		td := &TallyData{
			Members: len(args[0].Elems),
			Counts:  make(map[string]int),
		}
		for i, el := range args[0].Elems {
			entry := TallyEntry{Member: fmt.Sprintf("m%d", i)}
			switch {
			case el.Kind == ValCtor && el.Variant == "None":
				// missing
			case el.Kind == ValCtor && el.Variant == "Some" && len(el.Elems) == 1:
				entry.Received = true
				td.Received++
				inner := el.Elems[0]
				if inner.Kind == ValString && inner.Str != "" {
					entry.Valid = true
					entry.Vote = inner.Str
					td.Valid++
					td.Counts[inner.Str]++
					if inner.Str == "veto" {
						td.Vetoes++
					}
				}
			case el.Kind == ValString:
				entry.Received = true
				td.Received++
				if el.Str != "" {
					entry.Valid = true
					entry.Vote = el.Str
					td.Valid++
					td.Counts[el.Str]++
					if el.Str == "veto" {
						td.Vetoes++
					}
				}
			}
			td.Entries = append(td.Entries, entry)
		}
		return normalOutcome(Value{Kind: ValTally, Tally: td, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}), nil

	case "count":
		if len(args) != 2 || args[0].Kind != ValTally || args[0].Tally == nil || args[1].Kind != ValString {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "count expects (Tally, String)")
		}
		return normalOutcome(UintVal(uint64(args[0].Tally.Counts[args[1].Str]))), nil

	case "quorum":
		if len(args) != 2 || args[0].Kind != ValTally || args[0].Tally == nil || args[1].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "quorum expects (Tally, Uint)")
		}
		if args[1].Uint == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "quorum threshold must be >= 1")
		}
		return normalOutcome(BoolVal(uint64(args[0].Tally.Valid) >= args[1].Uint)), nil

	case "majority":
		// T05-26/T05-27: majority(tally, word, quorum) -> V >= quorum && 2*count(word) > V
		if len(args) != 3 || args[0].Kind != ValTally || args[0].Tally == nil || args[1].Kind != ValString || args[2].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "majority expects (Tally, String, Uint)")
		}
		if args[2].Uint == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "majority quorum must be >= 1")
		}
		td := args[0].Tally
		q := args[2].Uint
		c := td.Counts[args[1].Str]
		ok := uint64(td.Valid) >= q && 2*c > td.Valid
		return normalOutcome(BoolVal(ok)), nil

	case "unanimity":
		if (len(args) != 2 && len(args) != 3) || args[0].Kind != ValTally || args[0].Tally == nil || args[1].Kind != ValString {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unanimity expects (Tally, String, quorum?)")
		}
		td := args[0].Tally
		q := uint64(1)
		if len(args) == 3 {
			if args[2].Kind != ValUint {
				return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unanimity quorum must be Uint")
			}
			if args[2].Uint == 0 {
				return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "unanimity quorum must be >= 1")
			}
			q = args[2].Uint
		}
		c := td.Counts[args[1].Str]
		ok := td.Valid > 0 && uint64(td.Valid) >= q && c == td.Valid
		return normalOutcome(BoolVal(ok)), nil

	case "veto":
		if (len(args) != 1 && len(args) != 2) || args[0].Kind != ValTally || args[0].Tally == nil {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "veto expects (Tally, String?)")
		}
		if len(args) == 2 {
			if args[1].Kind != ValString {
				return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "veto word must be String")
			}
			return normalOutcome(BoolVal(args[0].Tally.Counts[args[1].Str] > 0)), nil
		}
		return normalOutcome(BoolVal(args[0].Tally.Vetoes > 0)), nil

	// --- Planning & patches ---
	case "plan_hedge":
		// nodes = 1 + keep*(depth-1), tickets = nodes*(arms+1) with overflow safety.
		if (len(args) != 3 && len(args) != 4) || args[0].Kind != ValUint || args[1].Kind != ValUint || args[2].Kind != ValUint {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "plan_hedge expects (arms, keep, depth, cap?)")
		}
		arms, keep, depth := args[0].Uint, args[1].Uint, args[2].Uint
		if depth == 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "plan_hedge depth must be >= 1")
		}
		hi, prod := bits.Mul64(keep, depth-1)
		if hi != 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "plan_hedge node count overflow")
		}
		nodes, carry := bits.Add64(1, prod, 0)
		if carry != 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "plan_hedge node count overflow")
		}
		perNode, carry := bits.Add64(arms, 1, 0)
		if carry != 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "plan_hedge ticket count overflow")
		}
		hi, tickets := bits.Mul64(nodes, perNode)
		if hi != 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrBound, e.Span, "plan_hedge ticket count overflow")
		}
		if len(args) == 4 {
			if args[3].Kind != ValUint {
				return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "plan_hedge cap must be Uint")
			}
			if tickets > args[3].Uint {
				return stepOutcome{}, spec.NewDiag(spec.ErrBudget, e.Span, "plan_hedge requires %d tickets, exceeding cap %d", tickets, args[3].Uint)
			}
		}
		return normalOutcome(Value{
			Kind:       ValHedgePlan,
			HedgePlan:  &HedgePlanData{Arms: arms, Keep: keep, Depth: depth, Nodes: nodes, Tickets: tickets},
			Label:      spec.PublicLabel(),
			Provenance: ProvenanceSimulated,
		}), nil

	case "compose_patch":
		if len(args) != 2 || args[0].Kind != ValPatch || args[1].Kind != ValPatch || args[0].Patch == nil || args[1].Patch == nil {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "compose_patch expects (Patch, Patch)")
		}
		p1, p2 := args[0].Patch, args[1].Patch
		if p1.Scope != p2.Scope {
			return stepOutcome{}, spec.NewDiag(spec.ErrScope, e.Span, "compose_patch scope mismatch: %q vs %q", p1.Scope, p2.Scope).WithOrigin(string(p1.Scope))
		}
		if p1.To != p2.From {
			return stepOutcome{}, spec.NewDiag(spec.ErrScope, e.Span, "compose_patch revision mismatch: %q != %q", p1.To, p2.From).WithOrigin(string(p1.Scope))
		}
		steps := append(append([]string(nil), p1.Steps...), p2.Steps...)
		return normalOutcome(Value{
			Kind:       ValPatch,
			Patch:      &PatchData{Scope: p1.Scope, From: p1.From, To: p2.To, Steps: steps},
			Label:      spec.PublicLabel(),
			Provenance: ProvenanceSimulated,
		}), nil

	// --- Codec & security ---
	case "encode":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "encode expects 1 arg")
		}
		raw := []byte(args[0].String())
		rt.cost.AllocBytes += uint64(len(raw))
		return normalOutcome(BytesVal(raw)), nil

	case "decode", "decode_preserved":
		if len(args) != 1 || args[0].Kind != ValBytes {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "%s expects 1 Bytes arg", e.Op)
		}
		return normalOutcome(OkVal(StringVal(string(args[0].Bytes)))), nil

	case "reemit":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "reemit expects 1 arg")
		}
		return normalOutcome(args[0]), nil

	case "inspect":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "inspect expects 1 arg")
		}
		s := args[0].String()
		if err := rt.discardTempValue(args[0], e.Span); err != nil {
			return stepOutcome{}, err
		}
		return normalOutcome(StringVal(s)), nil

	case "release":
		if len(args) < 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "release expects at least 1 arg")
		}
		for _, extra := range args[1:] {
			rt.releaseTemp(extra)
			var cerr error
			walkValue(extra, func(cur Value) {
				if cerr == nil && cur.Origin != "" && cur.Discipline != spec.UseReusable {
					cerr = rt.consumeOrigin(cur.Origin, e.Span)
				}
			})
			if cerr != nil {
				return stepOutcome{}, cerr
			}
		}
		v := args[0]
		v.Label = spec.PublicLabel()
		return normalOutcome(v), nil

	case "move":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "move expects 1 arg")
		}
		return normalOutcome(args[0]), nil

	case "copy":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "copy expects 1 arg")
		}
		if orig, disc, ok := firstNonReusableOrigin(args[0]); ok {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot copy non-reusable %s value", disc).WithOrigin(string(orig))
		}
		return normalOutcome(args[0]), nil

	case "drop":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "drop expects 1 arg")
		}
		rt.releaseTemp(args[0])
		if err := rt.dropValueOrigins(args[0], e.Span); err != nil {
			return stepOutcome{}, err
		}
		return normalOutcome(UnitVal()), nil

	case "checksum":
		if len(args) != 1 {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "checksum expects 1 arg")
		}
		sum := sha256.Sum256([]byte(args[0].String()))
		return normalOutcome(StringVal(hex.EncodeToString(sum[:]))), nil

	// --- Resource / lifecycle helpers ---
	case "open_writer":
		orig := rt.freshOrigin("writer")
		if err := rt.registerOrigin(orig, spec.UseLinear, "<writer>", "", "open", e.Span); err != nil {
			return stepOutcome{}, err
		}
		v := LinearHandleVal(orig, "writer", "open", "")
		rt.holdTemp(v)
		return normalOutcome(v), nil

	case "finish_writer":
		if len(args) != 1 || args[0].Kind != ValHandle || args[0].Handle == nil {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "finish_writer expects 1 Handle arg")
		}
		if args[0].Origin != "" {
			rt.releaseTemp(args[0])
			if err := rt.consumeOrigin(args[0].Origin, e.Span); err != nil {
				return stepOutcome{}, err
			}
		}
		args[0].Handle.Discharged = true
		return normalOutcome(UnitVal()), nil

	case "play_cue", "publish":
		msg := ""
		if len(args) > 0 {
			msg = args[0].String()
		}
		if err := rt.emitTrace(TraceEvent{
			Kind:    e.Op,
			Message: msg,
		}, e.Span); err != nil {
			return stepOutcome{}, err
		}
		return normalOutcome(UnitVal()), nil

	default:
		return stepOutcome{}, spec.NewDiag(spec.ErrTarget, e.Span, "unknown primitive %q", e.Op)
	}
}

func expectTwoUints(op string, args []Value, span spec.Span) (Value, Value, error) {
	if len(args) != 2 || args[0].Kind != ValUint || args[1].Kind != ValUint {
		return Value{}, Value{}, spec.NewDiag(spec.ErrType, span, "%s expects 2 Uint args", op)
	}
	return args[0], args[1], nil
}

func (rt *Runtime) compareOrdered(op string, args []Value, span spec.Span) (int, error) {
	if len(args) != 2 || args[0].Kind != args[1].Kind {
		return 0, spec.NewDiag(spec.ErrType, span, "%s expects two values of the same ordered type", op)
	}
	a, b := args[0], args[1]
	switch a.Kind {
	case ValUint:
		if !a.Dim.Equal(b.Dim) {
			return 0, spec.NewDiag(spec.ErrUnit, span, "dimension mismatch in %s: %s vs %s", op, a.Dim, b.Dim)
		}
		return cmp.Compare(a.Uint, b.Uint), nil
	case ValString:
		return strings.Compare(a.Str, b.Str), nil
	case ValBytes:
		return bytes.Compare(a.Bytes, b.Bytes), nil
	case ValBool:
		if a.Bool == b.Bool {
			return 0, nil
		}
		if a.Bool {
			return 1, nil
		}
		return -1, nil
	case ValCtor:
		// Explicit wire tags can differ from constructor declaration order.
		if rt.mod != nil && a.Choice == b.Choice && len(a.Elems) == 0 && len(b.Elems) == 0 {
			for _, c := range rt.mod.Choices {
				if c.ID != a.Choice {
					continue
				}
				i, j := -1, -1
				for k, v := range c.Variants {
					if v.Name == a.Variant {
						i = k
					}
					if v.Name == b.Variant {
						j = k
					}
				}
				if i >= 0 && j >= 0 {
					return cmp.Compare(i, j), nil
				}
			}
		}
	}
	return 0, spec.NewDiag(spec.ErrType, span, "unsupported %s operands for %s", a.Kind, op)
}

func expectTwoSameDimUints(op string, args []Value, span spec.Span) (Value, Value, error) {
	a, b, err := expectTwoUints(op, args, span)
	if err != nil {
		return Value{}, Value{}, err
	}
	if !a.Dim.Equal(b.Dim) {
		return Value{}, Value{}, spec.NewDiag(spec.ErrUnit, span, "dimension mismatch in %s: %s vs %s", op, a.Dim, b.Dim)
	}
	return a, b, nil
}
