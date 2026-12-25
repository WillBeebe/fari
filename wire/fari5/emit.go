package fari5

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari5/plan"
)

// GoLibrary emits a pure actor plus an Open function for a live host.
func (p *Program) GoLibrary(pkg string) ([]byte, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" || pkg == "main" {
		return nil, fmt.Errorf("F5-TARGET: expected an importable Go package name, got %q", pkg)
	}
	return p.emitGo(pkg, false, false)
}

// GoExecutable reads a bounded offline replay from stdin.
func (p *Program) GoExecutable() ([]byte, error) { return p.emitGo("conversation", true, false) }

// GoExecutableUnformatted reads a bounded offline replay from stdin without running go/format.Source.
func (p *Program) GoExecutableUnformatted() ([]byte, error) {
	return p.emitGo("conversation", true, true)
}

func (p *Program) emitGo(pkg string, main, skipFormat bool) ([]byte, error) {
	mod := *p.module
	mod.Interface.SourceDigest = p.raw
	data, d := codegen.EmitAsyncGoUnformatted(&mod, pkg)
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
	b.WriteString("},\n")
	if c.IsMillion8() {
		emitObservations(b, c.Observations)
	}
	b.WriteString(`    }
}

// Admit converts a projected event into the checked actor input.
func Admit(v runtime.Event)(Event,error){
    if len(v.Values)!=`)
	fmt.Fprint(b, c.MeasureCount())
	b.WriteString(` {return Event{}, ErrInvalidEvent}
    return NewEvent(v.Epoch,v.Revision,v.Receipt,v.Worker,v.Request,v.Failed,v.Changed,v.Finished,v.Cancelled,v.Valid`)
	for i := 0; i < c.MeasureCount(); i++ {
		field := "Number"
		if c.MeasureIsText(i) {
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
`)
	if c.IsMillion8() {
		b.WriteString(`
// Open8 binds a fresh checked Million8 observation session to grants supplied by the host.
func Open8(b runtime.ObsBinding) (*runtime.ObsSession,error) {
    state,err:=Initial(b.Epoch)
    if err!=nil{return nil,err}
    return runtime.Bind8(Contract(),b,func(v runtime.Event)(runtime.Outcome,error){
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
    if err:=runtime.Replay8(os.Stdin,os.Stdout,Open8);err!=nil{
        fmt.Fprintln(os.Stderr,err)
        os.Exit(1)
    }
}
`)
		}
	} else {
		b.WriteString(`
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
	}
	if skipFormat {
		return b.Bytes(), nil
	}
	return format.Source(b.Bytes())
}

func emitObservations(b *bytes.Buffer, obs *plan.ObservationPlan) {
	fmt.Fprintf(b, "Observations:&runtime.ObservationPlan{\nCatalog:%q,\nTracks:[]runtime.ObsTrack{\n", obs.Catalog)
	for _, t := range obs.Tracks {
		fmt.Fprintf(b, "{ID:%q,Source:%q,Clock:%q,Schema:%q,SchemaDigest:%q,Domain:%d,Count:%d,MinWords:%d,MaxWords:%d,MaxBytes:%d,Timing:%q,LookaheadFrames:%d},\n",
			t.ID, t.Source, t.Clock, t.Schema, t.SchemaDigest, t.Domain, t.Count, t.MinWords, t.MaxWords, t.MaxBytes, t.Timing, t.LookaheadFrames)
	}
	b.WriteString("},\nJoins:[]runtime.ObsJoin{\n")
	for _, j := range obs.Joins {
		fmt.Fprintf(b, "{Left:%q,Right:%q,Kind:%q},\n", j.Left, j.Right, j.Kind)
	}
	b.WriteString("},\nMeasures:[]runtime.ObsMeasure{\n")
	for _, m := range obs.Measures {
		fmt.Fprintf(b, "{Name:%q,Op:%q,Track:%q,Field:%q,Index:%d,WordIndex:%d,Lane:%d,FlatID:%d,Component:%d,Band:%d,TileX:%d,TileY:%d,ResultKind:%q,Unit:%q,Lower:%d,Upper:%d,MaxBytes:%d},\n",
			m.Name, m.Op, m.Track, m.Field, m.Index, m.WordIndex, m.Lane, m.FlatID, m.Component, m.Band, m.TileX, m.TileY, m.ResultKind, m.Unit, m.Lower, m.Upper, m.MaxBytes)
	}
	b.WriteString("},\n},\n")
}

// The enclosing slice fixes the element type. Elide its package qualifier.
func emitFields[T any](b *bytes.Buffer, rows []T) {
	for _, v := range rows {
		fmt.Fprintf(b, "%s,\n", strings.TrimPrefix(fmt.Sprintf("%#v", v), fmt.Sprintf("%T", v)))
	}
}
