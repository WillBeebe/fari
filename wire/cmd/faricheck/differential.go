package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type options struct{ generator, seed, budget string }

func parseOptions(getenv func(string) string) (options, error) {
	value := func(k, d string) string {
		if s := getenv(k); s != "" {
			return s
		}
		return d
	}
	o := options{value("FARI_DIFF_GENERATOR", "v2"), value("FARI_DIFF_SEED", "1"), value("FARI_DIFF_BUDGET", "16")}
	if o.generator != "v1" && o.generator != "v2" {
		return o, errors.New("FARI_DIFF_GENERATOR must be v1 or v2")
	}
	seed, err := strconv.ParseUint(o.seed, 10, 64)
	if err != nil || strconv.FormatUint(seed, 10) != o.seed {
		return o, errors.New("FARI_DIFF_SEED must be an unsigned 64-bit decimal integer without leading zeros")
	}
	budget, err := strconv.ParseUint(o.budget, 10, 31)
	if err != nil || budget == 0 || strconv.FormatUint(budget, 10) != o.budget {
		return o, errors.New("FARI_DIFF_BUDGET must be a positive 32-bit decimal integer without leading zeros")
	}
	return o, nil
}

// Never mix a stale counterexample with a new run.
func freshDir(path string) (string, error) {
	if path == "" {
		root := filepath.Join("..", "runs")
		if err := os.MkdirAll(root, 0755); err != nil {
			return "", err
		}
		return os.MkdirTemp(root, "differential.")
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", err
	}
	if err := os.Mkdir(path, 0755); err != nil {
		return "", fmt.Errorf("FARI_DIFF_OUT must be a fresh directory: %w", err)
	}
	return path, nil
}

func differential(stdout io.Writer) (err error) {
	o, err := parseOptions(os.Getenv)
	if err != nil {
		return usageError{err}
	}
	dir, err := freshDir(os.Getenv("FARI_DIFF_OUT"))
	if err != nil {
		return usageError{err}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(dir, "run.log"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	out := io.MultiWriter(stdout, log)
	fmt.Fprintf(out, "Differential check with generator %s, seed %s and budget %s. Results in %s\n", o.generator, o.seed, o.budget, dir)
	defer func() {
		if err != nil {
			fmt.Fprintln(log, err)
		}
	}()
	if _, err := exec.LookPath("erlc"); err != nil {
		return err
	}
	probe := exec.Command("erl", "+S", "2:2", "-noshell", "-eval", "io:put_chars(erlang:system_info(otp_release)), halt().")
	probe.Stderr = out
	b, err := probe.Output()
	if err != nil {
		return fmt.Errorf("query Erlang release: %w", err)
	}
	release, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || release < 27 {
		return fmt.Errorf("Erlang/OTP 27+ required, found %q", b)
	}
	if err := runGo(out, "version"); err != nil {
		return err
	}
	fmt.Fprintf(out, "Erlang/OTP %d\n", release)
	if err := media(out); err != nil {
		return err
	}
	if err := million8Checks(".", out); err != nil {
		return err
	}
	if err := runGo(out, "test", "-mod=readonly", "-count=1", "./million8cat", "./cmd/observation-replay", "./internal/observation", "./cmd/faridiff",
		"./fari4/coordinator/...", "./fari4/media/...", "./fari5/...", "./cmd/media-eval", "./fari4/modules"); err != nil {
		return err
	}
	if err := runGo(out, "test", "-mod=readonly", "-count=1", "-run", "Async|TextLiteral|AwaitGroupAnyFirstVerified",
		"./cmd/faric", "./fari4", "./fari4/codegen", "./actor"); err != nil {
		return err
	}
	return runGo(out, "run", "-mod=readonly", "./cmd/faridiff", "-generator", o.generator, "-seed", o.seed, "-budget", o.budget, "-out", filepath.Join(dir, "witness"))
}

var million8VetPkgs = []string{
	"./million8cat",
	"./fari5",
	"./fari5/plan",
	"./fari5/runtime",
	"./fari4/modules",
	"./fari5app/ir",
	"./fari5app/frontend",
	"./fari5app/caps",
	"./fari5app/eval",
	"./fari5app/emitgo",
	"./fari5app/emitjs",
	"./fari5app/emitpy",
	"./fari5app/emitotp",
	"./fari5app/examples",
	"./cmd/faric",
	"./cmd/faricheck",
}

var million8Suites = []suite{
	{
		pkg:  "./million8cat",
		race: true,
		required: []string{
			"TestCatalogSchemasAndImmutability",
			"TestLegacyBundlePinParity",
			"TestValidParentJoinMatrix",
			"TestResolveAndExtractBandBin",
			"TestResolveAndExtractFeature",
			"TestResolveAndExtractTile",
			"TestConstantsAndByteCodecPin",
			"TestGoldenVectors",
			"TestAllOneMillionIDsAcrossAllLanes",
			"TestReservedIDsAndMalformedInputsRejected",
			"TestPackWordsAndUnpackWords",
			"TestBundleDigest",
			"TestPaddedWindowWords",
			"TestByteWindowFramingAndTrailingZeros",
			"TestDecodeByteWindowRejectsInvalidWindows",
			"TestParseRoutingRouteText",
			"TestCaptionRecordEncodeAndParse",
		},
	},
	{
		pkg:     "./fari5",
		pattern: "TestMillion8",
		required: []string{
			"TestMillion8ParseAndFormatIdempotent",
			"TestMillion8CompileContractExplainAndDigests",
			"TestMillion8ExactPackedByteBudget",
			"TestMillion8UniqueJoinForeignClockAndLegacySchemas",
			"TestMillion8CodegenGoAndErlang",
			"TestMillion8ReferenceInterpreterRFC7Cases",
			"TestMillion8DiagnosticsSpanAccurate",
			"TestMillion8NoForbiddenImports",
		},
	},
	{
		pkg:     "./fari5/runtime",
		race:    true,
		pattern: "TestReplay8JSONTrace|TestConcurrentAndInterleavedOrderInvariance|TestInterruptionRecoveryDeadlineAndRaceCancellation|TestObserve8ValidationQuotasAndRecording|TestAllZeroWordIsNotGap|TestUniqueOverlapAndUncertainClockWatermark|TestUnusedLaneReservedIDsEventQuotaAndImmutability",
		required: []string{
			"TestReplay8JSONTrace",
			"TestConcurrentAndInterleavedOrderInvariance",
			"TestInterruptionRecoveryDeadlineAndRaceCancellation",
			"TestObserve8ValidationQuotasAndRecording",
			"TestAllZeroWordIsNotGap",
			"TestUniqueOverlapAndUncertainClockWatermark",
			"TestUnusedLaneReservedIDsEventQuotaAndImmutability",
		},
	},
	{
		pkg:     "./fari4/modules",
		race:    true,
		pattern: "TestConversationPinsAndCache|TestConversationV2PinsAndWarmCacheDrift|TestApplicationPinsAndDisjointABIs|TestApplicationV2PinsAndMixedGraph",
		required: []string{
			"TestConversationPinsAndCache",
			"TestConversationV2PinsAndWarmCacheDrift",
			"TestApplicationPinsAndDisjointABIs",
			"TestApplicationV2PinsAndMixedGraph",
		},
	},
	{
		pkg:     "./fari5app/ir",
		pattern: "TestMillion8|TestEffectiveABIAndDigestSensitivity",
		required: []string{
			"TestMillion8TypesEqualityAndSchemaInvariance",
			"TestMillion8ConstLiteralValidation",
			"TestMillion8AllOpsValidAndJSONRoundTrip",
			"TestMillion8StaticBoundsAndTypeDiagnostics",
			"TestMillion8RejectJSONEncodeDecode",
			"TestEffectiveABIAndDigestSensitivity",
			"TestMillion8IRNoForbiddenImports",
		},
	},
	{
		pkg:     "./fari5app/frontend",
		pattern: "TestMillion8Frontend",
		required: []string{
			"TestMillion8FrontendEndToEndAndFormatterIdempotent",
			"TestMillion8FrontendLiteralValidation",
			"TestMillion8FrontendSchemaInvariance",
			"TestMillion8FrontendStaticBoundsDiagnostics",
			"TestMillion8FrontendRejectsJSONEncodeDecode",
			"TestMillion8FrontendShadowingUserFunctionsPreservesV1",
			"TestMillion8FrontendEffectiveABIIffUsed",
			"TestMillion8FrontendNoForbiddenImports",
		},
	},
	{
		pkg:     "./fari5app/caps",
		pattern: "TestMillion8TargetAdmissionsAndRejections",
		required: []string{
			"TestMillion8TargetAdmissionsAndRejections",
		},
	},
	{
		pkg:     "./fari5app/eval",
		pattern: "TestMillion8Eval",
		required: []string{
			"TestMillion8EvalFullOpsAndRoundTrips",
			"TestMillion8EvalRejectsInvalidInputsAndTile144WithoutPanic",
		},
	},
	{
		pkg:     "./fari5app/emitgo",
		pattern: "TestEmitGoPreservesV1CleanlyWithoutMillion8Runtime|TestWordToolsExampleParityEvalAndCompiledGo|TestEmitGoMillion8AllOpsTile144AndRepeatSwapParity",
		required: []string{
			"TestEmitGoPreservesV1CleanlyWithoutMillion8Runtime",
			"TestWordToolsExampleParityEvalAndCompiledGo",
			"TestEmitGoMillion8AllOpsTile144AndRepeatSwapParity",
		},
	},
	{
		pkg:     "./fari5app/emitjs",
		pattern: "TestEmitJSRejectsMillion8FailClosed",
		required: []string{
			"TestEmitJSRejectsMillion8FailClosed",
		},
	},
	{
		pkg:     "./fari5app/emitpy",
		pattern: "TestEmitPyRejectsMillion8FailClosed",
		required: []string{
			"TestEmitPyRejectsMillion8FailClosed",
		},
	},
	{
		pkg:     "./fari5app/emitotp",
		pattern: "TestEmitOTPRejectsMillion8FailClosed",
		required: []string{
			"TestEmitOTPRejectsMillion8FailClosed",
		},
	},
	{
		pkg:     "./cmd/faric",
		pattern: "TestMillion8ConversationCLI|TestMillion8WordToolsAppCLI|TestOfflineDecisionCompiler",
		required: []string{
			"TestMillion8ConversationCLI",
			"TestMillion8WordToolsAppCLI",
			"TestOfflineDecisionCompiler",
		},
	},
}

func million8Checks(dir string, out io.Writer) error {
	return runMediaSuites(dir, out, million8Suites, million8VetPkgs)
}
