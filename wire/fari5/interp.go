package fari5

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5/plan"
)

// Reference supplies a pure, serial interpreter for simulated admitted
// events. Bind it with runtime.Bind to replay the host admission checks.
func (p *Program) Reference(epoch uint64) (plan.Contract, plan.Transition, error) {
	a, err := p.initial(epoch)
	if err != nil {
		return plan.Contract{}, nil, err
	}
	return p.contract.Clone(), a.turn, nil
}

type interpreter struct {
	p     *Program
	state interp.Value
}

func (p *Program) initial(epoch uint64) (*interpreter, error) {
	r, err := interp.Eval(p.module, "initial", []interp.Value{interp.UintVal(epoch)}, interp.DefaultConfig())
	if err != nil {
		return nil, err
	}
	if r.Exit.Tag != spec.ExitNormal || r.Value.Kind != interp.ValRecord {
		return nil, fmt.Errorf("F5-ACTOR: invalid initial state")
	}
	return &interpreter{p, r.Value}, nil
}

func (a *interpreter) turn(v plan.Event) (plan.Outcome, error) {
	n := a.p.contract.MeasureCount()
	if len(v.Values) != n {
		return plan.Outcome{}, fmt.Errorf("F5-ACTOR: invalid event arity")
	}
	fields := map[string]interp.Value{
		"epoch": interp.UintVal(v.Epoch), "revision": interp.UintVal(v.Revision),
		"receipt": interp.UintVal(v.Receipt), "worker": interp.UintVal(v.Worker),
		"request": interp.UintVal(v.Request), "failed": interp.BoolVal(v.Failed),
		"changed": interp.BoolVal(v.Changed), "finished": interp.BoolVal(v.Finished),
		"cancelled": interp.BoolVal(v.Cancelled), "valid": interp.BoolVal(v.Valid),
	}
	for i := 0; i < n; i++ {
		value := interp.UintVal(v.Values[i].Number)
		if a.p.contract.MeasureIsText(i) {
			value = interp.StringVal(v.Values[i].Text)
		}
		fields[fmt.Sprintf("value%d", i)] = value
	}
	r, err := interp.Eval(a.p.module, "next_turn", []interp.Value{a.state, interp.RecordVal(fields)}, interp.DefaultConfig())
	if err != nil {
		return plan.Outcome{}, err
	}
	if r.Exit.Tag != spec.ExitNormal || r.Value.Kind != interp.ValRecord {
		return plan.Outcome{}, fmt.Errorf("F5-ACTOR: invalid step")
	}
	a.state = r.Value.Fields["state"]
	reply := r.Value.Fields["reply"].Fields
	out := plan.Outcome{Status: reply["status"].Str, Verdict: strings.ToLower(reply["verdict"].Variant), Effect: reply["effect"].Str, Receipt: reply["receipt"].Uint}
	for i := 1; i <= a.p.contract.WorkerCount(); i++ {
		job := a.state.Fields[fmt.Sprintf("job%d", i)].Fields
		out.Jobs = append(out.Jobs, plan.Ticket{Request: job["request"].Uint, Response: job["response"].Uint, Failed: job["failed"].Bool, Retired: job["retired"].Bool})
	}
	return out, nil
}
