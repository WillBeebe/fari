// Package emitwasm compiles verified Fari 5 Application IR programs
// (fari.application/1) directly into standalone zero-dependency WebAssembly 1.0
// (.wasm) binaries and WebAssembly Interface Types (.wit) definitions.
package emitwasm

import (
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

const targetName = "wasm"

// Options configures WebAssembly and WIT code generation.
type Options struct {
	// Registry optionally overrides the capability registry (defaults to caps.Default()).
	Registry *caps.Registry
	// Verified supplies a precomputed ir.VerifyResult to avoid redundant verification.
	Verified *ir.VerifyResult
}

// Output holds the emitted WebAssembly module, WIT interface, and verification digests.
type Output struct {
	Wasm            []byte
	WIT             []byte
	SourceDigest    string
	InterfaceDigest string
	PlanDigest      string
	Report          *caps.AdmissionReport
	Verify          *ir.VerifyResult
	Diagnostics     ir.DiagList
}

// Emit verifies prog (reusing opts.Verified when valid with digests), admits
// prog against caps.TargetGoLib plus explicit wasm-backend checks, and emits
// standalone .wasm and .wit outputs.
func Emit(prog *ir.Program, opts Options) (*Output, error) {
	out := &Output{}
	if prog == nil {
		out.Diagnostics.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "nil ir.Program").WithTarget(targetName))
		return out, out.Diagnostics.Err()
	}

	reg := opts.Registry
	if reg == nil {
		reg = caps.Default()
	}

	vr := opts.Verified
	var rep *caps.AdmissionReport
	var diags ir.DiagList
	if vr != nil && vr.SourceDigest != "" && vr.InterfaceDigest != "" && vr.PlanDigest != "" {
		rep, diags = reg.AdmitPreverified(prog, caps.TargetGoLib, vr)
	} else {
		rep, vr, diags = reg.AdmitWithVerify(prog, caps.TargetGoLib)
	}
	out.Report = rep
	out.Verify = vr
	out.Diagnostics.Add(diags...)
	if vr != nil {
		out.SourceDigest = vr.SourceDigest
		out.InterfaceDigest = vr.InterfaceDigest
		out.PlanDigest = vr.PlanDigest
	}
	if rep == nil || !rep.Admitted || diags.HasErrors() || vr == nil || !vr.Valid {
		out.Diagnostics = out.Diagnostics.Sort()
		return out, out.Diagnostics.Err()
	}

	if checkDiags := checkWasmSupported(prog); checkDiags.HasErrors() {
		out.Diagnostics.Add(checkDiags...)
		out.Diagnostics = out.Diagnostics.Sort()
		return out, out.Diagnostics.Err()
	}

	wasmBytes, err := compileWasm5(prog, vr)
	if err != nil {
		if d, ok := err.(*ir.Diag); ok {
			out.Diagnostics.Add(d)
		} else {
			out.Diagnostics.Add(ir.NewDiag(ir.ErrTarget, ir.Span{}, "%v", err).WithTarget(targetName))
		}
		out.Diagnostics = out.Diagnostics.Sort()
		return out, out.Diagnostics.Err()
	}

	witBytes, err := emitWIT5(prog)
	if err != nil {
		if d, ok := err.(*ir.Diag); ok {
			out.Diagnostics.Add(d)
		} else {
			out.Diagnostics.Add(ir.NewDiag(ir.ErrTarget, ir.Span{}, "%v", err).WithTarget(targetName))
		}
		out.Diagnostics = out.Diagnostics.Sort()
		return out, out.Diagnostics.Err()
	}

	out.Wasm = wasmBytes
	out.WIT = witBytes
	return out, nil
}

func checkWasmSupported(prog *ir.Program) ir.DiagList {
	var diags ir.DiagList
	reject := func(sp ir.Span, format string, args ...any) {
		diags.Add(ir.NewDiag(ir.ErrTarget, sp, format, args...).WithTarget(targetName))
	}
	if prog.UsesMillion8() {
		reject(ir.Span{}, "wasm target does not support Million8")
	}
	for _, ef := range prog.Effects {
		reject(ef.Span, "wasm target does not support effect declaration %q", ef.Name)
	}
	if prog.StateMachine != nil {
		reject(prog.StateMachine.Span, "wasm target does not support state_machine specs")
	}
	for _, ac := range prog.Actors {
		reject(ac.Span, "wasm target does not support actor %q", ac.Name)
	}
	for _, sv := range prog.Supervisors {
		reject(sv.Span, "wasm target does not support supervisor %q", sv.Name)
	}
	for _, svc := range prog.Services {
		reject(svc.Span, "wasm target does not support service %q", svc.Name)
	}
	for _, wf := range prog.Workflows {
		reject(wf.Span, "wasm target does not support workflow %q", wf.Name)
	}
	for _, st := range prog.Stores {
		reject(st.Span, "wasm target does not support store %q", st.Name)
	}
	for _, pr := range prog.Protocols {
		reject(pr.Span, "wasm target does not support protocol %q", pr.Name)
	}
	for _, cli := range prog.CLIs {
		reject(cli.Span, "wasm target does not support cli %q", cli.Name)
	}
	for _, cl := range prog.Clients {
		reject(cl.Span, "wasm target does not support client %q", cl.Name)
	}
	for _, ui := range prog.UIs {
		reject(ui.Span, "wasm target does not support ui %q", ui.Name)
	}

	var checkType func(t *ir.Type, sp ir.Span, seen map[string]bool)
	checkType = func(t *ir.Type, sp ir.Span, seen map[string]bool) {
		if t == nil {
			return
		}
		switch t.Kind {
		case ir.TypeUnit, ir.TypeNever, ir.TypeBool,
			ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
			ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
			ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration,
			ir.TypeUtf8, ir.TypeBytes:
			return
		case ir.TypeSeq, ir.TypeOption:
			checkType(t.Elem, sp, seen)
		case ir.TypeResult:
			checkType(t.Elem, sp, seen)
			checkType(t.Err, sp, seen)
		case ir.TypeTuple:
			for _, el := range t.Elems {
				checkType(el, sp, seen)
			}
		case ir.TypeRecord:
			for _, fl := range t.Fields {
				checkType(fl.Type, fl.Span, seen)
			}
		case ir.TypeChoice:
			for _, v := range t.Variants {
				for _, fl := range v.Fields {
					checkType(fl.Type, fl.Span, seen)
				}
			}
		case ir.TypeNamed:
			if seen[t.Name] {
				return
			}
			td := prog.LookupType(t.Name)
			if td == nil || td.Body == nil {
				reject(sp, "wasm target does not support opaque or unresolved type %q", t.Name)
				return
			}
			if len(td.Params) > 0 || len(t.Elems) > 0 {
				reject(sp, "wasm target does not support generic type %q", t.Name)
				return
			}
			seen[t.Name] = true
			checkType(td.Body, sp, seen)
			delete(seen, t.Name)
		default:
			reject(sp, "wasm target does not support type %s", t.Kind)
		}
	}

	for _, td := range prog.Types {
		if len(td.Params) > 0 {
			reject(td.Span, "wasm target does not support generic type declaration %q", td.Name)
			continue
		}
		if td.Opaque || td.Body == nil {
			reject(td.Span, "wasm target does not support opaque type declaration %q", td.Name)
			continue
		}
		checkType(td.Body, td.Span, map[string]bool{td.Name: true})
	}

	for _, fn := range prog.Functions {
		if fn.Export {
			switch fn.Name {
			case "memory", "fari_alloc", "fari_reset", "fari_last_error":
				reject(fn.Span, "exported function %q collides with reserved wasm ABI export", fn.Name)
			}
		}
		for _, eff := range fn.Effects {
			if eff != string(ir.EffPure) && eff != string(ir.EffFail) {
				reject(fn.Span, "wasm target does not support effect %q on function %q", eff, fn.Name)
			}
		}
		for _, p := range fn.Params {
			checkType(p.Type, p.Span, map[string]bool{})
		}
		checkType(fn.Return, fn.Span, map[string]bool{})
		if fn.Body != nil {
			ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
				if e.Type != nil {
					checkType(e.Type, e.Span, map[string]bool{})
				}
				switch e.Kind {
				case ir.ExprJsonLit, ir.ExprJsonOp, ir.ExprRegexOp, ir.ExprTimeOp,
					ir.ExprMillion8Op, ir.ExprMakeClosure, ir.ExprCallClosure,
					ir.ExprPerform, ir.ExprCheckpoint, ir.ExprRestore, ir.ExprReconcile,
					ir.ExprSpawn, ir.ExprSend, ir.ExprAsk, ir.ExprSelect,
					ir.ExprRace, ir.ExprJoin, ir.ExprQuorum, ir.ExprDeadline,
					ir.ExprRetry, ir.ExprCompensate, ir.ExprCancel:
					reject(e.Span, "wasm target does not support expression %q", e.Kind)
				case ir.ExprCollectionOp:
					switch e.CollOp {
					case ir.CollSeqLen, ir.CollSeqGet, ir.CollSeqAppend:
					default:
						reject(e.Span, "wasm target does not support collection op %q", e.CollOp)
					}
				case ir.ExprStringOp:
					switch e.StringOp {
					case ir.StrByteLen, ir.StrByteAt, ir.StrEq:
					default:
						reject(e.Span, "wasm target does not support string op %q", e.StringOp)
					}
				case ir.ExprBytesOp:
					switch e.BytesOp {
					case ir.BytesLen, ir.BytesAt, ir.BytesEq:
					default:
						reject(e.Span, "wasm target does not support bytes op %q", e.BytesOp)
					}
				}
				return true
			})
		}
	}
	return diags
}
