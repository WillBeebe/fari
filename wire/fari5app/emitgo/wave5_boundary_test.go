package emitgo

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo/internal/emitgow5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestWave5EmitgoBoundaries(t *testing.T) {
	t.Run("keywords_reserved_and_idents", func(t *testing.T) {
		if !isGoKeyword("select") || isGoKeyword("Select") || isGoKeyword(strings.Repeat("a", 65)) || isGoKeyword(string([]byte{0xff})) {
			t.Fatalf("isGoKeyword boundary check failed")
		}
		if !isReservedRuntimeTopName("FariSourceDigest") || !isReservedRuntimeTopName("F5Million8") ||
			isReservedRuntimeTopName("MyCustomType") || isReservedRuntimeTopName(strings.Repeat("F", 65)) ||
			isReservedRuntimeTopName(string([]byte{0xff})) {
			t.Fatalf("isReservedRuntimeTopName boundary check failed")
		}
		if !isValidGoIdent("hello_123") || isValidGoIdent("123bad") || isValidGoIdent("") {
			t.Fatalf("isValidGoIdent ASCII check failed")
		}
		// Unicode letter identifier (>127) and >256B identifier must match 5f8549f Go identifier rules.
		if !isValidGoIdent("π_val") || !isValidGoIdent(strings.Repeat("a", 260)) || isValidGoIdent("a"+string([]byte{0xff})) {
			t.Fatalf("isValidGoIdent Unicode/oversized boundary check failed")
		}
		if _, err := emitgow5.TryIsValidAsciiGoIdent(strings.Repeat("a", 257)); err == nil {
			t.Fatalf("expected TryIsValidAsciiGoIdent cap+1 error")
		}
	})

	t.Run("numeric_bounds_and_contains_ident", func(t *testing.T) {
		if bitWidthForKind(ir.TypeInt8) != 8 || bitWidthForKind(ir.TypeUInt16) != 16 ||
			bitWidthForKind(ir.TypeInt32) != 32 || bitWidthForKind(ir.TypeInt64) != 64 ||
			bitWidthForKind(ir.TypeKind(strings.Repeat("x", 40))) != 64 {
			t.Fatalf("bitWidthForKind mismatch")
		}
		mn, mx := signedRange(ir.TypeInt64)
		if mn != math.MinInt64 || mx != math.MaxInt64 {
			t.Fatalf("signedRange(Int64) = (%d, %d), want (%d, %d)", mn, mx, int64(math.MinInt64), int64(math.MaxInt64))
		}
		if uintMax(ir.TypeUInt8) != math.MaxUint8 || uintMax(ir.TypeUInt64) != math.MaxUint64 {
			t.Fatalf("uintMax mismatch")
		}
		if !containsGoIdent("x + foo_1 * 2", "foo_1") || containsGoIdent("x + bar_foo_1", "foo_1") {
			t.Fatalf("containsGoIdent word boundary check failed")
		}
		longExpr := strings.Repeat(" ", 4100) + "acc + 1"
		if !containsGoIdent(longExpr, "acc") {
			t.Fatalf("containsGoIdent >4096B fallback failed")
		}
		if !containsGoIdent("/* 日本語 */ acc + 1", "acc") {
			t.Fatalf("containsGoIdent UTF-8 prefix failed")
		}
	})

	t.Run("coll_op_overflow_guard_and_plans", func(t *testing.T) {
		// Extreme MaxUint64 must not trap in Fari checked arithmetic.
		plan, err := emitgow5.TryInferCollOpPlan("seq_append", 0, math.MaxUint64, 0, false)
		if err != nil || plan.Shape != "seq_elem" || plan.MaxBound != math.MaxUint64 {
			t.Fatalf("TryInferCollOpPlan(MaxUint64) = (%+v, %v)", plan, err)
		}
		planInc, err := emitgow5.TryInferCollOpPlan("map_put", 0, math.MaxUint64, 0, false)
		if err != nil || planInc.Shape != "map_same" || planInc.MaxBound != math.MaxUint64 {
			t.Fatalf("TryInferCollOpPlan(map_put MaxUint64) = (%+v, %v)", planInc, err)
		}
		jp, err := emitgow5.TryPlanJsonPresenceMatch("string", "str", true)
		if err != nil || jp.StateConst != "F5JsonPresentValue" || !jp.CheckKind || jp.Closes != 2 {
			t.Fatalf("TryPlanJsonPresenceMatch unexpected: %+v %v", jp, err)
		}
		ba, err := emitgow5.TryPlanBoundedAssign(true, 1, 10, 5, true)
		if err != nil || ba.Mode != "result" || !ba.CheckMin || ba.MinVal != 1 || ba.Limit != 5 {
			t.Fatalf("TryPlanBoundedAssign unexpected: %+v %v", ba, err)
		}
	})
}
