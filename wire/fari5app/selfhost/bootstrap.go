package selfhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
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

// StageOutput holds all 5 pass artifacts produced by one bootstrap stage.
type StageOutput struct {
	Stage int
	Passes map[string]StagePassArtifact
}

// LOCReport tracks maintained authored .fari compiler source separately from
// maintained Go seed code, generated Go packages, and tests.
type LOCReport struct {
	AuthoredFariLOC   int
	AuthoredGoSeedLOC int
	GeneratedGoLOC    int
	TestGoLOC         int
	FariSharePercent  float64
	PerPassFariLOC    map[string]int
}

// BootstrapOptions configures a 3-stage offline reproducible bootstrap run.
type BootstrapOptions struct {
	// WireDir is the path to fari-v5-moonshot/wire (Go module root).
	WireDir string
	// KeepWorkDir retains the temporary build directory for inspection (caller cleans up).
	KeepWorkDir bool
	// ExtraEnv appends additional environment variables for go build / exec.
	ExtraEnv []string
}

// BootstrapReport summarizes a complete 3-stage bootstrap run and Stage 2 == Stage 3 identity.
type BootstrapReport struct {
	Stage1       StageOutput
	Stage2       StageOutput
	Stage3       StageOutput
	Stage2Eq3    bool
	Mismatches   []string
	Stage3Binary string // populated only when KeepWorkDir=true
	WorkDir      string // populated only when KeepWorkDir=true
	LOC          LOCReport
}

// SeedCompilePass compiles one .fari pass directly with the Go seed (frontend + emitgo).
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
	return cres, out, nil
}

// WriteSeedGeneratedPasses emits all 5 gen/<pkg>/pass_gen.go files from passes/*.fari.
func WriteSeedGeneratedPasses(wireDir string) error {
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	for _, p := range DefaultPasses() {
		srcPath := filepath.Join(selfDir, p.SourceRel)
		_, out, err := SeedCompilePass(srcPath, p.GoPackage)
		if err != nil {
			return err
		}
		dst := filepath.Join(selfDir, p.GenRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, out.Code, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// RunBootstrap executes the full 3-stage offline reproducible bootstrap:
//   - Stage 1: build stage1 compiler from Go seed -> compile all 5 .fari passes
//   - Stage 2: build stage2 compiler with Stage-1 overlay -> compile all 5 .fari passes
//   - Stage 3: build stage3 compiler with Stage-2 overlay -> compile all 5 .fari passes
// Asserts byte-for-byte SHA-256 identity of every generated Go file and every
// fari.application/1 interface JSON between Stage 2 and Stage 3.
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

	// Stage 1: build from Go seed.
	stage1Bin := filepath.Join(tmpDir, "stage1_selfhostc")
	if err := buildCompilerBinary(wireDir, stage1Bin, "", env); err != nil {
		return nil, fmt.Errorf("stage 1 build: %w", err)
	}
	s1Out, s1Overlay, err := runStage(1, stage1Bin, selfDir, filepath.Join(tmpDir, "stage1_out"), passes, env)
	if err != nil {
		return nil, fmt.Errorf("stage 1 compile: %w", err)
	}

	// Stage 2: build from Stage 1's generated Go passes via Go -overlay.
	stage2Bin := filepath.Join(tmpDir, "stage2_selfhostc")
	if err := buildCompilerBinary(wireDir, stage2Bin, s1Overlay, env); err != nil {
		return nil, fmt.Errorf("stage 2 build: %w", err)
	}
	s2Out, s2Overlay, err := runStage(2, stage2Bin, selfDir, filepath.Join(tmpDir, "stage2_out"), passes, env)
	if err != nil {
		return nil, fmt.Errorf("stage 2 compile: %w", err)
	}

	// Stage 3: build from Stage 2's generated Go passes via Go -overlay.
	stage3Bin := filepath.Join(tmpDir, "stage3_selfhostc")
	if err := buildCompilerBinary(wireDir, stage3Bin, s2Overlay, env); err != nil {
		return nil, fmt.Errorf("stage 3 build: %w", err)
	}
	s3Out, _, err := runStage(3, stage3Bin, selfDir, filepath.Join(tmpDir, "stage3_out"), passes, env)
	if err != nil {
		return nil, fmt.Errorf("stage 3 compile: %w", err)
	}

	var mismatches []string
	for _, p := range passes {
		a2 := s2Out.Passes[p.Name]
		a3 := s3Out.Passes[p.Name]
		if a2.GoSHA256 != a3.GoSHA256 || !bytes.Equal(a2.GoCode, a3.GoCode) {
			mismatches = append(mismatches, fmt.Sprintf("%s Go code mismatch: stage2=%s stage3=%s", p.Name, a2.GoSHA256, a3.GoSHA256))
		}
		if a2.InterfaceSHA256 != a3.InterfaceSHA256 || !bytes.Equal(a2.InterfaceJSON, a3.InterfaceJSON) {
			mismatches = append(mismatches, fmt.Sprintf("%s interface JSON mismatch: stage2=%s stage3=%s", p.Name, a2.InterfaceSHA256, a3.InterfaceSHA256))
		}
	}

	loc, err := MeasureLOC(wireDir)
	if err != nil {
		return nil, fmt.Errorf("measure LOC: %w", err)
	}

	rep := &BootstrapReport{
		Stage1:     s1Out,
		Stage2:     s2Out,
		Stage3:     s3Out,
		Stage2Eq3:  len(mismatches) == 0,
		Mismatches: mismatches,
		LOC:        loc,
	}
	if opts.KeepWorkDir {
		rep.Stage3Binary = stage3Bin
		rep.WorkDir = tmpDir
	}
	return rep, nil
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
	idx := 0
	for rel, content := range genRelOverrides {
		mutPath := filepath.Join(workDir, fmt.Sprintf("mut_%d.go", idx))
		idx++
		if err := os.WriteFile(mutPath, content, 0o600); err != nil {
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

// MeasureLOC counts non-blank lines across authored .fari passes, maintained Go seed files,
// generated Go pass libraries, and Go tests independently.
func MeasureLOC(wireDir string) (LOCReport, error) {
	selfDir := filepath.Join(wireDir, "fari5app", "selfhost")
	rep := LOCReport{PerPassFariLOC: make(map[string]int)}
	for _, p := range DefaultPasses() {
		n, err := countLines(filepath.Join(selfDir, p.SourceRel))
		if err != nil {
			return rep, err
		}
		rep.PerPassFariLOC[p.Name] = n
		rep.AuthoredFariLOC += n

		gn, err := countLines(filepath.Join(selfDir, p.GenRel))
		if err == nil {
			rep.GeneratedGoLOC += gn
		}
	}
	for _, seedRel := range []string{"interface.go", "bootstrap.go", "cmd/selfhostc/main.go"} {
		n, err := countLines(filepath.Join(selfDir, seedRel))
		if err != nil {
			return rep, err
		}
		rep.AuthoredGoSeedLOC += n
	}
	if tn, err := countLines(filepath.Join(selfDir, "selfhost_test.go")); err == nil {
		rep.TestGoLOC = tn
	}
	denom := rep.AuthoredFariLOC + rep.AuthoredGoSeedLOC
	if denom > 0 {
		rep.FariSharePercent = (float64(rep.AuthoredFariLOC) * 100.0) / float64(denom)
	}
	return rep, nil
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

func runStage(stage int, binPath, selfDir, stageOutDir string, passes []PassSpec, env []string) (StageOutput, string, error) {
	so := StageOutput{
		Stage:  stage,
		Passes: make(map[string]StagePassArtifact, len(passes)),
	}
	replace := make(map[string]string, len(passes))
	for _, p := range passes {
		passOutDir := filepath.Join(stageOutDir, p.GoPackage)
		art, _, err := CompileWithBinary(binPath, filepath.Join(selfDir, p.SourceRel), p.GoPackage, passOutDir, env)
		if err != nil {
			return so, "", fmt.Errorf("pass %s: %w", p.Name, err)
		}
		art.Pass = p
		so.Passes[p.Name] = art
		replace[filepath.Join(selfDir, p.GenRel)] = filepath.Join(passOutDir, "pass_gen.go")
	}
	overlayPath := filepath.Join(stageOutDir, "overlay.json")
	ovBytes, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return so, "", err
	}
	if err := os.WriteFile(overlayPath, ovBytes, 0o600); err != nil {
		return so, "", err
	}
	return so, overlayPath, nil
}
