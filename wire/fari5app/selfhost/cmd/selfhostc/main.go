// Command selfhostc is the Fari 5 Application Profile self-hosted compiler driver.
// It imports and executes all 5 Fari-authored compiler passes under selfhost/gen/
// during every compilation alongside the Go seed frontend/IR/caps/emitgo core,
// applies self-hosted IR constant folding before Go emission, and emits standalone
// Go plus canonical fari.application/1 interface JSON artifacts with stage provenance.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/lexertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/loweropt"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/parsertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/planverify"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/typeeffectcheck"
)

func main() {
	inPath := flag.String("in", "", "input .fari source path")
	goPkg := flag.String("pkg", "", "target Go package name")
	outGo := flag.String("out-go", "", "output Go source path")
	outIface := flag.String("out-iface", "", "output fari.application/1 interface JSON path")
	probe := flag.String("probe", "", "optional self-hosted pass probe mode (parens|escape|cycle|fold)")
	showProv := flag.Bool("provenance", false, "print JSON provenance of the 5 linked self-hosted pass libraries")
	flag.Parse()

	if *showProv {
		raw, err := json.MarshalIndent(linkedCompilerProvenance(), "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "provenance marshal error: %v\n", err)
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(append(raw, '\n'))
		return
	}

	if *probe != "" {
		if err := runProbe(*probe); err != nil {
			fmt.Fprintf(os.Stderr, "probe %s error: %v\n", *probe, err)
			os.Exit(1)
		}
		return
	}

	if *inPath == "" || *outGo == "" || *outIface == "" {
		fmt.Fprintln(os.Stderr, "usage: selfhostc -in <file.fari> -pkg <pkg> -out-go <out.go> -out-iface <iface.json>")
		os.Exit(2)
	}
	if err := compileFile(*inPath, *goPkg, *outGo, *outIface); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func linkedCompilerProvenance() selfhost.CompilerProvenance {
	passes := []selfhost.LinkedPassProvenance{
		{
			Module:          lexertables.FariModule,
			GoPackage:       "lexertables",
			SourceDigest:    lexertables.FariSourceDigest,
			InterfaceDigest: lexertables.FariInterfaceDigest,
			PlanDigest:      lexertables.FariPlanDigest,
			AuditDigest:     lexertables.FariSelfHostAuditDigest,
			CompilerDigest:  lexertables.FariSelfHostCompilerDigest,
		},
		{
			Module:          parsertables.FariModule,
			GoPackage:       "parsertables",
			SourceDigest:    parsertables.FariSourceDigest,
			InterfaceDigest: parsertables.FariInterfaceDigest,
			PlanDigest:      parsertables.FariPlanDigest,
			AuditDigest:     parsertables.FariSelfHostAuditDigest,
			CompilerDigest:  parsertables.FariSelfHostCompilerDigest,
		},
		{
			Module:          typeeffectcheck.FariModule,
			GoPackage:       "typeeffectcheck",
			SourceDigest:    typeeffectcheck.FariSourceDigest,
			InterfaceDigest: typeeffectcheck.FariInterfaceDigest,
			PlanDigest:      typeeffectcheck.FariPlanDigest,
			AuditDigest:     typeeffectcheck.FariSelfHostAuditDigest,
			CompilerDigest:  typeeffectcheck.FariSelfHostCompilerDigest,
		},
		{
			Module:          planverify.FariModule,
			GoPackage:       "planverify",
			SourceDigest:    planverify.FariSourceDigest,
			InterfaceDigest: planverify.FariInterfaceDigest,
			PlanDigest:      planverify.FariPlanDigest,
			AuditDigest:     planverify.FariSelfHostAuditDigest,
			CompilerDigest:  planverify.FariSelfHostCompilerDigest,
		},
		{
			Module:          loweropt.FariModule,
			GoPackage:       "loweropt",
			SourceDigest:    loweropt.FariSourceDigest,
			InterfaceDigest: loweropt.FariInterfaceDigest,
			PlanDigest:      loweropt.FariPlanDigest,
			AuditDigest:     loweropt.FariSelfHostAuditDigest,
			CompilerDigest:  loweropt.FariSelfHostCompilerDigest,
		},
	}
	return selfhost.CompilerProvenance{
		CompilerDigest: selfhost.ComputeCompilerDigest(passes),
		Passes:         passes,
	}
}

func compileFile(inPath, goPkg, outGo, outIface string) error {
	src, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}

	// Pass 1a: self-hosted lexer scan & keyword classification runs BEFORE the Go frontend,
	// so lexical defects and broken lexer tables abort immediately in the Fari-authored pass.
	var audit selfhost.PassAuditSummary
	if err := runPass1LexerSource(src, &audit); err != nil {
		return err
	}

	// Go seed frontend lowers source to verified IR.
	cres, diags := frontend.Compile(filepath.Base(inPath), src)
	if diags.HasErrors() || cres == nil || cres.Program == nil || cres.Verify == nil {
		return fmt.Errorf("frontend compile failed:\n%s", diags.Error())
	}

	// Stage 1b: execute reserved Go package identifier check and passes 2..5, including
	// IR constant folding via lower_opt before Go emission.
	vres := cres.Verify
	if err := runPass1ReservedPackage(goPkg); err != nil {
		return err
	}
	if err := runPass2ParserTables(cres.Program, &audit); err != nil {
		return err
	}
	checkpointSerializable, err := runPass3TypeEffect(cres.Program, &audit)
	if err != nil {
		return err
	}
	if err := runPass4PlanVerify(cres.Program, vres, checkpointSerializable, &audit); err != nil {
		return err
	}
	foldedNodes, err := runPass5LowerOpt(cres.Program, &audit)
	if err != nil {
		return err
	}
	if foldedNodes > 0 {
		optVres, optDiags := ir.Verify(cres.Program)
		if optDiags.HasErrors() || optVres == nil {
			return fmt.Errorf("post-lower_opt ir.Verify failed:\n%s", optDiags.Error())
		}
		vres = optVres
	}

	auditDigest, err := selfhost.ComputeAuditDigest(audit)
	if err != nil {
		return err
	}
	prov := linkedCompilerProvenance()

	out, err := emitgo.Emit(cres.Program, emitgo.Options{
		Package: goPkg,
		Target:  selectGoTarget(cres.Program),
	})
	if err != nil {
		return fmt.Errorf("emitgo failed: %w", err)
	}
	finalGo, err := selfhost.AttachProvenance(out.Code, auditDigest, prov.CompilerDigest)
	if err != nil {
		return fmt.Errorf("attach selfhost provenance: %w", err)
	}

	ifaceArt := selfhost.BuildInterfaceArtifact(cres.Program, vres, out.Package, audit, auditDigest, prov.CompilerDigest)
	ifaceBytes, err := selfhost.MarshalCanonicalInterface(ifaceArt)
	if err != nil {
		return fmt.Errorf("marshal interface json: %w", err)
	}

	if err := atomicWriteFile(outGo, finalGo, 0o644); err != nil {
		return err
	}
	return atomicWriteFile(outIface, ifaceBytes, 0o644)
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".selfhostc-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func selectGoTarget(prog *ir.Program) caps.TargetKind {
	if len(prog.Effects) > 0 || len(prog.Actors) > 0 || len(prog.Supervisors) > 0 ||
		prog.StateMachine != nil || len(prog.Services) > 0 || len(prog.Workflows) > 0 || len(prog.Stores) > 0 {
		return caps.TargetGoApp
	}
	for _, fn := range prog.Functions {
		if len(fn.Effects) > 0 {
			return caps.TargetGoApp
		}
	}
	return caps.TargetGoLib
}

func runPass1LexerSource(src []byte, sum *selfhost.PassAuditSummary) error {
	cleanSrc := bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	lexState := lexertables.LexState_StReady()
	var lexTokens, lexLines, lexErrors uint64
	for off := 0; off < len(cleanSrc); off += 64 {
		end := off + 64
		if end > len(cleanSrc) {
			end = len(cleanSrc)
		}
		chunk, err := lexertables.TryScanChunk(lexState, cleanSrc[off:end])
		if err != nil {
			return fmt.Errorf("selfhost lexer_tables ScanChunk trapped: %w", err)
		}
		lexState = chunk.State
		lexTokens += chunk.TokenCount
		lexLines += chunk.LineCount
		lexErrors += chunk.ErrorCount
	}
	unterm, err := lexertables.TryIsUnterminatedState(lexState)
	if err != nil {
		return fmt.Errorf("selfhost lexer_tables IsUnterminatedState trapped: %w", err)
	}
	if unterm {
		lexErrors++
	}
	lexLines++
	if lexErrors > 0 {
		return fmt.Errorf("selfhost lexer_tables detected %d lex error(s) in source", lexErrors)
	}

	for _, hdrKw := range []string{"fari", "export", "application"} {
		cls, err := lexertables.TryLookupKeyword(hdrKw)
		if err != nil {
			return fmt.Errorf("selfhost lexer_tables LookupKeyword(%q) trapped: %w", hdrKw, err)
		}
		if cls.Tag != lexertables.KeywordClass_KwHeader().Tag {
			return fmt.Errorf("selfhost lexer_tables failed header keyword classification for %q (got %s)", hdrKw, cls.Tag)
		}
	}

	var kwClassified uint64
	inStr, strEsc, inComment := false, false, false
	for i := 0; i < len(cleanSrc); {
		b := cleanSrc[i]
		if inComment {
			if b == '\n' {
				inComment = false
			}
			i++
			continue
		}
		if inStr {
			if strEsc {
				strEsc = false
			} else if b == '\\' {
				strEsc = true
			} else if b == '"' {
				inStr = false
			}
			i++
			continue
		}
		if b == '#' {
			inComment = true
			i++
			continue
		}
		if b == '"' {
			inStr = true
			i++
			continue
		}
		if isASCIIIdentStart(b) {
			start := i
			i++
			for i < len(cleanSrc) && (isASCIIIdentStart(cleanSrc[i]) || (cleanSrc[i] >= '0' && cleanSrc[i] <= '9')) {
				i++
			}
			word := string(cleanSrc[start:i])
			if len(word) <= 32 {
				cls, err := lexertables.TryLookupKeyword(word)
				if err != nil {
					return fmt.Errorf("selfhost lexer_tables LookupKeyword(%q) trapped: %w", word, err)
				}
				if cls.Tag != lexertables.KeywordClass_KwNone().Tag {
					kwClassified++
				}
			}
			continue
		}
		i++
	}
	sum.LexTokensScanned = lexTokens
	sum.LexLines = lexLines
	sum.LexKeywordsClassified = kwClassified
	return nil
}

func isASCIIIdentStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_'
}

// runPass1ReservedPackage mirrors emitgo's package-name validation (emitgo/emit.go)
// using the self-hosted lexer_tables reserved-word table. Function and type names are
// intentionally NOT rejected because emitgo always mangles/exports them safely
// (e.g., Chan, fn_range, f5Impl_chan, f5UserTy_*).
func runPass1ReservedPackage(goPkg string) error {
	if goPkg == "" || len(goPkg) > 32 {
		return nil
	}
	reserved, err := lexertables.TryIsReservedGoIdent(goPkg)
	if err != nil {
		return fmt.Errorf("selfhost lexer_tables IsReservedGoIdent(%q) trapped: %w", goPkg, err)
	}
	if reserved {
		return fmt.Errorf("selfhost lexer_tables rejected Go reserved package identifier %q", goPkg)
	}
	return nil
}

func runPass2ParserTables(prog *ir.Program, sum *selfhost.PassAuditSummary) error {
	var declCount uint64
	classify := func(kw string) error {
		dk, err := parsertables.TryClassifyDecl(kw)
		if err != nil {
			return fmt.Errorf("selfhost parser_tables ClassifyDecl(%q) trapped: %w", kw, err)
		}
		if dk.Tag == parsertables.DeclKind_DeclUnknown().Tag {
			return fmt.Errorf("selfhost parser_tables failed to classify declaration keyword %q", kw)
		}
		declCount++
		return nil
	}
	for _, td := range prog.Types {
		kw := "type"
		if td.Body != nil {
			switch td.Body.Kind {
			case ir.TypeRecord:
				kw = "record"
			case ir.TypeChoice:
				kw = "choice"
			case ir.TypeArena:
				kw = "arena"
			}
		}
		if err := classify(kw); err != nil {
			return err
		}
	}
	for _, fn := range prog.Functions {
		kw := "fn"
		if fn.IsDecision {
			kw = "decision"
		}
		if err := classify(kw); err != nil {
			return err
		}
	}
	smCount := 0
	if prog.StateMachine != nil {
		smCount = 1
	}
	declBuckets := []struct {
		kw string
		n  int
	}{
		{"effect", len(prog.Effects)},
		{"state_machine", smCount},
		{"actor", len(prog.Actors)},
		{"supervisor", len(prog.Supervisors)},
		{"service", len(prog.Services)},
		{"workflow", len(prog.Workflows)},
		{"store", len(prog.Stores)},
		{"protocol", len(prog.Protocols)},
		{"cli", len(prog.CLIs)},
		{"client", len(prog.Clients)},
		{"ui", len(prog.UIs)},
		{"generator", len(prog.Generators)},
		{"property", len(prog.Properties)},
		{"scenario", len(prog.Scenarios)},
	}
	for _, b := range declBuckets {
		for i := 0; i < b.n; i++ {
			if err := classify(b.kw); err != nil {
				return err
			}
		}
	}

	const fnvOffset uint64 = 14695981039346656037
	const fnvPrime uint64 = 1099511628211
	precChecksum := fnvOffset
	var parenChecks, parensNeeded uint64
	var precErr error
	evalPair := func(parentOp, childOp parsertables.OpKind, isRight bool) {
		if precErr != nil {
			return
		}
		pp, err := parsertables.TryOpPrecedence(parentOp)
		if err != nil {
			precErr = fmt.Errorf("selfhost parser_tables OpPrecedence(%s) trapped: %w", parentOp.Tag, err)
			return
		}
		cp, err := parsertables.TryOpPrecedence(childOp)
		if err != nil {
			precErr = fmt.Errorf("selfhost parser_tables OpPrecedence(%s) trapped: %w", childOp.Tag, err)
			return
		}
		need, err := parsertables.TryNeedsParens(parentOp, childOp, isRight)
		if err != nil {
			precErr = fmt.Errorf("selfhost parser_tables NeedsParens(%s,%s,%v) trapped: %w", parentOp.Tag, childOp.Tag, isRight, err)
			return
		}
		parenChecks++
		if need {
			parensNeeded++
		}
		var flags uint64
		if isRight {
			flags |= 1
		}
		if need {
			flags |= 2
		}
		precChecksum ^= uint64(pp) | (uint64(cp) << 8) | (flags << 16)
		precChecksum *= fnvPrime
		for i := 0; i < len(parentOp.Tag); i++ {
			precChecksum ^= uint64(parentOp.Tag[i])
			precChecksum *= fnvPrime
		}
		for i := 0; i < len(childOp.Tag); i++ {
			precChecksum ^= uint64(childOp.Tag[i])
			precChecksum *= fnvPrime
		}
	}

	weights := make([]int64, 0, len(prog.Functions))
	for _, fn := range prog.Functions {
		var exprCount int64
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e == nil {
				return false
			}
			exprCount++
			switch e.Kind {
			case ir.ExprBinary:
				pOp := mapExprOpKind(e)
				if e.Left != nil {
					evalPair(pOp, mapExprOpKind(e.Left), false)
				}
				if e.Right != nil {
					evalPair(pOp, mapExprOpKind(e.Right), true)
				}
			case ir.ExprUnary:
				if e.Value != nil {
					evalPair(parsertables.OpKind_OpUnary(), mapExprOpKind(e.Value), false)
				}
			case ir.ExprCast:
				if e.Value != nil {
					evalPair(parsertables.OpKind_OpCast(), mapExprOpKind(e.Value), false)
				}
			case ir.ExprField, ir.ExprTupleIndex:
				if e.Target != nil {
					evalPair(parsertables.OpKind_OpPostfix(), mapExprOpKind(e.Target), false)
				}
			}
			return precErr == nil
		})
		if precErr != nil {
			return precErr
		}
		weights = append(weights, exprCount)
	}

	var totalAstNodes uint64
	if len(weights) == 0 {
		astSum, err := parsertables.TryBuildAndMeasureAst(nil, parsertables.OpKind_OpAdd())
		if err != nil {
			return fmt.Errorf("selfhost parser_tables BuildAndMeasureAst trapped: %w", err)
		}
		if !astSum.Valid {
			return fmt.Errorf("selfhost parser_tables arena AST validation failed on empty program")
		}
		totalAstNodes = astSum.NodeCount
	} else {
		for off := 0; off < len(weights); off += 16 {
			end := off + 16
			if end > len(weights) {
				end = len(weights)
			}
			chunk := weights[off:end]
			astSum, err := parsertables.TryBuildAndMeasureAst(chunk, parsertables.OpKind_OpAdd())
			if err != nil {
				return fmt.Errorf("selfhost parser_tables BuildAndMeasureAst trapped: %w", err)
			}
			wantNodes := uint64(2*len(chunk) - 1)
			if !astSum.Valid || astSum.NodeCount != wantNodes {
				return fmt.Errorf("selfhost parser_tables arena AST validation failed: valid=%v nodes=%d want=%d", astSum.Valid, astSum.NodeCount, wantNodes)
			}
			totalAstNodes += astSum.NodeCount
		}
	}

	sum.DeclCount = declCount
	sum.AstNodesVerified = totalAstNodes
	sum.AstParenChecks = parenChecks
	sum.AstParensNeeded = parensNeeded
	sum.AstPrecedenceChecksum = precChecksum
	return nil
}

func mapExprOpKind(e *ir.Expr) parsertables.OpKind {
	if e == nil {
		return parsertables.OpKind_OpAtom()
	}
	switch e.Kind {
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpOr:
			return parsertables.OpKind_OpOr()
		case ir.OpAnd:
			return parsertables.OpKind_OpAnd()
		case ir.OpBitOr:
			return parsertables.OpKind_OpBitOr()
		case ir.OpBitXor:
			return parsertables.OpKind_OpBitXor()
		case ir.OpBitAnd:
			return parsertables.OpKind_OpBitAnd()
		case ir.OpEq:
			return parsertables.OpKind_OpEq()
		case ir.OpNe:
			return parsertables.OpKind_OpNe()
		case ir.OpLt:
			return parsertables.OpKind_OpLt()
		case ir.OpLe:
			return parsertables.OpKind_OpLe()
		case ir.OpGt:
			return parsertables.OpKind_OpGt()
		case ir.OpGe:
			return parsertables.OpKind_OpGe()
		case ir.OpShl:
			return parsertables.OpKind_OpShl()
		case ir.OpShr:
			return parsertables.OpKind_OpShr()
		case ir.OpAdd:
			return parsertables.OpKind_OpAdd()
		case ir.OpSub:
			return parsertables.OpKind_OpSub()
		case ir.OpMul:
			return parsertables.OpKind_OpMul()
		case ir.OpDiv:
			return parsertables.OpKind_OpDiv()
		case ir.OpMod:
			return parsertables.OpKind_OpMod()
		default:
			return parsertables.OpKind_OpAtom()
		}
	case ir.ExprUnary:
		return parsertables.OpKind_OpUnary()
	case ir.ExprCast:
		return parsertables.OpKind_OpCast()
	case ir.ExprField, ir.ExprTupleIndex, ir.ExprOptionIsSome, ir.ExprOptionUnwrapOr,
		ir.ExprCall, ir.ExprCallClosure, ir.ExprCollectionOp, ir.ExprStringOp,
		ir.ExprBytesOp, ir.ExprRegexOp, ir.ExprJsonOp, ir.ExprTimeOp:
		return parsertables.OpKind_OpPostfix()
	case ir.ExprBlock, ir.ExprIf, ir.ExprMatch, ir.ExprFold, ir.ExprRepeat, ir.ExprLet:
		return parsertables.OpKind_OpBlock()
	default:
		return parsertables.OpKind_OpAtom()
	}
}

func runPass4PlanVerify(prog *ir.Program, vres *ir.VerifyResult, checkpointSerializable bool, sum *selfhost.PassAuditSummary) error {
	if len(prog.Functions) > 64 {
		return fmt.Errorf("selfhost plan_verify capacity exceeded: %d functions > 64", len(prog.Functions))
	}
	fnIndex := make(map[string]uint32, len(prog.Functions))
	for i, fn := range prog.Functions {
		fnIndex[fn.Name] = uint32(i + 1)
	}
	var loops []planverify.LoopRecord
	var edges []planverify.CallEdge
	seenEdges := make(map[uint64]bool)
	var firstQuorumK, firstQuorumN uint64
	var walkErr error

	for _, fn := range prog.Functions {
		callerID := fnIndex[fn.Name]
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e == nil || walkErr != nil {
				return false
			}
			if e.Kind == ir.ExprFold || e.Kind == ir.ExprRepeat {
				if len(loops) >= 64 {
					walkErr = fmt.Errorf("selfhost plan_verify capacity exceeded: >64 loops in module %q", prog.Module)
					return false
				}
				ms := e.MaxSteps
				if e.Kind == ir.ExprRepeat {
					ms = e.MaxIters
				}
				loops = append(loops, planverify.LoopRecord{FnId: callerID, MaxSteps: ms, HasEarlyExit: e.Kind == ir.ExprFold})
			}
			if e.Kind == ir.ExprCall {
				if calleeID, ok := fnIndex[e.Name]; ok {
					edgeKey := (uint64(callerID) << 32) | uint64(calleeID)
					if !seenEdges[edgeKey] {
						if len(edges) >= 64 {
							walkErr = fmt.Errorf("selfhost plan_verify capacity exceeded: >64 call edges in module %q", prog.Module)
							return false
						}
						seenEdges[edgeKey] = true
						calleeFn := prog.LookupFunc(e.Name)
						hasMaxWork := calleeFn != nil && calleeFn.MaxWork > 0
						edges = append(edges, planverify.CallEdge{Caller: callerID, Callee: calleeID, HasMaxWork: hasMaxWork})
					}
				}
			}
			if e.Kind == ir.ExprQuorum {
				qk := e.Quorum
				qn := uint64(len(e.Branches))
				qErr, err := planverify.TryVerifyQuorumBounds(qk, qn)
				if err != nil {
					walkErr = fmt.Errorf("selfhost plan_verify VerifyQuorumBounds trapped: %w", err)
					return false
				}
				if qErr.Tag != planverify.PlanErrorKind_PlanOk().Tag {
					walkErr = fmt.Errorf("selfhost plan_verify rejected quorum (%d/%d): %s", qk, qn, qErr.Tag)
					return false
				}
				if firstQuorumN == 0 {
					firstQuorumK, firstQuorumN = qk, qn
				}
			}
			return true
		})
		if walkErr != nil {
			return walkErr
		}
	}

	allExh := true
	if vres != nil && vres.Explain != nil {
		for _, cov := range vres.Explain.Coverage {
			if !cov.Exhaustive {
				allExh = false
			}
		}
	}
	nodeCount := uint32(len(prog.Functions))
	rootFn := uint32(1)
	if len(prog.Functions) == 0 {
		rootFn = 0
	}
	planRep, err := planverify.TryVerifyPlan(planverify.PlanSpec{
		MaxLoopLimit:           prog.Profile.MaxLoopSteps,
		TotalBudgetSteps:       prog.Profile.MaxLoopSteps * 32,
		QuorumK:                firstQuorumK,
		QuorumN:                firstQuorumN,
		CheckpointSerializable: checkpointSerializable,
		AllMatchesExhaustive:   allExh,
		NodeCount:              nodeCount,
		RootFn:                 rootFn,
		Loops:                  loops,
		Edges:                  edges,
	})
	if err != nil {
		return fmt.Errorf("selfhost plan_verify VerifyPlan trapped: %w", err)
	}
	if !planRep.Valid {
		return fmt.Errorf("selfhost plan_verify rejected program: %s", planRep.FirstError.Tag)
	}
	sum.PlanValid = planRep.Valid
	sum.PlanWorstSteps = planRep.WorstSteps
	sum.PlanTotalSteps = planRep.TotalSteps
	sum.PlanReachableNodes = planRep.ReachableNodes
	return nil
}

// runProbe exercises one self-hosted pass directly and prints its JSON result so
// independent positive/negative/mutated oracle tests can audit any compiled stage binary.
func runProbe(mode string) error {
	var out any
	switch mode {
	case "parens":
		out = map[string]bool{
			"unary_add":    parsertables.NeedsParens(parsertables.OpKind_OpUnary(), parsertables.OpKind_OpAdd(), false),
			"cast_add":     parsertables.NeedsParens(parsertables.OpKind_OpCast(), parsertables.OpKind_OpAdd(), false),
			"sub_add_r":    parsertables.NeedsParens(parsertables.OpKind_OpSub(), parsertables.OpKind_OpAdd(), true),
			"add_mul_r":    parsertables.NeedsParens(parsertables.OpKind_OpAdd(), parsertables.OpKind_OpMul(), true),
			"postfix_cast": parsertables.NeedsParens(parsertables.OpKind_OpPostfix(), parsertables.OpKind_OpCast(), false),
		}
	case "escape":
		ops := []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("conn", typeeffectcheck.TypeTag_TyHostHandle(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("conn", false),
		}
		out = typeeffectcheck.CheckScopeOps(nil, ops)
	case "cycle":
		spec := planverify.PlanSpec{
			MaxLoopLimit:           1024,
			TotalBudgetSteps:       4096,
			CheckpointSerializable: true,
			AllMatchesExhaustive:   true,
			NodeCount:              3,
			RootFn:                 1,
			Edges: []planverify.CallEdge{
				{Caller: 2, Callee: 3, HasMaxWork: false},
				{Caller: 3, Callee: 2, HasMaxWork: false},
			},
		}
		out = planverify.VerifyPlan(spec)
	case "fold":
		insts := []loweropt.IrInst{
			{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 17, Rhs: 25, Live: true, Cost: 4},
			{Id: 2, Op: loweropt.IrOpKind_IrMul(), Lhs: 6, Rhs: 7, Live: true, Cost: 5},
			{Id: 3, Op: loweropt.IrOpKind_IrDead(), Lhs: 99, Rhs: 1, Live: false, Cost: 2},
		}
		folded := loweropt.FoldConstInst(insts[0])
		stats := loweropt.ScheduleAndOptimize(insts)
		out = map[string]any{
			"folded_op":       folded.Op.Tag,
			"folded_lhs":      folded.Lhs,
			"folded_consts":   stats.FoldedConsts,
			"dead_eliminated": stats.DeadEliminated,
			"output_insts":    stats.OutputInsts,
			"plan_checksum":   stats.PlanChecksum,
		}
	default:
		return fmt.Errorf("unknown probe mode %q", mode)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(raw, '\n'))
	return err
}
