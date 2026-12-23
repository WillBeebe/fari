package ir

import "github.com/WillBeebe/fari/wire/million8cat"

func (vs *verifyState) checkUnexpectedMillion8Fields(e *Expr) {
	if e.Kind != ExprMillion8Op {
		if e.Million8Op != "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept million8_op", e.Kind))
		}
		if e.Million8Schema != "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept million8_schema", e.Kind))
		}
		if e.TileX != 0 || e.TileY != 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept tile coordinates", e.Kind))
		}
	}
	if (e.Kind != ExprConst || e.ConstKind != ConstMillion8) && len(e.Million8IDs) > 0 {
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept million8_ids", e.Kind))
	}
}

func (vs *verifyState) checkConstMillion8(e *Expr) *Type {
	vs.usesMillion8 = true
	if len(e.Million8IDs) != million8cat.Lanes {
		vs.addDiag(NewDiag(ErrBound, e.Span, "million8 literal requires exactly %d lane IDs, got %d", million8cat.Lanes, len(e.Million8IDs)))
		return TMillion8(million8cat.SchemaRaw)
	}
	for i, id := range e.Million8IDs {
		if !million8cat.ID(id).Valid() {
			vs.addDiag(NewDiag(ErrBound, e.Span, "million8 literal lane %d ID %d out of range [0, %d]", i, id, million8cat.MaxID))
		}
	}
	return TMillion8(million8cat.SchemaRaw)
}

func (vs *verifyState) checkMillion8OpExpr(ctx *checkCtx, e *Expr) *Type {
	vs.usesMillion8 = true
	if e.Million8Op != M8Tile && (e.TileX != 0 || e.TileY != 0) {
		vs.addDiag(NewDiag(ErrType, e.Span, "million8 op %s does not accept tile coordinates", e.Million8Op))
	}
	if e.Million8Op != M8AsSchema && e.Million8Schema != "" {
		vs.addDiag(NewDiag(ErrType, e.Span, "million8 op %s does not accept million8_schema", e.Million8Op))
	}
	if e.Million8Op != M8Feature && e.Million8Op != M8Tile && e.Field != "" {
		vs.addDiag(NewDiag(ErrType, e.Span, "million8 op %s does not accept field %q", e.Million8Op, e.Field))
	}
	if e.Million8Op != M8Lane && e.Million8Op != M8BandBin && e.Index != 0 {
		vs.addDiag(NewDiag(ErrType, e.Span, "million8 op %s does not accept index %d", e.Million8Op, e.Index))
	}

	exprs, types, ok := vs.collectOperands(ctx, e, "million8 op "+string(e.Million8Op), true)
	requireCount := func(want int) bool {
		if len(exprs) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op %s expects %d operand(s), got %d", e.Million8Op, want, len(exprs)))
			return false
		}
		return ok
	}
	requireMillion8 := func(idx int) (*Type, *million8cat.Schema) {
		r := vs.resolveType(types[idx])
		if r == nil || r.Kind != TypeMillion8 {
			vs.addDiag(NewDiag(ErrType, exprs[idx].Span, "million8 op %s operand %d must be Million8<S>, got %s", e.Million8Op, idx, types[idx]))
			return nil, nil
		}
		sc, found := million8cat.LookupSchema(r.Name)
		if !found {
			vs.addDiag(NewDiag(ErrType, exprs[idx].Span, "million8 op %s operand %d has unknown Million8 schema %q", e.Million8Op, idx, r.Name))
			return nil, nil
		}
		return r, sc
	}

	switch e.Million8Op {
	case M8MillionID:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeUInt32 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op million_id requires UInt32 operand, got %s", types[0]))
			return nil
		}
		return TResult(TMillionID(), TUnit())

	case M8IDValue:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeMillionID {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op id_value requires MillionID operand, got %s", types[0]))
			return nil
		}
		return TUInt32()

	case M8Word8:
		if !requireCount(million8cat.Lanes) {
			return nil
		}
		valid := true
		for i := 0; i < million8cat.Lanes; i++ {
			ri := vs.resolveType(types[i])
			if ri == nil || ri.Kind != TypeMillionID {
				vs.addDiag(NewDiag(ErrType, exprs[i].Span, "million8 op word8 operand %d must be MillionID, got %s", i, types[i]))
				valid = false
			}
		}
		if !valid {
			return nil
		}
		return TMillion8(million8cat.SchemaRaw)

	case M8Lane:
		if !requireCount(1) {
			return nil
		}
		if _, sc := requireMillion8(0); sc == nil {
			return nil
		}
		if e.Index < 0 || e.Index >= million8cat.Lanes {
			vs.addDiag(NewDiag(ErrBound, e.Span, "million8 op lane index %d out of range [0, %d]", e.Index, million8cat.Lanes-1))
			return nil
		}
		return TMillionID()

	case M8LaneAt:
		if !requireCount(2) {
			return nil
		}
		if _, sc := requireMillion8(0); sc == nil {
			return nil
		}
		r1 := vs.resolveType(types[1])
		if r1 == nil || r1.Kind != TypeUInt32 {
			vs.addDiag(NewDiag(ErrType, exprs[1].Span, "million8 op lane_at index must be UInt32, got %s", types[1]))
			return nil
		}
		return TOption(TMillionID())

	case M8Pack8:
		if !requireCount(1) {
			return nil
		}
		if _, sc := requireMillion8(0); sc == nil {
			return nil
		}
		return TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes))

	case M8Unpack8:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeBytes {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op unpack8 requires Bytes<%d,%d> operand, got %s", million8cat.WordBytes, million8cat.WordBytes, types[0]))
			return nil
		}
		want := TBytes(uint64(million8cat.WordBytes), uint64(million8cat.WordBytes))
		if !vs.exprFitsType(exprs[0], types[0], want) {
			vs.addDiag(NewDiag(ErrBound, exprs[0].Span, "million8 op unpack8 requires exact %s operand, got %s", want, types[0]))
			return nil
		}
		return TResult(TMillion8(million8cat.SchemaRaw), TUnit())

	case M8Parse8:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeUtf8 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op parse8 requires Utf8<%d,%d> operand, got %s", million8cat.LiteralBytes, million8cat.LiteralBytes, types[0]))
			return nil
		}
		want := TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes))
		if !vs.exprFitsType(exprs[0], types[0], want) {
			vs.addDiag(NewDiag(ErrBound, exprs[0].Span, "million8 op parse8 requires exact %s operand, got %s", want, types[0]))
			return nil
		}
		return TResult(TMillion8(million8cat.SchemaRaw), TUnit())

	case M8Spell8:
		if !requireCount(1) {
			return nil
		}
		if _, sc := requireMillion8(0); sc == nil {
			return nil
		}
		return TUtf8(uint64(million8cat.LiteralBytes), uint64(million8cat.LiteralBytes))

	case M8BandBin:
		if !requireCount(1) {
			return nil
		}
		_, sc := requireMillion8(0)
		if sc == nil {
			return nil
		}
		if sc.Family != "spectral" || sc.BandCount != 24 || sc.MinWords != 1 || sc.MaxWords != 1 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op band_bin requires a 24-band spectral schema (AudioCausal1 or SpectralCenteredV1), got Million8<%s>", sc.ID))
			return nil
		}
		if e.Index < 0 || e.Index >= sc.BandCount {
			vs.addDiag(NewDiag(ErrBound, e.Span, "million8 op band_bin band index %d out of range [0, %d]", e.Index, sc.BandCount-1))
			return nil
		}
		if _, _, err := million8cat.ResolveBandBin(sc, uint64(e.Index)); err != nil {
			vs.addDiag(NewDiag(ErrBound, e.Span, "million8 op band_bin: %v", err))
			return nil
		}
		return TBandBin()

	case M8BinValue:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeBandBin {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op bin_value requires BandBin operand, got %s", types[0]))
			return nil
		}
		return TUInt32()

	case M8Feature:
		if !requireCount(1) {
			return nil
		}
		_, sc := requireMillion8(0)
		if sc == nil {
			return nil
		}
		if !sc.FixedWords || sc.MinWords != 1 || sc.MaxWords != 1 || len(sc.Features) == 0 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op feature requires a 1-word feature schema (NoiseCausal1 or Motion1), got Million8<%s>", sc.ID))
			return nil
		}
		if e.Field == "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op feature requires non-empty feature field name"))
			return nil
		}
		if _, _, err := million8cat.ResolveFeature(sc, e.Field); err != nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op feature: %v", err))
			return nil
		}
		return TLevelCode()

	case M8LevelValue:
		if !requireCount(1) {
			return nil
		}
		r0 := vs.resolveType(types[0])
		if r0 == nil || r0.Kind != TypeLevelCode {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op level_value requires LevelCode operand, got %s", types[0]))
			return nil
		}
		return TUInt32()

	case M8Tile:
		if !requireCount(1) {
			return nil
		}
		seqT := vs.resolveType(types[0])
		if seqT == nil || seqT.Kind != TypeSeq {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op tile requires Seq<Million8<S>,%d,%d> operand, got %s", million8cat.MaxWindowWords, million8cat.MaxWindowWords, types[0]))
			return nil
		}
		elemT := vs.resolveType(seqT.Elem)
		if elemT == nil || elemT.Kind != TypeMillion8 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op tile sequence element must be Million8<S>, got %s", seqT.Elem))
			return nil
		}
		sc, found := million8cat.LookupSchema(elemT.Name)
		if !found {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op tile has unknown Million8 schema %q", elemT.Name))
			return nil
		}
		if sc.Family != "tiles" || sc.GridCols != 16 || sc.GridRows != 9 || sc.MinWords != million8cat.MaxWindowWords || sc.MaxWords != million8cat.MaxWindowWords || len(sc.Features) == 0 {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op tile requires a 16x9 tile schema (VideoTiles1, StillTiles1, or PictureTilesV1), got Million8<%s>", sc.ID))
			return nil
		}
		wantSeq := TSeq(elemT, uint64(sc.MinWords), uint64(sc.MaxWords))
		if !vs.exprFitsType(exprs[0], types[0], wantSeq) {
			vs.addDiag(NewDiag(ErrBound, exprs[0].Span, "million8 op tile requires exact %s operand, got %s", wantSeq, types[0]))
			return nil
		}
		if e.TileX < 0 || e.TileX >= sc.GridCols || e.TileY < 0 || e.TileY >= sc.GridRows {
			vs.addDiag(NewDiag(ErrBound, e.Span, "million8 op tile coordinates (%d,%d) outside %dx%d grid (x in 0..%d, y in 0..%d)",
				e.TileX, e.TileY, sc.GridCols, sc.GridRows, sc.GridCols-1, sc.GridRows-1))
			return nil
		}
		if e.Field == "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op tile requires non-empty tile feature field name"))
			return nil
		}
		if _, _, _, _, err := million8cat.ResolveTile(sc, uint64(e.TileX), uint64(e.TileY), e.Field); err != nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op tile: %v", err))
			return nil
		}
		return TLevelCode()

	case M8AsRaw:
		if !requireCount(1) {
			return nil
		}
		if _, sc := requireMillion8(0); sc == nil {
			return nil
		}
		return TMillion8(million8cat.SchemaRaw)

	case M8AsSchema:
		if !requireCount(1) {
			return nil
		}
		_, srcSchema := requireMillion8(0)
		if srcSchema == nil {
			return nil
		}
		if srcSchema.ID != million8cat.SchemaRaw {
			vs.addDiag(NewDiag(ErrType, exprs[0].Span, "million8 op as_schema requires Million8<Raw> operand, got Million8<%s>; convert via as_raw first", srcSchema.ID))
			return nil
		}
		if e.Million8Schema == "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op as_schema requires target schema ID"))
			return nil
		}
		if _, found := million8cat.LookupSchema(e.Million8Schema); !found {
			vs.addDiag(NewDiag(ErrType, e.Span, "million8 op as_schema references unknown Million8 schema %q", e.Million8Schema))
			return nil
		}
		return TMillion8(e.Million8Schema)

	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown million8 op %q", e.Million8Op))
		return nil
	}
}
