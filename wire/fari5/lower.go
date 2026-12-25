package fari5

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari5/plan"
)

// lower builds the decision's signature exclusively from typed projections.
// First check the isolated decision so it cannot name actor state, host
// bookkeeping, or compiler-generated helpers. Then check the complete actor.
func (f *File) lower(c plan.Contract, cache *core.DeclInterfaceCache) (*spec.ModuleIR, error) {
	var params, args []string
	var fields strings.Builder
	if c.IsMillion8() {
		for i, m := range c.Observations.Measures {
			typ := "UInt"
			if c.MeasureIsText(i) {
				typ = fmt.Sprintf("Utf8<0,%d>", c.MeasureMaxBytes(i))
			}
			params = append(params, m.Name+": "+typ)
			fmt.Fprintf(&fields, "    value%d : %s\n", i, typ)
			args = append(args, fmt.Sprintf("e.value%d", i))
		}
	} else {
		for i, m := range c.Measures {
			typ := "UInt"
			if m.Op == "text" {
				for _, t := range c.Tracks {
					if t.ID == m.Track {
						typ = trackType(t)
					}
				}
			}
			params = append(params, m.Name+": "+typ)
			fmt.Fprintf(&fields, "    value%d : %s\n", i, typ)
			args = append(args, fmt.Sprintf("e.value%d", i))
		}
	}
	var b bytes.Buffer
	b.WriteString("fari 4\nchoice Verdict derives Data, Eq\n    Yes\n    No\n    Abstain\nend\n")
	for i := 7; i < f.decision.span.Start.Line; i++ {
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "decision answer(%s) -> Verdict ! {}\n", strings.Join(params, ", "))
	body := b.Len()
	b.Write(f.source.Bytes[f.body:])
	profile := spec.DefaultProfile()
	parsed, diags := syntax.Parse(b.Bytes(), f.source.Name, profile)
	if diags.HasErrors() {
		return nil, f.diagnostic(diags.Err(), body)
	}
	if len(parsed.Decls) != 2 || len(parsed.Stmts) != 0 {
		return nil, f.decision.fail("SYNTAX", "expected one closed decision without other declarations or statements")
	}
	if _, err := fari4.CheckResolved(parsed, profile, nil); err != nil {
		return nil, f.diagnostic(err, body)
	}
	var actorBuf bytes.Buffer
	actorBuf.WriteString("fari 4\n")
	emitActor(&actorBuf, c.WorkerCount(), fields.String(), strings.Join(args, ", "))
	actorName := "<fari5-actor>"
	if f.source.Name == actorName {
		actorName = "<fari5-actor-generated>"
	}
	actorFile, diags := syntax.Parse(actorBuf.Bytes(), actorName, profile)
	if diags.HasErrors() {
		return nil, f.diagnostic(diags.Err(), body)
	}
	b.Write(actorBuf.Bytes()[len("fari 4\n"):])
	closed := &spec.File{
		Source: spec.NewSourceFile(f.source.Name, b.Bytes()),
		Module: parsed.Module,
		Header: parsed.Header,
		Decls:  append(append([]spec.Decl(nil), parsed.Decls...), actorFile.Decls...),
	}
	mod, diags := core.CheckWithImports(closed, fari4.DefaultDeps(), profile, nil, cache)
	if diags.HasErrors() {
		return nil, f.diagnostic(diags.Err(), body)
	}
	if err := fari4.VerifyModule(mod); err != nil {
		return nil, f.diagnostic(err, body)
	}
	if d := codegen.CheckAsyncModule(mod); d != nil {
		return nil, f.diagnostic(d, body)
	}
	return mod, nil
}

func (f *File) diagnostic(err error, body int) error {
	if list, ok := err.(spec.DiagList); ok {
		for _, d := range list {
			f.diagnostic(d, body)
		}
		return list
	}
	d, ok := err.(*spec.Diag)
	if !ok {
		return err
	}
	convert := func(span spec.Span) spec.Span {
		if span.File != f.source.Name || span.Start.Offset < body || span.End.Offset > body+len(f.source.Bytes)-f.body {
			return f.decision.span
		}
		return f.source.SpanOf(f.body+span.Start.Offset-body, f.body+span.End.Offset-body)
	}
	d.Span = convert(d.Span)
	for i := range d.Related {
		d.Related[i].Span = convert(d.Related[i].Span)
	}
	for _, s := range d.Secondary {
		f.diagnostic(s, body)
	}
	return d
}

func (p *Program) Erlang(module string) ([]byte, error) {
	mod := *p.module
	mod.Interface.SourceDigest = p.raw
	out, diag := codegen.EmitAsyncErlang(&mod, module)
	if diag != nil {
		return nil, diag
	}
	return bytes.Replace(out, []byte("from Fari 4."), []byte("from Fari 5."), 1), nil
}

// The number of tickets is static. Each slot can issue one request and
// accept one matching completion. Never pass receipt data to answer.
func emitActor(b *bytes.Buffer, jobs int, fields, args string) {
	var slots, initial, checks, updates, next, pending, ready strings.Builder
	if jobs > 0 {
		b.WriteString(ticket)
	}
	for i := 1; i <= jobs; i++ {
		fmt.Fprintf(&slots, "    job%d : Ticket\n", i)
		fmt.Fprintf(&initial, ", job%d: Ticket(0, 0, false, false)", i)
		fmt.Fprintf(&checks, `    if e.worker == %d and not accepts(s.job%d, e)
        return report(s, "late", Abstain, "none")
    end
`, i, i)
		fmt.Fprintf(&updates, "    let next%d = settle(s.job%d, e, %d)\n", i, i, i)
		fmt.Fprintf(&next, ", job%d: next%d", i, i)
		fmt.Fprintf(&ready, " and next%d.response != 0 and not next%d.failed", i, i)
		fmt.Fprintf(&pending, `    if e.finished and active(next%d)
        return report(s, "late", Abstain, "none")
    end
`, i)
	}
	fmt.Fprintf(b, actor, fields, slots.String(), initial.String(), jobs, checks.String(), updates.String(), pending.String(), next.String(), ready.String(), args)
}

const ticket = `

record Ticket
    request : UInt
    response : UInt
    failed : Bool
    retired : Bool
end

refrain active(t: Ticket) -> Bool ! {}
    return t.request != 0 and t.response == 0 and not t.retired
end

refrain accepts(t: Ticket, e: Event) -> Bool ! {}
    if e.request == 0
        return t.request == 0 and not e.finished and not e.changed and not e.failed
    end
    return active(t) and e.request == t.request
end

refrain settle(t: Ticket, e: Event, slot: UInt) -> Ticket ! {}
    if e.cancelled and active(t)
        return Ticket(t.request, 0, false, true)
    end
    if e.worker != slot
        return t
    end
    if e.request == 0
        return Ticket(e.receipt, 0, false, false)
    end
    return Ticket(t.request, e.receipt, e.failed, false)
end
`

const actor = `

record Event
    epoch : UInt
    revision : UInt
    receipt : UInt
    worker : UInt
    request : UInt
    failed : Bool
    changed : Bool
    finished : Bool
    cancelled : Bool
    valid : Bool
%send

record State
    epoch : UInt
    revision : UInt
    receipt : UInt
    closed : Bool
%send

record Reply
    status : Ascii<1,16>
    verdict : Verdict
    effect : Ascii<1,16>
    receipt : UInt
end

record Step
    state : State
    reply : Reply
end

export refrain initial(epoch: UInt) -> State ! {}
    return State { epoch: epoch, revision: 0, receipt: 0, closed: false%s }
end

refrain report(s: State, status: Ascii<1,16>, verdict: Verdict, effect: Ascii<1,16>) -> Step ! {}
    return Step { state: s, reply: Reply { status: status, verdict: verdict, effect: effect, receipt: s.receipt } }
end

export refrain next_turn(s: State, e: Event) -> Step ! {}
    if s.closed or e.epoch != s.epoch or e.receipt <= s.receipt or e.revision < s.revision
        return report(s, "late", Abstain, "none")
    end
    if e.revision == s.revision and (e.changed or e.finished or e.cancelled)
        return report(s, "late", Abstain, "none")
    end
    if e.worker > %d or (e.worker == 0 and (e.request != 0 or e.failed)) or (e.cancelled and (e.worker != 0 or e.finished))
        return report(s, "late", Abstain, "none")
    end
%s%s%s    let updated = State { epoch: s.epoch, revision: e.revision, receipt: e.receipt, closed: e.finished or e.cancelled%s }
    if e.cancelled
        return report(updated, "cancelled", Abstain, "cancel")
    end
    if e.worker != 0 and e.request == 0
        return report(updated, "waiting", Abstain, "dispatch")
    end
    let effect = if e.worker == 0 then "none" else if e.failed then "fail" else "complete"
    if not e.finished and not e.changed
        return report(updated, "waiting", Abstain, effect)
    end
    let outcome = if e.valid and not e.failed%s then answer(%s) else Abstain
    if e.finished
        return report(updated, if outcome == Abstain then "abstain" else "final", outcome, effect)
    end
    return report(updated, "preview", outcome, effect)
end
`
