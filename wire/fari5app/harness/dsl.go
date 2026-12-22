package harness

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// GivenBinding records a parsed `given` input or initial state binding with its source Span.
type GivenBinding struct {
	Name string   `json:"name"`
	Type *ir.Type `json:"type,omitempty"`
	Expr *ir.Expr `json:"expr,omitempty"`
	Span ir.Span  `json:"span,omitempty"`
}

// ParsedScenario attaches any `given` bindings alongside an ir.ScenarioSpec.
type ParsedScenario struct {
	Spec   ir.ScenarioSpec `json:"spec"`
	Givens []GivenBinding  `json:"givens,omitempty"`
}

// CompiledDSL holds P7 generators, properties, and scenarios parsed from text
// together with source spans, optionally merged into an existing *ir.Program.
type CompiledDSL struct {
	Scenarios []ParsedScenario `json:"scenarios,omitempty"`
	Program   *ir.Program      `json:"program,omitempty"`
}

// ValidateProgramForHarness checks prog against ir.Verify and caps.TargetTestRunner.
func ValidateProgramForHarness(prog *ir.Program) (*ir.VerifyResult, *caps.AdmissionReport, error) {
	if prog == nil {
		return nil, nil, fmt.Errorf("nil ir.Program")
	}
	vr, diags := ir.Verify(prog)
	if diags.HasErrors() || !vr.Valid {
		return vr, nil, fmt.Errorf("ir.Verify failed: %s", diags.Error())
	}
	rep, adiags := caps.Default().Admit(prog, caps.TargetTestRunner)
	if adiags.HasErrors() || rep == nil || !rep.Admitted {
		return vr, rep, fmt.Errorf("caps.Admit(%s) rejected program: %s", caps.TargetTestRunner, adiags.Error())
	}
	return vr, rep, nil
}

// CompileFariSource compiles a full Fari 5 source file (via frontend.Compile) and
// admits it under caps.TargetTestRunner.
func CompileFariSource(filename string, src []byte) (*ir.Program, *ir.VerifyResult, *caps.AdmissionReport, error) {
	res, diags := frontend.Compile(filename, src)
	if diags.HasErrors() || res == nil || res.Program == nil {
		return nil, nil, nil, fmt.Errorf("frontend.Compile failed: %s", diags.Error())
	}
	vr, rep, err := ValidateProgramForHarness(res.Program)
	if err != nil {
		return nil, vr, rep, err
	}
	return res.Program, vr, rep, nil
}

// CompileSpecDSL parses P7 executable scenario/generator/property DSL blocks
// supporting `given`, `at <ms>`, `inject`, `expect`, and native `event`/`fault`/`assert`
// keywords, attaching exact 1-based source ir.Spans and lowering expressions against base.
// If base is non-nil, a cloned program containing the compiled P7 specs is returned and verified.
func CompileSpecDSL(filename string, src string, base *ir.Program) (*CompiledDSL, error) {
	sf := ir.NewSourceFile(filename, []byte(src))
	out := &CompiledDSL{}
	var targetProg *ir.Program
	if base != nil {
		targetProg = cloneProgram(base)
		targetProg.Source = sf
	} else {
		targetProg = ir.NewProgram(safeModuleName(filename))
		targetProg.Source = sf
	}

	lines := strings.Split(src, "\n")
	lineOffset := 0

	makeSpan := func(lineIdx, startCol, endCol int) ir.Span {
		if startCol < 1 {
			startCol = 1
		}
		if endCol <= startCol {
			endCol = startCol + 1
		}
		off := lineOffset + startCol - 1
		endOff := lineOffset + endCol - 1
		return ir.Span{
			File:  filename,
			Start: ir.Pos{Offset: off, Line: lineIdx + 1, Col: startCol},
			End:   ir.Pos{Offset: endOff, Line: lineIdx + 1, Col: endCol},
		}
	}

	var curScen *ParsedScenario
	var curProp *ir.PropertySpec
	var curGen *ir.GeneratorSpec
	var curGivens map[string]*ir.Type

	flush := func() {
		if curScen != nil {
			if len(curScen.Givens) > 0 {
				for idx := range curScen.Spec.Assertions {
					curScen.Spec.Assertions[idx].Expr = wrapExprWithGivens(curScen.Spec.Assertions[idx].Expr, curScen.Givens)
				}
				for idx := range curScen.Spec.Events {
					if curScen.Spec.Events[idx].Payload != nil {
						curScen.Spec.Events[idx].Payload = wrapExprWithGivens(curScen.Spec.Events[idx].Payload, curScen.Givens)
					}
				}
			}
			out.Scenarios = append(out.Scenarios, *curScen)
			targetProg.Scenarios = append(targetProg.Scenarios, curScen.Spec)
			curScen = nil
			curGivens = nil
		}
		if curProp != nil {
			targetProg.Properties = append(targetProg.Properties, *curProp)
			curProp = nil
		}
		if curGen != nil {
			targetProg.Generators = append(targetProg.Generators, *curGen)
			curGen = nil
		}
	}

	for i, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		col := 1
		if len(rawLine) > 0 {
			col = len(rawLine) - len(strings.TrimLeft(rawLine, " \t")) + 1
		}
		sp := makeSpan(i, col, col+len(trimmed))

		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			lineOffset += len(rawLine) + 1
			continue
		}

		// Strip trailing `# ...` comments outside string quotes.
		clean := stripLineComment(trimmed)
		if clean == "" {
			lineOffset += len(rawLine) + 1
			continue
		}

		fields := splitFieldsRespectQuotes(clean)
		if len(fields) == 0 {
			lineOffset += len(rawLine) + 1
			continue
		}
		kw := fields[0]

		if curScen == nil && curProp == nil && curGen == nil {
			switch kw {
			case "scenario":
				if len(fields) < 2 {
					return nil, ir.NewDiag(ir.ErrSyntax, sp, "expected scenario name")
				}
				curScen = &ParsedScenario{
					Spec: ir.ScenarioSpec{
						Name: fields[1],
						Span: sp,
					},
				}
				curGivens = make(map[string]*ir.Type)
			case "generator":
				if len(fields) < 2 {
					return nil, ir.NewDiag(ir.ErrSyntax, sp, "expected generator name")
				}
				curGen = &ir.GeneratorSpec{
					Name: fields[1],
					Span: sp,
				}
			case "property":
				if len(fields) < 2 {
					return nil, ir.NewDiag(ir.ErrSyntax, sp, "expected property name")
				}
				curProp = &ir.PropertySpec{
					Name:           fields[1],
					MaxCases:       100,
					ShrinkMaxSteps: 50,
					Span:           sp,
				}
			default:
				return nil, ir.NewDiag(ir.ErrSyntax, sp, "unexpected top-level directive %q in harness DSL", kw)
			}
			lineOffset += len(rawLine) + 1
			continue
		}

		if kw == "end" {
			flush()
			lineOffset += len(rawLine) + 1
			continue
		}

		switch {
		case curGen != nil:
			if err := parseGeneratorLine(curGen, fields, sp); err != nil {
				return nil, err
			}
		case curProp != nil:
			if err := parsePropertyLine(curProp, fields, targetProg, sp); err != nil {
				return nil, err
			}
		case curScen != nil:
			if err := parseScenarioLine(curScen, curGivens, fields, clean, targetProg, sp); err != nil {
				return nil, err
			}
		}

		lineOffset += len(rawLine) + 1
	}

	if curScen != nil || curProp != nil || curGen != nil {
		return nil, ir.NewDiag(ir.ErrSyntax, makeSpan(len(lines)-1, 1, 2), "unclosed DSL block missing 'end'")
	}

	out.Program = targetProg
	if _, _, err := ValidateProgramForHarness(targetProg); err != nil {
		return out, err
	}
	return out, nil
}

func parseGeneratorLine(g *ir.GeneratorSpec, fields []string, sp ir.Span) error {
	if len(fields) < 2 {
		return ir.NewDiag(ir.ErrSyntax, sp, "generator clause %q requires a value", fields[0])
	}
	switch fields[0] {
	case "kind":
		g.Kind = ir.GeneratorKind(fields[1])
		if g.OutputType == nil {
			switch g.Kind {
			case ir.GenBool:
				g.OutputType = ir.TBool()
			case ir.GenIntRange:
				g.OutputType = ir.TInt64()
			case ir.GenUtf8:
				g.OutputType = ir.TUtf8(0, 64)
			case ir.GenBytes:
				g.OutputType = ir.TBytes(0, 64)
			}
		}
	case "output":
		t, err := parseDSLType(fields[1])
		if err != nil {
			return ir.NewDiag(ir.ErrType, sp, "%v", err)
		}
		g.OutputType = t
	case "min_int":
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid min_int %q: %v", fields[1], err)
		}
		g.MinInt = v
	case "max_int":
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid max_int %q: %v", fields[1], err)
		}
		g.MaxInt = v
	case "min_len":
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid min_len %q: %v", fields[1], err)
		}
		g.MinLen = v
	case "max_len":
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid max_len %q: %v", fields[1], err)
		}
		g.MaxLen = v
	case "elem_gen":
		g.ElemGen = fields[1]
	case "sub_gen", "sub_gens":
		for _, sg := range fields[1:] {
			g.SubGens = append(g.SubGens, strings.Trim(sg, ","))
		}
	case "custom_fn":
		g.CustomFn = fields[1]
	default:
		return ir.NewDiag(ir.ErrSyntax, sp, "unknown generator clause %q", fields[0])
	}
	return nil
}

func parsePropertyLine(p *ir.PropertySpec, fields []string, prog *ir.Program, sp ir.Span) error {
	switch fields[0] {
	case "forall":
		// forall x: Int64 [from gen_name]
		if len(fields) < 3 {
			return ir.NewDiag(ir.ErrSyntax, sp, "forall syntax: forall <name>: <Type> [from <gen>]")
		}
		name := strings.TrimSuffix(fields[1], ":")
		idx := 2
		if fields[2] == ":" && len(fields) > 3 {
			idx = 3
		}
		t, err := parseDSLType(fields[idx])
		if err != nil {
			return ir.NewDiag(ir.ErrType, sp, "%v", err)
		}
		gen := ""
		if idx+2 < len(fields) && fields[idx+1] == "from" {
			gen = fields[idx+2]
		}
		p.Quantifiers = append(p.Quantifiers, ir.GeneratorBinding{
			Name:      name,
			Type:      t,
			Generator: gen,
			Span:      sp,
		})
	case "precondition":
		env := quantifierEnv(p.Quantifiers)
		expr, err := parseSimpleDSLExpr(fields[1:], prog, env, sp)
		if err != nil {
			return err
		}
		p.Precondition = expr
	case "invariant", "expect":
		env := quantifierEnv(p.Quantifiers)
		expr, err := parseSimpleDSLExpr(fields[1:], prog, env, sp)
		if err != nil {
			return err
		}
		p.Invariant = expr
	case "max_cases":
		v, err := strconv.Atoi(fields[1])
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid max_cases %q", fields[1])
		}
		p.MaxCases = v
	case "shrink_max_steps":
		v, err := strconv.Atoi(fields[1])
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid shrink_max_steps %q", fields[1])
		}
		p.ShrinkMaxSteps = v
	case "virtual_clock":
		p.VirtualClock = fields[1] == "true"
	case "differential":
		p.Differential = fields[1] == "true"
	default:
		return ir.NewDiag(ir.ErrSyntax, sp, "unknown property clause %q", fields[0])
	}
	return nil
}

func parseScenarioLine(sc *ParsedScenario, env map[string]*ir.Type, fields []string, raw string, prog *ir.Program, sp ir.Span) error {
	switch fields[0] {
	case "entry":
		if len(fields) < 2 {
			return ir.NewDiag(ir.ErrSyntax, sp, "entry requires function name")
		}
		sc.Spec.EntryFn = fields[1]
	case "seed":
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid seed %q: %v", fields[1], err)
		}
		sc.Spec.Seed = v
	case "virtual_clock_init":
		v, err := parseDurationOrIntMS(fields[1])
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid virtual_clock_init %q: %v", fields[1], err)
		}
		sc.Spec.VirtualClockInit = int64(v)
	case "differential":
		sc.Spec.Differential = len(fields) < 2 || fields[1] == "true"
	case "given":
		// Formats:
		//   given x = 42
		//   given x 42
		//   given x: Int64 = 42
		if len(fields) < 3 {
			return ir.NewDiag(ir.ErrSyntax, sp, "given syntax: given <name> [=] <expr>")
		}
		name := strings.TrimSuffix(fields[1], ":")
		var declType *ir.Type
		exprIdx := 2
		if strings.HasSuffix(fields[1], ":") && len(fields) >= 4 {
			t, err := parseDSLType(fields[2])
			if err != nil {
				return ir.NewDiag(ir.ErrType, sp, "%v", err)
			}
			declType = t
			exprIdx = 3
		}
		if exprIdx < len(fields) && fields[exprIdx] == "=" {
			exprIdx++
		}
		if exprIdx >= len(fields) {
			return ir.NewDiag(ir.ErrSyntax, sp, "given %q missing expression", name)
		}
		expr, err := parseSimpleDSLExpr(fields[exprIdx:], prog, env, sp)
		if err != nil {
			return err
		}
		if declType == nil {
			declType = expr.Type
		}
		if declType != nil {
			env[name] = declType
		}
		sc.Givens = append(sc.Givens, GivenBinding{
			Name: name,
			Type: declType,
			Expr: expr,
			Span: sp,
		})
	case "at", "event":
		// Formats:
		//   at 100ms input 42
		//   event at 100ms input 42
		idx := 1
		if fields[0] == "event" && idx < len(fields) && fields[idx] == "at" {
			idx++
		}
		if idx+1 >= len(fields) {
			return ir.NewDiag(ir.ErrSyntax, sp, "event syntax: at <ms> <kind> [payload]")
		}
		ms, err := parseDurationOrIntMS(fields[idx])
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid timestamp %q: %v", fields[idx], err)
		}
		kind := fields[idx+1]
		var payload *ir.Expr
		if idx+2 < len(fields) {
			payload, err = parseSimpleDSLExpr(fields[idx+2:], prog, env, sp)
			if err != nil {
				return err
			}
		}
		sc.Spec.Events = append(sc.Spec.Events, ir.ScenarioEventSpec{
			AtMS:    ms,
			Kind:    kind,
			Payload: payload,
			Span:    sp,
		})
	case "inject", "fault":
		// Formats:
		//   inject step 1 duplicate [ticket "t1"] [delay 50ms]
		//   inject 1 delay delay 50ms
		//   fault at 1 drop [ticket "t1"]
		idx := 1
		if idx < len(fields) && (fields[idx] == "at" || fields[idx] == "step") {
			idx++
		}
		if idx+1 >= len(fields) {
			return ir.NewDiag(ir.ErrSyntax, sp, "inject syntax: inject [step|at] <n> <fault_kind> [ticket \"id\"] [delay <ms>]")
		}
		step, err := strconv.Atoi(fields[idx])
		if err != nil {
			return ir.NewDiag(ir.ErrSyntax, sp, "invalid fault step %q: %v", fields[idx], err)
		}
		fi := ir.FaultInjectionSpec{
			AtStep: step,
			Kind:   ir.FaultKind(fields[idx+1]),
			Span:   sp,
		}
		for k := idx + 2; k < len(fields); k++ {
			switch fields[k] {
			case "ticket":
				if k+1 < len(fields) {
					fi.TargetTicket = unquoteDSLString(fields[k+1])
					k++
				}
			case "delay":
				if k+1 < len(fields) {
					d, err := parseDurationOrIntMS(fields[k+1])
					if err != nil {
						return ir.NewDiag(ir.ErrSyntax, sp, "invalid fault delay %q: %v", fields[k+1], err)
					}
					fi.DelayMS = d
					k++
				}
			}
		}
		sc.Spec.Faults = append(sc.Spec.Faults, fi)
	case "expect", "assert":
		// Formats:
		//   expect sum_ok add(a, b) == 15 "optional msg"
		//   assert done true
		if len(fields) < 3 {
			return ir.NewDiag(ir.ErrSyntax, sp, "expect syntax: expect <name> <bool_expr> [\"message\"]")
		}
		name := fields[1]
		exprTokens := fields[2:]
		var msg string
		if len(exprTokens) > 1 && isQuoted(exprTokens[len(exprTokens)-1]) {
			msg = unquoteDSLString(exprTokens[len(exprTokens)-1])
			exprTokens = exprTokens[:len(exprTokens)-1]
		}
		expr, err := parseSimpleDSLExpr(exprTokens, prog, env, sp)
		if err != nil {
			return err
		}
		sc.Spec.Assertions = append(sc.Spec.Assertions, ir.ScenarioAssertion{
			Name:    name,
			Expr:    expr,
			Message: msg,
			Span:    sp,
		})
	default:
		return ir.NewDiag(ir.ErrSyntax, sp, "unknown scenario directive %q in %q", fields[0], raw)
	}
	return nil
}

func parseDurationOrIntMS(s string) (uint64, error) {
	if strings.HasSuffix(s, "ms") {
		return strconv.ParseUint(strings.TrimSuffix(s, "ms"), 10, 64)
	}
	if strings.HasSuffix(s, "s") {
		v, err := strconv.ParseUint(strings.TrimSuffix(s, "s"), 10, 64)
		return v * 1000, err
	}
	return strconv.ParseUint(s, 10, 64)
}

func parseDSLType(name string) (*ir.Type, error) {
	switch name {
	case "Unit":
		return ir.TUnit(), nil
	case "Bool":
		return ir.TBool(), nil
	case "Int8":
		return ir.TInt8(), nil
	case "Int16":
		return ir.TInt16(), nil
	case "Int32":
		return ir.TInt32(), nil
	case "Int64":
		return ir.TInt64(), nil
	case "UInt8":
		return ir.TUInt8(), nil
	case "UInt16":
		return ir.TUInt16(), nil
	case "UInt32":
		return ir.TUInt32(), nil
	case "UInt64":
		return ir.TUInt64(), nil
	case "Utf8":
		return ir.TUtf8(0, 64), nil
	case "Bytes":
		return ir.TBytes(0, 64), nil
	default:
		return ir.TNamed(name), nil
	}
}

func parseSimpleDSLExpr(tokens []string, prog *ir.Program, env map[string]*ir.Type, sp ir.Span) (*ir.Expr, error) {
	if len(tokens) == 0 {
		return nil, ir.NewDiag(ir.ErrSyntax, sp, "empty expression")
	}
	joined := strings.TrimSpace(strings.Join(tokens, " "))
	// Binary infix comparison / arithmetic support: <lhs> <op> <rhs>
	for _, opSpec := range []struct {
		sym string
		op  ir.BinOp
		cmp bool
	}{
		{"==", ir.OpEq, true},
		{"!=", ir.OpNe, true},
		{">=", ir.OpGe, true},
		{"<=", ir.OpLe, true},
		{">", ir.OpGt, true},
		{"<", ir.OpLt, true},
		{"+", ir.OpAdd, false},
		{"-", ir.OpSub, false},
		{"*", ir.OpMul, false},
		{"/", ir.OpDiv, false},
	} {
		if idx := indexUnquoted(joined, opSpec.sym); idx > 0 {
			lhsSrc := strings.TrimSpace(joined[:idx])
			rhsSrc := strings.TrimSpace(joined[idx+len(opSpec.sym):])
			if lhsSrc != "" && rhsSrc != "" {
				lhs, err := parseSimpleDSLExpr(splitFieldsRespectQuotes(lhsSrc), prog, env, sp)
				if err != nil {
					return nil, err
				}
				rhs, err := parseSimpleDSLExpr(splitFieldsRespectQuotes(rhsSrc), prog, env, sp)
				if err != nil {
					return nil, err
				}
				alignLiteralTypes(lhs, rhs)
				resType := lhs.Type
				if opSpec.cmp {
					resType = ir.TBool()
				}
				return ir.EBinary(opSpec.op, lhs, rhs, resType, sp), nil
			}
		}
	}

	// Function call syntax: fn(a, b)
	if lParen := strings.IndexByte(joined, '('); lParen > 0 && strings.HasSuffix(joined, ")") {
		fnName := strings.TrimSpace(joined[:lParen])
		inner := strings.TrimSpace(joined[lParen+1 : len(joined)-1])
		var args []*ir.Expr
		if inner != "" {
			rawArgs := splitCommaArgsRespectQuotes(inner)
			for _, ra := range rawArgs {
				ae, err := parseSimpleDSLExpr(splitFieldsRespectQuotes(ra), prog, env, sp)
				if err != nil {
					return nil, err
				}
				args = append(args, ae)
			}
		}
		var retType *ir.Type
		if prog != nil {
			if fn := prog.LookupFunc(fnName); fn != nil {
				retType = fn.Return
				for i := 0; i < len(args) && i < len(fn.Params); i++ {
					if fn.Params[i].Type != nil && args[i].Kind == ir.ExprConst && (args[i].ConstKind == ir.ConstInt || args[i].ConstKind == ir.ConstUInt) {
						args[i].Type = fn.Params[i].Type
					}
				}
			}
		}
		return &ir.Expr{
			Kind: ir.ExprCall,
			Name: fnName,
			Args: args,
			Type: retType,
			Span: sp,
		}, nil
	}

	tok := joined
	if tok == "true" {
		return ir.EBool(true, sp), nil
	}
	if tok == "false" {
		return ir.EBool(false, sp), nil
	}
	if isQuoted(tok) {
		return ir.EStr(unquoteDSLString(tok), 128, sp), nil
	}
	if strings.HasSuffix(tok, "u") {
		if u, err := strconv.ParseUint(strings.TrimSuffix(tok, "u"), 10, 64); err == nil {
			return ir.EUInt(u, ir.TUInt64(), sp), nil
		}
	}
	if iv, err := strconv.ParseInt(tok, 10, 64); err == nil {
		return ir.EInt(iv, ir.TInt64(), sp), nil
	}
	if env != nil {
		if t, ok := env[tok]; ok {
			return ir.EVar(tok, t, sp), nil
		}
	}
	return ir.EVar(tok, nil, sp), nil
}

func alignLiteralTypes(lhs, rhs *ir.Expr) {
	if lhs == nil || rhs == nil {
		return
	}
	if rhs.Kind == ir.ExprConst && (rhs.ConstKind == ir.ConstInt || rhs.ConstKind == ir.ConstUInt) && lhs.Type != nil && isIntOrUIntType(lhs.Type) {
		rhs.Type = lhs.Type
	} else if lhs.Kind == ir.ExprConst && (lhs.ConstKind == ir.ConstInt || lhs.ConstKind == ir.ConstUInt) && rhs.Type != nil && isIntOrUIntType(rhs.Type) {
		lhs.Type = rhs.Type
	}
}

func isIntOrUIntType(t *ir.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return true
	}
	return false
}

func quantifierEnv(qs []ir.GeneratorBinding) map[string]*ir.Type {
	m := make(map[string]*ir.Type, len(qs))
	for _, q := range qs {
		m[q.Name] = q.Type
	}
	return m
}

func stripLineComment(s string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && c == '#' {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func splitFieldsRespectQuotes(s string) []string {
	var fields []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	parenDepth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			cur.WriteByte(c)
			continue
		}
		if !inQuote {
			if c == '(' {
				parenDepth++
			} else if c == ')' && parenDepth > 0 {
				parenDepth--
			} else if (c == ' ' || c == '\t') && parenDepth == 0 {
				if cur.Len() > 0 {
					fields = append(fields, cur.String())
					cur.Reset()
				}
				continue
			}
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

func splitCommaArgsRespectQuotes(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' && (i == 0 || s[i-1] != '\\') {
			inQuote = !inQuote
		}
		if !inQuote {
			if c == '(' {
				depth++
			} else if c == ')' && depth > 0 {
				depth--
			} else if c == ',' && depth == 0 {
				out = append(out, strings.TrimSpace(cur.String()))
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimSpace(cur.String()))
	}
	return out
}

func indexUnquoted(s, pat string) int {
	inQuote := false
	depth := 0
	for i := 0; i+len(pat) <= len(s); i++ {
		c := s[i]
		if c == '"' && (i == 0 || s[i-1] != '\\') {
			inQuote = !inQuote
		}
		if !inQuote {
			if c == '(' {
				depth++
			} else if c == ')' && depth > 0 {
				depth--
			} else if depth == 0 && strings.HasPrefix(s[i:], pat) {
				// Avoid matching `-` inside negative numbers like `-5`.
				if pat == "-" && i == 0 {
					continue
				}
				return i
			}
		}
	}
	return -1
}

func isQuoted(s string) bool {
	return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"'
}

func unquoteDSLString(s string) string {
	if !isQuoted(s) {
		return s
	}
	u, err := strconv.Unquote(s)
	if err != nil {
		return s[1 : len(s)-1]
	}
	return u
}

func wrapExprWithGivens(body *ir.Expr, givens []GivenBinding) *ir.Expr {
	if body == nil || len(givens) == 0 {
		return body
	}
	cur := body
	for i := len(givens) - 1; i >= 0; i-- {
		g := givens[i]
		valType := g.Type
		if valType == nil && g.Expr != nil {
			valType = g.Expr.Type
		}
		cur = &ir.Expr{
			Kind:  ir.ExprLet,
			Name:  g.Name,
			Value: g.Expr,
			Body:  cur,
			Type:  body.Type,
			Span:  body.Span,
		}
		if valType != nil {
			cur.TypeArgs = []*ir.Type{valType}
		}
	}
	return cur
}

func safeModuleName(filename string) string {
	s := strings.TrimSuffix(filename, ".fari")
	s = strings.TrimSuffix(s, ".spec")
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "dsl_spec"
	}
	out := b.String()
	if out[0] >= '0' && out[0] <= '9' {
		return "s_" + out
	}
	return out
}
