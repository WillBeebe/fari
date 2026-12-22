package selfhost

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/lexertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/loweropt"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/parsertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/planverify"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/typeeffectcheck"
)

func wireRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func runProbeJSON(t *testing.T, binPath, mode string, dst any) {
	t.Helper()
	cmd := exec.Command(binPath, "-probe", mode)
	cmd.Env = offlineEnv(nil)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe %q failed on %s: %v\n%s", mode, binPath, err, string(out))
	}
	if err := json.Unmarshal(out, dst); err != nil {
		t.Fatalf("unmarshal probe %q output: %v\nraw: %s", mode, err, string(out))
	}
}

func TestAllFiveFariPassesCompileVerifyAndEmitGo(t *testing.T) {
	wireDir := wireRootDir(t)
	if os.Getenv("FARI_SELFHOST_UPDATE_GEN") == "1" {
		if err := WriteSeedGeneratedPasses(wireDir); err != nil {
			t.Fatalf("WriteSeedGeneratedPasses failed: %v", err)
		}
	}
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	for _, p := range DefaultPasses() {
		t.Run(p.Name, func(t *testing.T) {
			srcPath := filepath.Join(selfDir, p.SourceRel)
			raw, err := os.ReadFile(srcPath)
			if err != nil {
				t.Fatalf("read %s: %v", srcPath, err)
			}
			// Canonical Format() idempotence + digest invariance on every self-hosted pass.
			fmt1, fdiags1 := frontend.Format(raw)
			if fdiags1.HasErrors() {
				t.Fatalf("Format(%s) pass 1 failed:\n%s", p.Name, fdiags1.Error())
			}
			fmt2, fdiags2 := frontend.Format(fmt1)
			if fdiags2.HasErrors() {
				t.Fatalf("Format(%s) pass 2 failed:\n%s", p.Name, fdiags2.Error())
			}
			if !bytes.Equal(fmt1, fmt2) {
				t.Fatalf("Format(%s) not idempotent", p.Name)
			}

			cres, out, err := SeedCompilePass(srcPath, p.GoPackage)
			if err != nil {
				t.Fatalf("SeedCompilePass(%s) failed: %v", p.Name, err)
			}
			cresFmt, diagsFmt := frontend.Compile(p.Name+".fmt.fari", fmt1)
			if diagsFmt.HasErrors() {
				t.Fatalf("Compile(Format(%s)) failed:\n%s", p.Name, diagsFmt.Error())
			}
			if cresFmt.Verify.InterfaceDigest != cres.Verify.InterfaceDigest || cresFmt.Verify.PlanDigest != cres.Verify.PlanDigest {
				t.Fatalf("Format(%s) altered digests: orig=(%s,%s) fmt=(%s,%s)",
					p.Name, cres.Verify.InterfaceDigest, cres.Verify.PlanDigest,
					cresFmt.Verify.InterfaceDigest, cresFmt.Verify.PlanDigest)
			}

			genPath := filepath.Join(selfDir, p.GenRel)
			disk, err := os.ReadFile(genPath)
			if err != nil {
				t.Fatalf("read checked-in %s: %v", genPath, err)
			}
			if !bytes.Equal(disk, out.Code) {
				t.Fatalf("%s differs from freshly emitted Go (run with FARI_SELFHOST_UPDATE_GEN=1)", p.GenRel)
			}
		})
	}
}

func TestThreeStageByteForByteBootstrap(t *testing.T) {
	wireDir := wireRootDir(t)
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")

	rep, err := RunBootstrap(BootstrapOptions{
		WireDir:     wireDir,
		KeepWorkDir: true,
	})
	if err != nil {
		t.Fatalf("RunBootstrap failed: %v", err)
	}
	defer os.RemoveAll(rep.WorkDir)

	if !rep.Stage2Eq3 || len(rep.Mismatches) > 0 {
		t.Fatalf("Stage 2 != Stage 3 bootstrap reproducibility failure:\n%s", strings.Join(rep.Mismatches, "\n"))
	}

	for _, p := range DefaultPasses() {
		a1 := rep.Stage1.Passes[p.Name]
		a2 := rep.Stage2.Passes[p.Name]
		a3 := rep.Stage3.Passes[p.Name]

		if a2.GoSHA256 == "" || a2.GoSHA256 != a3.GoSHA256 || !bytes.Equal(a2.GoCode, a3.GoCode) {
			t.Fatalf("pass %s Go artifact mismatch between stage 2 (%s) and stage 3 (%s)", p.Name, a2.GoSHA256, a3.GoSHA256)
		}
		if a2.InterfaceSHA256 == "" || a2.InterfaceSHA256 != a3.InterfaceSHA256 || !bytes.Equal(a2.InterfaceJSON, a3.InterfaceJSON) {
			t.Fatalf("pass %s interface JSON mismatch between stage 2 (%s) and stage 3 (%s)", p.Name, a2.InterfaceSHA256, a3.InterfaceSHA256)
		}
		// Stage 1 -> Stage 2 -> Stage 3 convergence and parity with checked-in gen/.
		if a1.GoSHA256 != a2.GoSHA256 || a1.InterfaceSHA256 != a2.InterfaceSHA256 {
			t.Fatalf("pass %s drifted between stage 1 and stage 2: go=(%s,%s) iface=(%s,%s)",
				p.Name, a1.GoSHA256, a2.GoSHA256, a1.InterfaceSHA256, a2.InterfaceSHA256)
		}
		checkedIn, err := os.ReadFile(filepath.Join(selfDir, p.GenRel))
		if err != nil {
			t.Fatalf("read checked-in %s: %v", p.GenRel, err)
		}
		if !bytes.Equal(checkedIn, a3.GoCode) {
			t.Fatalf("pass %s stage-3 Go differs from checked-in %s", p.Name, p.GenRel)
		}

		// Validate fari.application/1 interface JSON artifact schema & selfhost audit metrics.
		var iface InterfaceArtifact
		if err := json.Unmarshal(a3.InterfaceJSON, &iface); err != nil {
			t.Fatalf("pass %s invalid interface JSON: %v", p.Name, err)
		}
		if iface.ABI != ir.ABI || iface.Edition != ir.Edition || iface.Module != p.Name || iface.GoPackage != p.GoPackage {
			t.Fatalf("pass %s unexpected interface header: %+v", p.Name, iface)
		}
		if iface.SourceDigest == "" || iface.CanonicalSourceDigest == "" || iface.InterfaceDigest == "" || iface.PlanDigest == "" {
			t.Fatalf("pass %s missing digest fields in interface JSON: %+v", p.Name, iface)
		}
		if !iface.SelfHostAudit.PlanValid || iface.SelfHostAudit.PlanReachableNodes <= 1 || iface.SelfHostAudit.LexTokensScanned == 0 || iface.SelfHostAudit.AstNodesVerified == 0 || iface.SelfHostAudit.OptPlanChecksum == 0 {
			t.Fatalf("pass %s incomplete SelfHostAudit telemetry: %+v", p.Name, iface.SelfHostAudit)
		}
		t.Logf("stage2==stage3 pass=%-18s go_sha256=%s iface_sha256=%s opt_csum=%d",
			p.Name, a3.GoSHA256[:16], a3.InterfaceSHA256[:16], iface.SelfHostAudit.OptPlanChecksum)
	}

	// Verify LOC tracking: authored .fari passes are a genuine majority of maintained selfhost compiler source.
	t.Logf("LOC report: authored_fari=%d authored_go_seed=%d fari_share=%.1f%% generated_go=%d tests_go=%d per_pass=%v",
		rep.LOC.AuthoredFariLOC, rep.LOC.AuthoredGoSeedLOC, rep.LOC.FariSharePercent,
		rep.LOC.GeneratedGoLOC, rep.LOC.TestGoLOC, rep.LOC.PerPassFariLOC)
	if rep.LOC.AuthoredFariLOC <= rep.LOC.AuthoredGoSeedLOC {
		t.Fatalf("expected authored .fari LOC (%d) > maintained Go seed LOC (%d)", rep.LOC.AuthoredFariLOC, rep.LOC.AuthoredGoSeedLOC)
	}

	// Compile an independent P1.1 64-sample health-fold fixture with the Stage-3 binary and run its generated Go offline!
	healthSrc := `fari 5
export application health_stage3_oracle

export choice Sample
    Healthy
    Fault
end

export decision consecutive_healthy(samples: Seq<Sample, 0, 64>) -> UInt8
    fold samples init 0 max_steps 64 |acc, s|
        match s
            Healthy -> if acc + 1 >= 3 then fold_break(3) else fold_continue(acc + 1) end
            Fault -> fold_continue(0)
        end
    end
end
`
	fixtureDir := t.TempDir()
	healthPath := filepath.Join(fixtureDir, "health.fari")
	if err := os.WriteFile(healthPath, []byte(healthSrc), 0o600); err != nil {
		t.Fatalf("write health fixture: %v", err)
	}
	art, _, err := CompileWithBinary(rep.Stage3Binary, healthPath, "healthstage3", filepath.Join(fixtureDir, "out"), nil)
	if err != nil {
		t.Fatalf("Stage 3 failed to compile independent health fixture: %v", err)
	}
	// Run Stage-3-emitted Go in a fresh offline module to confirm exact runtime semantics.
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/stage3health\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	pkgDir := filepath.Join(modDir, "healthstage3")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir pkgDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "health.go"), art.GoCode, 0o600); err != nil {
		t.Fatalf("write health.go: %v", err)
	}
	driver := `package healthstage3
import "testing"
func TestStage3HealthOracle(t *testing.T) {
	if got := ConsecutiveHealthy([]Sample{}); got != 0 { t.Fatalf("empty=%d", got) }
	if got := ConsecutiveHealthy([]Sample{Sample_Healthy(), Sample_Fault(), Sample_Healthy(), Sample_Healthy()}); got != 2 { t.Fatalf("[H,F,H,H]=%d", got) }
	if got := ConsecutiveHealthy([]Sample{Sample_Healthy(), Sample_Healthy(), Sample_Healthy(), Sample_Fault()}); got != 3 { t.Fatalf("[H,H,H,F]=%d", got) }
	over := make([]Sample, 65)
	for i := range over { over[i] = Sample_Healthy() }
	if _, err := TryConsecutiveHealthy(over); err == nil { t.Fatal("expected error for 65 samples") }
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "health_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatalf("write driver test: %v", err)
	}
	cmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	cmd.Dir = modDir
	cmd.Env = offlineEnv(nil)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Stage-3 generated health package failed offline test: %v\n%s", err, string(out))
	}
}

func TestIndependentPositiveAndNegativeOracles(t *testing.T) {
	wireDir := wireRootDir(t)
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")

	// 1. Pass 1: lexertables positive & negative oracles.
	t.Run("pass1_lexer_tables", func(t *testing.T) {
		if lexertables.LookupKeyword("application").Tag != lexertables.KeywordClass_KwHeader().Tag {
			t.Fatal("expected KwHeader for application")
		}
		if lexertables.LookupKeyword("quorum").Tag != lexertables.KeywordClass_KwConcurrency().Tag {
			t.Fatal("expected KwConcurrency for quorum")
		}
		if lexertables.LookupKeyword("custom_ident").Tag != lexertables.KeywordClass_KwNone().Tag {
			t.Fatal("expected KwNone for custom_ident")
		}
		if !lexertables.IsReservedGoIdent("select") || lexertables.IsReservedGoIdent("consecutive_healthy") {
			t.Fatal("unexpected IsReservedGoIdent behavior")
		}
		okScan := lexertables.ScanTokens([]byte("fari 5\nexport application demo\n"))
		if okScan.ErrorCount != 0 || okScan.LineCount != 3 || okScan.TokenCount < 5 {
			t.Fatalf("unexpected positive scan: %+v", okScan)
		}
		badStr := lexertables.ScanTokens([]byte("let s = \"unterminated\n"))
		if badStr.ErrorCount == 0 {
			t.Fatalf("expected lex error for unterminated string, got %+v", badStr)
		}
		badChar := lexertables.ScanTokens([]byte("let x = $\n"))
		if badChar.ErrorCount == 0 {
			t.Fatalf("expected lex error for invalid '$', got %+v", badChar)
		}
		// Chunked scan crossing a 64-byte boundary mid-string with escaped quotes must succeed cleanly.
		longStr := []byte("fari 5\nexport application s\n# pad_padding_padding_pad\nlet msg = \"hello \\\"split_across_64_byte_boundary\\\" world\"\n")
		st := lexertables.LexState_StReady()
		var chunkErrs uint64
		for off := 0; off < len(longStr); off += 64 {
			end := off + 64
			if end > len(longStr) {
				end = len(longStr)
			}
			ch := lexertables.ScanChunk(st, longStr[off:end])
			st = ch.State
			chunkErrs += ch.ErrorCount
		}
		if chunkErrs != 0 || lexertables.IsUnterminatedState(st) {
			t.Fatalf("chunked scan failed across 64-byte string boundary: errs=%d state=%s", chunkErrs, st.Tag)
		}
	})

	// 2. Pass 2: parsertables precedence + Arena AST builder oracles.
	t.Run("pass2_parser_tables_and_arena", func(t *testing.T) {
		if !parsertables.NeedsParens(parsertables.OpKind_OpUnary(), parsertables.OpKind_OpAdd(), false) {
			t.Fatal("expected -(a + b) to require parens")
		}
		if !parsertables.NeedsParens(parsertables.OpKind_OpCast(), parsertables.OpKind_OpAdd(), false) {
			t.Fatal("expected (a + b) as T to require parens")
		}
		if !parsertables.NeedsParens(parsertables.OpKind_OpSub(), parsertables.OpKind_OpAdd(), true) {
			t.Fatal("expected a - (b + c) to require parens")
		}
		if parsertables.NeedsParens(parsertables.OpKind_OpAdd(), parsertables.OpKind_OpMul(), true) {
			t.Fatal("expected a + b * c NOT to require parens")
		}
		if !parsertables.NeedsParens(parsertables.OpKind_OpPostfix(), parsertables.OpKind_OpCast(), false) {
			t.Fatal("expected (x as T).0 to require parens")
		}
		empty := parsertables.BuildAndMeasureAst([]int64{}, parsertables.OpKind_OpAdd())
		if !empty.Valid || empty.NodeCount != 0 {
			t.Fatalf("unexpected empty AST summary: %+v", empty)
		}
		chain := parsertables.BuildAndMeasureAst([]int64{1, 2, 3, 4, 5}, parsertables.OpKind_OpAdd())
		if !chain.Valid || chain.NodeCount != 9 || chain.OpCount != 4 || chain.LeafSum != 15 {
			t.Fatalf("unexpected 5-leaf arena AST summary: %+v", chain)
		}
	})

	// 3. Pass 3: typeeffectcheck symbol-table, linear, escape, bound, effect oracles.
	t.Run("pass3_type_effect_check", func(t *testing.T) {
		okSum := typeeffectcheck.CheckScopeOps(
			[]typeeffectcheck.EffKind{typeeffectcheck.EffKind_EffExternal()},
			[]typeeffectcheck.BindingOp{
				typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
				typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffExternal()),
				typeeffectcheck.BindingOp_UseSym("tk"),
			},
		)
		if okSum.Verdict.Tag != "CheckOk" || okSum.Errors != 0 || okSum.LinearRemaining != 0 {
			t.Fatalf("expected valid linear scope, got %+v", okSum)
		}
		// Double-use linear ticket -> CheckUseErr
		dbl := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_UseSym("tk"),
		})
		if dbl.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr on double-use ticket, got %+v", dbl)
		}
		// Unconsumed linear ticket -> CheckUseErr
		unspent := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
		})
		if unspent.Verdict.Tag != "CheckUseErr" || unspent.LinearRemaining != 1 {
			t.Fatalf("expected CheckUseErr + LinearRemaining=1, got %+v", unspent)
		}
		// HostHandle captured in closure -> CheckEscapeErr
		esc := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("h", typeeffectcheck.TypeTag_TyHostHandle(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("h", false),
		})
		if esc.Verdict.Tag != "CheckEscapeErr" {
			t.Fatalf("expected CheckEscapeErr on HostHandle capture, got %+v", esc)
		}
		// Linear capture in reusable closure -> CheckUseErr, in once closure -> CheckOk
		reus := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("tk", false),
		})
		if reus.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr for linear capture in reusable closure, got %+v", reus)
		}
		onceOk := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("tk", true),
		})
		if onceOk.Verdict.Tag != "CheckOk" {
			t.Fatalf("expected CheckOk for linear capture in once closure, got %+v", onceOk)
		}
		// Undeclared effect -> CheckEffectErr; zero-bound Seq -> CheckBoundErr
		effErr := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffStore()),
		})
		if effErr.Verdict.Tag != "CheckEffectErr" || effErr.MissingEffects != 1 {
			t.Fatalf("expected CheckEffectErr, got %+v", effErr)
		}
		bndErr := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("xs", typeeffectcheck.TypeTag_TySeq(), 0),
		})
		if bndErr.Verdict.Tag != "CheckBoundErr" {
			t.Fatalf("expected CheckBoundErr for unbounded Seq, got %+v", bndErr)
		}
		// Branching linear consumption: both arms consume -> CheckOk; asymmetric arm -> CheckUseErr.
		brOk := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_BranchBegin(),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_BranchNext(),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_BranchEnd(),
		})
		if brOk.Verdict.Tag != "CheckOk" || brOk.LinearRemaining != 0 {
			t.Fatalf("expected CheckOk for symmetric branch linear consumption, got %+v", brOk)
		}
		brBad := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_BranchBegin(),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_BranchNext(),
			typeeffectcheck.BindingOp_BranchEnd(),
		})
		if brBad.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr for asymmetric branch linear consumption, got %+v", brBad)
		}
		// Early return consuming linear binding before exiting, while fallthrough consumes later -> CheckOk.
		retOk := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_BranchBegin(),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_ReturnScope(),
			typeeffectcheck.BindingOp_BranchNext(),
			typeeffectcheck.BindingOp_BranchEnd(),
			typeeffectcheck.BindingOp_UseSym("tk"),
		})
		if retOk.Verdict.Tag != "CheckOk" || retOk.LinearRemaining != 0 {
			t.Fatalf("expected CheckOk for early-return linear consumption, got %+v", retOk)
		}
		retBad := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_BranchBegin(),
			typeeffectcheck.BindingOp_ReturnScope(),
			typeeffectcheck.BindingOp_BranchNext(),
			typeeffectcheck.BindingOp_BranchEnd(),
			typeeffectcheck.BindingOp_UseSym("tk"),
		})
		if retBad.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr for unconsumed linear on early return, got %+v", retBad)
		}
	})

	// 4. Pass 4: planverify loop bounds, budget, call-graph cycle, quorum, exhaustiveness oracles.
	t.Run("pass4_plan_verify", func(t *testing.T) {
		base := planverify.PlanSpec{
			MaxLoopLimit:           1024,
			TotalBudgetSteps:       2048,
			QuorumK:                2,
			QuorumN:                3,
			CheckpointSerializable: true,
			AllMatchesExhaustive:   true,
			NodeCount:              3,
			RootFn:                 1,
			Loops:                  []planverify.LoopRecord{{FnId: 1, MaxSteps: 64, HasEarlyExit: true}},
			Edges:                  []planverify.CallEdge{{Caller: 1, Callee: 2}, {Caller: 2, Callee: 3}},
		}
		okRep := planverify.VerifyPlan(base)
		if !okRep.Valid || okRep.FirstError.Tag != "PlanOk" || okRep.ReachableNodes != 3 || okRep.CycleDetected {
			t.Fatalf("expected valid plan, got %+v", okRep)
		}
		// Acyclic repeated-helper call graph (1->2 twice) must NOT false-positive as recursion.
		dupEdge := base
		dupEdge.NodeCount = 2
		dupEdge.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: false}, {Caller: 1, Callee: 2, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(dupEdge); !rep.Valid || rep.CycleDetected || rep.ReachableNodes != 2 {
			t.Fatalf("expected acyclic repeated-helper graph to pass, got %+v", rep)
		}
		// Acyclic diamond call graph (1->2, 1->3, 2->4, 3->4) must NOT false-positive as recursion.
		diamond := base
		diamond.NodeCount = 4
		diamond.Edges = []planverify.CallEdge{
			{Caller: 1, Callee: 2, HasMaxWork: false},
			{Caller: 1, Callee: 3, HasMaxWork: false},
			{Caller: 2, Callee: 4, HasMaxWork: false},
			{Caller: 3, Callee: 4, HasMaxWork: false},
		}
		if rep := planverify.VerifyPlan(diamond); !rep.Valid || rep.CycleDetected || rep.ReachableNodes != 4 {
			t.Fatalf("expected acyclic diamond graph to pass, got %+v", rep)
		}
		// Non-root cycle 2->3->2 with leaf root 1 MUST be detected!
		nonRootCyc := base
		nonRootCyc.NodeCount = 3
		nonRootCyc.RootFn = 1
		nonRootCyc.Edges = []planverify.CallEdge{
			{Caller: 2, Callee: 3, HasMaxWork: false},
			{Caller: 3, Callee: 2, HasMaxWork: false},
		}
		if rep := planverify.VerifyPlan(nonRootCyc); rep.Valid || rep.FirstError.Tag != "PlanUnboundedRecursion" || !rep.CycleDetected || rep.ReachableNodes != 3 {
			t.Fatalf("expected PlanUnboundedRecursion on non-root cycle 2->3->2 with leaf 1, got %+v", rep)
		}
		// Non-root self-loop 2->2 with leaf root 1 MUST be detected!
		selfLoop := base
		selfLoop.NodeCount = 2
		selfLoop.RootFn = 1
		selfLoop.Edges = []planverify.CallEdge{{Caller: 2, Callee: 2, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(selfLoop); rep.Valid || rep.FirstError.Tag != "PlanUnboundedRecursion" || !rep.CycleDetected {
			t.Fatalf("expected PlanUnboundedRecursion on non-root self-loop 2->2, got %+v", rep)
		}
		// Unbounded recursion cycle 1->2->1
		cycSpec := base
		cycSpec.NodeCount = 2
		cycSpec.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: false}, {Caller: 2, Callee: 1, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(cycSpec); rep.Valid || rep.FirstError.Tag != "PlanUnboundedRecursion" || !rep.CycleDetected {
			t.Fatalf("expected PlanUnboundedRecursion, got %+v", rep)
		}
		// Bounded recursion with HasMaxWork=true passes
		boundedCyc := base
		boundedCyc.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: true}, {Caller: 2, Callee: 1, HasMaxWork: true}}
		if rep := planverify.VerifyPlan(boundedCyc); !rep.Valid {
			t.Fatalf("expected bounded recursion to pass, got %+v", rep)
		}
		// Zero loop bound
		zeroLoop := base
		zeroLoop.Loops = []planverify.LoopRecord{{FnId: 1, MaxSteps: 0}}
		if rep := planverify.VerifyPlan(zeroLoop); rep.Valid || rep.FirstError.Tag != "PlanZeroBound" {
			t.Fatalf("expected PlanZeroBound, got %+v", rep)
		}
		// Invalid quorum K > N
		badQ := base
		badQ.QuorumK, badQ.QuorumN = 4, 3
		if rep := planverify.VerifyPlan(badQ); rep.Valid || rep.FirstError.Tag != "PlanInvalidQuorum" {
			t.Fatalf("expected PlanInvalidQuorum, got %+v", rep)
		}
		// Non-serializable checkpoint & non-exhaustive match
		badCk := base
		badCk.CheckpointSerializable = false
		if rep := planverify.VerifyPlan(badCk); rep.Valid || rep.FirstError.Tag != "PlanNonSerializableCheckpoint" {
			t.Fatalf("expected PlanNonSerializableCheckpoint, got %+v", rep)
		}
		badMatch := base
		badMatch.AllMatchesExhaustive = false
		if rep := planverify.VerifyPlan(badMatch); rep.Valid || rep.FirstError.Tag != "PlanMissingExhaustiveMatch" {
			t.Fatalf("expected PlanMissingExhaustiveMatch, got %+v", rep)
		}
	})

	// 5. Pass 5: loweropt constant folding, overflow guard, dead-code elimination, PQueue scheduling oracles.
	t.Run("pass5_lower_opt", func(t *testing.T) {
		fAdd := loweropt.FoldConstInst(loweropt.IrInst{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 17, Rhs: 25, Live: true, Cost: 4})
		if fAdd.Op.Tag != "IrConst" || fAdd.Lhs != 42 || fAdd.Cost != 1 {
			t.Fatalf("expected folded IrConst(42), got %+v", fAdd)
		}
		// Overflow-guarded large operands stay unfolded.
		big := loweropt.FoldConstInst(loweropt.IrInst{Id: 2, Op: loweropt.IrOpKind_IrAdd(), Lhs: 2000000000, Rhs: 2000000000, Live: true, Cost: 4})
		if big.Op.Tag != "IrAdd" {
			t.Fatalf("expected huge add to remain unfolded, got %+v", big)
		}
		stream := []loweropt.IrInst{
			{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 10, Rhs: 5, Live: true, Cost: 3},
			{Id: 2, Op: loweropt.IrOpKind_IrDead(), Lhs: 99, Rhs: 0, Live: true, Cost: 2},
			{Id: 3, Op: loweropt.IrOpKind_IrMul(), Lhs: 3, Rhs: 4, Live: true, Cost: 5},
			{Id: 4, Op: loweropt.IrOpKind_IrConst(), Lhs: 7, Rhs: 0, Live: false, Cost: 1},
		}
		st := loweropt.ScheduleAndOptimize(stream)
		if st.InputInsts != 4 || st.FoldedConsts != 2 || st.DeadEliminated != 2 || st.OutputInsts != 2 || st.TotalCost != 2 || st.PlanChecksum == 0 {
			t.Fatalf("unexpected OptPassStats: %+v", st)
		}
		// math.MinInt64 operand must NOT trap on unsigned magnitude conversion.
		minSt := loweropt.ScheduleAndOptimize([]loweropt.IrInst{
			{Id: 1, Op: loweropt.IrOpKind_IrConst(), Lhs: math.MinInt64, Rhs: 0, Live: true, Cost: 1},
		})
		if minSt.OutputInsts != 1 || minSt.PlanChecksum == 0 {
			t.Fatalf("unexpected MinInt64 OptPassStats: %+v", minSt)
		}
	})

	// 6. Cross-check generated Go against independent `eval` reference evaluator (zero shared codegen!).
	t.Run("reference_eval_parity", func(t *testing.T) {
		cresParser, _, err := SeedCompilePass(filepath.Join(selfDir, "passes/parser_tables.fari"), "parsertables")
		if err != nil {
			t.Fatalf("SeedCompilePass(parser_tables): %v", err)
		}
		evRes, err := eval.EvalFunc(cresParser.Program, "needs_parens", []eval.Value{
			eval.ChoiceVal("OpKind", "OpUnary", 21),
			eval.ChoiceVal("OpKind", "OpAdd", 15),
			eval.BoolVal(false),
		}, nil)
		if err != nil {
			t.Fatalf("eval.EvalFunc(needs_parens) failed: %v", err)
		}
		goRes := parsertables.NeedsParens(parsertables.OpKind_OpUnary(), parsertables.OpKind_OpAdd(), false)
		if evRes.Value.BoolVal != goRes || !goRes {
			t.Fatalf("eval vs generated Go mismatch on needs_parens: eval=%v go=%v", evRes.Value.BoolVal, goRes)
		}

		cresPlan, _, err := SeedCompilePass(filepath.Join(selfDir, "passes/plan_verify.fari"), "planverify")
		if err != nil {
			t.Fatalf("SeedCompilePass(plan_verify): %v", err)
		}
		qEv, err := eval.EvalFunc(cresPlan.Program, "verify_quorum_bounds", []eval.Value{
			eval.UInt64Val(4), eval.UInt64Val(3),
		}, nil)
		if err != nil {
			t.Fatalf("eval.EvalFunc(verify_quorum_bounds) failed: %v", err)
		}
		qGo := planverify.VerifyQuorumBounds(4, 3)
		if qEv.Value.Variant != qGo.Tag || qGo.Tag != "PlanInvalidQuorum" {
			t.Fatalf("eval vs generated Go mismatch on verify_quorum_bounds: eval=%q go=%q", qEv.Value.Variant, qGo.Tag)
		}
	})

	// 7. Full compiled selfhostc binary positive & negative compiler cases.
	t.Run("binary_positive_edge_cases", func(t *testing.T) {
		tmp := t.TempDir()
		binPath := filepath.Join(tmp, "selfhostc_pos")
		if err := buildCompilerBinary(wireDir, binPath, "", offlineEnv(nil)); err != nil {
			t.Fatalf("build selfhostc: %v", err)
		}
		posFixtures := []struct {
			name string
			src  string
		}{
			{
				name: "acyclic_repeated_helper_and_diamond",
				src: `fari 5
export application diamond_ok

export fn entry(x: Int64) -> Int64
    let r: Int64 = helper(x) + helper(x + 1)
    r + left(x) + right(x)
end

pure fn helper(n: Int64) -> Int64
    n * 2
end

pure fn left(n: Int64) -> Int64
    leaf(n + 1)
end

pure fn right(n: Int64) -> Int64
    leaf(n + 2)
end

pure fn leaf(n: Int64) -> Int64
    n + 3
end
`,
			},
			{
				name: "consumed_linear_ticket_and_once_closure_params",
				src: `fari 5
export application linear_ok

effect ping
    kind external
    request Int64
    result Int64
    capability "ping"
    max_calls 4
    max_request_bytes 64
    max_result_bytes 64
    deadline 1000 ms
    delivery at_least_once_idempotent
    idempotent true
end

export fn drop_ticket(tk: Ticket<ping, Int64>) -> Unit requires {await}
    cancel(tk)
end

export fn branch_ticket(flag: Bool, tk: Ticket<ping, Int64>) -> Unit requires {await}
    if flag then
        cancel(tk)
    else
        cancel(tk)
    end
end

export fn run_once_closure(f: Once(Int64) -> Int64, x: Int64) -> Int64
    f(x)
end

export fn capture_ticket_in_once_closure(tk: Ticket<ping, Int64>) -> Unit requires {await}
    let closer = once fn() -> Unit requires {await} do
        cancel(tk)
    end
    closer()
end
`,
			},
			{
				name: "string_crossing_64_byte_boundary_with_escapes",
				src:  "fari 5\nexport application s\nexport fn g() -> Utf8<0, 64>\n    \"hello \\\"split_at_byte_64\\\" world\"\nend\n",
			},
		}
		for _, pf := range posFixtures {
			t.Run(pf.name, func(t *testing.T) {
				if pf.name == "string_crossing_64_byte_boundary_with_escapes" {
					firstQ := strings.IndexByte(pf.src, '"')
					lastQ := strings.LastIndexByte(pf.src, '"')
					if firstQ < 0 || firstQ >= 64 || lastQ <= 64 {
						t.Fatalf("fixture must straddle byte 64 inside string literal: firstQ=%d lastQ=%d", firstQ, lastQ)
					}
				}
				p := filepath.Join(tmp, pf.name+".fari")
				if err := os.WriteFile(p, []byte(pf.src), 0o600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				art, _, err := CompileWithBinary(binPath, p, pf.name, filepath.Join(tmp, pf.name+"_out"), nil)
				if err != nil {
					t.Fatalf("expected selfhostc to accept valid fixture %s, got error: %v", pf.name, err)
				}
				if len(art.GoCode) == 0 || len(art.InterfaceJSON) == 0 {
					t.Fatalf("expected non-empty artifacts for %s", pf.name)
				}
			})
		}
	})

	t.Run("binary_rejects_invalid_fari_sources", func(t *testing.T) {
		tmp := t.TempDir()
		binPath := filepath.Join(tmp, "selfhostc_oracle")
		if err := buildCompilerBinary(wireDir, binPath, "", offlineEnv(nil)); err != nil {
			t.Fatalf("build selfhostc: %v", err)
		}
		negFixtures := []struct {
			name string
			src  string
		}{
			{
				name: "unbounded_seq",
				src:  "fari 5\nexport application bad_seq\nexport fn f(xs: Seq<Int64, 0>) -> UInt64\n    xs.len()\nend\n",
			},
			{
				name: "non_exhaustive_match",
				src:  "fari 5\nexport application bad_match\nchoice S\n    A\n    B\nend\nexport fn f(x: S) -> Int64\n    match x\n        A -> 1\n    end\nend\n",
			},
			{
				name: "go_reserved_ident",
				src:  "fari 5\nexport application bad_ident\nexport fn select() -> Int64\n    1\nend\n",
			},
			{
				name: "escaping_host_handle",
				src:  "fari 5\nexport application bad_escape\nexport fn f(h: HostHandle<fd>) -> Int64\n    let cl = fn(x: Int64) -> Int64 do\n        let _ = h\n        x\n    end\n    cl(1)\nend\n",
			},
			{
				name: "non_root_unbounded_cycle",
				src:  "fari 5\nexport application bad_nonroot_cyc\nexport fn leaf(x: Int64) -> Int64\n    x + 1\nend\nfn ping_a(n: Int64) -> Int64\n    ping_b(n)\nend\nfn ping_b(n: Int64) -> Int64\n    ping_a(n)\nend\n",
			},
		}
		for _, nf := range negFixtures {
			t.Run(nf.name, func(t *testing.T) {
				p := filepath.Join(tmp, nf.name+".fari")
				if err := os.WriteFile(p, []byte(nf.src), 0o600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				if _, _, err := CompileWithBinary(binPath, p, nf.name, filepath.Join(tmp, nf.name+"_out"), nil); err == nil {
					t.Fatalf("expected selfhostc to reject %s, but it succeeded", nf.name)
				}
			})
		}
	})
}

func compileMutatedFariToGo(t *testing.T, origPath, goPkg, oldSub, newSub string) []byte {
	t.Helper()
	raw, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatalf("read %s: %v", origPath, err)
	}
	if !strings.Contains(string(raw), oldSub) {
		t.Fatalf("mutation target %q not found in %s", oldSub, origPath)
	}
	mutated := strings.Replace(string(raw), oldSub, newSub, 1)
	cres, diags := frontend.Compile("mutated_"+filepath.Base(origPath), []byte(mutated))
	if diags.HasErrors() || cres == nil || cres.Program == nil {
		t.Fatalf("mutated .fari failed to compile (mutation must remain syntactically/type valid!):\n%s", diags.Error())
	}
	out, err := emitgo.Emit(cres.Program, emitgo.Options{Package: goPkg, Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo mutated pass failed: %v", err)
	}
	return out.Code
}

func TestDeliberatelyMutatedCompilerOracles(t *testing.T) {
	wireDir := wireRootDir(t)
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")

	// Build baseline clean selfhostc binary to establish golden oracle probe outputs.
	baseDir := t.TempDir()
	cleanBin := filepath.Join(baseDir, "clean_selfhostc")
	if err := buildCompilerBinary(wireDir, cleanBin, "", offlineEnv(nil)); err != nil {
		t.Fatalf("build clean selfhostc: %v", err)
	}

	// Mutation 1: break parser_tables.fari precedence rule (`OpUnary -> false`) and verify oracle catches it!
	t.Run("detects_mutated_parser_precedence", func(t *testing.T) {
		var clean map[string]bool
		runProbeJSON(t, cleanBin, "parens", &clean)
		if !clean["unary_add"] {
			t.Fatalf("clean oracle failed baseline: %+v", clean)
		}
		mutGo := compileMutatedFariToGo(t,
			filepath.Join(selfDir, "passes/parser_tables.fari"), "parsertables",
			"OpUnary -> cp < 11", "OpUnary -> false",
		)
		mutBin, err := BuildMutatedCompiler(wireDir, t.TempDir(), map[string][]byte{
			"gen/parsertables/pass_gen.go": mutGo,
		})
		if err != nil {
			t.Fatalf("BuildMutatedCompiler failed: %v", err)
		}
		var mut map[string]bool
		runProbeJSON(t, mutBin, "parens", &mut)
		if mut["unary_add"] {
			t.Fatalf("mutation failed to alter behavior: %+v", mut)
		}
		if mut["unary_add"] == clean["unary_add"] {
			t.Fatal("independent oracle failed to distinguish mutated parser precedence")
		}
	})

	// Mutation 2: suppress CheckEscapeErr on HostHandle capture in type_effect_check.fari.
	t.Run("detects_mutated_host_handle_escape_bypass", func(t *testing.T) {
		var clean typeeffectcheck.TypeCheckSummary
		runProbeJSON(t, cleanBin, "escape", &clean)
		if clean.Verdict.Tag != "CheckEscapeErr" {
			t.Fatalf("clean oracle expected CheckEscapeErr, got %+v", clean)
		}
		mutGo := compileMutatedFariToGo(t,
			filepath.Join(selfDir, "passes/type_effect_check.fari"), "typeeffectcheck",
			"verdict: first_err(acc.verdict, CheckEscapeErr)",
			"verdict: first_err(acc.verdict, CheckOk)",
		)
		mutBin, err := BuildMutatedCompiler(wireDir, t.TempDir(), map[string][]byte{
			"gen/typeeffectcheck/pass_gen.go": mutGo,
		})
		if err != nil {
			t.Fatalf("BuildMutatedCompiler failed: %v", err)
		}
		var mut typeeffectcheck.TypeCheckSummary
		runProbeJSON(t, mutBin, "escape", &mut)
		if mut.Verdict.Tag == "CheckEscapeErr" {
			t.Fatalf("mutation did not bypass CheckEscapeErr: %+v", mut)
		}
	})

	// Mutation 3: disable unbounded recursion cycle detection in plan_verify.fari.
	t.Run("detects_mutated_plan_cycle_bypass", func(t *testing.T) {
		var clean planverify.PlanVerifyReport
		runProbeJSON(t, cleanBin, "cycle", &clean)
		if clean.Valid || clean.FirstError.Tag != "PlanUnboundedRecursion" {
			t.Fatalf("clean oracle expected PlanUnboundedRecursion, got %+v", clean)
		}
		mutGo := compileMutatedFariToGo(t,
			filepath.Join(selfDir, "passes/plan_verify.fari"), "planverify",
			"if cg.cycle_detected then pick_plan_err(e1, PlanUnboundedRecursion) else e1 end",
			"e1",
		)
		mutBin, err := BuildMutatedCompiler(wireDir, t.TempDir(), map[string][]byte{
			"gen/planverify/pass_gen.go": mutGo,
		})
		if err != nil {
			t.Fatalf("BuildMutatedCompiler failed: %v", err)
		}
		var mut planverify.PlanVerifyReport
		runProbeJSON(t, mutBin, "cycle", &mut)
		if !mut.Valid {
			t.Fatalf("expected mutated cycle-bypass compiler to wrongly accept cycle, got %+v", mut)
		}
	})

	// Mutation 4: silently corrupt constant-folding arithmetic (`lhs + rhs` -> `lhs - rhs`) in lower_opt.fari.
	// Proves a "consistently wrong" compiler that still compiles cleanly is caught by both
	// the independent arithmetic oracle AND interface artifact checksum comparison.
	t.Run("detects_consistently_wrong_constant_folder", func(t *testing.T) {
		type foldProbe struct {
			FoldedOp       string `json:"folded_op"`
			FoldedLhs      int64  `json:"folded_lhs"`
			FoldedConsts   uint64 `json:"folded_consts"`
			DeadEliminated uint64 `json:"dead_eliminated"`
			OutputInsts    uint64 `json:"output_insts"`
			PlanChecksum   uint64 `json:"plan_checksum"`
		}
		var clean foldProbe
		runProbeJSON(t, cleanBin, "fold", &clean)
		if clean.FoldedOp != "IrConst" || clean.FoldedLhs != 42 {
			t.Fatalf("clean fold oracle expected IrConst(42), got %+v", clean)
		}

		mutGo := compileMutatedFariToGo(t,
			filepath.Join(selfDir, "passes/lower_opt.fari"), "loweropt",
			"IrInst { ..inst, op: IrConst, lhs: inst.lhs + inst.rhs, rhs: 0, cost: 1 }",
			"IrInst { ..inst, op: IrConst, lhs: inst.lhs - inst.rhs, rhs: 0, cost: 1 }",
		)
		mutWork := t.TempDir()
		mutBin, err := BuildMutatedCompiler(wireDir, mutWork, map[string][]byte{
			"gen/loweropt/pass_gen.go": mutGo,
		})
		if err != nil {
			t.Fatalf("BuildMutatedCompiler failed: %v", err)
		}

		// Independent probe catches silent wrong arithmetic (17 - 25 = -8 != 42).
		var mut foldProbe
		runProbeJSON(t, mutBin, "fold", &mut)
		if mut.FoldedLhs != -8 || mut.FoldedLhs == clean.FoldedLhs {
			t.Fatalf("expected mutated constant folder to yield -8 (vs clean 42), got %+v", mut)
		}

		// Even when the mutated compiler compiles a valid .fari program cleanly without error,
		// its emitted interface.json diverges from the verified clean oracle because the
		// corrupted IrAdd constant fold (17 - 25 vs 17 + 25) changes opt_plan_checksum!
		constAddSrc := "fari 5\nexport application fold_probe_app\nexport decision folded_sum() -> Int64\n    17 + 25\nend\n"
		srcPath := filepath.Join(mutWork, "fold_probe.fari")
		if err := os.WriteFile(srcPath, []byte(constAddSrc), 0o600); err != nil {
			t.Fatalf("write fold_probe.fari: %v", err)
		}
		cleanArt, _, err := CompileWithBinary(cleanBin, srcPath, "foldprobe", filepath.Join(mutWork, "clean_out"), nil)
		if err != nil {
			t.Fatalf("clean compile failed: %v", err)
		}
		mutArt, _, err := CompileWithBinary(mutBin, srcPath, "foldprobe", filepath.Join(mutWork, "mut_out"), nil)
		if err != nil {
			t.Fatalf("expected consistently-wrong mutated compiler to still compile cleanly, got: %v", err)
		}
		if cleanArt.InterfaceSHA256 == mutArt.InterfaceSHA256 {
			t.Fatalf("expected mutated loweropt checksum to change interface JSON digest, but both matched %s", cleanArt.InterfaceSHA256)
		}
	})
}
