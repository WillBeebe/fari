package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func (c *exprCompiler) inferMillion8OpType(_ *lexScope, e *ir.Expr) *ir.Type {
	switch e.Million8Op {
	case ir.M8MillionID:
		return ir.TResult(ir.TMillionID(), ir.TUnit())
	case ir.M8IDValue, ir.M8BinValue, ir.M8LevelValue:
		return ir.TUInt32()
	case ir.M8Word8, ir.M8AsRaw:
		return ir.TMillion8(million8cat.SchemaRaw)
	case ir.M8AsSchema:
		schema := e.Million8Schema
		if schema == "" {
			schema = million8cat.SchemaRaw
		}
		return ir.TMillion8(schema)
	case ir.M8Lane:
		return ir.TMillionID()
	case ir.M8LaneAt:
		return ir.TOption(ir.TMillionID())
	case ir.M8Pack8:
		return ir.TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes))
	case ir.M8Unpack8, ir.M8Parse8:
		return ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit())
	case ir.M8Spell8:
		return ir.TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes))
	case ir.M8BandBin:
		return ir.TBandBin()
	case ir.M8Feature, ir.M8Tile:
		return ir.TLevelCode()
	default:
		return ir.TUnit()
	}
}

func (c *exprCompiler) million8TargetExpr(e *ir.Expr) *ir.Expr {
	if e.Target != nil {
		return e.Target
	}
	if e.Value != nil {
		return e.Value
	}
	if len(e.Args) > 0 {
		return e.Args[0]
	}
	return nil
}

func (c *exprCompiler) emitMillion8OpTo(scope *lexScope, target string, e *ir.Expr, _ *ir.Type) bool {
	c.em.useHelper("million8")
	assign := func(rhs string) {
		if target != "" {
			fmt.Fprintf(c.out, "%s = %s\n", target, rhs)
		} else {
			fmt.Fprintf(c.out, "_ = %s\n", rhs)
		}
	}

	switch e.Million8Op {
	case ir.M8MillionID:
		av, term := c.emitExpr(scope, e.Args[0])
		if term {
			return true
		}
		assign(fmt.Sprintf("f5MillionIDMake(uint32(%s))", av))
		return false

	case ir.M8IDValue:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8IDValue(%s)", tv))
		return false

	case ir.M8Word8:
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			v, term := c.emitExpr(scope, a)
			if term {
				return true
			}
			args[i] = v
		}
		assign(fmt.Sprintf("f5Million8Word8(%s)", strings.Join(args, ", ")))
		return false

	case ir.M8Lane:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Lane(%s, %d)", tv, e.Index))
		return false

	case ir.M8LaneAt:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		iv, iTerm := c.emitExpr(scope, e.Args[0])
		if iTerm {
			return true
		}
		assign(fmt.Sprintf("f5Million8LaneAt(%s, uint32(%s))", tv, iv))
		return false

	case ir.M8Pack8:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Pack8(%s)", tv))
		return false

	case ir.M8Unpack8:
		av, term := c.emitExpr(scope, e.Args[0])
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Unpack8(%s)", av))
		return false

	case ir.M8Parse8:
		av, term := c.emitExpr(scope, e.Args[0])
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Parse8(%s)", av))
		return false

	case ir.M8Spell8:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Spell8(%s)", tv))
		return false

	case ir.M8BandBin:
		tgtExpr := c.million8TargetExpr(e)
		schema := e.Million8Schema
		if schema == "" && tgtExpr != nil {
			if rt := c.em.resolveAlias(c.exprType(scope, tgtExpr)); rt != nil && rt.Kind == ir.TypeMillion8 {
				schema = rt.Name
			}
		}
		s, ok := million8cat.LookupSchema(schema)
		if !ok {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "band_bin unknown Million8 schema %q", schema).WithTarget(string(c.em.target)))
			return false
		}
		if e.Index < 0 {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "band_bin index %d cannot be negative", e.Index).WithTarget(string(c.em.target)))
			return false
		}
		if _, _, err := million8cat.ResolveBandBin(s, uint64(e.Index)); err != nil {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "band_bin failed: %v", err).WithTarget(string(c.em.target)))
			return false
		}
		tv, term := c.emitExpr(scope, tgtExpr)
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8BandBin(%s, %d)", tv, e.Index))
		return false

	case ir.M8BinValue:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8BinValue(%s)", tv))
		return false

	case ir.M8Feature:
		tgtExpr := c.million8TargetExpr(e)
		schema := e.Million8Schema
		if schema == "" && tgtExpr != nil {
			if rt := c.em.resolveAlias(c.exprType(scope, tgtExpr)); rt != nil && rt.Kind == ir.TypeMillion8 {
				schema = rt.Name
			}
		}
		s, ok := million8cat.LookupSchema(schema)
		if !ok {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "feature unknown Million8 schema %q", schema).WithTarget(string(c.em.target)))
			return false
		}
		lane, _, err := million8cat.ResolveFeature(s, e.Field)
		if err != nil {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "feature failed: %v", err).WithTarget(string(c.em.target)))
			return false
		}
		tv, term := c.emitExpr(scope, tgtExpr)
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Feature(%s, %d)", tv, lane))
		return false

	case ir.M8LevelValue:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8LevelValue(%s)", tv))
		return false

	case ir.M8Tile:
		tgtExpr := c.million8TargetExpr(e)
		schema := e.Million8Schema
		if schema == "" && tgtExpr != nil {
			if rt := c.em.resolveAlias(c.exprType(scope, tgtExpr)); rt != nil && rt.Kind == ir.TypeSeq {
				if el := c.em.resolveAlias(rt.Elem); el != nil && el.Kind == ir.TypeMillion8 {
					schema = el.Name
				}
			}
		}
		s, ok := million8cat.LookupSchema(schema)
		if !ok {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "tile unknown Million8 schema %q", schema).WithTarget(string(c.em.target)))
			return false
		}
		if e.TileX < 0 || e.TileY < 0 {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "tile coordinates (%d,%d) must be non-negative", e.TileX, e.TileY).WithTarget(string(c.em.target)))
			return false
		}
		wordIdx, lane, _, _, err := million8cat.ResolveTile(s, uint64(e.TileX), uint64(e.TileY), e.Field)
		if err != nil {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "tile failed: %v", err).WithTarget(string(c.em.target)))
			return false
		}
		tv, term := c.emitExpr(scope, tgtExpr)
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8Tile(%s, %d, %d)", tv, wordIdx, lane))
		return false

	case ir.M8AsRaw:
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8ValidateCopy(%s)", tv))
		return false

	case ir.M8AsSchema:
		if _, ok := million8cat.LookupSchema(e.Million8Schema); !ok {
			c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "as_schema unknown Million8 schema %q", e.Million8Schema).WithTarget(string(c.em.target)))
			return false
		}
		tv, term := c.emitExpr(scope, c.million8TargetExpr(e))
		if term {
			return true
		}
		assign(fmt.Sprintf("f5Million8ValidateCopy(%s)", tv))
		return false

	default:
		c.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unsupported million8 op %q", e.Million8Op).WithTarget(string(c.em.target)))
		return false
	}
}

func (e *emitter) buildMillion8RuntimeSection() string {
	f5fmt := e.useImport("f5fmt", "fmt")
	return `type F5MillionID = uint32
type F5Million8 = [8]uint32
type F5BandBin = uint32
type F5LevelCode = uint32

const (
	f5Million8Count   uint32 = 1000000
	f5Million8MaxID   uint32 = 999999
	f5Million8Lanes   int    = 8
	f5Million8Bytes   int    = 20
	f5Million8Literal int    = 64
	f5Million8IDBits  int    = 20
	f5Million8IDMask  uint32 = (1 << 20) - 1
)

func f5Million8CheckID(v uint32) error {
	if v >= f5Million8Count {
		return ` + f5fmt + `.Errorf("MillionID %d out of range [0, %d]", v, f5Million8MaxID)
	}
	return nil
}

func f5Million8CheckBandBin(v uint32) error {
	if v >= 100 {
		return ` + f5fmt + `.Errorf("BandBin %d out of range [0, 99]", v)
	}
	return nil
}

func f5Million8ValidateWord(w F5Million8) error {
	for i := 0; i < f5Million8Lanes; i++ {
		if w[i] >= f5Million8Count {
			return ` + f5fmt + `.Errorf("Million8 lane %d ID %d out of range [0, %d]", i, w[i], f5Million8MaxID)
		}
	}
	return nil
}

func f5MillionIDMake(v uint32) F5Result[F5MillionID, F5Unit] {
	if v >= f5Million8Count {
		return F5Result[F5MillionID, F5Unit]{Ok: false, Err: F5Unit{}}
	}
	return F5Result[F5MillionID, F5Unit]{Ok: true, Val: v}
}

func f5Million8IDValue(v F5MillionID) uint32 {
	if err := f5Million8CheckID(v); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	return v
}

func f5Million8Word8(l0, l1, l2, l3, l4, l5, l6, l7 F5MillionID) F5Million8 {
	w := F5Million8{l0, l1, l2, l3, l4, l5, l6, l7}
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	return w
}

func f5Million8ValidateCopy(w F5Million8) F5Million8 {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	return w
}

func f5Million8Lane(w F5Million8, idx int) F5MillionID {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	if idx < 0 || idx >= f5Million8Lanes {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("lane index %d outside 0..7", idx)})
	}
	return w[idx]
}

func f5Million8LaneAt(w F5Million8, idx uint32) F5Option[F5MillionID] {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	if idx >= uint32(f5Million8Lanes) {
		return F5Option[F5MillionID]{Some: false}
	}
	return F5Option[F5MillionID]{Some: true, Val: w[idx]}
}

func f5Million8Pack8(w F5Million8) []byte {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	dst := make([]byte, f5Million8Bytes)
	var acc uint32
	var n, j int
	for _, id := range w {
		acc = (acc << f5Million8IDBits) | id
		n += f5Million8IDBits
		for n >= 8 {
			n -= 8
			dst[j] = byte(acc >> n)
			j++
		}
	}
	return dst
}

func f5Million8Unpack8(data []byte) F5Result[F5Million8, F5Unit] {
	if len(data) != f5Million8Bytes {
		return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
	}
	var w F5Million8
	var acc uint32
	var n, j int
	for _, b := range data {
		acc = (acc << 8) | uint32(b)
		n += 8
		if n >= f5Million8IDBits {
			n -= f5Million8IDBits
			w[j] = (acc >> n) & f5Million8IDMask
			j++
		}
	}
	if err := f5Million8ValidateWord(w); err != nil {
		return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
	}
	return F5Result[F5Million8, F5Unit]{Ok: true, Val: w}
}

func f5Million8Spell8(w F5Million8) string {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	var buf [f5Million8Literal]byte
	for i, v := range w {
		off := i * 8
		buf[off] = '<'
		buf[off+7] = '>'
		for k := 6; k > 0; k-- {
			buf[off+k] = '0' + byte(v%10)
			v /= 10
		}
	}
	return string(buf[:])
}

func f5Million8Parse8(text string) F5Result[F5Million8, F5Unit] {
	if len(text) != f5Million8Literal {
		return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
	}
	var w F5Million8
	for i := 0; i < f5Million8Lanes; i++ {
		off := i * 8
		if text[off] != '<' || text[off+7] != '>' {
			return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
		}
		var v uint32
		for j := 1; j < 7; j++ {
			c := text[off+j]
			if c < '0' || c > '9' {
				return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
			}
			v = v*10 + uint32(c-'0')
		}
		w[i] = v
	}
	if err := f5Million8ValidateWord(w); err != nil {
		return F5Result[F5Million8, F5Unit]{Ok: false, Err: F5Unit{}}
	}
	return F5Result[F5Million8, F5Unit]{Ok: true, Val: w}
}

func f5Million8BandBin(w F5Million8, band int) F5BandBin {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	if band < 0 || band >= 24 {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("band %d outside 0..23", band)})
	}
	lane := band / 3
	var div uint32
	switch band % 3 {
	case 0:
		div = 10000
	case 1:
		div = 100
	default:
		div = 1
	}
	return (w[lane] / div) % 100
}

func f5Million8BinValue(v F5BandBin) uint32 {
	if err := f5Million8CheckBandBin(v); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	return v
}

func f5Million8Feature(w F5Million8, lane int) F5LevelCode {
	if err := f5Million8ValidateWord(w); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	if lane < 0 || lane >= f5Million8Lanes {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("feature lane %d outside 0..7", lane)})
	}
	return w[lane]
}

func f5Million8LevelValue(v F5LevelCode) uint32 {
	if err := f5Million8CheckID(v); err != nil {
		panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()})
	}
	return v
}

func f5Million8Tile(words []F5Million8, wordIdx, lane int) F5LevelCode {
	if len(words) != 144 {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("tile requires 144 words, got %d", len(words))})
	}
	for i, w := range words {
		if err := f5Million8ValidateWord(w); err != nil {
			panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("tile word %d: %v", i, err)})
		}
	}
	if wordIdx < 0 || wordIdx >= 144 || lane < 0 || lane >= f5Million8Lanes {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("tile wordIdx=%d lane=%d out of range", wordIdx, lane)})
	}
	return words[wordIdx][lane]
}

`
}
