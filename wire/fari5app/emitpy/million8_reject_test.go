package emitpy_test

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitPyRejectsMillion8FailClosed(t *testing.T) {
	const src = `fari 5
export application m8_py_reject
export fn read_id(x: UInt32) -> Result<MillionID, Unit>
    million_id(x)
end
`
	res, cdiags := frontend.Compile("m8_py_reject.fari", []byte(src))
	if cdiags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: %v", cdiags)
	}

	out, err := emitpy.EmitDefault(res.Program)
	if err == nil {
		t.Fatal("expected emitpy to reject Million8 program")
	}
	if !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET diagnostic, got: %v", err)
	}
	if out == nil || !out.Diagnostics.HasCode(ir.ErrTarget) {
		t.Fatalf("expected Diagnostics to contain ErrTarget, got %+v", out)
	}

	permissive := caps.NewRegistry()
	if _, err := emitpy.Emit(res.Program, emitpy.Options{Registry: permissive}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET even with custom registry, got: %v", err)
	}
}
