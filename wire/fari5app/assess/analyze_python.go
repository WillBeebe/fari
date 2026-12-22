package assess

import (
	"regexp"
	"strings"
)

var (
	pyDefRe           = regexp.MustCompile(`^(\s*)(?:(async)\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	pyClassRe         = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	pyImportRe        = regexp.MustCompile(`^\s*import\s+([A-Za-z_][A-Za-z0-9_.]*)(?:\s+as\s+([A-Za-z_][A-Za-z0-9_]*))?`)
	pyFromImportRe    = regexp.MustCompile(`^\s*from\s+([A-Za-z_][A-Za-z0-9_.]*)\s+import\s+(.+)`)
	pyLambdaRe        = regexp.MustCompile(`\blambda\b`)
	pyFloatLitRe      = regexp.MustCompile(`\b[0-9]+\.[0-9]+\b|\b[0-9]+(?:e|E)[+-]?[0-9]+\b`)
	pyNegLitRe        = regexp.MustCompile(`(?:^|[=(\[,:\s])-([0-9]+)\b`)
	pyComprehensionRe = regexp.MustCompile(`[\[{][^\n\]{}]*\bfor\b[^\n\]{}]*\bin\b[^\n\]{}]*[\]}]`)
)

func analyzePythonFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	lines := f.lines
	if len(lines) == 0 {
		finalizeFileFromSymbols(&fa)
		return fa
	}

	// Precompute stripped code lines (removing comments & triple-quoted/single-quoted strings)
	// so string literals/docstrings do not trigger false feature/host blockers.
	codeLines, imports := stripPythonStringsAndCollectImports(lines)

	type rawBlock struct {
		name      string
		kind      string
		indent    int
		startLine int
		endLine   int
		isAsync   bool
		classHost string
	}

	var blocks []rawBlock
	activeClass := ""
	activeClassIndent := -1

	// First pass: identify top-level functions, classes, and class methods with exact indentation spans.
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		code := codeLines[i]
		trimmed := strings.TrimSpace(code)
		if trimmed == "" || strings.HasPrefix(trimmed, "@") {
			continue
		}
		ind := leadingSpaces(raw)

		if activeClass != "" && ind <= activeClassIndent {
			activeClass = ""
			activeClassIndent = -1
		}

		if m := pyClassRe.FindStringSubmatch(code); m != nil {
			classIndent := len(m[1])
			className := m[2]
			endLn := findPythonBlockEnd(lines, codeLines, i, classIndent)
			// Find if this class contains methods; if so, cap class header symbol before first method
			// so symbol line spans stay disjoint.
			firstMethodIdx := -1
			for j := i + 1; j < endLn; j++ {
				if dm := pyDefRe.FindStringSubmatch(codeLines[j]); dm != nil && len(dm[1]) > classIndent {
					firstMethodIdx = j
					break
				}
			}
			if firstMethodIdx >= 0 {
				headerEnd := firstMethodIdx
				// Back up to exclude decorators belonging to the first method.
				for headerEnd > i+1 && strings.HasPrefix(strings.TrimSpace(lines[headerEnd-1]), "@") {
					headerEnd--
				}
				if headerEnd > i+1 {
					blocks = append(blocks, rawBlock{
						name: className, kind: "class", indent: classIndent,
						startLine: adjustDecoratorStart(lines, i, classIndent), endLine: headerEnd,
					})
				}
			} else {
				blocks = append(blocks, rawBlock{
					name: className, kind: "class", indent: classIndent,
					startLine: adjustDecoratorStart(lines, i, classIndent), endLine: endLn,
				})
			}
			activeClass = className
			activeClassIndent = classIndent
			continue
		}

		if m := pyDefRe.FindStringSubmatch(code); m != nil {
			defIndent := len(m[1])
			isAsync := m[2] == "async"
			fnName := m[3]
			if defIndent == 0 {
				endLn := findPythonBlockEnd(lines, codeLines, i, defIndent)
				blocks = append(blocks, rawBlock{
					name: fnName, kind: "func", indent: defIndent,
					startLine: adjustDecoratorStart(lines, i, defIndent), endLine: endLn, isAsync: isAsync,
				})
				i = endLn - 1
			} else if activeClass != "" && defIndent > activeClassIndent {
				endLn := findPythonBlockEnd(lines, codeLines, i, defIndent)
				blocks = append(blocks, rawBlock{
					name: activeClass + "." + fnName, kind: "method", indent: defIndent,
					startLine: adjustDecoratorStart(lines, i, defIndent), endLine: endLn, isAsync: isAsync,
					classHost: activeClass,
				})
				i = endLn - 1
			}
		}
	}

	if len(blocks) == 0 {
		sym := SymbolAssessment{
			Name: "<module>", Kind: "module",
			StartLine: 1, EndLine: len(lines), Lines: len(lines),
		}
		scanPythonLineRange(lines, codeLines, 1, len(lines), 0, false, imports, &sym.BlockerSpans)
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = []SymbolAssessment{sym}
		finalizeFileFromSymbols(&fa)
		return fa
	}

	skipBlockers := shouldSkipBlockerScan(f)
	for _, b := range blocks {
		sym := SymbolAssessment{
			Name:      b.name,
			Kind:      b.kind,
			StartLine: b.startLine,
			EndLine:   b.endLine,
			Lines:     b.endLine - b.startLine + 1,
		}
		if !skipBlockers {
			scanPythonLineRange(lines, codeLines, b.startLine, b.endLine, b.indent, b.isAsync, imports, &sym.BlockerSpans)
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = append(fa.Symbols, sym)
	}

	finalizeFileFromSymbols(&fa)
	return fa
}

func adjustDecoratorStart(lines []string, defIdx, indent int) int {
	start := defIdx + 1
	for j := defIdx - 1; j >= 0; j-- {
		s := strings.TrimSpace(lines[j])
		if strings.HasPrefix(s, "@") && leadingSpaces(lines[j]) == indent {
			start = j + 1
			continue
		}
		break
	}
	return start
}

func findPythonBlockEnd(lines, codeLines []string, headerIdx, baseIndent int) int {
	lastNonBlank := headerIdx + 1
	for j := headerIdx + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(codeLines[j])
		rawTrimmed := strings.TrimSpace(lines[j])
		if rawTrimmed == "" {
			continue
		}
		if trimmed != "" && !strings.HasPrefix(rawTrimmed, "#") {
			if leadingSpaces(lines[j]) <= baseIndent {
				return lastNonBlank
			}
		}
		lastNonBlank = j + 1
	}
	return lastNonBlank
}

func leadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func stripPythonStringsAndCollectImports(lines []string) ([]string, map[string]string) {
	codeLines := make([]string, len(lines))
	imports := make(map[string]string)

	inTriple := ""
	for i, line := range lines {
		var out strings.Builder
		j := 0
		for j < len(line) {
			if inTriple != "" {
				if strings.HasPrefix(line[j:], inTriple) {
					inTriple = ""
					j += 3
				} else {
					j++
				}
				continue
			}
			ch := line[j]
			if ch == '#' {
				break
			}
			if strings.HasPrefix(line[j:], `"""`) {
				inTriple = `"""`
				j += 3
				continue
			}
			if strings.HasPrefix(line[j:], `'''`) {
				inTriple = `'''`
				j += 3
				continue
			}
			if ch == '"' || ch == '\'' {
				quote := ch
				out.WriteByte(quote)
				j++
				for j < len(line) {
					if line[j] == '\\' && j+1 < len(line) {
						j += 2
						continue
					}
					if line[j] == quote {
						out.WriteByte(quote)
						j++
						break
					}
					j++
				}
				continue
			}
			out.WriteByte(ch)
			j++
		}
		c := out.String()
		codeLines[i] = c

		if m := pyImportRe.FindStringSubmatch(c); m != nil {
			mod := m[1]
			alias := m[2]
			if alias == "" {
				alias = strings.Split(mod, ".")[0]
			}
			imports[alias] = mod
		} else if m := pyFromImportRe.FindStringSubmatch(c); m != nil {
			mod := m[1]
			for _, part := range strings.Split(m[2], ",") {
				p := strings.TrimSpace(part)
				if p == "" {
					continue
				}
				fields := strings.Fields(p)
				if len(fields) == 3 && fields[1] == "as" {
					imports[fields[2]] = mod + "." + fields[0]
				} else if len(fields) >= 1 && fields[0] != "*" {
					imports[fields[0]] = mod + "." + fields[0]
				}
			}
		}
	}
	return codeLines, imports
}

func scanPythonLineRange(
	lines, codeLines []string,
	startLine, endLine, baseIndent int,
	isAsync bool,
	imports map[string]string,
	out *[]BlockerSpan,
) {
	if isAsync {
		*out = append(*out, BlockerSpan{
			Tag:       "f5_0_async_effects",
			StartLine: startLine, EndLine: endLine, Phase: PhaseP2,
			Detail: "async def requires P2/P3 resumable effect lowering",
		})
	}
	for ln := startLine; ln <= endLine && ln <= len(codeLines); ln++ {
		c := codeLines[ln-1]
		trim := strings.TrimSpace(c)
		if trim == "" {
			continue
		}

		// Nested def inside a function/method acts as a closure.
		if ln > startLine && baseIndent >= 0 {
			if dm := pyDefRe.FindStringSubmatch(c); dm != nil && len(dm[1]) > baseIndent {
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_closures",
					StartLine: ln, EndLine: ln, Phase: PhaseP1,
					Detail: "nested def closure rejected by F4 Python",
				})
			}
		}

		if pyLambdaRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_closures",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "lambda closure rejected by F4 Python",
			})
		}
		if strings.Contains(c, "await ") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_async_effects",
				StartLine: ln, EndLine: ln, Phase: PhaseP2,
				Detail: "await continuation requires P2 typed effects",
			})
		}
		if pyComprehensionRe.MatchString(c) || strings.Contains(c, "map(") || strings.Contains(c, "filter(") || strings.Contains(c, "zip(") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_map_filter_zip",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "comprehension/map/filter/zip requires P1 collection lowering",
			})
		}
		if strings.Contains(c, "set(") || strings.Contains(c, "dict(") || strings.Contains(c, "defaultdict") ||
			strings.Contains(c, "Counter(") || strings.Contains(c, "heapq.") || strings.Contains(c, ".setdefault(") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_runtime_collections",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "runtime dict/set/heap requires P1 Index/Set",
			})
		}
		if pyFloatLitRe.MatchString(c) || strings.Contains(c, "float(") || strings.Contains(c, "math.") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_floats",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "float literal/math requires P1 float profile",
			})
		}
		if pyNegLitRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_signed_neg",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "negative integer requires P1 signed integer support",
			})
		}

		// Regex
		if strings.Contains(c, "re.") || imports["re"] == "re" && containsIdent(c, "compile", "match", "search", "sub", "findall", "fullmatch") {
			if strings.Contains(c, "re.") {
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_regex",
					StartLine: ln, EndLine: ln, Phase: PhaseP1,
					Detail: "regex requires P1 bounded pattern matching",
				})
			}
		}

		// Native Host Responsibilities
		if containsAny(c, "open(", "shutil.", "glob.", "os.path.", "os.makedirs", "os.remove", "os.unlink", "os.listdir", "Path(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_fs_io", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python filesystem/path IO",
			})
		}
		if containsAny(c, "subprocess.", "os.system(", "os.popen(", "os.environ", "os.getenv(", "sys.exit(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_process_exec", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python subprocess/env/exit",
			})
		}
		if containsAny(c, "requests.", "urllib.", "httpx.", "aiohttp.", "socket.", "http.server", "FastAPI(", "Flask(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_net_http", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python network/HTTP client or server",
			})
		}
		if containsAny(c, "sqlite3.", "psycopg", "sqlalchemy") {
			*out = append(*out, BlockerSpan{
				Tag: "host_db_sql", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python SQL database driver",
			})
		}
		if containsAny(c, "time.time(", "time.monotonic(", "time.sleep(", "datetime.now(", "random.") {
			*out = append(*out, BlockerSpan{
				Tag: "host_clock_rng", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python live clock/sleep/RNG",
			})
		}
		if containsAny(c, "eval(", "exec(", "getattr(", "setattr(", "__import__(") {
			*out = append(*out, BlockerSpan{
				Tag: "host_reflection_dynamic", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python dynamic eval/reflection",
			})
		}
		if hasImportedCall(c, imports, "torch", "numpy", "mlx", "scipy", "pandas", "sklearn") ||
			containsAny(c, "torch.", "np.", "numpy.", "mlx.") {
			*out = append(*out, BlockerSpan{
				Tag: "host_ml_scientific", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "ML/scientific tensor computation",
			})
		}
		if hasImportedCall(c, imports, "pytest", "unittest") || containsAny(c, "pytest.", "unittest.") {
			*out = append(*out, BlockerSpan{
				Tag: "host_test_harness", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python test harness",
			})
		}
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func containsIdent(s string, idents ...string) bool {
	for _, id := range idents {
		if strings.Contains(s, id+"(") {
			return true
		}
	}
	return false
}

func hasImportedCall(line string, imports map[string]string, roots ...string) bool {
	for alias, mod := range imports {
		for _, r := range roots {
			if mod == r || strings.HasPrefix(mod, r+".") {
				if strings.Contains(line, alias+".") || strings.Contains(line, alias+"(") {
					return true
				}
			}
		}
	}
	return false
}
