package frontend

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestCompileReturnsSinglePassVerifyResult(t *testing.T) {
	const src = `fari 5
export application verify_once_demo

export decision add_one(x: Int64) -> Int64
    x + 1
end
`
	res, diags := Compile("verify_once_demo.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Compile failed unexpectedly: %s", formatDiags(diags))
	}
	if res == nil || res.Program == nil || res.Verify == nil || !res.Verify.Valid || res.Verify.Explain == nil {
		t.Fatalf("Compile missing verified IR or ExplainReport: %+v", res)
	}

	manual, mDiags := ir.Verify(res.Program)
	if mDiags.HasErrors() || !manual.Valid {
		t.Fatalf("manual ir.Verify failed: %v", mDiags)
	}
	if res.Verify.InterfaceDigest != manual.InterfaceDigest {
		t.Fatalf("InterfaceDigest = %s, want %s", res.Verify.InterfaceDigest, manual.InterfaceDigest)
	}
	if res.Verify.PlanDigest != manual.PlanDigest {
		t.Fatalf("PlanDigest = %s, want %s", res.Verify.PlanDigest, manual.PlanDigest)
	}

	progOnly, ldiags := Lower(res.File)
	if ldiags.HasErrors() || progOnly == nil {
		t.Fatalf("Lower failed: %s", formatDiags(ldiags))
	}
	if ir.ComputePlanDigest(progOnly) != res.Verify.PlanDigest {
		t.Fatalf("Lower plan digest mismatch")
	}
}

func TestCompileInvalidSourceFailsClosed(t *testing.T) {
	const badSrc = `fari 5
export application bad_demo

export decision broken(x: Int64) -> Bool
    x + 1
end
`
	res, diags := Compile("bad_demo.fari", []byte(badSrc))
	if !diags.HasErrors() {
		t.Fatalf("expected type error diagnostic, got none")
	}
	if res == nil || len(res.Diagnostics) == 0 {
		t.Fatalf("expected CompileResult diagnostics populated on error")
	}
}
