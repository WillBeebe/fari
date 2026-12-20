package codegen

import (
	"fmt"
	"slices"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/internal/targetpolicy"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Effect bitflags for TargetCaps.EffectMask.
const (
	EffectBitRead uint32 = 1 << iota
	EffectBitPropose
	EffectBitCommit
	EffectBitSend
	EffectBitAwait
	EffectBitSupervise
	EffectBitClock
	EffectBitPresent
	EffectBitPlay
	EffectBitRecord
	EffectBitPublish
	EffectBitFail
	EffectBitRelease
)

// EffectMaskAll permits all 13 built-in Fari 4 effects.
const EffectMaskAll uint32 = EffectBitRead |
	EffectBitPropose |
	EffectBitCommit |
	EffectBitSend |
	EffectBitAwait |
	EffectBitSupervise |
	EffectBitClock |
	EffectBitPresent |
	EffectBitPlay |
	EffectBitRecord |
	EffectBitPublish |
	EffectBitFail |
	EffectBitRelease

// EffectMaskPureLibrary permits only bounded failures (`fail`) and rejects live,
// surface, IO, clock, media, and session effects across pure library targets.
const EffectMaskPureLibrary uint32 = EffectBitFail

// EffectMaskGoExec permits pure library effects plus `send`.
const EffectMaskGoExec uint32 = EffectMaskPureLibrary | EffectBitSend

// EffectMaskGoCustody permits ONLY bounded custody orchestration effects
// (`fail`, `read`, `propose`, `commit`, `release`) and rejects audio,
// recording, publishing, network send/await, supervision, clock, and present.
const EffectMaskGoCustody uint32 = EffectBitFail | EffectBitRead | EffectBitPropose | EffectBitCommit | EffectBitRelease

// These bits are the Go API and serialized mask layout. The target policy
// decides which ones to set. Keep the exported mask constants for callers.
var effectBits = map[spec.EffectKind]uint32{
	spec.EffRead:      EffectBitRead,
	spec.EffPropose:   EffectBitPropose,
	spec.EffCommit:    EffectBitCommit,
	spec.EffSend:      EffectBitSend,
	spec.EffAwait:     EffectBitAwait,
	spec.EffSupervise: EffectBitSupervise,
	spec.EffClock:     EffectBitClock,
	spec.EffPresent:   EffectBitPresent,
	spec.EffPlay:      EffectBitPlay,
	spec.EffRecord:    EffectBitRecord,
	spec.EffPublish:   EffectBitPublish,
	spec.EffFail:      EffectBitFail,
	spec.EffRelease:   EffectBitRelease,
}

// EffectBitOf maps a built-in Fari 4 EffectKind to its TargetCaps bitmask flag.
func EffectBitOf(kind spec.EffectKind) (uint32, bool) {
	bit, ok := effectBits[kind]
	return bit, ok
}

// TargetCaps encodes host-language capabilities, semantic quirks, reserved
// property/identifier keys, and admitted effects for a compilation target.
type TargetCaps struct {
	Target              spec.TargetKind `json:"target"`
	Supported           bool            `json:"supported"`
	HasNativeU64        bool            `json:"has_native_u64"`
	BoolIsInt           bool            `json:"bool_is_int"`
	SupportsSwitchTable bool            `json:"supports_switch_table"`
	ReservedKeys        []string        `json:"reserved_keys,omitempty"`
	EffectMask          uint32          `json:"effect_mask"`
}

// Clone returns a copy of c with a fresh copy of ReservedKeys.
func (c TargetCaps) Clone() TargetCaps {
	out := c
	if len(c.ReservedKeys) > 0 {
		out.ReservedKeys = slices.Clone(c.ReservedKeys)
	}
	return out
}

// AllowsEffect reports whether kind is permitted by c.EffectMask.
func (c TargetCaps) AllowsEffect(kind spec.EffectKind) bool {
	bit, ok := EffectBitOf(kind)
	return ok && (c.EffectMask&bit) != 0
}

// IsReservedKey reports whether name collides with a reserved host key for c.
func (c TargetCaps) IsReservedKey(name string) bool {
	return name != "" && slices.Contains(c.ReservedKeys, name)
}

const rustUnsupported = "rust target is not implemented in this Fari 4 compiler release; use go_library, go_exec, swift, js, or python"

// TargetCapsFor returns the canonical TargetCaps for target, or F4-TARGET if
// target is unsupported or unrecognized.
func TargetCapsFor(target spec.TargetKind) (TargetCaps, *spec.Diag) {
	caps := TargetCaps{Target: target}
	policy, err := targetpolicy.Lookup(string(target))
	if err != nil || policy.Profile() == targetpolicy.ProfileUnrecognized {
		return caps, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unsupported compilation target %q", target)
	}
	if policy.Profile() == targetpolicy.ProfileUnimplemented {
		return caps, spec.NewDiag(spec.ErrTarget, spec.Span{}, rustUnsupported)
	}
	var mask uint32
	for kind, bit := range effectBits {
		admission, err := targetpolicy.Admission(policy.Profile(), string(kind))
		if err != nil || admission == targetpolicy.PermissionUnknownEffect {
			return caps, spec.NewDiag(spec.ErrTarget, spec.Span{}, "incomplete effect policy for target %q", target)
		}
		if admission == targetpolicy.PermissionAllowed {
			mask |= bit
		}
	}
	return TargetCaps{
		Target:              target,
		Supported:           true,
		HasNativeU64:        policy.NativeU64(),
		BoolIsInt:           policy.BoolIsInt(),
		SupportsSwitchTable: policy.SwitchTable(),
		ReservedKeys:        policy.Reserved(),
		EffectMask:          mask,
	}, nil
}

// CheckTargetEffects validates all effect rows and frame sends in mod against caps.
func CheckTargetEffects(mod *spec.ModuleIR, caps TargetCaps) *spec.Diag {
	if !caps.Supported {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "target %q is not supported", caps.Target)
	}
	return checkModuleEffectsPred(mod, func(k spec.EffectKind) bool {
		return !caps.AllowsEffect(k)
	}, string(caps.Target))
}

// CheckTargetAdmission runs unified target capability, effect, and reserved-key
// admission checks for mod under target.
func CheckTargetAdmission(mod *spec.ModuleIR, target spec.TargetKind) (TargetCaps, *spec.Diag) {
	caps, diag := TargetCapsFor(target)
	if diag != nil {
		return caps, diag
	}
	if mod == nil {
		return caps, spec.NewDiag(spec.ErrTarget, spec.Span{}, "%s target requires a non-nil ModuleIR", target)
	}
	if d := CheckTargetEffects(mod, caps); d != nil {
		return caps, d
	}
	if d := checkTargetIR(mod, target); d != nil {
		return caps, d
	}
	if d := checkReservedKeys(mod, caps); d != nil {
		return caps, d
	}
	return caps, nil
}

// checkTargetIR rejects custody markers, types and operations outside
// go_custody and verifies target-specific representations before emission.
func checkTargetIR(mod *spec.ModuleIR, target spec.TargetKind) *spec.Diag {
	if target == spec.TargetGoCustody || mod == nil {
		return nil
	}
	if mod.Profile.Target == spec.TargetGoCustody || mod.Profile.Name == spec.CustodyProfileName || mod.Admission.Target == spec.TargetGoCustody {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "target %s forbids go_custody modules; use faric go -custody -package <pkg>", target)
	}
	goValues := target == spec.TargetGoLibrary || target == spec.TargetGoExec
	checkType := func(t spec.Type, sp spec.Span, owner string) *spec.Diag {
		if spec.ContainsCustodyType(t) {
			return spec.NewDiag(spec.ErrTarget, sp, "target %s forbids custody type %s in %s", target, t, owner)
		}
		if goValues {
			var diag *spec.Diag
			walkLibraryType(t, func(part spec.Type) {
				if a, ok := part.(*spec.TAudio); ok && a.Kind == "PCM" && diag == nil {
					diag = CheckGoPCM(a, sp)
				}
			})
			return diag
		}
		return nil
	}
	// A type argument can appear only in a generated Go instantiation,
	// even when all value parameters and results have unrelated types.
	checkTypeArgs := func(args []spec.StaticVal, sp spec.Span, owner string) *spec.Diag {
		if !goValues {
			return nil
		}
		for _, a := range args {
			if isGoTypeKind(a.Kind) {
				if d := checkType(a.Type, sp, owner); d != nil {
					return d
				}
			}
		}
		return nil
	}
	checkExprType := func(cur spec.ExprIR, owner string) *spec.Diag {
		if d := checkType(cur.IRType(), cur.IRSpan(), owner); d != nil || !goValues {
			return d
		}
		switch x := cur.(type) {
		case *spec.IRApply:
			return checkTypeArgs(x.TypeArgs, x.Span, owner)
		case *spec.IRLet:
			return checkType(x.BindTy, x.Span, owner)
		}
		return nil
	}
	for _, td := range mod.Types {
		if d := checkType(td.Body, td.Span, td.ID.Name); d != nil {
			return d
		}
	}
	for _, rd := range mod.Records {
		for _, f := range rd.Fields {
			if d := checkType(f.Type, f.Span, rd.ID.Name+"."+f.Name); d != nil {
				return d
			}
		}
	}
	for _, cd := range mod.Choices {
		for _, v := range cd.Variants {
			if d := checkTypeArgs(v.RetArgs, v.Span, cd.ID.Name+"."+v.Name); d != nil {
				return d
			}
			for _, f := range v.Fields {
				if d := checkType(f.Type, f.Span, cd.ID.Name+"."+v.Name); d != nil {
					return d
				}
			}
		}
	}
	for _, in := range mod.Inputs {
		if d := checkType(in.Type, in.Span, in.Name); d != nil {
			return d
		}
	}
	for _, rf := range mod.Refrains {
		for _, a := range rf.Args {
			if d := checkType(a.Type, a.Span, rf.Name); d != nil {
				return d
			}
		}
		if d := checkType(rf.Ret, rf.Span, rf.Name); d != nil {
			return d
		}
		if d := walkExprIR(rf.Body, func(cur spec.ExprIR) *spec.Diag {
			if dt := checkExprType(cur, rf.Name); dt != nil {
				return dt
			}
			if p, ok := cur.(*spec.IRPrim); ok && spec.IsReservedCustodyOp(p.Op) {
				return spec.NewDiag(spec.ErrTarget, p.Span, "target %s forbids custody operation %q in %s", target, p.Op, rf.Name)
			}
			return nil
		}); d != nil {
			return d
		}
	}
	for _, tl := range mod.TopLevel {
		if d := walkExprIR(tl, func(cur spec.ExprIR) *spec.Diag {
			if dt := checkExprType(cur, "<top-level>"); dt != nil {
				return dt
			}
			if p, ok := cur.(*spec.IRPrim); ok && spec.IsReservedCustodyOp(p.Op) {
				return spec.NewDiag(spec.ErrTarget, p.Span, "target %s forbids custody operation %q", target, p.Op)
			}
			return nil
		}); d != nil {
			return d
		}
	}
	return nil
}

func checkReservedKeys(mod *spec.ModuleIR, caps TargetCaps) *spec.Diag {
	if len(caps.ReservedKeys) == 0 {
		return nil
	}
	checkName := func(kind, name string, sp spec.Span) *spec.Diag {
		if caps.IsReservedKey(name) {
			return spec.NewDiag(
				spec.ErrTarget,
				sp,
				"%s %q collides with reserved key on target %s",
				kind, name, caps.Target,
			).WithConstraint(fmt.Sprintf("reserved key %s forbidden on target %s", name, caps.Target))
		}
		return nil
	}
	for _, td := range mod.Types {
		if d := checkName("type", td.ID.Name, td.Span); d != nil {
			return d
		}
	}
	for _, rd := range mod.Records {
		if d := checkName("record", rd.ID.Name, rd.Span); d != nil {
			return d
		}
		for _, f := range rd.Fields {
			if d := checkName("field", f.Name, f.Span); d != nil {
				return d
			}
		}
	}
	for _, cd := range mod.Choices {
		if d := checkName("choice", cd.ID.Name, cd.Span); d != nil {
			return d
		}
		for _, v := range cd.Variants {
			if d := checkName("variant", v.Name, v.Span); d != nil {
				return d
			}
			for _, f := range v.Fields {
				if d := checkName("variant field", f.Name, f.Span); d != nil {
					return d
				}
			}
		}
	}
	for _, in := range mod.Inputs {
		if d := checkName("input", in.Name, in.Span); d != nil {
			return d
		}
	}
	for _, ref := range mod.Refrains {
		if d := checkName("refrain", ref.Name, ref.Span); d != nil {
			return d
		}
		for _, a := range ref.Args {
			if d := checkName("parameter", a.Name, a.Span); d != nil {
				return d
			}
		}
	}
	return nil
}

// EmitRust rejects Rust target requests with an honest F4-TARGET diagnostic.
// Per Chapter 09, no Rust target support is implied for the initial Fari 4 edition.
func EmitRust(mod *spec.ModuleIR) ([]byte, *spec.Diag) {
	var span spec.Span
	if mod != nil && mod.Source != nil {
		span.File = mod.Source.Name
	}
	return nil, spec.NewDiag(spec.ErrTarget, span, rustUnsupported)
}

// Direct emitters historically reject only disallowed built-ins. Preserve that
// behavior for extension effects while CheckTargetEffects requires an explicit bit.
func checkModuleEffects(mod *spec.ModuleIR, target spec.TargetKind, targetName string) *spec.Diag {
	caps, diag := TargetCapsFor(target)
	if diag != nil {
		return diag
	}
	return checkModuleEffectsPred(mod, func(k spec.EffectKind) bool {
		bit, known := EffectBitOf(k)
		return known && caps.EffectMask&bit == 0
	}, targetName)
}

func checkModuleEffectsPred(mod *spec.ModuleIR, rejected func(spec.EffectKind) bool, targetName string) *spec.Diag {
	if mod == nil {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "%s target requires a non-nil ModuleIR", targetName)
	}
	for _, ref := range mod.Refrains {
		if d := checkEffectRowPred(ref.Effects, rejected, targetName, ref.Name, ref.Span); d != nil {
			return d
		}
		if d := checkExprEffectsPred(ref.Body, rejected, targetName, ref.Name); d != nil {
			return d
		}
	}
	for _, expr := range mod.TopLevel {
		if d := checkExprEffectsPred(expr, rejected, targetName, "<top-level>"); d != nil {
			return d
		}
	}
	return nil
}

func checkEffectRowPred(row spec.EffectRow, rejected func(spec.EffectKind) bool, targetName, owner string, span spec.Span) *spec.Diag {
	if len(row.Items) == 0 {
		return nil
	}
	names := make([]string, 0, len(row.Items))
	for _, e := range row.Items {
		if rejected(e.Kind) {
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

func checkExprEffectsPred(expr spec.ExprIR, rejected func(spec.EffectKind) bool, targetName, owner string) *spec.Diag {
	return walkExprIR(expr, func(cur spec.ExprIR) *spec.Diag {
		switch e := cur.(type) {
		case *spec.IRApply:
			return checkEffectRowPred(e.Effects, rejected, targetName, owner, e.Span)
		case *spec.IRPrim:
			return checkEffectRowPred(e.Effects, rejected, targetName, owner, e.Span)
		case *spec.IRClosure:
			return checkEffectRowPred(e.Effects, rejected, targetName, owner, e.Span)
		case *spec.IRFrameSend:
			if rejected(spec.EffSend) {
				return spec.NewDiag(
					spec.ErrTarget,
					e.Span,
					"%s target does not support stream frame send (%s) in %s",
					targetName, e.Kind, owner,
				)
			}
		}
		return nil
	})
}

// walkExprIR visits expr and all nested child expressions in pre-order.
func walkExprIR(expr spec.ExprIR, visit func(spec.ExprIR) *spec.Diag) *spec.Diag {
	if expr == nil {
		return nil
	}
	if d := visit(expr); d != nil {
		return d
	}
	switch e := expr.(type) {
	case *spec.IRLet:
		return walkExprList(visit, e.Value, e.Body)
	case *spec.IRSeq:
		return walkExprList(visit, e.Steps...)
	case *spec.IRTuple:
		return walkExprList(visit, e.Elems...)
	case *spec.IRList:
		return walkExprList(visit, e.Elems...)
	case *spec.IRRecord:
		for _, f := range e.Fields {
			if d := walkExprIR(f.Value, visit); d != nil {
				return d
			}
		}
	case *spec.IRCtor:
		return walkExprList(visit, e.Args...)
	case *spec.IRField:
		return walkExprIR(e.Target, visit)
	case *spec.IRCase:
		if d := walkExprList(visit, e.Scrutinees...); d != nil {
			return d
		}
		for _, arm := range e.Arms {
			if d := walkExprList(visit, arm.Guard, arm.Body); d != nil {
				return d
			}
		}
	case *spec.IRIf:
		return walkExprList(visit, e.Cond, e.Then, e.Else)
	case *spec.IRApply:
		if d := walkExprIR(e.Callee, visit); d != nil {
			return d
		}
		return walkExprList(visit, e.Args...)
	case *spec.IRPrim:
		return walkExprList(visit, e.Args...)
	case *spec.IRClosure:
		return walkExprIR(e.Body, visit)
	case *spec.IRPack:
		return walkExprIR(e.Value, visit)
	case *spec.IROpen:
		return walkExprList(visit, e.Target, e.Body)
	case *spec.IRHandle:
		return walkExprList(visit, e.Body, e.Handler)
	case *spec.IREncore:
		return walkExprList(visit, e.Body, e.Handler)
	case *spec.IRRepeat:
		return walkExprIR(e.Body, visit)
	case *spec.IRUsing:
		return walkExprList(visit, e.Value, e.Body)
	case *spec.IRScope:
		return walkExprList(visit, e.Issuer, e.Body)
	case *spec.IRReturn:
		return walkExprIR(e.Value, visit)
	case *spec.IRFail:
		return walkExprList(visit, e.Message, e.Payload)
	case *spec.IRCoerce:
		return walkExprIR(e.Value, visit)
	case *spec.IRFrameSend:
		return walkExprIR(e.Payload, visit)
	case *spec.IRServe:
		return walkExprIR(e.Value, visit)
	}
	return nil
}

func walkExprList(visit func(spec.ExprIR) *spec.Diag, list ...spec.ExprIR) *spec.Diag {
	for _, sub := range list {
		if d := walkExprIR(sub, visit); d != nil {
			return d
		}
	}
	return nil
}
