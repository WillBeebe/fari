package interp

import (
	"fmt"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// PublicObservation captures the declared public outcomes of one bounded run
// (Chapter 10: return value, exit tag, failure code, abort reason, trace events, output count).
type PublicObservation struct {
	ReturnValue Value
	Exit        spec.ExitKind
	FailCode    string
	AbortReason string
	Trace       []TraceEvent
	OutputCount int
}

// NonInterferenceCounterexample pinpoints the first private input variant whose
// public observation diverged from the baseline variant (index 0).
type NonInterferenceCounterexample struct {
	VariantIndex int
	Dimension    string // "exit", "fail_code", "return_value", "output_count", "trace"
	Baseline     PublicObservation
	Divergent    PublicObservation
	Detail       string
}

// NonInterferenceResult summarizes CheckNonInterference across all private variants.
type NonInterferenceResult struct {
	Holds          bool
	Runs           int
	Baseline       PublicObservation
	Counterexample *NonInterferenceCounterexample
}

// ObservePublic extracts the declared public observation from a Result.
func ObservePublic(res *Result) PublicObservation {
	if res == nil {
		return PublicObservation{}
	}
	return PublicObservation{
		ReturnValue: res.Value,
		Exit:        res.Exit,
		FailCode:    res.FailCode,
		AbortReason: res.AbortReason,
		Trace:       append([]TraceEvent(nil), res.Trace...),
		OutputCount: len(res.Trace) + len(res.Served),
	}
}

// CheckNonInterference runs fnName in mod with fixed publicArgs concatenated with
// each slice in privateVariants, comparing declared public observations (return
// value, exit tag, fail code, trace events, and output count) across all runs.
func CheckNonInterference(
	mod *spec.ModuleIR,
	fnName string,
	publicArgs []Value,
	privateVariants [][]Value,
	cfg Config,
) (*NonInterferenceResult, error) {
	if len(privateVariants) == 0 {
		return &NonInterferenceResult{Holds: true, Runs: 0}, nil
	}

	var baseline PublicObservation
	for i, priv := range privateVariants {
		args := make([]Value, 0, len(publicArgs)+len(priv))
		args = append(args, publicArgs...)
		args = append(args, priv...)

		res, err := Eval(mod, fnName, args, cfg)
		if err != nil {
			return nil, fmt.Errorf("non-interference run %d failed: %w", i, err)
		}
		obs := ObservePublic(res)
		if i == 0 {
			baseline = obs
			continue
		}
		if dim, detail, diff := diffPublicObservations(baseline, obs); diff {
			return &NonInterferenceResult{
				Holds:    false,
				Runs:     i + 1,
				Baseline: baseline,
				Counterexample: &NonInterferenceCounterexample{
					VariantIndex: i,
					Dimension:    dim,
					Baseline:     baseline,
					Divergent:    obs,
					Detail:       detail,
				},
			}, nil
		}
	}

	return &NonInterferenceResult{
		Holds:    true,
		Runs:     len(privateVariants),
		Baseline: baseline,
	}, nil
}

func diffPublicObservations(a, b PublicObservation) (dim, detail string, diff bool) {
	if a.Exit != b.Exit {
		return "exit", fmt.Sprintf("exit %s != %s", a.Exit, b.Exit), true
	}
	if a.FailCode != b.FailCode {
		return "fail_code", fmt.Sprintf("fail_code %q != %q", a.FailCode, b.FailCode), true
	}
	if a.AbortReason != b.AbortReason {
		return "exit", fmt.Sprintf("abort_reason %q != %q", a.AbortReason, b.AbortReason), true
	}
	if !a.ReturnValue.Equal(b.ReturnValue) {
		return "return_value", fmt.Sprintf("return %s != %s", a.ReturnValue, b.ReturnValue), true
	}
	if a.OutputCount != b.OutputCount {
		return "output_count", fmt.Sprintf("output_count %d != %d", a.OutputCount, b.OutputCount), true
	}
	if len(a.Trace) != len(b.Trace) {
		return "trace", fmt.Sprintf("trace len %d != %d", len(a.Trace), len(b.Trace)), true
	}
	for i := range a.Trace {
		ta, tb := a.Trace[i], b.Trace[i]
		if ta.Kind != tb.Kind || ta.Target != tb.Target || ta.Circuit != tb.Circuit ||
			ta.Sender != tb.Sender || ta.FrameKind != tb.FrameKind ||
			ta.Ref != tb.Ref || ta.Route != tb.Route || ta.Message != tb.Message {
			return "trace", fmt.Sprintf("trace[%d] differs: %+v != %+v", i, ta, tb), true
		}
		if !slices.Equal(ta.Glyphs, tb.Glyphs) {
			return "trace", fmt.Sprintf("trace[%d].glyphs differs: %v != %v", i, ta.Glyphs, tb.Glyphs), true
		}
		if (ta.Payload == nil) != (tb.Payload == nil) ||
			(ta.Payload != nil && !ta.Payload.Equal(*tb.Payload)) {
			return "trace", fmt.Sprintf("trace[%d].payload differs", i), true
		}
	}
	return "", "", false
}
