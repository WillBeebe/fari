package compiler

import (
	"bytes"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func collectExampleFariFiles(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..", "examples")
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".fari") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	slices.Sort(files)
	if len(files) < 51 {
		t.Fatalf("expected at least 51 example .fari files, found %d", len(files))
	}
	return files
}

func assertGofmtCanonical(t *testing.T, label string, src []byte) {
	t.Helper()
	formatted, err := format.Source(src)
	if err != nil {
		t.Fatalf("%s: format.Source failed: %v\n%s", label, err, src)
	}
	if !bytes.Equal(src, formatted) {
		t.Fatalf("%s: output differs from gofmt canonical formatting:\n%s", label, firstByteDiff(src, formatted))
	}
}

func firstByteDiff(got, want []byte) string {
	gotLines := bytes.Split(got, []byte("\n"))
	wantLines := bytes.Split(want, []byte("\n"))
	n := min(len(gotLines), len(wantLines))
	for i := 0; i < n; i++ {
		if !bytes.Equal(gotLines[i], wantLines[i]) {
			return fmt.Sprintf("line %d:\n  got:  %q\n  want: %q", i+1, gotLines[i], wantLines[i])
		}
	}
	return fmt.Sprintf("line count got=%d want=%d", len(gotLines), len(wantLines))
}

func TestGofmtParityAndAPIAllExamples(t *testing.T) {
	files := collectExampleFariFiles(t)
	for _, path := range files {
		rel, _ := filepath.Rel(filepath.Join("..", ".."), path)
		t.Run(rel, func(t *testing.T) {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			if err := Check(src); err != nil {
				t.Fatalf("Check(%s): %v", rel, err)
			}

			goOut, err := CompileGo(src)
			if err != nil {
				t.Fatalf("CompileGo(%s): %v", rel, err)
			}
			assertGofmtCanonical(t, rel+" CompileGo", goOut)

			gen, err := Generate(src)
			if err != nil {
				t.Fatalf("Generate(%s): %v", rel, err)
			}
			if !bytes.Equal(goOut, gen.Go) {
				t.Fatalf("%s: CompileGo != Generate().Go:\n%s", rel, firstByteDiff(goOut, gen.Go))
			}

			refusal := fmt.Sprintf("F%d-TARGET", gen.SourceVersion)
			if gen.SourceVersion == 4 || gen.SourceVersion == 5 {
				if !strings.Contains(gen.RustUnsupported, refusal) {
					t.Fatalf("%s: expected RustUnsupported containing %s, got %q", rel, refusal, gen.RustUnsupported)
				}
				if _, err := CompileRust(src); err == nil || !strings.Contains(err.Error(), refusal) {
					t.Fatalf("%s: CompileRust expected %s error, got %v", rel, refusal, err)
				}
			} else {
				rustOut, err := CompileRust(src)
				if err != nil {
					t.Fatalf("CompileRust(%s): %v", rel, err)
				}
				if !bytes.Equal(rustOut, gen.Rust) {
					t.Fatalf("%s: CompileRust != Generate().Rust", rel)
				}
			}

			metaOnly, err := GenerateWithOptions(src, EmitOptions{})
			if err != nil {
				t.Fatalf("GenerateWithOptions({}, %s): %v", rel, err)
			}
			if len(metaOnly.Go) != 0 || len(metaOnly.Rust) != 0 || metaOnly.Actors != gen.Actors {
				t.Fatalf("%s: EmitOptions{} mismatch: go=%d rust=%d actors=%v (want %v)",
					rel, len(metaOnly.Go), len(metaOnly.Rust), metaOnly.Actors, gen.Actors)
			}

			goOnly, err := GenerateWithOptions(src, EmitOptions{Go: true, Format: true})
			if err != nil {
				t.Fatalf("GenerateWithOptions(Go): %v", err)
			}
			if !bytes.Equal(goOnly.Go, gen.Go) || len(goOnly.Rust) != 0 {
				t.Fatalf("%s: EmitOptions{Go:true} mismatch", rel)
			}

			if gen.SourceVersion == 4 || gen.SourceVersion == 5 {
				if _, err := GenerateWithOptions(src, EmitOptions{Rust: true}); err == nil || !strings.Contains(err.Error(), refusal) {
					t.Fatalf("%s: EmitOptions{Rust:true} expected %s error, got %v", rel, refusal, err)
				}
			} else {
				rustOnly, err := GenerateWithOptions(src, EmitOptions{Rust: true})
				if err != nil {
					t.Fatalf("GenerateWithOptions(Rust): %v", err)
				}
				if !bytes.Equal(rustOnly.Rust, gen.Rust) || len(rustOnly.Go) != 0 {
					t.Fatalf("%s: EmitOptions{Rust:true} mismatch", rel)
				}
			}

			// Verify CompileGoLibrary gofmt canonicality (with and without Route)
			// on every non-actor/non-stateful example that supports library mode.
			for _, libOpt := range []GoLibraryOptions{
				{Package: "fari", Function: "Run"},
				{Package: "fari", Function: "Run", Route: "/"},
			} {
				libOut, err := CompileGoLibrary(src, libOpt)
				if err != nil {
					continue
				}
				assertGofmtCanonical(t, fmt.Sprintf("%s CompileGoLibrary(route=%q)", rel, libOpt.Route), libOut)
			}
		})
	}
}

func TestGofmtParitySynthetics(t *testing.T) {
	cases := []struct {
		name         string
		src          string
		checkLib     bool
		checkRoute   string
		fari2NoFmtEq bool
	}{
		{
			name: "fari1_stream_routes",
			src: `fari 1
input <07><08>
seed = a <say> $input
copy = b <echo> @seed
if copy == seed
  out = a <say> "ok"
  serve /ok $out
else
  out = b <say> "no"
  serve /no $out
end
`,
			checkLib:   true,
			checkRoute: "/ok",
		},
		{
			name: "fari1_actor_protocol",
			src: `fari 1
spawn left
spawn right
when right receives <say> as msg
  if msg == previous
    reply <refer> "again"
  else
    reply <echo> $msg
  end
end
tok = send left to right <say> "ping"
ans = await tok
again = send left to right <say> $ans
await again
`,
		},
		{
			name: "fari2_actor_pool_voting",
			src: `fari 2
spawn chair
spawn panel[5] as voter
when voter receives <say> as ball
  if index == 0
    abstain
  else
    if index < 4
      reply <echo> "yes"
    else
      reply <refer> "no"
    end
  end
end
call = send chair to panel <say> "vote"
yes = await call count "yes" within 10s
expect yes == 3
`,
		},
		{
			name: "fari2_tier1_constructs_and_shortcircuit",
			src: `fari 2
set single "only"
set small "alpha beta gamma delta"
set big "w01 w02 w03 w04 w05 w06 w07 w08 w09 w10 w11 w12 w13 w14 w15 w16 w17 w18"
phrases pre "pre-"
phrases suf "-suf"
phrases sub "mid"

refrain walk(words) depth 6
  h = first of words
  if empty h
    return ""
  end
  if h in small
    return h
  end
  rest_words = after words
  return walk(rest_words)
recourse
  return "fallback"
end

refrain unused_helper(x)
  return x
end

decision alpha_gate
  input text_in "  Pre-alpha-suf  "
  input n 12
  input limit 20
  input flag false

  cleaned = lower trim text_in
  expect n between 0 and 100 because "out of range"

  found = walk(cleaned)
  cnt = count of cleaned
  picked = best of "a" : cnt, "b" : n by highest tiebreak fail recourse "b"
  chosen = prefer found over picked

  tag = match cleaned | n
    in big   | > 10 -> "big"
    in small | _    -> chosen
    _        | _    -> "none"
  end

  if (cleaned starts pre or cleaned ends suf) and (any cleaned in big or cleaned contains sub)
    grant tag because "passed"
  else
    if (none cleaned in big and flag == true) or (all cleaned in small or n > limit)
      defer "retry" because "retry"
    else
      deny because "blocked"
    end
  end
end

decision beta_gate
  input text_in "  alpha  "
  input n 5
  cleaned = lower trim text_in
  found = walk(cleaned)
  ans = a <say> $found
  serve /out $ans
end
`,
			checkLib:     true,
			fari2NoFmtEq: true,
		},
		{
			name: "fari2_loop_encore_and_recourse",
			src: `fari 2
input items "a b"
set allowed "a b c"
expect not empty items because "need items"
encore 2
  recourse "fallback"
  expect (any items in allowed or all items in allowed) and not none items in allowed because "bad"
end
ans = a <say> "done"
serve /status $ans
`,
			checkLib:     false,
			fari2NoFmtEq: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			if err := Check(src); err != nil {
				t.Fatalf("Check: %v", err)
			}
			goOut, err := CompileGo(src)
			if err != nil {
				t.Fatalf("CompileGo: %v", err)
			}
			assertGofmtCanonical(t, tc.name+" CompileGo", goOut)

			rustOut, err := CompileRust(src)
			if err != nil {
				t.Fatalf("CompileRust: %v", err)
			}

			gen, err := Generate(src)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if !bytes.Equal(goOut, gen.Go) {
				t.Fatalf("CompileGo != Generate().Go:\n%s", firstByteDiff(goOut, gen.Go))
			}
			if !bytes.Equal(rustOut, gen.Rust) {
				t.Fatalf("CompileRust != Generate().Rust")
			}
			if tc.fari2NoFmtEq {
				noFmt, err := GenerateWithOptions(src, EmitOptions{Go: true, Format: false})
				if err != nil {
					t.Fatalf("GenerateWithOptions(Format:false): %v", err)
				}
				if !bytes.Equal(noFmt.Go, goOut) {
					t.Fatalf("Fari 2 Format:false differs from Format:true:\n%s", firstByteDiff(noFmt.Go, goOut))
				}
			}

			if tc.checkLib {
				libOut, err := CompileGoLibrary(src, GoLibraryOptions{Package: "fari", Function: "Run"})
				if err != nil {
					t.Fatalf("CompileGoLibrary: %v", err)
				}
				assertGofmtCanonical(t, tc.name+" CompileGoLibrary", libOut)

				if tc.checkRoute != "" {
					routeOut, err := CompileGoLibrary(src, GoLibraryOptions{Package: "fari", Function: "Run", Route: tc.checkRoute})
					if err != nil {
						t.Fatalf("CompileGoLibrary(Route=%q): %v", tc.checkRoute, err)
					}
					assertGofmtCanonical(t, tc.name+" CompileGoLibrary(route)", routeOut)
				}
			}
		})
	}
}

func TestCheckAndGenerateErrorParity(t *testing.T) {
	invalidCases := []struct {
		name string
		src  string
	}{
		{
			name: "bad_version_header",
			src:  "fari 99\nx = a <say> \"hi\"\n",
		},
		{
			name: "invalid_fari1_stream",
			src:  "fari 1\nnot a valid fari instruction\n",
		},
		{
			name: "invalid_fari1_actor_unawaited",
			src: `fari 1
spawn a
spawn b
when b receives <say> as m
  reply <echo> $m
end
tok = send a to b <say> "hi"
`,
		},
		{
			name: "invalid_fari2_actor_syntax",
			src: `fari 2
spawn a
spawn b
when b receives <bogus_kind> as m
  reply <echo> $m
end
`,
		},
		{
			name: "invalid_duplicate_decision",
			src: `fari 2
decision d
  input x 1
  grant "ok" because "good"
end
decision d
  input y 2
  grant "ok" because "good"
end
`,
		},
		{
			name: "invalid_route_type_mismatch",
			src: `fari 2
input flag true
if flag == true
  a1 = a <say> $flag
  serve /out $a1
else
  a2 = a <say> "text"
  serve /out $a2
end
`,
		},
		{
			name: "invalid_mixed_bool_ruling",
			src: `fari 2
input flag true
if flag == true
  grant true because "yes"
else
  grant "no" because "no"
end
`,
		},
		{
			name: "invalid_decision_go_name_collision",
			src: `fari 2
decision run_gate
  input x 1
  grant "ok" because "yes"
end
decision RunGate
  input x 2
  grant "ok" because "yes"
end
`,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			checkErr := Check(src)
			_, genErr := Generate(src)
			_, optErr := GenerateWithOptions(src, EmitOptions{})

			if checkErr == nil {
				t.Fatalf("Check(%s) unexpectedly succeeded (Generate err: %v)", tc.name, genErr)
			}
			if genErr == nil {
				t.Fatalf("Generate(%s) unexpectedly succeeded (Check err: %v)", tc.name, checkErr)
			}
			if optErr == nil {
				t.Fatalf("GenerateWithOptions({}, %s) unexpectedly succeeded (Check err: %v)", tc.name, checkErr)
			}
		})
	}
}
