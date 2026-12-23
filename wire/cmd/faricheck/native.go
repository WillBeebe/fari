package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
)

type suite struct {
	pkg      string
	required []string
	pattern  string
	env      []string
	race     bool
}

func native(platform string, out io.Writer) error {
	const js = "TestEmitJSSurfaceV3AllElementsEventsAndGoHTMLParity"
	const canonical = "TestFari2GofmtCanonicality"
	const guide = "TestSwiftLibraryGuideCompileRunAndInterpParity"
	const machines = "TestSwiftSurfaceMarkAndToggleMachines"
	var suites []suite
	switch platform {
	case "linux":
		suites = []suite{
			{pkg: "./cmd/faric", required: []string{"TestDualFari3FromAudio"}},
			{pkg: "./fari4/codegen", required: []string{"TestGuideBundleParity3700", js, js + "/gjs", js + "/node"}},
			{pkg: "./fari4/conformance", required: []string{"TestNectereGuideBundleParity"}},
			{pkg: "./compiler", required: []string{canonical, canonical + "/example_lib_hedge_host.fari", canonical + "/example_lib_hedge_scripted.fari"}},
			// Run the timed round in isolation without race instrumentation.
			{pkg: "./actor", required: []string{"TestMeshV1TenThousandActorBar", "TestExecuteV1TenThousandMemberChoirWAV"}, env: []string{"FARI_SCALE_TEST=1"}},
		}
	case "macos":
		suites = []suite{
			{pkg: "./timeline", required: []string{"TestReplacedTimelineInvalidatesCacheAndIndex"}},
			{pkg: "./fari5", required: []string{
				"TestCompile", "TestReject", "TestTraces", "TestTraces/correct", "TestTraces/clean",
			}},
			// The Linux differential job separately requires the OTP backend.
			{pkg: "./fari5", pattern: "^(TestNativeParity|TestWorkerReceipts)$/^Go$", required: []string{
				"TestNativeParity/Go", "TestWorkerReceipts/Go",
			}},
			{pkg: "./cmd/faric", required: []string{
				"TestOfflineDecisionCompiler", "TestConversationCLI", "TestSwiftCLIAndValidation",
				"TestSwiftEndToEndLibrarySurfaceMenuAndStylesheet",
			}},
			{pkg: "./fari4/stylesheet", required: []string{"TestCompileSwiftCompilesWithSwiftUI"}},
			{pkg: "./fari4/codegen", pattern: "^TestSwift(Library|Surface)", required: []string{
				guide, guide + "/top_level", guide + "/namespaced",
				"TestSwiftLibraryPureExpressionsAndInterpParity",
				"TestSwiftLibraryGenericsVerdictAndKeywordEscaping",
				"TestSwiftSurfaceNoticeCompileAndRun",
				machines, machines + "/mark", machines + "/toggle",
				"TestSwiftSurfaceSelectionParityAndBoundaryRejections",
				"TestSwiftSurfaceTaskStepsFullContract",
				"TestSwiftSurfaceMenuAppKitAndSwiftUI",
			}},
		}
	default:
		return usageError{fmt.Errorf("unknown native platform %q (want linux or macos)", platform)}
	}
	for _, s := range suites {
		if err := s.run(".", out); err != nil {
			return fmt.Errorf("%s: %w", s.pkg, err)
		}
	}
	return nil
}

func (s suite) run(dir string, out io.Writer) error {
	if s.pattern == "" {
		parents := map[string]bool{}
		for _, name := range s.required {
			top, _, _ := strings.Cut(name, "/")
			parents[regexp.QuoteMeta(top)] = true
		}
		s.pattern = "^(" + strings.Join(slices.Sorted(maps.Keys(parents)), "|") + ")$"
	}
	args := []string{"test", "-mod=readonly", "-count=1"}
	if s.race {
		args = append(args, "-race")
	}
	args = append(args, "-json", "-run", s.pattern, s.pkg)
	cmd := goCommand(args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, s.env...)
	cmd.Stderr = os.Stderr
	// Read stdout and stderr separately. The go command can write toolchain
	// diagnostics outside the JSON stream even when a test passes.
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	checkErr := checkEvents(pipe, out, s.required)
	if checkErr != nil {
		_, _ = io.Copy(io.Discard, pipe)
	}
	return errors.Join(checkErr, cmd.Wait())
}

// A package can pass with no matching test or with a skipped child.
func checkEvents(in io.Reader, out io.Writer, required []string) error {
	missing := map[string]bool{}
	for _, name := range required {
		missing[name] = true
	}
	var skipped, failed []string
	var finished bool
	dec := json.NewDecoder(in)
	for {
		var e struct{ Action, Package, Test, Output string }
		err := dec.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("decode go test events: %w", err)
		}
		if e.Output != "" {
			if _, err := io.WriteString(out, e.Output); err != nil {
				return err
			}
		}
		name := e.Test
		if name == "" {
			name = e.Package
		}
		switch e.Action {
		case "":
			return errors.New("go test event without an action")
		case "pass":
			if e.Test == "" && e.Package != "" {
				finished = true
			}
			delete(missing, e.Test)
		case "skip":
			skipped = append(skipped, name)
		case "fail", "build-fail":
			failed = append(failed, name)
		}
	}
	if len(missing)+len(skipped)+len(failed) > 0 {
		return fmt.Errorf("missing passes %v, skipped %v, failed %v", slices.Sorted(maps.Keys(missing)), skipped, failed)
	}
	if !finished {
		return errors.New("go test stream ended before the package passed")
	}
	return nil
}
