package fari4

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/motion"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari4/surface"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/web"
)

// CompilePython checks src and lowers it to deterministic, stdlib-only Python 3.11+:
//   - stylesheets (`export stylesheet`) -> Raw/Metrics/Colors design token module,
//   - surfaces (`export surface`) -> checked Python models, render(), bindings,
//     and thread-safe / asyncio-safe state machine stores,
//   - pure Fari 4 modules -> frozen slotted dataclasses, StrEnum/IntEnum choices,
//     nominal Quantity wrappers, structural match/case (+ -optimize-table LUTs),
//     Protocols (+ Async* under Async), and strict JSON codecs.
func CompilePython(src []byte, opt codegen.PythonOptions) (*codegen.PythonOutput, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "Python target requires a fari 4 source file")
	}
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "use the declared motion target")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	if stylesheet.IsStylesheet(src) {
		code, err := stylesheet.CompilePython(src, opt.Package)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(src)
		out := &codegen.PythonOutput{
			Code:         code,
			SourceSHA256: hex.EncodeToString(sum[:]),
		}
		if opt.Stubs {
			stubs, err := stylesheet.CompilePythonStubs(src, opt.Package)
			if err != nil {
				return nil, err
			}
			out.Stubs = stubs
		}
		return out, nil
	}
	if surface.IsSurface(src) {
		out, diag := codegen.EmitPythonSurface(src, opt)
		if diag != nil {
			return nil, diag
		}
		return out, nil
	}

	p := normalizeProfile(spec.DefaultProfile(), spec.TargetPython)
	p.Target = spec.TargetPython
	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if opt.SourceDigest == "" {
		opt.SourceDigest = moduleSourceDigest(mod, src)
	}
	out, diag := codegen.EmitPythonLibrary(mod, opt)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}
