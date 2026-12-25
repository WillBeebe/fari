// Package frontend implements the Fari 5 Application Profile (`fari.application/1`
// and `fari.application/2` with native Million8 support) compiler frontend:
// span-accurate lexer, recursive-descent parser, canonical formatter,
// type/effect/bound/exhaustiveness checker, closure defunctionalizer, and lowering into
// verified *ir.Program plans.
//
// This package depends exclusively on the Go standard library, wire/fari5app/ir,
// and wire/million8cat (itself stdlib-only). It keeps the existing Fari 5
// conversation profile (`export conversation`) untouched and recognizes opt-in
// `fari 5` + `export application <name>` modules.
package frontend

import (
	"bytes"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// MaxSource caps source input size at 4 MiB for bounded frontend execution.
const MaxSource = 4 << 20

// CompileResult holds the parsed AST, lowered & verified IR program, verification
// summary (with digests and explain report), and any sorted diagnostics.
type CompileResult struct {
	File        *File
	Program     *ir.Program
	Verify      *ir.VerifyResult
	Diagnostics ir.DiagList
}

// IsApplication reports whether src begins with the Fari 5 application header
// (`fari 5` followed by `export application <name>`), ignoring leading UTF-8 BOM,
// whitespace, and `#` comments. It returns false for `export conversation`.
func IsApplication(src []byte) bool {
	if len(src) == 0 || len(src) > MaxSource {
		return false
	}
	src = bytes.TrimPrefix(src, []byte("\uFEFF"))
	step := 0
	for len(src) > 0 {
		line, rest, _ := bytes.Cut(src, []byte{'\n'})
		src = rest
		code, _, _ := bytes.Cut(line, []byte{'#'})
		code = bytes.Trim(code, " \t\r")
		if len(code) == 0 {
			continue
		}
		fields := bytes.Fields(code)
		switch step {
		case 0:
			if len(fields) != 2 || string(fields[0]) != "fari" || string(fields[1]) != "5" {
				return false
			}
			step = 1
		case 1:
			return len(fields) >= 3 && string(fields[0]) == "export" && string(fields[1]) == "application"
		}
	}
	return false
}

// Compile parses, type-checks, defunctionalizes closures, lowers, and verifies a
// Fari 5 application module into a verified *ir.Program.
func Compile(name string, src []byte) (*CompileResult, ir.DiagList) {
	res := &CompileResult{}
	f, diags := Parse(name, src)
	res.File = f
	if diags.HasErrors() || f == nil {
		res.Diagnostics = diags.Sort()
		return res, res.Diagnostics
	}
	prog, vres, ldiags := lowerWithVerify(f)
	res.Program = prog
	res.Verify = vres
	if ldiags.HasErrors() || prog == nil {
		res.Diagnostics = ldiags.Sort()
		return res, res.Diagnostics
	}
	if vres == nil {
		vres, vdiags := ir.Verify(prog)
		res.Verify = vres
		if vdiags.HasErrors() {
			res.Diagnostics = vdiags.Sort()
			return res, res.Diagnostics
		}
	}
	return res, nil
}
