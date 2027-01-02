package frontend

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Format parses src and returns canonical, idempotently formatted Fari 5 application source.
func Format(src []byte) ([]byte, ir.DiagList) {
	f, diags := Parse("<format>", src)
	if diags.HasErrors() || f == nil {
		return nil, diags
	}
	return f.Format(), nil
}

// Format renders f in canonical Fari 5 application syntax.
func (f *File) Format() []byte {
	var b bytes.Buffer
	fm := &formatter{b: &b}
	fm.writeFile(f)
	return b.Bytes()
}

const maxFormatDepth = 512

type formatter struct {
	b      *bytes.Buffer
	indent int
	depth  int
}

func (fm *formatter) pad() {
	for i := 0; i < fm.indent; i++ {
		fm.b.WriteString("    ")
	}
}

func (fm *formatter) line(format string, args ...any) {
	fm.pad()
	fmt.Fprintf(fm.b, format, args...)
	fm.b.WriteByte('\n')
}

func (fm *formatter) blank() {
	if fm.b.Len() > 0 && !bytes.HasSuffix(fm.b.Bytes(), []byte("\n\n")) {
		fm.b.WriteByte('\n')
	}
}

func (fm *formatter) writeFile(f *File) {
	fm.line("fari 5")
	fm.blank()
	fm.line("export application %s", f.Module)

	if f.Profile != nil {
		fm.blank()
		fm.writeProfile(f.Profile)
	}
	for _, imp := range f.Imports {
		fm.blank()
		fm.pad()
		fmt.Fprintf(fm.b, "import %s interface %s", strconv.Quote(imp.Module), strconv.Quote(imp.InterfaceDigest))
		if imp.SourceDigest != "" {
			fmt.Fprintf(fm.b, " source %s", strconv.Quote(imp.SourceDigest))
		}
		fm.b.WriteByte('\n')
	}
	for _, td := range f.Types {
		fm.blank()
		fm.writeTypeDecl(td)
	}
	for _, ef := range f.Effects {
		fm.blank()
		fm.writeEffectDecl(ef)
	}
	for _, fn := range f.Functions {
		fm.blank()
		fm.writeFuncDecl(fn)
	}
	if f.StateMachine != nil {
		fm.blank()
		fm.writeStateMachine(*f.StateMachine)
	}
	for _, a := range f.Actors {
		fm.blank()
		fm.writeActorDecl(a)
	}
	for _, sp := range f.Supervisors {
		fm.blank()
		fm.writeSupervisorDecl(sp)
	}
	for _, svc := range f.Services {
		fm.blank()
		fm.writeServiceDecl(svc)
	}
	for _, wf := range f.Workflows {
		fm.blank()
		fm.writeWorkflowDecl(wf)
	}
	for _, st := range f.Stores {
		fm.blank()
		fm.writeStoreDecl(st)
	}
	for _, pr := range f.Protocols {
		fm.blank()
		fm.writeProtocolDecl(pr)
	}
	for _, cl := range f.CLIs {
		fm.blank()
		fm.writeCLIDecl(cl)
	}
	for _, cl := range f.Clients {
		fm.blank()
		fm.writeClientDecl(cl)
	}
	for _, ui := range f.UIs {
		fm.blank()
		fm.writeUIDecl(ui)
	}
	for _, g := range f.Generators {
		fm.blank()
		fm.writeGeneratorDecl(g)
	}
	for _, pr := range f.Properties {
		fm.blank()
		fm.writePropertyDecl(pr)
	}
	for _, sc := range f.Scenarios {
		fm.blank()
		fm.writeScenarioDecl(sc)
	}
}

func (fm *formatter) writeProfile(pr *ProfileDecl) {
	fm.line("profile")
	fm.indent++
	if pr.Name != "" {
		fm.line("name %s", strconv.Quote(pr.Name))
	}
	if pr.MaxLoopSteps != nil {
		fm.line("max_loop_steps %d", *pr.MaxLoopSteps)
	}
	if pr.MaxAllocBytes != nil {
		fm.line("max_alloc_bytes %d", *pr.MaxAllocBytes)
	}
	if pr.MaxCallDepth != nil {
		fm.line("max_call_depth %d", *pr.MaxCallDepth)
	}
	if pr.MaxTypeNodes != nil {
		fm.line("max_type_nodes %d", *pr.MaxTypeNodes)
	}
	if pr.MaxActors != nil {
		fm.line("max_actors %d", *pr.MaxActors)
	}
	if pr.MaxPendingTickets != nil {
		fm.line("max_pending_tickets %d", *pr.MaxPendingTickets)
	}
	if pr.AllowFloat64 != nil {
		fm.line("allow_float64 %v", *pr.AllowFloat64)
	}
	if pr.FloatNaN != "" {
		fm.line("float_nan %s", pr.FloatNaN)
	}
	if pr.FloatInf != "" {
		fm.line("float_inf %s", pr.FloatInf)
	}
	if pr.FloatRounding != "" {
		fm.line("float_rounding %s", pr.FloatRounding)
	}
	if pr.RequireSerializableCheckpoints != nil {
		fm.line("require_serializable_checkpoints %v", *pr.RequireSerializableCheckpoints)
	}
	fm.indent--
	fm.line("end")
}

func formatTypeParams(params []string) string {
	if len(params) == 0 {
		return ""
	}
	return "<" + strings.Join(params, ", ") + ">"
}

func formatTypeExpr(t *TypeExpr) string {
	return formatTypeExprDepth(t, 0)
}

func formatTypeExprDepth(t *TypeExpr, depth int) string {
	if t == nil {
		return "Unit"
	}
	if depth > maxFormatDepth {
		return "Unit /* max depth */"
	}
	prefix := ""
	if t.Use == ir.UseLinear {
		prefix = "linear "
	} else if t.Use == ir.UseAffine {
		prefix = "affine "
	}
	if t.IsTuple {
		parts := make([]string, len(t.TupleElems))
		for i, e := range t.TupleElems {
			parts[i] = formatTypeExprDepth(e, depth+1)
		}
		return prefix + "(" + strings.Join(parts, ", ") + ")"
	}
	if t.IsClosure {
		mode := "Fn"
		if t.Once {
			mode = "Once"
		}
		parts := make([]string, len(t.Params))
		for i, p := range t.Params {
			parts[i] = formatTypeExprDepth(p, depth+1)
		}
		s := fmt.Sprintf("%s%s(%s) -> %s", prefix, mode, strings.Join(parts, ", "), formatTypeExprDepth(t.Return, depth+1))
		if len(t.Effects) > 0 {
			s += " ! {" + strings.Join(t.Effects, ", ") + "}"
		}
		return s
	}
	if t.Name == "#num" && len(t.Nums) == 1 {
		return strconv.FormatUint(t.Nums[0], 10)
	}
	if t.Name == "#label" && len(t.Labels) == 1 {
		return t.Labels[0]
	}
	var args []string
	switch t.Name {
	case "Utf8", "Bytes":
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
	case "Fixed":
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
		args = append(args, t.Labels...)
	case "Float64", "Timestamp", "Duration", "HostHandle", "Million8":
		args = append(args, t.Labels...)
	case "Seq", "Map", "Set", "Queue", "Channel":
		for _, a := range t.Args {
			args = append(args, formatTypeExprDepth(a, depth+1))
		}
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
	case "PQueue":
		for _, a := range t.Args {
			args = append(args, formatTypeExprDepth(a, depth+1))
		}
		args = append(args, t.Labels...)
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
	case "Arena":
		args = append(args, t.Labels...)
		for _, a := range t.Args {
			args = append(args, formatTypeExprDepth(a, depth+1))
		}
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
	case "Ref", "Ticket", "Continuation", "ActorRef":
		args = append(args, t.Labels...)
		for _, a := range t.Args {
			args = append(args, formatTypeExprDepth(a, depth+1))
		}
	case "JsonValue":
		for _, n := range t.Nums {
			args = append(args, strconv.FormatUint(n, 10))
		}
	default:
		for _, a := range t.Args {
			args = append(args, formatTypeExprDepth(a, depth+1))
		}
	}
	if len(args) == 0 {
		return prefix + t.Name
	}
	return fmt.Sprintf("%s%s<%s>", prefix, t.Name, strings.Join(args, ", "))
}

func (fm *formatter) writeTypeDecl(td TypeDecl) {
	var mods []string
	if td.Export {
		mods = append(mods, "export")
	}
	if td.Opaque {
		mods = append(mods, "opaque")
	}
	prefix := ""
	if len(mods) > 0 {
		prefix = strings.Join(mods, " ") + " "
	}
	form := ""
	if td.JSONForm != "" {
		form = " json " + strconv.Quote(td.JSONForm)
	}
	switch td.Kind {
	case DeclAlias:
		fm.line("%stype %s%s = %s", prefix, td.Name, formatTypeParams(td.Params), formatTypeExpr(td.Body))
	case DeclArena:
		fm.line("%sarena %s<%s, %d>", prefix, td.Name, formatTypeExpr(td.ArenaElem), td.ArenaMax)
	case DeclRecord:
		fm.line("%srecord %s%s%s", prefix, td.Name, formatTypeParams(td.Params), form)
		fm.indent++
		for _, fld := range td.Fields {
			extra := ""
			if fld.JsonName != "" {
				extra += " json " + strconv.Quote(fld.JsonName)
			}
			if fld.OmitIfMissing {
				extra += " omit_if_missing"
			}
			fm.line("%s: %s%s", fld.Name, formatTypeExpr(fld.Type), extra)
		}
		fm.indent--
		fm.line("end")
	case DeclChoice:
		fm.line("%schoice %s%s%s", prefix, td.Name, formatTypeParams(td.Params), form)
		fm.indent++
		for _, v := range td.Variants {
			tagPfx := ""
			if v.Tag > 0 {
				tagPfx = fmt.Sprintf("@tag %d ", v.Tag)
			}
			if len(v.Fields) == 0 {
				fm.line("%s%s", tagPfx, v.Name)
			} else {
				parts := make([]string, len(v.Fields))
				for i, fl := range v.Fields {
					parts[i] = fmt.Sprintf("%s: %s", fl.Name, formatTypeExpr(fl.Type))
				}
				fm.line("%s%s(%s)", tagPfx, v.Name, strings.Join(parts, ", "))
			}
		}
		fm.indent--
		fm.line("end")
	}
}

func (fm *formatter) writeFuncDecl(fn FuncDecl) {
	var head strings.Builder
	if fn.Export {
		head.WriteString("export ")
	}
	if fn.IsDecision {
		head.WriteString("decision ")
	} else {
		if fn.Pure {
			head.WriteString("pure ")
		}
		head.WriteString("fn ")
	}
	head.WriteString(fn.Name)
	head.WriteByte('(')
	for i, p := range fn.Params {
		if i > 0 {
			head.WriteString(", ")
		}
		fmt.Fprintf(&head, "%s: %s", p.Name, formatTypeExpr(p.Type))
	}
	head.WriteString(") -> ")
	head.WriteString(formatTypeExpr(fn.Return))
	if len(fn.Effects) > 0 {
		fmt.Fprintf(&head, " requires {%s}", strings.Join(fn.Effects, ", "))
	}
	if fn.MaxWork > 0 {
		fmt.Fprintf(&head, " max_work %d", fn.MaxWork)
	}
	fm.line("%s", head.String())
	fm.indent++
	fm.writeBlock(fn.Body)
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeBlock(blk *BlockExpr) {
	if blk == nil || fm.depth >= maxFormatDepth {
		return
	}
	fm.depth++
	defer func() { fm.depth-- }()
	for _, st := range blk.Stmts {
		fm.writeStmt(st)
	}
	if blk.Tail != nil {
		fm.writeExprLine(blk.Tail)
	}
}

func (fm *formatter) writeStmt(st *Stmt) {
	if st == nil || fm.depth >= maxFormatDepth {
		return
	}
	fm.depth++
	defer func() { fm.depth-- }()
	switch st.Kind {
	case StmtLet:
		mut := ""
		if st.Mutable {
			mut = "mut "
		}
		ty := ""
		if st.Type != nil {
			ty = ": " + formatTypeExpr(st.Type)
		}
		fm.pad()
		fmt.Fprintf(fm.b, "let %s%s%s = ", mut, st.Name, ty)
		fm.writeExprInline(st.Value)
		fm.b.WriteByte('\n')
	case StmtAssign:
		fm.pad()
		fmt.Fprintf(fm.b, "%s = ", st.Name)
		fm.writeExprInline(st.Value)
		fm.b.WriteByte('\n')
	case StmtReturn:
		fm.pad()
		if st.Value == nil {
			fm.b.WriteString("return\n")
		} else {
			fm.b.WriteString("return ")
			fm.writeExprInline(st.Value)
			fm.b.WriteByte('\n')
		}
	case StmtDeferCompensate:
		fm.pad()
		fmt.Fprintf(fm.b, "defer compensate %s", st.Compensator)
		if st.Value != nil {
			fm.b.WriteByte('(')
			fm.writeExprInline(st.Value)
			fm.b.WriteByte(')')
		}
		fm.b.WriteByte('\n')
	case StmtExpr:
		fm.writeExprLine(st.Value)
	}
}

func (fm *formatter) writeExprLine(e Expr) {
	fm.pad()
	fm.writeExprInline(e)
	fm.b.WriteByte('\n')
}

func (fm *formatter) writeExprInline(e Expr) {
	if e == nil {
		fm.b.WriteString("()")
		return
	}
	if fm.depth >= maxFormatDepth {
		fm.b.WriteString("()")
		return
	}
	fm.depth++
	defer func() { fm.depth-- }()
	switch x := e.(type) {
	case *UnitLitExpr:
		fm.b.WriteString("()")
	case *BoolLitExpr:
		if x.Value {
			fm.b.WriteString("true")
		} else {
			fm.b.WriteString("false")
		}
	case *IntLitExpr:
		fm.b.WriteString(x.Raw)
		fm.b.WriteString(x.Suffix)
	case *FloatLitExpr:
		fm.b.WriteString(x.Raw)
	case *StringLitExpr:
		fm.b.WriteString(strconv.Quote(x.Value))
	case *BytesLitExpr:
		fm.b.WriteString("b" + strconv.Quote(string(x.Value)))
	case *IdentExpr:
		fm.b.WriteString(x.Name)
	case *UnaryExpr:
		fm.b.WriteString(x.Op)
		if x.Op == "-" {
			if sub, ok := x.Operand.(*UnaryExpr); ok && sub.Op == "-" {
				fm.b.WriteByte('(')
				fm.writeExprInline(x.Operand)
				fm.b.WriteByte(')')
				return
			}
		}
		fm.writeExprPrec(x.Operand, precUnary)
	case *BinaryExpr:
		p := binOpPrec(x.Op)
		fm.writeExprPrec(x.Left, p)
		fmt.Fprintf(fm.b, " %s ", x.Op)
		fm.writeExprPrec(x.Right, p+1)
	case *CastExpr:
		fm.writeExprPrec(x.Value, precCast)
		fmt.Fprintf(fm.b, " as %s", formatTypeExpr(x.Type))
	case *PropagateExpr:
		fm.writeExprPrec(x.Value, precPostfix)
		fm.b.WriteByte('?')
	case *FieldExpr:
		fm.writeExprPrec(x.Target, precPostfix)
		fm.b.WriteByte('.')
		fm.b.WriteString(x.Field)
	case *TupleIndexExpr:
		fm.writeExprPrec(x.Target, precPostfix)
		fmt.Fprintf(fm.b, ".%d", x.Index)
	case *TupleLitExpr:
		fm.b.WriteByte('(')
		for i, el := range x.Elems {
			if i > 0 {
				fm.b.WriteString(", ")
			}
			fm.writeExprInline(el)
		}
		fm.b.WriteByte(')')
	case *SeqLitExpr:
		fm.b.WriteByte('[')
		for i, el := range x.Elems {
			if i > 0 {
				fm.b.WriteString(", ")
			}
			fm.writeExprInline(el)
		}
		if x.Capacity > 0 {
			fmt.Fprintf(fm.b, "; cap %d", x.Capacity)
		}
		fm.b.WriteByte(']')
	case *RecordLitExpr:
		fm.b.WriteString(x.TypeName)
		if len(x.TypeArgs) > 0 {
			fm.b.WriteByte('<')
			for i, ta := range x.TypeArgs {
				if i > 0 {
					fm.b.WriteString(", ")
				}
				fm.b.WriteString(formatTypeExpr(ta))
			}
			fm.b.WriteByte('>')
		}
		fm.b.WriteString(" {")
		first := true
		if x.Base != nil {
			fm.b.WriteString(" ..")
			fm.writeExprInline(x.Base)
			first = false
		}
		for _, fl := range x.Fields {
			if !first {
				fm.b.WriteString(",")
			}
			fmt.Fprintf(fm.b, " %s: ", fl.Name)
			fm.writeExprInline(fl.Value)
			first = false
		}
		fm.b.WriteString(" }")
	case *CallExpr:
		fm.writeExprPrec(x.Callee, precPostfix)
		if len(x.TypeArgs) > 0 {
			parts := make([]string, len(x.TypeArgs))
			for i, ta := range x.TypeArgs {
				parts[i] = formatTypeExpr(ta)
			}
			fmt.Fprintf(fm.b, "<%s>", strings.Join(parts, ", "))
		}
		if id, ok := x.Callee.(*IdentExpr); !(ok && id.Name == "None" && len(x.Args) == 0 && len(x.NamedArgs) == 0 && len(x.TypeArgs) > 0) {
			fm.b.WriteByte('(')
			first := true
			for _, a := range x.Args {
				if !first {
					fm.b.WriteString(", ")
				}
				fm.writeExprInline(a)
				first = false
			}
			for _, na := range x.NamedArgs {
				if !first {
					fm.b.WriteString(", ")
				}
				fmt.Fprintf(fm.b, "%s: ", na.Name)
				fm.writeExprInline(na.Value)
				first = false
			}
			fm.b.WriteByte(')')
		}
	case *IfExpr:
		fm.b.WriteString("if ")
		fm.writeExprInline(x.Cond)
		fm.b.WriteString(" then\n")
		fm.indent++
		fm.writeBlock(x.Then)
		fm.indent--
		if x.Else != nil {
			fm.line("else")
			fm.indent++
			fm.writeBlock(x.Else)
			fm.indent--
		}
		fm.pad()
		fm.b.WriteString("end")
	case *MatchExpr:
		fm.b.WriteString("match ")
		fm.writeExprInline(x.Scrutinee)
		fm.b.WriteByte('\n')
		fm.indent++
		for _, arm := range x.Arms {
			fm.pad()
			fm.writePattern(arm.Pattern)
			if arm.Guard != nil {
				fm.b.WriteString(" when ")
				fm.writeExprInline(arm.Guard)
			}
			fm.b.WriteString(" -> ")
			fm.writeExprInline(arm.Body)
			fm.b.WriteByte('\n')
		}
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *FoldExpr:
		fm.b.WriteString("fold ")
		fm.writeExprInline(x.Target)
		fm.b.WriteString(" init ")
		fm.writeExprInline(x.Init)
		fmt.Fprintf(fm.b, " max_steps %d |%s, %s", x.MaxSteps, x.AccVar, x.ElemVar)
		if x.IndexVar != "" {
			fmt.Fprintf(fm.b, ", %s", x.IndexVar)
		}
		fm.b.WriteString("|\n")
		fm.indent++
		fm.writeBlock(x.Step)
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *RepeatExpr:
		fm.b.WriteString("repeat")
		if x.Label != "" {
			fmt.Fprintf(fm.b, " %s", x.Label)
		}
		fmt.Fprintf(fm.b, " max_iters %d", x.MaxIters)
		if len(x.Inits) > 0 {
			fm.b.WriteString(" with ")
			for i, in := range x.Inits {
				if i > 0 {
					fm.b.WriteString(", ")
				}
				if in.Mutable {
					fm.b.WriteString("mut ")
				}
				fm.b.WriteString(in.Name)
				if in.Type != nil {
					fmt.Fprintf(fm.b, ": %s", formatTypeExpr(in.Type))
				}
				fm.b.WriteString(" = ")
				fm.writeExprInline(in.Value)
			}
		}
		fm.b.WriteByte('\n')
		fm.indent++
		fm.writeBlock(x.Body)
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *BreakExpr:
		fm.b.WriteString("break")
		if x.Label != "" {
			fmt.Fprintf(fm.b, " @%s", x.Label)
		}
		if x.Value != nil {
			fm.b.WriteByte(' ')
			fm.writeExprInline(x.Value)
		}
	case *ContinueExpr:
		fm.b.WriteString("continue")
		if x.Label != "" {
			fmt.Fprintf(fm.b, " @%s", x.Label)
		}
		if len(x.Args) > 0 {
			fm.b.WriteByte('(')
			for i, a := range x.Args {
				if i > 0 {
					fm.b.WriteString(", ")
				}
				fm.writeExprInline(a)
			}
			fm.b.WriteByte(')')
		}
	case *ClosureExpr:
		if x.Once {
			fm.b.WriteString("once ")
		}
		fm.b.WriteString("fn(")
		for i, p := range x.Params {
			if i > 0 {
				fm.b.WriteString(", ")
			}
			fmt.Fprintf(fm.b, "%s: %s", p.Name, formatTypeExpr(p.Type))
		}
		fm.b.WriteByte(')')
		if x.Return != nil {
			fmt.Fprintf(fm.b, " -> %s", formatTypeExpr(x.Return))
		}
		if len(x.Effects) > 0 {
			fmt.Fprintf(fm.b, " ! {%s}", strings.Join(x.Effects, ", "))
		}
		if x.Body != nil && len(x.Body.Stmts) == 0 && x.Body.Tail != nil {
			fm.b.WriteString(" => ")
			fm.writeExprInline(x.Body.Tail)
		} else {
			fm.b.WriteByte('\n')
			fm.indent++
			fm.writeBlock(x.Body)
			fm.indent--
			fm.pad()
			fm.b.WriteString("end")
		}
	case *BlockValueExpr:
		fm.b.WriteString("do\n")
		fm.indent++
		fm.writeBlock(x.Block)
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *JsonLitExpr:
		switch x.Kind {
		case ir.JsonMissing:
			fm.b.WriteString("json_missing")
		case ir.JsonNull:
			fm.b.WriteString("json_null")
		case ir.JsonBool:
			fm.b.WriteString("json_bool(")
			fm.writeExprInline(x.Value)
			fm.b.WriteByte(')')
		case ir.JsonNumber:
			fm.b.WriteString("json_number(")
			fm.writeExprInline(x.Value)
			fm.b.WriteByte(')')
		case ir.JsonString:
			fm.b.WriteString("json_string(")
			fm.writeExprInline(x.Value)
			fm.b.WriteByte(')')
		case ir.JsonArray:
			fm.b.WriteString("json_array[")
			for i, el := range x.Elems {
				if i > 0 {
					fm.b.WriteString(", ")
				}
				fm.writeExprInline(el)
			}
			fm.b.WriteByte(']')
		case ir.JsonObject:
			fm.b.WriteString("json_object {")
			for i, fl := range x.Fields {
				if i > 0 {
					fm.b.WriteString(",")
				}
				fmt.Fprintf(fm.b, " %s: ", strconv.Quote(fl.Name))
				fm.writeExprInline(fl.Value)
			}
			fm.b.WriteString(" }")
		}
	case *PerformExpr:
		form := x.Form
		if form == "" {
			form = "await"
		}
		fmt.Fprintf(fm.b, "%s %s", form, x.Effect)
		if x.Arg != nil {
			fm.b.WriteByte('(')
			fm.writeExprInline(x.Arg)
			fm.b.WriteByte(')')
		}
		if x.TimeoutMS > 0 {
			fmt.Fprintf(fm.b, " timeout %d ms", x.TimeoutMS)
		}
	case *CheckpointExpr:
		fm.b.WriteString("checkpoint(")
		fm.writeExprInline(x.Value)
		fm.b.WriteByte(')')
	case *RestoreExpr:
		fmt.Fprintf(fm.b, "restore<%s>(", formatTypeExpr(x.TargetType))
		fm.writeExprInline(x.Value)
		fm.b.WriteByte(')')
	case *ReconcileExpr:
		fm.b.WriteString("reconcile(")
		fm.writeExprInline(x.Ticket)
		fm.b.WriteString(", ")
		fm.writeExprInline(x.OpID)
		fm.b.WriteByte(')')
	case *SpawnExpr:
		fmt.Fprintf(fm.b, "spawn %s", x.Actor)
		if x.Init != nil {
			fm.b.WriteByte('(')
			fm.writeExprInline(x.Init)
			fm.b.WriteByte(')')
		}
		if x.Budget != nil {
			if b := formatBudgetInline(*x.Budget); b != "" {
				fmt.Fprintf(fm.b, " budget %s", b)
			}
		}
	case *SelectExpr:
		fm.b.WriteString("select\n")
		fm.indent++
		for _, arm := range x.Arms {
			fm.pad()
			fmt.Fprintf(fm.b, "arm %s from ", arm.Name)
			fm.writeExprPrec(arm.Source, precUnary)
			if arm.BindVar != "" {
				fmt.Fprintf(fm.b, " as %s", arm.BindVar)
			}
			if arm.Guard != nil {
				fm.b.WriteString(" when ")
				fm.writeExprInline(arm.Guard)
			}
			fm.b.WriteString(" -> ")
			fm.writeExprInline(arm.Body)
			fm.b.WriteByte('\n')
		}
		if x.Else != nil {
			fm.pad()
			fm.b.WriteString("else -> ")
			fm.writeExprInline(x.Else)
			fm.b.WriteByte('\n')
		}
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *ConcurrentExpr:
		switch x.Kind {
		case ir.ExprRace:
			fm.b.WriteString("race\n")
		case ir.ExprJoin:
			fm.b.WriteString("join\n")
		case ir.ExprQuorum:
			fmt.Fprintf(fm.b, "quorum %d\n", x.Quorum)
		}
		fm.indent++
		for _, br := range x.Branches {
			fm.pad()
			fmt.Fprintf(fm.b, "branch %s -> ", br.Name)
			fm.writeExprInline(br.Expr)
			fm.b.WriteByte('\n')
		}
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *DeadlineExpr:
		fm.b.WriteString("deadline ")
		fm.writeExprInline(x.Duration)
		fm.b.WriteString(" do\n")
		fm.indent++
		fm.writeBlock(x.Body)
		fm.indent--
		if x.Else != nil {
			fm.line("else")
			fm.indent++
			fm.writeBlock(x.Else)
			fm.indent--
		}
		fm.pad()
		fm.b.WriteString("end")
	case *RetryExpr:
		fmt.Fprintf(fm.b, "retry %s do\n", formatRetryInline(x.Policy))
		fm.indent++
		fm.writeBlock(x.Body)
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *CompensateExpr:
		fmt.Fprintf(fm.b, "compensate %s", x.Compensator)
		if x.CompArg != nil {
			fm.b.WriteByte('(')
			fm.writeExprInline(x.CompArg)
			fm.b.WriteByte(')')
		}
		fm.b.WriteString(" do\n")
		fm.indent++
		fm.writeBlock(x.Body)
		fm.indent--
		fm.pad()
		fm.b.WriteString("end")
	case *CancelExpr:
		fm.b.WriteString("cancel(")
		fm.writeExprInline(x.Target)
		fm.b.WriteByte(')')
	}
}

func (fm *formatter) writePattern(pat *Pattern) {
	if pat == nil || fm.depth >= maxFormatDepth {
		fm.b.WriteString("_")
		return
	}
	fm.depth++
	defer func() { fm.depth-- }()
	switch pat.Kind {
	case ir.PatWildcard:
		fm.b.WriteString("_")
	case ir.PatVar:
		fm.b.WriteString(pat.Name)
	case ir.PatConst:
		fm.writeExprInline(pat.Const)
	case ir.PatRange:
		fm.writeExprInline(pat.Low)
		fm.b.WriteString("..")
		fm.writeExprInline(pat.High)
	case ir.PatTuple:
		fm.b.WriteByte('(')
		for i, s := range pat.Sub {
			if i > 0 {
				fm.b.WriteString(", ")
			}
			fm.writePattern(s)
		}
		fm.b.WriteByte(')')
	case ir.PatSome:
		fm.b.WriteString("Some(")
		if len(pat.Sub) > 0 {
			fm.writePattern(pat.Sub[0])
		}
		fm.b.WriteByte(')')
	case ir.PatNone:
		fm.b.WriteString("None")
	case ir.PatOk:
		fm.b.WriteString("Ok(")
		if len(pat.Sub) > 0 {
			fm.writePattern(pat.Sub[0])
		}
		fm.b.WriteByte(')')
	case ir.PatErr:
		fm.b.WriteString("Err(")
		if len(pat.Sub) > 0 {
			fm.writePattern(pat.Sub[0])
		}
		fm.b.WriteByte(')')
	case ir.PatJsonPresence:
		switch {
		case pat.JsonState == ir.JsonMissing:
			fm.b.WriteString("Missing")
		case pat.JsonState == ir.JsonNull:
			fm.b.WriteString("Null")
		default:
			fm.b.WriteString("Present")
			if len(pat.Sub) > 0 {
				fm.b.WriteByte('(')
				fm.writePattern(pat.Sub[0])
				fm.b.WriteByte(')')
			}
		}
	case ir.PatRecord:
		fmt.Fprintf(fm.b, "%s {", pat.TypeName)
		for i, fl := range pat.Fields {
			if i > 0 {
				fm.b.WriteString(",")
			}
			fmt.Fprintf(fm.b, " %s: ", fl.Name)
			fm.writePattern(fl.Pattern)
		}
		fm.b.WriteString(" }")
	case ir.PatChoice:
		if pat.TypeName != "" {
			fmt.Fprintf(fm.b, "%s.%s", pat.TypeName, pat.Name)
		} else {
			fm.b.WriteString(pat.Name)
		}
		if len(pat.Sub) > 0 {
			fm.b.WriteByte('(')
			for i, s := range pat.Sub {
				if i > 0 {
					fm.b.WriteString(", ")
				}
				fm.writePattern(s)
			}
			fm.b.WriteByte(')')
		} else if len(pat.Fields) > 0 {
			fm.b.WriteString(" {")
			for i, fl := range pat.Fields {
				if i > 0 {
					fm.b.WriteString(",")
				}
				fmt.Fprintf(fm.b, " %s: ", fl.Name)
				fm.writePattern(fl.Pattern)
			}
			fm.b.WriteString(" }")
		}
	}
}

func formatBudgetInline(bs ir.BudgetSpec) string {
	var parts []string
	if bs.MaxSteps > 0 {
		parts = append(parts, fmt.Sprintf("max_steps %d", bs.MaxSteps))
	}
	if bs.MaxAllocBytes > 0 {
		parts = append(parts, fmt.Sprintf("max_alloc_bytes %d", bs.MaxAllocBytes))
	}
	if bs.MaxCalls > 0 {
		parts = append(parts, fmt.Sprintf("max_calls %d", bs.MaxCalls))
	}
	if bs.MaxOutputBytes > 0 {
		parts = append(parts, fmt.Sprintf("max_output_bytes %d", bs.MaxOutputBytes))
	}
	if bs.MaxWallTimeMS > 0 {
		parts = append(parts, fmt.Sprintf("max_wall_time %d ms", bs.MaxWallTimeMS))
	}
	if bs.MaxPendingTickets > 0 {
		parts = append(parts, fmt.Sprintf("max_pending_tickets %d", bs.MaxPendingTickets))
	}
	return strings.Join(parts, " ")
}

func formatRetryInline(rp ir.RetryPolicy) string {
	var parts []string
	if rp.MaxAttempts > 0 {
		parts = append(parts, fmt.Sprintf("max_attempts %d", rp.MaxAttempts))
	}
	if rp.InitialBackoffMS > 0 {
		parts = append(parts, fmt.Sprintf("initial_backoff %d ms", rp.InitialBackoffMS))
	}
	if rp.MaxBackoffMS > 0 {
		parts = append(parts, fmt.Sprintf("max_backoff %d ms", rp.MaxBackoffMS))
	}
	if rp.Backoff != "" {
		parts = append(parts, fmt.Sprintf("backoff %s", rp.Backoff))
	}
	if rp.IdempotentOnly {
		parts = append(parts, "idempotent_only true")
	}
	return strings.Join(parts, " ")
}

const (
	precLowest  = 0
	precCast    = 10
	precUnary   = 11
	precPostfix = 12
	precAtom    = 13
)

func (fm *formatter) writeExprPrec(e Expr, minPrec int) {
	if exprPrec(e) < minPrec {
		fm.b.WriteByte('(')
		fm.writeExprInline(e)
		fm.b.WriteByte(')')
		return
	}
	fm.writeExprInline(e)
}

func exprPrec(e Expr) int {
	switch x := e.(type) {
	case *BinaryExpr:
		return binOpPrec(x.Op)
	case *CastExpr:
		return precCast
	case *UnaryExpr:
		return precUnary
	case *PropagateExpr, *FieldExpr, *TupleIndexExpr, *CallExpr:
		return precPostfix
	case *UnitLitExpr, *BoolLitExpr, *IntLitExpr, *FloatLitExpr, *StringLitExpr, *BytesLitExpr,
		*IdentExpr, *TupleLitExpr, *SeqLitExpr, *RecordLitExpr, *BlockValueExpr, *JsonLitExpr,
		*CheckpointExpr, *RestoreExpr, *ReconcileExpr, *CancelExpr, *ContinueExpr:
		return precAtom
	default:
		return precLowest
	}
}

func binOpPrec(op string) int {
	switch op {
	case "||":
		return 1
	case "&&":
		return 2
	case "|":
		return 3
	case "^":
		return 4
	case "&":
		return 5
	case "==", "!=", "<", "<=", ">", ">=":
		return 6
	case "<<", ">>":
		return 7
	case "+", "-":
		return 8
	case "*", "/", "%":
		return 9
	default:
		return 10
	}
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
