package ir_test

import (
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestSoundnessWorstCaseBoundsNegative(t *testing.T) {
	sp := spanAt("bounds_neg.fari", 12, 1)
	seqB1 := ir.TSeq(ir.TBool(), 1, 1)
	seqB2 := ir.TSeq(ir.TBool(), 2, 2)
	seqB01 := ir.TSeq(ir.TBool(), 0, 1)
	seqB12 := ir.TSeq(ir.TBool(), 1, 2)
	map8 := ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8)
	set4 := ir.TSet(ir.TInt64(), 4)
	set6 := ir.TSet(ir.TInt64(), 6)
	set8 := ir.TSet(ir.TInt64(), 8)
	q8 := ir.TQueue(ir.TInt64(), 8)
	pq8 := ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 8)
	u14 := ir.TUtf8(1, 4)
	u44 := ir.TUtf8(4, 4)
	u04 := ir.TUtf8(0, 4)
	u08 := ir.TUtf8(0, 8)
	u88 := ir.TUtf8(8, 8)
	u02 := ir.TUtf8(0, 2)
	b14 := ir.TBytes(1, 4)
	b24 := ir.TBytes(2, 4)
	b44 := ir.TBytes(4, 4)

	baseParams := []ir.ParamDecl{
		{Name: "s1", Type: seqB1, Span: sp},
		{Name: "s1b", Type: seqB1, Span: sp},
		{Name: "s2", Type: seqB2, Span: sp},
		{Name: "i", Type: ir.TUInt64(), Span: sp},
		{Name: "j", Type: ir.TUInt64(), Span: sp},
		{Name: "m8", Type: map8, Span: sp},
		{Name: "st4a", Type: set4, Span: sp},
		{Name: "st4b", Type: set4, Span: sp},
		{Name: "st6", Type: set6, Span: sp},
		{Name: "st8", Type: set8, Span: sp},
		{Name: "q8", Type: q8, Span: sp},
		{Name: "pq8", Type: pq8, Span: sp},
		{Name: "u14a", Type: u14, Span: sp},
		{Name: "u14b", Type: u14, Span: sp},
		{Name: "u44", Type: u44, Span: sp},
		{Name: "u04", Type: u04, Span: sp},
		{Name: "u08", Type: u08, Span: sp},
		{Name: "u88", Type: u88, Span: sp},
		{Name: "u02", Type: u02, Span: sp},
		{Name: "parts3", Type: ir.TSeq(u04, 0, 3), Span: sp},
		{Name: "b14a", Type: b14, Span: sp},
		{Name: "b14b", Type: b14, Span: sp},
		{Name: "b24", Type: b24, Span: sp},
		{Name: "b44", Type: b44, Span: sp},
	}

	cases := []struct {
		name             string
		disableMaxAlloc  bool
		maxAllocOverride uint64
		effects          ir.EffectRow
		params           []ir.ParamDecl
		ret              *ir.Type
		body             *ir.Expr
		wantCode         ir.DiagCode
	}{
		// Exact three @ver-3p-2 gen-2 dissent repros:
		{
			name: "seq_concat_two_singletons_plain_0_1",
			ret:  seqB01,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat,
				Target: ir.EVar("s1", seqB1, sp),
				Args:   []*ir.Expr{ir.EVar("s1b", seqB1, sp)},
				Type:   seqB01, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "seq_slice_0_2_of_len2_plain_0_1",
			ret:  seqB01,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice,
				Target: ir.EVar("s2", seqB2, sp),
				Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)},
				Type:   seqB01, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "seq_append_full_singleton_unchanged_max_1_1",
			ret:  seqB1,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend,
				Target: ir.EVar("s1", seqB1, sp),
				Args:   []*ir.Expr{ir.EBool(true, sp)},
				Type:   seqB1, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "seq_append_full_singleton_plain_0_1",
			ret:  seqB01,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend,
				Target: ir.EVar("s1", seqB1, sp),
				Args:   []*ir.Expr{ir.EBool(true, sp)},
				Type:   seqB01, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		// Slice dynamic/inverted & overflow edge cases:
		{
			name: "seq_slice_dynamic_indices_narrow_plain",
			ret:  seqB01,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice,
				Target: ir.EVar("s2", seqB2, sp),
				Args:   []*ir.Expr{ir.EVar("i", ir.TUInt64(), sp), ir.EVar("j", ir.TUInt64(), sp)},
				Type:   seqB01, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "seq_slice_dynamic_indices_nonzero_min_plain",
			ret:  seqB12,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice,
				Target: ir.EVar("s2", seqB2, sp),
				Args:   []*ir.Expr{ir.EVar("i", ir.TUInt64(), sp), ir.EVar("j", ir.TUInt64(), sp)},
				Type:   seqB12, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "seq_slice_inverted_const_range",
			ret:  ir.TSeq(ir.TBool(), 0, 2),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice,
				Target: ir.EVar("s2", seqB2, sp),
				Args:   []*ir.Expr{ir.EUInt(2, ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp)},
				Type:   ir.TSeq(ir.TBool(), 0, 2), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name:            "seq_concat_uint64_overflow_plain",
			disableMaxAlloc: true,
			params: []ir.ParamDecl{
				{Name: "bigA", Type: ir.TSeq(ir.TBool(), 0, uint64(1)<<63), Span: sp},
				{Name: "bigB", Type: ir.TSeq(ir.TBool(), 0, uint64(1)<<63), Span: sp},
			},
			ret: ir.TSeq(ir.TBool(), 0, math.MaxUint64),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat,
				Target: ir.EVar("bigA", ir.TSeq(ir.TBool(), 0, uint64(1)<<63), sp),
				Args:   []*ir.Expr{ir.EVar("bigB", ir.TSeq(ir.TBool(), 0, uint64(1)<<63), sp)},
				Type:   ir.TSeq(ir.TBool(), 0, math.MaxUint64), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name:            "seq_append_uint64_overflow_plain",
			disableMaxAlloc: true,
			params: []ir.ParamDecl{
				{Name: "big", Type: ir.TSeq(ir.TBool(), 0, math.MaxUint64), Span: sp},
			},
			ret: ir.TSeq(ir.TBool(), 0, math.MaxUint64),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend,
				Target: ir.EVar("big", ir.TSeq(ir.TBool(), 0, math.MaxUint64), sp),
				Args:   []*ir.Expr{ir.EBool(true, sp)},
				Type:   ir.TSeq(ir.TBool(), 0, math.MaxUint64), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name:             "seq_concat_unannotated_exceeds_profile_max_alloc",
			maxAllocOverride: 8,
			params: []ir.ParamDecl{
				{Name: "a", Type: ir.TSeq(ir.TBool(), 0, 5), Span: sp},
				{Name: "b", Type: ir.TSeq(ir.TBool(), 0, 5), Span: sp},
			},
			ret: ir.TSeq(ir.TBool(), 0, 8),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat,
				Target: ir.EVar("a", ir.TSeq(ir.TBool(), 0, 5), sp),
				Args:   []*ir.Expr{ir.EVar("b", ir.TSeq(ir.TBool(), 0, 5), sp)},
				Span:   sp,
			},
			wantCode: ir.ErrLimit,
		},
		// Map/Set/Queue/PQueue worst-case bounds:
		{
			name: "map_put_unchanged_cap_plain",
			ret:  map8,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut,
				Target: ir.EVar("m8", map8, sp),
				Args:   []*ir.Expr{ir.EStr("k", 16, sp), ir.EInt(1, ir.TInt64(), sp)},
				Type:   map8, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "set_add_unchanged_cap_plain",
			ret:  set8,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd,
				Target: ir.EVar("st8", set8, sp),
				Args:   []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)},
				Type:   set8, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "set_union_unchanged_cap_plain",
			ret:  set4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSetUnion,
				Target: ir.EVar("st4a", set4, sp),
				Args:   []*ir.Expr{ir.EVar("st4b", set4, sp)},
				Type:   set4, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "set_intersect_narrow_plain",
			ret:  ir.TSet(ir.TInt64(), 3),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSetIntersect,
				Target: ir.EVar("st4a", set4, sp),
				Args:   []*ir.Expr{ir.EVar("st6", set6, sp)},
				Type:   ir.TSet(ir.TInt64(), 3), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "set_diff_narrow_plain",
			ret:  ir.TSet(ir.TInt64(), 3),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSetDiff,
				Target: ir.EVar("st4a", set4, sp),
				Args:   []*ir.Expr{ir.EVar("st6", set6, sp)},
				Type:   ir.TSet(ir.TInt64(), 3), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "queue_push_unchanged_cap_plain",
			ret:  q8,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush,
				Target: ir.EVar("q8", q8, sp),
				Args:   []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)},
				Type:   q8, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "pqueue_push_unchanged_cap_plain",
			ret:  pq8,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush,
				Target: ir.EVar("pq8", pq8, sp),
				Args:   []*ir.Expr{ir.EStr("a", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)},
				Type:   pq8, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		// String/Bytes/Regex/JSON/Cast/Quorum worst-case bounds:
		{
			name: "str_concat_narrow_plain",
			ret:  u04,
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrConcat,
				Args: []*ir.Expr{ir.EVar("u14a", u14, sp), ir.EVar("u14b", u14, sp)},
				Type: u04, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_byte_slice_0_4_narrow_plain",
			ret:  u02,
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice,
				Target: ir.EVar("u44", u44, sp),
				Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(4, ir.TUInt64(), sp)},
				Type:   u02, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_scalar_slice_0_2_narrow_plain",
			ret:  u04,
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice,
				Target: ir.EVar("u88", u88, sp),
				Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)},
				Type:   u04, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_split_narrow_seq_max_plain",
			ret:  ir.TSeq(u04, 0, 4),
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrSplit,
				Target: ir.EVar("u04", u04, sp),
				Args:   []*ir.Expr{ir.EVar("u02", u02, sp)},
				Type:   ir.TSeq(u04, 0, 4), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_split_narrow_elem_max_plain",
			ret:  ir.TSeq(u02, 0, 5),
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrSplit,
				Target: ir.EVar("u04", u04, sp),
				Args:   []*ir.Expr{ir.EVar("u02", u02, sp)},
				Type:   ir.TSeq(u02, 0, 5), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_split_nonzero_min_plain",
			ret:  ir.TSeq(u04, 1, 5),
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrSplit,
				Target: ir.EVar("u04", u04, sp),
				Args:   []*ir.Expr{ir.EVar("u02", u02, sp)},
				Type:   ir.TSeq(u04, 1, 5), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "str_join_narrow_plain",
			ret:  ir.TUtf8(0, 15),
			body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrJoin,
				Args: []*ir.Expr{ir.EVar("parts3", ir.TSeq(u04, 0, 3), sp), ir.EVar("u02", u02, sp)},
				Type: ir.TUtf8(0, 15), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "bytes_concat_narrow_plain",
			ret:  ir.TBytes(0, 4),
			body: &ir.Expr{
				Kind: ir.ExprBytesOp, BytesOp: ir.BytesConcat,
				Args: []*ir.Expr{ir.EVar("b14a", b14, sp), ir.EVar("b14b", b14, sp)},
				Type: ir.TBytes(0, 4), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "bytes_slice_0_4_narrow_plain",
			ret:  ir.TBytes(0, 2),
			body: &ir.Expr{
				Kind: ir.ExprBytesOp, BytesOp: ir.BytesSlice,
				Target: ir.EVar("b44", b44, sp),
				Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(4, ir.TUInt64(), sp)},
				Type:   ir.TBytes(0, 2), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "bytes_hex_encode_narrow_plain",
			ret:  u04,
			body: &ir.Expr{
				Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode,
				Target: ir.EVar("b24", b24, sp),
				Type:   u04, Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "regex_find_narrow_plain",
			ret:  ir.TOption(u04),
			body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexFind, Pattern: `a+`, MaxInputBytes: 32, MaxSteps: 32,
				Args: []*ir.Expr{ir.EVar("u08", u08, sp)},
				Type: ir.TOption(u04), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "regex_capture_narrow_groups_plain",
			ret:  ir.TOption(ir.TSeq(u08, 0, 2)),
			body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `(a)(b)`, MaxInputBytes: 32, MaxSteps: 32,
				Args: []*ir.Expr{ir.EVar("u08", u08, sp)},
				Type: ir.TOption(ir.TSeq(u08, 0, 2)), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "regex_replace_narrow_plain",
			ret:  ir.TUtf8(0, 13),
			body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `a`, MaxInputBytes: 32, MaxSteps: 32,
				Args: []*ir.Expr{ir.EVar("u04", u04, sp), ir.EVar("u02", u02, sp)},
				Type: ir.TUtf8(0, 13), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "json_encode_plain_utf8_rejected",
			ret:  ir.TUtf8(0, 64),
			body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: ir.EInt(7, ir.TInt64(), sp),
				Type:  ir.TUtf8(0, 64), Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "cast_seq_narrow_plain_rejected",
			ret:  seqB01,
			body: &ir.Expr{
				Kind: ir.ExprCast, Value: ir.EVar("s2", seqB2, sp),
				Type: seqB01, Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "cast_utf8_narrow_plain_rejected",
			ret:  u04,
			body: &ir.Expr{
				Kind: ir.ExprCast, Value: ir.EVar("u08", u08, sp),
				Type: u04, Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name:    "quorum_narrow_plain_seq_rejected",
			effects: ir.NewEffectRow(string(ir.EffAwait)),
			ret:     ir.TSeq(ir.TBool(), 2, 2),
			body: &ir.Expr{
				Kind: ir.ExprQuorum, Quorum: 2,
				Branches: []ir.ConcurrentBranch{
					{Name: "a", Expr: ir.EBool(true, sp)},
					{Name: "b", Expr: ir.EBool(true, sp)},
					{Name: "c", Expr: ir.EBool(false, sp)},
				},
				Type: ir.TSeq(ir.TBool(), 2, 2), Span: sp,
			},
			wantCode: ir.ErrBound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bounds_neg_" + tc.name)
			if tc.disableMaxAlloc {
				p.Profile.MaxAllocBytes = 0
			} else if tc.maxAllocOverride > 0 {
				p.Profile.MaxAllocBytes = tc.maxAllocOverride
			}
			params := tc.params
			if params == nil {
				params = baseParams
			}
			p.Functions = []ir.FuncDecl{{
				Name:    "f",
				Params:  params,
				Effects: tc.effects,
				Return:  tc.ret,
				Body:    tc.body,
				Span:    sp,
			}}
			res, diags := ir.Verify(p)
			if res.Valid || !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected %s for %s, got valid=%v diags=%v", tc.wantCode, tc.name, res.Valid, diags)
			}
		})
	}
}

func TestSoundnessWorstCaseBoundsExactFitAndCheckedResultPositive(t *testing.T) {
	sp := spanAt("bounds_pos.fari", 25, 1)
	seqB1 := ir.TSeq(ir.TBool(), 1, 1)
	seqB2 := ir.TSeq(ir.TBool(), 2, 2)
	seqB01 := ir.TSeq(ir.TBool(), 0, 1)
	seqB02 := ir.TSeq(ir.TBool(), 0, 2)
	map8 := ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8)
	map9 := ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 9)
	set4 := ir.TSet(ir.TInt64(), 4)
	set6 := ir.TSet(ir.TInt64(), 6)
	set8 := ir.TSet(ir.TInt64(), 8)
	set9 := ir.TSet(ir.TInt64(), 9)
	q8 := ir.TQueue(ir.TInt64(), 8)
	q9 := ir.TQueue(ir.TInt64(), 9)
	pq8 := ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 8)
	pq9 := ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 9)
	u14 := ir.TUtf8(1, 4)
	u44 := ir.TUtf8(4, 4)
	u04 := ir.TUtf8(0, 4)
	u08 := ir.TUtf8(0, 8)
	u88 := ir.TUtf8(8, 8)
	u02 := ir.TUtf8(0, 2)
	b14 := ir.TBytes(1, 4)
	b24 := ir.TBytes(2, 4)
	b44 := ir.TBytes(4, 4)

	p := ir.NewProgram("bounds_pos")
	p.Functions = []ir.FuncDecl{
		{
			Name:    "exact_fit_and_checked_results",
			Effects: ir.NewEffectRow(string(ir.EffAwait)),
			Params: []ir.ParamDecl{
				{Name: "s1a", Type: seqB1, Span: sp},
				{Name: "s1b", Type: seqB1, Span: sp},
				{Name: "s2", Type: seqB2, Span: sp},
				{Name: "i", Type: ir.TUInt64(), Span: sp},
				{Name: "j", Type: ir.TUInt64(), Span: sp},
				{Name: "m8", Type: map8, Span: sp},
				{Name: "st4a", Type: set4, Span: sp},
				{Name: "st4b", Type: set4, Span: sp},
				{Name: "st6", Type: set6, Span: sp},
				{Name: "st8", Type: set8, Span: sp},
				{Name: "q8", Type: q8, Span: sp},
				{Name: "pq8", Type: pq8, Span: sp},
				{Name: "u14a", Type: u14, Span: sp},
				{Name: "u14b", Type: u14, Span: sp},
				{Name: "u44", Type: u44, Span: sp},
				{Name: "u04", Type: u04, Span: sp},
				{Name: "u08", Type: u08, Span: sp},
				{Name: "u88", Type: u88, Span: sp},
				{Name: "u02", Type: u02, Span: sp},
				{Name: "parts3", Type: ir.TSeq(u04, 0, 3), Span: sp},
				{Name: "b14a", Type: b14, Span: sp},
				{Name: "b14b", Type: b14, Span: sp},
				{Name: "b24", Type: b24, Span: sp},
				{Name: "b44", Type: b44, Span: sp},
			},
			Return: ir.TUnit(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					// 1. CollSeqConcat: exact-fit plain 2..2, widened plain 0..2, checked Result<0..1, Unit>
					{Kind: ir.StmtLet, Name: "c_exact", Type: seqB2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EVar("s1b", seqB1, sp)}, Type: seqB2, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "c_wide", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EVar("s1b", seqB1, sp)}, Type: seqB02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "c_res", Type: ir.TResult(seqB01, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EVar("s1b", seqB1, sp)}, Type: ir.TResult(seqB01, ir.TUnit()), Span: sp}, Span: sp},

					// 2. CollSeqSlice: [0:2] exact-fit plain 0..2 & 2..2; [0:1] proven slice length 0..1 & 1..1; [i:j] input max 0..2; [0:2] checked Result<0..1, Unit>
					{Kind: ir.StmtLet, Name: "sl_02_wide", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)}, Type: seqB02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sl_02_exact", Type: seqB2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)}, Type: seqB2, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sl_01_wide", Type: seqB01, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp)}, Type: seqB01, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sl_01_exact", Type: seqB1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp)}, Type: seqB1, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sl_dyn", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EVar("i", ir.TUInt64(), sp), ir.EVar("j", ir.TUInt64(), sp)}, Type: seqB02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sl_res", Type: ir.TResult(seqB01, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: ir.EVar("s2", seqB2, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)}, Type: ir.TResult(seqB01, ir.TUnit()), Span: sp}, Span: sp},

					// 3. CollSeqAppend: exact-fit plain 2..2, widened plain 0..2, checked Result<0..1, Unit>
					{Kind: ir.StmtLet, Name: "ap_exact", Type: seqB2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EBool(false, sp)}, Type: seqB2, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ap_wide", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EBool(false, sp)}, Type: seqB02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ap_res", Type: ir.TResult(seqB01, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("s1a", seqB1, sp), Args: []*ir.Expr{ir.EBool(false, sp)}, Type: ir.TResult(seqB01, ir.TUnit()), Span: sp}, Span: sp},

					// Map / Set / Queue / PQueue exact-fit plain & checked Result:
					{Kind: ir.StmtLet, Name: "mp_plain", Type: map9, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m8", map8, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EInt(1, ir.TInt64(), sp)}, Type: map9, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "mp_res", Type: ir.TResult(map8, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m8", map8, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TResult(map8, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sa_plain", Type: set9, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("st8", set8, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: set9, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sa_res", Type: ir.TResult(set8, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("st8", set8, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TResult(set8, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "su_plain", Type: set8, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetUnion, Target: ir.EVar("st4a", set4, sp), Args: []*ir.Expr{ir.EVar("st4b", set4, sp)}, Type: set8, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "su_res", Type: ir.TResult(set4, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetUnion, Target: ir.EVar("st4a", set4, sp), Args: []*ir.Expr{ir.EVar("st4b", set4, sp)}, Type: ir.TResult(set4, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "si_plain", Type: set4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetIntersect, Target: ir.EVar("st4a", set4, sp), Args: []*ir.Expr{ir.EVar("st6", set6, sp)}, Type: set4, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sd_plain", Type: set4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetDiff, Target: ir.EVar("st4a", set4, sp), Args: []*ir.Expr{ir.EVar("st6", set6, sp)}, Type: set4, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "qp_plain", Type: q9, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q8", q8, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: q9, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "qp_res", Type: ir.TResult(q8, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q8", q8, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TResult(q8, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq_plain", Type: pq9, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq8", pq8, sp), Args: []*ir.Expr{ir.EStr("x", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)}, Type: pq9, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq_res", Type: ir.TResult(pq8, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq8", pq8, sp), Args: []*ir.Expr{ir.EStr("x", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)}, Type: ir.TResult(pq8, ir.TUnit()), Span: sp}, Span: sp},

					// String / Bytes / Regex / JSON / Cast / Quorum exact-fit plain & checked Result:
					{Kind: ir.StmtLet, Name: "sc_exact", Type: ir.TUtf8(2, 8), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrConcat, Args: []*ir.Expr{ir.EVar("u14a", u14, sp), ir.EVar("u14b", u14, sp)}, Type: ir.TUtf8(2, 8), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sc_res", Type: ir.TResult(u04, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrConcat, Args: []*ir.Expr{ir.EVar("u14a", u14, sp), ir.EVar("u14b", u14, sp)}, Type: ir.TResult(u04, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sbs_exact", Type: u02, Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice, Target: ir.EVar("u44", u44, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)}, Type: u02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sss_exact", Type: u08, Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: ir.EVar("u88", u88, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(2, ir.TUInt64(), sp)}, Type: u08, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ssp_exact", Type: ir.TSeq(u04, 0, 5), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrSplit, Target: ir.EVar("u04", u04, sp), Args: []*ir.Expr{ir.EVar("u02", u02, sp)}, Type: ir.TSeq(u04, 0, 5), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ssp_res", Type: ir.TResult(ir.TSeq(u02, 0, 2), ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrSplit, Target: ir.EVar("u04", u04, sp), Args: []*ir.Expr{ir.EVar("u02", u02, sp)}, Type: ir.TResult(ir.TSeq(u02, 0, 2), ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sj_exact", Type: ir.TUtf8(0, 16), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Args: []*ir.Expr{ir.EVar("parts3", ir.TSeq(u04, 0, 3), sp), ir.EVar("u02", u02, sp)}, Type: ir.TUtf8(0, 16), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "bc_exact", Type: ir.TBytes(2, 8), Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesConcat, Args: []*ir.Expr{ir.EVar("b14a", b14, sp), ir.EVar("b14b", b14, sp)}, Type: ir.TBytes(2, 8), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "bs_exact", Type: ir.TBytes(2, 2), Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesSlice, Target: ir.EVar("b44", b44, sp), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), sp), ir.EUInt(3, ir.TUInt64(), sp)}, Type: ir.TBytes(2, 2), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "bh_exact", Type: ir.TUtf8(4, 8), Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode, Target: ir.EVar("b24", b24, sp), Type: ir.TUtf8(4, 8), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rf_exact", Type: ir.TOption(u08), Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexFind, Pattern: `a+`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("u08", u08, sp)}, Type: ir.TOption(u08), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rf_res", Type: ir.TResult(ir.TOption(u04), ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexFind, Pattern: `a+`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("u08", u08, sp)}, Type: ir.TResult(ir.TOption(u04), ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rc_exact", Type: ir.TOption(ir.TSeq(u08, 0, 3)), Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `(a)(b)`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("u08", u08, sp)}, Type: ir.TOption(ir.TSeq(u08, 0, 3)), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rr_exact", Type: ir.TUtf8(0, 14), Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `a`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("u04", u04, sp), ir.EVar("u02", u02, sp)}, Type: ir.TUtf8(0, 14), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rr_res", Type: ir.TResult(u04, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `a`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("u04", u04, sp), ir.EVar("u02", u02, sp)}, Type: ir.TResult(u04, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "je_ok", Type: ir.TResult(ir.TUtf8(0, 64), ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EInt(7, ir.TInt64(), sp), Type: ir.TResult(ir.TUtf8(0, 64), ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "cast_wide", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("s1a", seqB1, sp), Type: seqB02, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "cast_res", Type: ir.TResult(seqB01, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("s2", seqB2, sp), Type: ir.TResult(seqB01, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q_plain", Type: ir.TSeq(ir.TBool(), 2, 3), Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 2, Branches: []ir.ConcurrentBranch{{Name: "a", Expr: ir.EBool(true, sp)}, {Name: "b", Expr: ir.EBool(true, sp)}, {Name: "c", Expr: ir.EBool(false, sp)}}, Type: ir.TSeq(ir.TBool(), 2, 3), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q_res", Type: ir.TResult(ir.TSeq(ir.TBool(), 2, 2), ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 2, Branches: []ir.ConcurrentBranch{{Name: "a", Expr: ir.EBool(true, sp)}, {Name: "b", Expr: ir.EBool(true, sp)}, {Name: "c", Expr: ir.EBool(false, sp)}}, Type: ir.TResult(ir.TSeq(ir.TBool(), 2, 2), ir.TUnit()), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp},
				Span: sp,
			},
			Span: sp,
		},
	}

	res, diags := ir.Verify(p)
	if !res.Valid || diags.HasErrors() {
		t.Fatalf("expected all exact-fit plain and checked-Result bounds to verify, got: %v", diags)
	}

	// Overflow inputs wrapped in explicit Result<Seq<Bool, 0..4>, Unit> must succeed when MaxAllocBytes is disabled.
	pOv := ir.NewProgram("bounds_overflow_checked_ok")
	pOv.Profile.MaxAllocBytes = 0
	bigHalf := ir.TSeq(ir.TBool(), 0, uint64(1)<<63)
	bigMax := ir.TSeq(ir.TBool(), 0, math.MaxUint64)
	resSeq := ir.TResult(ir.TSeq(ir.TBool(), 0, 4), ir.TUnit())
	pOv.Functions = []ir.FuncDecl{
		{
			Name:   "concat_overflow_checked",
			Params: []ir.ParamDecl{{Name: "a", Type: bigHalf, Span: sp}, {Name: "b", Type: bigHalf, Span: sp}},
			Return: resSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: ir.EVar("a", bigHalf, sp), Args: []*ir.Expr{ir.EVar("b", bigHalf, sp)}, Type: resSeq, Span: sp},
			Span:   sp,
		},
		{
			Name:   "append_overflow_checked",
			Params: []ir.ParamDecl{{Name: "a", Type: bigMax, Span: sp}},
			Return: resSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("a", bigMax, sp), Args: []*ir.Expr{ir.EBool(true, sp)}, Type: resSeq, Span: sp},
			Span:   sp,
		},
	}
	if resOv, diagsOv := ir.Verify(pOv); !resOv.Valid || diagsOv.HasErrors() {
		t.Fatalf("expected overflow operations wrapped in Result to pass, got: %v", diagsOv)
	}
}

func TestSoundnessCallableKeyFnOnceAndUnusedFields(t *testing.T) {
	sp := spanAt("callable_soundness.fari", 40, 1)
	seqB2 := ir.TSeq(ir.TBool(), 2, 2)
	seqB02 := ir.TSeq(ir.TBool(), 0, 2)
	seqI4 := ir.TSeq(ir.TInt64(), 0, 4)
	clBoolReuse := ir.TClosure("b_reuse", []*ir.Type{ir.TBool()}, ir.TBool(), nil, 0, false)
	clBoolOnce := ir.TClosure("b_once", []*ir.Type{ir.TBool()}, ir.TBool(), nil, 0, true)
	clKeyReuse := ir.TClosure("k_reuse", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 0, false)
	clKeyOnce := ir.TClosure("k_once", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 0, true)
	clCmpReuse := ir.TClosure("cmp_reuse", []*ir.Type{ir.TInt64(), ir.TInt64()}, ir.TInt64(), nil, 0, false)
	clCmpOnce := ir.TClosure("cmp_once", []*ir.Type{ir.TInt64(), ir.TInt64()}, ir.TInt64(), nil, 0, true)
	affT := ir.TVar("Aff", ir.UseAffine)

	helperFns := []ir.FuncDecl{
		{
			Name:   "id_bool",
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TBool(), Span: sp}},
			Return: ir.TBool(),
			Body:   ir.EVar("x", ir.TBool(), sp),
			Span:   sp,
		},
		{
			Name:   "key_i64",
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body:   ir.EVar("x", ir.TInt64(), sp),
			Span:   sp,
		},
		{
			Name: "cmp_i64",
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpSub, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   sp,
		},
	}

	baseParams := []ir.ParamDecl{
		{Name: "sb", Type: seqB2, Span: sp},
		{Name: "si", Type: seqI4, Span: sp},
		{Name: "cb", Type: clBoolReuse, Span: sp},
		{Name: "ck", Type: clKeyReuse, Span: sp},
		{Name: "ccmp", Type: clCmpReuse, Span: sp},
	}

	negCases := []struct {
		name      string
		params    []ir.ParamDecl
		ret       *ir.Type
		body      *ir.Expr
		wantCodes []ir.DiagCode
	}{
		// Exact @ver-3p-2 gen-3 repros: KeyFn on map/filter/partition & undefined var inside KeyFn
		{
			name: "seq_map_named_id_with_key_fn_bool",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool",
				KeyFn: ir.EBool(true, sp), Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_map_named_id_with_key_fn_undefined_var",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool",
				KeyFn: ir.EVar("undef_key_var", ir.TBool(), sp), Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
		{
			name: "seq_map_closure_with_key_fn",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				KeyFn: ir.EBool(true, sp), Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_map_key_fn_only",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), KeyFn: ir.EVar("cb", clBoolReuse, sp),
				Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_map_closure_and_name_conflict",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				Name: "id_bool", Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "seq_filter_named_pred_with_key_fn",
			ret:  seqB02,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool",
				KeyFn: ir.EBool(true, sp), Type: seqB02, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_filter_closure_with_key_fn_undef_var",
			ret:  seqB02,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				KeyFn: ir.EVar("undef_filter_key", ir.TBool(), sp), Type: seqB02, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
		{
			name: "seq_filter_closure_and_name_conflict",
			ret:  seqB02,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				Name: "id_bool", Type: seqB02, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "seq_partition_named_pred_with_key_fn",
			ret:  ir.TTuple(seqB02, seqB02),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool",
				KeyFn: ir.EBool(true, sp), Type: ir.TTuple(seqB02, seqB02), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_partition_closure_with_key_fn_undef_var",
			ret:  ir.TTuple(seqB02, seqB02),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				KeyFn: ir.EVar("undef_part_key", ir.TBool(), sp), Type: ir.TTuple(seqB02, seqB02), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
		{
			name: "seq_partition_closure_and_name_conflict",
			ret:  ir.TTuple(seqB02, seqB02),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp),
				Name: "id_bool", Type: ir.TTuple(seqB02, seqB02), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		// Sort conflicting callable fields
		{
			name: "seq_sort_key_fn_and_closure_conflict",
			ret:  seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), KeyFn: ir.EVar("ck", clKeyReuse, sp),
				Closure: ir.EVar("ccmp", clCmpReuse, sp), Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "seq_sort_key_fn_and_name_conflict",
			ret:  seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), KeyFn: ir.EVar("ck", clKeyReuse, sp),
				Name: "key_i64", Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "seq_sort_closure_and_name_conflict",
			ret:  seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), Closure: ir.EVar("ccmp", clCmpReuse, sp),
				Name: "cmp_i64", Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		// Unused callable / sort_order fields on non-callable ops
		{
			name: "seq_len_unused_name",
			ret:  ir.TUInt64(),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool", Type: ir.TUInt64(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "seq_len_unused_key_fn_undef",
			ret:  ir.TUInt64(),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen,
				Target: ir.EVar("sb", seqB2, sp), KeyFn: ir.EVar("undef_len_k", ir.TBool(), sp),
				Type: ir.TUInt64(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
		{
			name: "seq_map_unused_sort_order",
			ret:  seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Name: "id_bool",
				SortOrder: ir.OrderAsc, Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "map_new_unused_name",
			ret:  ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew,
				Capacity: 4, Name: "id_bool",
				Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		// Once=true closures rejected on repeated-invocation collection ops
		{
			name:   "seq_sort_once_key_fn_closure",
			params: []ir.ParamDecl{{Name: "si", Type: seqI4, Span: sp}, {Name: "ko", Type: clKeyOnce, Span: sp}},
			ret:    seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), KeyFn: ir.EVar("ko", clKeyOnce, sp),
				Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "seq_sort_once_1arg_key_closure",
			params: []ir.ParamDecl{{Name: "si", Type: seqI4, Span: sp}, {Name: "ko", Type: clKeyOnce, Span: sp}},
			ret:    seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), Closure: ir.EVar("ko", clKeyOnce, sp),
				Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "seq_sort_once_2arg_comparator_closure",
			params: []ir.ParamDecl{{Name: "si", Type: seqI4, Span: sp}, {Name: "cmpo", Type: clCmpOnce, Span: sp}},
			ret:    seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp), Closure: ir.EVar("cmpo", clCmpOnce, sp),
				Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name: "seq_sort_once_inline_make_closure",
			ret:  seqI4,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort,
				Target: ir.EVar("si", seqI4, sp),
				Closure: &ir.Expr{
					Kind: ir.ExprMakeClosure, ClosureTag: "cmp_once", Once: true,
					Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
					Body:   ir.EBinary(ir.OpSub, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
					Type:   clCmpOnce, Span: sp,
				},
				Type: seqI4, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "seq_map_once_closure",
			params: []ir.ParamDecl{{Name: "sb", Type: seqB2, Span: sp}, {Name: "bo", Type: clBoolOnce, Span: sp}},
			ret:    seqB2,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("bo", clBoolOnce, sp),
				Type: seqB2, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "seq_filter_once_closure",
			params: []ir.ParamDecl{{Name: "sb", Type: seqB2, Span: sp}, {Name: "bo", Type: clBoolOnce, Span: sp}},
			ret:    seqB02,
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("bo", clBoolOnce, sp),
				Type: seqB02, Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "seq_partition_once_closure",
			params: []ir.ParamDecl{{Name: "sb", Type: seqB2, Span: sp}, {Name: "bo", Type: clBoolOnce, Span: sp}},
			ret:    ir.TTuple(seqB02, seqB02),
			body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition,
				Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("bo", clBoolOnce, sp),
				Type: ir.TTuple(seqB02, seqB02), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		{
			name:   "reusable_closure_captures_affine",
			params: []ir.ParamDecl{{Name: "a", Type: affT, Span: sp}},
			ret:    ir.TClosure("cap_aff", nil, ir.TInt64(), nil, 8, false),
			body: &ir.Expr{
				Kind: ir.ExprMakeClosure, ClosureTag: "cap_aff", Once: false,
				Captures: []ir.CaptureBinding{{Name: "a", Type: affT, Value: ir.EVar("a", affT, sp), Span: sp}},
				Body:     ir.EInt(1, ir.TInt64(), sp),
				Type:     ir.TClosure("cap_aff", nil, ir.TInt64(), nil, 8, false), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrUse},
		},
		// General unused / conflicting child operands across IR expressions and statements
		{
			name: "expr_call_unused_key_fn_undef",
			ret:  ir.TBool(),
			body: &ir.Expr{
				Kind: ir.ExprCall, Name: "id_bool", Args: []*ir.Expr{ir.EBool(true, sp)},
				KeyFn: ir.EVar("undef_call_k", ir.TBool(), sp), Type: ir.TBool(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
		{
			name: "expr_block_both_body_and_value",
			ret:  ir.TBool(),
			body: &ir.Expr{
				Kind: ir.ExprBlock, Body: ir.EBool(true, sp), Value: ir.EBool(false, sp),
				Type: ir.TBool(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "expr_match_both_target_and_value",
			ret:  ir.TBool(),
			body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EBool(true, sp), Value: ir.EBool(false, sp),
				Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: ir.EBool(true, sp), Span: sp}},
				Type: ir.TBool(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "expr_fold_both_target_and_args",
			ret:  ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprFold, Target: ir.EVar("si", seqI4, sp), Args: []*ir.Expr{ir.EVar("si", seqI4, sp)},
				Init: ir.EInt(0, ir.TInt64(), sp), ElemVar: "x", AccVar: "a", MaxSteps: 4,
				Step: ir.EVar("a", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrSyntax},
		},
		{
			name: "expr_json_null_with_fields",
			ret:  ir.TJsonValue(8, 64),
			body: &ir.Expr{
				Kind: ir.ExprJsonLit, JsonKind: ir.JsonNull,
				Fields: []ir.FieldInit{{Name: "k", Value: ir.EBool(true, sp), Span: sp}},
				Type:   ir.TJsonValue(8, 64), Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType},
		},
		{
			name: "stmt_let_unused_expr_undef",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "x", Type: ir.TBool(),
					Value: ir.EBool(true, sp), Expr: ir.EVar("undef_stmt_e", ir.TBool(), sp),
					Span: sp,
				}},
				Span: sp,
			},
			wantCodes: []ir.DiagCode{ir.ErrType, ir.ErrScope},
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("callable_neg_" + tc.name)
			params := tc.params
			if params == nil {
				params = baseParams
			}
			p.Functions = append([]ir.FuncDecl(nil), helperFns...)
			p.Functions = append(p.Functions, ir.FuncDecl{
				Name:   "test_fn",
				Params: params,
				Return: tc.ret,
				Body:   tc.body,
				Span:   sp,
			})
			res, diags := ir.Verify(p)
			if res.Valid {
				t.Fatalf("expected invalid program for %s, got valid", tc.name)
			}
			for _, want := range tc.wantCodes {
				if !diags.HasCode(want) {
					t.Fatalf("expected %s for %s, got diags=%v", want, tc.name, diags)
				}
			}
		})
	}

	// Positive verification: all valid callable forms (KeyFn on sort only, reusable closures, named helpers).
	pPos := ir.NewProgram("callable_pos")
	pPos.Functions = append([]ir.FuncDecl(nil), helperFns...)
	pPos.Functions = append(pPos.Functions, ir.FuncDecl{
		Name:   "valid_callables",
		Params: baseParams,
		Return: ir.TUnit(),
		Body: &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "m_named", Type: seqB2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap, Target: ir.EVar("sb", seqB2, sp), Name: "id_bool", Type: seqB2, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "m_cl", Type: seqB2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap, Target: ir.EVar("sb", seqB2, sp), Closure: ir.EVar("cb", clBoolReuse, sp), Type: seqB2, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "f_named", Type: seqB02, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter, Target: ir.EVar("sb", seqB2, sp), Name: "id_bool", Type: seqB02, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "p_named", Type: ir.TTuple(seqB02, seqB02), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition, Target: ir.EVar("sb", seqB2, sp), Name: "id_bool", Type: ir.TTuple(seqB02, seqB02), Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "s_keyfn", Type: seqI4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("si", seqI4, sp), KeyFn: ir.EVar("ck", clKeyReuse, sp), SortOrder: ir.OrderAsc, Type: seqI4, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "s_cl1", Type: seqI4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("si", seqI4, sp), Closure: ir.EVar("ck", clKeyReuse, sp), SortOrder: ir.OrderDesc, Type: seqI4, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "s_cl2", Type: seqI4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("si", seqI4, sp), Closure: ir.EVar("ccmp", clCmpReuse, sp), Type: seqI4, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "s_fn1", Type: seqI4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("si", seqI4, sp), Name: "key_i64", Type: seqI4, Span: sp}, Span: sp},
				{Kind: ir.StmtLet, Name: "s_fn2", Type: seqI4, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("si", seqI4, sp), Name: "cmp_i64", Type: seqI4, Span: sp}, Span: sp},
			},
			Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp},
			Span: sp,
		},
		Span: sp,
	})
	if resPos, diagsPos := ir.Verify(pPos); !resPos.Valid || diagsPos.HasErrors() {
		t.Fatalf("expected all valid callable forms to pass, got: %v", diagsPos)
	}
}
