package ir

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir/internal/irw5"
)

// Direct non-Try irw5 bindings are provably trap-free once w5FitsUtf8 holds:
// each generated f5Impl_* starts at depth 0 (f5MaxCallDepth=64, max depth <=2),
// performs only f5Valid_45 (<=16 UTF-8 bytes) / f5Valid_2 (<=32 UTF-8 bytes) /
// f5Valid_227 and pure bool/int/string comparisons, and calls no checked math.
var (
	irw5IsValidTimeUnit            = irw5.IsValidTimeUnit
	irw5IsValidRoundingMode        = irw5.IsValidRoundingMode
	irw5IsValidNanPolicy           = irw5.IsValidNanPolicy
	irw5IsValidInfPolicy           = irw5.IsValidInfPolicy
	irw5IsValidSortOrder           = irw5.IsValidSortOrder
	irw5IsValidOverflowPolicy      = irw5.IsValidOverflowPolicy
	irw5IsValidEffectKind          = irw5.IsValidEffectKind
	irw5IsValidDeliverySemantics   = irw5.IsValidDeliverySemantics
	irw5IsValidBackoffKind         = irw5.IsValidBackoffKind
	irw5IsValidBackpressurePolicy  = irw5.IsValidBackpressurePolicy
	irw5IsValidSupervisionStrategy = irw5.IsValidSupervisionStrategy
	irw5IsValidRestartPolicy       = irw5.IsValidRestartPolicy
	irw5IsValidStoreKind           = irw5.IsValidStoreKind
	irw5IsValidVnodeKind           = irw5.IsValidVnodeKind
)

func w5FitsUtf8(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s)
}

func w5ValidBounded32(s string, fn func(string) bool) bool {
	if !w5FitsUtf8(s, 32) {
		return false
	}
	return fn(s)
}

func w5ValidBounded16(s string, fn func(string) bool) bool {
	if !w5FitsUtf8(s, 16) {
		return false
	}
	return fn(s)
}

func w5DiagPrecedence(code DiagCode) int {
	if !w5FitsUtf8(string(code), 32) {
		return 999
	}
	return int(irw5.DiagPrecedence(string(code)))
}

func w5DiagLess(a, b *Diag) bool {
	if a == nil || b == nil {
		return irw5.DiagLessOrder(irw5.DiagLessInput{
			ANil: a == nil,
			BNil: b == nil,
		})
	}
	return irw5.DiagLessOrder(irw5.DiagLessInput{
		ANil:      false,
		BNil:      false,
		Pa:        uint16(w5DiagPrecedence(a.Code)),
		Pb:        uint16(w5DiagPrecedence(b.Code)),
		FileCmp:   int8(strings.Compare(a.Span.File, b.Span.File)),
		AStart:    int64(a.Span.Start.Offset),
		BStart:    int64(b.Span.Start.Offset),
		AEnd:      int64(a.Span.End.Offset),
		BEnd:      int64(b.Span.End.Offset),
		TargetCmp: int8(strings.Compare(a.Target, b.Target)),
		MsgCmp:    int8(strings.Compare(a.Message, b.Message)),
	})
}

func w5CombineUse(a, b UseDiscipline) UseDiscipline {
	if w5FitsUtf8(string(a), 16) && w5FitsUtf8(string(b), 16) {
		return UseDiscipline(irw5.CombineUse(string(a), string(b)))
	}
	if a == UseLinear || b == UseLinear {
		return UseLinear
	}
	if a == UseAffine || b == UseAffine {
		return UseAffine
	}
	return UseReusable
}

func w5ClassifyTypeKind(kind TypeKind) (irw5.TypeKindInfo, bool) {
	if !w5FitsUtf8(string(kind), 32) {
		return irw5.TypeKindInfo{}, false
	}
	return irw5.ClassifyTypeKind(string(kind)), true
}

func w5AddUint64Checked(a, b uint64) (uint64, bool) {
	res, err := irw5.TryAddUint64Checked(a, b)
	if err != nil {
		panic(fmt.Sprintf("irw5 TryAddUint64Checked failed unexpectedly: %v", err))
	}
	return res.Value, res.Ok
}

func w5MulUint64Checked(a, b uint64) (uint64, bool) {
	res, err := irw5.TryMulUint64Checked(a, b)
	if err != nil {
		panic(fmt.Sprintf("irw5 TryMulUint64Checked failed unexpectedly: %v", err))
	}
	return res.Value, res.Ok
}

func w5ClampUint64(limit, v uint64) uint64 {
	return irw5.ClampUint64(limit, v)
}

func w5ProvenSliceBounds(inputMin, inputMax uint64, startExpr, endExpr *Expr) (uint64, uint64, bool) {
	hasStart := startExpr != nil && startExpr.Kind == ExprConst && startExpr.ConstKind == ConstUInt
	hasEnd := endExpr != nil && endExpr.Kind == ExprConst && endExpr.ConstKind == ConstUInt
	var startVal, endVal uint64
	if hasStart {
		startVal = startExpr.UintVal
	}
	if hasEnd {
		endVal = endExpr.UintVal
	}
	res, err := irw5.TryProvenSliceBounds(inputMin, inputMax, hasStart, startVal, hasEnd, endVal)
	if err != nil {
		panic(fmt.Sprintf("irw5 TryProvenSliceBounds failed unexpectedly: %v", err))
	}
	return res.MinOut, res.MaxOut, res.Ok
}

func w5CheckEffectDeclRules(ef EffectDecl) irw5.EffectDeclCheck {
	if w5FitsUtf8(string(ef.Kind), 32) && w5FitsUtf8(string(ef.Delivery), 32) && w5FitsUtf8(string(ef.Retry.Backoff), 32) {
		return irw5.CheckEffectDeclRules(irw5.EffectDeclInput{
			Kind:           string(ef.Kind),
			HasReqCap:      ef.RequiredCapability != "",
			MaxCalls:       ef.MaxCalls,
			MaxReqBytes:    ef.MaxRequestBytes,
			MaxResBytes:    ef.MaxResultBytes,
			DeadlineMs:     ef.DeadlineMS,
			Delivery:       string(ef.Delivery),
			Backoff:        string(ef.Retry.Backoff),
			InitBackoffMs:  ef.Retry.InitialBackoffMS,
			MaxBackoffMs:   ef.Retry.MaxBackoffMS,
			MaxAttempts:    ef.Retry.MaxAttempts,
			Idempotent:     ef.Idempotent,
			IdempotentOnly: ef.Retry.IdempotentOnly,
		})
	}
	return irw5.EffectDeclCheck{
		InvalidKind:     ef.Kind != "" && !isValidEffectKind(ef.Kind),
		MissingCap:      ef.RequiredCapability == "",
		ZeroBounds:      ef.MaxCalls == 0 || ef.MaxRequestBytes == 0 || ef.MaxResultBytes == 0 || ef.DeadlineMS == 0,
		InvalidDelivery: !isValidDelivery(ef.Delivery),
		InvalidBackoff:  !isValidBackoff(ef.Retry.Backoff),
		BackoffInverted: ef.Retry.MaxBackoffMS > 0 && ef.Retry.InitialBackoffMS > ef.Retry.MaxBackoffMS,
		UnsafeRetry:     ef.Retry.MaxAttempts > 1 && ef.Delivery == DeliveryAtMostOnce && !ef.Idempotent && !ef.Retry.IdempotentOnly,
	}
}

func w5CheckMillion8OpFields(e *Expr) irw5.Million8FieldCheck {
	hasTile := e.TileX != 0 || e.TileY != 0
	hasSchema := e.Million8Schema != ""
	hasField := e.Field != ""
	if w5FitsUtf8(string(e.Million8Op), 32) {
		return irw5.CheckMillion8OpFields(string(e.Million8Op), hasTile, hasSchema, hasField, int64(e.Index))
	}
	return irw5.Million8FieldCheck{
		BadTile:   hasTile,
		BadSchema: hasSchema,
		BadField:  hasField,
		BadIndex:  e.Index != 0,
	}
}
