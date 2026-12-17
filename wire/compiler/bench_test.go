package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadExampleBench(b *testing.B, rel string) []byte {
	b.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", rel))
	if err != nil {
		b.Fatal(err)
	}
	return src
}

func runCompileBenchSuite(b *testing.B, src []byte, isActor bool) {
	b.Helper()
	b.Run("Check", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := Check(src); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Generate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := Generate(src)
			if err != nil {
				b.Fatal(err)
			}
			if len(out.Go) == 0 {
				b.Fatal("empty Go output")
			}
		}
	})
	b.Run("Compile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := Compile(src)
			if err != nil {
				b.Fatal(err)
			}
			if len(out) == 0 {
				b.Fatal("empty Go output")
			}
		}
	})
	b.Run("CompileGo", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := CompileGo(src)
			if err != nil {
				b.Fatal(err)
			}
			if len(out) == 0 {
				b.Fatal("empty Go output")
			}
		}
	})
	b.Run("CompileRust", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := CompileRust(src)
			if err != nil {
				b.Fatal(err)
			}
			if len(out) == 0 {
				b.Fatal("empty Rust output")
			}
		}
	})
	if !isActor {
		opt := GoLibraryOptions{Package: "demo", Function: "Run"}
		b.Run("CompileGoLibrary", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := CompileGoLibrary(src, opt)
				if err != nil {
					b.Fatal(err)
				}
				if len(out) == 0 {
					b.Fatal("empty Go library output")
				}
			}
		})
	}
}

func BenchmarkCompile_LaunchGate(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, filepath.Join("fari2", "launch_gate.fari")), false)
}

func BenchmarkCompile_TaskTier(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, filepath.Join("fari2", "task_tier.fari")), false)
}

func BenchmarkCompile_Decisions(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, filepath.Join("fari2", "decisions.fari")), false)
}

func BenchmarkCompile_Ladder(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, filepath.Join("fari2", "ladder.fari")), false)
}

func BenchmarkCompile_Ruling(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, filepath.Join("fari2", "ruling.fari")), false)
}

func BenchmarkCompile_Server(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, "server.fari"), false)
}

func BenchmarkCompile_Actors(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, "actors.fari"), true)
}

func BenchmarkCompile_Pool(b *testing.B) {
	runCompileBenchSuite(b, loadExampleBench(b, "pool.fari"), true)
}

func BenchmarkCompile_SynthFari1(b *testing.B) {
	runCompileBenchSuite(b, buildBenchFari1Stress(), false)
}

func BenchmarkCompile_SynthFari2(b *testing.B) {
	runCompileBenchSuite(b, buildBenchFari2Stress(), false)
}

func BenchmarkCompile_SynthFari2WideMatch(b *testing.B) {
	runCompileBenchSuite(b, buildBenchFari2WideMatch(), false)
}

func BenchmarkCompile_SynthFari2Actor(b *testing.B) {
	runCompileBenchSuite(b, buildBenchFari2ActorStress(), true)
}

// buildBenchFari1Stress returns a valid 240-line Fari 1 program exercising
// branches, part/end streams, repair frames, repeat loops, expect, and serve.
func buildBenchFari1Stress() []byte {
	var b strings.Builder
	b.WriteString("fari 1\n")
	b.WriteString("input <04><01><04><02><04><03><04><04>\n")
	b.WriteString("seed = a <say> $input\n")
	b.WriteString("ack0 = b <echo> $seed @seed\n")
	for i := range 6 {
		if i%2 == 0 {
			b.WriteString("if ack0 == seed\n")
		} else {
			b.WriteString("if ack0 != seed\n")
		}
		fmt.Fprintf(&b, "  q%d = b <which> @seed\n", i)
		fmt.Fprintf(&b, "  c%d = a <clarify> \"fixed\" @q%d\n", i, i)
		fmt.Fprintf(&b, "  e%d = b <echo> $c%d @c%d\n", i, i, i)
		fmt.Fprintf(&b, "  expect e%d == c%d\n", i, i)
		b.WriteString("else\n")
		fmt.Fprintf(&b, "  p%d = a <part> \"seg-%d-\"\n", i, i)
		fmt.Fprintf(&b, "  q%d = a <end> \"tail\" @p%d\n", i, i)
		fmt.Fprintf(&b, "  e%d = b <echo> $q%d @q%d\n", i, i, i)
		fmt.Fprintf(&b, "  expect e%d == q%d\n", i, i)
		b.WriteString("end\n")
	}
	b.WriteString("repeat 4\n")
	b.WriteString("  rp = a <say> \"loopitem\"\n")
	b.WriteString("  re = b <echo> $rp @rp\n")
	b.WriteString("  expect re == rp\n")
	b.WriteString("end\n")
	for i := range 54 {
		fmt.Fprintf(&b, "m%d = a <say> \"payload_%02d_alpha_beta\"\n", i, i)
		fmt.Fprintf(&b, "r%d = b <echo> $m%d @m%d\n", i, i, i)
		fmt.Fprintf(&b, "expect r%d == m%d\n", i, i)
	}
	b.WriteString("tail = a <say> $ack0\n")
	b.WriteString("final = b <echo> $tail @tail\n")
	b.WriteString("serve /stress $final\n")
	return []byte(b.String())
}

func writeBenchLargeSetsAndPhrases(b *strings.Builder) {
	var sw1, sw2, sw3 strings.Builder
	for i := range 180 {
		if i > 0 {
			sw1.WriteByte(' ')
			sw2.WriteByte(' ')
			sw3.WriteByte(' ')
		}
		fmt.Fprintf(&sw1, "tok_%03d_w", i)
		fmt.Fprintf(&sw2, "pre_%03d_", i)
		fmt.Fprintf(&sw3, ".ext%03d", i)
	}
	fmt.Fprintf(b, "set large_words %q\n", sw1.String())
	fmt.Fprintf(b, "set large_prefixes %q\n", sw2.String())
	fmt.Fprintf(b, "set large_exts %q\n", sw3.String())

	for p := range 4 {
		var sp strings.Builder
		for i := range 100 {
			if i > 0 {
				sp.WriteString(", ")
			}
			fmt.Fprintf(&sp, "p%d phrase %03d", p, i)
		}
		fmt.Fprintf(b, "phrases phrases_%d %q\n", p, sp.String())
	}
}

func writeBenchWide14ColMatch(b *strings.Builder, rows int) {
	b.WriteString("tier = match c0 | c1 | c2 | c3 | c4 | c5 | c6 | c7 | c8 | c9 | c10 | c11 | c12 | c13\n")
	for i := range rows - 1 {
		fmt.Fprintf(b,
			"    \"a_%02d\" | in large_words | starts large_prefixes | ends large_exts | contains phrases_0 | not contains phrases_1 | any in large_words | all in large_words | none in large_exts | > %dms | <= %d%% | between %d and %d | == true | contains phrases_2 -> \"row_%02d\"\n",
			i, 50+i*5, 20+(i%75), i+1, i+500, i)
	}
	b.WriteString("    _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ -> \"tier_default\"\n")
	b.WriteString("end\n")
}

// buildBenchFari2WideMatch exercises a 14-column x 60-row match and heavy phrases contains.
func buildBenchFari2WideMatch() []byte {
	var b strings.Builder
	b.WriteString("fari 2\n")
	b.WriteString(`input c0 "tok_042_w"
input c1 "tok_001_w"
input c2 "pre_005_name"
input c3 "service/handler.ext010"
input c4 "normal request text"
input c5 "clean summary text"
input c6 "tok_001_w tok_002_w"
input c7 "tok_010_w tok_020_w"
input c8 "plain_tag"
input c9 120ms
input c10 60%
input c11 100
input c12 true
input c13 "audit payload"
`)
	writeBenchLargeSetsAndPhrases(&b)
	writeBenchWide14ColMatch(&b, 60)
	for i := range 20 {
		fmt.Fprintf(&b, "expect not (c4 contains phrases_%d) because \"phrase_%d\"\n", i%4, i)
	}
	b.WriteString("out = a <say> $tier\n")
	b.WriteString("serve /wide $out\n")
	b.WriteString("grant tier\n")
	return []byte(b.String())
}

// buildBenchFari2Stress returns a ~3500-line Fari 2 stress program with a
// wide 14-col match, heavy phrases contains, 16-branch if/else, and recursive refrain.
func buildBenchFari2Stress() []byte {
	var b strings.Builder
	b.WriteString("fari 2\n")
	b.WriteString(`input c0 "tok_042_w"
input c1 "tok_001_w"
input c2 "pre_005_name"
input c3 "service/handler.ext010"
input c4 "normal request text"
input c5 "clean summary text"
input c6 "tok_001_w tok_002_w"
input c7 "tok_010_w tok_020_w"
input c8 "plain_tag"
input c9 120ms
input c10 60%
input c11 100
input c12 true
input c13 "audit payload"
input slo 500ms
input payload 8MiB
input max_payload 64MiB
input ladder "missing_a missing_b tok_050_w tok_060_w"
input mode 7
`)
	writeBenchLargeSetsAndPhrases(&b)
	b.WriteString(`refrain scan_ladder(items) depth 12
    hd = first of items
    if empty hd
        return ""
    end
    if hd in large_words
        return hd
    end
    return scan_ladder(after items)
recourse
    return ""
end
`)
	writeBenchWide14ColMatch(&b, 60)
	for i := range 16 {
		if i == 0 {
			fmt.Fprintf(&b, "if mode == %d\n", i)
		} else {
			fmt.Fprintf(&b, "else\nif mode == %d\n", i)
		}
		fmt.Fprintf(&b, "    b_%d = c9 plus %dms\n", i, i*10)
		fmt.Fprintf(&b, "    expect b_%d <= slo because \"branch latency check\"\n", i)
	}
	b.WriteString("else\n    b_else = 1ms\n")
	for range 16 {
		b.WriteString("end\n")
	}
	b.WriteString("picked = scan_ladder(ladder)\n")
	b.WriteString("headroom = max_payload minus payload\n")
	b.WriteString("winner = best of \"fast\" : 95, \"safe\" : 80 by highest tiebreak lexical\n")
	b.WriteString("chosen = prefer picked over winner\n")
	// Pad to ~3500 non-empty instructions (<4096).
	for i := range 1090 {
		fmt.Fprintf(&b, "v%d = (%d plus %d) times 2\n", i, i+1, (i%17)+1)
		fmt.Fprintf(&b, "expect v%d >= 2 because \"pos\"\n", i)
		if i%30 == 0 {
			fmt.Fprintf(&b, "s%d = lower trim chosen\n", i)
		} else {
			fmt.Fprintf(&b, "expect not (c4 contains phrases_%d) or c0 in large_words because \"pchk\"\n", i%4)
		}
	}
	b.WriteString("out = a <say> $chosen\n")
	b.WriteString("serve /decision $out\n")
	b.WriteString("grant chosen because tier\n")
	b.WriteString("recourse as err\n")
	b.WriteString("defer \"fallback\" because err\n")
	b.WriteString("end\n")
	return []byte(b.String())
}

// buildBenchFari2ActorStress returns a Fari 2 actor stress program with pools,
// array spawns, indexed handlers, and tally/quorum/majority checks.
func buildBenchFari2ActorStress() []byte {
	var b strings.Builder
	b.WriteString("fari 2\n")
	b.WriteString("pool stage threads 8\n")
	b.WriteString("supervisor root restarts 4\n")
	b.WriteString("spawn coordinator in stage\n")
	b.WriteString("spawn workers[16] as worker in stage under root\n")
	b.WriteString("spawn auditors[8] as auditor in stage under root\n")
	b.WriteString(`when worker receives <say> as msg
    if index < 12 and msg != previous
        reply <echo> $msg
    else
        if index == 12
            abstain
        else
            reply <refer> "alt"
        end
    end
end
when auditor receives <say> as msg
    if msg == "check"
        reply <echo> "ok"
    else
        reply <refer> "skip"
    end
end
`)
	for i := range 60 {
		fmt.Fprintf(&b, "t%d = send coordinator to workers <say> \"round_%02d\"\n", i, i)
		fmt.Fprintf(&b, "v%d = tally t%d within 5s\n", i, i)
		fmt.Fprintf(&b, "expect quorum v%d 8\n", i)
		fmt.Fprintf(&b, "expect majority v%d \"round_%02d\" quorum 8\n", i, i)
		fmt.Fprintf(&b, "a%d = send coordinator to auditors <say> \"check\"\n", i)
		fmt.Fprintf(&b, "c%d = await a%d count \"ok\" within 5s\n", i, i)
		fmt.Fprintf(&b, "expect c%d == 8\n", i)
	}
	return []byte(b.String())
}
