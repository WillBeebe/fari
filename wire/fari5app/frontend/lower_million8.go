package frontend

import (
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func (l *lowerer) parseMillion8ConstInt(e Expr, label string) (int, bool) {
	neg := false
	var il *IntLitExpr
	switch x := e.(type) {
	case *IntLitExpr:
		il = x
	case *UnaryExpr:
		if x.Op == "-" {
			if sub, ok := x.Operand.(*IntLitExpr); ok {
				neg = true
				il = sub
			}
		}
	}
	if il == nil {
		l.addErr(ir.ErrType, e.ExprSpan(), "%s must be a compile-time constant integer literal", label)
		return 0, false
	}
	clean := strings.ReplaceAll(il.Raw, "_", "")
	if il.Suffix != "" {
		switch il.Suffix {
		case "u8", "u16", "u32", "u64":
			if neg {
				l.addErr(ir.ErrBound, e.ExprSpan(), "%s cannot negate unsigned integer literal", label)
				return 0, false
			}
		case "i8", "i16", "i32", "i64":
		default:
			l.addErr(ir.ErrType, e.ExprSpan(), "%s has unsupported integer suffix %q", label, il.Suffix)
			return 0, false
		}
	}
	if neg {
		clean = "-" + clean
	}
	v, err := strconv.ParseInt(clean, 0, 64)
	if err != nil || v < math.MinInt || v > math.MaxInt {
		l.addErr(ir.ErrBound, e.ExprSpan(), "%s integer literal %q out of range", label, clean)
		return 0, false
	}
	return int(v), true
}

func (l *lowerer) parseMillion8ConstField(e Expr, label string) (string, bool) {
	sl, ok := e.(*StringLitExpr)
	if !ok {
		l.addErr(ir.ErrType, e.ExprSpan(), "%s must be a compile-time string literal", label)
		return "", false
	}
	return sl.Value, true
}

func (l *lowerer) parseMillion8SchemaTypeArg(targs []*TypeExpr, callee string, sp ir.Span) (string, bool) {
	if len(targs) != 1 {
		l.addErr(ir.ErrType, sp, "%s requires exactly 1 schema type argument (e.g. %s<AudioCausal1>(raw))", callee, callee)
		return "", false
	}
	ta := targs[0]
	if ta == nil || ta.IsTuple || ta.IsClosure || ta.Use != "" || len(ta.Args) > 0 || len(ta.Nums) > 0 || len(ta.Labels) > 0 || ta.Name == "" || ta.Name == "#num" || ta.Name == "#label" {
		l.addErr(ir.ErrType, ta.Span, "%s schema type argument must be a bare Million8 schema identifier", callee)
		return "", false
	}
	return ta.Name, true
}

func (l *lowerer) lowerMillion8Builtin(sc *lowerScope, name string, targs []*TypeExpr, rawArgs []Expr, named []NamedArgExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type, bool) {
	switch name {
	case "million8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var ids []uint32
		if len(rawArgs) != 1 {
			l.addErr(ir.ErrType, sp, "million8 expects 1 string literal argument, got %d", len(rawArgs))
			for _, a := range rawArgs {
				l.lowerExpr(sc, a, nil)
			}
		} else if sl, ok := rawArgs[0].(*StringLitExpr); !ok {
			l.addErr(ir.ErrType, rawArgs[0].ExprSpan(), "million8 requires a compile-time string literal of 8 bracketed 6-digit IDs")
			l.lowerExpr(sc, rawArgs[0], nil)
		} else {
			w, err := million8cat.Parse(sl.Value)
			if err != nil {
				l.addErr(ir.ErrBound, rawArgs[0].ExprSpan(), "invalid million8 literal: %v", err)
			} else {
				ids = make([]uint32, million8cat.Lanes)
				for i, id := range w {
					ids[i] = uint32(id)
				}
			}
		}
		retT := ir.TMillion8(million8cat.SchemaRaw)
		return &ir.Expr{
			Kind:        ir.ExprConst,
			ConstKind:   ir.ConstMillion8,
			Million8IDs: ids,
			Type:        retT,
			Span:        sp,
		}, retT, true

	case "million_id":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var args []*ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			args = l.lowerArgs(sc, rawArgs, ir.TUInt32())
		}
		retT := ir.TResult(ir.TMillionID(), ir.TUnit())
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8MillionID, Args: args, Type: retT, Span: sp}, retT, true

	case "id_value":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], ir.TMillionID())
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8IDValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32(), true

	case "word8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var args []*ir.Expr
		if l.checkArgCount(sc, name, rawArgs, million8cat.Lanes, sp) {
			exp := make([]*ir.Type, million8cat.Lanes)
			for i := range exp {
				exp[i] = ir.TMillionID()
			}
			args = l.lowerArgs(sc, rawArgs, exp...)
		}
		retT := ir.TMillion8(million8cat.SchemaRaw)
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Word8, Args: args, Type: retT, Span: sp}, retT, true

	case "lane":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		var idx int
		if l.checkArgCount(sc, name, rawArgs, 2, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
			idx, _ = l.parseMillion8ConstInt(rawArgs[1], "lane index")
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: tgt, Index: idx, Type: ir.TMillionID(), Span: sp}, ir.TMillionID(), true

	case "lane_at":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		var args []*ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 2, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
			idxExpr, _ := l.lowerExpr(sc, rawArgs[1], ir.TUInt32())
			args = []*ir.Expr{idxExpr}
		}
		retT := ir.TOption(ir.TMillionID())
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LaneAt, Target: tgt, Args: args, Type: retT, Span: sp}, retT, true

	case "pack8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
		}
		retT := ir.TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes))
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Pack8, Target: tgt, Type: retT, Span: sp}, retT, true

	case "unpack8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var args []*ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			args = l.lowerArgs(sc, rawArgs, ir.TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes)))
		}
		retT := ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit())
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Unpack8, Args: args, Type: retT, Span: sp}, retT, true

	case "parse8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var args []*ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			args = l.lowerArgs(sc, rawArgs, ir.TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes)))
		}
		retT := ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit())
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Parse8, Args: args, Type: retT, Span: sp}, retT, true

	case "spell8":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
		}
		retT := ir.TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes))
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Spell8, Target: tgt, Type: retT, Span: sp}, retT, true

	case "band_bin":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		var band int
		if l.checkArgCount(sc, name, rawArgs, 2, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
			band, _ = l.parseMillion8ConstInt(rawArgs[1], "band_bin band index")
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: tgt, Index: band, Type: ir.TBandBin(), Span: sp}, ir.TBandBin(), true

	case "bin_value":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], ir.TBandBin())
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BinValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32(), true

	case "feature":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		var field string
		if l.checkArgCount(sc, name, rawArgs, 2, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
			field, _ = l.parseMillion8ConstField(rawArgs[1], "feature field")
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: tgt, Field: field, Type: ir.TLevelCode(), Span: sp}, ir.TLevelCode(), true

	case "level_value":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], ir.TLevelCode())
		}
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32(), true

	case "tile":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		if !l.checkArgCount(sc, name, rawArgs, 4, sp) {
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Type: ir.TLevelCode(), Span: sp}, ir.TLevelCode(), true
		}
		tgt, _ := l.lowerExpr(sc, rawArgs[0], nil)
		e, t := l.lowerMillion8TileArgs(sc, tgt, rawArgs[1:], sp)
		return e, t, true

	case "as_raw":
		l.rejectNamedArgs(named, name)
		l.rejectTypeArgs(targs, name)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
		}
		retT := ir.TMillion8(million8cat.SchemaRaw)
		return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8AsRaw, Target: tgt, Type: retT, Span: sp}, retT, true

	case "as_schema":
		l.rejectNamedArgs(named, name)
		schema, _ := l.parseMillion8SchemaTypeArg(targs, name, sp)
		var tgt *ir.Expr
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], ir.TMillion8(million8cat.SchemaRaw))
		}
		retT := ir.TMillion8(schema)
		return &ir.Expr{
			Kind:           ir.ExprMillion8Op,
			Million8Op:     ir.M8AsSchema,
			Target:         tgt,
			Million8Schema: schema,
			Type:           retT,
			Span:           sp,
		}, retT, true
	}
	return nil, nil, false
}

func (l *lowerer) lowerMillion8TileArgs(sc *lowerScope, tgt *ir.Expr, coordAndField []Expr, sp ir.Span) (*ir.Expr, *ir.Type) {
	var x, y int
	var field string
	if l.checkArgCount(sc, "tile", coordAndField, 3, sp) {
		x, _ = l.parseMillion8ConstInt(coordAndField[0], "tile x coordinate")
		y, _ = l.parseMillion8ConstInt(coordAndField[1], "tile y coordinate")
		field, _ = l.parseMillion8ConstField(coordAndField[2], "tile field")
	}
	return &ir.Expr{
		Kind:       ir.ExprMillion8Op,
		Million8Op: ir.M8Tile,
		Target:     tgt,
		TileX:      x,
		TileY:      y,
		Field:      field,
		Type:       ir.TLevelCode(),
		Span:       sp,
	}, ir.TLevelCode()
}

func (l *lowerer) lowerMillion8Method(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, targs []*TypeExpr, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch rt.Kind {
	case ir.TypeMillionID:
		if method == "id_value" {
			l.checkArgCount(sc, "MillionID.id_value", rawArgs, 0, sp)
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8IDValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32()
		}
	case ir.TypeBandBin:
		if method == "bin_value" {
			l.checkArgCount(sc, "BandBin.bin_value", rawArgs, 0, sp)
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BinValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32()
		}
	case ir.TypeLevelCode:
		if method == "level_value" {
			l.checkArgCount(sc, "LevelCode.level_value", rawArgs, 0, sp)
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: tgt, Type: ir.TUInt32(), Span: sp}, ir.TUInt32()
		}
	case ir.TypeMillion8:
		switch method {
		case "lane":
			var idx int
			if l.checkArgCount(sc, "Million8.lane", rawArgs, 1, sp) {
				idx, _ = l.parseMillion8ConstInt(rawArgs[0], "lane index")
			}
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: tgt, Index: idx, Type: ir.TMillionID(), Span: sp}, ir.TMillionID()
		case "lane_at":
			var args []*ir.Expr
			if l.checkArgCount(sc, "Million8.lane_at", rawArgs, 1, sp) {
				args = l.lowerArgs(sc, rawArgs, ir.TUInt32())
			}
			retT := ir.TOption(ir.TMillionID())
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LaneAt, Target: tgt, Args: args, Type: retT, Span: sp}, retT
		case "pack8":
			l.checkArgCount(sc, "Million8.pack8", rawArgs, 0, sp)
			retT := ir.TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes))
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Pack8, Target: tgt, Type: retT, Span: sp}, retT
		case "spell8":
			l.checkArgCount(sc, "Million8.spell8", rawArgs, 0, sp)
			retT := ir.TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes))
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Spell8, Target: tgt, Type: retT, Span: sp}, retT
		case "band_bin":
			var band int
			if l.checkArgCount(sc, "Million8.band_bin", rawArgs, 1, sp) {
				band, _ = l.parseMillion8ConstInt(rawArgs[0], "band_bin band index")
			}
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: tgt, Index: band, Type: ir.TBandBin(), Span: sp}, ir.TBandBin()
		case "feature":
			var field string
			if l.checkArgCount(sc, "Million8.feature", rawArgs, 1, sp) {
				field, _ = l.parseMillion8ConstField(rawArgs[0], "feature field")
			}
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: tgt, Field: field, Type: ir.TLevelCode(), Span: sp}, ir.TLevelCode()
		case "as_raw":
			l.checkArgCount(sc, "Million8.as_raw", rawArgs, 0, sp)
			retT := ir.TMillion8(million8cat.SchemaRaw)
			return &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8AsRaw, Target: tgt, Type: retT, Span: sp}, retT
		case "as_schema":
			schema, _ := l.parseMillion8SchemaTypeArg(targs, "as_schema", sp)
			l.checkArgCount(sc, "Million8.as_schema", rawArgs, 0, sp)
			retT := ir.TMillion8(schema)
			return &ir.Expr{
				Kind:           ir.ExprMillion8Op,
				Million8Op:     ir.M8AsSchema,
				Target:         tgt,
				Million8Schema: schema,
				Type:           retT,
				Span:           sp,
			}, retT
		}
	}
	l.addErr(ir.ErrType, sp, "unknown method %q on type %s", method, rt)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}
