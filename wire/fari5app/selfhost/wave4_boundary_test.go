package selfhost

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/ircheckpolicy"
)

func TestWave4IrCheckPolicyBoundaries(t *testing.T) {
	// UTF-8 rune-safe clamping at cap, below cap, and cap+1.
	if got, err := ircheckpolicy.TryClampUtf8Len("αβγ", 3); err != nil || got != 2 {
		t.Fatalf("TryClampUtf8Len(\"αβγ\", 3) = (%d, %v), want 2", got, err)
	}
	if got, err := ircheckpolicy.TryClampUtf8Len("🚀abc", 3); err != nil || got != 0 {
		t.Fatalf("TryClampUtf8Len(\"🚀abc\", 3) = (%d, %v), want 0", got, err)
	}
	atCap := strings.Repeat("z", 256)
	if got, err := ircheckpolicy.TryClampUtf8Len(atCap, 256); err != nil || got != 256 {
		t.Fatalf("TryClampUtf8Len at cap failed: (%d, %v)", got, err)
	}
	if _, err := ircheckpolicy.TryClampUtf8Len(atCap+"z", 256); err == nil {
		t.Fatal("TryClampUtf8Len at cap+1 must return explicit error")
	}

	// Stage linkage error codes.
	baseReq := ircheckpolicy.StageLinkReq{
		StageNum: 2, PrevLabel: "stage 1", PassName: "lexer_tables", GoPkg: "lexertables",
		LinkedPkg: "lexertables", LinkedMod: "lexer_tables", LinkedSrc: "src1", ExpectedSrc: "src1",
		LinkedComp: "comp1", LinkedIface: "if1", LinkedPlan: "pl1", LinkedAudit: "au1",
		PrevAudit: "au1", PrevSrc: "src1", PrevIface: "if1", PrevPlan: "pl1", StrictPrev: true,
	}
	if code, err := ircheckpolicy.TryCheckStageLinkage(baseReq); err != nil || code != 0 {
		t.Fatalf("CheckStageLinkage valid stage 2 got (%d, %v), want 0", code, err)
	}
	seedBinReq := baseReq
	seedBinReq.StageNum = 1
	seedBinReq.PrevLabel = "seed binary"
	if code, err := ircheckpolicy.TryCheckStageLinkage(seedBinReq); err != nil || code != 0 {
		t.Fatalf("CheckStageLinkage valid stage 1 seed binary got (%d, %v), want 0", code, err)
	}
	seedReq := baseReq
	seedReq.LinkedComp = "seed"
	if code, err := ircheckpolicy.TryCheckStageLinkage(seedReq); err != nil || code != 5 {
		t.Fatalf("CheckStageLinkage stage 2 seed got (%d, %v), want 5", code, err)
	}
	mismatchReq := baseReq
	mismatchReq.PrevPlan = "other"
	if code, err := ircheckpolicy.TryCheckStageLinkage(mismatchReq); err != nil || code != 6 {
		t.Fatalf("CheckStageLinkage mismatched prev got (%d, %v), want 6", code, err)
	}

	// PlanAllocSymName exact boundary at 64 bytes.
	spDirect := ircheckpolicy.PlanAllocSymName(62, 1) // 62 + "#1" == 64
	if !spDirect.Direct || spDirect.PrefixMax != 62 {
		t.Fatalf("PlanAllocSymName(62, 1) = %+v, want Direct=true", spDirect)
	}
	spHash := ircheckpolicy.PlanAllocSymName(63, 1) // 63 + "#1" == 65
	if spHash.Direct {
		t.Fatalf("PlanAllocSymName(63, 1) = %+v, want Direct=false", spHash)
	}

	// CheckAttachProvenance codes.
	if code := ircheckpolicy.CheckAttachProvenance(false, false, "a", "b"); code != 0 {
		t.Fatalf("CheckAttachProvenance clean got %d, want 0", code)
	}
	if code := ircheckpolicy.CheckAttachProvenance(true, false, "a", "b"); code != 2 {
		t.Fatalf("CheckAttachProvenance dup got %d, want 2", code)
	}
	if code := ircheckpolicy.CheckAttachProvenance(false, false, "", "b"); code != 1 {
		t.Fatalf("CheckAttachProvenance empty got %d, want 1", code)
	}

	// Verify bootstrap.go verifyStageLinkage actually rejects mismatched GoPackage and SourceDigest
	// (no self-comparison regression).
	passes := DefaultPasses()
	makeStage := func(stage int, badPkg, badSrc bool) StageOutput {
		lp := make([]LinkedPassProvenance, len(passes))
		passMap := make(map[string]StagePassArtifact, len(passes))
		for i, ps := range passes {
			pkg := ps.GoPackage
			if badPkg && i == 0 {
				pkg = "wrongpkg"
			}
			srcDig := "src_" + ps.Name
			if badSrc && i == 0 {
				srcDig = "tampered_src"
			}
			lp[i] = LinkedPassProvenance{
				Module: ps.Name, GoPackage: pkg, SourceDigest: srcDig,
				InterfaceDigest: "if_" + ps.Name, PlanDigest: "pl_" + ps.Name,
				AuditDigest: "au_" + ps.Name, CompilerDigest: "comp_s1",
			}
			ifaceJSON, err := json.Marshal(InterfaceArtifact{
				Module: ps.Name, GoPackage: ps.GoPackage,
				SourceDigest: "src_" + ps.Name, InterfaceDigest: "if_" + ps.Name,
				PlanDigest: "pl_" + ps.Name, SelfHostAuditDigest: "au_" + ps.Name,
			})
			if err != nil {
				t.Fatal(err)
			}
			passMap[ps.Name] = StagePassArtifact{
				Pass:          ps,
				InterfaceJSON: ifaceJSON,
			}
		}
		return StageOutput{
			Stage:      stage,
			Passes:     passMap,
			Provenance: CompilerProvenance{CompilerDigest: "comp_s1", Passes: lp},
		}
	}
	prev := makeStage(1, false, false)
	goodCur := makeStage(2, false, false)
	if err := verifyStageLinkage(2, "stage 1", prev, goodCur, true); err != nil {
		t.Fatalf("verifyStageLinkage rejected valid stage 2: %v", err)
	}
	if err := verifyStageLinkage(2, "stage 1", prev, makeStage(2, true, false), true); err == nil {
		t.Fatal("verifyStageLinkage must reject mismatched GoPackage")
	}
	if err := verifyStageLinkage(2, "stage 1", prev, makeStage(2, false, true), true); err == nil {
		t.Fatal("verifyStageLinkage must reject mismatched SourceDigest")
	}
	// Also verify strictPrev=false rejects tampered SourceDigest against prev provenance.
	if err := verifyStageLinkage(2, "stage 1", prev, makeStage(2, false, true), false); err == nil {
		t.Fatal("verifyStageLinkage(strictPrev=false) must reject mismatched SourceDigest")
	}
}
