package codegen

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// unsupportedLibraryEffects lists all effects rejected by the pure Go library
// target (Chapter 09, T09-03).
var unsupportedLibraryEffects = map[string]bool{
	"send":      true,
	"await":     true,
	"supervise": true,
	"clock":     true,
	"present":   true,
	"play":      true,
	"record":    true,
	"publish":   true,
	"propose":   true,
	"commit":    true,
	"release":   true,
	"read":      true,
}

// unsupportedExecEffects lists effects rejected by the standalone pure/stream
// Go executable target (actor supervision, presentation, recording, etc.).
var unsupportedExecEffects = map[string]bool{
	"await":     true,
	"supervise": true,
	"clock":     true,
	"present":   true,
	"play":      true,
	"record":    true,
	"publish":   true,
	"propose":   true,
	"commit":    true,
	"release":   true,
	"read":      true,
}

// EmitRust rejects Rust target requests with an honest F4-TARGET diagnostic.
// Per Chapter 09, no Rust target support is implied for the initial Fari 4 edition.
func EmitRust(mod *spec.ModuleIR) ([]byte, *spec.Diag) {
	var span spec.Span
	if mod != nil && mod.Source != nil {
		span.File = mod.Source.Name
	}
	return nil, spec.NewDiag(
		spec.ErrTarget,
		span,
		"rust target is not implemented in this Fari 4 compiler release; use go_library or go_exec",
	)
}

func checkModuleEffects(mod *spec.ModuleIR, rejected map[string]bool, targetName string) *spec.Diag {
	if mod == nil {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "%s target requires a non-nil ModuleIR", targetName)
	}
	for _, ref := range mod.Refrains {
		if d := checkEffectRow(ref.Effects, rejected, targetName, ref.Name, ref.Span); d != nil {
			return d
		}
		if d := checkExprEffects(ref.Body, rejected, targetName, ref.Name); d != nil {
			return d
		}
	}
	for _, expr := range mod.TopLevel {
		if d := checkExprEffects(expr, rejected, targetName, "<top-level>"); d != nil {
			return d
		}
	}
	return nil
}

func checkEffectRow(row spec.EffectRow, rejected map[string]bool, targetName, owner string, span spec.Span) *spec.Diag {
	if len(row.Items) == 0 {
		return nil
	}
	names := make([]string, 0, len(row.Items))
	for _, e := range row.Items {
		if rejected[string(e.Kind)] {
			names = append(names, string(e.Kind))
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return spec.NewDiag(
		spec.ErrTarget,
		span,
		"%s target does not support effect %q in %s",
		targetName, names[0], owner,
	).WithConstraint(fmt.Sprintf("target %s forbids effect %s", targetName, names[0]))
}

func checkExprEffects(expr spec.ExprIR, rejected map[string]bool, targetName, owner string) *spec.Diag {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *spec.IRLet:
		if d := checkExprEffects(e.Value, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			if d := checkExprEffects(s, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			if d := checkExprEffects(el, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			if d := checkExprEffects(el, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			if d := checkExprEffects(f.Value, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			if d := checkExprEffects(a, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRField:
		return checkExprEffects(e.Target, rejected, targetName, owner)
	case *spec.IRCase:
		for _, s := range e.Scrutinees {
			if d := checkExprEffects(s, rejected, targetName, owner); d != nil {
				return d
			}
		}
		for _, arm := range e.Arms {
			if d := checkExprEffects(arm.Guard, rejected, targetName, owner); d != nil {
				return d
			}
			if d := checkExprEffects(arm.Body, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRIf:
		if d := checkExprEffects(e.Cond, rejected, targetName, owner); d != nil {
			return d
		}
		if d := checkExprEffects(e.Then, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Else, rejected, targetName, owner)
	case *spec.IRApply:
		if d := checkEffectRow(e.Effects, rejected, targetName, owner, e.Span); d != nil {
			return d
		}
		if d := checkExprEffects(e.Callee, rejected, targetName, owner); d != nil {
			return d
		}
		for _, a := range e.Args {
			if d := checkExprEffects(a, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRPrim:
		if d := checkEffectRow(e.Effects, rejected, targetName, owner, e.Span); d != nil {
			return d
		}
		for _, a := range e.Args {
			if d := checkExprEffects(a, rejected, targetName, owner); d != nil {
				return d
			}
		}
	case *spec.IRClosure:
		if d := checkEffectRow(e.Effects, rejected, targetName, owner, e.Span); d != nil {
			return d
		}
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRPack:
		return checkExprEffects(e.Value, rejected, targetName, owner)
	case *spec.IROpen:
		if d := checkExprEffects(e.Target, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRHandle:
		if d := checkExprEffects(e.Body, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Handler, rejected, targetName, owner)
	case *spec.IREncore:
		if d := checkExprEffects(e.Body, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Handler, rejected, targetName, owner)
	case *spec.IRRepeat:
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRUsing:
		if d := checkExprEffects(e.Value, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRScope:
		if d := checkExprEffects(e.Issuer, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Body, rejected, targetName, owner)
	case *spec.IRReturn:
		return checkExprEffects(e.Value, rejected, targetName, owner)
	case *spec.IRFail:
		if d := checkExprEffects(e.Message, rejected, targetName, owner); d != nil {
			return d
		}
		return checkExprEffects(e.Payload, rejected, targetName, owner)
	case *spec.IRCoerce:
		return checkExprEffects(e.Value, rejected, targetName, owner)
	case *spec.IRFrameSend:
		if rejected["send"] {
			return spec.NewDiag(
				spec.ErrTarget,
				e.Span,
				"%s target does not support stream frame send (%s) in %s",
				targetName, e.Kind, owner,
			)
		}
		return checkExprEffects(e.Payload, rejected, targetName, owner)
	case *spec.IRServe:
		return checkExprEffects(e.Value, rejected, targetName, owner)
	}
	return nil
}
