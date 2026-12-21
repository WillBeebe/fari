package fari5

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
)

// GoLibrary emits a pure actor plus an Open function for a live host.
func (p *Program) GoLibrary(pkg string) ([]byte, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" || pkg == "main" {
		return nil, fmt.Errorf("F5-TARGET: expected an importable Go package name, got %q", pkg)
	}
	return p.emitGo(pkg, false)
}

// GoExecutable reads a bounded offline replay from stdin.
func (p *Program) GoExecutable() ([]byte, error) { return p.emitGo("conversation", true) }

func (p *Program) emitGo(pkg string, main bool) ([]byte, error) {
	mod := *p.module
	mod.Interface.SourceDigest = p.raw
	data, d := codegen.EmitAsyncGo(&mod, pkg)
	if d != nil {
		return nil, d
	}
	data = bytes.Replace(data, []byte("from Fari source 4."), []byte("from Fari source 5."), 1)
	data = bytes.Replace(data, []byte("digest of the Fari 4 source."), []byte("digest of the Fari 5 source."), 1)
	imports := "import (\n\"github.com/WillBeebe/fari/wire/fari5/runtime\"\n"
	if main {
		data = bytes.Replace(data, []byte("package conversation\n"), []byte("package main\n"), 1)
		imports += "\"os\"\n"
	}
	b := bytes.NewBuffer(bytes.Replace(data, []byte("import (\n"), []byte(imports), 1))
	fmt.Fprintf(b, "\n// InterfaceSHA256 pins the conversation contract, including effects and limits.\nconst InterfaceSHA256 = %q\n", p.public)
	c := p.contract
	fmt.Fprintf(b, `
// Contract returns a fresh description of the host requirements.
func Contract() runtime.Contract {
    return runtime.Contract{
        Name:%q,Clock:%q,Audience:%q,Events:%d,Bytes:%d,DeadlineMS:%d,Recording:%t,
        Tracks:[]runtime.Track{
`, c.Name, c.Clock, c.Audience, c.Events, c.Bytes, c.DeadlineMS, c.Recording)
	emitFields(b, c.Tracks)
	b.WriteString("},\nMappings:[]runtime.Mapping{\n")
	emitFields(b, c.Mappings)
	b.WriteString("},\nJoins:[]runtime.Join{\n")
	emitFields(b, c.Joins)
	b.WriteString("},\nMeasures:[]runtime.Measure{\n")
	emitFields(b, c.Measures)
	b.WriteString(`},
    }
}

// Admit converts a projected event into the checked actor input.
func Admit(v runtime.Event)(Event,error){
    if len(v.Values)!=`)
	fmt.Fprint(b, len(c.Measures))
	b.WriteString(` {return Event{}, ErrInvalidEvent}
    return NewEvent(v.Epoch,v.Revision,v.Receipt,v.Worker,v.Request,v.Failed,v.Changed,v.Finished,v.Cancelled,v.Valid`)
	for i, m := range c.Measures {
		field := "Number"
		if m.Op == "text" {
			field = "Text"
		}
		fmt.Fprintf(b, ",v.Values[%d].%s", i, field)
	}
	b.WriteString(`)
}

// OutcomeOf reads the receipts and decision of one pure transition.
func OutcomeOf(step Step) (runtime.Outcome,error){
    r:=step.Reply()
    out:=runtime.Outcome{Status:r.Status(), Receipt:r.Receipt(), Effect:r.Effect()}
    switch r.Verdict(){
    case VerdictYes: out.Verdict="yes"
    case VerdictNo: out.Verdict="no"
    case VerdictAbstain: out.Verdict="abstain"
    default: return runtime.Outcome{},ErrInvalidEvent
    }
`)
	for i := 1; i <= c.WorkerCount(); i++ {
		fmt.Fprintf(b, `    job%[1]d:=step.State().Job%[1]d()
    out.Jobs=append(out.Jobs,runtime.Ticket{Request:job%[1]d.Request(),Response:job%[1]d.Response(),Failed:job%[1]d.Failed(),Retired:job%[1]d.Retired()})
`, i)
	}
	b.WriteString(`    return out,nil
}

// Open binds a fresh checked session to grants supplied by the host.
func Open(b runtime.Binding) (*runtime.Session,error) {
    state,err:=Initial(b.Epoch)
    if err!=nil{return nil,err}
    return runtime.Bind(Contract(),b,func(v runtime.Event)(runtime.Outcome,error){
        e,err:=Admit(v)
        if err!=nil{return runtime.Outcome{},err}
        step,err:=NextTurn(state,e)
        if err!=nil{return runtime.Outcome{},err}
        state=step.State()
        return OutcomeOf(step)
    })
}
`)
	if main {
		b.WriteString(`
func main(){
    if err:=runtime.Replay(os.Stdin,os.Stdout,Open);err!=nil{
        fmt.Fprintln(os.Stderr,err)
        os.Exit(1)
    }
}
`)
	}
	return format.Source(b.Bytes())
}

// The enclosing slice fixes the element type. Elide its package qualifier.
func emitFields[T any](b *bytes.Buffer, rows []T) {
	for _, v := range rows {
		fmt.Fprintf(b, "%s,\n", strings.TrimPrefix(fmt.Sprintf("%#v", v), fmt.Sprintf("%T", v)))
	}
}
