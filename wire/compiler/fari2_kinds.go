package compiler

import "github.com/WillBeebe/fari/wire/internal/kindpolicy"

// valKind is compile-time only. The Go zero value (including a missing
// environment entry) means untagged. Generated choices reserve zero for
// invalid inputs. Use the named tags, not their declaration order.
type valKind uint8

const (
	kindUntagged valKind = 0
	kindPlain    valKind = valKind(kindpolicy.KindPlain)
	kindPercent  valKind = valKind(kindpolicy.KindPercent)
	kindDuration valKind = valKind(kindpolicy.KindDurationValue)
	kindCount    valKind = valKind(kindpolicy.KindCountValue)
	kindSize     valKind = valKind(kindpolicy.KindSizeValue)
	kindText     valKind = valKind(kindpolicy.KindTextValue)
	kindBool     valKind = valKind(kindpolicy.KindBooleanValue)
)

func (k valKind) policyKind() kindpolicy.Kind {
	if k == kindUntagged {
		return kindpolicy.KindUntagged
	}
	return kindpolicy.Kind(k)
}

// Keep the declared order for actor deadlines and generated -set flags.
var unitsByKind = func() map[valKind][]kindpolicy.Unit {
	byKind := make(map[valKind][]kindpolicy.Unit)
	for u := range kindpolicy.EachUnit {
		k := valKind(u.Kind())
		byKind[k] = append(byKind[k], u)
	}
	return byKind
}()

func (k valKind) isNumeric() bool {
	switch k {
	case kindPlain, kindPercent, kindDuration, kindCount, kindSize:
		return true
	default:
		return false
	}
}

func (k valKind) canInspectText() bool {
	ok, err := kindpolicy.CanInspectText(k.policyKind())
	return err == nil && ok
}

func (k valKind) canBeThreshold() bool {
	ok, err := kindpolicy.CanBeThreshold(k.policyKind())
	return err == nil && ok
}

func (k valKind) canBeMessage() bool {
	ok, err := kindpolicy.CanBeMessage(k.policyKind())
	return err == nil && ok
}

func (c *compiler) valueCountForKind(k valKind) int {
	n, err := kindpolicy.ValueWidth(k.policyKind(), uint64(c.lim.InputSymbols))
	if err != nil {
		return c.lim.InputSymbols
	}
	return int(n)
}

func (p *exprParser) checkBinKind(op string, a, b valKind) (valKind, error) {
	v, err := kindpolicy.BinaryKind(op, a.policyKind(), b.policyKind())
	if err != nil {
		return kindUntagged, p.line.err("%v", err)
	}
	return p.resolveKind(v, op, a, b)
}

// Rendering stays here so the parser retains the exact source line,
// operator spelling and diagnostics of the host language.
func (p *exprParser) resolveKind(v kindpolicy.Verdict, op string, a, b valKind) (valKind, error) {
	switch v {
	case kindpolicy.VerdictUseLeft:
		return a, nil
	case kindpolicy.VerdictUseRight:
		return b, nil
	case kindpolicy.VerdictUsePlain:
		return kindPlain, nil
	case kindpolicy.VerdictUseUntagged:
		return kindUntagged, nil
	case kindpolicy.VerdictInvalidLeft:
		return kindUntagged, p.line.err("operator %s cannot use %s", op, a)
	case kindpolicy.VerdictInvalidRight:
		return kindUntagged, p.line.err("operator %s cannot use %s", op, b)
	case kindpolicy.VerdictIncompatible:
		return kindUntagged, p.line.err("operator %s cannot combine %s and %s", op, a, b)
	case kindpolicy.VerdictBadProduct:
		return kindUntagged, p.line.err("operator times cannot multiply %s and %s", a, b)
	case kindpolicy.VerdictBadDivision:
		return kindUntagged, p.line.err("operator divided by cannot divide %s by %s", a, b)
	case kindpolicy.VerdictBadPercent:
		return kindUntagged, p.line.err("operator percent of requires percent or plain left operand, got %s", a)
	}
	return kindUntagged, p.line.err("invalid kind verdict %d", v)
}

func (p *exprParser) unifyKinds(op string, numeric bool, kinds []valKind) (valKind, error) {
	k := kindUntagged
	for _, next := range kinds {
		v, err := kindpolicy.Unify(k.policyKind(), next.policyKind(), numeric)
		if err != nil {
			return kindUntagged, p.line.err("%v", err)
		}
		k, err = p.resolveKind(v, op, k, next)
		if err != nil {
			return kindUntagged, err
		}
	}
	return k, nil
}

func (p *exprParser) unifyAnyKind(op string, kinds ...valKind) (valKind, error) {
	return p.unifyKinds(op, false, kinds)
}

func (p *exprParser) unifyNumericKind(op string, kinds ...valKind) (valKind, error) {
	return p.unifyKinds(op, true, kinds)
}

// Match and refrain inference share the ordinary unification rule but
// report a conflict in terms of their enclosing construct.
func mergeKinds(a, b valKind) (valKind, bool) {
	v, err := kindpolicy.Unify(a.policyKind(), b.policyKind(), false)
	if err != nil {
		return kindUntagged, false
	}
	switch v {
	case kindpolicy.VerdictUseLeft:
		return a, true
	case kindpolicy.VerdictUseRight:
		return b, true
	}
	return kindUntagged, false
}

func (p *exprParser) checkCmpKinds(op string, a, b valKind) error {
	ordered := op == "<" || op == "<=" || op == ">" || op == ">="
	v, err := kindpolicy.CompareKinds(ordered, a.policyKind(), b.policyKind())
	if err != nil {
		return p.line.err("%v", err)
	}
	switch v {
	case kindpolicy.ComparisonAllowed:
		return nil
	case kindpolicy.ComparisonOrderedText:
		return p.line.err("operator %s cannot compare text", op)
	case kindpolicy.ComparisonOrderedBool:
		return p.line.err("operator %s cannot compare bool", op)
	default:
		return p.line.err("operator %s cannot compare %s and %s", op, a, b)
	}
}

func checkActorCmpKinds(l line, op string, a, b valKind) error {
	v, err := kindpolicy.CompareKinds(op != "==" && op != "!=", a.policyKind(), b.policyKind())
	if err != nil {
		return l.err("%v", err)
	}
	switch v {
	case kindpolicy.ComparisonAllowed:
		return nil
	case kindpolicy.ComparisonOrderedText, kindpolicy.ComparisonOrderedBool:
		return l.err("ordered comparison %s requires numeric operands", op)
	default:
		return l.err("cannot compare %s with %s", a, b)
	}
}
