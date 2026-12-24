package ir_test

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ir/internal/irw5"
)

func TestWave5IRBoundaries(t *testing.T) {
	// Bounded enum / diag_precedence checks at cap=32, cap+1=33, and invalid UTF-8.
	if got, err := irw5.TryDiagPrecedence("F5-SERIALIZABLE"); err != nil || got != 14 {
		t.Fatalf("TryDiagPrecedence(F5-SERIALIZABLE) = (%d, %v), want (14, nil)", got, err)
	}
	if got, err := irw5.TryDiagPrecedence(strings.Repeat("x", 32)); err != nil || got != 999 {
		t.Fatalf("TryDiagPrecedence(32 bytes) = (%d, %v), want (999, nil)", got, err)
	}
	if _, err := irw5.TryDiagPrecedence(strings.Repeat("x", 33)); err == nil {
		t.Fatal("TryDiagPrecedence(33 bytes) must return explicit error")
	}
	if _, err := irw5.TryDiagPrecedence("\xff\xfe"); err == nil {
		t.Fatal("TryDiagPrecedence(invalid UTF-8) must return explicit error")
	}
	// Public adapter handles oversized/unknown codes safely without trapping.
	if got := ir.DiagPrecedence(ir.DiagCode(strings.Repeat("x", 40))); got != 999 {
		t.Fatalf("DiagPrecedence(40 bytes) = %d, want 999", got)
	}

	// combine_use boundary at cap=16 and cap+1=17.
	if got, err := irw5.TryCombineUse("affine", "reusable"); err != nil || got != "affine" {
		t.Fatalf("TryCombineUse(affine, reusable) = (%q, %v), want affine", got, err)
	}
	if _, err := irw5.TryCombineUse(strings.Repeat("a", 17), "reusable"); err == nil {
		t.Fatal("TryCombineUse(17 bytes) must return explicit error")
	}

	// Checked uint64 overflow boundaries.
	if res, err := irw5.TryAddUint64Checked(math.MaxUint64, 1); err != nil || res.Ok {
		t.Fatalf("TryAddUint64Checked(MaxUint64, 1) = (%+v, %v), want Ok=false", res, err)
	}
	if res, err := irw5.TryAddUint64Checked(math.MaxUint64-5, 5); err != nil || !res.Ok || res.Value != math.MaxUint64 {
		t.Fatalf("TryAddUint64Checked(MaxUint64-5, 5) = (%+v, %v), want Ok=true MaxUint64", res, err)
	}
	if res, err := irw5.TryMulUint64Checked(math.MaxUint64/2+1, 2); err != nil || res.Ok {
		t.Fatalf("TryMulUint64Checked overflow = (%+v, %v), want Ok=false", res, err)
	}
	if res, err := irw5.TryMulUint64Checked(0, math.MaxUint64); err != nil || !res.Ok || res.Value != 0 {
		t.Fatalf("TryMulUint64Checked(0, MaxUint64) = (%+v, %v), want Ok=true Value=0", res, err)
	}

	// proven_slice_bounds inverted & open-ended bounds.
	if sb, err := irw5.TryProvenSliceBounds(4, 10, true, 5, true, 3); err != nil || sb.Ok {
		t.Fatalf("TryProvenSliceBounds inverted [5:3] = (%+v, %v), want Ok=false", sb, err)
	}
	if sb, err := irw5.TryProvenSliceBounds(4, 10, true, 2, true, 8); err != nil || !sb.Ok || sb.MinOut != 2 || sb.MaxOut != 6 {
		t.Fatalf("TryProvenSliceBounds [2:8] on [4,10] = (%+v, %v), want (Ok=true, MinOut=2, MaxOut=6)", sb, err)
	}
	if sb, err := irw5.TryProvenSliceBounds(2, 10, true, 3, false, 0); err != nil || !sb.Ok || sb.MinOut != 0 || sb.MaxOut != 7 {
		t.Fatalf("TryProvenSliceBounds [3:] on [2,10] = (%+v, %v), want (Ok=true, MinOut=0, MaxOut=7)", sb, err)
	}

	// classify_type_kind & million8 bounds & effect decl validation.
	if info, err := irw5.TryClassifyTypeKind("Million8"); err != nil || !info.Valid || !info.IsMillion8 || !info.AlwaysSerializable {
		t.Fatalf("TryClassifyTypeKind(Million8) = (%+v, %v)", info, err)
	}
	if ok, err := irw5.TryIsValidMillion8Id(999999); err != nil || !ok {
		t.Fatalf("TryIsValidMillion8Id(999999) = (%v, %v), want true", ok, err)
	}
	if ok, err := irw5.TryIsValidMillion8Id(1000000); err != nil || ok {
		t.Fatalf("TryIsValidMillion8Id(1000000) = (%v, %v), want false", ok, err)
	}
	if ok, err := irw5.TryIsValidMillion8Lane(7); err != nil || !ok {
		t.Fatalf("TryIsValidMillion8Lane(7) = (%v, %v), want true", ok, err)
	}
	if ok, err := irw5.TryIsValidMillion8Lane(8); err != nil || ok {
		t.Fatalf("TryIsValidMillion8Lane(8) = (%v, %v), want false", ok, err)
	}
	if chk, err := irw5.TryCheckEffectDeclRules(irw5.EffectDeclInput{
		Kind: "store", HasReqCap: true, MaxCalls: 1, MaxReqBytes: 1, MaxResBytes: 1, DeadlineMs: 1,
		Delivery: "at_most_once", Backoff: "fixed", InitBackoffMs: 20, MaxBackoffMs: 10, MaxAttempts: 2,
	}); err != nil || !chk.BackoffInverted || !chk.UnsafeRetry || chk.InvalidKind {
		t.Fatalf("TryCheckEffectDeclRules = (%+v, %v), want BackoffInverted=true UnsafeRetry=true", chk, err)
	}
}
