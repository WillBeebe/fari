package ir

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir/internal/irw5"
)

var (
	irw5TryIsValidTimeUnit            = irw5.TryIsValidTimeUnit
	irw5TryIsValidRoundingMode        = irw5.TryIsValidRoundingMode
	irw5TryIsValidNanPolicy           = irw5.TryIsValidNanPolicy
	irw5TryIsValidInfPolicy           = irw5.TryIsValidInfPolicy
	irw5TryIsValidSortOrder           = irw5.TryIsValidSortOrder
	irw5TryIsValidOverflowPolicy      = irw5.TryIsValidOverflowPolicy
	irw5TryIsValidEffectKind          = irw5.TryIsValidEffectKind
	irw5TryIsValidDeliverySemantics   = irw5.TryIsValidDeliverySemantics
	irw5TryIsValidBackoffKind         = irw5.TryIsValidBackoffKind
	irw5TryIsValidBackpressurePolicy  = irw5.TryIsValidBackpressurePolicy
	irw5TryIsValidSupervisionStrategy = irw5.TryIsValidSupervisionStrategy
	irw5TryIsValidRestartPolicy       = irw5.TryIsValidRestartPolicy
	irw5TryIsValidStoreKind           = irw5.TryIsValidStoreKind
	irw5TryIsValidVnodeKind           = irw5.TryIsValidVnodeKind
)

func w5FitsUtf8(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s)
}

func w5ValidBounded32(s string, fn func(string) (bool, error)) bool {
	if !w5FitsUtf8(s, 32) {
		return false
	}
	ok, err := fn(s)
	if err != nil {
		panic(fmt.Sprintf("irw5 bounded32 validator failed unexpectedly: %v", err))
	}
	return ok
}

func w5ValidBounded16(s string, fn func(string) (bool, error)) bool {
	if !w5FitsUtf8(s, 16) {
		return false
	}
	ok, err := fn(s)
	if err != nil {
		panic(fmt.Sprintf("irw5 bounded16 validator failed unexpectedly: %v", err))
	}
	return ok
}

func w5DiagPrecedence(code DiagCode) int {
	if !w5FitsUtf8(string(code), 32) {
		return 999
	}
	p, err := irw5.TryDiagPrecedence(string(code))
	if err != nil {
		panic(fmt.Sprintf("irw5 TryDiagPrecedence failed unexpectedly: %v", err))
	}
	return int(p)
}

func w5DiagLess(a, b *Diag) bool {
	if a == nil || b == nil {
		ok, err := irw5.TryDiagLessOrder(irw5.DiagLessInput{
			ANil: a == nil,
			BNil: b == nil,
		})
		if err != nil {
			panic(fmt.Sprintf("irw5 TryDiagLessOrder failed unexpectedly: %v", err))
		}
		return ok
	}
	ok, err := irw5.TryDiagLessOrder(irw5.DiagLessInput{
		ANil:      false,
		BNil:      false,
		Pa:        uint16(w5DiagPrecedence(a.Code)),
		Pb:        uint16(w5DiagPrecedence(b.Code)),
		FileCmp:   int8(strings.Compare(a.Span.File, b.Span.File)),
		AStart:    uint64(a.Span.Start.Offset),
		BStart:    uint64(b.Span.Start.Offset),
		AEnd:      uint64(a.Span.End.Offset),
		BEnd:      uint64(b.Span.End.Offset),
		TargetCmp: int8(strings.Compare(a.Target, b.Target)),
		MsgCmp:    int8(strings.Compare(a.Message, b.Message)),
	})
	if err != nil {
		panic(fmt.Sprintf("irw5 TryDiagLessOrder failed unexpectedly: %v", err))
	}
	return ok
}

func w5CombineUse(a, b UseDiscipline) UseDiscipline {
	if w5FitsUtf8(string(a), 16) && w5FitsUtf8(string(b), 16) {
		u, err := irw5.TryCombineUse(string(a), string(b))
		if err != nil {
			panic(fmt.Sprintf("irw5 TryCombineUse failed unexpectedly: %v", err))
		}
		return UseDiscipline(u)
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
	info, err := irw5.TryClassifyTypeKind(string(kind))
	if err != nil {
		panic(fmt.Sprintf("irw5 TryClassifyTypeKind failed unexpectedly: %v", err))
	}
	return info, true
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
	out, err := irw5.TryClampUint64(limit, v)
	if err != nil {
		panic(fmt.Sprintf("irw5 TryClampUint64 failed unexpectedly: %v", err))
	}
	return out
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
		chk, err := irw5.TryCheckEffectDeclRules(irw5.EffectDeclInput{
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
		if err != nil {
			panic(fmt.Sprintf("irw5 TryCheckEffectDeclRules failed unexpectedly: %v", err))
		}
		return chk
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
		chk, err := irw5.TryCheckMillion8OpFields(string(e.Million8Op), hasTile, hasSchema, hasField, int64(e.Index))
		if err != nil {
			panic(fmt.Sprintf("irw5 TryCheckMillion8OpFields failed unexpectedly: %v", err))
		}
		return chk
	}
	return irw5.Million8FieldCheck{
		BadTile:   hasTile,
		BadSchema: hasSchema,
		BadField:  hasField,
		BadIndex:  e.Index != 0,
	}
}
