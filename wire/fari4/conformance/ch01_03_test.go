package conformance

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestConformance_Ch01_03(t *testing.T) {
	runChapters(t, "01", "02", "03")
}

func c01_admitCompanion(t *testing.T, tc CatalogCase, label, src string, prof spec.Profile) *spec.ModuleIR {
	t.Helper()
	mod, err := fari4.CheckWithProfile([]byte(src), tc.ID+"_companion_"+label+".fari", prof)
	if err != nil {
		t.Fatalf("%s nearest-valid companion (%s) unexpectedly failed: %v\nsource:\n%s", tc.ID, label, err, src)
	}
	if mod == nil {
		t.Fatalf("%s nearest-valid companion (%s) returned nil ModuleIR", tc.ID, label)
	}
	return mod
}

func c01_play(t *testing.T, tc CatalogCase, src, fn string, args []interp.Value) *interp.Result {
	t.Helper()
	res, err := fari4.PlayWithArgs([]byte(src), fn, args, defaultProf())
	if err != nil {
		t.Fatalf("%s PlayWithArgs(%s) failed: %v\nsource:\n%s", tc.ID, fn, err, src)
	}
	if res.Provenance != interp.ProvenanceSimulated {
		t.Fatalf("%s expected ProvenanceSimulated, got %q", tc.ID, res.Provenance)
	}
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("%s leaked linear origins during Play: %v", tc.ID, res.Audit.LiveLinear)
	}
	return res
}

const c01_taskGADTDecls = `
opaque TaskId = Bytes<16,16> derives Data, Eq

choice Status
    Ready
    Blocked(reason: Ascii<1,192>)
    Done
end

record Task
    id     : TaskId
    status : Status
end

choice Request<T: Data>
    StatusOf(TaskId) returns Request<Status>
    IsReady(TaskId)  returns Request<Bool>
end

refrain status_ready(s: Status) -> Bool
    return match s
        Ready      -> true
        Blocked(_) -> false
        Done       -> false
    end
end
`

func init() {
	// --- Chapter 01: Writing types ---

	registerCase("T01-01", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
record Task
    ok : Bool
end
type W = Window<Task,32>
refrain count_w(xs: W) -> Range<0,32>
    return len(xs)
end
refrain empty_w() -> W
    return []
end
refrain one_w() -> W
    return [Task { ok: true }]
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if len(mod.Types) != 1 {
			t.Fatalf("expected 1 TypeDefIR, got %d", len(mod.Types))
		}
		sq, ok := mod.Types[0].Body.(*spec.TSeq)
		if !ok {
			t.Fatalf("T01-01 expected *spec.TSeq, got %T (%v)", mod.Types[0].Body, mod.Types[0].Body)
		}
		elem, okE := sq.Elem.(*spec.TNominal)
		if !okE || elem.ID.Name != "Task" {
			t.Fatalf("T01-01 expected element Task, got %T (%v)", sq.Elem, sq.Elem)
		}
		lo, lok := sq.Low.IsConst()
		hi, hok := sq.High.IsConst()
		if !lok || !hok || lo.Int64() != 0 || hi.Int64() != 32 {
			t.Fatalf("T01-01 expected bounds [0,32], got [%s,%s]", sq.Low, sq.High)
		}
		res := c01_play(t, tc, src, "one_w", nil)
		if res.Value.Kind != interp.ValList || len(res.Value.Elems) != 1 {
			t.Fatalf("T01-01 expected 1-element list, got %+v", res.Value)
		}
	})

	registerCase("T01-02", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
record Task
    ok : Bool
end
type V = Vec<Task,32>
refrain head_v(xs: V) -> Task
    return first_of(xs)
end
refrain len_v(xs: V) -> Range<32,32>
    return len(xs)
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		sq, ok := mod.Types[0].Body.(*spec.TSeq)
		if !ok {
			t.Fatalf("T01-02 expected *spec.TSeq, got %T (%v)", mod.Types[0].Body, mod.Types[0].Body)
		}
		elem, okE := sq.Elem.(*spec.TNominal)
		if !okE || elem.ID.Name != "Task" {
			t.Fatalf("T01-02 expected element Task, got %T (%v)", sq.Elem, sq.Elem)
		}
		lo, lok := sq.Low.IsConst()
		hi, hok := sq.High.IsConst()
		if !lok || !hok || lo.Int64() != 32 || hi.Int64() != 32 {
			t.Fatalf("T01-02 expected exact bounds [32,32], got [%s,%s]", sq.Low, sq.High)
		}
		// Nearest-invalid check: 1 element cannot satisfy Vec<Task,32>.
		tooShort := `fari 4
record Task
    ok : Bool
end
refrain bad() -> Vec<Task,32>
    return [Task { ok: true }]
end
`
		_, err := fari4.CheckWithProfile([]byte(tooShort), "T01-02_short.fari", defaultProf())
		assertRejectErr(t, CatalogCase{ID: "T01-02_short", Code: string(spec.ErrBound), Expect: "1 element fails Vec<Task,32>"}, err)
		elems := make([]interp.Value, 32)
		for i := range elems {
			elems[i] = interp.RecordVal(map[string]interp.Value{"ok": interp.BoolVal(i == 0)})
		}
		resLen := c01_play(t, tc, src, "len_v", []interp.Value{interp.ListVal(elems...)})
		if resLen.Value.Kind != interp.ValUint || resLen.Value.Uint != 32 {
			t.Fatalf("T01-02 len_v expected 32, got %+v", resLen.Value)
		}
		resHead := c01_play(t, tc, src, "head_v", []interp.Value{interp.ListVal(elems...)})
		if resHead.Value.Kind != interp.ValRecord || !resHead.Value.Fields["ok"].Bool {
			t.Fatalf("T01-02 head_v expected Task{ok:true}, got %+v", resHead.Value)
		}
	})

	registerCase("T01-03", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
type T = Text<32>
refrain id_utf8(s: T) -> Utf8<0,32>
    return s
end
refrain sample() -> Utf8<0,32>
    s: Text<32> = "hello"
    return id_utf8(s)
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if mod.Types[0].Body.String() != "Utf8<0,32>" {
			t.Fatalf("T01-03 expected Utf8<0,32>, got %s", mod.Types[0].Body)
		}
		tb, ok := mod.Types[0].Body.(*spec.TBytes)
		if !ok || tb.Kind != spec.BytesUtf8 {
			t.Fatalf("T01-03 expected TBytes(BytesUtf8), got %T", mod.Types[0].Body)
		}
		res := c01_play(t, tc, src, "sample", nil)
		if res.Value.Kind != interp.ValString || res.Value.Str != "hello" {
			t.Fatalf("T01-03 expected \"hello\", got %+v", res.Value)
		}
	})

	registerCase("T01-04", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain g() -> Word<64,1,1>
    w = <32>
    return w
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		letNode, ok := mod.Refrains[0].Body.(*spec.IRLet)
		if !ok {
			t.Fatalf("T01-04 expected IRLet binding for w = <32>, got %T", mod.Refrains[0].Body)
		}
		sq, okS := letNode.BindTy.(*spec.TSeq)
		if !okS {
			t.Fatalf("T01-04 expected *spec.TSeq for Word<64,1,1>, got %T (%v)", letNode.BindTy, letNode.BindTy)
		}
		gp, okG := sq.Elem.(*spec.TPrim)
		lo, lok := sq.Low.IsConst()
		hi, hok := sq.High.IsConst()
		if !okG || gp.Kind != spec.PrimGlyph || gp.Alphabet != 64 || !lok || !hok || lo.Int64() != 1 || hi.Int64() != 1 {
			t.Fatalf("T01-04 expected Word<64,1,1> (Seq<Glyph<64>,1,1>), got %s", letNode.BindTy)
		}
		if !spec.EqualType(letNode.BindTy, mod.Refrains[0].Ret) {
			t.Fatalf("T01-04 synthesized %s != declared Word<64,1,1> (%s)", letNode.BindTy, mod.Refrains[0].Ret)
		}
		// Nearest-invalid: glyph 32 cannot fit in 16-symbol alphabet Word<16,1,1>.
		badAlp := `fari 4
refrain bad() -> Word<16,1,1>
    return <32>
end
`
		_, err := fari4.CheckWithProfile([]byte(badAlp), "T01-04_bad.fari", defaultProf())
		assertRejectErr(t, CatalogCase{ID: "T01-04_bad", Code: string(spec.ErrType), Expect: "<32> exceeds Glyph<16>"}, err)
		res := c01_play(t, tc, src, "g", nil)
		if res.Value.Kind != interp.ValGlyphWord || len(res.Value.Glyphs) != 1 || res.Value.Glyphs[0] != 32 {
			t.Fatalf("T01-04 expected GlyphWord([32]), got %+v", res.Value)
		}
	})

	registerCase("T01-05", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "nat_cap", `fari 4
record Task
    ok : Bool
end
type Good = Window<Task,32>
`, defaultProf())
		bad := `fari 4
record Task
    ok : Bool
end
type Bad = Window<Task,Bool>
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T01-06", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "data_elem", `fari 4
record Task
    ok : Bool
end
type Good = Window<Task,32>
`, defaultProf())
		bad := `fari 4
type Bad = Window<Ticket,32>
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T01-07", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "disjoint_row", `fari 4
opaque TaskId = Bytes<16,16> derives Data
refrain identity_of<R: Row>(row: {id: TaskId, ..R}) -> TaskId
    return row.id
end
refrain good(tid: TaskId) -> TaskId
    return identity_of::<{tag: Bool}>({id: tid, tag: true})
end
`, defaultProf())
		bad := `fari 4
opaque TaskId = Bytes<16,16> derives Data
refrain identity_of<R: Row>(row: {id: TaskId, ..R}) -> TaskId
    return row.id
end
refrain bad(tid: TaskId) -> TaskId
    return identity_of::<{id: TaskId}>({id: tid})
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T01-08", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
opaque TaskId = Bytes<16,16> derives Data, Eq
record Task
    id   : TaskId
    done : Bool
end
refrain identity_of<R: Row>(row: {id: TaskId, ..R}) -> TaskId
    return row.id
end
export refrain get_id(task: Task) -> TaskId
    return identity_of(fields(task))
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		wantOut := tc.ID + ".fari.TaskId"
		if len(mod.Interface.Exports) != 1 || mod.Interface.Exports[0].Name != "get_id" || mod.Interface.Exports[0].Output != wantOut {
			t.Fatalf("T01-08 expected exported get_id -> %s, got %+v", wantOut, mod.Interface.Exports)
		}
		wantID := make([]byte, 16)
		wantID[0] = 0x42
		taskVal := interp.RecordVal(map[string]interp.Value{
			"id":   interp.BytesVal(wantID),
			"done": interp.BoolVal(true),
		})
		res := c01_play(t, tc, src, "get_id", []interp.Value{taskVal})
		if res.Value.Kind != interp.ValBytes || len(res.Value.Bytes) != 16 || res.Value.Bytes[0] != 0x42 {
			t.Fatalf("T01-08 get_id expected TaskId bytes, got %+v", res.Value)
		}
	})

	registerCase("T01-09", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "same_opaque", `fari 4
opaque TaskId = Bytes<16,16> derives Data, Eq
refrain same_task(a: TaskId, b: TaskId) -> Bool
    return a == b
end
`, defaultProf())
		bad := `fari 4
opaque TaskId = Bytes<16,16> derives Data, Eq
opaque ActorId = Bytes<16,16> derives Data, Eq
refrain cmp(a: TaskId, b: ActorId) -> Bool
    return a == b
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T01-10", func(t *testing.T, tc CatalogCase) {
		src := `fari 4` + c01_taskGADTDecls + `
refrain answer<T: Data>(r: Request<T>, task: Task) -> Option<T>
    return match r
        StatusOf(id) -> if id == task.id then Some(task.status) else None
        IsReady(id)  -> if id == task.id then Some(status_ready(task.status)) else None
    end
end
refrain test_ready(tid: TaskId) -> Option<Bool>
    t = Task { id: tid, status: Ready }
    return answer(IsReady(tid), t)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		tid := interp.BytesVal(make([]byte, 16))
		res := c01_play(t, tc, src, "test_ready", []interp.Value{tid})
		if res.Value.Kind != interp.ValCtor || res.Value.Variant != "Some" ||
			len(res.Value.Elems) != 1 || res.Value.Elems[0].Kind != interp.ValBool || !res.Value.Elems[0].Bool {
			t.Fatalf("T01-10 expected Some(true), got %+v", res.Value)
		}
	})

	registerCase("T01-11", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "matching_gadt_arm", `fari 4`+c01_taskGADTDecls+`
refrain answer<T: Data>(r: Request<T>, task: Task) -> Option<T>
    return match r
        StatusOf(id) -> if id == task.id then Some(task.status) else None
        IsReady(id)  -> if id == task.id then Some(status_ready(task.status)) else None
    end
end
`, defaultProf())
		bad := `fari 4` + c01_taskGADTDecls + `
refrain bad_answer<T: Data>(r: Request<T>, task: Task) -> Option<T>
    return match r
        StatusOf(id) -> if id == task.id then Some(task.status) else None
        IsReady(id)  -> if id == task.id then Some(task.status) else None
    end
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	// --- Chapter 02: The checking kernel ---

	registerCase("T02-01", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain twice<T: Type>(x: T) -> (T, T) where Copy(T)
    return (x, x)
end
refrain pair_uint(n: UInt) -> (UInt, UInt)
    return twice(n)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "pair_uint", []interp.Value{interp.UintVal(42)})
		if res.Value.Kind != interp.ValTuple || len(res.Value.Elems) != 2 ||
			res.Value.Elems[0].Uint != 42 || res.Value.Elems[1].Uint != 42 {
			t.Fatalf("T02-01 expected (42, 42), got %+v", res.Value)
		}
	})

	registerCase("T02-02", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "copy_uint", `fari 4
refrain twice<T: Type>(x: T) -> (T, T) where Copy(T)
    return (x, x)
end
refrain pair_uint(n: UInt) -> (UInt, UInt)
    return twice(n)
end
`, defaultProf())
		bad := `fari 4
refrain twice<T: Type>(x: T) -> (T, T) where Copy(T)
    return (x, x)
end
refrain bad(a: Answer) -> (Answer, Answer)
    return twice(a)
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-03", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain id<T: Type>(x: T) -> T
    return x
end
refrain pass(t: Ticket) -> Ticket
    t2 = id(t)
    return t2
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		// Attempting to reuse original binding t after t2 = id(t) must fail F4-USE.
		dupUse := `fari 4
refrain id<T: Type>(x: T) -> T
    return x
end
refrain dup(t: Ticket) -> (Ticket, Ticket)
    t2 = id(t)
    return (t, t2)
end
`
		_, err := fari4.CheckWithProfile([]byte(dupUse), "T02-03_dup.fari", defaultProf())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrUse {
			t.Fatalf("T02-03 expected F4-USE when using both t and successor t2, got %v", err)
		}
	})

	registerCase("T02-04", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "with_drop", `fari 4
refrain discard_ok<T: Type>(x: T) -> Unit where Drop(T)
    return ()
end
`, defaultProf())
		bad := `fari 4
refrain discard<T: Type>(x: T) -> Unit
    return ()
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-05", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "explicit_turbofish", `fari 4
refrain phantom<N: Nat>() -> Bool
    return true
end
refrain caller() -> Bool
    return phantom::<3>()
end
`, defaultProf())
		bad := `fari 4
refrain phantom<N: Nat>() -> Bool
    return true
end
refrain caller() -> Bool
    return phantom()
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-06", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "non_recursive_row", `fari 4
opaque TaskId = Bytes<16,16> derives Data
refrain ok_rows<R: Row>(a: {id: TaskId, ..R}) -> {id: TaskId, ..R}
    return a
end
`, defaultProf())
		bad := `fari 4
opaque TaskId = Bytes<16,16> derives Data
refrain eq_rows<R: Row>(a: {..R}, b: {id: TaskId, ..R}) -> {..R}
    return b
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-07", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "repack_or_widen", `fari 4
refrain repack_ok(xs: Window<Bool,32>) -> exists N: Nat where N <= 32 . Vec<Bool,N>
    open freeze(xs) as (K, vx)
        return pack(K, vx)
    end
end
refrain widen_ok(xs: Window<Bool,32>) -> Window<Bool,32>
    open freeze(xs) as (K, vx)
        return vx
    end
end
`, defaultProf())
		bad := `fari 4
refrain escape_len(xs: Window<Bool,32>) -> Unit
    open freeze(xs) as (K, vx)
        vx
    end
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-08", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "unconditional_arm", `fari 4
choice Status
    Ready
    Done
end
refrain ok(s: Status, b: Bool) -> Bool
    return match s
        Ready if b -> true
        Ready      -> false
        Done       -> false
    end
end
`, defaultProf())
		bad := `fari 4
choice Status
    Ready
    Done
end
refrain g(s: Status, b: Bool) -> Bool
    return match s
        Ready if b -> true
        Done       -> false
    end
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-09", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "distinct_arms", `fari 4
choice Status
    Ready
    Done
end
refrain ok(s: Status) -> Bool
    return match s
        Ready -> true
        Done  -> false
    end
end
`, defaultProf())
		bad := `fari 4
choice Status
    Ready
    Done
end
refrain dup(s: Status) -> Bool
    return match s
        Ready -> true
        Ready -> false
        Done  -> false
    end
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T02-10", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
choice Status
    Ready
    Done
end
refrain ok(s: Status, b: Bool) -> Bool
    return match s
        Ready if b -> true
        _          -> false
    end
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		ready := interp.CtorVal(spec.NominalID{Module: tc.ID + ".fari", Name: "Status"}, "Ready", 0)
		done := interp.CtorVal(spec.NominalID{Module: tc.ID + ".fari", Name: "Status"}, "Done", 1)
		if r := c01_play(t, tc, src, "ok", []interp.Value{ready, interp.BoolVal(true)}); !r.Value.Bool {
			t.Fatalf("T02-10 expected ok(Ready,true)=true, got %+v", r.Value)
		}
		if r := c01_play(t, tc, src, "ok", []interp.Value{ready, interp.BoolVal(false)}); r.Value.Bool {
			t.Fatalf("T02-10 expected ok(Ready,false)=false, got %+v", r.Value)
		}
		if r := c01_play(t, tc, src, "ok", []interp.Value{done, interp.BoolVal(true)}); r.Value.Bool {
			t.Fatalf("T02-10 expected ok(Done,true)=false, got %+v", r.Value)
		}
	})

	registerCase("T02-11", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "contained_in_scope", `fari 4
refrain contained() -> Unit
    scope C in
        cb = once() -> Unit
            return ()
        end
        return cb()
    end
end
`, defaultProf())
		bad := `fari 4
refrain smuggle() -> exists S: Scope . Once() -> Unit ! {send<S>}
    scope C in
        return pack(C, once() -> Unit ! {send<C>}
            return ()
        end)
    end
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	// --- Chapter 03: Quantities and proofs ---

	registerCase("T03-01", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
export refrain mirror<T: Data, N: Nat>(xs: Vec<T,N>) -> Vec<T,2*N>
    return append(xs, xs)
end
refrain mirror_four(xs: Vec<Bool,4>) -> Vec<Bool,8>
    return mirror(xs)
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if !mod.Admission.Admitted || !mod.Admission.Rechecked {
			t.Fatalf("T03-01 expected admitted+rechecked, got %+v", mod.Admission)
		}
		arg := interp.ListVal(
			interp.BoolVal(true), interp.BoolVal(false), interp.BoolVal(true), interp.BoolVal(false),
		)
		res := c01_play(t, tc, src, "mirror_four", []interp.Value{arg})
		if res.Value.Kind != interp.ValList || len(res.Value.Elems) != 8 {
			t.Fatalf("T03-01 expected 8-elem list from mirror_four, got %+v", res.Value)
		}
	})

	registerCase("T03-02", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "nonempty_first_of", `fari 4
refrain good_first<T: Data>(xs: NonEmpty<T,32>) -> T
    return first_of(xs)
end
`, defaultProf())
		bad := `fari 4
refrain bad_first<T: Data>(xs: Window<T,32>) -> T
    return first_of(xs)
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-03", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain pair<T: Data, N: Nat>(xs: Window<T,N>) -> Option<(T, T)>
    if len(xs) >= 2
        return Some((at(xs, 0), at(xs, 1)))
    end
    return None
end
refrain check_pair() -> Option<(Bool, Bool)>
    return pair([true, false, true])
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		if len(mod.Proofs) < 2 {
			t.Fatalf("T03-03 expected ProofCerts for at(xs,0) and at(xs,1), got %d", len(mod.Proofs))
		}
		res := c01_play(t, tc, src, "check_pair", nil)
		if res.Value.Kind != interp.ValCtor || res.Value.Variant != "Some" ||
			len(res.Value.Elems) != 1 || res.Value.Elems[0].Kind != interp.ValTuple ||
			!res.Value.Elems[0].Elems[0].Bool || res.Value.Elems[0].Elems[1].Bool {
			t.Fatalf("T03-03 expected Some((true, false)), got %+v", res.Value)
		}
	})

	registerCase("T03-04", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "same_binding_guard", `fari 4
refrain right_var(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Option<Bool>
    if len(ys) >= 2
        return Some(at(ys, 1))
    end
    return None
end
`, defaultProf())
		bad := `fari 4
refrain wrong_var(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Option<Bool>
    if len(xs) >= 2
        return Some(at(ys, 1))
    end
    return None
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-05", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain zip_eq(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Window<(Bool, Bool),32>
    if len(xs) == len(ys)
        return zip(xs, ys)
    end
    return []
end
refrain zip_frozen(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Window<(Bool, Bool),32>
    open freeze(xs) as (K, vx)
        open freeze(ys) as (J, vy)
            if len(vx) == len(vy)
                return zip(vx, vy)
            end
            return []
        end
    end
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "zip_eq", []interp.Value{
			interp.ListVal(interp.BoolVal(true), interp.BoolVal(false)),
			interp.ListVal(interp.BoolVal(false), interp.BoolVal(true)),
		})
		if res.Value.Kind != interp.ValList || len(res.Value.Elems) != 2 {
			t.Fatalf("T03-05 expected 2 zipped pairs, got %+v", res.Value)
		}
		resFrozen := c01_play(t, tc, src, "zip_frozen", []interp.Value{
			interp.ListVal(interp.BoolVal(true), interp.BoolVal(false)),
			interp.ListVal(interp.BoolVal(false), interp.BoolVal(true)),
		})
		if resFrozen.Value.Kind != interp.ValList || len(resFrozen.Value.Elems) != 2 {
			t.Fatalf("T03-05 zip_frozen expected 2 zipped pairs, got %+v", resFrozen.Value)
		}
	})

	registerCase("T03-06", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "zip_shortest_or_checked", `fari 4
refrain zip_safe(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Window<(Bool, Bool),32>
    return zip_shortest(xs, ys)
end
`, defaultProf())
		bad := `fari 4
refrain zip_unproved(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Window<(Bool, Bool),32>
    return zip(xs, ys)
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-07", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "fin_1", `fari 4
refrain fin1() -> Fin<1>
    return 0
end
`, defaultProf())
		bad := `fari 4
refrain fin0() -> Fin<0>
    return 0
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-08", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain eq_dur() -> Bool
    return 1s == 1000ms
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "eq_dur", nil)
		if res.Value.Kind != interp.ValBool || !res.Value.Bool {
			t.Fatalf("T03-08 expected true, got %+v", res.Value)
		}
	})

	registerCase("T03-09", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "same_dim", `fari 4
refrain add_ms() -> Quantity<ms,1001,1001>
    return 1ms + 1s
end
`, defaultProf())
		bad := `fari 4
refrain bad_add() -> UInt
    return 1ms + 1KiB
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-10", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain pct() -> Quantity<bytes,1730150,1730150>
    return 15% percent of 11MiB
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "pct", nil)
		if res.Value.Kind != interp.ValUint || res.Value.Uint != 1730150 || !res.Value.Dim.Equal(spec.DimBase(spec.DimBaseBytes)) {
			t.Fatalf("T03-10 expected 1730150 bytes, got %+v (dim=%s)", res.Value, res.Value.Dim)
		}
	})

	registerCase("T03-11", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "valid_share_and_percent", `fari 4
refrain ok_share() -> Share
    return 100%
end
refrain ok_factor() -> Percent<0,200>
    return 180%
end
`, defaultProf())
		bad := `fari 4
refrain bad_share() -> Share
    return 180%
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-12", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "max_uint_plus_0", `fari 4
refrain ok_max() -> UInt
    return 18446744073709551615 + 0
end
`, defaultProf())
		bad := `fari 4
refrain ovf() -> UInt
    return 18446744073709551615 + 1
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-13", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain sub_underflow() -> Result<UInt, RangeError>
    return checked_sub(0, 1)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "sub_underflow", nil)
		if res.Value.Kind != interp.ValCtor || res.Value.Variant != "Err" ||
			len(res.Value.Elems) != 1 || res.Value.Elems[0].Variant != "Underflow" {
			t.Fatalf("T03-13 expected Err(Underflow), got %+v", res.Value)
		}
	})

	registerCase("T03-14", func(t *testing.T, tc CatalogCase) {
		src := `fari 4
refrain div_zero() -> Result<UInt, RangeError>
    return checked_div(4, 0)
end
`
		assertAdmitSource(t, tc, src, defaultProf())
		res := c01_play(t, tc, src, "div_zero", nil)
		if res.Value.Kind != interp.ValCtor || res.Value.Variant != "Err" ||
			len(res.Value.Elems) != 1 || res.Value.Elems[0].Variant != "DivideByZero" {
			t.Fatalf("T03-14 expected Err(DivideByZero), got %+v", res.Value)
		}
	})

	registerCase("T03-15", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "affine_const_scale", `fari 4
refrain affine<N: Nat>(xs: Vec<Bool, 2*N>) -> Vec<Bool, 2*N>
    return xs
end
`, defaultProf())
		bad := `fari 4
refrain nonlin<N: Nat, M: Nat>(xs: Vec<Bool, N*M>) -> Vec<Bool, N*M>
    return xs
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})

	registerCase("T03-16", func(t *testing.T, tc CatalogCase) {
		// local cost 2 (two unit-cost len() calls), branching 2 (two sequential self-calls),
		// depth 3, fallback 1 -> W(0)=1, W(1)=4, W(2)=10, W(3)=22 steps.
		src := `fari 4
refrain rec(b: Bool) -> UInt depth 3
    if b
        _ = len([true])
        _ = len([false])
        _ = rec(false)
        _ = rec(false)
        return 1
    end
    return 0
end
`
		mod := assertAdmitSource(t, tc, src, defaultProf())
		r := mod.Refrains[0]
		if !r.IsRecursive || r.LocalCost != 2 || r.Branching != 2 || r.Depth == nil || *r.Depth != 3 || r.Fallback != 1 {
			t.Fatalf("T03-16 expected rec(local=2,branch=2,depth=3,fallback=1), got local=%d branch=%d depth=%v fallback=%d",
				r.LocalCost, r.Branching, r.Depth, r.Fallback)
		}
		gotSteps := r.Cost.Cumulative["steps"]
		if gotSteps == nil || gotSteps.Uint64() != 22 {
			t.Fatalf("T03-16 expected 22 steps, got %v", gotSteps)
		}
		// Nearest-exception check: under MaxExpandedSteps = 21, 22 steps must exceed budget.
		tight := defaultProf()
		tight.MaxExpandedSteps = 21
		_, err := fari4.CheckWithProfile([]byte(src), tc.ID+"_tight.fari", tight)
		assertRejectErr(t, CatalogCase{ID: tc.ID + "_tight", Code: string(spec.ErrBudget), Expect: "22 steps exceeds cap 21"}, err)
		res := c01_play(t, tc, src, "rec", []interp.Value{interp.BoolVal(true)})
		if res.Value.Kind != interp.ValUint || res.Value.Uint != 1 {
			t.Fatalf("T03-16 expected rec(true)=1, got %+v", res.Value)
		}
	})

	registerCase("T03-17", func(t *testing.T, tc CatalogCase) {
		c01_admitCompanion(t, tc, "monomorphic_self_inst", `fari 4
refrain monorec<N: Nat>(b: Bool) -> Unit depth 2
    if b
        return monorec::<N>(false)
    end
    return ()
end
`, defaultProf())
		bad := `fari 4
refrain polyrec<N: Nat>() -> Unit depth 2
    return polyrec::<N + 1>()
end
`
		assertRejectSource(t, tc, bad, defaultProf())
	})
}
