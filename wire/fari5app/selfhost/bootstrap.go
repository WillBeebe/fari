package selfhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/ircheckpolicy"
)

// StagePassArtifact holds the generated Go code, canonical fari.application/1
// interface JSON, and exact SHA-256 digests produced by one compiler stage for one pass.
type StagePassArtifact struct {
	Pass            PassSpec
	GoCode          []byte
	GoSHA256        string
	InterfaceJSON   []byte
	InterfaceSHA256 string
}

// StageOutput holds the provenance and all 5 pass artifacts produced by one bootstrap stage.
type StageOutput struct {
	Stage               int
	BinarySHA256        string
	InputOverlayDigests map[string]string
	Provenance          CompilerProvenance
	Passes              map[string]StagePassArtifact
}

// ComponentOwnership distinguishes Fari-authored compiler passes from Go-implemented
// compiler components in the active selfhostc pipeline.
type ComponentOwnership struct {
	Component string `json:"component"`
	Language  string `json:"language"` // "fari" or "go"
	Role      string `json:"role"`
	LOC       int    `json:"loc"`
}

// LOCReport tracks maintained authored .fari compiler pass source separately from
// maintained Go driver code, Go compiler core packages (frontend/ir/caps/emitgo),
// generated Go packages, and Go tests.
type LOCReport struct {
	AuthoredFariLOC                  int
	PerPassFariLOC                   map[string]int
	AuthoredGoDriverLOC              int
	AuthoredGoCompilerCoreLOC        int
	PerPkgGoCompilerCoreLOC          map[string]int
	TotalAuthoredGoLOC               int
	GeneratedGoLOC                   int
	TestGoLOC                        int
	SelfhostSubtreeFariSharePercent  float64
	CompilerPipelineFariSharePercent float64
	Components                       []ComponentOwnership
}

// BootstrapOptions configures a 3-stage offline reproducible bootstrap run.
type BootstrapOptions struct {
	// WireDir is the path to the repository's wire/ Go module root.
	WireDir string
	// SeedBinary optionally supplies an existing known-good selfhostc binary
	// to produce Stage 0 seed pass outputs for recovery when generated passes are stale.
	SeedBinary string
	// KeepWorkDir retains the temporary build directory for inspection (caller cleans up).
	KeepWorkDir bool
	// ExtraEnv appends additional environment variables for go build / exec.
	ExtraEnv []string
	// PerturbStageOutput is an optional verification hook invoked after stage N (0, 1, or 2)
	// finishes compiling all 5 passes and before stage N+1 builds its -overlay.
	// Returned passName -> GoCode entries override stage N's overlay inputs to stage N+1.
	PerturbStageOutput func(stage int, out StageOutput) (map[string][]byte, error)
}

// BootstrapReport summarizes a complete Seed -> Stage 1 -> Stage 2 -> Stage 3
// bootstrap run and Stage 2 == Stage 3 identity.
type BootstrapReport struct {
	Seed         StageOutput
	Stage1       StageOutput
	Stage2       StageOutput
	Stage3       StageOutput
	Stage2Eq3    bool
	Mismatches   []string
	Stage1Binary string // populated only when KeepWorkDir=true
	Stage2Binary string // populated only when KeepWorkDir=true
	Stage3Binary string // populated only when KeepWorkDir=true
	WorkDir      string // populated only when KeepWorkDir=true
	LOC          LOCReport
}

// SeedCompilePass compiles one .fari pass directly with the pure Go seed
// (frontend + emitgo, zero reliance on checked-in gen/) and attaches seed
// provenance constants so Stage 1 links cleanly via -overlay.
func SeedCompilePass(srcPath, goPkg string) (*frontend.CompileResult, *emitgo.Output, error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", srcPath, err)
	}
	cres, diags := frontend.Compile(filepath.Base(srcPath), raw)
	if diags.HasErrors() || cres == nil || cres.Program == nil {
		return nil, nil, fmt.Errorf("compile %s failed:\n%s", srcPath, diags.Error())
	}
	out, err := emitgo.Emit(cres.Program, emitgo.Options{
		Package: goPkg,
		Target:  caps.TargetGoLib,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("emitgo %s: %w", srcPath, err)
	}
	withProv, err := AttachProvenance(out.Code, ProvenanceSeed, ProvenanceSeed)
	if err != nil {
		return nil, nil, fmt.Errorf("attach seed provenance %s: %w", srcPath, err)
	}
	out.Code = withProv
	return cres, out, nil
}

// WriteSeedGeneratedPasses compiles all 5 passes/*.fari via the pure Go seed
// in memory first, then atomically publishes gen/<pkg>/pass_gen.go on disk.
func WriteSeedGeneratedPasses(wireDir string) error {
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	passes := DefaultPasses()
	staged := make(map[string][]byte, len(passes))
	for _, p := range passes {
		srcPath := filepath.Join(selfDir, p.SourceRel)
		_, out, err := SeedCompilePass(srcPath, p.GoPackage)
		if err != nil {
			return err
		}
		staged[filepath.Join(selfDir, p.GenRel)] = out.Code
	}
	for _, p := range passes {
		dst := filepath.Join(selfDir, p.GenRel)
		if err := publishFile(dst, staged[dst]); err != nil {
			return err
		}
	}
	return nil
}

// WriteBootstrapGeneratedPasses runs a full 3-stage Seed -> Stage 1 -> Stage 2 -> Stage 3
// bootstrap, verifies byte-for-byte Stage 2 == Stage 3 identity, and only then
// atomically publishes the verified Stage-3 gen/<pkg>/pass_gen.go files.
func WriteBootstrapGeneratedPasses(wireDir string) (*BootstrapReport, error) {
	rep, err := RunBootstrap(BootstrapOptions{WireDir: wireDir})
	if err != nil {
		return nil, err
	}
	if !rep.Stage2Eq3 || len(rep.Mismatches) > 0 {
		return rep, fmt.Errorf("refusing to publish unverified passes; Stage 2 != Stage 3:\n%s", strings.Join(rep.Mismatches, "\n"))
	}
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	for _, p := range DefaultPasses() {
		art, ok := rep.Stage3.Passes[p.Name]
		if !ok || len(art.GoCode) == 0 {
			return rep, fmt.Errorf("missing verified stage-3 artifact for pass %s", p.Name)
		}
		dst := filepath.Join(selfDir, p.GenRel)
		if err := publishFile(dst, art.GoCode); err != nil {
			return rep, fmt.Errorf("publish %s: %w", p.GenRel, err)
		}
	}
	return rep, nil
}

// RunBootstrap executes the full 3-stage offline reproducible bootstrap:
//   - Seed (Stage 0): compile all 5 .fari passes with pure Go seed (or opts.SeedBinary)
//     into an overlay, never reading checked-in gen/*/pass_gen.go from disk
//   - Stage 1: build stage1_selfhostc with Seed overlay -> compile all 5 .fari passes
//   - Stage 2: build stage2_selfhostc with Stage-1 overlay -> compile all 5 .fari passes
//   - Stage 3: build stage3_selfhostc with Stage-2 overlay -> compile all 5 .fari passes
//
// Verifies overlay chain provenance across every stage and asserts byte-for-byte
// SHA-256 identity of every generated Go file, every fari.application/1 interface JSON,
// and compiler provenance digest between Stage 2 and Stage 3.
func RunBootstrap(opts BootstrapOptions) (*BootstrapReport, error) {
	wireDir, err := filepath.Abs(opts.WireDir)
	if err != nil {
		return nil, err
	}
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	tmpDir, err := os.MkdirTemp("", "fari5-selfhost-3stage-*")
	if err != nil {
		return nil, err
	}
	if !opts.KeepWorkDir {
		defer os.RemoveAll(tmpDir)
	}

	env := offlineEnv(opts.ExtraEnv)
	passes := DefaultPasses()

	// Stage 0 (Seed): produce initial pass_gen.go set from pure Go seed (or explicit SeedBinary).
	seedOutDir := filepath.Join(tmpDir, "seed_out")
	var seedOut StageOutput
	var seedOverlay string
	var seedOverlayDigests map[string]string
	if opts.SeedBinary != "" {
		seedOut, seedOverlay, seedOverlayDigests, err = runStage(0, opts.SeedBinary, selfDir, seedOutDir, passes, env, nil)
		if err != nil {
			return nil, fmt.Errorf("seed binary compile: %w", err)
		}
	} else {
		seedOut, seedOverlay, seedOverlayDigests, err = runSeedStage(selfDir, seedOutDir, passes)
		if err != nil {
			return nil, fmt.Errorf("go seed compile: %w", err)
		}
	}
	stage0Perturbed := false
	if opts.PerturbStageOutput != nil {
		overrides, err := opts.PerturbStageOutput(0, seedOut)
		if err != nil {
			return nil, fmt.Errorf("perturb stage 0: %w", err)
		}
		if len(overrides) > 0 {
			stage0Perturbed = true
			seedOverlay, seedOverlayDigests, err = writeOverlayWithOverrides(selfDir, seedOutDir, passes, seedOut, overrides)
			if err != nil {
				return nil, fmt.Errorf("stage 0 perturbed overlay: %w", err)
			}
		}
	}

	// Stage 1: build from Stage 0 (Seed) overlay -> compile all 5 .fari passes.
	stage1Bin := filepath.Join(tmpDir, "stage1_selfhostc")
	if err := buildCompilerBinary(wireDir, stage1Bin, seedOverlay, env); err != nil {
		return nil, fmt.Errorf("stage 1 build: %w", err)
	}
	s1OutDir := filepath.Join(tmpDir, "stage1_out")
	s1Out, s1Overlay, s1OverlayDigests, err := runStage(1, stage1Bin, selfDir, s1OutDir, passes, env, seedOverlayDigests)
	if err != nil {
		return nil, fmt.Errorf("stage 1 compile: %w", err)
	}
	if !stage0Perturbed {
		if opts.SeedBinary == "" {
			for _, lp := range s1Out.Provenance.Passes {
				if lp.AuditDigest != ProvenanceSeed || lp.CompilerDigest != ProvenanceSeed {
					return nil, fmt.Errorf("stage 1 binary linked non-seed pass %s (audit_digest=%q compiler_digest=%q); seed overlay isolation broken", lp.Module, lp.AuditDigest, lp.CompilerDigest)
				}
			}
		} else if err := verifyStageLinkage(1, "seed binary", seedOut, s1Out, true); err != nil {
			return nil, err
		}
	}
	stage1Perturbed := false
	if opts.PerturbStageOutput != nil {
		overrides, err := opts.PerturbStageOutput(1, s1Out)
		if err != nil {
			return nil, fmt.Errorf("perturb stage 1: %w", err)
		}
		if len(overrides) > 0 {
			stage1Perturbed = true
			s1Overlay, s1OverlayDigests, err = writeOverlayWithOverrides(selfDir, s1OutDir, passes, s1Out, overrides)
			if err != nil {
				return nil, fmt.Errorf("stage 1 perturbed overlay: %w", err)
			}
		}
	}

	// Stage 2: build from Stage 1's generated Go passes via Go -overlay.
	stage2Bin := filepath.Join(tmpDir, "stage2_selfhostc")
	if err := buildCompilerBinary(wireDir, stage2Bin, s1Overlay, env); err != nil {
		return nil, fmt.Errorf("stage 2 build: %w", err)
	}
	s2OutDir := filepath.Join(tmpDir, "stage2_out")
	s2Out, s2Overlay, s2OverlayDigests, err := runStage(2, stage2Bin, selfDir, s2OutDir, passes, env, s1OverlayDigests)
	if err != nil {
		return nil, fmt.Errorf("stage 2 compile: %w", err)
	}
	if err := verifyStageLinkage(2, "stage 1", s1Out, s2Out, !stage1Perturbed); err != nil {
		return nil, err
	}
	stage2Perturbed := false
	if opts.PerturbStageOutput != nil {
		overrides, err := opts.PerturbStageOutput(2, s2Out)
		if err != nil {
			return nil, fmt.Errorf("perturb stage 2: %w", err)
		}
		if len(overrides) > 0 {
			stage2Perturbed = true
			s2Overlay, s2OverlayDigests, err = writeOverlayWithOverrides(selfDir, s2OutDir, passes, s2Out, overrides)
			if err != nil {
				return nil, fmt.Errorf("stage 2 perturbed overlay: %w", err)
			}
		}
	}

	// Stage 3: build from Stage 2's generated Go passes via Go -overlay.
	stage3Bin := filepath.Join(tmpDir, "stage3_selfhostc")
	if err := buildCompilerBinary(wireDir, stage3Bin, s2Overlay, env); err != nil {
		return nil, fmt.Errorf("stage 3 build: %w", err)
	}
	s3OutDir := filepath.Join(tmpDir, "stage3_out")
	s3Out, _, _, err := runStage(3, stage3Bin, selfDir, s3OutDir, passes, env, s2OverlayDigests)
	if err != nil {
		return nil, fmt.Errorf("stage 3 compile: %w", err)
	}
	if err := verifyStageLinkage(3, "stage 2", s2Out, s3Out, !stage2Perturbed); err != nil {
		return nil, err
	}

	mismatches := compareStage2And3(passes, s2Out, s3Out)

	loc, err := MeasureLOC(wireDir)
	if err != nil {
		return nil, fmt.Errorf("measure LOC: %w", err)
	}

	rep := &BootstrapReport{
		Seed:       seedOut,
		Stage1:     s1Out,
		Stage2:     s2Out,
		Stage3:     s3Out,
		Stage2Eq3:  len(mismatches) == 0,
		Mismatches: mismatches,
		LOC:        loc,
	}
	if opts.KeepWorkDir {
		rep.Stage1Binary = stage1Bin
		rep.Stage2Binary = stage2Bin
		rep.Stage3Binary = stage3Bin
		rep.WorkDir = tmpDir
	}
	return rep, nil
}

// Stage3CheckResult summarizes a Stage-3 build & compile pass executed from a
// concrete Stage-2 output set (optionally perturbed via stage2Overrides).
type Stage3CheckResult struct {
	Stage3       StageOutput
	Stage2Eq3    bool
	Mismatches   []string
	Stage3Binary string // populated only when KeepWorkDir=true
	WorkDir      string // populated only when KeepWorkDir=true
}

// RunStage3FromStage2 builds a Stage-3 compiler binary directly from Stage 2's
// generated passes (with optional passName -> GoCode overrides applied to Stage 2's
// overlay), compiles all 5 passes, and compares Stage 3 against unperturbed Stage 2.
func RunStage3FromStage2(opts BootstrapOptions, stage2 StageOutput, stage2Overrides map[string][]byte) (*Stage3CheckResult, error) {
	wireDir, err := filepath.Abs(opts.WireDir)
	if err != nil {
		return nil, err
	}
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	tmpDir, err := os.MkdirTemp("", "fari5-selfhost-stage3-*")
	if err != nil {
		return nil, err
	}
	if !opts.KeepWorkDir {
		defer os.RemoveAll(tmpDir)
	}
	env := offlineEnv(opts.ExtraEnv)
	passes := DefaultPasses()

	s2Overlay, s2OverlayDigests, err := writeOverlayWithOverrides(selfDir, filepath.Join(tmpDir, "stage2_in"), passes, stage2, stage2Overrides)
	if err != nil {
		return nil, fmt.Errorf("stage 2 overlay: %w", err)
	}
	stage3Bin := filepath.Join(tmpDir, "stage3_selfhostc")
	if err := buildCompilerBinary(wireDir, stage3Bin, s2Overlay, env); err != nil {
		return nil, fmt.Errorf("stage 3 build: %w", err)
	}
	s3Out, _, _, err := runStage(3, stage3Bin, selfDir, filepath.Join(tmpDir, "stage3_out"), passes, env, s2OverlayDigests)
	if err != nil {
		return nil, fmt.Errorf("stage 3 compile: %w", err)
	}
	if err := verifyStageLinkage(3, "stage 2", stage2, s3Out, len(stage2Overrides) == 0); err != nil {
		return nil, err
	}
	mismatches := compareStage2And3(passes, stage2, s3Out)
	res := &Stage3CheckResult{
		Stage3:     s3Out,
		Stage2Eq3:  len(mismatches) == 0,
		Mismatches: mismatches,
	}
	if opts.KeepWorkDir {
		res.Stage3Binary = stage3Bin
		res.WorkDir = tmpDir
	}
	return res, nil
}

// verifyStageLinkage proves that stage N's compiled binary genuinely linked every
// pass produced by stage N-1 rather than falling back to checked-in gen/ on disk.
func verifyStageLinkage(stage int, prevLabel string, prev, cur StageOutput, verifyPerPassAudit bool) error {
	wantCompiler := prev.Provenance.CompilerDigest
	if wantCompiler == "" {
		return fmt.Errorf("stage %d linkage check failed: missing %s compiler_digest", stage, prevLabel)
	}
	wantPkg := make(map[string]string, len(DefaultPasses()))
	for _, p := range DefaultPasses() {
		wantPkg[p.Name] = p.GoPackage
	}
	prevProvSrc := make(map[string]string, len(prev.Provenance.Passes))
	for _, pp := range prev.Provenance.Passes {
		prevProvSrc[pp.Module] = pp.SourceDigest
	}
	for _, lp := range cur.Provenance.Passes {
		if lp.CompilerDigest != wantCompiler {
			return fmt.Errorf("stage %d binary linked pass %s with compiler_digest=%q, want %s compiler_digest=%q; overlay linkage broken",
				stage, lp.Module, lp.CompilerDigest, prevLabel, wantCompiler)
		}
		var prevIface InterfaceArtifact
		expectedSrc := prevProvSrc[lp.Module]
		if verifyPerPassAudit {
			art, ok := prev.Passes[lp.Module]
			if !ok || len(art.InterfaceJSON) == 0 {
				return fmt.Errorf("stage %d linkage check missing %s interface artifact for pass %s", stage, prevLabel, lp.Module)
			}
			if err := json.Unmarshal(art.InterfaceJSON, &prevIface); err != nil {
				return fmt.Errorf("stage %d linkage check decode %s interface for pass %s: %w", stage, prevLabel, lp.Module, err)
			}
			expectedSrc = prevIface.SourceDigest
		} else if expectedSrc == "" {
			if art, ok := cur.Passes[lp.Module]; ok && len(art.InterfaceJSON) > 0 {
				var curIface InterfaceArtifact
				if json.Unmarshal(art.InterfaceJSON, &curIface) == nil {
					expectedSrc = curIface.SourceDigest
				}
			}
		}
		code, err := ircheckpolicy.TryCheckStageLinkage(ircheckpolicy.StageLinkReq{
			StageNum: int64(stage), PrevLabel: prevLabel, PassName: lp.Module, GoPkg: wantPkg[lp.Module],
			LinkedPkg: lp.GoPackage, LinkedMod: lp.Module, LinkedSrc: lp.SourceDigest, ExpectedSrc: expectedSrc,
			LinkedComp: lp.CompilerDigest, LinkedIface: lp.InterfaceDigest, LinkedPlan: lp.PlanDigest, LinkedAudit: lp.AuditDigest,
			PrevAudit: prevIface.SelfHostAuditDigest, PrevSrc: prevIface.SourceDigest, PrevIface: prevIface.InterfaceDigest, PrevPlan: prevIface.PlanDigest,
			StrictPrev: verifyPerPassAudit,
		})
		if err != nil {
			return fmt.Errorf("stage %d linkage policy check failed for pass %s: %w", stage, lp.Module, err)
		}
		switch code {
		case 0:
		case 1:
			return fmt.Errorf("stage %d linkage check failed for pass %s: linked package %q does not match expected %q", stage, lp.Module, lp.GoPackage, wantPkg[lp.Module])
		case 2:
			return fmt.Errorf("stage %d linkage check failed for pass %s: linked source_digest %q does not match expected %q", stage, lp.Module, lp.SourceDigest, expectedSrc)
		case 3:
			return fmt.Errorf("stage %d linkage check failed for pass %s: missing digest field", stage, lp.Module)
		case 5:
			return fmt.Errorf("stage %d binary linked seed pass %s (audit_digest=%q compiler_digest=%q), want %s", stage, lp.Module, lp.AuditDigest, lp.CompilerDigest, prevLabel)
		default:
			return fmt.Errorf("stage %d binary linked pass %s with mismatched digests (audit=%q src=%q iface=%q plan=%q), want %s (audit=%q src=%q iface=%q plan=%q)",
				stage, lp.Module,
				lp.AuditDigest, lp.SourceDigest, lp.InterfaceDigest, lp.PlanDigest,
				prevLabel,
				prevIface.SelfHostAuditDigest, prevIface.SourceDigest, prevIface.InterfaceDigest, prevIface.PlanDigest)
		}
	}
	return nil
}

func compareStage2And3(passes []PassSpec, s2Out, s3Out StageOutput) []string {
	pairs := make([]ircheckpolicy.StageArtifactPair, len(passes))
	for i, p := range passes {
		a2, a3 := s2Out.Passes[p.Name], s3Out.Passes[p.Name]
		pairs[i] = ircheckpolicy.StageArtifactPair{
			PassName: p.Name, GoSha2: a2.GoSHA256, GoSha3: a3.GoSHA256, GoEq: bytes.Equal(a2.GoCode, a3.GoCode),
			IfaceSha2: a2.InterfaceSHA256, IfaceSha3: a3.InterfaceSHA256, IfaceEq: bytes.Equal(a2.InterfaceJSON, a3.InterfaceJSON),
		}
	}
	parts, err := ircheckpolicy.TryCompareStage2And3(s2Out.Provenance.CompilerDigest, s3Out.Provenance.CompilerDigest, pairs)
	if err != nil {
		return []string{"compare stage 2 and 3 policy error: " + err.Error()}
	}
	msg := renderIrParts(parts)
	if msg == "" {
		return nil
	}
	raw := strings.Split(strings.TrimSuffix(msg, "\x00"), "\x00")
	return raw
}

// QueryBinaryProvenance runs `selfhostc -provenance` and decodes its linked pass digests.
func QueryBinaryProvenance(binPath string, extraEnv []string) (CompilerProvenance, error) {
	cmd := exec.Command(binPath, "-provenance")
	cmd.Env = offlineEnv(extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return CompilerProvenance{}, fmt.Errorf("selfhostc -provenance failed: %w\n%s", err, string(out))
	}
	var prov CompilerProvenance
	if err := json.Unmarshal(out, &prov); err != nil {
		return CompilerProvenance{}, fmt.Errorf("decode provenance JSON: %w\nraw: %s", err, string(out))
	}
	if prov.CompilerDigest == "" || len(prov.Passes) != len(DefaultPasses()) {
		return CompilerProvenance{}, fmt.Errorf("incomplete provenance report: %+v", prov)
	}
	return prov, nil
}

// CompileWithBinary invokes a built selfhostc binary on one .fari source file.
func CompileWithBinary(binPath, fariPath, goPkg, outDir string, extraEnv []string) (StagePassArtifact, string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return StagePassArtifact{}, "", err
	}
	outGo := filepath.Join(outDir, "pass_gen.go")
	outIface := filepath.Join(outDir, "interface.json")
	cmd := exec.Command(binPath, "-in", fariPath, "-pkg", goPkg, "-out-go", outGo, "-out-iface", outIface)
	cmd.Env = offlineEnv(extraEnv)
	combined, err := cmd.CombinedOutput()
	if err != nil {
		return StagePassArtifact{}, string(combined), fmt.Errorf("selfhostc failed: %w\n%s", err, string(combined))
	}
	goBytes, err := os.ReadFile(outGo)
	if err != nil {
		return StagePassArtifact{}, string(combined), err
	}
	ifaceBytes, err := os.ReadFile(outIface)
	if err != nil {
		return StagePassArtifact{}, string(combined), err
	}
	return StagePassArtifact{
		GoCode:          goBytes,
		GoSHA256:        SHA256Hex(goBytes),
		InterfaceJSON:   ifaceBytes,
		InterfaceSHA256: SHA256Hex(ifaceBytes),
	}, string(combined), nil
}

// BuildMutatedCompiler compiles a selfhostc binary with deliberate source overrides
// applied to one or more gen/<pkg>/pass_gen.go files via Go -overlay (for mutation oracles).
func BuildMutatedCompiler(wireDir, workDir string, genRelOverrides map[string][]byte) (string, error) {
	wireAbs, err := filepath.Abs(wireDir)
	if err != nil {
		return "", err
	}
	selfDir := filepath.Join(wireAbs, "fari5app", "selfhost")
	replace := make(map[string]string, len(genRelOverrides))
	keys := make([]string, 0, len(genRelOverrides))
	for rel := range genRelOverrides {
		keys = append(keys, rel)
	}
	sort.Strings(keys)
	for idx, rel := range keys {
		mutPath := filepath.Join(workDir, fmt.Sprintf("mut_%d.go", idx))
		if err := os.WriteFile(mutPath, genRelOverrides[rel], 0o600); err != nil {
			return "", err
		}
		replace[filepath.Join(selfDir, rel)] = mutPath
	}
	overlayPath := filepath.Join(workDir, "mut_overlay.json")
	ovBytes, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(overlayPath, ovBytes, 0o600); err != nil {
		return "", err
	}
	binPath := filepath.Join(workDir, "mutated_selfhostc")
	if err := buildCompilerBinary(wireAbs, binPath, overlayPath, offlineEnv(nil)); err != nil {
		return "", err
	}
	return binPath, nil
}

// MeasureLOC counts non-blank lines across authored .fari compiler passes,
// maintained Go selfhost driver files, maintained Go compiler core packages
// imported by selfhostc (frontend, ir, caps, emitgo), generated Go pass libraries,
// and Go tests independently.
func MeasureLOC(wireDir string) (LOCReport, error) {
	fari5Dir := filepath.Join(wireDir, "fari5app")
	selfDir := filepath.Join(fari5Dir, "selfhost")
	rep := LOCReport{
		PerPassFariLOC:          make(map[string]int),
		PerPkgGoCompilerCoreLOC: make(map[string]int),
	}

	passRoles := map[string]string{
		"lexer_tables":      "byte classifier, keyword/Go-reserved tables, chunked lexer state machine",
		"parser_tables":     "declaration classifier, operator precedence/parenthesization tables, Arena AST builder",
		"type_effect_check": "binary type rules, effect subset checks, linear/affine/escape scope checker, serializability",
		"plan_verify":       "loop/budget bounds, Kahn call-graph cycle detector, quorum & exhaustiveness checks",
		"lower_opt":         "Int64 constant folding, dead-inst elimination, ascending-cost PQueue scheduler",
	}

	for _, p := range DefaultPasses() {
		n, err := countLines(filepath.Join(selfDir, p.SourceRel))
		if err != nil {
			return rep, err
		}
		rep.PerPassFariLOC[p.Name] = n
		rep.AuthoredFariLOC += n
		rep.Components = append(rep.Components, ComponentOwnership{
			Component: "selfhost/passes/" + p.Name,
			Language:  "fari",
			Role:      passRoles[p.Name],
			LOC:       n,
		})

		gn, err := countLines(filepath.Join(selfDir, p.GenRel))
		if err != nil && !os.IsNotExist(err) {
			return rep, err
		}
		if err == nil {
			rep.GeneratedGoLOC += gn
		}
	}

	// Dynamically count all authored Go driver files and Go test files under selfhost/ (excluding gen/).
	err := filepath.WalkDir(selfDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == filepath.Join(selfDir, "gen") {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		n, err := countLines(path)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, "_test.go") {
			rep.TestGoLOC += n
		} else {
			rep.AuthoredGoDriverLOC += n
		}
		return nil
	})
	if err != nil {
		return rep, fmt.Errorf("walk selfhost driver Go files: %w", err)
	}
	rep.Components = append(rep.Components, ComponentOwnership{
		Component: "selfhost/driver",
		Language:  "go",
		Role:      "3-stage bootstrap orchestration, overlay provenance, pass adapters, CLI driver (selfhostc)",
		LOC:       rep.AuthoredGoDriverLOC,
	})

	// Count authored Go production LOC in the compiler core packages imported by selfhostc.
	corePkgs := []struct {
		name string
		role string
	}{
		{"frontend", "full lexer, parser, formatter, and AST-to-IR lowering"},
		{"ir", "application IR schema, full type/effect/bound/match verifier, digests, and explain"},
		{"caps", "target capability registry and admission gate"},
		{"emitgo", "Go code emitter and runtime helpers"},
	}
	for _, cp := range corePkgs {
		pkgDir := filepath.Join(fari5Dir, cp.name)
		pkgLOC, err := countGoProdLines(pkgDir)
		if err != nil {
			return rep, fmt.Errorf("count Go core package %s: %w", cp.name, err)
		}
		rep.PerPkgGoCompilerCoreLOC[cp.name] = pkgLOC
		rep.AuthoredGoCompilerCoreLOC += pkgLOC
		rep.Components = append(rep.Components, ComponentOwnership{
			Component: "fari5app/" + cp.name,
			Language:  "go",
			Role:      cp.role,
			LOC:       pkgLOC,
		})
	}

	rep.TotalAuthoredGoLOC = rep.AuthoredGoDriverLOC + rep.AuthoredGoCompilerCoreLOC
	if subDenom := rep.AuthoredFariLOC + rep.AuthoredGoDriverLOC; subDenom > 0 {
		rep.SelfhostSubtreeFariSharePercent = (float64(rep.AuthoredFariLOC) * 100.0) / float64(subDenom)
	}
	if fullDenom := rep.AuthoredFariLOC + rep.TotalAuthoredGoLOC; fullDenom > 0 {
		rep.CompilerPipelineFariSharePercent = (float64(rep.AuthoredFariLOC) * 100.0) / float64(fullDenom)
	}
	return rep, nil
}

func countGoProdLines(dir string) (int, error) {
	total := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") {
			return nil
		}
		n, err := countLines(path)
		if err != nil {
			return err
		}
		total += n
		return nil
	})
	return total, err
}

func countLines(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n, nil
}

// publishFile atomically writes data to path via a temp file in the target directory
// followed by chmod 0644 and rename, leaving any existing file intact on error.
func publishFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".selfhost-publish-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func offlineEnv(extra []string) []string {
	env := append([]string{}, os.Environ()...)
	env = append(env, "GOPROXY=off", "GOWORK=off")
	env = append(env, extra...)
	return env
}

func buildCompilerBinary(wireDir, outBin, overlayPath string, env []string) error {
	args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", outBin}
	if overlayPath != "" {
		args = append(args, "-overlay", overlayPath)
	}
	args = append(args, "./fari5app/selfhost/cmd/selfhostc")
	cmd := exec.Command("go", args...)
	cmd.Dir = wireDir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go %s failed: %w\n%s", strings.Join(args, " "), err, string(out))
	}
	return nil
}

func runSeedStage(selfDir, stageOutDir string, passes []PassSpec) (StageOutput, string, map[string]string, error) {
	so := StageOutput{
		Stage:  0,
		Passes: make(map[string]StagePassArtifact, len(passes)),
	}
	replace := make(map[string]string, len(passes))
	overlayDigests := make(map[string]string, len(passes))
	for _, p := range passes {
		srcPath := filepath.Join(selfDir, p.SourceRel)
		_, out, err := SeedCompilePass(srcPath, p.GoPackage)
		if err != nil {
			return so, "", nil, fmt.Errorf("seed pass %s: %w", p.Name, err)
		}
		passOutDir := filepath.Join(stageOutDir, p.GoPackage)
		if err := os.MkdirAll(passOutDir, 0o755); err != nil {
			return so, "", nil, err
		}
		dstGo := filepath.Join(passOutDir, "pass_gen.go")
		if err := os.WriteFile(dstGo, out.Code, 0o600); err != nil {
			return so, "", nil, err
		}
		sha := SHA256Hex(out.Code)
		so.Passes[p.Name] = StagePassArtifact{
			Pass:     p,
			GoCode:   out.Code,
			GoSHA256: sha,
		}
		replace[filepath.Join(selfDir, p.GenRel)] = dstGo
		overlayDigests[p.Name] = sha
	}
	overlayPath := filepath.Join(stageOutDir, "overlay.json")
	ovBytes, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return so, "", nil, err
	}
	if err := os.WriteFile(overlayPath, ovBytes, 0o600); err != nil {
		return so, "", nil, err
	}
	return so, overlayPath, overlayDigests, nil
}

func runStage(stage int, binPath, selfDir, stageOutDir string, passes []PassSpec, env []string, inputDigests map[string]string) (StageOutput, string, map[string]string, error) {
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		return StageOutput{}, "", nil, fmt.Errorf("read stage %d binary: %w", stage, err)
	}
	prov, err := QueryBinaryProvenance(binPath, env)
	if err != nil {
		return StageOutput{}, "", nil, fmt.Errorf("query stage %d provenance: %w", stage, err)
	}
	var copiedInputs map[string]string
	if len(inputDigests) > 0 {
		copiedInputs = make(map[string]string, len(inputDigests))
		for k, v := range inputDigests {
			copiedInputs[k] = v
		}
	}
	so := StageOutput{
		Stage:               stage,
		BinarySHA256:        SHA256Hex(binBytes),
		InputOverlayDigests: copiedInputs,
		Provenance:          prov,
		Passes:              make(map[string]StagePassArtifact, len(passes)),
	}
	replace := make(map[string]string, len(passes))
	overlayDigests := make(map[string]string, len(passes))
	for _, p := range passes {
		passOutDir := filepath.Join(stageOutDir, p.GoPackage)
		art, _, err := CompileWithBinary(binPath, filepath.Join(selfDir, p.SourceRel), p.GoPackage, passOutDir, env)
		if err != nil {
			return so, "", nil, fmt.Errorf("pass %s: %w", p.Name, err)
		}
		art.Pass = p
		so.Passes[p.Name] = art
		replace[filepath.Join(selfDir, p.GenRel)] = filepath.Join(passOutDir, "pass_gen.go")
		overlayDigests[p.Name] = art.GoSHA256
	}
	overlayPath := filepath.Join(stageOutDir, "overlay.json")
	ovBytes, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return so, "", nil, err
	}
	if err := os.WriteFile(overlayPath, ovBytes, 0o600); err != nil {
		return so, "", nil, err
	}
	return so, overlayPath, overlayDigests, nil
}

func writeOverlayWithOverrides(selfDir, stageOutDir string, passes []PassSpec, base StageOutput, overrides map[string][]byte) (string, map[string]string, error) {
	known := make(map[string]bool, len(passes))
	for _, p := range passes {
		known[p.Name] = true
	}
	for name := range overrides {
		if !known[name] {
			return "", nil, fmt.Errorf("unknown pass override %q", name)
		}
	}
	perturbDir := filepath.Join(stageOutDir, "perturbed_overlay")
	if err := os.MkdirAll(perturbDir, 0o755); err != nil {
		return "", nil, err
	}
	replace := make(map[string]string, len(passes))
	digests := make(map[string]string, len(passes))
	for _, p := range passes {
		code := base.Passes[p.Name].GoCode
		if ov, ok := overrides[p.Name]; ok {
			code = ov
		}
		if len(code) == 0 {
			return "", nil, fmt.Errorf("missing Go code for pass %s in overlay", p.Name)
		}
		dst := filepath.Join(perturbDir, p.GoPackage+"_pass_gen.go")
		if err := os.WriteFile(dst, code, 0o600); err != nil {
			return "", nil, err
		}
		replace[filepath.Join(selfDir, p.GenRel)] = dst
		digests[p.Name] = SHA256Hex(code)
	}
	overlayPath := filepath.Join(perturbDir, "overlay.json")
	ovBytes, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(overlayPath, ovBytes, 0o600); err != nil {
		return "", nil, err
	}
	return overlayPath, digests, nil
}
