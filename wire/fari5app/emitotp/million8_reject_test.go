package emitotp_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitOTPRejectsMillion8FailClosed(t *testing.T) {
	const src = `fari 5
export application m8_otp_reject
export fn read_id(x: UInt32) -> Result<MillionID, Unit>
    million_id(x)
end
`
	res, cdiags := frontend.Compile("m8_otp_reject.fari", []byte(src))
	if cdiags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: %v", cdiags)
	}

	_, err := emitotp.Emit(res.Program, emitotp.Options{Module: "m8_otp_reject"})
	if err == nil {
		t.Fatal("expected emitotp to reject Million8 program")
	}
	if !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET diagnostic, got: %v", err)
	}
	var dl ir.DiagList
	if !errors.As(err, &dl) || !dl.HasCode(ir.ErrTarget) {
		t.Fatalf("expected DiagList with ErrTarget, got %T (%v)", err, err)
	}
}
