package assess

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"sort"
	"strings"
)

func analyzeGoFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	skipBlockers := shouldSkipBlockerScan(f)
	fset := token.NewFileSet()
	mode := parser.ParseComments
	if skipBlockers {
		mode = 0
	}
	astFile, err := parser.ParseFile(fset, f.relPath, f.data, mode)
	if err != nil {
		if list, ok := err.(scanner.ErrorList); ok {
			for _, e := range list {
				fa.ParseErrors = append(fa.ParseErrors, e.Error())
			}
		} else {
			fa.ParseErrors = append(fa.ParseErrors, err.Error())
		}
	}
	if astFile == nil || len(fa.ParseErrors) > 0 {
		end := f.lineCount
		if end < 1 {
			end = 1
		}
		sym := SymbolAssessment{
			Name:      "<file>",
			Kind:      "module",
			StartLine: 1,
			EndLine:   end,
			Lines:     end,
		}
		sym.BlockerSpans = []BlockerSpan{{
			Tag:       "parse_error",
			StartLine: 1,
			EndLine:   end,
			Phase:     PhaseUnknown,
			Unknown:   true,
			Detail:    strings.Join(fa.ParseErrors, "; "),
		}}
		finalizeSymbol(&sym, f.category, f.hasMixed)
		fa.Symbols = []SymbolAssessment{sym}
		finalizeFileFromSymbols(&fa)
		return fa
	}

	if skipBlockers {
		for _, decl := range astFile.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				start, end := nodeLineSpan(fset, d, f.lineCount)
				kind := "func"
				if d.Recv != nil {
					kind = "method"
				}
				sym := SymbolAssessment{
					Name:      formatGoFuncName(d),
					Kind:      kind,
					StartLine: start,
					EndLine:   end,
					Lines:     end - start + 1,
				}
				finalizeSymbol(&sym, f.category, f.hasMixed)
				fa.Symbols = append(fa.Symbols, sym)
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				kind := strings.ToLower(d.Tok.String())
				for _, sp := range d.Specs {
					start, end := nodeLineSpan(fset, sp, f.lineCount)
					name := kind
					symKind := kind
					if ts, ok := sp.(*ast.TypeSpec); ok {
						name = ts.Name.Name
						symKind = "type"
					} else if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
						name = vs.Names[0].Name
					}
					sym := SymbolAssessment{
						Name:      name,
						Kind:      symKind,
						StartLine: start,
						EndLine:   end,
						Lines:     end - start + 1,
					}
					finalizeSymbol(&sym, f.category, f.hasMixed)
					fa.Symbols = append(fa.Symbols, sym)
				}
			}
		}
		sort.Slice(fa.Symbols, func(i, j int) bool {
			if fa.Symbols[i].StartLine != fa.Symbols[j].StartLine {
				return fa.Symbols[i].StartLine < fa.Symbols[j].StartLine
			}
			return fa.Symbols[i].Name < fa.Symbols[j].Name
		})
		finalizeFileFromSymbols(&fa)
		return fa
	}

	imports, unknownImports := collectGoImports(astFile)

	// Collect all top-level func names for intra-file recursion / SCC analysis.
	funcNames := make(map[string]bool)
	for _, decl := range astFile.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name != nil {
			funcNames[fn.Name.Name] = true
		}
	}

	callGraph := make(map[string]map[string]bool)
	type funcEntry struct {
		decl *ast.FuncDecl
		name string
	}
	var funcs []funcEntry
	for _, decl := range astFile.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			name := formatGoFuncName(fn)
			funcs = append(funcs, funcEntry{decl: fn, name: name})
			if fn.Recv == nil && fn.Name != nil && fn.Body != nil {
				callees := make(map[string]bool)
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if ce, ok := n.(*ast.CallExpr); ok {
						if id, ok := ce.Fun.(*ast.Ident); ok && funcNames[id.Name] {
							callees[id.Name] = true
						}
					}
					return true
				})
				callGraph[fn.Name.Name] = callees
			}
		}
	}

	mutualRecFuncs := findMutualRecursion(callGraph)

	unknownImportDetail := ""
	if len(unknownImports) > 0 {
		unknownImportDetail = "unresolvable Go import (dot import or non-derivable package name): " + strings.Join(unknownImports, ", ")
	}

	for _, decl := range astFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			sym := analyzeGoFuncDecl(fset, d, imports, mutualRecFuncs, f.lineCount)
			if unknownImportDetail != "" {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag:       "unknown_external_dep",
					StartLine: sym.StartLine,
					EndLine:   sym.EndLine,
					Phase:     PhaseUnknown,
					Unknown:   true,
					Detail:    unknownImportDetail,
				})
			}
			finalizeSymbol(&sym, f.category, f.hasMixed)
			fa.Symbols = append(fa.Symbols, sym)
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			syms := analyzeGoGenDecl(fset, d, imports, f.lineCount)
			for i := range syms {
				if unknownImportDetail != "" {
					syms[i].BlockerSpans = append(syms[i].BlockerSpans, BlockerSpan{
						Tag:       "unknown_external_dep",
						StartLine: syms[i].StartLine,
						EndLine:   syms[i].EndLine,
						Phase:     PhaseUnknown,
						Unknown:   true,
						Detail:    unknownImportDetail,
					})
				}
				finalizeSymbol(&syms[i], f.category, f.hasMixed)
				fa.Symbols = append(fa.Symbols, syms[i])
			}
		}
	}

	sort.Slice(fa.Symbols, func(i, j int) bool {
		if fa.Symbols[i].StartLine != fa.Symbols[j].StartLine {
			return fa.Symbols[i].StartLine < fa.Symbols[j].StartLine
		}
		return fa.Symbols[i].Name < fa.Symbols[j].Name
	})

	finalizeFileFromSymbols(&fa)
	return fa
}

func collectGoImports(file *ast.File) (map[string]string, []string) {
	imports := make(map[string]string, len(file.Imports))
	var unknown []string
	seenUnknown := make(map[string]bool)
	addUnknown := func(p string) {
		if p != "" && !seenUnknown[p] {
			seenUnknown[p] = true
			unknown = append(unknown, p)
		}
	}
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		pkgPath := strings.Trim(imp.Path.Value, `"`)
		if imp.Name != nil {
			alias := imp.Name.Name
			if alias == "_" {
				continue
			}
			if alias == "." {
				addUnknown(pkgPath)
				continue
			}
			if alias != "" {
				imports[alias] = pkgPath
			}
			continue
		}
		derived, ok := deriveGoImportName(pkgPath)
		if !ok {
			addUnknown(pkgPath)
			continue
		}
		if prev, exists := imports[derived]; exists && prev != pkgPath {
			addUnknown(prev)
			addUnknown(pkgPath)
			continue
		}
		imports[derived] = pkgPath
	}
	sort.Strings(unknown)
	return imports, unknown
}

// deriveGoImportName infers the default local package identifier for an
// unaliased Go import path by stripping trailing `/vN` major-version segments,
// trailing `.vN` suffixes (e.g. `gopkg.in/yaml.v3`), and leading `go-`
// prefixes. If the resulting base is not a valid non-blank Go identifier, it
// returns ("", false) so the caller marks the file's symbols unknown.
func deriveGoImportName(pkgPath string) (string, bool) {
	if pkgPath == "" {
		return "", false
	}
	parts := strings.Split(pkgPath, "/")
	if len(parts) > 1 && isMajorVersionSegment(parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	base := parts[len(parts)-1]
	if idx := strings.LastIndex(base, ".v"); idx > 0 && isAllDigits(base[idx+2:]) {
		base = base[:idx]
	}
	base = strings.TrimPrefix(base, "go-")
	if base == "" || base == "_" || !token.IsIdentifier(base) {
		return "", false
	}
	return base, true
}

func isMajorVersionSegment(seg string) bool {
	return len(seg) >= 2 && seg[0] == 'v' && isAllDigits(seg[1:])
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func formatGoFuncName(fn *ast.FuncDecl) string {
	if fn.Name == nil {
		return "<anon>"
	}
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := exprString(fn.Recv.List[0].Type)
	if recv == "" {
		return fn.Name.Name
	}
	return "(" + recv + ")." + fn.Name.Name
}

func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return "*" + exprString(x.X)
	case *ast.IndexExpr:
		return exprString(x.X)
	case *ast.IndexListExpr:
		return exprString(x.X)
	case *ast.SelectorExpr:
		return exprString(x.X) + "." + x.Sel.Name
	default:
		return ""
	}
}

func findMutualRecursion(graph map[string]map[string]bool) map[string]bool {
	mutual := make(map[string]bool)
	// Tarjan's strongly connected components.
	index := 0
	indices := make(map[string]int)
	lowlink := make(map[string]int)
	onStack := make(map[string]bool)
	var stack []string

	var nodes []string
	for k := range graph {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = index
		lowlink[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		var neighbors []string
		for w := range graph[v] {
			neighbors = append(neighbors, w)
		}
		sort.Strings(neighbors)
		for _, w := range neighbors {
			if _, ok := indices[w]; !ok {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			if len(scc) > 1 {
				for _, n := range scc {
					mutual[n] = true
				}
			}
		}
	}

	for _, n := range nodes {
		if _, ok := indices[n]; !ok {
			strongConnect(n)
		}
	}
	return mutual
}

func analyzeGoFuncDecl(
	fset *token.FileSet,
	fn *ast.FuncDecl,
	imports map[string]string,
	mutualRec map[string]bool,
	maxLines int,
) SymbolAssessment {
	start, end := nodeLineSpan(fset, fn, maxLines)
	kind := "func"
	if fn.Recv != nil {
		kind = "method"
	}
	sym := SymbolAssessment{
		Name:      formatGoFuncName(fn),
		Kind:      kind,
		StartLine: start,
		EndLine:   end,
		Lines:     end - start + 1,
	}

	if fn.Recv == nil && fn.Name != nil && fn.Name.Name == "init" {
		sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
			Tag:        "host_init_lifecycle",
			StartLine:  start,
			EndLine:    end,
			Phase:      PhaseNativeHost,
			NativeHost: true,
			Detail:     "package init() lifecycle is host-side",
		})
	}
	if fn.Recv == nil && fn.Name != nil && mutualRec[fn.Name.Name] {
		sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
			Tag:        "f5_0_mutual_recursion",
			StartLine:  start,
			EndLine:    end,
			Phase:      PhaseP6,
			NativeHost: false,
			Detail:     "mutual recursion (F4-RECUR) requires P6 worklist/bounded recursion",
		})
	}

	if fn.Recv != nil {
		for _, fld := range fn.Recv.List {
			inspectGoTypeExpr(fset, fld.Type, imports, maxLines, nil, &sym.BlockerSpans)
		}
	}
	if fn.Type != nil {
		if fn.Type.TypeParams != nil && fn.Type.TypeParams.NumFields() > 0 {
			sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
				Tag:          "app_unsupported_go_generics",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "Go generic type parameters are not modeled by Fari 5 app profile",
			})
		}
		var exemptHTTPReq *ast.StarExpr
		if isHTTPRouteFuncType(fn.Type, imports) {
			exemptHTTPReq = findHTTPRequestStarExpr(fn.Type, imports)
		}
		inspectGoTypeExpr(fset, fn.Type, imports, maxLines, exemptHTTPReq, &sym.BlockerSpans)
	}
	if fn.Body != nil {
		inspectGoStmtOrExpr(fset, fn.Body, imports, fn.Recv == nil, fnName(fn), maxLines, &sym.BlockerSpans)
	}
	return sym
}

func fnName(fn *ast.FuncDecl) string {
	if fn.Name != nil {
		return fn.Name.Name
	}
	return ""
}

func analyzeGoGenDecl(
	fset *token.FileSet,
	gd *ast.GenDecl,
	imports map[string]string,
	maxLines int,
) []SymbolAssessment {
	var out []SymbolAssessment
	kind := strings.ToLower(gd.Tok.String())
	for _, spec := range gd.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			start, end := nodeLineSpan(fset, s, maxLines)
			sym := SymbolAssessment{
				Name:      s.Name.Name,
				Kind:      "type",
				StartLine: start,
				EndLine:   end,
				Lines:     end - start + 1,
			}
			if s.TypeParams != nil && s.TypeParams.NumFields() > 0 {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag:          "app_unsupported_go_generics",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "Go generic type parameters are not modeled by Fari 5 app profile",
				})
			}
			inspectGoTypeExpr(fset, s.Type, imports, maxLines, nil, &sym.BlockerSpans)
			out = append(out, sym)
		case *ast.ValueSpec:
			start, end := nodeLineSpan(fset, s, maxLines)
			names := make([]string, 0, len(s.Names))
			for _, id := range s.Names {
				names = append(names, id.Name)
			}
			name := strings.Join(names, ",")
			if name == "" {
				name = kind
			}
			sym := SymbolAssessment{
				Name:      name,
				Kind:      kind,
				StartLine: start,
				EndLine:   end,
				Lines:     end - start + 1,
			}
			if gd.Tok == token.VAR && name != "_" {
				sym.BlockerSpans = append(sym.BlockerSpans, BlockerSpan{
					Tag:          "app_mutable_global_var",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "package-level mutable var is unsupported in pure/app profile",
				})
			}
			if s.Type != nil {
				inspectGoTypeExpr(fset, s.Type, imports, maxLines, nil, &sym.BlockerSpans)
			}
			for _, val := range s.Values {
				inspectGoStmtOrExpr(fset, val, imports, false, "", maxLines, &sym.BlockerSpans)
			}
			out = append(out, sym)
		}
	}
	return out
}

func isHTTPSelector(expr ast.Expr, imports map[string]string, sel string) bool {
	if se, ok := expr.(*ast.SelectorExpr); ok {
		if id, ok := se.X.(*ast.Ident); ok {
			return imports[id.Name] == "net/http" && se.Sel.Name == sel
		}
	}
	return false
}

func isHTTPRouteFuncType(ft *ast.FuncType, imports map[string]string) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	hasWriter := false
	hasRequest := false
	for _, fld := range ft.Params.List {
		if isHTTPSelector(fld.Type, imports, "ResponseWriter") {
			hasWriter = true
		}
		if st, ok := fld.Type.(*ast.StarExpr); ok && isHTTPSelector(st.X, imports, "Request") {
			hasRequest = true
		}
	}
	return hasWriter && hasRequest
}

func findHTTPRequestStarExpr(ft *ast.FuncType, imports map[string]string) *ast.StarExpr {
	if ft == nil || ft.Params == nil {
		return nil
	}
	for _, fld := range ft.Params.List {
		if st, ok := fld.Type.(*ast.StarExpr); ok && isHTTPSelector(st.X, imports, "Request") {
			return st
		}
	}
	return nil
}

func inspectGoTypeExpr(fset *token.FileSet, expr ast.Expr, imports map[string]string, maxLines int, exemptHTTPReq *ast.StarExpr, out *[]BlockerSpan) {
	if expr == nil {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		start, end := nodeLineSpan(fset, n, maxLines)
		switch x := n.(type) {
		case *ast.ArrayType:
			inspectGoTypeExpr(fset, x.Elt, imports, maxLines, exemptHTTPReq, out)
			return false
		case *ast.IndexExpr, *ast.IndexListExpr:
			*out = append(*out, BlockerSpan{
				Tag:          "app_unsupported_go_generics",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "Go generic type instantiation is not modeled by Fari 5 app profile",
			})
		case *ast.MapType:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_runtime_collections",
				StartLine: start, EndLine: end, Phase: PhaseP1,
				Detail: "Go map type requires P1 deterministic Index/Set",
			})
		case *ast.ChanType:
			*out = append(*out, BlockerSpan{
				Tag:       "p3_concurrency_actor",
				StartLine: start, EndLine: end, Phase: PhaseP3,
				Detail: "channel type requires P3 actor mailbox/stream",
			})
		case *ast.StarExpr:
			if exemptHTTPReq != nil && x == exemptHTTPReq {
				return true
			}
			*out = append(*out, BlockerSpan{
				Tag:          "f5_0_pointers",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "arbitrary Go pointer type requires arena/value redesign",
			})
		case *ast.Ellipsis:
			*out = append(*out, BlockerSpan{
				Tag:          "app_unsupported_variadic",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "variadic parameter is not modeled in Fari 5 app profile",
			})
		case *ast.InterfaceType:
			if x.Methods != nil && len(x.Methods.List) > 0 {
				*out = append(*out, BlockerSpan{
					Tag:          "f5_0_dynamic_interface",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "interface with methods requires closed type/effect redesign",
				})
			} else {
				*out = append(*out, BlockerSpan{
					Tag:          "f5_0_dynamic_interface",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "untyped any/interface{} requires closed Fari type",
				})
			}
		case *ast.FuncType:
			// Only flag nested func-typed values inside fields/params/results,
			// not the outer FuncDecl.Type itself (handled by caller comparing node).
			if x != expr {
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_closures",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "higher-order function type requires P1 bounded closure",
				})
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				if pkgPath, ok := imports[id.Name]; ok {
					if b, matched := classifyGoImportSelector(pkgPath, x.Sel.Name, start, end); matched {
						*out = append(*out, b)
					}
				}
			}
		case *ast.Ident:
			switch x.Name {
			case "any":
				*out = append(*out, BlockerSpan{
					Tag:          "f5_0_dynamic_interface",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "untyped any requires closed Fari type",
				})
			case "float32", "float64", "complex64", "complex128":
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_floats",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "floating-point type requires P1 float/fixed-point profile",
				})
			case "int", "int8", "int16", "int32", "int64":
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_raw_arith",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "signed integer type requires P1 signed width support",
				})
			}
		}
		return true
	})
}

func isGoTypeConversionFun(fun ast.Expr) bool {
	for {
		p, ok := fun.(*ast.ParenExpr)
		if !ok {
			break
		}
		fun = p.X
	}
	switch fun.(type) {
	case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.InterfaceType,
		*ast.StructType, *ast.FuncType, *ast.StarExpr:
		return true
	default:
		return false
	}
}

func inspectGoStmtOrExpr(
	fset *token.FileSet,
	root ast.Node,
	imports map[string]string,
	allowSelfRecCheck bool,
	selfFunc string,
	maxLines int,
	out *[]BlockerSpan,
) {
	if root == nil {
		return
	}
	cancelVars := collectContextCancelVars(root, imports)
	inspectGoStmtOrExprWithCancel(fset, root, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
}

func inspectGoStmtOrExprWithCancel(
	fset *token.FileSet,
	root ast.Node,
	imports map[string]string,
	allowSelfRecCheck bool,
	selfFunc string,
	maxLines int,
	cancelVars map[string]bool,
	out *[]BlockerSpan,
) {
	if root == nil {
		return
	}
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		start, end := nodeLineSpan(fset, n, maxLines)
		switch x := n.(type) {
		case *ast.ValueSpec:
			if x.Type != nil {
				inspectGoTypeExpr(fset, x.Type, imports, maxLines, nil, out)
			}
			for _, val := range x.Values {
				inspectGoStmtOrExprWithCancel(fset, val, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
			}
			return false
		case *ast.TypeSpec:
			if x.TypeParams != nil && x.TypeParams.NumFields() > 0 {
				*out = append(*out, BlockerSpan{
					Tag:          "app_unsupported_go_generics",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "Go generic type parameters are not modeled by Fari 5 app profile",
				})
			}
			inspectGoTypeExpr(fset, x.Type, imports, maxLines, nil, out)
			return false
		case *ast.CompositeLit:
			if x.Type != nil {
				inspectGoTypeExpr(fset, x.Type, imports, maxLines, nil, out)
			}
			for _, elt := range x.Elts {
				inspectGoStmtOrExprWithCancel(fset, elt, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
			}
			return false
		case *ast.ForStmt:
			if x.Cond == nil && x.Post == nil && !hasLoopExit(x.Body) {
				*out = append(*out, BlockerSpan{
					Tag:        "host_event_loop",
					StartLine:  start,
					EndLine:    end,
					Phase:      PhaseNativeHost,
					NativeHost: true,
					Detail:     "unbounded infinite loop without break/return",
				})
			} else {
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_loops",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "for loop requires P1 bounded repeat/fold",
				})
			}
		case *ast.RangeStmt:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_loops",
				StartLine: start, EndLine: end, Phase: PhaseP1,
				Detail: "range loop requires P1 bounded collection iteration",
			})
		case *ast.FuncLit:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_closures",
				StartLine: start, EndLine: end, Phase: PhaseP1,
				Detail: "function literal requires P1 bounded closure",
			})
			if x.Type != nil {
				inspectGoTypeExpr(fset, x.Type, imports, maxLines, nil, out)
			}
			if x.Body != nil {
				innerCancels := collectContextCancelVars(x.Body, imports)
				inspectGoStmtOrExprWithCancel(fset, x.Body, imports, allowSelfRecCheck, selfFunc, maxLines, innerCancels, out)
			}
			return false
		case *ast.GoStmt:
			*out = append(*out, BlockerSpan{
				Tag:       "p3_concurrency_actor",
				StartLine: start, EndLine: end, Phase: PhaseP3,
				Detail: "goroutine spawn requires P3 supervised actor spawn",
			})
		case *ast.SelectStmt:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_actor_select",
				StartLine: start, EndLine: end, Phase: PhaseP3,
				Detail: "channel select requires P3 select/race orchestration",
			})
		case *ast.SendStmt:
			*out = append(*out, BlockerSpan{
				Tag:       "p3_concurrency_actor",
				StartLine: start, EndLine: end, Phase: PhaseP3,
				Detail: "channel send requires P3 actor message passing",
			})
		case *ast.MapType:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_runtime_collections",
				StartLine: start, EndLine: end, Phase: PhaseP1,
				Detail: "runtime Go map requires P1 deterministic Index/Set",
			})
		case *ast.ChanType:
			*out = append(*out, BlockerSpan{
				Tag:       "p3_concurrency_actor",
				StartLine: start, EndLine: end, Phase: PhaseP3,
				Detail: "channel type requires P3 actor mailbox/stream",
			})
		case *ast.InterfaceType:
			*out = append(*out, BlockerSpan{
				Tag:          "f5_0_dynamic_interface",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "interface type requires closed Fari type redesign",
			})
		case *ast.BinaryExpr:
			switch x.Op {
			case token.ADD, token.SUB, token.MUL, token.REM:
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_raw_arith",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "raw arithmetic operator " + x.Op.String() + " requires P1 checked/raw ops",
				})
			}
		case *ast.IncDecStmt:
			*out = append(*out, BlockerSpan{
				Tag:       "f5_0_raw_arith",
				StartLine: start, EndLine: end, Phase: PhaseP1,
				Detail: "increment/decrement operator requires P1 arithmetic",
			})
		case *ast.AssignStmt:
			switch x.Tok {
			case token.ADD_ASSIGN, token.SUB_ASSIGN, token.MUL_ASSIGN, token.REM_ASSIGN:
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_raw_arith",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "compound arithmetic assignment " + x.Tok.String(),
				})
			}
		case *ast.DeferStmt:
			isCancelDefer := false
			if x.Call != nil {
				if id, ok := x.Call.Fun.(*ast.Ident); ok && cancelVars[id.Name] {
					isCancelDefer = true
				}
			}
			if !isCancelDefer {
				*out = append(*out, BlockerSpan{
					Tag:          "app_unsupported_defer",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "defer statement requires structured scope conversion",
				})
			}
		case *ast.UnaryExpr:
			switch x.Op {
			case token.SUB:
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_raw_arith",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "unary minus / signed arithmetic",
				})
			case token.ARROW:
				*out = append(*out, BlockerSpan{
					Tag:       "p3_concurrency_actor",
					StartLine: start, EndLine: end, Phase: PhaseP3,
					Detail: "channel receive",
				})
			case token.AND:
				*out = append(*out, BlockerSpan{
					Tag:          "f5_0_pointers",
					StartLine:    start,
					EndLine:      end,
					Phase:        PhaseUnsupported,
					BlockedInApp: true,
					Detail:       "pointer address-of requires value/arena redesign",
				})
			}
		case *ast.StarExpr:
			// Avoid misclassifying multiplication (BinaryExpr MUL already handled).
			*out = append(*out, BlockerSpan{
				Tag:          "f5_0_pointers",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "pointer dereference or pointer type",
			})
		case *ast.TypeAssertExpr:
			*out = append(*out, BlockerSpan{
				Tag:          "f5_0_dynamic_interface",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "type assertion requires closed sum/Result redesign",
			})
			inspectGoStmtOrExprWithCancel(fset, x.X, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
			if x.Type != nil {
				inspectGoTypeExpr(fset, x.Type, imports, maxLines, nil, out)
			}
			return false
		case *ast.TypeSwitchStmt:
			*out = append(*out, BlockerSpan{
				Tag:          "f5_0_dynamic_interface",
				StartLine:    start,
				EndLine:      end,
				Phase:        PhaseUnsupported,
				BlockedInApp: true,
				Detail:       "type switch requires closed sum redesign",
			})
		case *ast.BasicLit:
			if x.Kind == token.FLOAT {
				*out = append(*out, BlockerSpan{
					Tag:       "f5_0_floats",
					StartLine: start, EndLine: end, Phase: PhaseP1,
					Detail: "float literal requires P1 float/fixed-point profile",
				})
			}
		case *ast.CallExpr:
			if isGoTypeConversionFun(x.Fun) {
				inspectGoTypeExpr(fset, x.Fun, imports, maxLines, nil, out)
				for _, arg := range x.Args {
					inspectGoStmtOrExprWithCancel(fset, arg, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
				}
				return false
			}
			if allowSelfRecCheck && selfFunc != "" {
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == selfFunc {
					*out = append(*out, BlockerSpan{
						Tag:       "p6_bounded_recursion",
						StartLine: start, EndLine: end, Phase: PhaseP6,
						Detail: "recursive self-call requires depth/arena bound",
					})
				}
			}
			// Catch make/new type args, type conversions, and host panic/recover.
			if id, ok := x.Fun.(*ast.Ident); ok {
				switch id.Name {
				case "make":
					if len(x.Args) > 0 {
						inspectGoTypeExpr(fset, x.Args[0], imports, maxLines, nil, out)
						for _, arg := range x.Args[1:] {
							inspectGoStmtOrExprWithCancel(fset, arg, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
						}
						return false
					}
				case "new":
					*out = append(*out, BlockerSpan{
						Tag:          "f5_0_pointers",
						StartLine:    start,
						EndLine:      end,
						Phase:        PhaseUnsupported,
						BlockedInApp: true,
						Detail:       "new(T) allocates Go pointer requiring arena/value redesign",
					})
					if len(x.Args) > 0 {
						inspectGoTypeExpr(fset, x.Args[0], imports, maxLines, nil, out)
						for _, arg := range x.Args[1:] {
							inspectGoStmtOrExprWithCancel(fset, arg, imports, allowSelfRecCheck, selfFunc, maxLines, cancelVars, out)
						}
						return false
					}
				case "panic", "recover":
					*out = append(*out, BlockerSpan{
						Tag:        "host_panic_recover",
						StartLine:  start,
						EndLine:    end,
						Phase:      PhaseNativeHost,
						NativeHost: true,
						Detail:     "Go panic/recover runtime control",
					})
				case "float32", "float64", "complex64", "complex128":
					*out = append(*out, BlockerSpan{
						Tag:       "f5_0_floats",
						StartLine: start, EndLine: end, Phase: PhaseP1,
						Detail: "float conversion requires P1 float profile",
					})
				case "int", "int8", "int16", "int32", "int64":
					*out = append(*out, BlockerSpan{
						Tag:       "f5_0_raw_arith",
						StartLine: start, EndLine: end, Phase: PhaseP1,
						Detail: "signed integer conversion requires P1 signed width support",
					})
				}
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				if pkgPath, ok := imports[id.Name]; ok {
					if b, matched := classifyGoImportSelector(pkgPath, x.Sel.Name, start, end); matched {
						*out = append(*out, b)
					}
				}
			}
		}
		return true
	})
}

func hasLoopExit(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		switch s := n.(type) {
		case *ast.ReturnStmt:
			found = true
			return false
		case *ast.BranchStmt:
			if s.Tok == token.BREAK {
				found = true
				return false
			}
		case *ast.FuncLit:
			// Do not confuse returns inside nested closures with loop exit.
			return false
		}
		return true
	})
	return found
}

func collectContextCancelVars(root ast.Node, imports map[string]string) map[string]bool {
	vars := make(map[string]bool)
	if root == nil {
		return vars
	}
	ast.Inspect(root, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 || len(as.Lhs) < 2 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		se, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkgIdent, ok := se.X.(*ast.Ident)
		if !ok || imports[pkgIdent.Name] != "context" {
			return true
		}
		switch se.Sel.Name {
		case "WithTimeout", "WithDeadline", "WithCancel", "WithCancelCause":
			if cancelIdent, ok := as.Lhs[len(as.Lhs)-1].(*ast.Ident); ok && cancelIdent.Name != "_" {
				vars[cancelIdent.Name] = true
			}
		}
		return true
	})
	return vars
}

func classifyGoImportSelector(pkgPath, sel string, start, end int) (BlockerSpan, bool) {
	switch pkgPath {
	case "os":
		switch sel {
		case "Getenv", "LookupEnv", "Setenv", "Unsetenv", "Environ", "Exit",
			"Args", "Getpid", "Getppid", "Hostname", "Executable", "Stdin", "Stdout", "Stderr":
			return BlockerSpan{
				Tag: "host_process_exec", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "os." + sel + " process/env responsibility",
			}, true
		default:
			return BlockerSpan{
				Tag: "host_fs_io", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "os." + sel + " filesystem responsibility",
			}, true
		}
	case "io/fs", "io/ioutil":
		return BlockerSpan{
			Tag: "host_fs_io", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "path/filepath":
		switch sel {
		case "Walk", "WalkDir", "Glob", "Abs", "EvalSymlinks":
			return BlockerSpan{
				Tag: "host_fs_io", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "filepath." + sel,
			}, true
		default:
			return BlockerSpan{}, false
		}
	case "path":
		return BlockerSpan{}, false
	case "os/exec", "syscall", "os/signal":
		return BlockerSpan{
			Tag: "host_process_exec", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "net", "net/rpc", "net/smtp", "net/http/httputil":
		return BlockerSpan{
			Tag: "host_net_http", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "net/http":
		switch sel {
		case "ListenAndServe", "ListenAndServeTLS", "Serve", "ServeTLS",
			"Get", "Post", "PostForm", "Head", "NewRequest", "NewRequestWithContext",
			"DefaultClient", "Client", "Server", "Transport", "SetCookie":
			return BlockerSpan{
				Tag: "host_net_http", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "http." + sel + " listener/client responsibility",
			}, true
		default:
			return BlockerSpan{
				Tag: "p4_service_route", StartLine: start, EndLine: end,
				Phase: PhaseP4, NativeHost: false,
				Detail: "http." + sel + " route/handler modeling requires P4",
			}, true
		}
	case "database/sql":
		return BlockerSpan{
			Tag: "host_db_sql", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: "database/sql." + sel,
		}, true
	case "time":
		switch sel {
		case "Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker":
			return BlockerSpan{
				Tag: "host_clock_rng", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "time." + sel + " live wall-clock/timer",
			}, true
		default:
			return BlockerSpan{
				Tag: "p1_time_units", StartLine: start, EndLine: end,
				Phase: PhaseP1, NativeHost: false,
				Detail: "time." + sel + " timestamp/duration units",
			}, true
		}
	case "math/rand", "math/rand/v2":
		return BlockerSpan{
			Tag: "host_clock_rng", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "sync", "sync/atomic":
		return BlockerSpan{
			Tag: "host_mutex_unsafe", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "unsafe", "reflect", "C", "plugin", "runtime":
		return BlockerSpan{
			Tag: "host_mutex_unsafe", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "testing":
		return BlockerSpan{
			Tag: "host_test_harness", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: "testing." + sel,
		}, true
	case "strings":
		switch sel {
		case "Contains", "HasPrefix", "HasSuffix", "Fields":
			return BlockerSpan{}, false
		default:
			return BlockerSpan{
				Tag: "f5_0_string_ops", StartLine: start, EndLine: end,
				Phase: PhaseP1, NativeHost: false,
				Detail: "strings." + sel + " requires P1 string transforms",
			}, true
		}
	case "strconv", "bytes", "unicode":
		return BlockerSpan{
			Tag: "f5_0_string_ops", StartLine: start, EndLine: end,
			Phase: PhaseP1, NativeHost: false,
			Detail: pkgPath + "." + sel,
		}, true
	case "regexp":
		return BlockerSpan{
			Tag: "f5_0_regex", StartLine: start, EndLine: end,
			Phase: PhaseP1, NativeHost: false,
			Detail: "regexp." + sel + " requires P1 bounded pattern matching",
		}, true
	case "math", "math/cmplx":
		return BlockerSpan{
			Tag: "f5_0_floats", StartLine: start, EndLine: end,
			Phase: PhaseP1, NativeHost: false,
			Detail: pkgPath + "." + sel,
		}, true
	case "sort", "slices", "maps", "container/heap", "container/list":
		return BlockerSpan{
			Tag: "f5_0_runtime_collections", StartLine: start, EndLine: end,
			Phase: PhaseP1, NativeHost: false,
			Detail: pkgPath + "." + sel + " requires P1 collection primitives",
		}, true
	case "encoding/json":
		return BlockerSpan{
			Tag: "p1_json_codec", StartLine: start, EndLine: end,
			Phase: PhaseP1, NativeHost: false,
			Detail: pkgPath + "." + sel,
		}, true
	case "flag":
		return BlockerSpan{
			Tag: "p4_codec_cli", StartLine: start, EndLine: end,
			Phase: PhaseP4, NativeHost: false,
			Detail: pkgPath + "." + sel,
		}, true
	case "errors", "cmp", "math/bits", "unicode/utf8":
		return BlockerSpan{}, false
	case "encoding/binary":
		switch sel {
		case "Read", "Write", "ReadVarint", "ReadUvarint":
			return BlockerSpan{
				Tag: "unknown_io_stream", StartLine: start, EndLine: end,
				Phase: PhaseUnknown, Unknown: true,
				Detail: pkgPath + "." + sel + " streaming/interface IO",
			}, true
		default:
			return BlockerSpan{}, false
		}
	case "encoding/hex":
		switch sel {
		case "NewEncoder", "NewDecoder", "Dumper":
			return BlockerSpan{
				Tag: "unknown_io_stream", StartLine: start, EndLine: end,
				Phase: PhaseUnknown, Unknown: true,
				Detail: pkgPath + "." + sel + " streaming/interface IO",
			}, true
		default:
			return BlockerSpan{}, false
		}
	case "fmt":
		switch {
		case strings.HasPrefix(sel, "Print"), strings.HasPrefix(sel, "Fprint"),
			strings.HasPrefix(sel, "Scan"), strings.HasPrefix(sel, "Fscan"):
			return BlockerSpan{
				Tag: "host_fs_io", StartLine: start, EndLine: end,
				Phase: PhaseNativeHost, NativeHost: true,
				Detail: "fmt." + sel + " stdio/writer IO",
			}, true
		case sel == "Sprintf" || sel == "Errorf" || sel == "Sprint" || sel == "Sprintln":
			return BlockerSpan{
				Tag: "app_unsupported_variadic", StartLine: start, EndLine: end,
				Phase: PhaseUnsupported, BlockedInApp: true,
				Detail: "fmt." + sel + " variadic any formatting",
			}, true
		default:
			return BlockerSpan{
				Tag: "unknown_external_dep", StartLine: start, EndLine: end,
				Phase: PhaseUnknown, Unknown: true,
				Detail: "fmt." + sel + " unmodeled formatting/IO",
			}, true
		}
	case "log", "log/slog":
		return BlockerSpan{
			Tag: "host_logging", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	case "io", "bufio":
		return BlockerSpan{
			Tag: "unknown_io_stream", StartLine: start, EndLine: end,
			Phase: PhaseUnknown, Unknown: true,
			Detail: pkgPath + "." + sel + " streaming/interface IO",
		}, true
	case "context":
		switch sel {
		case "WithTimeout", "WithDeadline", "WithCancel", "WithCancelCause":
			return BlockerSpan{
				Tag: "f5_0_effects_async", StartLine: start, EndLine: end,
				Phase: PhaseP2, NativeHost: false,
				Detail: "context." + sel + " cancellation/deadline requires P2/P3",
			}, true
		case "Context", "Background", "TODO":
			return BlockerSpan{}, false
		default:
			return BlockerSpan{
				Tag: "unknown_external_dep", StartLine: start, EndLine: end,
				Phase: PhaseUnknown, Unknown: true,
				Detail: "context." + sel + " dynamic context value/baggage",
			}, true
		}
	}

	if strings.HasPrefix(pkgPath, "crypto/") || pkgPath == "crypto" {
		return BlockerSpan{
			Tag: "host_crypto", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	}
	if strings.Contains(pkgPath, "sqlite") || strings.Contains(pkgPath, "postgres") ||
		strings.Contains(pkgPath, "pgx") || strings.Contains(pkgPath, "mysql") {
		return BlockerSpan{
			Tag: "host_db_sql", StartLine: start, EndLine: end,
			Phase: PhaseNativeHost, NativeHost: true,
			Detail: pkgPath + "." + sel,
		}, true
	}
	return BlockerSpan{
		Tag: "unknown_external_dep", StartLine: start, EndLine: end,
		Phase: PhaseUnknown, Unknown: true,
		Detail: pkgPath + "." + sel + " unassessed external/stdlib dependency",
	}, true
}

func nodeLineSpan(fset *token.FileSet, n ast.Node, maxLines int) (int, int) {
	if n == nil || !n.Pos().IsValid() {
		return 1, 1
	}
	start := fset.Position(n.Pos()).Line
	end := start
	if n.End().IsValid() {
		end = fset.Position(n.End()).Line
	}
	if start < 1 {
		start = 1
	}
	if end < start {
		end = start
	}
	if maxLines > 0 && end > maxLines {
		end = maxLines
		if start > end {
			start = end
		}
	}
	return start, end
}
