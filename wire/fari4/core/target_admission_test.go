package core

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Preserve the kernel's original filtering boundary. Backend admission is
// stricter for presentation targets, and the kernel separately checks custody.
func TestKernelTargetEffectPolicy(t *testing.T) {
	live := []spec.EffectKind{spec.EffAwait, spec.EffSupervise, spec.EffClock, spec.EffPresent, spec.EffPlay, spec.EffRecord, spec.EffPublish}
	custody := []spec.EffectKind{spec.EffRead, spec.EffPropose, spec.EffCommit, spec.EffRelease}
	streamDenied := slices.Concat(live, custody)
	pureDenied := slices.Concat(streamDenied, []spec.EffectKind{spec.EffSend})
	cases := []struct {
		targets []spec.TargetKind
		denied  []spec.EffectKind
	}{
		{[]spec.TargetKind{spec.TargetGoLibrary, spec.TargetGoHTML, spec.TargetSwift, spec.TargetJS, spec.TargetPython}, pureDenied},
		{[]spec.TargetKind{spec.TargetGoExec}, streamDenied},
		{[]spec.TargetKind{spec.TargetGoCustody}, slices.Concat(live, []spec.EffectKind{spec.EffSend})},
		{[]spec.TargetKind{spec.TargetCheck, spec.TargetPlay, spec.TargetWeb, spec.TargetGame, spec.TargetCanvas, spec.TargetAnimation, spec.TargetCSS}, nil},
	}
	effects := slices.Concat(pureDenied, []spec.EffectKind{spec.EffFail, "extension", "é", spec.EffectKind(strings.Repeat("x", 33))})
	for _, tc := range cases {
		for _, target := range tc.targets {
			prof := spec.DefaultProfile()
			prof.Target = target
			if target == spec.TargetGoCustody {
				prof = spec.GoCustodyProfile()
			}
			for _, kind := range effects {
				effect := spec.Effect{Kind: kind, Index: "scope"}
				ref := spec.RefrainIR{Name: "probe", Span: sp(5), Effects: spec.NewEffectRow([]spec.Effect{effect}, "")}
				mod := &spec.ModuleIR{Profile: prof, Refrains: []spec.RefrainIR{ref}}
				ds := checkTargetAdmission(mod, prof)
				if !slices.Contains(tc.denied, kind) {
					if len(ds) != 0 {
						t.Errorf("%s, %q: unexpected rejection %v", target, kind, ds)
					}
					continue
				}
				want := fmt.Sprintf("target %s does not permit effect %s in probe", target, effect)
				if len(ds) != 1 || ds[0].Code != spec.ErrTarget || ds[0].Span != ref.Span || ds[0].Message != want {
					t.Errorf("%s, %q: expected F4-TARGET %q, got %v", target, kind, want, ds)
				}
			}
		}
	}
}
