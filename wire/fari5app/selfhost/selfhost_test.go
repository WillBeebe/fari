package selfhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

func extractGoStringConst(t *testing.T, src []byte, constName string) string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "generated.go", src, 0)
	if err != nil {
		t.Fatalf("parse Go source for const %s: %v", constName, err)
	}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != constName {
					continue
				}
				if i >= len(vs.Values) {
					t.Fatalf("const %s has no explicit value", constName)
				}
				bl, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || bl.Kind != token.STRING {
					t.Fatalf("const %s is not a string literal: %T", constName, vs.Values[i])
				}
				val, err := strconv.Unquote(bl.Value)
				if err != nil {
					t.Fatalf("unquote const %s (%s): %v", constName, bl.Value, err)
				}
				return val
			}
		}
	}
	t.Fatalf("const %s not found in Go source", constName)
	return ""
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
		if _, err := WriteBootstrapGeneratedPasses(wireDir); err != nil {
			t.Fatalf("WriteBootstrapGeneratedPasses failed: %v", err)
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
			if got := extractGoStringConst(t, out.Code, "FariSelfHostAuditDigest"); got != ProvenanceSeed {
				t.Fatalf("SeedCompilePass(%s) FariSelfHostAuditDigest=%q, want %q", p.Name, got, ProvenanceSeed)
			}
			if got := extractGoStringConst(t, out.Code, "FariSelfHostCompilerDigest"); got != ProvenanceSeed {
				t.Fatalf("SeedCompilePass(%s) FariSelfHostCompilerDigest=%q, want %q", p.Name, got, ProvenanceSeed)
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
			diskAudit := extractGoStringConst(t, disk, "FariSelfHostAuditDigest")
			diskComp := extractGoStringConst(t, disk, "FariSelfHostCompilerDigest")
			if diskAudit == "" || diskAudit == ProvenanceSeed {
				t.Fatalf("checked-in %s has invalid/seed FariSelfHostAuditDigest=%q (run with FARI_SELFHOST_UPDATE_GEN=1)", p.GenRel, diskAudit)
			}
			if diskComp == "" || diskComp == ProvenanceSeed {
				t.Fatalf("checked-in %s has invalid/seed FariSelfHostCompilerDigest=%q (run with FARI_SELFHOST_UPDATE_GEN=1)", p.GenRel, diskComp)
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

	// Verify genuine Seed -> Stage 1 -> Stage 2 -> Stage 3 provenance chain:
	// 1. Stage 1 linked the Go-seed overlay ("seed"), NOT checked-in gen/ on disk.
	for _, lp := range rep.Stage1.Provenance.Passes {
		if lp.AuditDigest != ProvenanceSeed || lp.CompilerDigest != ProvenanceSeed {
			t.Fatalf("Stage 1 linked non-seed pass %s: %+v", lp.Module, lp)
		}
	}
	// 2. Stage 2 linked Stage 1's self-hosted outputs (non-seed audit digests, exact Stage 1 CompilerDigest).
	for _, lp := range rep.Stage2.Provenance.Passes {
		if lp.AuditDigest == "" || lp.AuditDigest == ProvenanceSeed {
			t.Fatalf("Stage 2 linked seed pass %s instead of Stage 1 output: %+v", lp.Module, lp)
		}
		if lp.CompilerDigest != rep.Stage1.Provenance.CompilerDigest {
			t.Fatalf("Stage 2 linked pass %s with compiler_digest=%q, want Stage 1=%q",
				lp.Module, lp.CompilerDigest, rep.Stage1.Provenance.CompilerDigest)
		}
	}
	if rep.Stage1.Provenance.CompilerDigest == rep.Stage2.Provenance.CompilerDigest {
		t.Fatalf("expected Stage 2 CompilerDigest to differ from Stage 1 (seed -> stage1 transition), both=%s",
			rep.Stage1.Provenance.CompilerDigest)
	}
	// 3. Stage 3 linked Stage 2's outputs (exact Stage 2 CompilerDigest) and converged.
	for _, lp := range rep.Stage3.Provenance.Passes {
		if lp.CompilerDigest != rep.Stage2.Provenance.CompilerDigest {
			t.Fatalf("Stage 3 linked pass %s with compiler_digest=%q, want Stage 2=%q",
				lp.Module, lp.CompilerDigest, rep.Stage2.Provenance.CompilerDigest)
		}
	}
	if rep.Stage2.Provenance.CompilerDigest != rep.Stage3.Provenance.CompilerDigest {
		t.Fatalf("Stage 2 CompilerDigest (%s) != Stage 3 (%s)",
			rep.Stage2.Provenance.CompilerDigest, rep.Stage3.Provenance.CompilerDigest)
	}

	seenOptChecksums := make(map[uint64]string)
	for _, p := range DefaultPasses() {
		a0 := rep.Seed.Passes[p.Name]
		a1 := rep.Stage1.Passes[p.Name]
		a2 := rep.Stage2.Passes[p.Name]
		a3 := rep.Stage3.Passes[p.Name]

		// Verify overlay input linkage across every stage boundary.
		if rep.Stage1.InputOverlayDigests[p.Name] != a0.GoSHA256 {
			t.Fatalf("pass %s Stage 1 input overlay (%s) != Seed output (%s)", p.Name, rep.Stage1.InputOverlayDigests[p.Name], a0.GoSHA256)
		}
		if rep.Stage2.InputOverlayDigests[p.Name] != a1.GoSHA256 {
			t.Fatalf("pass %s Stage 2 input overlay (%s) != Stage 1 output (%s)", p.Name, rep.Stage2.InputOverlayDigests[p.Name], a1.GoSHA256)
		}
		if rep.Stage3.InputOverlayDigests[p.Name] != a2.GoSHA256 {
			t.Fatalf("pass %s Stage 3 input overlay (%s) != Stage 2 output (%s)", p.Name, rep.Stage3.InputOverlayDigests[p.Name], a2.GoSHA256)
		}

		// Stage 1 genuinely transitions from Seed, Stage 2 genuinely transitions from Stage 1,
		// and Stage 2 == Stage 3 converges byte-for-byte.
		if a0.GoSHA256 == a1.GoSHA256 {
			t.Fatalf("pass %s Stage 1 output unexpectedly equals raw Go seed (%s)", p.Name, a1.GoSHA256)
		}
		if a1.GoSHA256 == a2.GoSHA256 {
			t.Fatalf("pass %s Stage 2 output unexpectedly equals Stage 1 (%s); Stage-1 provenance missing", p.Name, a2.GoSHA256)
		}
		if a2.GoSHA256 == "" || a2.GoSHA256 != a3.GoSHA256 || !bytes.Equal(a2.GoCode, a3.GoCode) {
			t.Fatalf("pass %s Go artifact mismatch between stage 2 (%s) and stage 3 (%s)", p.Name, a2.GoSHA256, a3.GoSHA256)
		}
		if a2.InterfaceSHA256 == "" || a2.InterfaceSHA256 != a3.InterfaceSHA256 || !bytes.Equal(a2.InterfaceJSON, a3.InterfaceJSON) {
			t.Fatalf("pass %s interface JSON mismatch between stage 2 (%s) and stage 3 (%s)", p.Name, a2.InterfaceSHA256, a3.InterfaceSHA256)
		}

		checkedIn, err := os.ReadFile(filepath.Join(selfDir, p.GenRel))
		if err != nil {
			t.Fatalf("read checked-in %s: %v", p.GenRel, err)
		}
		if !bytes.Equal(checkedIn, a3.GoCode) {
			t.Fatalf("pass %s stage-3 Go differs from checked-in %s (run with FARI_SELFHOST_UPDATE_GEN=1)", p.Name, p.GenRel)
		}

		// Validate fari.application/1 interface JSON artifact schema, provenance, and pass telemetry.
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
		if iface.SelfHostAuditDigest == "" || iface.SelfHostAuditDigest == ProvenanceSeed || iface.SelfHostCompilerDigest != rep.Stage3.Provenance.CompilerDigest {
			t.Fatalf("pass %s invalid provenance in interface JSON: %+v", p.Name, iface)
		}
		aud := iface.SelfHostAudit
		if !aud.PlanValid || aud.PlanReachableNodes <= 1 || aud.LexTokensScanned == 0 || aud.LexKeywordsClassified == 0 ||
			aud.AstNodesVerified == 0 || aud.AstParenChecks == 0 || aud.AstPrecedenceChecksum == 0 ||
			aud.CheckedBinaryOps == 0 || aud.OptInputInsts == 0 || aud.OptPlanChecksum == 0 {
			t.Fatalf("pass %s incomplete SelfHostAudit telemetry: %+v", p.Name, aud)
		}
		if prev, dup := seenOptChecksums[aud.OptPlanChecksum]; dup {
			t.Fatalf("pass %s shares identical OptPlanChecksum (%d) with %s — check for dummy fallback", p.Name, aud.OptPlanChecksum, prev)
		}
		seenOptChecksums[aud.OptPlanChecksum] = p.Name

		t.Logf("stage2==stage3 pass=%-18s go_sha256=%s iface_sha256=%s parens=%d/%d opt_in=%d opt_csum=%d skipped_reusable_ops=%d",
			p.Name, a3.GoSHA256[:16], a3.InterfaceSHA256[:16], aud.AstParensNeeded, aud.AstParenChecks, aud.OptInputInsts, aud.OptPlanChecksum, aud.SkippedReusableScopeOps)
	}

	// Verify honest LOC reporting: explicitly separates Fari-authored passes from Go driver AND Go compiler core.
	t.Logf("LOC report: authored_fari=%d go_driver=%d go_compiler_core=%d (per_pkg=%v) total_go=%d pipeline_fari_share=%.2f%% subtree_fari_share=%.1f%% generated_go=%d tests_go=%d",
		rep.LOC.AuthoredFariLOC, rep.LOC.AuthoredGoDriverLOC, rep.LOC.AuthoredGoCompilerCoreLOC,
		rep.LOC.PerPkgGoCompilerCoreLOC, rep.LOC.TotalAuthoredGoLOC,
		rep.LOC.CompilerPipelineFariSharePercent, rep.LOC.SelfhostSubtreeFariSharePercent,
		rep.LOC.GeneratedGoLOC, rep.LOC.TestGoLOC)
	if rep.LOC.AuthoredFariLOC <= 0 || rep.LOC.AuthoredGoDriverLOC <= 0 || rep.LOC.AuthoredGoCompilerCoreLOC <= 0 {
		t.Fatalf("incomplete LOC measurement: %+v", rep.LOC)
	}
	if rep.LOC.TotalAuthoredGoLOC != rep.LOC.AuthoredGoDriverLOC+rep.LOC.AuthoredGoCompilerCoreLOC {
		t.Fatalf("TotalAuthoredGoLOC mismatch: %+v", rep.LOC)
	}
	if rep.LOC.CompilerPipelineFariSharePercent <= 0 || rep.LOC.CompilerPipelineFariSharePercent >= rep.LOC.SelfhostSubtreeFariSharePercent {
		t.Fatalf("expected honest pipeline Fari share (%.2f%%) < selfhost subtree share (%.2f%%)",
			rep.LOC.CompilerPipelineFariSharePercent, rep.LOC.SelfhostSubtreeFariSharePercent)
	}
	hasFariComp, hasGoCoreComp := false, false
	for _, c := range rep.LOC.Components {
		if c.Language == "fari" && c.LOC > 0 {
			hasFariComp = true
		}
		if c.Language == "go" && strings.HasPrefix(c.Component, "fari5app/") && c.LOC > 0 {
			hasGoCoreComp = true
		}
	}
	if !hasFariComp || !hasGoCoreComp {
		t.Fatalf("Components missing Fari or Go compiler core breakdown: %+v", rep.LOC.Components)
	}

	// Verify explicit SeedBinary recovery path reproduces identical Stage 2 == Stage 3 outputs.
	recRep, err := RunBootstrap(BootstrapOptions{
		WireDir:    wireDir,
		SeedBinary: rep.Stage3Binary,
	})
	if err != nil {
		t.Fatalf("RunBootstrap(SeedBinary=Stage3) failed: %v", err)
	}
	if !recRep.Stage2Eq3 {
		t.Fatalf("SeedBinary recovery bootstrap Stage 2 != Stage 3: %v", recRep.Mismatches)
	}
	for _, p := range DefaultPasses() {
		if recRep.Stage3.Passes[p.Name].GoSHA256 != rep.Stage3.Passes[p.Name].GoSHA256 {
			t.Fatalf("SeedBinary recovery drifted on %s: got %s want %s",
				p.Name, recRep.Stage3.Passes[p.Name].GoSHA256, rep.Stage3.Passes[p.Name].GoSHA256)
		}
	}

	// Compile an independent P1.1 64-sample health-fold fixture with the Stage-3 binary and run its generated Go offline.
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
	if FariSelfHostAuditDigest == "" || FariSelfHostCompilerDigest == "" { t.Fatal("missing selfhost provenance constants") }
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

func TestStage2PerturbationAffectsOrAbortsStage3(t *testing.T) {
	wireDir := wireRootDir(t)
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")

	// Subtest 1: Full RunBootstrap end-to-end PerturbStageOutput hook on Stage 2 parser_tables
	// (OpCast -> false), preserving Stage 2's exact provenance constants, MUST change Stage 3!
	t.Run("behavioral_parser_tables_perturbation_diverges_stage3", func(t *testing.T) {
		rep, err := RunBootstrap(BootstrapOptions{
			WireDir: wireDir,
			PerturbStageOutput: func(stage int, out StageOutput) (map[string][]byte, error) {
				if stage != 2 {
					return nil, nil
				}
				origArt := out.Passes["parser_tables"]
				var origIface InterfaceArtifact
				if err := json.Unmarshal(origArt.InterfaceJSON, &origIface); err != nil {
					return nil, err
				}
				mutGo := compileMutatedFariToGoWithProv(t,
					filepath.Join(selfDir, "passes/parser_tables.fari"), "parsertables",
					"OpCast -> cp < 10", "OpCast -> false",
					origIface.SelfHostAuditDigest, origIface.SelfHostCompilerDigest,
				)
				mutGo = preserveCoreDigests(t, mutGo, origArt.GoCode)
				return map[string][]byte{"parser_tables": mutGo}, nil
			},
		})
		if err != nil {
			t.Fatalf("expected non-aborting behavioral perturbation to complete Stage 3 and diverge, got error: %v", err)
		}
		if rep.Stage2Eq3 || len(rep.Mismatches) == 0 {
			t.Fatal("expected behavioral Stage-2 parser_tables perturbation to cause Stage 2 != Stage 3")
		}
		// lower_opt.fari contains `(0 - inst.lhs) as UInt64` (OpCast over OpSub), so Stage 3 MUST diverge on lower_opt.
		if rep.Stage2.Passes["lower_opt"].GoSHA256 == rep.Stage3.Passes["lower_opt"].GoSHA256 {
			t.Fatal("expected Stage 3 lower_opt GoCode to diverge under perturbed Stage 2 OpCast rule")
		}
		if rep.Stage2.Passes["lower_opt"].InterfaceSHA256 == rep.Stage3.Passes["lower_opt"].InterfaceSHA256 {
			t.Fatal("expected Stage 3 lower_opt InterfaceJSON to diverge under perturbed Stage 2 OpCast rule")
		}
	})

	// Establish one clean Seed -> Stage 1 -> Stage 2 baseline for targeted Stage-2 -> Stage-3 perturbations.
	baseRep, err := RunBootstrap(BootstrapOptions{
		WireDir:     wireDir,
		KeepWorkDir: true,
	})
	if err != nil {
		t.Fatalf("baseline RunBootstrap failed: %v", err)
	}
	defer os.RemoveAll(baseRep.WorkDir)
	if !baseRep.Stage2Eq3 {
		t.Fatalf("baseline Stage 2 != Stage 3: %v", baseRep.Mismatches)
	}

	// Subtest 2: Purely behavioral Stage-2 perturbation in lower_opt (corrupt FoldConstInst + checksum),
	// preserving provenance constants, MUST diverge Stage 3 AND alter Stage-3 emitted Go execution (17+25 -> -8)!
	t.Run("behavioral_lower_opt_perturbation_alters_stage3_emitted_go", func(t *testing.T) {
		origArt := baseRep.Stage2.Passes["lower_opt"]
		var origIface InterfaceArtifact
		if err := json.Unmarshal(origArt.InterfaceJSON, &origIface); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(selfDir, "passes/lower_opt.fari"))
		if err != nil {
			t.Fatal(err)
		}
		mut := strings.Replace(string(raw),
			"IrInst { ..inst, op: IrConst, lhs: inst.lhs + inst.rhs, rhs: 0, cost: 1 }",
			"IrInst { ..inst, op: IrConst, lhs: inst.lhs - inst.rhs, rhs: 0, cost: 1 }", 1)
		mut = strings.Replace(mut, "* 31 +", "* 37 +", 1)
		cres, diags := frontend.Compile("mut_lower_opt.fari", []byte(mut))
		if diags.HasErrors() || cres == nil || cres.Program == nil {
			t.Fatalf("compile mutated lower_opt: %s", diags.Error())
		}
		emOut, err := emitgo.Emit(cres.Program, emitgo.Options{Package: "loweropt", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatal(err)
		}
		mutGo, err := AttachProvenance(emOut.Code, origIface.SelfHostAuditDigest, origIface.SelfHostCompilerDigest)
		if err != nil {
			t.Fatal(err)
		}
		mutGo = preserveCoreDigests(t, mutGo, origArt.GoCode)

		s3Res, err := RunStage3FromStage2(BootstrapOptions{
			WireDir:     wireDir,
			KeepWorkDir: true,
		}, baseRep.Stage2, map[string][]byte{"lower_opt": mutGo})
		if err != nil {
			t.Fatalf("expected lower_opt perturbation to complete Stage 3 and diverge, got error: %v", err)
		}
		defer os.RemoveAll(s3Res.WorkDir)
		if s3Res.Stage2Eq3 || len(s3Res.Mismatches) == 0 {
			t.Fatal("expected Stage-2 lower_opt perturbation to cause Stage 2 != Stage 3")
		}

		// Compile 17 + 25 with clean Stage 2 vs perturbed Stage 3 and execute the emitted Go code!
		foldSrc := "fari 5\nexport application stage3_fold_check\nexport decision sum17_25() -> Int64\n    17 + 25\nend\n"
		probeDir := t.TempDir()
		srcPath := filepath.Join(probeDir, "fold.fari")
		if err := os.WriteFile(srcPath, []byte(foldSrc), 0o600); err != nil {
			t.Fatalf("write fold.fari: %v", err)
		}
		cleanArt, _, err := CompileWithBinary(baseRep.Stage2Binary, srcPath, "foldclean", filepath.Join(probeDir, "s2"), nil)
		if err != nil {
			t.Fatalf("Stage 2 compile fold.fari: %v", err)
		}
		pertArt, _, err := CompileWithBinary(s3Res.Stage3Binary, srcPath, "foldpert", filepath.Join(probeDir, "s3"), nil)
		if err != nil {
			t.Fatalf("Stage 3 compile fold.fari: %v", err)
		}
		if bytes.Equal(cleanArt.GoCode, pertArt.GoCode) {
			t.Fatal("expected Stage 3 built from perturbed Stage 2 lower_opt to emit different Go code for 17 + 25")
		}

		modDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/folddiff\n\ngo 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, sub := range []struct {
			pkg  string
			code []byte
		}{
			{"foldclean", cleanArt.GoCode},
			{"foldpert", pertArt.GoCode},
		} {
			pdir := filepath.Join(modDir, sub.pkg)
			if err := os.MkdirAll(pdir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pdir, "fold.go"), sub.code, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		testCode := `package main
import (
	"testing"
	"example.com/folddiff/foldclean"
	"example.com/folddiff/foldpert"
)
func TestFoldDivergence(t *testing.T) {
	if got := foldclean.Sum1725(); got != 42 { t.Fatalf("clean Stage 2 emitted %d, want 42", got) }
	if got := foldpert.Sum1725(); got != -8 { t.Fatalf("perturbed Stage 3 emitted %d, want -8", got) }
}
`
		if err := os.WriteFile(filepath.Join(modDir, "diff_test.go"), []byte(testCode), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "test", "-v", "-count=1", "./...")
		cmd.Dir = modDir
		cmd.Env = offlineEnv(nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fold divergence execution test failed: %v\n%s", err, string(out))
		}
	})

	// Subtest 3: Aborting Stage-2 perturbation in plan_verify MUST abort Stage 3 compilation!
	t.Run("aborting_plan_verify_perturbation_aborts_stage3", func(t *testing.T) {
		origArt := baseRep.Stage2.Passes["plan_verify"]
		var origIface InterfaceArtifact
		if err := json.Unmarshal(origArt.InterfaceJSON, &origIface); err != nil {
			t.Fatal(err)
		}
		mutGo := compileMutatedFariToGoWithProv(t,
			filepath.Join(selfDir, "passes/plan_verify.fari"), "planverify",
			"cycle_detected: processed < total_nodes,",
			"cycle_detected: true,",
			origIface.SelfHostAuditDigest, origIface.SelfHostCompilerDigest,
		)
		_, err := RunStage3FromStage2(BootstrapOptions{WireDir: wireDir}, baseRep.Stage2, map[string][]byte{"plan_verify": mutGo})
		if err == nil {
			t.Fatal("expected aborting Stage-2 plan_verify perturbation to fail Stage 3, but succeeded")
		}
		if !strings.Contains(err.Error(), "stage 3 compile") || !strings.Contains(err.Error(), "selfhost plan_verify") {
			t.Fatalf("expected error from stage 3 compile / selfhost plan_verify, got: %v", err)
		}
	})

	// Subtest 4: Provenance-only tampering in Stage 2 (zero behavioral change) MUST diverge Stage 3!
	t.Run("provenance_tamper_in_stage2_diverges_stage3", func(t *testing.T) {
		origArt := baseRep.Stage2.Passes["lexer_tables"]
		var origIface InterfaceArtifact
		if err := json.Unmarshal(origArt.InterfaceJSON, &origIface); err != nil {
			t.Fatal(err)
		}
		tampered := bytes.Replace(origArt.GoCode,
			[]byte(origIface.SelfHostAuditDigest),
			[]byte(strings.Repeat("0", 64)),
			1,
		)
		if bytes.Equal(tampered, origArt.GoCode) {
			t.Fatal("failed to tamper FariSelfHostAuditDigest in Stage 2 lexer_tables")
		}
		s3Res, err := RunStage3FromStage2(BootstrapOptions{WireDir: wireDir}, baseRep.Stage2, map[string][]byte{"lexer_tables": tampered})
		if err != nil {
			t.Fatalf("provenance tamper unexpectedly aborted: %v", err)
		}
		if s3Res.Stage2Eq3 || len(s3Res.Mismatches) == 0 {
			t.Fatal("expected Stage-2 provenance tamper to fail Stage 2 == Stage 3")
		}
		if baseRep.Stage2.Provenance.CompilerDigest == s3Res.Stage3.Provenance.CompilerDigest {
			t.Fatal("expected Stage 3 CompilerDigest to diverge after Stage 2 provenance tamper")
		}
	})

	// Subtest 5: Stage-1 behavioral perturbation MUST drive Stage 2's output (proving Stage 2 links Stage 1, not gen/ on disk).
	t.Run("stage1_behavioral_perturbation_affects_stage2", func(t *testing.T) {
		rep, err := RunBootstrap(BootstrapOptions{
			WireDir: wireDir,
			PerturbStageOutput: func(stage int, out StageOutput) (map[string][]byte, error) {
				if stage != 1 {
					return nil, nil
				}
				origArt := out.Passes["parser_tables"]
				var origIface InterfaceArtifact
				if err := json.Unmarshal(origArt.InterfaceJSON, &origIface); err != nil {
					return nil, err
				}
				mutGo := compileMutatedFariToGoWithProv(t,
					filepath.Join(selfDir, "passes/parser_tables.fari"), "parsertables",
					"OpCast -> cp < 10", "OpCast -> false",
					origIface.SelfHostAuditDigest, origIface.SelfHostCompilerDigest,
				)
				mutGo = preserveCoreDigests(t, mutGo, origArt.GoCode)
				return map[string][]byte{"parser_tables": mutGo}, nil
			},
		})
		if err != nil {
			t.Fatalf("expected behavioral Stage-1 perturbation to complete and diverge Stage 2, got error: %v", err)
		}
		if rep.Stage2.Passes["lower_opt"].GoSHA256 == baseRep.Stage2.Passes["lower_opt"].GoSHA256 {
			t.Fatal("expected Stage 2 lower_opt GoCode to diverge under perturbed Stage 1 parser_tables")
		}
		if rep.Stage2Eq3 || len(rep.Mismatches) == 0 {
			t.Fatal("expected Stage-1 behavioral perturbation to cause Stage 2 != Stage 3")
		}
	})

	// Subtest 6: Substituting checked-in gen/ into Stage 1 overlay (simulating Stage 2 ignoring
	// Stage 1's overlay and linking disk gen/) MUST abort RunBootstrap on Stage 2 linkage check.
	t.Run("stage1_disk_gen_substitution_aborts_stage2_linkage", func(t *testing.T) {
		diskGen, err := os.ReadFile(filepath.Join(selfDir, "gen/lexertables/pass_gen.go"))
		if err != nil {
			t.Fatalf("read disk gen/lexertables/pass_gen.go: %v", err)
		}
		_, err = RunBootstrap(BootstrapOptions{
			WireDir: wireDir,
			PerturbStageOutput: func(stage int, out StageOutput) (map[string][]byte, error) {
				if stage != 1 {
					return nil, nil
				}
				return map[string][]byte{"lexer_tables": diskGen}, nil
			},
		})
		if err == nil {
			t.Fatal("expected RunBootstrap to abort when Stage 2 links disk gen/ instead of Stage 1 output")
		}
		if !strings.Contains(err.Error(), "stage 2 binary linked pass lexer_tables") || !strings.Contains(err.Error(), "overlay linkage broken") {
			t.Fatalf("expected stage 2 linkage error, got: %v", err)
		}
	})

	// Subtest 7: Tampering FariSelfHostCompilerDigest in Stage 2 overlay MUST abort Stage 3 linkage check.
	t.Run("stage2_compiler_digest_tamper_aborts_stage3_linkage", func(t *testing.T) {
		origArt := baseRep.Stage2.Passes["lexer_tables"]
		tampered := bytes.Replace(origArt.GoCode,
			[]byte(baseRep.Stage2.Provenance.CompilerDigest),
			[]byte(strings.Repeat("f", 64)),
			1,
		)
		if bytes.Equal(tampered, origArt.GoCode) {
			t.Fatal("failed to tamper FariSelfHostCompilerDigest in Stage 2 lexer_tables")
		}
		_, err := RunStage3FromStage2(BootstrapOptions{WireDir: wireDir}, baseRep.Stage2, map[string][]byte{"lexer_tables": tampered})
		if err == nil {
			t.Fatal("expected RunStage3FromStage2 to abort when Stage 3 links mismatched CompilerDigest")
		}
		if !strings.Contains(err.Error(), "stage 3 binary linked pass lexer_tables") || !strings.Contains(err.Error(), "overlay linkage broken") {
			t.Fatalf("expected stage 3 linkage error, got: %v", err)
		}
	})
}

func TestAtomicPublishPreservesExistingOnError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "pass_gen.go")
	orig := []byte("// original content\n")
	if err := os.WriteFile(target, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	next := []byte("// updated content\n")
	if err := publishFile(target, next); err != nil {
		t.Fatalf("publishFile failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, next) {
		t.Fatalf("publishFile wrote %q, want %q", got, next)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "pass_gen.go" {
		t.Fatalf("leftover temp files after publishFile: %v", entries)
	}

	// Publishing into a path whose parent is an existing regular file MUST fail cleanly
	// without disturbing the existing regular file.
	badTarget := filepath.Join(target, "child.go")
	if err := publishFile(badTarget, []byte("bad")); err == nil {
		t.Fatal("expected publishFile to fail when parent path is a regular file")
	}
	still, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(still, next) {
		t.Fatalf("existing file disturbed after failed publish: err=%v got=%q", err, still)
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
		if !lexertables.IsReservedGoIdent("select") || !lexertables.IsReservedGoIdent("chan") || lexertables.IsReservedGoIdent("consecutive_healthy") {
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
		dbl := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_UseSym("tk"),
			typeeffectcheck.BindingOp_UseSym("tk"),
		})
		if dbl.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr on double-use ticket, got %+v", dbl)
		}
		unspent := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk", typeeffectcheck.TypeTag_TyTicket(), 0),
		})
		if unspent.Verdict.Tag != "CheckUseErr" || unspent.LinearRemaining != 1 {
			t.Fatalf("expected CheckUseErr + LinearRemaining=1, got %+v", unspent)
		}
		esc := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("h", typeeffectcheck.TypeTag_TyHostHandle(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("h", false),
		})
		if esc.Verdict.Tag != "CheckEscapeErr" {
			t.Fatalf("expected CheckEscapeErr on HostHandle capture, got %+v", esc)
		}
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
		reassignOk := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk#1", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
			typeeffectcheck.BindingOp_BindSym("tk#1", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
		})
		if reassignOk.Verdict.Tag != "CheckOk" || reassignOk.LinearRemaining != 0 {
			t.Fatalf("expected CheckOk for re-bound reassigned linear ticket, got %+v", reassignOk)
		}
		branchShadowOk := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk#1", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_BranchBegin(),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
			typeeffectcheck.BindingOp_BindSym("tk#2", typeeffectcheck.TypeTag_TyInt(), 0),
			typeeffectcheck.BindingOp_BranchNext(),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
			typeeffectcheck.BindingOp_BranchEnd(),
		})
		if branchShadowOk.Verdict.Tag != "CheckOk" || branchShadowOk.LinearRemaining != 0 {
			t.Fatalf("expected CheckOk for consume-then-shadow in branch with distinct symNames, got %+v", branchShadowOk)
		}
		dblAfterShadow := typeeffectcheck.CheckScopeOps(nil, []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("tk#1", typeeffectcheck.TypeTag_TyTicket(), 0),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
			typeeffectcheck.BindingOp_BindSym("tk#2", typeeffectcheck.TypeTag_TyInt(), 0),
			typeeffectcheck.BindingOp_UseSym("tk#1"),
		})
		if dblAfterShadow.Verdict.Tag != "CheckUseErr" {
			t.Fatalf("expected CheckUseErr for double-consume after block shadow, got %+v", dblAfterShadow)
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
		dupEdge := base
		dupEdge.NodeCount = 2
		dupEdge.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: false}, {Caller: 1, Callee: 2, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(dupEdge); !rep.Valid || rep.CycleDetected || rep.ReachableNodes != 2 {
			t.Fatalf("expected acyclic repeated-helper graph to pass, got %+v", rep)
		}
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
		selfLoop := base
		selfLoop.NodeCount = 2
		selfLoop.RootFn = 1
		selfLoop.Edges = []planverify.CallEdge{{Caller: 2, Callee: 2, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(selfLoop); rep.Valid || rep.FirstError.Tag != "PlanUnboundedRecursion" || !rep.CycleDetected {
			t.Fatalf("expected PlanUnboundedRecursion on non-root self-loop 2->2, got %+v", rep)
		}
		cycSpec := base
		cycSpec.NodeCount = 2
		cycSpec.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: false}, {Caller: 2, Callee: 1, HasMaxWork: false}}
		if rep := planverify.VerifyPlan(cycSpec); rep.Valid || rep.FirstError.Tag != "PlanUnboundedRecursion" || !rep.CycleDetected {
			t.Fatalf("expected PlanUnboundedRecursion, got %+v", rep)
		}
		boundedCyc := base
		boundedCyc.Edges = []planverify.CallEdge{{Caller: 1, Callee: 2, HasMaxWork: true}, {Caller: 2, Callee: 1, HasMaxWork: true}}
		if rep := planverify.VerifyPlan(boundedCyc); !rep.Valid {
			t.Fatalf("expected bounded recursion to pass, got %+v", rep)
		}
		zeroLoop := base
		zeroLoop.Loops = []planverify.LoopRecord{{FnId: 1, MaxSteps: 0}}
		if rep := planverify.VerifyPlan(zeroLoop); rep.Valid || rep.FirstError.Tag != "PlanZeroBound" {
			t.Fatalf("expected PlanZeroBound, got %+v", rep)
		}
		badQ := base
		badQ.QuorumK, badQ.QuorumN = 4, 3
		if rep := planverify.VerifyPlan(badQ); rep.Valid || rep.FirstError.Tag != "PlanInvalidQuorum" {
			t.Fatalf("expected PlanInvalidQuorum, got %+v", rep)
		}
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

	// 5. Pass 5: loweropt constant folding, overflow guard, dead-code elimination, 32-item exact capacity boundary.
	t.Run("pass5_lower_opt", func(t *testing.T) {
		fAdd := loweropt.FoldConstInst(loweropt.IrInst{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 17, Rhs: 25, Live: true, Cost: 4})
		if fAdd.Op.Tag != "IrConst" || fAdd.Lhs != 42 || fAdd.Cost != 1 {
			t.Fatalf("expected folded IrConst(42), got %+v", fAdd)
		}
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
		minSt := loweropt.ScheduleAndOptimize([]loweropt.IrInst{
			{Id: 1, Op: loweropt.IrOpKind_IrConst(), Lhs: math.MinInt64, Rhs: 0, Live: true, Cost: 1},
		})
		if minSt.OutputInsts != 1 || minSt.PlanChecksum == 0 {
			t.Fatalf("unexpected MinInt64 OptPassStats: %+v", minSt)
		}
		// Exact max capacity (32 live instructions) MUST NOT trap on repeat max_iters!
		full32 := make([]loweropt.IrInst, 32)
		for i := range full32 {
			full32[i] = loweropt.IrInst{
				Id:   uint32(i + 1),
				Op:   loweropt.IrOpKind_IrConst(),
				Lhs:  int64(i + 1),
				Live: true,
				Cost: 1,
			}
		}
		fullSt, err := loweropt.TryScheduleAndOptimize(full32)
		if err != nil {
			t.Fatalf("TryScheduleAndOptimize trapped at exact max capacity 32: %v", err)
		}
		if fullSt.InputInsts != 32 || fullSt.OutputInsts != 32 || fullSt.TotalCost != 32 {
			t.Fatalf("unexpected 32-item OptPassStats: %+v", fullSt)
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

	// 7. Full compiled selfhostc binary positive & negative compiler cases with real pass error attribution.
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
			{
				name: "signed_shift_by_unsigned_count",
				src:  "fari 5\nexport application shift_ok\nexport fn sh(x: Int64) -> Int64\n    x << 3u8\nend\n",
			},
			{
				name: "go_special_fn_names_match_seed",
				src: `fari 5
export application go_special_ok

pure fn main(x: Int64) -> Int64
    x + 1
end

export fn init() -> Int64
    main(41)
end

export fn error() -> Int64
    7
end
`,
			},
			{
				name: "reassigned_linear_ticket",
				src: `fari 5
export application reassign_ticket_ok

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

export fn reassign_straight() -> Unit requires {ping, await}
    let mut tk: Ticket<ping, Int64> = request ping(1)
    cancel(tk)
    tk = request ping(2)
    cancel(tk)
end

export fn reassign_in_block() -> Unit requires {ping, await}
    let mut tk: Ticket<ping, Int64> = request ping(1)
    cancel(tk)
    let _ = do
        tk = request ping(2)
        ()
    end
    cancel(tk)
end

export fn reassign_in_branch(flag: Bool) -> Unit requires {ping, await}
    let mut tk: Ticket<ping, Int64> = request ping(1)
    if flag then
        cancel(tk)
        tk = request ping(2)
    else
        ()
    end
    cancel(tk)
end
`,
			},
			{
				name: "consume_then_shadow_block_and_branch",
				src: `fari 5
export application shadow_linear_ok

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

export fn branch_consume_shadow(flag: Bool, tk: Ticket<ping, Int64>) -> Int64 requires {await}
    if flag then
        cancel(tk)
        let tk: Int64 = 1
        tk
    else
        cancel(tk)
        2
    end
end

export fn block_consume_shadow(tk: Ticket<ping, Int64>) -> Int64 requires {await}
    let out: Int64 = do
        cancel(tk)
        let tk: Int64 = 7
        tk
    end
    out
end
`,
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
				if pf.name == "go_special_fn_names_match_seed" {
					modDir := t.TempDir()
					if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/gospecial\n\ngo 1.26.0\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					pkgDir := filepath.Join(modDir, pf.name)
					if err := os.MkdirAll(pkgDir, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(pkgDir, "special.go"), art.GoCode, 0o600); err != nil {
						t.Fatal(err)
					}
					testSrc := fmt.Sprintf("package %s\nimport \"testing\"\nfunc TestCallSpecial(t *testing.T) {\n\tif got := Init(); got != 42 { t.Fatalf(\"Init()=%%d, want 42\", got) }\n\tif got := Error(); got != 7 { t.Fatalf(\"Error()=%%d, want 7\", got) }\n}\n", pf.name)
					if err := os.WriteFile(filepath.Join(pkgDir, "special_test.go"), []byte(testSrc), 0o600); err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command("go", "test", "-v", "-count=1", "./...")
					cmd.Dir = modDir
					cmd.Env = offlineEnv(nil)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("generated Go package for Go-special-names fixture failed build/test: %v\n%s", err, string(out))
					}
				}
				if pf.name == "reassigned_linear_ticket" || pf.name == "consume_then_shadow_block_and_branch" {
					modDir := t.TempDir()
					if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/linearcheck\n\ngo 1.26.0\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					pkgDir := filepath.Join(modDir, pf.name)
					if err := os.MkdirAll(pkgDir, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(pkgDir, "linear.go"), art.GoCode, 0o600); err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command("go", "build", "./...")
					cmd.Dir = modDir
					cmd.Env = offlineEnv(nil)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("generated Go package for %s failed offline go build: %v\n%s", pf.name, err, string(out))
					}
				}
			})
		}

		// Verify reusable binds/uses past op 100 are explicitly counted in SelfHostAudit.SkippedReusableScopeOps,
		// AND that capacity-skipped reusable shadows cannot alias an outer tracked linear ticket.
		t.Run("counts_skipped_reusable_scope_ops_past_soft_cap", func(t *testing.T) {
			var b strings.Builder
			b.WriteString(`fari 5
export application many_reusable_lets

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

export fn sum_many_with_ticket(x: Int64, tk: Ticket<ping, Int64>) -> Int64 requires {await}
    let v0: Int64 = x
`)
			for i := 1; i <= 60; i++ {
				fmt.Fprintf(&b, "    let v%d: Int64 = v%d + 1\n", i, i-1)
			}
			b.WriteString(`    let shadowed: Int64 = do
        cancel(tk)
        let tk: Int64 = v60
        tk
    end
    shadowed
end
`)
			p := filepath.Join(tmp, "many_reusable.fari")
			if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			art, _, err := CompileWithBinary(binPath, p, "manyreusable", filepath.Join(tmp, "many_reusable_out"), nil)
			if err != nil {
				t.Fatalf("expected many_reusable fixture to compile, got: %v", err)
			}
			var iface InterfaceArtifact
			if err := json.Unmarshal(art.InterfaceJSON, &iface); err != nil {
				t.Fatalf("unmarshal interface JSON: %v", err)
			}
			if iface.SelfHostAudit.SkippedReusableScopeOps == 0 {
				t.Fatalf("expected SkippedReusableScopeOps > 0 for 61 reusable let bindings, got %+v", iface.SelfHostAudit)
			}
		})
	})

	t.Run("binary_rejects_invalid_fari_sources_with_real_error_propagation", func(t *testing.T) {
		tmp := t.TempDir()
		binPath := filepath.Join(tmp, "selfhostc_oracle")
		if err := buildCompilerBinary(wireDir, binPath, "", offlineEnv(nil)); err != nil {
			t.Fatalf("build selfhostc: %v", err)
		}
		negFixtures := []struct {
			name        string
			pkg         string
			src         string
			wantContain string
		}{
			{
				name:        "lex_invalid_char_caught_by_selfhost_lexer",
				pkg:         "badlex",
				src:         "fari 5\nexport application bad_lex\nexport fn f() -> Int64\n    $\nend\n",
				wantContain: "selfhost lexer_tables detected",
			},
			{
				name:        "lex_unterminated_string_caught_by_selfhost_lexer",
				pkg:         "badstr",
				src:         "fari 5\nexport application bad_str\nexport fn f() -> Utf8<0, 32>\n    \"unterminated\nend\n",
				wantContain: "selfhost lexer_tables detected",
			},
			{
				name:        "go_reserved_pkg_map_caught_by_selfhost_lexer",
				pkg:         "map",
				src:         "fari 5\nexport application ok_src\nexport fn ok_fn() -> Int64\n    1\nend\n",
				wantContain: `selfhost lexer_tables rejected Go reserved package identifier "map"`,
			},
			{
				// emitgo.Emit gates on caps.Admit (emitgo/emit.go:70 -> caps/admit.go:94-116 -> caps/registry.go:419),
				// which rejects Go-keyword function/type identifiers on go_lib/go_app with span-accurate F5-TARGET.
				// selfhostc no longer duplicates that check in runPass1ReservedPackage, preserving exact seed parity.
				name:        "go_reserved_fn_chan_rejected_by_caps_admit_matching_seed",
				pkg:         "badchan",
				src:         "fari 5\nexport application bad_chan\nexport fn chan() -> Int64\n    1\nend\n",
				wantContain: `function identifier "chan" collides with reserved word on target go_lib`,
			},
			{
				name: "double_consume_after_block_shadow_rejected",
				pkg:  "baddblshadow",
				src: `fari 5
export application bad_dbl_shadow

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

export fn double_use(tk: Ticket<ping, Int64>) -> Unit requires {await}
    let _ = do
        cancel(tk)
        let tk: Int64 = 1
        ()
    end
    cancel(tk)
end
`,
			},
			{
				name: "unbounded_seq",
				pkg:  "badseq",
				src:  "fari 5\nexport application bad_seq\nexport fn f(xs: Seq<Int64, 0>) -> UInt64\n    xs.len()\nend\n",
			},
			{
				name: "non_exhaustive_match",
				pkg:  "badmatch",
				src:  "fari 5\nexport application bad_match\nchoice S\n    A\n    B\nend\nexport fn f(x: S) -> Int64\n    match x\n        A -> 1\n    end\nend\n",
			},
			{
				name: "escaping_host_handle",
				pkg:  "badescape",
				src:  "fari 5\nexport application bad_escape\nexport fn f(h: HostHandle<fd>) -> Int64\n    let cl = fn(x: Int64) -> Int64 do\n        let _ = h\n        x\n    end\n    cl(1)\nend\n",
			},
			{
				name: "non_root_unbounded_cycle",
				pkg:  "badcyc",
				src:  "fari 5\nexport application bad_nonroot_cyc\nexport fn leaf(x: Int64) -> Int64\n    x + 1\nend\nfn ping_a(n: Int64) -> Int64\n    ping_b(n)\nend\nfn ping_b(n: Int64) -> Int64\n    ping_a(n)\nend\n",
			},
		}
		for _, nf := range negFixtures {
			t.Run(nf.name, func(t *testing.T) {
				p := filepath.Join(tmp, nf.name+".fari")
				if err := os.WriteFile(p, []byte(nf.src), 0o600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				_, combined, err := CompileWithBinary(binPath, p, nf.pkg, filepath.Join(tmp, nf.name+"_out"), nil)
				if err == nil {
					t.Fatalf("expected selfhostc to reject %s, but it succeeded", nf.name)
				}
				if nf.wantContain != "" && !strings.Contains(combined, nf.wantContain) {
					t.Fatalf("expected error containing %q for %s, got:\n%s", nf.wantContain, nf.name, combined)
				}
				if nf.name == "go_reserved_fn_chan_rejected_by_caps_admit_matching_seed" {
					if strings.Contains(combined, "selfhost lexer_tables rejected") {
						t.Fatalf("expected caps.Admit (not selfhost lexer_tables) to reject fn chan(), got:\n%s", combined)
					}
					if _, _, seedErr := SeedCompilePass(p, nf.pkg); seedErr == nil || !strings.Contains(seedErr.Error(), nf.wantContain) {
						t.Fatalf("expected Go seed SeedCompilePass to reject fn chan() with %q, got: %v", nf.wantContain, seedErr)
					}
				}
				if nf.name == "go_reserved_pkg_map_caught_by_selfhost_lexer" {
					if _, _, seedErr := SeedCompilePass(p, nf.pkg); seedErr == nil {
						t.Fatalf("expected Go seed SeedCompilePass to also reject Go reserved package %q", nf.pkg)
					}
				}
			})
		}
	})
}

func compileMutatedFariToGo(t *testing.T, origPath, goPkg, oldSub, newSub string) []byte {
	t.Helper()
	return compileMutatedFariToGoWithProv(t, origPath, goPkg, oldSub, newSub, "mutated", "mutated")
}

func compileMutatedFariToGoWithProv(t *testing.T, origPath, goPkg, oldSub, newSub, auditDigest, compilerDigest string) []byte {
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
	withProv, err := AttachProvenance(out.Code, auditDigest, compilerDigest)
	if err != nil {
		t.Fatalf("AttachProvenance mutated pass failed: %v", err)
	}
	return withProv
}

// preserveCoreDigests replaces FariSourceDigest/FariInterfaceDigest/FariPlanDigest in
// mutated Go code with the unperturbed original values so tests can isolate purely
// behavioral pass divergence from static digest changes.
func preserveCoreDigests(t *testing.T, mutGo, origGo []byte) []byte {
	t.Helper()
	out := string(mutGo)
	orig := string(origGo)
	for _, name := range []string{"FariSourceDigest", "FariInterfaceDigest", "FariPlanDigest"} {
		origLine := findConstLine(t, orig, name)
		mutLine := findConstLine(t, out, name)
		out = strings.Replace(out, mutLine, origLine, 1)
	}
	return []byte(out)
}

func findConstLine(t *testing.T, src, name string) string {
	t.Helper()
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, name) && strings.Contains(line, "=") {
			return line
		}
	}
	t.Fatalf("const line for %s not found", name)
	return ""
}

func TestDeliberatelyMutatedCompilerOracles(t *testing.T) {
	wireDir := wireRootDir(t)
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")

	baseDir := t.TempDir()
	cleanBin := filepath.Join(baseDir, "clean_selfhostc")
	if err := buildCompilerBinary(wireDir, cleanBin, "", offlineEnv(nil)); err != nil {
		t.Fatalf("build clean selfhostc: %v", err)
	}

	// Mutation 1: break parser_tables.fari precedence rule (`OpUnary -> false`) and verify oracle catches it.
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
	// Proves a "consistently wrong" compiler is caught by BOTH independent arithmetic probe AND
	// diverged emitted Go code + interface JSON checksum.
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

		var mut foldProbe
		runProbeJSON(t, mutBin, "fold", &mut)
		if mut.FoldedLhs != -8 || mut.FoldedLhs == clean.FoldedLhs {
			t.Fatalf("expected mutated constant folder to yield -8 (vs clean 42), got %+v", mut)
		}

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
		if cleanArt.GoSHA256 == mutArt.GoSHA256 {
			t.Fatalf("expected mutated loweropt constant folder to change emitted Go code, but both matched %s", cleanArt.GoSHA256)
		}
		if cleanArt.InterfaceSHA256 == mutArt.InterfaceSHA256 {
			t.Fatalf("expected mutated loweropt checksum to change interface JSON digest, but both matched %s", cleanArt.InterfaceSHA256)
		}
	})
}
