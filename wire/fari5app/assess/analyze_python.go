package assess

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

var (
	pyDefRe           = regexp.MustCompile(`^(\s*)(?:(async)\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	pyClassRe         = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	pyImportStmtRe    = regexp.MustCompile(`^\s*import\s+(.+)`)
	pyFromImportRe    = regexp.MustCompile(`^\s*from\s+([A-Za-z_][A-Za-z0-9_.]*)\s+import\s+(.+)`)
	pyIdentRe         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	pyModPathRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
	pyLambdaRe        = regexp.MustCompile(`\blambda\b`)
	pyFloatLitRe      = regexp.MustCompile(`\b[0-9]+\.[0-9]+\b|\b[0-9]+(?:e|E)[+-]?[0-9]+\b`)
	pyNegLitRe        = regexp.MustCompile(`(?:^|[=(\[,:\s])-([0-9]+)\b`)
	pyComprehensionRe = regexp.MustCompile(`[\[{][^\n\]{}]*\bfor\b[^\n\]{}]*\bin\b[^\n\]{}]*[\]}]`)
	pyYieldRe         = regexp.MustCompile(`\byield\b`)
	pyTryExceptRe     = regexp.MustCompile(`^\s*(?:try\s*:|except\b)`)
	pyWithStmtRe      = regexp.MustCompile(`^\s*(?:async\s+)?with\b`)
	pyVarArgsRe       = regexp.MustCompile(`def\s+[A-Za-z_][A-Za-z0-9_]*\s*\([^)]*\*`)
)

var (
	pyKnownPureRoots = map[string]bool{
		"math": true, "re": true, "json": true, "typing": true, "dataclasses": true,
		"enum": true, "collections": true, "itertools": true, "functools": true,
		"decimal": true, "datetime": true, "time": true, "__future__": true,
	}
	pyKnownHostRoots = map[string]bool{
		"os": true, "sys": true, "shutil": true, "glob": true, "pathlib": true,
		"subprocess": true, "sqlite3": true, "psycopg": true, "psycopg2": true,
		"sqlalchemy": true, "requests": true, "urllib": true, "httpx": true,
		"aiohttp": true, "socket": true, "http": true, "fastapi": true, "flask": true,
		"random": true, "torch": true, "numpy": true, "mlx": true, "scipy": true,
		"pandas": true, "sklearn": true, "pytest": true, "unittest": true,
		"argparse": true, "click": true, "logging": true, "asyncio": true,
		"threading": true, "multiprocessing": true, "ctypes": true, "importlib": true,
	}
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
	codeLines, imports, unknownStars := stripPythonStringsAndCollectImports(lines)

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

	skipBlockers := shouldSkipBlockerScan(f)
	if len(blocks) == 0 {
		sym := SymbolAssessment{
			Name: "<module>", Kind: "module",
			StartLine: 1, EndLine: len(lines), Lines: len(lines),
		}
		if !skipBlockers {
			scanPythonLineRange(lines, codeLines, 1, len(lines), 0, false, imports, &sym.BlockerSpans)
			if len(unknownStars) > 0 {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag:       "unknown_external_dep",
					StartLine: 1, EndLine: len(lines), Phase: PhaseUnknown, Unknown: true,
					Detail: "unresolvable Python wildcard import: " + strings.Join(unknownStars, ", "),
				})
			}
		}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = []SymbolAssessment{sym}
		finalizeFileFromSymbols(&fa)
		return fa
	}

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
			if len(unknownStars) > 0 {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag:       "unknown_external_dep",
					StartLine: b.startLine, EndLine: b.endLine, Phase: PhaseUnknown, Unknown: true,
					Detail: "unresolvable Python wildcard import: " + strings.Join(unknownStars, ", "),
				})
			}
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

func stripPythonStringsAndCollectImports(lines []string) ([]string, map[string]string, []string) {
	codeLines := make([]string, len(lines))
	imports := make(map[string]string)
	var unknownStars []string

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
		codeLines[i] = out.String()
	}

	// Parse logical import statements across codeLines, supporting comma-separated
	// `import a, b as c`, single-line and multi-line parenthesized `from x import (a, b)`,
	// and backslash line continuations.
	for i := 0; i < len(codeLines); i++ {
		stmt := strings.TrimSpace(codeLines[i])
		if stmt == "" {
			continue
		}
		// Only handle lines starting with `import ` or `from ` (stopping at `;` if multiple stmts).
		if !strings.HasPrefix(stmt, "import ") && !strings.HasPrefix(stmt, "from ") {
			continue
		}
		var joined strings.Builder
		joined.WriteString(stmt)
		parenBalance := strings.Count(stmt, "(") - strings.Count(stmt, ")")
		for (parenBalance > 0 || strings.HasSuffix(strings.TrimRight(joined.String(), " \t"), `\`)) && i+1 < len(codeLines) {
			cur := strings.TrimRight(joined.String(), " \t")
			if strings.HasSuffix(cur, `\`) {
				joined.Reset()
				joined.WriteString(strings.TrimSuffix(cur, `\`))
				joined.WriteByte(' ')
			} else {
				joined.WriteByte(' ')
			}
			i++
			next := strings.TrimSpace(codeLines[i])
			joined.WriteString(next)
			parenBalance += strings.Count(next, "(") - strings.Count(next, ")")
		}
		fullStmt := joined.String()
		if semi := strings.IndexByte(fullStmt, ';'); semi >= 0 {
			fullStmt = strings.TrimSpace(fullStmt[:semi])
		}

		if m := pyImportStmtRe.FindStringSubmatch(fullStmt); m != nil {
			for _, part := range strings.Split(m[1], ",") {
				fields := strings.Fields(strings.TrimSpace(part))
				if len(fields) == 3 && fields[1] == "as" && pyModPathRe.MatchString(fields[0]) && pyIdentRe.MatchString(fields[2]) {
					imports[fields[2]] = fields[0]
				} else if len(fields) == 1 && pyModPathRe.MatchString(fields[0]) {
					alias := strings.Split(fields[0], ".")[0]
					imports[alias] = fields[0]
				}
			}
		} else if m := pyFromImportRe.FindStringSubmatch(fullStmt); m != nil {
			mod := m[1]
			rhs := strings.TrimSpace(m[2])
			if strings.HasPrefix(rhs, "(") {
				rhs = strings.TrimPrefix(rhs, "(")
				if idx := strings.LastIndexByte(rhs, ')'); idx >= 0 {
					rhs = rhs[:idx]
				}
			}
			for _, part := range strings.Split(rhs, ",") {
				p := strings.TrimSpace(part)
				if p == "" {
					continue
				}
				fields := strings.Fields(p)
				if len(fields) == 3 && fields[1] == "as" && pyIdentRe.MatchString(fields[0]) && pyIdentRe.MatchString(fields[2]) {
					imports[fields[2]] = mod + "." + fields[0]
				} else if len(fields) == 1 {
					if fields[0] == "*" {
						root := strings.Split(mod, ".")[0]
						if !pyKnownPureRoots[root] {
							unknownStars = append(unknownStars, mod)
						}
					} else if pyIdentRe.MatchString(fields[0]) {
						imports[fields[0]] = mod + "." + fields[0]
					}
				}
			}
		}
	}
	return codeLines, imports, unknownStars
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
			strings.Contains(c, "Counter(") || strings.Contains(c, "heapq.") || strings.Contains(c, ".setdefault(") ||
			hasImportedCall(c, imports, "collections", "itertools", "functools") ||
			hasIdentAttr(c, "collections") || hasIdentAttr(c, "itertools") || hasIdentAttr(c, "functools") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_runtime_collections",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "runtime dict/set/heap/collections/itertools/functools requires P1 collections",
			})
		}
		if hasImportedCall(c, imports, "json") || hasIdentAttr(c, "json") {
			*out = append(*out, BlockerSpan{
				Tag:       "p1_json_codec",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "Python json codec requires P1 typed JSON",
			})
		}
		if hasImportedCall(c, imports, "decimal") || hasIdentAttr(c, "decimal") {
			*out = append(*out, BlockerSpan{
				Tag:       "p1_fixed_point",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "Python decimal requires P1 fixed-point profile",
			})
		}
		if pyFloatLitRe.MatchString(c) || strings.Contains(c, "float(") || hasIdentAttr(c, "math") || hasImportedCall(c, imports, "math") {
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

		// Regex (both `re.<fn>` and `from re import ...` / aliased `import re as rx`)
		if hasIdentAttr(c, "re") || hasImportedCall(c, imports, "re") {
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_regex",
				StartLine: ln, EndLine: ln, Phase: PhaseP1,
				Detail: "regex requires P1 bounded pattern matching",
			})
		}

		if pyVarArgsRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_variadic", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "Python *args/**kwargs variadic parameters",
			})
		}
		if pyYieldRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_generator", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "Python generator yield is not modeled in Fari 5 app profile",
			})
		}
		if pyTryExceptRe.MatchString(c) {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_exceptions", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "Python try/except exception handling requires Result conversion",
			})
		}
		if pyWithStmtRe.MatchString(c) && !strings.Contains(c, "open(") {
			*out = append(*out, BlockerSpan{
				Tag: "app_unsupported_context_mgr", StartLine: ln, EndLine: ln,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "Python with-statement context manager",
			})
		}
		if hasUnknownPythonImportCall(c, imports) {
			*out = append(*out, BlockerSpan{
				Tag: "unknown_external_dep", StartLine: ln, EndLine: ln,
				Phase: PhaseUnknown, Unknown: true,
				Detail: "unassessed Python external/stdlib dependency call",
			})
		}

		// Native Host Responsibilities
		if containsAny(c, "open(", "shutil.", "glob.", "os.path.", "os.makedirs", "os.remove", "os.unlink", "os.listdir", "Path(") ||
			hasImportedCall(c, imports, "shutil", "glob", "pathlib", "os.path") {
			*out = append(*out, BlockerSpan{
				Tag: "host_fs_io", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python filesystem/path IO",
			})
		}
		if containsAny(c, "subprocess.", "os.system(", "os.popen(", "os.environ", "os.getenv(", "sys.exit(") ||
			hasImportedCall(c, imports, "subprocess", "argparse", "click", "sys") ||
			(hasImportedCall(c, imports, "os") && !containsAny(c, "os.path.", "os.makedirs", "os.remove", "os.unlink", "os.listdir")) {
			*out = append(*out, BlockerSpan{
				Tag: "host_process_exec", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python subprocess/CLI/env/os/sys host call",
			})
		}
		if containsAny(c, "requests.", "urllib.", "httpx.", "aiohttp.", "socket.", "http.server", "FastAPI(", "Flask(") ||
			hasImportedCall(c, imports, "requests", "urllib", "httpx", "aiohttp", "socket", "http", "fastapi", "flask") {
			*out = append(*out, BlockerSpan{
				Tag: "host_net_http", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python network/HTTP client or server",
			})
		}
		if containsAny(c, "sqlite3.", "psycopg", "sqlalchemy") ||
			hasImportedCall(c, imports, "sqlite3", "psycopg", "psycopg2", "sqlalchemy") {
			*out = append(*out, BlockerSpan{
				Tag: "host_db_sql", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python SQL database driver",
			})
		}
		isLiveClockOrRNG := containsAny(c, "time.time(", "time.monotonic(", "time.sleep(", "time.perf_counter(", "time.process_time(",
			"datetime.now(", "datetime.utcnow(", "random.") ||
			hasImportedCall(c, imports, "random") ||
			hasImportedSubCall(c, imports, "time.time", "time.monotonic", "time.sleep", "time.perf_counter", "time.process_time")
		if isLiveClockOrRNG {
			*out = append(*out, BlockerSpan{
				Tag: "host_clock_rng", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python live clock/sleep/RNG",
			})
		} else if hasImportedCall(c, imports, "datetime", "time") || hasIdentAttr(c, "datetime") || hasIdentAttr(c, "time") {
			*out = append(*out, BlockerSpan{
				Tag: "p1_time_units", StartLine: ln, EndLine: ln,
				Phase: PhaseP1, NativeHost: false,
				Detail: "Python datetime/time duration units require P1 time units",
			})
		}
		if hasImportedCall(c, imports, "logging") || hasIdentAttr(c, "logging") {
			*out = append(*out, BlockerSpan{
				Tag: "host_logging", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python host logging",
			})
		}
		if hasImportedCall(c, imports, "asyncio", "threading", "multiprocessing") ||
			hasIdentAttr(c, "asyncio") || hasIdentAttr(c, "threading") || hasIdentAttr(c, "multiprocessing") {
			*out = append(*out, BlockerSpan{
				Tag: "host_mutex_unsafe", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python asyncio/threading/multiprocessing host runtime",
			})
		}
		if containsAny(c, "eval(", "exec(", "getattr(", "setattr(", "__import__(") ||
			hasImportedCall(c, imports, "ctypes", "importlib") ||
			hasIdentAttr(c, "ctypes") || hasIdentAttr(c, "importlib") {
			*out = append(*out, BlockerSpan{
				Tag: "host_reflection_dynamic", StartLine: ln, EndLine: ln,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "Python dynamic eval/reflection/ctypes/importlib",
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

func isIdentChar(b byte) bool {
	ok, err := assessw5.TryIsIdentChar(b)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryIsIdentChar: %v", err))
	}
	return ok
}

func hasIdentAttr(line, ident string) bool {
	return hasIdentSuffix(line, ident, '.')
}

func hasIdentCallOrAttr(line, ident string) bool {
	return hasIdentSuffix(line, ident, '.') || hasIdentSuffix(line, ident, '(')
}

func hasIdentSuffix(line, ident string, suffix byte) bool {
	if ident == "" {
		return false
	}
	if len(line) <= 4096 && len(ident) <= 256 && utf8.ValidString(line) && utf8.ValidString(ident) {
		ok, err := assessw5.TryHasIdentSuffix(line, ident, suffix)
		if err != nil {
			panic(fmt.Sprintf("assessw5.TryHasIdentSuffix: %v", err))
		}
		return ok
	}
	needle := ident + string(suffix)
	for off := 0; ; {
		idx := strings.Index(line[off:], needle)
		if idx < 0 {
			return false
		}
		pos := off + idx
		if pos == 0 || !isIdentChar(line[pos-1]) {
			return true
		}
		off = pos + 1
	}
}

func hasImportedCall(line string, imports map[string]string, roots ...string) bool {
	for alias, mod := range imports {
		for _, r := range roots {
			if mod == r || strings.HasPrefix(mod, r+".") {
				if hasIdentCallOrAttr(line, alias) {
					return true
				}
			}
		}
	}
	return false
}

func hasImportedSubCall(line string, imports map[string]string, targets ...string) bool {
	for alias, mod := range imports {
		for _, tgt := range targets {
			if mod == tgt && hasIdentCallOrAttr(line, alias) {
				return true
			}
		}
	}
	return false
}

func hasUnknownPythonImportCall(line string, imports map[string]string) bool {
	for alias, mod := range imports {
		root := strings.Split(mod, ".")[0]
		if pyKnownPureRoots[root] || pyKnownHostRoots[root] {
			continue
		}
		if hasIdentCallOrAttr(line, alias) {
			return true
		}
	}
	return false
}
