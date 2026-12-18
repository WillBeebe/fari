package syntax

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// FormatLossless reconstructs the exact original source bytes from f.Tokens,
// preserving all comments, whitespace, and trailing trivia byte-for-byte.
func FormatLossless(f *spec.File) []byte {
	if f == nil {
		return nil
	}
	var buf bytes.Buffer
	if f.Source != nil {
		buf.Grow(len(f.Source.Bytes))
	}
	for _, tok := range f.Tokens {
		buf.WriteString(tok.Leading)
		buf.WriteString(tok.Raw)
	}
	return buf.Bytes()
}

// FormatCanonical renders f in a deterministic canonical Fari 4 surface form.
func FormatCanonical(f *spec.File) string {
	if f == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("fari 4\n")
	for _, d := range f.Decls {
		b.WriteByte('\n')
		formatDecl(&b, d)
	}
	if len(f.Stmts) > 0 {
		b.WriteByte('\n')
		for _, st := range f.Stmts {
			formatStmt(&b, st, 0)
		}
	}
	return b.String()
}

func indent(b *strings.Builder, level int) {
	for i := 0; i < level; i++ {
		b.WriteString("    ")
	}
}

func formatIdentOrQuote(b *strings.Builder, s string) {
	if isPlainIdent(s) {
		b.WriteString(s)
		return
	}
	fmt.Fprintf(b, "%q", s)
}

func isPlainIdent(s string) bool {
	if len(s) == 0 || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentCont(s[i]) {
			return false
		}
	}
	return true
}

func formatDecl(b *strings.Builder, d spec.Decl) {
	switch d := d.(type) {
	case *spec.ImportDecl:
		fmt.Fprintf(b, "import %q", d.Path)
		if d.Alias != "" {
			fmt.Fprintf(b, " as %s", d.Alias)
		}
		if d.Hash != "" {
			fmt.Fprintf(b, " %q", d.Hash)
		}
		b.WriteByte('\n')

	case *spec.TypeDecl:
		if d.Export {
			b.WriteString("export ")
		}
		if d.Opaque {
			b.WriteString("opaque ")
		} else {
			b.WriteString("type ")
		}
		b.WriteString(d.Name)
		formatBinders(b, d.Params)
		b.WriteString(" = ")
		formatType(b, d.Body)
		formatDerives(b, d.Derives)
		b.WriteByte('\n')

	case *spec.RecordDecl:
		if d.Export {
			b.WriteString("export ")
		}
		b.WriteString("record ")
		b.WriteString(d.Name)
		formatBinders(b, d.Params)
		formatDerives(b, d.Derives)
		b.WriteByte('\n')
		for _, f := range d.Fields {
			indent(b, 1)
			b.WriteString(f.Name)
			b.WriteString(" : ")
			formatType(b, f.Type)
			b.WriteByte('\n')
		}
		b.WriteString("end\n")

	case *spec.ChoiceDecl:
		if d.Export {
			b.WriteString("export ")
		}
		b.WriteString("choice ")
		b.WriteString(d.Name)
		formatBinders(b, d.Params)
		formatDerives(b, d.Derives)
		b.WriteByte('\n')
		for _, v := range d.Variants {
			indent(b, 1)
			b.WriteString(v.Name)
			if len(v.Payload) > 0 {
				b.WriteByte('(')
				for i, pay := range v.Payload {
					if i > 0 {
						b.WriteString(", ")
					}
					if pay.Name != "" {
						b.WriteString(pay.Name)
						b.WriteString(": ")
					}
					formatType(b, pay.Type)
				}
				b.WriteByte(')')
			}
			if v.Returns != nil {
				b.WriteString(" returns ")
				formatType(b, v.Returns)
			}
			b.WriteByte('\n')
		}
		b.WriteString("end\n")

	case *spec.ProtocolDecl:
		if d.Export {
			b.WriteString("export ")
		}
		b.WriteString("protocol ")
		b.WriteString(d.Name)
		formatBinders(b, d.Params)
		if len(d.Roles) > 0 {
			b.WriteString(" roles ")
			b.WriteString(strings.Join(d.Roles, " "))
		}
		b.WriteByte('\n')
		for _, tr := range d.Transitions {
			indent(b, 1)
			if tr.Deadline {
				fmt.Fprintf(b, "%s deadline %s\n", tr.From, tr.To)
			} else {
				fmt.Fprintf(b, "%s %s -> %s %s", tr.From, tr.Sender, tr.Receiver, tr.Act)
				if tr.Payload != nil {
					b.WriteByte(' ')
					formatType(b, tr.Payload)
				}
				if tr.RefName != "" {
					fmt.Fprintf(b, " @%s", tr.RefName)
				}
				fmt.Fprintf(b, " %s\n", tr.To)
			}
		}
		if len(d.Terminals) > 0 {
			indent(b, 1)
			b.WriteString("terminal ")
			b.WriteString(strings.Join(d.Terminals, " "))
			b.WriteByte('\n')
		}
		b.WriteString("end\n")

	case *spec.RefrainDecl:
		if d.Export {
			b.WriteString("export ")
		}
		if d.IsDecision {
			b.WriteString("decision ")
		} else {
			b.WriteString("refrain ")
		}
		b.WriteString(d.Name)
		formatBinders(b, d.Params)
		b.WriteByte('(')
		for i, a := range d.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(a.Name)
			b.WriteString(": ")
			formatType(b, a.Type)
		}
		b.WriteString(") -> ")
		formatType(b, d.Ret)
		if d.Effects != nil {
			b.WriteString(" ! ")
			formatEffectRow(b, d.Effects)
		}
		if len(d.Where) > 0 {
			b.WriteString(" where ")
			for i, w := range d.Where {
				if i > 0 {
					b.WriteString(", ")
				}
				formatPredicate(b, w)
			}
		}
		if d.Depth != nil {
			b.WriteString(" depth ")
			formatNat(b, d.Depth)
		}
		b.WriteByte('\n')
		for _, st := range d.Body {
			formatStmt(b, st, 1)
		}
		b.WriteString("end\n")

	case *spec.InputDecl:
		fmt.Fprintf(b, "input %s : ", d.Name)
		formatType(b, d.Type)
		if d.Default != nil {
			b.WriteString(" = ")
			formatExpr(b, d.Default, 0)
		}
		b.WriteByte('\n')

	case *spec.PoolDecl:
		fmt.Fprintf(b, "pool %s threads %d\n", d.Name, d.Threads)

	case *spec.ActorDecl:
		fmt.Fprintf(b, "actor %s", d.Role)
		if d.Mode != "" {
			fmt.Fprintf(b, " %s", d.Mode)
		}
		if d.Threads > 0 {
			fmt.Fprintf(b, " threads %d", d.Threads)
		}
		if d.Pool != "" {
			fmt.Fprintf(b, " pool %s", d.Pool)
		}
		if d.Count > 0 {
			fmt.Fprintf(b, " count %d", d.Count)
		}
		b.WriteByte('\n')
		for _, h := range d.Handlers {
			indent(b, 1)
			fmt.Fprintf(b, "when %s", h.Act)
			if h.Arg != "" {
				fmt.Fprintf(b, " %s", h.Arg)
			}
			if h.Host {
				b.WriteString(" host")
			}
			b.WriteByte('\n')
			for _, st := range h.Body {
				formatStmt(b, st, 2)
			}
			indent(b, 1)
			b.WriteString("end\n")
		}
		b.WriteString("end\n")

	case *spec.PhrasesDecl:
		fmt.Fprintf(b, "phrases %s\n", d.Name)
		for _, item := range d.Items {
			indent(b, 1)
			fmt.Fprintf(b, "%q\n", item)
		}
		b.WriteString("end\n")
	}
}

func formatBinder(b *strings.Builder, bd spec.BinderAST) {
	b.WriteString(bd.Name)
	b.WriteString(": ")
	b.WriteString(bd.Kind.Name)
	if bd.Kind.Protocol != "" {
		fmt.Fprintf(b, "<%s>", bd.Kind.Protocol)
	}
}

func formatBinders(b *strings.Builder, bs []spec.BinderAST) {
	if len(bs) == 0 {
		return
	}
	b.WriteByte('<')
	for i, bd := range bs {
		if i > 0 {
			b.WriteString(", ")
		}
		formatBinder(b, bd)
	}
	b.WriteByte('>')
}

func formatDerives(b *strings.Builder, derives []string) {
	if len(derives) == 0 {
		return
	}
	b.WriteString(" derives ")
	b.WriteString(strings.Join(derives, ", "))
}

func formatEffectRow(b *strings.Builder, er *spec.EffectRowAST) {
	if er == nil {
		return
	}
	if er.Var != "" {
		b.WriteString(er.Var)
		return
	}
	b.WriteByte('{')
	for i, it := range er.Items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(it.Kind)
		if it.Index != "" {
			fmt.Fprintf(b, "<%s>", it.Index)
		}
	}
	if er.Tail != "" {
		if len(er.Items) > 0 {
			b.WriteString(", ")
		}
		b.WriteString("..")
		b.WriteString(er.Tail)
	}
	b.WriteByte('}')
}

func formatPredicate(b *strings.Builder, pr spec.PredicateAST) {
	if pr.Name != "" {
		b.WriteString(pr.Name)
		b.WriteByte('(')
		for i, a := range pr.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			formatStaticArg(b, a)
		}
		b.WriteByte(')')
		return
	}
	formatNat(b, pr.Left)
	fmt.Fprintf(b, " %s ", pr.Op)
	formatNat(b, pr.Right)
}

func natPrec(n *spec.NatAST) int {
	if n == nil {
		return 3
	}
	switch n.Op {
	case "+", "-":
		return 1
	case "*":
		return 2
	default:
		return 3
	}
}

func formatNat(b *strings.Builder, n *spec.NatAST) {
	if n == nil {
		return
	}
	switch n.Op {
	case "const", "var":
		b.WriteString(n.Value)
	case "len":
		fmt.Fprintf(b, "len(%s)", n.Value)
	default:
		myPrec := natPrec(n)
		if natPrec(n.Left) < myPrec {
			b.WriteByte('(')
			formatNat(b, n.Left)
			b.WriteByte(')')
		} else {
			formatNat(b, n.Left)
		}
		fmt.Fprintf(b, " %s ", n.Op)
		if natPrec(n.Right) <= myPrec {
			b.WriteByte('(')
			formatNat(b, n.Right)
			b.WriteByte(')')
		} else {
			formatNat(b, n.Right)
		}
	}
}

func formatStaticArg(b *strings.Builder, a spec.StaticArgAST) {
	switch {
	case a.Type != nil:
		formatType(b, a.Type)
	case a.Nat != nil:
		formatNat(b, a.Nat)
	case a.Effects != nil:
		formatEffectRow(b, a.Effects)
	default:
		b.WriteString(a.Raw)
	}
}

func formatType(b *strings.Builder, t spec.TypeExpr) {
	if t == nil {
		return
	}
	switch t := t.(type) {
	case *spec.NamedTypeExpr:
		if t.Module != "" {
			b.WriteString(t.Module)
			b.WriteByte('.')
		}
		b.WriteString(t.Name)
		if len(t.Args) > 0 {
			b.WriteByte('<')
			for i, a := range t.Args {
				if i > 0 {
					b.WriteByte(',')
				}
				formatStaticArg(b, a)
			}
			b.WriteByte('>')
		}
	case *spec.TupleTypeExpr:
		b.WriteByte('(')
		for i, e := range t.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			formatType(b, e)
		}
		b.WriteByte(')')
	case *spec.RecordTypeExpr:
		b.WriteByte('{')
		for i, f := range t.Fields {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(f.Name)
			b.WriteString(": ")
			formatType(b, f.Type)
		}
		if t.Tail != "" {
			if len(t.Fields) > 0 {
				b.WriteString(", ")
			}
			b.WriteString("..")
			b.WriteString(t.Tail)
		}
		b.WriteByte('}')
	case *spec.FnTypeExpr:
		if t.Once {
			b.WriteString("Once(")
		} else {
			b.WriteString("Fn(")
		}
		for i, p := range t.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			formatType(b, p)
		}
		b.WriteString(") -> ")
		formatType(b, t.Ret)
		if t.Effects != nil {
			b.WriteString(" ! ")
			formatEffectRow(b, t.Effects)
		}
	case *spec.ExistsTypeExpr:
		b.WriteString("exists ")
		formatBinder(b, t.Binder)
		if len(t.Where) > 0 {
			b.WriteString(" where ")
			for i, w := range t.Where {
				if i > 0 {
					b.WriteString(", ")
				}
				formatPredicate(b, w)
			}
		}
		b.WriteString(" . ")
		formatType(b, t.Body)
	case *spec.LabeledTypeExpr:
		formatType(b, t.Inner)
		b.WriteString(" @ ")
		if len(t.Label.Readers) == 1 {
			b.WriteString(t.Label.Readers[0])
		} else {
			b.WriteByte('{')
			b.WriteString(strings.Join(t.Label.Readers, ", "))
			b.WriteByte('}')
		}
	}
}

func formatStmt(b *strings.Builder, st spec.Stmt, level int) {
	if st == nil {
		return
	}
	indent(b, level)
	switch st := st.(type) {
	case *spec.BindStmt:
		switch st.Pattern.(type) {
		case *spec.WildPat, *spec.VarPat, *spec.TuplePat:
		default:
			b.WriteString("let ")
		}
		formatPattern(b, st.Pattern)
		if st.Type != nil {
			b.WriteString(" : ")
			formatType(b, st.Type)
		}
		b.WriteString(" = ")
		formatExpr(b, st.Value, level)
		b.WriteByte('\n')

	case *spec.ReturnStmt:
		b.WriteString("return")
		if st.Value != nil {
			b.WriteByte(' ')
			formatExpr(b, st.Value, level)
		}
		b.WriteByte('\n')

	case *spec.BreakStmt:
		b.WriteString("break")
		if st.Label != "" {
			b.WriteByte(' ')
			b.WriteString(st.Label)
		}
		b.WriteByte('\n')

	case *spec.ExprStmt:
		formatExpr(b, st.Expr, level)
		b.WriteByte('\n')

	case *spec.IfStmt:
		b.WriteString("if ")
		formatExpr(b, st.Cond, level)
		b.WriteByte('\n')
		for _, s := range st.Then {
			formatStmt(b, s, level+1)
		}
		if len(st.Else) > 0 {
			indent(b, level)
			b.WriteString("else\n")
			for _, s := range st.Else {
				formatStmt(b, s, level+1)
			}
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.RepeatStmt:
		b.WriteString("repeat ")
		if st.Label != "" {
			b.WriteString(st.Label)
			b.WriteByte(' ')
		}
		formatNat(b, st.Count)
		b.WriteByte('\n')
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.EncoreStmt:
		fmt.Fprintf(b, "encore %d\n", st.Retries)
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		if st.ErrVar != "" || len(st.Handler) > 0 {
			indent(b, level)
			b.WriteString("recourse")
			if st.ErrVar != "" {
				fmt.Fprintf(b, " as %s", st.ErrVar)
			}
			b.WriteByte('\n')
			for _, s := range st.Handler {
				formatStmt(b, s, level+1)
			}
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.RecourseHandlerStmt:
		errVar := st.ErrVar
		if errVar == "" {
			errVar = "_"
		}
		fmt.Fprintf(b, "recourse as %s", errVar)
		for _, c := range st.Codes {
			b.WriteByte(' ')
			formatIdentOrQuote(b, c)
		}
		b.WriteByte('\n')
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		for _, s := range st.Handler {
			formatStmt(b, s, level+1)
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.RecourseNoteStmt:
		b.WriteString("recourse ")
		formatExpr(b, st.Value, level)
		b.WriteByte('\n')

	case *spec.UsingStmt:
		fmt.Fprintf(b, "using %s = ", st.Name)
		formatExpr(b, st.Value, level)
		b.WriteByte('\n')
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.ScopeStmt:
		fmt.Fprintf(b, "scope %s", st.ScopeVar)
		if st.Issuer != nil {
			b.WriteString(" by ")
			formatExpr(b, st.Issuer, level)
		}
		b.WriteByte('\n')
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.OpenStmt:
		b.WriteString("open ")
		formatExpr(b, st.Target, level)
		fmt.Fprintf(b, " as (%s, %s)\n", st.Static, st.Binding)
		for _, s := range st.Body {
			formatStmt(b, s, level+1)
		}
		indent(b, level)
		b.WriteString("end\n")

	case *spec.ExpectStmt:
		b.WriteString("expect ")
		formatExpr(b, st.Cond, level)
		if st.Code != "" {
			b.WriteByte(' ')
			formatIdentOrQuote(b, st.Code)
		}
		b.WriteByte('\n')

	case *spec.ServeStmt:
		b.WriteString("serve ")
		formatIdentOrQuote(b, st.Route)
		b.WriteByte(' ')
		formatExpr(b, st.Value, level)
		b.WriteByte('\n')

	case *spec.RulingStmt:
		b.WriteString(st.Kind)
		if st.Payload != nil {
			b.WriteByte(' ')
			formatExpr(b, st.Payload, level)
		}
		if st.Reason != nil {
			b.WriteString(" because ")
			formatExpr(b, st.Reason, level)
		}
		b.WriteByte('\n')

	case *spec.RestStmt:
		b.WriteString("rest\n")

	case *spec.FailStmt:
		b.WriteString("fail ")
		formatIdentOrQuote(b, st.Code)
		if st.Message != nil {
			b.WriteByte(' ')
			formatExpr(b, st.Message, level)
		}
		b.WriteByte('\n')

	case *spec.FrameStmt:
		if st.Target != "" {
			fmt.Fprintf(b, "%s = ", st.Target)
		}
		formatFrame(b, st.Sender, st.Kind, st.Glyphs, st.Payload, st.RefScope, st.Ref, level)
		b.WriteByte('\n')
	}
}

func formatFrame(b *strings.Builder, sender, kind string, glyphs []uint16, payload spec.Expr, refScope, ref string, level int) {
	fmt.Fprintf(b, "%s <%s>", sender, kind)
	for _, g := range glyphs {
		fmt.Fprintf(b, "<%02d>", g)
	}
	if payload != nil {
		b.WriteByte(' ')
		formatExprWithMinPrec(b, payload, level, 8)
	}
	if ref != "" {
		if refScope != "" {
			fmt.Fprintf(b, " @%s.%s", refScope, ref)
		} else {
			fmt.Fprintf(b, " @%s", ref)
		}
	}
}

func binPrec(op string) int {
	switch op {
	case "or":
		return 1
	case "and":
		return 2
	case "prefer":
		return 3
	case "==", "!=", "<", "<=", ">", ">=", "contains":
		return 4
	case "+", "-":
		return 5
	case "*", "/", "mod", "percent_of":
		return 6
	default:
		return 4
	}
}

func exprPrec(e spec.Expr) int {
	switch e := e.(type) {
	case *spec.BinaryExpr:
		return binPrec(e.Op)
	case *spec.UnaryExpr:
		return 7
	case *spec.FieldAccessExpr, *spec.CallExpr:
		return 8
	case *spec.IfExpr, *spec.ClosureExpr, *spec.OpenExpr, *spec.FrameExpr, *spec.SendActorExpr:
		return 0
	default:
		return 9
	}
}

func formatExprWithMinPrec(b *strings.Builder, e spec.Expr, level, minPrec int) {
	if e == nil {
		return
	}
	if exprPrec(e) < minPrec {
		b.WriteByte('(')
		formatExpr(b, e, level)
		b.WriteByte(')')
		return
	}
	formatExpr(b, e, level)
}

func formatExpr(b *strings.Builder, e spec.Expr, level int) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *spec.IdentExpr:
		if e.Prefix != 0 {
			b.WriteByte(e.Prefix)
		}
		b.WriteString(e.Name)

	case *spec.QualIdentExpr:
		fmt.Fprintf(b, "%s.%s", e.Qualifier, e.Name)

	case *spec.IntLitExpr:
		b.WriteString(e.Raw)
		b.WriteString(e.Suffix)

	case *spec.BoolLitExpr:
		b.WriteString(strconv.FormatBool(e.Value))

	case *spec.StringLitExpr:
		fmt.Fprintf(b, "%q", e.Value)

	case *spec.GlyphWordExpr:
		for _, g := range e.Glyphs {
			fmt.Fprintf(b, "<%02d>", g)
		}

	case *spec.UnitLitExpr:
		b.WriteString("()")

	case *spec.TupleExpr:
		b.WriteByte('(')
		for i, el := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			formatExpr(b, el, level)
		}
		b.WriteByte(')')

	case *spec.ListExpr:
		b.WriteByte('[')
		for i, el := range e.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			formatExpr(b, el, level)
		}
		b.WriteByte(']')

	case *spec.RecordExpr:
		if e.TypeName != "" {
			b.WriteString(e.TypeName)
			b.WriteByte(' ')
		}
		b.WriteByte('{')
		for i, f := range e.Fields {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(f.Name)
			b.WriteString(": ")
			formatExpr(b, f.Value, level)
		}
		if e.Spread != nil {
			if len(e.Fields) > 0 {
				b.WriteString(", ")
			}
			b.WriteString("..")
			formatExpr(b, e.Spread, level)
		}
		b.WriteByte('}')

	case *spec.FieldAccessExpr:
		formatExprWithMinPrec(b, e.Target, level, 8)
		b.WriteByte('.')
		b.WriteString(e.Field)

	case *spec.CallExpr:
		formatExprWithMinPrec(b, e.Callee, level, 8)
		if len(e.TypeArgs) > 0 {
			b.WriteString("::<")
			for i, a := range e.TypeArgs {
				if i > 0 {
					b.WriteByte(',')
				}
				formatStaticArg(b, a)
			}
			b.WriteByte('>')
		}
		b.WriteByte('(')
		for i, a := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			formatExpr(b, a, level)
		}
		for i, na := range e.NamedArgs {
			if i > 0 || len(e.Args) > 0 {
				b.WriteString(", ")
			}
			b.WriteString(na.Name)
			b.WriteString(": ")
			formatExpr(b, na.Value, level)
		}
		b.WriteByte(')')

	case *spec.UnaryExpr:
		b.WriteString(e.Op)
		if e.Op != "-" {
			b.WriteByte(' ')
		}
		formatExprWithMinPrec(b, e.Expr, level, 7)

	case *spec.BinaryExpr:
		myPrec := binPrec(e.Op)
		formatExprWithMinPrec(b, e.Left, level, myPrec)
		if e.Op == "percent_of" {
			if lit, ok := e.Left.(*spec.IntLitExpr); ok && lit.Suffix == "%" {
				b.WriteString(" of ")
			} else {
				b.WriteString(" percent of ")
			}
		} else {
			fmt.Fprintf(b, " %s ", e.Op)
		}
		formatExprWithMinPrec(b, e.Right, level, myPrec+1)

	case *spec.IfExpr:
		b.WriteString("if ")
		formatExpr(b, e.Cond, level)
		b.WriteString(" then ")
		formatExpr(b, e.Then, level)
		if e.Else != nil {
			b.WriteString(" else ")
			formatExpr(b, e.Else, level)
		}

	case *spec.MatchExpr:
		b.WriteString("match ")
		for i, sc := range e.Scrutinees {
			if i > 0 {
				b.WriteString(" | ")
			}
			formatExpr(b, sc, level)
		}
		b.WriteByte('\n')
		for _, arm := range e.Arms {
			indent(b, level+1)
			for i, pat := range arm.Patterns {
				if i > 0 {
					b.WriteString(" | ")
				}
				formatPattern(b, pat)
			}
			if arm.Guard != nil {
				b.WriteString(" if ")
				formatExpr(b, arm.Guard, level+1)
			}
			b.WriteString(" -> ")
			if arm.Body != nil {
				formatExpr(b, arm.Body, level+1)
				b.WriteByte('\n')
			} else if len(arm.Stmts) > 0 {
				formatStmt(b, arm.Stmts[0], 0)
			} else {
				b.WriteString("()\n")
			}
		}
		indent(b, level)
		b.WriteString("end")

	case *spec.ClosureExpr:
		if e.Once {
			b.WriteString("once(")
		} else {
			b.WriteString("fn(")
		}
		for i, p := range e.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(p.Name)
			if p.Type != nil {
				b.WriteString(": ")
				formatType(b, p.Type)
			}
		}
		b.WriteByte(')')
		if e.Ret != nil {
			b.WriteString(" -> ")
			formatType(b, e.Ret)
		}
		if e.Effects != nil {
			b.WriteString(" ! ")
			formatEffectRow(b, e.Effects)
		}
		if len(e.Stmts) > 0 || e.Body == nil {
			b.WriteByte('\n')
			for _, s := range e.Stmts {
				formatStmt(b, s, level+1)
			}
			indent(b, level)
			b.WriteString("end")
		} else {
			b.WriteString(" -> ")
			formatExpr(b, e.Body, level)
		}

	case *spec.PackExpr:
		b.WriteString("pack(")
		formatStaticArg(b, e.Witness)
		b.WriteString(", ")
		formatExpr(b, e.Value, level)
		b.WriteByte(')')

	case *spec.OpenExpr:
		b.WriteString("open ")
		formatExpr(b, e.Target, level)
		fmt.Fprintf(b, " as (%s, %s) in ", e.Static, e.Binding)
		formatExpr(b, e.Body, level)

	case *spec.FrameExpr:
		formatFrame(b, e.Sender, e.Kind, e.Glyphs, e.Payload, "", e.Ref, level)

	case *spec.AscribeExpr:
		b.WriteByte('(')
		formatExpr(b, e.Expr, level)
		b.WriteString(" : ")
		formatType(b, e.Type)
		b.WriteByte(')')

	case *spec.PreviousExpr:
		b.WriteString("previous")
		if e.Sender != "" {
			b.WriteByte(' ')
			b.WriteString(e.Sender)
		}

	case *spec.SendActorExpr:
		b.WriteString("send ")
		formatExpr(b, e.Target, level)
		if e.Act != "" {
			b.WriteByte(' ')
			b.WriteString(e.Act)
		}
		if e.Payload != nil {
			b.WriteByte(' ')
			formatExpr(b, e.Payload, level)
		}

	case *spec.AwaitExpr:
		b.WriteString(e.Kind)
		b.WriteByte('(')
		formatExpr(b, e.Target, level)
		if e.Timeout != nil {
			b.WriteString(", ")
			formatExpr(b, e.Timeout, level)
		}
		b.WriteByte(')')

	case *spec.TallyExpr:
		b.WriteString(e.Op)
		b.WriteByte('(')
		formatExpr(b, e.Target, level)
		if e.Word != nil {
			b.WriteString(", ")
			formatExpr(b, e.Word, level)
		}
		if e.Quorum != nil {
			b.WriteString(", ")
			formatExpr(b, e.Quorum, level)
		}
		b.WriteByte(')')
	}
}

func formatPattern(b *strings.Builder, pat spec.Pattern) {
	if pat == nil {
		return
	}
	switch pat := pat.(type) {
	case *spec.WildPat:
		b.WriteByte('_')
	case *spec.VarPat:
		b.WriteString(pat.Name)
	case *spec.LitPat:
		formatExpr(b, pat.Expr, 0)
	case *spec.RangePat:
		formatExpr(b, pat.Low, 0)
		b.WriteString("..")
		formatExpr(b, pat.High, 0)
	case *spec.ContainsPat:
		fmt.Fprintf(b, "contains %s", pat.SetName)
	case *spec.CtorPat:
		if pat.Qualifier != "" {
			fmt.Fprintf(b, "%s.", pat.Qualifier)
		}
		b.WriteString(pat.Name)
		if len(pat.Args) > 0 {
			b.WriteByte('(')
			for i, a := range pat.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				formatPattern(b, a)
			}
			b.WriteByte(')')
		}
	case *spec.TuplePat:
		b.WriteByte('(')
		for i, el := range pat.Elems {
			if i > 0 {
				b.WriteString(", ")
			}
			formatPattern(b, el)
		}
		b.WriteByte(')')
	}
}
