package spelling

import (
	"bytes"
	"encoding/hex"
	"sync"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestPacked1PlanCacheReuseAndInvalidation(t *testing.T) {
	reg := NewRegistry()
	recID := spec.NominalID{Module: "m", Name: "Frame"}
	chID := spec.NominalID{Module: "m", Name: "State"}

	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: chID,
		Variants: []spec.VariantIR{
			{Name: "Open", Tag: 1},
			{Name: "Done", Tag: 0, Fields: []spec.FieldIR{{Name: "ok", Type: &spec.TPrim{Kind: spec.PrimBool}}}},
		},
	})
	reg.RegisterRecord(spec.RecordDefIR{
		ID: recID,
		Fields: []spec.FieldIR{
			{Name: "b", FieldID: 20, Type: &spec.TNominal{ID: chID}},
			{Name: "a", FieldID: 10, Type: &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(100)}},
		},
	})

	recTy := &spec.TNominal{ID: recID}
	p1, diag := reg.CompilePacked1(recTy, spec.Span{})
	if diag != nil || p1 == nil {
		t.Fatalf("CompilePacked1 failed: %v", diag)
	}
	if len(p1.FieldOrder) != 2 || p1.FieldOrder[0] != "a" || p1.FieldOrder[1] != "b" {
		t.Fatalf("expected FieldID-sorted field order [a b], got %v", p1.FieldOrder)
	}
	if p1.MinBytes != 9 || p1.MaxBytes != 10 {
		t.Fatalf("expected min/max bytes (9, 10), got (%d, %d)", p1.MinBytes, p1.MaxBytes)
	}

	// Second call must hit cache and return exact same compiled plan pointer.
	p2, diag := reg.CompilePacked1(&spec.TNominal{ID: recID}, spec.Span{})
	if diag != nil || p2 != p1 {
		t.Fatalf("expected cached *Packed1Plan pointer hit, p1=%p p2=%p diag=%v", p1, p2, diag)
	}

	dBytes, diag := reg.DerivePacked1(recTy, "bytes", spec.Span{})
	if diag != nil || dBytes.Digest != p1.Digests["bytes"] || dBytes.MinUnits != 9 || dBytes.MaxUnits != 10 {
		t.Fatalf("unexpected bytes descriptor: %+v diag=%v", dBytes, diag)
	}
	dNibbles, diag := reg.DerivePacked1(recTy, "nibbles", spec.Span{})
	if diag != nil || dNibbles.Digest != p1.Digests["nibbles"] || dNibbles.MinUnits != 18 || dNibbles.MaxUnits != 20 {
		t.Fatalf("unexpected nibbles descriptor: %+v diag=%v", dNibbles, diag)
	}

	val := map[string]any{
		"a": uint64(42),
		"b": ChoiceValue{Tag: 0, Fields: []any{true}},
	}
	enc, err := reg.EncodePacked1(recTy, val)
	if err != nil {
		t.Fatalf("EncodePacked1: %v", err)
	}
	dec, err := reg.DecodePacked1(recTy, enc)
	if err != nil {
		t.Fatalf("DecodePacked1: %v", err)
	}
	dm := dec.(map[string]any)
	if dm["a"] != uint64(42) || dm["b"].(ChoiceValue).Tag != 0 {
		t.Fatalf("decoded mismatch: %#v", dm)
	}

	// Registering updated choice invalidates cached record plan safely.
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: chID,
		Variants: []spec.VariantIR{
			{Name: "Open", Tag: 1},
			{Name: "Done", Tag: 0, Fields: []spec.FieldIR{{Name: "ok", Type: &spec.TPrim{Kind: spec.PrimBool}}}},
			{Name: "Extra", Tag: 2, Fields: []spec.FieldIR{{Name: "msg", Type: &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}}}},
		},
	})
	p3, diag := reg.CompilePacked1(recTy, spec.Span{})
	if diag != nil || p3 == p1 {
		t.Fatalf("expected cache invalidation after RegisterChoice, same=%v diag=%v", p3 == p1, diag)
	}
	if p3.MaxBytes != 18 {
		t.Fatalf("expected updated MaxBytes=18, got %d", p3.MaxBytes)
	}
	dNib3, diag := reg.DerivePacked1(recTy, "nibbles", spec.Span{})
	if diag != nil || dNib3.Digest == dNibbles.Digest {
		t.Fatalf("expected updated digest after schema change")
	}
}

func TestPacked1PlanCacheConcurrent(t *testing.T) {
	reg := NewRegistry()
	chID := spec.NominalID{Module: "m", Name: "Flag"}
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: chID,
		Variants: []spec.VariantIR{
			{Name: "Off", Tag: 0},
			{Name: "On", Tag: 1, Fields: []spec.FieldIR{{Name: "n", Type: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}}}},
		},
	})
	ty := &spec.TNominal{ID: chID}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := ChoiceValue{Tag: 1, Fields: []any{uint8(idx % 64)}}
			b, err := reg.EncodePacked1(ty, payload)
			if err != nil {
				t.Errorf("EncodePacked1: %v", err)
				return
			}
			got, err := reg.DecodePacked1(ty, b)
			if err != nil {
				t.Errorf("DecodePacked1: %v", err)
				return
			}
			if got.(ChoiceValue).Fields[0].(uint8) != uint8(idx%64) {
				t.Errorf("roundtrip mismatch: %#v", got)
			}
			if idx%4 == 0 {
				if _, diag := reg.DerivePacked1(ty, "nibbles", spec.Span{}); diag != nil {
					t.Errorf("DerivePacked1: %v", diag)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestAlphaEnvNestedShadowingWithoutFullCopy(t *testing.T) {
	reg := NewRegistry()
	mk := func(names []string) *spec.ModuleIR {
		binders := make([]spec.Binder, len(names))
		for i, n := range names {
			binders[i] = spec.Binder{Name: n, Kind: spec.Kind{Tag: spec.KindData}}
		}
		last := &spec.TVar{Name: names[len(names)-1], Kind: spec.Kind{Tag: spec.KindData}}
		return &spec.ModuleIR{
			Module: "m",
			Refrains: []spec.RefrainIR{{
				Export: true,
				Name:   "shadowed",
				Params: binders,
				Args:   []spec.ParamIR{{Name: "x", Type: last}},
				Ret:    last,
			}},
		}
	}
	// Duplicate shadowed name "T" in 2nd position must refer to level 1, same as distinct "U".
	hShadow, err := reg.ComputeInterfaceDigest(mk([]string{"T", "T", "Z"}))
	if err != nil {
		t.Fatal(err)
	}
	hAlpha, err := reg.ComputeInterfaceDigest(mk([]string{"A", "B", "C"}))
	if err != nil {
		t.Fatal(err)
	}
	if hShadow != hAlpha {
		t.Fatalf("alpha shadowing mismatch: %s vs %s", hShadow, hAlpha)
	}
	// Changing to refer to level 0 vs level 1 must differ.
	hFirst, err := reg.ComputeInterfaceDigest(&spec.ModuleIR{
		Module: "m",
		Refrains: []spec.RefrainIR{{
			Export: true,
			Name:   "shadowed",
			Params: []spec.Binder{{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}, {Name: "B", Kind: spec.Kind{Tag: spec.KindData}}, {Name: "C", Kind: spec.Kind{Tag: spec.KindData}}},
			Args:   []spec.ParamIR{{Name: "x", Type: &spec.TVar{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}}},
			Ret:    &spec.TVar{Name: "A", Kind: spec.Kind{Tag: spec.KindData}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hFirst == hShadow {
		t.Fatalf("expected shadowed binder index to differ from outer binder")
	}
	// Sanity-check hex output still 64 hex bytes.
	if b, err := hex.DecodeString(hShadow); err != nil || !bytes.Equal([]byte(hex.EncodeToString(b)), []byte(hShadow)) {
		t.Fatalf("invalid digest format: %s", hShadow)
	}
}

func TestPacked1CacheOrderIndependentWithLabeledTypes(t *testing.T) {
	reg := NewRegistry()
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	labeledBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
	optBool := &spec.TOption{Elem: boolTy}
	optLabeledBool := &spec.TOption{Elem: labeledBool}

	// Compiling labeled types BEFORE unlabeled types on the same Registry must
	// not pollute CodecDescriptor.TypeName with IFC labels.
	dLab, diag := reg.DerivePacked1(labeledBool, "bytes", spec.Span{})
	if diag != nil || dLab.TypeName != "Bool" {
		t.Fatalf("DerivePacked1(Bool@alice) = (%+v, %v), want TypeName=\"Bool\"", dLab, diag)
	}
	dPlain, diag := reg.DerivePacked1(boolTy, "bytes", spec.Span{})
	if diag != nil || dPlain.TypeName != "Bool" || dPlain.Digest != dLab.Digest {
		t.Fatalf("DerivePacked1(Bool) = (%+v, %v), want TypeName=\"Bool\" and matching digest", dPlain, diag)
	}

	dOptLab, diag := reg.DerivePacked1(optLabeledBool, "bytes", spec.Span{})
	if diag != nil || dOptLab.TypeName != "Option<Bool>" {
		t.Fatalf("DerivePacked1(Option<Bool@alice>) = (%+v, %v), want TypeName=\"Option<Bool>\"", dOptLab, diag)
	}
	dOptPlain, diag := reg.DerivePacked1(optBool, "bytes", spec.Span{})
	if diag != nil || dOptPlain.TypeName != "Option<Bool>" || dOptPlain.Digest != dOptLab.Digest {
		t.Fatalf("DerivePacked1(Option<Bool>) = (%+v, %v), want TypeName=\"Option<Bool>\" and matching digest", dOptPlain, diag)
	}
}
