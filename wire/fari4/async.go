package fari4

import (
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

// CompileAsyncGo builds a local mailbox owner for a typed Fari 4 transition.
func CompileAsyncGo(src []byte, pkg string) ([]byte, error) {
	return compileAsync(src, pkg, codegen.EmitAsyncGo)
}

// CompileAsyncErlang builds a standalone OTP gen_server for the same contract.
func CompileAsyncErlang(src []byte, module string) ([]byte, error) {
	return compileAsync(src, module, codegen.EmitAsyncErlang)
}

func compileAsync(src []byte, name string, emit func(*spec.ModuleIR, string) ([]byte, *spec.Diag)) ([]byte, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "-async requires a fari 4 source file")
	}
	mod, err := checkWithProfile(src, "", spec.DefaultProfile(), func(file *spec.File) error {
		// Some declarations (pools and imports, for example) have no
		// standalone ModuleIR entry. Reject them before elaboration.
		for _, d := range file.Decls {
			switch d.(type) {
			case *spec.TypeDecl, *spec.RecordDecl, *spec.ChoiceDecl, *spec.RefrainDecl:
			default:
				return spec.NewDiag(spec.ErrTarget, d.DeclSpan(), "fari.async/1 supports only types, records, choices, refrains and decisions")
			}
		}
		if len(file.Stmts) > 0 {
			return spec.NewDiag(spec.ErrTarget, file.Header, "fari.async/1 forbids top-level statements")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out, d := emit(mod, name)
	if d != nil {
		return nil, d
	}
	return out, nil
}

// CompileAsyncElixir builds an OTP client and message types for the named server.
func CompileAsyncElixir(src []byte, module string) ([]byte, error) {
	return compileAsync(src, module, codegen.EmitAsyncElixir)
}
