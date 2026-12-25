package ir

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir/internal/irw5"
)

func w5TestStrings(capBytes int) []string {
	// Include empty, exact byte-cap ASCII, cap+1 ASCII, valid multi-byte UTF-8
	// right at capBytes, multi-byte UTF-8 with <= capBytes runes but > capBytes bytes,
	// and invalid UTF-8 both short and oversized.
	return []string{
		"",
		strings.Repeat("a", capBytes),
		strings.Repeat("a", capBytes+1),
		strings.Repeat("é", capBytes/2),
		strings.Repeat("é", capBytes/2+1),
		"日本語",
		"\xff",
		"ok\xfe",
		"\xff\xfe" + strings.Repeat("z", capBytes+4),
	}
}

func TestW5AdapterBoundedValidatorsParity(t *testing.T) {
	v16 := []struct {
		name  string
		valid []string
		call  func(string) bool
		tryFn func(string) (bool, error)
	}{
		{"TimeUnit", []string{"ns", "us", "ms", "s"}, func(s string) bool { return TimeUnit(s).Valid() }, irw5.TryIsValidTimeUnit},
		{"RoundingMode", []string{"half_even", "half_up", "trunc", "floor", "ceil"}, func(s string) bool { return RoundingMode(s).Valid() }, irw5.TryIsValidRoundingMode},
		{"NaNPolicy", []string{"reject", "canonical", "allow"}, func(s string) bool { return isValidNaNPolicy(NaNPolicy(s)) }, irw5.TryIsValidNanPolicy},
		{"InfPolicy", []string{"reject", "allow"}, func(s string) bool { return isValidInfPolicy(InfPolicy(s)) }, irw5.TryIsValidInfPolicy},
		{"SortOrder", []string{"asc", "desc"}, func(s string) bool { return isValidSortOrder(SortOrder(s)) }, irw5.TryIsValidSortOrder},
		{"OverflowPolicy", []string{"", "checked", "saturating", "exact"}, func(s string) bool { return isValidOverflow(OverflowPolicy(s)) }, irw5.TryIsValidOverflowPolicy},
	}
	for _, tc := range v16 {
		inputs := append(append([]string(nil), tc.valid...), w5TestStrings(16)...)
		for _, in := range inputs {
			got := tc.call(in)
			if w5FitsUtf8(in, 16) {
				want, err := tc.tryFn(in)
				if err != nil {
					t.Fatalf("%s(%q): Try returned unexpected error %v", tc.name, in, err)
				}
				if got != want {
					t.Fatalf("%s(%q) = %v, want %v", tc.name, in, got, want)
				}
			} else if got {
				t.Fatalf("%s(%q): expected false for out-of-bound/invalid UTF-8", tc.name, in)
			}
		}
	}

	v32 := []struct {
		name  string
		valid []string
		call  func(string) bool
		tryFn func(string) (bool, error)
	}{
		{"EffectKind", []string{"pure", "fail", "await", "clock", "rand", "store", "spawn", "send", "supervise", "compensate", "checkpoint", "present", "stream", "external"}, func(s string) bool { return isValidEffectKind(EffectKind(s)) }, irw5.TryIsValidEffectKind},
		{"DeliverySemantics", []string{"at_most_once", "at_least_once_idempotent", "reconcile_required"}, func(s string) bool { return isValidDelivery(DeliverySemantics(s)) }, irw5.TryIsValidDeliverySemantics},
		{"BackoffKind", []string{"", "fixed", "linear", "exponential"}, func(s string) bool { return isValidBackoff(BackoffKind(s)) }, irw5.TryIsValidBackoffKind},
		{"BackpressurePolicy", []string{"", "reject", "drop_newest", "bounded_buffer", "block_fail"}, func(s string) bool { return isValidBackpressure(BackpressurePolicy(s)) }, irw5.TryIsValidBackpressurePolicy},
		{"SupervisionStrategy", []string{"one_for_one", "one_for_all", "rest_for_one"}, func(s string) bool { return isValidSupervisionStrategy(SupervisionStrategy(s)) }, irw5.TryIsValidSupervisionStrategy},
		{"RestartPolicy", []string{"permanent", "transient", "temporary"}, func(s string) bool { return isValidRestartPolicy(RestartPolicy(s)) }, irw5.TryIsValidRestartPolicy},
		{"StoreKind", []string{"kv", "relational", "event_log", "document"}, func(s string) bool { return isValidStoreKind(StoreKind(s)) }, irw5.TryIsValidStoreKind},
		{"VNodeKind", []string{"element", "text", "bound_text", "if", "keyed_each", "virtual_list", "table", "dialog", "form", "svg", "canvas", "component"}, func(s string) bool { return isValidVNodeKind(VNodeKind(s)) }, irw5.TryIsValidVnodeKind},
	}
	for _, tc := range v32 {
		inputs := append(append([]string(nil), tc.valid...), w5TestStrings(32)...)
		for _, in := range inputs {
			got := tc.call(in)
			if w5FitsUtf8(in, 32) {
				want, err := tc.tryFn(in)
				if err != nil {
					t.Fatalf("%s(%q): Try returned unexpected error %v", tc.name, in, err)
				}
				if got != want {
					t.Fatalf("%s(%q) = %v, want %v", tc.name, in, got, want)
				}
			} else if got {
				t.Fatalf("%s(%q): expected false for out-of-bound/invalid UTF-8", tc.name, in)
			}
		}
	}
}

func TestW5AdapterDirectCallsNoPanicAndParity(t *testing.T) {
	// w5DiagPrecedence
	for _, code := range append([]string{"F5-SYNTAX", "F5-TYPE", "F5-SERIALIZABLE", "F5-TARGET", "UNKNOWN"}, w5TestStrings(32)...) {
		got := w5DiagPrecedence(DiagCode(code))
		if w5FitsUtf8(code, 32) {
			want, err := irw5.TryDiagPrecedence(code)
			if err != nil || got != int(want) {
				t.Fatalf("w5DiagPrecedence(%q) = %d, want (%d, nil)", code, got, want)
			}
		} else if got != 999 {
			t.Fatalf("w5DiagPrecedence(%q) = %d, want 999", code, got)
		}
	}

	// w5DiagLess
	d1 := &Diag{Code: ErrType, Span: Span{File: "a.fari", Start: Pos{Offset: math.MinInt32}, End: Pos{Offset: 0}}, Target: "go", Message: "a"}
	d2 := &Diag{Code: DiagCode(strings.Repeat("é", 17)), Span: Span{File: "b.fari", Start: Pos{Offset: 1}, End: Pos{Offset: 2}}, Target: "js", Message: "b"}
	if w5DiagLess(nil, nil) || w5DiagLess(nil, d1) || !w5DiagLess(d1, nil) {
		t.Fatalf("unexpected nil ordering in w5DiagLess")
	}
	if !w5DiagLess(d1, d2) || w5DiagLess(d2, d1) {
		t.Fatalf("unexpected ordering for d1 vs oversized UTF-8 code d2")
	}
	wantLess, err := irw5.TryDiagLessOrder(irw5.DiagLessInput{Pa: 2, Pb: 999, FileCmp: -1, AStart: math.MinInt32, BStart: 1, AEnd: 0, BEnd: 2, TargetCmp: -1, MsgCmp: -1})
	if err != nil || w5DiagLess(d1, d2) != wantLess {
		t.Fatalf("w5DiagLess parity mismatch: want (%v, nil), err=%v", wantLess, err)
	}

	// w5CombineUse
	useInputs := append([]string{string(UseLinear), string(UseAffine), string(UseReusable)}, w5TestStrings(16)...)
	for _, a := range useInputs {
		for _, b := range useInputs {
			got := w5CombineUse(UseDiscipline(a), UseDiscipline(b))
			if w5FitsUtf8(a, 16) && w5FitsUtf8(b, 16) {
				want, err := irw5.TryCombineUse(a, b)
				if err != nil || string(got) != want {
					t.Fatalf("w5CombineUse(%q, %q) = %q, want (%q, nil)", a, b, got, want)
				}
			} else if got != UseLinear && got != UseAffine && got != UseReusable {
				t.Fatalf("w5CombineUse(%q, %q) returned invalid discipline %q", a, b, got)
			}
		}
	}
	if got := w5CombineUse(UseLinear, UseDiscipline(strings.Repeat("é", 9))); got != UseLinear {
		t.Fatalf("w5CombineUse(linear, oversized) = %q, want linear", got)
	}

	// w5ClassifyTypeKind
	for _, k := range append([]string{"Int64", "UInt8", "Million8", "Ticket", "HostHandle", "Float64", "NoSuchKind"}, w5TestStrings(32)...) {
		got, ok := w5ClassifyTypeKind(TypeKind(k))
		if w5FitsUtf8(k, 32) {
			want, err := irw5.TryClassifyTypeKind(k)
			if err != nil || !ok || got != want {
				t.Fatalf("w5ClassifyTypeKind(%q) = (%+v, %v), want (%+v, true, nil)", k, got, ok, want)
			}
		} else if ok || got != (irw5.TypeKindInfo{}) {
			t.Fatalf("w5ClassifyTypeKind(%q) = (%+v, %v), want zero, false", k, got, ok)
		}
	}

	// w5ClampUint64
	for _, lim := range []uint64{0, 1, 42, math.MaxUint64} {
		for _, v := range []uint64{0, 1, 42, math.MaxUint64} {
			got := w5ClampUint64(lim, v)
			want, err := irw5.TryClampUint64(lim, v)
			if err != nil || got != want {
				t.Fatalf("w5ClampUint64(%d, %d) = %d, want (%d, nil)", lim, v, got, want)
			}
		}
	}

	// w5CheckEffectDeclRules
	efKinds := []string{"store", "", strings.Repeat("é", 16), strings.Repeat("é", 17), "\xff"}
	efDels := []string{"at_most_once", "reconcile_required", strings.Repeat("x", 33), "a\xfe"}
	efBacks := []string{"fixed", "", strings.Repeat("é", 16), strings.Repeat("é", 17), "\xff"}
	for _, k := range efKinds {
		for _, d := range efDels {
			for _, bo := range efBacks {
				ef := EffectDecl{
					Kind:               EffectKind(k),
					RequiredCapability: "cap",
					MaxCalls:           1,
					MaxRequestBytes:    1,
					MaxResultBytes:     1,
					DeadlineMS:         1,
					Delivery:           DeliverySemantics(d),
					Retry:              RetryPolicy{Backoff: BackoffKind(bo), InitialBackoffMS: 10, MaxBackoffMS: 5, MaxAttempts: 2},
				}
				got := w5CheckEffectDeclRules(ef)
				if w5FitsUtf8(k, 32) && w5FitsUtf8(d, 32) && w5FitsUtf8(bo, 32) {
					want, err := irw5.TryCheckEffectDeclRules(irw5.EffectDeclInput{
						Kind: k, HasReqCap: true, MaxCalls: 1, MaxReqBytes: 1, MaxResBytes: 1, DeadlineMs: 1,
						Delivery: d, Backoff: bo, InitBackoffMs: 10, MaxBackoffMs: 5, MaxAttempts: 2,
					})
					if err != nil || got != want {
						t.Fatalf("w5CheckEffectDeclRules(%q,%q,%q) = %+v, want (%+v, nil)", k, d, bo, got, want)
					}
				} else if !got.BackoffInverted {
					t.Fatalf("w5CheckEffectDeclRules fallback missing BackoffInverted for (%q,%q,%q)", k, d, bo)
				}
			}
		}
	}

	// w5CheckMillion8OpFields
	for _, op := range append([]string{"tile", "as_schema", "feature", "lane", "band_bin", "other"}, w5TestStrings(32)...) {
		e := &Expr{Million8Op: Million8Op(op), TileX: 1, Million8Schema: "s", Field: "f", Index: 3}
		got := w5CheckMillion8OpFields(e)
		if w5FitsUtf8(op, 32) {
			want, err := irw5.TryCheckMillion8OpFields(op, true, true, true, 3)
			if err != nil || got != want {
				t.Fatalf("w5CheckMillion8OpFields(%q) = %+v, want (%+v, nil)", op, got, want)
			}
		} else {
			want := irw5.Million8FieldCheck{BadTile: true, BadSchema: true, BadField: true, BadIndex: true}
			if got != want {
				t.Fatalf("w5CheckMillion8OpFields(%q) fallback = %+v, want %+v", op, got, want)
			}
		}
	}

	// Retained Try* wrappers on checked arithmetic / slice bounds.
	if _, ok := w5AddUint64Checked(math.MaxUint64, 1); ok {
		t.Fatal("w5AddUint64Checked overflow expected ok=false")
	}
	if _, ok := w5MulUint64Checked(math.MaxUint64, 2); ok {
		t.Fatal("w5MulUint64Checked overflow expected ok=false")
	}
	s5 := EUInt(5, TUInt64(), Span{})
	s3 := EUInt(3, TUInt64(), Span{})
	if _, _, ok := w5ProvenSliceBounds(0, 10, s5, s3); ok {
		t.Fatal("w5ProvenSliceBounds inverted expected ok=false")
	}
}
