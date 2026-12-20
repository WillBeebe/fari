package codegen

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

// emitMachine uses the same checked decision as the pure Go backend. The
// browser's case table is deliberately not used to implement Update, so
// running both hosts on one event sequence tests the independent lowerings.
func (e *htmlEmitter) emitMachine(m *surface.Machine) error {
	state, ok := e.choices[m.State]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine state %s", m.State)
	}
	decision, ok := e.refrains[m.Update]
	if !ok || !decision.IsDecision || len(decision.Args) != 2 {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "expected a two-argument machine decision %q", m.Update)
	}
	stateName := exportIdent(m.State)
	tag, ok := m.Initial["tag"].(string)
	if !ok || tag == "" {
		return spec.NewDiag(spec.ErrTarget, state.Span, "missing initial state tag")
	}
	// The frontend proves that the initial variant has no payload. A closed
	// enum is represented by the tag itself; other choices are tagged structs.
	e.line("// InitialState starts a fresh, independent machine.")
	if isNullaryChoice(state) {
		e.line("func InitialState() %s {return %s%s}", stateName, stateName, exportIdent(tag))
	} else {
		e.line("func InitialState() %s {return %s{tag:%sTag%s}}", stateName, stateName, stateName, exportIdent(tag))
	}
	e.machineLocals = true
	defer func() { e.machineLocals = false }()
	if d := e.emitRefrainNamed(decision, "f4Transition"); d != nil {
		return d
	}
	e.line("// Update evaluates a single event without modifying the supplied state or presenting a frame.")
	e.line("func Update(state %s, event %s) (%s,error) {", stateName, e.intent, stateName)
	// Static bounds cover every state/event variant. The library decision
	// validates each field's type and length, even in wildcard arms. Check
	// the extra HTML text constraints without JSON round-trips on each event.
	e.emitMachineTextCheck(state, "state", stateName)
	e.emitMachineTextCheck(e.choices[e.intentDef], "event", stateName)
	e.line("return f4Transition(state,event)}")
	e.emitMachineDecoder("State", stateName)
	e.emitMachineDecoder("Intent", e.intent)
	return nil
}

func (e *htmlEmitter) emitMachineTextCheck(cd spec.ChoiceDefIR, arg, state string) {
	for _, v := range cd.Variants {
		for _, f := range v.Fields {
			if e.goType(f.Type) == "string" {
				e.line("if strings.ContainsAny(%s.%s,%q){var zero %s;return zero,errors.New(%q)}", arg, memberName(f.Name, v.Name), "\r\x00", state, "invalid machine text")
			}
		}
	}
}

func (e *htmlEmitter) emitMachineDecoder(kind, name string) {
	e.line("// Decode%s reads the plan's closed, tagged JSON form.", kind)
	e.line("func Decode%s(raw []byte)(%s,error){var v %s", kind, name, name)
	e.line("if len(raw)>%d{return v,errors.New(%q)}", e.limits.MaxMachineBytes, "machine value exceeds byte limit")
	e.line("err:=json.Unmarshal(raw,&v);return v,err}")
}
