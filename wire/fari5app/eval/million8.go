package eval

import (
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func (ev *evalSession) evalMillion8Target(env *envFrame, e *ir.Expr) (Value, error) {
	tgtExpr := e.Target
	if tgtExpr == nil {
		tgtExpr = e.Value
	}
	if tgtExpr == nil && len(e.Args) > 0 {
		tgtExpr = e.Args[0]
	}
	if tgtExpr == nil {
		return Value{}, newErr(ErrTypeMismatch, e.Span, "million8 op %q missing target operand", e.Million8Op)
	}
	return ev.evalExpr(env, tgtExpr)
}

func extractMillion8Word(v Value, sp ir.Span) (million8cat.Word, string, error) {
	var w million8cat.Word
	if v.Kind != ValMillion8 {
		return w, "", newErr(ErrTypeMismatch, sp, "expected Million8 value, got %s", v.Kind)
	}
	if len(v.Million8IDs) != million8cat.Lanes {
		return w, "", newErr(ErrBoundsViolation, sp, "Million8 value requires %d lanes, got %d", million8cat.Lanes, len(v.Million8IDs))
	}
	for i, id := range v.Million8IDs {
		w[i] = million8cat.ID(id)
	}
	if err := w.Validate(); err != nil {
		return w, "", newErr(ErrBoundsViolation, sp, "invalid Million8 word: %v", err)
	}
	schema := v.Million8Schema
	if schema == "" {
		schema = million8cat.SchemaRaw
	}
	return w, schema, nil
}

func (ev *evalSession) evalMillion8Op(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("million8_"+string(e.Million8Op), 1, e.Span); err != nil {
		return Value{}, err
	}

	switch e.Million8Op {
	case ir.M8MillionID:
		if len(e.Args) != 1 {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "million_id expects 1 argument, got %d", len(e.Args))
		}
		v, err := ev.evalExpr(env, e.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.Kind != ValUInt {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "million_id expects UInt32 argument, got %s", v.Kind)
		}
		if v.UintVal >= uint64(million8cat.Count) {
			return ResultErr(UnitVal()), nil
		}
		return ResultOk(MillionIDVal(uint32(v.UintVal))), nil

	case ir.M8IDValue:
		v, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		if v.Kind != ValMillionID {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "id_value expects MillionID, got %s", v.Kind)
		}
		if v.UintVal >= uint64(million8cat.Count) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "MillionID %d out of range [0, %d]", v.UintVal, million8cat.MaxID)
		}
		return UInt32Val(uint32(v.UintVal)), nil

	case ir.M8Word8:
		if len(e.Args) != million8cat.Lanes {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "word8 expects %d arguments, got %d", million8cat.Lanes, len(e.Args))
		}
		var ids [million8cat.Lanes]uint32
		var w million8cat.Word
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			if v.Kind != ValMillionID {
				return Value{}, newErr(ErrTypeMismatch, e.Span, "word8 argument %d expects MillionID, got %s", i, v.Kind)
			}
			if v.UintVal >= uint64(million8cat.Count) {
				return Value{}, newErr(ErrBoundsViolation, e.Span, "word8 lane %d ID %d out of range [0, %d]", i, v.UintVal, million8cat.MaxID)
			}
			ids[i] = uint32(v.UintVal)
			w[i] = million8cat.ID(v.UintVal)
		}
		if err := w.Validate(); err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "word8 validation failed: %v", err)
		}
		res := Million8Val(million8cat.SchemaRaw, ids)
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil

	case ir.M8Lane:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, _, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		if e.Index < 0 || e.Index >= million8cat.Lanes {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "lane index %d outside 0..%d", e.Index, million8cat.Lanes-1)
		}
		return MillionIDVal(uint32(w[e.Index])), nil

	case ir.M8LaneAt:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, _, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		if len(e.Args) != 1 {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "lane_at expects 1 index argument, got %d", len(e.Args))
		}
		idxVal, err := ev.evalExpr(env, e.Args[0])
		if err != nil {
			return Value{}, err
		}
		if idxVal.Kind != ValUInt {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "lane_at index must be UInt32, got %s", idxVal.Kind)
		}
		if idxVal.UintVal >= uint64(million8cat.Lanes) {
			return OptionNone(), nil
		}
		return OptionSome(MillionIDVal(uint32(w[idxVal.UintVal]))), nil

	case ir.M8Pack8:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, _, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		packed, err := w.Pack()
		if err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "pack8 failed: %v", err)
		}
		out := BytesVal(packed[:])
		if err := ev.budget.chargeAlloc(out.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return out, nil

	case ir.M8Unpack8:
		if len(e.Args) != 1 {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "unpack8 expects 1 argument, got %d", len(e.Args))
		}
		arg, err := ev.evalExpr(env, e.Args[0])
		if err != nil {
			return Value{}, err
		}
		if arg.Kind != ValBytes {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "unpack8 expects Bytes, got %s", arg.Kind)
		}
		w, err := million8cat.Unpack(arg.BytesVal)
		if err != nil {
			return ResultErr(UnitVal()), nil
		}
		var ids [million8cat.Lanes]uint32
		for i, id := range w {
			ids[i] = uint32(id)
		}
		res := Million8Val(million8cat.SchemaRaw, ids)
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return ResultOk(res), nil

	case ir.M8Parse8:
		if len(e.Args) != 1 {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "parse8 expects 1 argument, got %d", len(e.Args))
		}
		arg, err := ev.evalExpr(env, e.Args[0])
		if err != nil {
			return Value{}, err
		}
		if arg.Kind != ValString {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "parse8 expects Utf8, got %s", arg.Kind)
		}
		w, err := million8cat.Parse(arg.StrVal)
		if err != nil {
			return ResultErr(UnitVal()), nil
		}
		var ids [million8cat.Lanes]uint32
		for i, id := range w {
			ids[i] = uint32(id)
		}
		res := Million8Val(million8cat.SchemaRaw, ids)
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return ResultOk(res), nil

	case ir.M8Spell8:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, _, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		spelled, err := w.Spell()
		if err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "spell8 failed: %v", err)
		}
		out := StringVal(spelled)
		if err := ev.budget.chargeAlloc(out.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return out, nil

	case ir.M8BandBin:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, schema, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		s, ok := million8cat.LookupSchema(schema)
		if !ok {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "band_bin unknown schema %q", schema)
		}
		if e.Index < 0 {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "band_bin index %d cannot be negative", e.Index)
		}
		if _, _, err := million8cat.ResolveBandBin(s, uint64(e.Index)); err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "band_bin failed on schema %q: %v", schema, err)
		}
		v, err := million8cat.ExtractBandBin(w, e.Index)
		if err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "band_bin failed: %v", err)
		}
		return BandBinVal(v), nil

	case ir.M8BinValue:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		if tgt.Kind != ValBandBin {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "bin_value expects BandBin, got %s", tgt.Kind)
		}
		if tgt.UintVal >= 100 {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "BandBin %d out of range [0, 99]", tgt.UintVal)
		}
		return UInt32Val(uint32(tgt.UintVal)), nil

	case ir.M8Feature:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, schema, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		lvl, err := million8cat.ExtractFeature(w, schema, e.Field)
		if err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "feature failed: %v", err)
		}
		return LevelCodeVal(lvl), nil

	case ir.M8LevelValue:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		if tgt.Kind != ValLevelCode {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "level_value expects LevelCode, got %s", tgt.Kind)
		}
		if tgt.UintVal >= uint64(million8cat.Count) {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "LevelCode %d out of range [0, %d]", tgt.UintVal, million8cat.MaxID)
		}
		return UInt32Val(uint32(tgt.UintVal)), nil

	case ir.M8Tile:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		if tgt.Kind != ValSeq {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "tile expects Seq<Million8<S>, 144, 144>, got %s", tgt.Kind)
		}
		schema := e.Million8Schema
		if schema == "" && e.Target != nil && e.Target.Type != nil {
			if rt := resolveNamed(ev.prog, e.Target.Type); rt != nil && rt.Kind == ir.TypeSeq {
				if elT := resolveNamed(ev.prog, rt.Elem); elT != nil && elT.Kind == ir.TypeMillion8 {
					schema = elT.Name
				}
			}
		}
		if schema == "" && len(tgt.Elems) > 0 {
			schema = tgt.Elems[0].Million8Schema
		}
		if e.TileX < 0 || e.TileY < 0 {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "tile coordinates (%d,%d) must be non-negative", e.TileX, e.TileY)
		}
		words := make([]million8cat.Word, len(tgt.Elems))
		for i, el := range tgt.Elems {
			w, elSchema, err := extractMillion8Word(el, e.Span)
			if err != nil {
				return Value{}, newErr(ErrBoundsViolation, e.Span, "tile word %d: %v", i, err)
			}
			if schema != "" && elSchema != schema {
				return Value{}, newErr(ErrTypeMismatch, e.Span, "tile word %d schema %q mismatches expected %q", i, elSchema, schema)
			}
			words[i] = w
		}
		lvl, err := million8cat.ExtractTile(words, schema, e.TileX, e.TileY, e.Field)
		if err != nil {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "tile failed: %v", err)
		}
		return LevelCodeVal(lvl), nil

	case ir.M8AsRaw:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, _, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		var ids [million8cat.Lanes]uint32
		for i, id := range w {
			ids[i] = uint32(id)
		}
		return Million8Val(million8cat.SchemaRaw, ids), nil

	case ir.M8AsSchema:
		tgt, err := ev.evalMillion8Target(env, e)
		if err != nil {
			return Value{}, err
		}
		w, srcSchema, err := extractMillion8Word(tgt, e.Span)
		if err != nil {
			return Value{}, err
		}
		if srcSchema != million8cat.SchemaRaw {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "as_schema expects Million8<Raw>, got Million8<%s>", srcSchema)
		}
		if _, ok := million8cat.LookupSchema(e.Million8Schema); !ok {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "as_schema invalid target schema %q", e.Million8Schema)
		}
		var ids [million8cat.Lanes]uint32
		for i, id := range w {
			ids[i] = uint32(id)
		}
		return Million8Val(e.Million8Schema, ids), nil

	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unsupported million8 op %q", e.Million8Op)
	}
}
