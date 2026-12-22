package compat

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

func loadBenchFile(b *testing.B, relFromRepo string) []byte {
	b.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, relFromRepo))
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func BenchmarkBaselineColdCompile(b *testing.B) {
	helloSrc := loadBenchFile(b, "examples/hello.fari")
	decisionsSrc := loadBenchFile(b, "examples/fari2/decisions.fari")
	hedgeSrc := loadBenchFile(b, "examples/fari2/hedge_policy.fari")
	guideSrc := loadBenchFile(b, "examples/fari4/guide.fari")
	rulingSrc := loadBenchFile(b, "examples/fari4/ruling.fari")
	captionSrc := loadBenchFile(b, "examples/fari5/caption.fari")
	timingSrc := loadBenchFile(b, "examples/fari5/timing.fari")

	cases := []struct {
		name string
		src  []byte
		fn   func([]byte) (int, error)
	}{
		{
			name: "Fari1_Hello_GoExec",
			src:  helloSrc,
			fn: func(s []byte) (int, error) {
				out, err := compiler.CompileGo(s)
				return len(out), err
			},
		},
		{
			name: "Fari2_Decisions_GoLibrary",
			src:  decisionsSrc,
			fn: func(s []byte) (int, error) {
				out, err := compiler.CompileGoLibrary(s, compiler.GoLibraryOptions{Package: "decisions"})
				return len(out), err
			},
		},
		{
			name: "Fari2_HedgePolicy_GoLibrary",
			src:  hedgeSrc,
			fn: func(s []byte) (int, error) {
				out, err := compiler.CompileGoLibrary(s, compiler.GoLibraryOptions{Package: "hedge"})
				return len(out), err
			},
		},
		{
			name: "Fari4_Guide_Check",
			src:  guideSrc,
			fn: func(s []byte) (int, error) {
				err := fari4.Check(s)
				return 0, err
			},
		},
		{
			name: "Fari4_Guide_GoLibrary",
			src:  guideSrc,
			fn: func(s []byte) (int, error) {
				out, err := fari4.CompileGoLibrary(s, codegen.LibraryOptions{Package: "guide"}, spec.DefaultProfile())
				return len(out), err
			},
		},
		{
			name: "Fari4_Guide_JS",
			src:  guideSrc,
			fn: func(s []byte) (int, error) {
				out, err := fari4.CompileJS(s, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true, SourceMap: true})
				if err != nil {
					return 0, err
				}
				return len(out.Code) + len(out.DTS), nil
			},
		},
		{
			name: "Fari4_Guide_Python",
			src:  guideSrc,
			fn: func(s []byte) (int, error) {
				out, err := fari4.CompilePython(s, codegen.PythonOptions{Package: "guide", Stubs: true})
				if err != nil {
					return 0, err
				}
				return len(out.Code) + len(out.Stubs), nil
			},
		},
		{
			name: "Fari4_Guide_Swift",
			src:  guideSrc,
			fn: func(s []byte) (int, error) {
				out, err := fari4.CompileSwift(s, codegen.SwiftOptions{Namespace: "Compat"})
				return len(out), err
			},
		},
		{
			name: "Fari4_Ruling_GoLibrary",
			src:  rulingSrc,
			fn: func(s []byte) (int, error) {
				out, err := fari4.CompileGoLibrary(s, codegen.LibraryOptions{Package: "ruling"}, spec.DefaultProfile())
				return len(out), err
			},
		},
		{
			name: "Fari5_Caption_Compile",
			src:  captionSrc,
			fn: func(s []byte) (int, error) {
				p, err := fari5.Compile(s, "caption.fari")
				runtime.KeepAlive(p)
				return 0, err
			},
		},
		{
			name: "Fari5_Caption_GoLibrary",
			src:  captionSrc,
			fn: func(s []byte) (int, error) {
				p, err := fari5.Compile(s, "caption.fari")
				if err != nil {
					return 0, err
				}
				out, err := p.GoLibrary("caption")
				return len(out), err
			},
		},
		{
			name: "Fari5_Timing_Compile",
			src:  timingSrc,
			fn: func(s []byte) (int, error) {
				p, err := fari5.Compile(s, "timing.fari")
				runtime.KeepAlive(p)
				return 0, err
			},
		},
		{
			name: "Fari5_Timing_GoLibrary",
			src:  timingSrc,
			fn: func(s []byte) (int, error) {
				p, err := fari5.Compile(s, "timing.fari")
				if err != nil {
					return 0, err
				}
				out, err := p.GoLibrary("timing")
				return len(out), err
			},
		},
		{
			name: "Fari5_Timing_Erlang",
			src:  timingSrc,
			fn: func(s []byte) (int, error) {
				p, err := fari5.Compile(s, "timing.fari")
				if err != nil {
					return 0, err
				}
				out, err := p.Erlang("timing")
				return len(out), err
			},
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var lastGenBytes int
			for b.Loop() {
				n, err := tc.fn(tc.src)
				if err != nil {
					b.Fatal(err)
				}
				lastGenBytes = n
			}
			b.ReportMetric(float64(len(tc.src)), "src_bytes")
			b.ReportMetric(float64(lastGenBytes), "gen_bytes")
		})
	}
}

func BenchmarkBaselineGeneratedBytes(b *testing.B) {
	guideSrc := loadBenchFile(b, "examples/fari4/guide.fari")
	todoTheme := loadBenchFile(b, "web/todo/theme.fari")
	todoApp := loadBenchFile(b, "web/todo/app.fari")
	timingSrc := loadBenchFile(b, "examples/fari5/timing.fari")

	todoCSS, err := fari4.CompileCSS(todoTheme)
	if err != nil {
		b.Fatal(err)
	}
	timingProg, err := fari5.Compile(timingSrc, "timing.fari")
	if err != nil {
		b.Fatal(err)
	}

	targets := []struct {
		name string
		fn   func() (int, error)
	}{
		{
			name: "Fari4_Guide_GoLibrary",
			fn: func() (int, error) {
				out, err := fari4.CompileGoLibrary(guideSrc, codegen.LibraryOptions{Package: "guide"}, spec.DefaultProfile())
				return len(out), err
			},
		},
		{
			name: "Fari4_Guide_JS_ESM_DTS",
			fn: func() (int, error) {
				out, err := fari4.CompileJS(guideSrc, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true})
				if err != nil {
					return 0, err
				}
				return len(out.Code) + len(out.DTS), nil
			},
		},
		{
			name: "Fari4_Guide_Python_Stubs",
			fn: func() (int, error) {
				out, err := fari4.CompilePython(guideSrc, codegen.PythonOptions{Package: "guide", Stubs: true})
				if err != nil {
					return 0, err
				}
				return len(out.Code) + len(out.Stubs), nil
			},
		},
		{
			name: "Fari4_Guide_Swift",
			fn: func() (int, error) {
				out, err := fari4.CompileSwift(guideSrc, codegen.SwiftOptions{Namespace: "Compat"})
				return len(out), err
			},
		},
		{
			name: "Fari4_Todo_CSS",
			fn: func() (int, error) {
				out, err := fari4.CompileCSS(todoTheme)
				return len(out), err
			},
		},
		{
			name: "Fari4_Todo_Web",
			fn: func() (int, error) {
				out, err := fari4.CompileWeb(todoApp, todoCSS)
				return len(out), err
			},
		},
		{
			name: "Fari5_Timing_GoLibrary",
			fn: func() (int, error) {
				out, err := timingProg.GoLibrary("timing")
				return len(out), err
			},
		},
		{
			name: "Fari5_Timing_GoExec",
			fn: func() (int, error) {
				out, err := timingProg.GoExecutable()
				return len(out), err
			},
		},
		{
			name: "Fari5_Timing_Erlang",
			fn: func() (int, error) {
				out, err := timingProg.Erlang("timing")
				return len(out), err
			},
		},
	}

	for _, tc := range targets {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var n int
			for b.Loop() {
				var err error
				n, err = tc.fn()
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(n), "gen_bytes")
		})
	}
}

func BenchmarkBaselineTransitionLatency(b *testing.B) {
	captionSrc := loadBenchFile(b, "examples/fari5/caption.fari")
	captionProg, err := fari5.Compile(captionSrc, "caption.fari")
	if err != nil {
		b.Fatal(err)
	}
	timingSrc := loadBenchFile(b, "examples/fari5/timing.fari")
	timingProg, err := fari5.Compile(timingSrc, "timing.fari")
	if err != nil {
		b.Fatal(err)
	}
	corpus, err := BuildTimingCorpus(timingProg)
	if err != nil {
		b.Fatal(err)
	}

	captionEvents := []rt.Event{
		{Epoch: 7, Revision: 1, Receipt: 1, Changed: false, Values: []rt.Value{{Number: 256}, {Text: ""}}},
		{Epoch: 7, Revision: 2, Receipt: 2, Changed: true, Valid: true, Values: []rt.Value{{Number: 256}, {Text: "quiet"}}},
		{Epoch: 7, Revision: 3, Receipt: 3, Changed: true, Valid: true, Values: []rt.Value{{Number: 256}, {Text: "loud"}}},
		{Epoch: 7, Revision: 3, Receipt: 4, Changed: false, Values: []rt.Value{{Number: 256}, {Text: "loud"}}},
		{Epoch: 7, Revision: 4, Receipt: 5, Finished: true, Valid: true, Values: []rt.Value{{Number: 256}, {Text: "loud"}}},
	}

	b.Run("Fari5_Caption_Reference5Turns", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, step, err := captionProg.Reference(7)
			if err != nil {
				b.Fatal(err)
			}
			for _, ev := range captionEvents {
				if _, err := step(ev); err != nil {
					b.Fatal(err)
				}
			}
		}
		b.ReportMetric(float64(len(captionEvents)), "turns/op")
	})

	b.Run("Fari5_Caption_HostSession5Turns", func(b *testing.B) {
		b.ReportAllocs()
		h := timingHost{b: timingBinding("caption"), level: 256}
		for b.Loop() {
			c, step, err := captionProg.Reference(7)
			if err != nil {
				b.Fatal(err)
			}
			s, err := rt.Bind(c, h.b, step)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := sendTimingEvents(s, &h, "loud block", "partial quiet", "correct loud", "close speech", "close caption"); err != nil {
				_, _ = s.Cancel()
				b.Fatal(err)
			}
			_, _ = s.Cancel()
		}
		b.ReportMetric(5, "turns/op")
	})

	b.Run("Fari5_Timing_Order0_Reference15Turns", func(b *testing.B) {
		b.ReportAllocs()
		order0 := corpus.Events[1]
		for b.Loop() {
			if _, err := EvaluateReferenceEvents(timingProg, 7, order0); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(len(order0)), "turns/op")
	})

	b.Run("Fari5_Timing_All181Traces_Reference", func(b *testing.B) {
		b.ReportAllocs()
		totalTurns := 0
		for _, seq := range corpus.Events {
			totalTurns += len(seq)
		}
		for b.Loop() {
			for _, seq := range corpus.Events {
				if _, err := EvaluateReferenceEvents(timingProg, 7, seq); err != nil {
					b.Fatal(err)
				}
			}
		}
		b.ReportMetric(float64(totalTurns), "turns/op")
	})

	guideSrc := loadBenchFile(b, "examples/fari4/guide.fari")
	work := interp.RecordVal(map[string]interp.Value{
		"role":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Role"}, "Design", 1),
		"tier":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Tier"}, "Trivial", 1),
		"read_only": interp.BoolVal(false),
	})
	b.Run("Fari4_Guide_Play", func(b *testing.B) {
		b.ReportAllocs()
		prof := spec.DefaultProfile()
		for b.Loop() {
			res, err := fari4.PlayWithArgs(guideSrc, "assignment", []interp.Value{work}, prof)
			if err != nil {
				b.Fatal(err)
			}
			runtime.KeepAlive(res)
		}
	})
}

func BenchmarkBaselineTraceCompare(b *testing.B) {
	timingSrc := loadBenchFile(b, "examples/fari5/timing.fari")
	timingProg, err := fari5.Compile(timingSrc, "timing.fari")
	if err != nil {
		b.Fatal(err)
	}
	corpus, err := BuildTimingCorpus(timingProg)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if diff := CompareTraceStreams(corpus.WantTraces, corpus.WantTraces); diff != nil {
			b.Fatal(diff)
		}
	}
}
