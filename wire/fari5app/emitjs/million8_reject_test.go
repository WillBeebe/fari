package emitjs_test

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitJSRejectsMillion8FailClosed(t *testing.T) {
	const src = `fari 5
export application m8_js_reject
export fn read_id(x: UInt32) -> Result<MillionID, Unit>
    million_id(x)
end
`
	res, cdiags := frontend.Compile("m8_js_reject.fari", []byte(src))
	if cdiags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: %v", cdiags)
	}

	out, err := emitjs.EmitDefault(res.Program)
	if err == nil {
		t.Fatal("expected emitjs to reject Million8 program")
	}
	if !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET diagnostic, got: %v", err)
	}
	if out == nil || !out.Diagnostics.HasCode(ir.ErrTarget) {
		t.Fatalf("expected Diagnostics to contain ErrTarget, got %+v", out)
	}

	// Defense-in-depth: even a permissive custom registry must fail closed.
	permissive := caps.NewRegistry()
	if _, err := emitjs.Emit(res.Program, emitjs.Options{Registry: permissive}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET even with custom registry, got: %v", err)
	}
}
