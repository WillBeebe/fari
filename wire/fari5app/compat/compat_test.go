package compat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

const (
	wireRoot = "../.."
	repoRoot = "../../.."
)

func readRepoFile(t *testing.T, relFromRepo string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, relFromRepo))
	if err != nil {
		t.Fatalf("read %s: %v", relFromRepo, err)
	}
	return data
}

func readWireFile(t *testing.T, relFromWire string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(wireRoot, relFromWire))
	if err != nil {
		t.Fatalf("read %s: %v", relFromWire, err)
	}
	return data
}

func TestBaselineEnvironmentAndTargetMatrix(t *testing.T) {
	env, err := CaptureEnvironment(wireRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !env.Tools["go"] {
		t.Fatalf("expected go toolchain available in %+v", env)
	}
	const wantGoModSHA = "29b995e28536c8c258f65db2ed668d64a023cbdafa1d64991d99978592ae9d15"
	if env.GoModSHA256 != wantGoModSHA {
		t.Fatalf("wire/go.mod SHA256 drifted: got %s, want %s", env.GoModSHA256, wantGoModSHA)
	}

	wantMatrix := []TargetCapability{
		{Target: spec.TargetCheck, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x1fff, Effects: []string{"await", "clock", "commit", "fail", "play", "present", "propose", "publish", "read", "record", "release", "send", "supervise"}},
		{Target: spec.TargetGoLibrary, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x0800, Effects: []string{"fail"}},
		{Target: spec.TargetGoCustody, Supported: true, HasNativeU64: true, SupportsSwitchTable: false, EffectMask: 0x1807, Effects: []string{"commit", "fail", "propose", "read", "release"}},
		{Target: spec.TargetGoExec, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x0808, Effects: []string{"fail", "send"}},
		{Target: spec.TargetGoHTML, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x0800, Effects: []string{"fail"}},
		{Target: spec.TargetCSS, Supported: true, EffectMask: 0x0000},
		{Target: spec.TargetSwift, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x0800, Effects: []string{"fail"}},
		{Target: spec.TargetJS, Supported: true, SupportsSwitchTable: true, ReservedKeys: []string{"__proto__", "constructor", "prototype"}, EffectMask: 0x0800, Effects: []string{"fail"}},
		{Target: spec.TargetPython, Supported: true, HasNativeU64: true, BoolIsInt: true, SupportsSwitchTable: true, ReservedKeys: []string{"__class__", "__dict__"}, EffectMask: 0x0800, Effects: []string{"fail"}},
		{Target: spec.TargetWeb, Supported: true, SupportsSwitchTable: true, ReservedKeys: []string{"__proto__", "constructor", "prototype"}, EffectMask: 0x0880, Effects: []string{"fail", "present"}},
		{Target: spec.TargetGame, Supported: true, SupportsSwitchTable: true, ReservedKeys: []string{"__proto__", "constructor", "prototype"}, EffectMask: 0x09c0, Effects: []string{"clock", "fail", "play", "present"}},
		{Target: spec.TargetCanvas, Supported: true, SupportsSwitchTable: true, ReservedKeys: []string{"__proto__", "constructor", "prototype"}, EffectMask: 0x09c0, Effects: []string{"clock", "fail", "play", "present"}},
		{Target: spec.TargetAnimation, Supported: true, SupportsSwitchTable: true, ReservedKeys: []string{"__proto__", "constructor", "prototype"}, EffectMask: 0x09c0, Effects: []string{"clock", "fail", "play", "present"}},
		{Target: spec.TargetPlay, Supported: true, HasNativeU64: true, SupportsSwitchTable: true, EffectMask: 0x1fff, Effects: []string{"await", "clock", "commit", "fail", "play", "present", "propose", "publish", "read", "record", "release", "send", "supervise"}},
		{Target: spec.TargetRust, Supported: false, EffectMask: 0x0000, Diagnostic: "F4-TARGET  rust target is not implemented in this Fari 4 compiler release; use go_library, go_exec, swift, js, or python"},
	}

	gotMatrix := ExportTargetCapabilityMatrix()
	if !reflect.DeepEqual(gotMatrix, wantMatrix) {
		t.Fatalf("target capability matrix drifted:\ngot:  %+v\nwant: %+v", gotMatrix, wantMatrix)
	}

	guideSrc := readRepoFile(t, "examples/fari4/guide.fari")
	mod, err := fari4.CheckWithProfile(guideSrc, "guide.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []spec.TargetKind{spec.TargetGoLibrary, spec.TargetJS, spec.TargetPython, spec.TargetSwift} {
		caps, diag := codegen.CheckTargetAdmission(mod, target)
		if diag != nil || !caps.Supported {
			t.Fatalf("CheckTargetAdmission(%s) failed: caps=%+v diag=%v", target, caps, diag)
		}
	}
	if _, diag := codegen.CheckTargetAdmission(mod, spec.TargetRust); diag == nil || diag.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for rust admission, got %v", diag)
	}

	clarifySrc := readRepoFile(t, "examples/fari4/clarify_trace.fari")
	clarifyMod, err := fari4.CheckWithProfile(clarifySrc, "clarify_trace.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	if _, diag := codegen.CheckTargetAdmission(clarifyMod, spec.TargetGoLibrary); diag == nil || diag.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for stream module on go_library, got %v", diag)
	}
	if _, diag := codegen.CheckTargetAdmission(clarifyMod, spec.TargetGoExec); diag != nil {
		t.Fatalf("expected go_exec admission for clarify_trace, got %v", diag)
	}
}

func TestBaselineFari1To4Compatibility(t *testing.T) {
	t.Run("LegacyEditions1To3", func(t *testing.T) {
		cases := []struct {
			rel      string
			wantSrc  string
			wantGo   string
			wantRust string
			wantLib  string // empty for actor programs
			playFn   string
		}{
			{
				rel:      "examples/first.fari",
				wantSrc:  "f835ab7a0b8654f38dd7a20e267cebdcbbe24f1ef5177f91e20c57498726bd23",
				wantGo:   "a4be5552d868be2244ceed19139934d235e682df9c0b497d6e959d4896939ede",
				wantRust: "d9540c20b1dd9518f72b307e577c7f261d6409de695aaee5c526dfd817032d04",
				wantLib:  "d29c7994b2db47b1fe02a21fbfce9672a520c6215e52bb177ddbcee01865ccfe",
			},
			{
				rel:      "examples/hello.fari",
				wantSrc:  "0d0a97967968103b03f3e66727e4b3d07cba6b2cd041932c84336d0c059ed237",
				wantGo:   "9d2770ce7f5a1c321e11340208b776bbd65a0f51889a238271f24574b5dae0ec",
				wantRust: "7087c3687624d3df62a6541da2da760810ac5b2bfedc0fba5a2a65386b2f9258",
				wantLib:  "9080db7025597ce8f49b0da2feab3af9a1bb45b41df2783a461b5f2eb8e4c097",
			},
			{
				rel:      "examples/actors.fari",
				wantSrc:  "6d1d89cf2719932a2a77f2dcdbbccfc2aca5ef60e74dd63928aab625e4cba30e",
				wantGo:   "e45e263d0cee365df5b59aa3a2c7f0d8b2894f2223b8cf4b694a1a4b85684e6d",
				wantRust: "d17c30e95ea6040aaf33d72df911807c226aadd94b6b492a911631e68a0bf9ac",
			},
			{
				rel:      "examples/fari2/decisions.fari",
				wantSrc:  "b251973c3eae9d23907427d19908c788c2d8a9ab47d74de73beba4ab784a6f1e",
				wantGo:   "30286715fb4efe085486ca601ae2e6bc0df6166c9e24449b5c22c1fdeac4c28b",
				wantRust: "60797877bd65cf326137ab24039f1e96fe5447f63a46e25fc021c2dc621d96e4",
				wantLib:  "99b127dea44b38f650d8ad8a93b30aa6e118f561ce0df77a69ad180966040637",
				playFn:   "validate_pin",
			},
			{
				rel:      "examples/fari2/hedge_policy.fari",
				wantSrc:  "8f7d26480a22cfc03fd3de5b77d2c0c810364845c1cd5ffeb510668ff27eec77",
				wantGo:   "3a826f446ea729c6984ec52c669b1c502c38226f67598bb9969a16f8c699face",
				wantRust: "60797877bd65cf326137ab24039f1e96fe5447f63a46e25fc021c2dc621d96e4",
				wantLib:  "cfbf46f1e63624371aaaa49fb662773e06d0d9052fb9b88e928fd0e4195d5644",
				playFn:   "screen",
			},
			{
				rel:      "examples/fari2/launch_gate.fari",
				wantSrc:  "291c67ae69f45bd244b270c80f97246a49da559868c781894b80e040c6a245bf",
				wantGo:   "3afd440278036afa7ba37a2c904115f633cfd667aa4e21ded9913dadc7e06bf9",
				wantRust: "60797877bd65cf326137ab24039f1e96fe5447f63a46e25fc021c2dc621d96e4",
				wantLib:  "b32b239983cf3f7f8c21dc35a549a48407036e6d817cc0f9b48a91d7bab98edc",
			},
			{
				rel:      "examples/fari3/alphabet.fari",
				wantSrc:  "a7a8fa5f45484fa33162809b66b7ff0178dbd1baba96bd87693b20d61567521e",
				wantGo:   "8c09b7945cf7cfbaf14c9242feb2a7d2b520d2e7d4412a1f91a4711d1797f805",
				wantRust: "96764513b279f80b023b7908dac3e5ebe3e11202096c6b41ad0a0c5821f262b3",
				wantLib:  "c51c7f34dff13acf97a56ca1cb8aec1e91a2b5fad905a5a826aabc427f164421",
			},
			{
				rel:      "examples/fari3/answer.fari",
				wantSrc:  "2bc1791d348fd3f18f139638dd74700d7258447cbce8c1e66337c0d871b814d4",
				wantGo:   "e3f00d31596a3bb7048ae7fb17ebe0d3ca6a27e97fc4293af6001d6856da6c84",
				wantRust: "e3ff5800b2720c8132c5f1afafb8bccee458093aa2e57ba9021aa0e4417016c4",
				wantLib:  "af038cd6ffb0c5aa3e0400d048c989c20f4eeab8d01532f3c4614651ab8b0bd3",
			},
		}
		for _, tc := range cases {
			t.Run(tc.rel, func(t *testing.T) {
				src := readRepoFile(t, tc.rel)
				if got := SHA256Hex(src); got != tc.wantSrc {
					t.Fatalf("source SHA256 drifted: got %s, want %s", got, tc.wantSrc)
				}
				if err := compiler.Check(src); err != nil {
					t.Fatalf("Check: %v", err)
				}
				gen, err := compiler.Generate(src)
				if err != nil {
					t.Fatalf("Generate: %v", err)
				}
				if got := SHA256Hex(gen.Go); got != tc.wantGo {
					t.Fatalf("Go SHA256 drifted: got %s, want %s", got, tc.wantGo)
				}
				if got := SHA256Hex(gen.Rust); got != tc.wantRust {
					t.Fatalf("Rust SHA256 drifted: got %s, want %s", got, tc.wantRust)
				}
				if tc.wantLib != "" {
					lib, err := compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: "compatdemo"})
					if err != nil {
						t.Fatalf("CompileGoLibrary: %v", err)
					}
					if got := SHA256Hex(lib); got != tc.wantLib {
						t.Fatalf("GoLibrary SHA256 drifted: got %s, want %s", got, tc.wantLib)
					}
				}
				events, err := compiler.Play(src, tc.playFn)
				if err != nil || len(events) == 0 {
					t.Fatalf("Play(%q): events=%d err=%v", tc.playFn, len(events), err)
				}
			})
		}

		const wantLegacyErr = "expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction"
		for _, bad := range []string{"", "fari 6\nx = a <say><00>\n", "fari 4 extra\nx = a <say><00>\n"} {
			if err := compiler.Check([]byte(bad)); err == nil || err.Error() != wantLegacyErr {
				t.Fatalf("Check(%q) = %v, want %q", bad, err, wantLegacyErr)
			}
		}
	})

	t.Run("Fari4PureAndPortableTargets", func(t *testing.T) {
		cases := []struct {
			rel, pkg                   string
			pure, exec                 bool
			wantSrc, wantIface         string
			wantProofs                 int
			wantLib, wantJS, wantDTS   string
			wantPy, wantPyi, wantSwift string
			wantExec                   string
		}{
			{
				rel:        "examples/fari4/guide.fari",
				pkg:        "guide",
				pure:       true,
				wantSrc:    "fe12cd6146c6788bd402a8beb483ef4ccab99ccc45cde8dec3738602e18fc0c7",
				wantIface:  "fc1d224fcc7f41cf2f4ef8eabfc88d5ad3dba46fde769869c5985089908f6d33",
				wantProofs: 14,
				wantLib:    "b85e10624163b0ed0dc87eb7392fcb5c1363a17a1f7839f39b4a51a5f643dd9f",
				wantJS:     "1bc52bc8b9c41f0005f4629a7139c4a2b75b4734f9565e9347f57a81db4f39c8",
				wantDTS:    "4010247250c3081ee3539832e173735ce575e376c275ecc0363ddd8b8354f669",
				wantPy:     "0a7b002eaeee730be24897f1369e8f807c6fa62cf3e05f5ef8729cd81f3ddc70",
				wantPyi:    "3792bafaf9f06719f9316dae71171eaad5f2db6b33557fd012d0f091eee0dfe6",
				wantSwift:  "dd7ce74f63568553f0ba98d9f90bddbe73a44f3fea220c1437ccb84407f746ce",
			},
			{
				rel:        "examples/fari4/signal.fari",
				pkg:        "signal",
				pure:       true,
				wantSrc:    "a40d5776a103ab07abbe5f3c220eb4e164162a7507694cba27ef3b1a912bd69b",
				wantIface:  "8c62d90fb01ba8df3db77dccfc3d9318592c43263f58a13c0b73d4f88c33045f",
				wantProofs: 0,
				wantLib:    "ae58478ddf48643616ccc2add1e3ec5cc58655df193d56cc6490b26d855aebf9",
				wantJS:     "00633b901bc9e805a012dc5bd09043fa52f8c1d973bc3535c51fd93916475ff5",
				wantDTS:    "dedbece2ac5805341cce21ed3768c694bd40ef44dd5b43c403c156c0475809bb",
				wantPy:     "a33c41f7d12e8b3a581f237a4f3d312be4cd5f13859cc221f909c0cc4e8a3a2e",
				wantPyi:    "66b2805a509d29cf3d0ef5f6807e408462372875d3eee2ab76245c6015ee5f0e",
				wantSwift:  "eecb07178a5208c5c94ab0dd35687986716a5c461526510fd10bdba53efbf302",
			},
			{
				rel:        "examples/fari4/ruling.fari",
				pkg:        "ruling",
				pure:       true,
				wantSrc:    "4c2d1c6b8870770ed0660e6fdbf97f80078a1c588fed0e13e383349ed3477091",
				wantIface:  "6e4c01237de6f76dd7c39f52b26ebd2d54dced7f7188eccb813fefdc3d53b7e9",
				wantProofs: 7,
				wantLib:    "6d77bceb43bb753d8b9dafa3bebf62e0948199a6efce6152bd1f984530806584",
				wantJS:     "8fab7a70dd5717385b81ba039f8ad7c1163bd90f244dd1c4ec5caae5c6c32acb",
				wantDTS:    "07d9632c7c1ee0bb841a291b73b05035023e616ef06680a3812534c48e34b1f1",
				wantPy:     "12a028d069fac5806dec5cd4f74d4125991f8d3fd9a6c373972b495b9286df2b",
				wantPyi:    "64c7d0a924f2f79df7d79bc0e3e48af2a7d57c53d6ec7ac034b51effd22a3ed5",
				wantSwift:  "dbc4bddb9032d529dda483897714095154960f0810ecbb6bc1b194fa4dd03b56",
			},
			{
				rel:        "examples/fari4/requests.fari",
				pkg:        "requests",
				pure:       true,
				wantSrc:    "a9ccc1eb9bcdc2acafbdafa20e0d99837b1be9d50dcee7dd90ce28be81d5a661",
				wantIface:  "13026cd5ccbef9f4c749a5f42707811a469579de35ee6914eecbe9b4ba2173bd",
				wantProofs: 0,
				wantLib:    "b76c16bce459de8e5708689d5b0079921f2a853948262535e81ab231ea13745a",
				wantJS:     "1311393ee24c3f540eb8aa2c096427ee000fc136c2c624c51070312afe1ae883",
				wantDTS:    "fa4ec89a103371f51b04382494aa4f6edb3497a5671175cb335e2cf06917ffc3",
				wantPy:     "f254a8dcb5aee7b4f1ef7dfa617769f91a454933bae348f0cc156e3fd9f436c4",
				wantPyi:    "76d2d94d038ad1a4dbbc056d3bd39717f415eb25c58e3e73ad3c21170e9587f7",
				wantSwift:  "8b04afb40c7efbbcc441bf35bfa6f9898c1e2af5340bbbaee0e0a6342ff4ff1b",
			},
			{
				rel:        "examples/fari4/clarify_trace.fari",
				pkg:        "clarify",
				exec:       true,
				wantSrc:    "b5541dece2a0488595f8c391f65c56c2d55f07c1d4c05ae41cc96b4d2de92154",
				wantIface:  "f9812dadf8d311f0bde8f8833f7bc1ae1f053cf187ae936b3d6efd7028d7dcb5",
				wantProofs: 0,
				wantExec:   "cfad5a9d37e00c975392533b2adc501cb3f21ea8fbd850e0b125d8d086d480ba",
			},
		}
		for _, tc := range cases {
			t.Run(tc.rel, func(t *testing.T) {
				src := readRepoFile(t, tc.rel)
				rep, err := fari4.Explain(src, tc.pkg, spec.DefaultProfile())
				if err != nil {
					t.Fatalf("Explain: %v", err)
				}
				if rep.SourceDigest != tc.wantSrc || rep.InterfaceDigest != tc.wantIface || rep.ProofCount != tc.wantProofs {
					t.Fatalf("Explain drifted: got src=%s iface=%s proofs=%d, want src=%s iface=%s proofs=%d",
						rep.SourceDigest, rep.InterfaceDigest, rep.ProofCount, tc.wantSrc, tc.wantIface, tc.wantProofs)
				}
				if _, err := fari4.CompileRust(src, spec.DefaultProfile()); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
					t.Fatalf("expected F4-TARGET from CompileRust, got %v", err)
				}
				if tc.pure {
					lib, err := fari4.CompileGoLibrary(src, codegen.LibraryOptions{Package: tc.pkg}, spec.DefaultProfile())
					if err != nil || SHA256Hex(lib) != tc.wantLib {
						t.Fatalf("CompileGoLibrary: err=%v got=%s want=%s", err, SHA256Hex(lib), tc.wantLib)
					}
					jsOut, err := fari4.CompileJS(src, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true, SourceMap: true})
					if err != nil || SHA256Hex(jsOut.Code) != tc.wantJS || SHA256Hex(jsOut.DTS) != tc.wantDTS {
						t.Fatalf("CompileJS: err=%v js=%s/%s dts=%s/%s", err, SHA256Hex(jsOut.Code), tc.wantJS, SHA256Hex(jsOut.DTS), tc.wantDTS)
					}
					pyOut, err := fari4.CompilePython(src, codegen.PythonOptions{Package: tc.pkg, Stubs: true})
					if err != nil || SHA256Hex(pyOut.Code) != tc.wantPy || SHA256Hex(pyOut.Stubs) != tc.wantPyi {
						t.Fatalf("CompilePython: err=%v py=%s/%s pyi=%s/%s", err, SHA256Hex(pyOut.Code), tc.wantPy, SHA256Hex(pyOut.Stubs), tc.wantPyi)
					}
					swOut, err := fari4.CompileSwift(src, codegen.SwiftOptions{Namespace: "Compat"})
					if err != nil || SHA256Hex(swOut) != tc.wantSwift {
						t.Fatalf("CompileSwift: err=%v got=%s want=%s", err, SHA256Hex(swOut), tc.wantSwift)
					}
				}
				if tc.exec {
					ex, err := fari4.CompileGoExec(src, spec.DefaultProfile())
					if err != nil || SHA256Hex(ex) != tc.wantExec {
						t.Fatalf("CompileGoExec: err=%v got=%s want=%s", err, SHA256Hex(ex), tc.wantExec)
					}
				}
			})
		}

		// Reference Play semantics check across Fari 4 fixtures.
		clarifySrc := readRepoFile(t, "examples/fari4/clarify_trace.fari")
		clarifyRes, err := fari4.Play(clarifySrc, "", spec.DefaultProfile())
		if err != nil || clarifyRes.Exit.Tag != spec.ExitNormal || len(clarifyRes.Trace) != 5 {
			t.Fatalf("clarify_trace Play failed: res=%+v err=%v", clarifyRes, err)
		}

		guideSrc := readRepoFile(t, "examples/fari4/guide.fari")
		work := interp.RecordVal(map[string]interp.Value{
			"role":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Role"}, "Design", 1),
			"tier":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Tier"}, "Trivial", 1),
			"read_only": interp.BoolVal(false),
		})
		guideRes, err := fari4.PlayWithArgs(guideSrc, "assignment", []interp.Value{work}, spec.DefaultProfile())
		if err != nil || guideRes.Value.Variant != "Recommend" || guideRes.Value.Elems[0].Uint != 90 {
			t.Fatalf("guide PlayWithArgs failed: res=%+v err=%v", guideRes, err)
		}

		rulingSrc := readRepoFile(t, "examples/fari4/ruling.fari")
		rulingRes, err := fari4.PlayWithArgs(rulingSrc, "evaluate", []interp.Value{
			interp.CtorVal(spec.NominalID{Module: "main", Name: "Action"}, "Delete", 2),
			interp.BoolVal(false),
			interp.BoolVal(false),
		}, spec.DefaultProfile())
		if err != nil || rulingRes.Value.Fields["verdict"].Variant != "Escalate" || len(rulingRes.Value.Fields["recourse"].Elems) != 2 {
			t.Fatalf("ruling PlayWithArgs failed: res=%+v err=%v", rulingRes, err)
		}

		// Negative Fari 4 diagnostic preservation (non-exhaustive match -> F4-COVER).
		badSrc := []byte("fari 4\nchoice C\n    A\n    B\nend\ndecision d(c: C) -> Bool\n    return match c\n        A -> true\n    end\nend\n")
		if err := fari4.Check(badSrc); err == nil || !strings.Contains(err.Error(), string(spec.ErrCover)) {
			t.Fatalf("expected F4-COVER diagnostic, got %v", err)
		}
	})

	t.Run("Fari4WebAndCSS", func(t *testing.T) {
		helloWeb := readRepoFile(t, "web/hello.fari")
		if SHA256Hex(helloWeb) != "0eeed264f6932746ace928973057025f7061d25716b68b828f35bc8e9b8c202d" {
			t.Fatalf("web/hello.fari source drifted: %s", SHA256Hex(helloWeb))
		}
		helloGo, err := fari4.CompileWeb(helloWeb, nil)
		if err != nil || SHA256Hex(helloGo) != "b7a2a50aefd2bf65376b7eb903f3eb58b801d5aceb26f0d9bfbae064fdc42617" {
			t.Fatalf("web/hello.fari CompileWeb drifted: err=%v got=%s", err, SHA256Hex(helloGo))
		}

		todoTheme := readRepoFile(t, "web/todo/theme.fari")
		if SHA256Hex(todoTheme) != "a30d81e9840bc8315fbdd366ea62795bba095ad330d6416da3b37b100636d351" {
			t.Fatalf("web/todo/theme.fari source drifted: %s", SHA256Hex(todoTheme))
		}
		todoCSS, err := fari4.CompileCSS(todoTheme)
		if err != nil || SHA256Hex(todoCSS) != "0f9fe2553bda5b1fb277477d5c11f7422eb716b83d715f87d117b96f1b822f23" {
			t.Fatalf("web/todo/theme.fari CompileCSS drifted: err=%v got=%s", err, SHA256Hex(todoCSS))
		}
		if _, err := fari4.CompileGoLibrary(todoTheme, codegen.LibraryOptions{Package: "bad"}, spec.DefaultProfile()); err == nil || !strings.Contains(err.Error(), "faric css") {
			t.Fatalf("expected stylesheet target redirection error, got %v", err)
		}

		todoApp := readRepoFile(t, "web/todo/app.fari")
		if SHA256Hex(todoApp) != "c11ca5e211e359628d93568d6e5d94d3fcd5d1462172b7357533ea7006728ccd" {
			t.Fatalf("web/todo/app.fari source drifted: %s", SHA256Hex(todoApp))
		}
		todoGo, err := fari4.CompileWeb(todoApp, todoCSS)
		if err != nil || SHA256Hex(todoGo) != "c223da05a71f5bf552334c7822f3525458b4d7be6d1b8af3c9aaba1d8a9c5fb8" {
			t.Fatalf("web/todo/app.fari CompileWeb drifted: err=%v got=%s", err, SHA256Hex(todoGo))
		}
	})

	t.Run("Fari4ModuleABI", func(t *testing.T) {
		polSrc := readWireFile(t, "fari4/modules/testdata/policy.fari")
		polRes, err := modules.Compile(polSrc, "policy.fari", modules.Options{
			Module:  "example.org/replay/policy",
			Package: "policy",
		})
		if err != nil {
			t.Fatal(err)
		}
		const (
			wantPolSrc   = "ea4ee5032dd9a071142dbc2c9973c18ab61d71b0f5a32ea4cf85a16488e280fe"
			wantPolIface = "69e943f5802bf0bcbeb4870133b2bd27a69e5c9368847aed6e7656a631a1ee77"
			wantPolGo    = "9874caeb3b5ba2488f730637d54a26a228221c2e5b0dce3e4474376d35ac075a"
		)
		if polRes.Interface.Contract.ABI != modules.ABI ||
			polRes.Interface.SourceDigest != wantPolSrc ||
			polRes.Interface.InterfaceDigest != wantPolIface ||
			SHA256Hex(polRes.Go) != wantPolGo {
			t.Fatalf("policy module drifted: %+v go=%s", polRes.Interface, SHA256Hex(polRes.Go))
		}
		polJSON, err := json.MarshalIndent(polRes.Interface, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		root := fstest.MapFS{
			"example.org/replay/policy.fari": {Data: polSrc},
			"example.org/replay/policy.json": {Data: polJSON},
		}
		votesSrc := readWireFile(t, "fari4/modules/testdata/votes.fari")
		votesRes, err := modules.Compile(votesSrc, "votes.fari", modules.Options{
			Module:  "example.org/replay/votes",
			Package: "votes",
			Root:    root,
		})
		if err != nil {
			t.Fatal(err)
		}
		const (
			wantVotesSrc   = "381120a2ec438559fbd1525bfe167de908fe11a2a2de08ba57580dcb880d3bfb"
			wantVotesIface = "b7a3fc39ecd8e844620bf330daa2cca06c2ae04bd02beb25ea5d1e3600567eb4"
			wantVotesGo    = "c231aa8d27fb27f09ff4211aedd3ce3d4f83180379b5d4e4c66e26740e6d88f1"
		)
		if votesRes.Interface.SourceDigest != wantVotesSrc ||
			votesRes.Interface.InterfaceDigest != wantVotesIface ||
			SHA256Hex(votesRes.Go) != wantVotesGo {
			t.Fatalf("votes module drifted: %+v go=%s", votesRes.Interface, SHA256Hex(votesRes.Go))
		}
	})
}

func TestBaselineFari5ConversationContractAndDigests(t *testing.T) {
	specs := []struct {
		name, rel                               string
		wantSrc, wantCanon, wantIface, wantABIH string
		wantProofs                              int
		wantGoLib, wantGoExec, wantErl          string
		wantEvents, wantBytes, wantDeadlineMS   uint64
		wantTrackIDs, wantMeasureNames          []string
	}{
		{
			name:             "caption",
			rel:              "examples/fari5/caption.fari",
			wantSrc:          "2009138528d20eb312ca6c23a3d663b1d4e01e4bf56cc628845bc8eea056f961",
			wantCanon:        "2009138528d20eb312ca6c23a3d663b1d4e01e4bf56cc628845bc8eea056f961",
			wantIface:        "c21d7ca1997624e95fa46e0760310390f49ae814f730326bf5b0bf1bdb7b1b26",
			wantABIH:         "5d1321ce5f478eda0e054950a8978a0d4538ae01cf092aa72ed40e35577493b2",
			wantProofs:       38,
			wantGoLib:        "c3de8f53b1c2b24da03c1631f9b570fcbd1f72eae64f861acb617eef8c20bafa",
			wantGoExec:       "cf5d108c4b0c3ed6e966eb7add0f22475fdd4329dc97c75a266e1b22a57e1f86",
			wantErl:          "804f91172307f07db71fad255e6e6f495ad47a677ea8cfb8bce358ccaf8875a0",
			wantEvents:       2,
			wantBytes:        1024,
			wantDeadlineMS:   2000,
			wantTrackIDs:     []string{"speech", "caption"},
			wantMeasureNames: []string{"level", "cue"},
		},
		{
			name:             "timing",
			rel:              "examples/fari5/timing.fari",
			wantSrc:          "2094bde92c8536ca1e3bbdb08e33a99d8cc09b6f7877ca1ac9ef95c44f4f1b25",
			wantCanon:        "2094bde92c8536ca1e3bbdb08e33a99d8cc09b6f7877ca1ac9ef95c44f4f1b25",
			wantIface:        "681e0a16dba63486e0b7bc7c02de5c2feb9ae7c837683c2ef657365a9a0c8a1a",
			wantABIH:         "7de9c4a2059cb914481fcc4291d27aafb76ea24e997d0fb49d333fe2e1245270",
			wantProofs:       38,
			wantGoLib:        "e5a58e73d0028f2229586c0f4f53517075fb57bc1ceb703bdeefb4f8773ac55d",
			wantGoExec:       "042c86c6737ea81a02b9790fd7c14953fed436f8e566c9841c9a6a93ddce4910",
			wantErl:          "2cd24ff75b87e74ec62f15ae0936cf250c6eeffa65fcdd218e9c15e99c1b4585",
			wantEvents:       8,
			wantBytes:        16384,
			wantDeadlineMS:   2000,
			wantTrackIDs:     []string{"still", "frames", "speech", "caption"},
			wantMeasureNames: []string{"cue", "distance0", "distance1", "level0", "level1"},
		},
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			src := readRepoFile(t, tc.rel)
			if !fari5.IsFari5(src) {
				t.Fatalf("IsFari5(%s) = false", tc.rel)
			}
			p, err := fari5.Compile(src, tc.name+".fari")
			if err != nil {
				t.Fatal(err)
			}
			rep := p.Explain()
			if rep.SourceDigest != tc.wantSrc ||
				rep.Dimensions["canonical_sha256"] != tc.wantCanon ||
				rep.InterfaceDigest != tc.wantIface ||
				rep.ProofCount != tc.wantProofs {
				t.Fatalf("Explain mismatch: got=%+v", rep)
			}

			iface, err := modules.DescribeConversation("example.org/media/"+tc.name, p)
			if err != nil {
				t.Fatal(err)
			}
			if iface.ABI != "fari.conversation/1" || iface.Digest != tc.wantIface || iface.SourceDigest != tc.wantSrc {
				t.Fatalf("DescribeConversation ABI mismatch: %+v", iface)
			}
			abiJSON, err := json.Marshal(iface)
			if err != nil {
				t.Fatal(err)
			}
			if got := SHA256Hex(abiJSON); got != tc.wantABIH {
				t.Fatalf("fari.conversation/1 JSON SHA256 drifted: got %s, want %s", got, tc.wantABIH)
			}

			c := iface.Contract
			if c.Events != tc.wantEvents || c.Bytes != tc.wantBytes || c.DeadlineMS != tc.wantDeadlineMS || c.Clock != "pts" || c.Audience != "reader" {
				t.Fatalf("contract mismatch: %+v", c)
			}
			var trackIDs, measureNames []string
			for _, tr := range c.Tracks {
				trackIDs = append(trackIDs, tr.ID)
			}
			for _, m := range c.Measures {
				measureNames = append(measureNames, m.Name)
			}
			if !slices.Equal(trackIDs, tc.wantTrackIDs) || !slices.Equal(measureNames, tc.wantMeasureNames) {
				t.Fatalf("tracks/measures drifted: tracks=%v measures=%v", trackIDs, measureNames)
			}

			goLib, err := p.GoLibrary(tc.name)
			if err != nil || SHA256Hex(goLib) != tc.wantGoLib {
				t.Fatalf("GoLibrary drifted: err=%v got=%s want=%s", err, SHA256Hex(goLib), tc.wantGoLib)
			}
			if !bytes.Contains(goLib, []byte(tc.wantIface)) {
				t.Fatalf("GoLibrary missing InterfaceSHA256 %s", tc.wantIface)
			}
			goExec, err := p.GoExecutable()
			if err != nil || SHA256Hex(goExec) != tc.wantGoExec {
				t.Fatalf("GoExecutable drifted: err=%v got=%s want=%s", err, SHA256Hex(goExec), tc.wantGoExec)
			}
			erl, err := p.Erlang(tc.name)
			if err != nil || SHA256Hex(erl) != tc.wantErl {
				t.Fatalf("Erlang drifted: err=%v got=%s want=%s", err, SHA256Hex(erl), tc.wantErl)
			}

			// Verify LoadConversation contract enforcement and warm-cache equivalence.
			id := "example.org/media/" + tc.name
			fs := fstest.MapFS{
				id + ".json": {Data: abiJSON},
				id + ".fari": {Data: src},
			}
			cache := core.NewDeclInterfaceCache()
			for range 2 {
				loaded, err := modules.LoadConversation(fs, "example.org/client", iface.Pin, cache)
				if err != nil || !reflect.DeepEqual(loaded.Explain(), rep) {
					t.Fatalf("LoadConversation mismatch: err=%v", err)
				}
			}
			if cache.Stats().Hits == 0 {
				t.Fatal("expected warm DeclInterfaceCache hit")
			}
			// Contract-breaking edit must fail interface check.
			fs[id+".fari"].Data = bytes.Replace(src, []byte("deadline 2000 ms"), []byte("deadline 2500 ms"), 1)
			if _, err := modules.LoadConversation(fs, "example.org/client", iface.Pin, cache); err == nil || !strings.Contains(err.Error(), "changed conversation interface") {
				t.Fatalf("expected interface mismatch on deadline change, got %v", err)
			}
			// Honest F5-TARGET refusals.
			if _, err := p.GoLibrary("main"); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
				t.Fatalf("expected F5-TARGET on package main, got %v", err)
			}
			if _, err := compiler.Play(src, "answer"); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
				t.Fatalf("expected F5-TARGET from compiler.Play, got %v", err)
			}
		})
	}

	// Verify caption.json replay invariance between runtime.Replay(p.Open) and compiled GoExecutable.
	captionSrc := readRepoFile(t, "examples/fari5/caption.fari")
	captionInput := readRepoFile(t, "examples/fari5/caption.json")
	p, err := fari5.Compile(captionSrc, "caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	var refOut bytes.Buffer
	err = rt.Replay(bytes.NewReader(captionInput), &refOut, func(b rt.Binding) (*rt.Session, error) {
		c, step, err := p.Reference(b.Epoch)
		if err != nil {
			return nil, err
		}
		return rt.Bind(c, b, step)
	})
	if err != nil {
		t.Fatalf("reference Replay failed: %v", err)
	}
	wantLines := []string{
		`{"Status":"waiting","Verdict":"","Revision":1,"PeakBytes":640,"Gaps":0,"Dropped":0,"Receipt":1,"Pending":0,"Worker":0,"Request":0,"Effect":"none"}`,
		`{"Status":"preview","Verdict":"no","Revision":2,"PeakBytes":645,"Gaps":0,"Dropped":0,"Receipt":2,"Pending":0,"Worker":0,"Request":0,"Effect":"none"}`,
		`{"Status":"preview","Verdict":"yes","Revision":3,"PeakBytes":645,"Gaps":0,"Dropped":0,"Receipt":3,"Pending":0,"Worker":0,"Request":0,"Effect":"none"}`,
		`{"Status":"waiting","Verdict":"","Revision":3,"PeakBytes":645,"Gaps":0,"Dropped":0,"Receipt":4,"Pending":0,"Worker":0,"Request":0,"Effect":"none"}`,
		`{"Status":"final","Verdict":"yes","Revision":4,"PeakBytes":645,"Gaps":0,"Dropped":0,"Receipt":5,"Pending":0,"Worker":0,"Request":0,"Effect":"none"}`,
	}
	gotRefLines := strings.Split(strings.TrimSuffix(refOut.String(), "\n"), "\n")
	if !slices.Equal(gotRefLines, wantLines) {
		t.Fatalf("caption.json reference replay drifted:\ngot:\n%s\nwant:\n%s", refOut.String(), strings.Join(wantLines, "\n"))
	}

	goExec, err := p.GoExecutable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	execPath := filepath.Join(dir, "caption_exec.go")
	if err := os.WriteFile(execPath, goExec, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "-mod=readonly", "-buildvcs=false", execPath)
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	cmd.Stdin = bytes.NewReader(captionInput)
	goOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("GoExecutable replay failed: %v\n%s", err, goOut)
	}
	if !bytes.Equal(goOut, refOut.Bytes()) {
		t.Fatalf("GoExecutable replay differs from reference:\ngot:\n%s\nwant:\n%s", goOut, refOut.Bytes())
	}
}

func TestBaselineFari5Timing180OrderInvariance(t *testing.T) {
	src := readRepoFile(t, "examples/fari5/timing.fari")
	p, err := fari5.Compile(src, "timing.fari")
	if err != nil {
		t.Fatal(err)
	}
	corpus, err := BuildTimingCorpus(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(corpus.Events) != 181 || len(corpus.WantTraces) != 181 {
		t.Fatalf("expected 181 timing sequences (cancel + 180 orders), got %d", len(corpus.Events))
	}

	// Verify 180-order outcome and late-redelivery invariance directly on reference traces.
	for seq := 1; seq < len(corpus.WantTraces); seq++ {
		tr := corpus.WantTraces[seq]
		if len(tr) != 15 {
			t.Fatalf("seq %d: expected 15 steps, got %d", seq, len(tr))
		}
		if tr[5].Outcome.Status != "preview" || tr[5].Outcome.Verdict != "no" {
			t.Fatalf("seq %d: step 5 preview mismatch: %+v", seq, tr[5])
		}
		if tr[6].Outcome.Status != "preview" || tr[6].Outcome.Verdict != "yes" {
			t.Fatalf("seq %d: step 6 corrected preview mismatch: %+v", seq, tr[6])
		}
		for _, lateIdx := range []int{7, 8, 9, 14} {
			prev, cur := tr[lateIdx-1], tr[lateIdx]
			if cur.Outcome.Status != "late" || cur.Outcome.Effect != "none" ||
				cur.Epoch != prev.Epoch || cur.Revision != prev.Revision ||
				cur.Closed != prev.Closed || cur.Receipt != prev.Receipt {
				t.Fatalf("seq %d step %d late redelivery mutated state: prev=%+v cur=%+v", seq, lateIdx, prev, cur)
			}
		}
		last := tr[14]
		if !last.Closed || last.Outcome.Status != "late" {
			t.Fatalf("seq %d terminal replay mismatch: %+v", seq, last)
		}
		term := tr[13]
		if !term.Closed || term.Outcome.Status != "final" || term.Outcome.Verdict != "yes" {
			t.Fatalf("seq %d settlement mismatch: %+v", seq, term)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	t.Run("GoParity180", func(t *testing.T) {
		dir := t.TempDir()
		goLib, err := p.GoLibrary("timing")
		if err != nil {
			t.Fatal(err)
		}
		goLib = bytes.Replace(goLib, []byte("package timing\n"), []byte("package main\n"), 1)
		policyPath := filepath.Join(dir, "policy.go")
		mainPath := filepath.Join(dir, "main.go")
		if err := os.WriteFile(policyPath, goLib, 0600); err != nil {
			t.Fatal(err)
		}
		driver := readWireFile(t, "fari5/testdata/parity.go")
		if err := os.WriteFile(mainPath, driver, 0600); err != nil {
			t.Fatal(err)
		}
		stdinBytes, err := json.Marshal(corpus.Events)
		if err != nil {
			t.Fatal(err)
		}
		lengths := make([]int, len(corpus.WantTraces))
		for i, tr := range corpus.WantTraces {
			lengths[i] = len(tr)
		}

		runGo := func(fault string) []byte {
			t.Helper()
			args := []string{"run", "-mod=readonly", "-buildvcs=false", policyPath, mainPath}
			if fault != "" {
				args = append(args, fault)
			}
			cmd := exec.CommandContext(ctx, "go", args...)
			cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
			cmd.Stdin = bytes.NewReader(stdinBytes)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go run (%q): %v\n%.600s", fault, err, out)
			}
			return out
		}

		gotTraces, err := DecodeGoParityNDJSON(runGo(""), lengths)
		if err != nil {
			t.Fatal(err)
		}
		if diff := CompareTraceStreams(corpus.WantTraces, gotTraces); diff != nil {
			t.Fatalf("180-order Go parity diverged: %v", diff)
		}

		faultTraces, err := DecodeGoParityNDJSON(runGo("skip-write"), lengths)
		if err != nil {
			t.Fatal(err)
		}
		if diff := CompareTraceStreams(corpus.WantTraces, faultTraces); diff == nil {
			t.Fatal("trace comparator missed skip-write state mutation")
		}
	})

	t.Run("OTPParity180", func(t *testing.T) {
		for _, bin := range []string{"erlc", "erl"} {
			if _, err := exec.LookPath(bin); err != nil {
				if os.Getenv("FARI_REQUIRE_OTP") == "1" {
					t.Fatal(err)
				}
				t.Skip(err)
			}
		}
		dir := t.TempDir()
		erlSrc, err := p.Erlang("timing")
		if err != nil {
			t.Fatal(err)
		}
		driver := readWireFile(t, "fari5/testdata/parity.erl")
		for name, data := range map[string][]byte{
			"timing.erl":   erlSrc,
			"parity.erl":   driver,
			"events.terms": corpus.ErlangTerms,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		runOTP := func(bin string, args ...string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %v: %v\n%.1800s", bin, args, err, out)
			}
		}
		runOTP("erlc", "-Werror", "timing.erl", "parity.erl")
		// Keep BEAM lean under parallel/race test runs per toolchain note.
		runOTP("erl", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-noshell", "-pa", ".", "-eval",
			fmt.Sprintf("ok = parity:check(<<%q>>),halt().", p.Explain().SourceDigest))
	})
}

func TestBaselineSelfhostTwoStagePass(t *testing.T) {
	list, err := DiscoverSelfhostPolicies(wireRoot)
	if err != nil {
		t.Fatal(err)
	}
	wantPolicies := map[string]struct {
		srcSHA string
		genSHA string
		async  bool
		app    bool
	}{
		"acpolicy":      {"efe9f999c7046bbd0a837e4b25d81e28a4b1a29c888631f4d2e21e0a5faccea1", "6bca6ceb963679f53f11caadc86b0e26f4443e9a99c75565a0f12e2ab187f105", false, true},
		"actorpolicy":   {"45031cfe690eaa2682a681f45e45bf374ea691eadf1d609c63b1bbe2d0961a32", "2331346ed50ccdc0b7957abe4a71c65431e6e3af3507e73dbe396a3baf77956e", false, true},
		"codepolicy":    {"e139c0d5762009907163224c806a01756c5569db326fcb4f0c9a8e3ed93599d2", "b43c9d59a597c304c3fec6e87b691d842e33802f6e81862703e4e60c86c5aefa", false, true},
		"coordpolicy":   {"ce6157c97f1818a2c3bab66229611673392b8c4b78cf9e0df431788b941cef48", "74f3f9c636dd900adf8e3d3ee1bc476dc1081f6b0262737188c0fbe59ae1d493", true, false},
		"corepolicy":    {"692baf3d3277902eba4f23e4cf97b1f553fa1e5c4d1eb1671409138c72e312fe", "fde45abf2a61f97b45a588461fd86e5a66f4038eca93ffd43d0f5ac3cd332c1f", false, false},
		"costpolicy":    {"67901a757c242fe4cac919097de971de8fb829a7ad866a69db320faf3aeb7a04", "fdb92c679a76ccd860b487f0a393415532ec7674fa5960ab1170692013a4bf50", false, false},
		"evalpolicy":    {"2094bde92c8536ca1e3bbdb08e33a99d8cc09b6f7877ca1ac9ef95c44f4f1b25", "ad79ec9b044dd949d094cce1af979d26f427bcd8e99e1510d41d1cbd7afd2533", false, false},
		"foldpolicy":    {"75e2d2f330530768532491e17997aba865bb2fea2aab88745a683c38dbf1f017", "fb6b5fa7f546c70e23c864d406445fc968cb21c66f411e7d13a68749c4bba05f", false, true},
		"goemitpolicy":  {"07f607f15c52d38f3d6a63b258e9bc3282013c4ffb27dcd15da812fb29f4b057", "fbeca6b7947eeb1ffc1d94903f25a7bf1a58b6e26ca0d6ead8b8ddf943f32544", false, true},
		"grammar":       {"ea6f48fa68952872296b186722a6a6ded1627f372eb0055f67f21077e5adacdd", "6a786dc45073836f84adaf557e791883f0139d4aed3d562db95c0193e028cba8", false, false},
		"hedge":         {"8f7d26480a22cfc03fd3de5b77d2c0c810364845c1cd5ffeb510668ff27eec77", "f2f5a617a554761c37ec6cb237022df108a067bbe403143eaeee29573e522f36", false, false},
		"hedgepolicy":   {"a3156794f5fb7829565f44fda6b0b382dd1597d69f3b1730635c3ab721ff88ef", "1caa8103bddfa41834ead35461a20362cdfb5f2c4cd9e60729895c860761d54f", false, true},
		"kindpolicy":    {"fff94809eca228697045c7f0f488005d54246642294bdc7963da7b6f471b129b", "bcaae270d09d1e29911009b80b986c708a1c62dbf272a8b2625ad676a78f7c2b", false, false},
		"lexpolicy":     {"64eccf16967ebb4f0b727d9dd63c626bbde28441e210c341c5b61aa4dd5a122b", "6f17c6bde26cf6f60fa00da74731854762f186c44c582c42d1e692f3fe4d19be", false, true},
		"mediapolicy":   {"686655955b12c48da1abc6ce6e32fad49d909099376ed2022dd79f6b5c74a30e", "acd9ad9bd3943f862b7d9dc60ae16fba492dd2e89c6269fd4048b43961514218", true, false},
		"parsepolicy":   {"aac54c7419ebcf8d30a6e4be9aeaad74fe0fcf4ccdfaf97aee8c8181de1322b3", "4ef6a1b02a851fb212f621bfc27d5281458daac48d0adecf48f3332398cf7c68", false, false},
		"pyemitpolicy":  {"3e3e7cffc5dfcab8df0acee050adc05a9a1cdbd62ae73c46347a80e1263eafd8", "3fc73d3ed2559530292cbbcfe2edef00bd3ccca097ca9ff543616d7de9eb861e", false, true},
		"refrainpolicy": {"896dc19bd1e5c9e9d2e3514f83a2513008f1b35225f856abe78af7c4557b8510", "1fc93d2da3f35de6bfc6b570c7ab3e0ff34d461a424db209025cd04ef8086155", false, true},
		"roundpolicy":   {"f9be1b1db05fa9c95f3c2e8a2f8f57bfd04c1a49ee9f7f992769179db5bc07b7", "f1297ea3912196b4e1e38bbb7814a5a9e5b523eb7d21e3244ca5717ab9ca0bb4", false, false},
		"sessionpolicy": {"16b19496c4265bfa8fe1af286537a74b2d6005253f88c228b6c8ebbc83461bc0", "d3db754e571542ca0b5cb96c1f25a7f950f63488cbc7c004d3507c3a1f0e7519", false, false},
		"syntaxpolicy":  {"ed0b8335cbf6009e0b62910eff0b6c566c29d97201648a0465fe43c4e50ec26c", "723061e6a70fe083a9b5c6a41a19bd484114ef0713db8b848e901b9e5118402a", false, false},
		"targetpolicy":  {"b8c8fe2c39416a10dd31d4f784fbd8fd80d6b1184ab1c2445cdf578f17cee5ba", "c8efc0f832a57ec9fcd6a1172a35adfeafaf6718c00b0aed4e5adf7c4929c3e6", false, false},
		"windowpolicy":  {"e3552b1223824f6086a89302d26b66debc7c228f5b12f53f7ae1815035609f17", "bb16499d25442a0db6faa7221502b11b2bf50a2dc4762eaf25d15df72748f105", false, false},
	}
	if len(list) != len(wantPolicies) {
		t.Fatalf("selfhost policy count = %d, want %d", len(list), len(wantPolicies))
	}

	for _, pol := range list {
		want, ok := wantPolicies[pol.Package]
		if !ok {
			t.Fatalf("unexpected selfhost policy %+v", pol)
		}
		if pol.Async != want.async {
			t.Fatalf("%s async = %v, want %v", pol.Package, pol.Async, want.async)
		}
		if pol.App != want.app {
			t.Fatalf("%s app = %v, want %v", pol.Package, pol.App, want.app)
		}
		src := readWireFile(t, pol.Source)
		if got := SHA256Hex(src); got != want.srcSHA {
			t.Fatalf("%s source SHA256 drifted: got %s, want %s", pol.Source, got, want.srcSHA)
		}
		var compiled []byte
		var err error
		if pol.App {
			compRes, diags := frontend.Compile(pol.Source, src)
			if diags.HasErrors() || compRes == nil || compRes.Program == nil {
				t.Fatalf("%s frontend compile: %s", pol.Package, diags.Error())
			}
			emitted, emitErr := emitgo.Emit(compRes.Program, emitgo.Options{Package: pol.Package, Target: caps.TargetGoLib})
			compiled, err = emitted.Code, emitErr
		} else if pol.Async {
			compiled, err = fari4.CompileAsyncGo(src, pol.Package)
		} else {
			compiled, err = compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: pol.Package})
		}
		if err != nil {
			t.Fatalf("%s compile: %v", pol.Package, err)
		}
		checkedIn := readWireFile(t, pol.Output)
		if got := SHA256Hex(checkedIn); got != want.genSHA {
			t.Fatalf("%s checked-in SHA256 drifted: got %s, want %s", pol.Output, got, want.genSHA)
		}
		if !bytes.Equal(compiled, checkedIn) {
			t.Fatalf("%s in-memory compile differs from checked-in %s", pol.Package, pol.Output)
		}
	}

	// Execute the real 2-stage overlay selfhost verification offline without -write.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "-mod=readonly", "./internal/selfhost")
	cmd.Dir = wireRoot
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("internal/selfhost 2-stage pass failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "23 Fari policies reproduced byte-for-byte, 0 updated") {
		t.Fatalf("unexpected selfhost output: %q", string(out))
	}
}

func TestBaselineTraceComparatorCatchesMutations(t *testing.T) {
	base := []TraceStep{
		{
			Epoch:    7,
			Revision: 1,
			Closed:   false,
			Receipt:  1,
			Outcome: plan.Outcome{
				Status:  "waiting",
				Verdict: "abstain",
				Effect:  "dispatch",
				Receipt: 1,
				Jobs:    []plan.Ticket{{Request: 1}},
			},
		},
	}
	if diff := CompareTraceStreams([][]TraceStep{base}, [][]TraceStep{slices.Clone(base)}); diff != nil {
		t.Fatalf("unexpected diff on identical traces: %v", diff)
	}

	mutations := []struct {
		wantField string
		mutate    func(*TraceStep)
	}{
		{"epoch", func(s *TraceStep) { s.Epoch = 8 }},
		{"revision", func(s *TraceStep) { s.Revision = 2 }},
		{"closed", func(s *TraceStep) { s.Closed = true }},
		{"receipt", func(s *TraceStep) { s.Receipt = 9 }},
		{"outcome.status", func(s *TraceStep) { s.Outcome.Status = "final" }},
		{"outcome.verdict", func(s *TraceStep) { s.Outcome.Verdict = "yes" }},
		{"outcome.effect", func(s *TraceStep) { s.Outcome.Effect = "none" }},
		{"outcome.receipt", func(s *TraceStep) { s.Outcome.Receipt = 2 }},
		{"outcome.jobs", func(s *TraceStep) { s.Outcome.Jobs = []plan.Ticket{{Request: 1, Retired: true}} }},
	}
	for _, tc := range mutations {
		cp := slices.Clone(base)
		cp[0].Outcome.Jobs = slices.Clone(base[0].Outcome.Jobs)
		tc.mutate(&cp[0])
		diff := CompareTraceStreams([][]TraceStep{base}, [][]TraceStep{cp})
		if diff == nil || diff.Field != tc.wantField || diff.Sequence != 0 || diff.Step != 0 {
			t.Fatalf("mutation %s: got diff=%+v", tc.wantField, diff)
		}
	}
	if diff := CompareTraceStreams([][]TraceStep{base}, [][]TraceStep{append(slices.Clone(base), base[0])}); diff == nil || diff.Field != "length" {
		t.Fatalf("expected length diff, got %+v", diff)
	}
	if diff := CompareTraceStreams([][]TraceStep{base}, [][]TraceStep{base, base}); diff == nil || diff.Field != "sequence_count" {
		t.Fatalf("expected sequence_count diff, got %+v", diff)
	}
}

func TestDecodeGoParityNDJSONValidation(t *testing.T) {
	const validRow = `[7,1,false,1,{"Status":"waiting","Verdict":"abstain","Effect":"dispatch","Receipt":1,"Jobs":[{"Request":1,"Response":0,"Failed":false,"Retired":false}]}]`
	got, err := DecodeGoParityNDJSON([]byte(validRow+"\n"), []int{1})
	if err != nil {
		t.Fatalf("valid parity row rejected: %v", err)
	}
	if len(got) != 1 || len(got[0]) != 1 || got[0][0].Epoch != 7 || got[0][0].Outcome.Effect != "dispatch" {
		t.Fatalf("unexpected decoded parity row: %+v", got)
	}

	// Negative or huge lengths must fail cleanly with an error instead of panicking or OOMing.
	for _, lengths := range [][]int{{-1}, {1, -2}} {
		if _, err := DecodeGoParityNDJSON([]byte(validRow+"\n"), lengths); err == nil {
			t.Fatalf("expected error for negative lengths %v", lengths)
		}
	}
	if _, err := DecodeGoParityNDJSON(nil, []int{math.MaxInt}); err == nil {
		t.Fatal("expected EOF error for DecodeGoParityNDJSON(nil, []int{math.MaxInt})")
	}
	if _, err := DecodeGoParityNDJSON([]byte(validRow+"\n"), []int{1, math.MaxInt}); err == nil {
		t.Fatal("expected EOF error for trailing huge length")
	}

	badRows := []struct {
		name string
		raw  string
	}{
		{"null_row", "null\n"},
		{"empty_array", "[]\n"},
		{"four_elements", `[7,1,false,1]` + "\n"},
		{"six_elements_extra_field", `[7,1,false,1,{"Status":"waiting","Verdict":"abstain","Effect":"dispatch","Receipt":1,"Jobs":[]},99]` + "\n"},
		{"null_epoch", `[null,1,false,1,{"Status":"waiting","Verdict":"abstain","Effect":"none","Receipt":1}]` + "\n"},
		{"null_closed", `[7,1,null,1,{"Status":"waiting","Verdict":"abstain","Effect":"none","Receipt":1}]` + "\n"},
		{"null_outcome", `[7,1,false,1,null]` + "\n"},
		{"bad_epoch_type", `["7",1,false,1,{"Status":"waiting","Verdict":"abstain","Effect":"none","Receipt":1}]` + "\n"},
		{"unknown_outcome_field", `[7,1,false,1,{"Status":"waiting","Verdict":"abstain","Effect":"none","Receipt":1,"Extra":true}]` + "\n"},
		{"trailing_line", validRow + "\n" + validRow + "\n"},
		{"unexpected_eof", ""},
	}
	for _, tc := range badRows {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeGoParityNDJSON([]byte(tc.raw), []int{1}); err == nil {
				t.Fatalf("DecodeGoParityNDJSON(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
}
