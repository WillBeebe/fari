package codegen

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CheckAsyncModule checks the shared fari.async/1 actor contract. The host
// serializes delivery. Each transition is pure and must return both a new
// state and a reply. Reject unhandled declarations rather than dropping them.
func CheckAsyncModule(mod *spec.ModuleIR) *spec.Diag {
	bad := func(s spec.Span, msg string, args ...any) *spec.Diag {
		return spec.NewDiag(spec.ErrTarget, s, "fari.async/1: "+msg, args...)
	}
	if mod == nil || len(mod.Inputs)+len(mod.TopLevel)+len(mod.Protocols)+len(mod.Phrases) != 0 {
		return bad(spec.Span{}, "expected a closed actor library")
	}
	if d := checkTargetIR(mod, spec.TargetGoLibrary); d != nil {
		return d
	}
	reserved := func(name string) bool {
		switch exportIdent(name) {
		case "OpenActor", "ErrInvalidEvent", "SourceSHA256":
			return true
		}
		return false
	}
	// Both hosts may pass a value to another owner without retaining
	// mutable buffers or capabilities. PCM may name a host-side layout,
	// but cannot itself cross this first version of the mailbox ABI.
	closed := make(map[spec.NominalID]bool)
	for _, c := range mod.Choices {
		if reserved(c.ID.Name) || len(c.Params) != 0 || !isNullaryChoice(c) {
			return bad(c.Span, "unsupported choice %s", c.ID.Name)
		}
		closed[c.ID] = true
	}
	records := make(map[string]spec.RecordDefIR)
	for _, r := range mod.Records {
		if reserved(r.ID.Name) || len(r.Params) != 0 {
			return bad(r.Span, "unsupported record %s", r.ID.Name)
		}
		records[r.ID.Name] = r
		closed[r.ID] = true
	}
	supported := func(t spec.Type) bool {
		switch x := spec.Deref(t).(type) {
		case *spec.TPrim:
			return x.Kind == spec.PrimBool
		case *spec.TQuantity:
			_, _, fixed := constUint64Bounds(x.Low, x.High)
			return fixed
		case *spec.TBytes:
			_, _, fixed := constUint64Bounds(x.Low, x.High)
			return fixed && (x.Kind == spec.BytesAscii || x.Kind == spec.BytesUtf8)
		case *spec.TNominal:
			return closed[x.ID] && len(x.Args) == 0
		}
		return false
	}
	for _, td := range mod.Types {
		audio, _ := spec.Deref(td.Body).(*spec.TAudio)
		if td.Opaque || reserved(td.ID.Name) || len(td.Params) > 0 || !supported(td.Body) && (audio == nil || audio.Kind != "PCM") {
			return bad(td.Span, "unsupported type %s", td.ID.Name)
		}
	}
	for _, r := range mod.Records {
		for _, f := range r.Fields {
			if !supported(f.Type) {
				return bad(f.Span, "unsupported field %s.%s of type %v", r.ID.Name, f.Name, f.Type)
			}
		}
	}
	for _, name := range []string{"State", "Event", "Step", "Reply"} {
		if _, ok := records[name]; !ok {
			return bad(spec.Span{}, "missing record %s", name)
		}
	}
	isRecord := func(t spec.Type, name string) bool {
		n, ok := spec.Deref(t).(*spec.TNominal)
		return ok && n.ID == records[name].ID && len(n.Args) == 0
	}
	step := records["Step"]
	if len(step.Fields) != 2 {
		return bad(step.Span, "expected Step { state: State, reply: Reply }")
	}
	for _, f := range step.Fields {
		if !(f.Name == "state" && isRecord(f.Type, "State") || f.Name == "reply" && isRecord(f.Type, "Reply")) {
			return bad(f.Span, "expected Step { state: State, reply: Reply }")
		}
	}
	var initial, turn bool
	for _, r := range mod.Refrains {
		if reserved(r.Name) || !supported(r.Ret) {
			return bad(r.Span, "unsupported function %s returning %v", r.Name, r.Ret)
		}
		for _, a := range r.Args {
			if !supported(a.Type) {
				return bad(a.Span, "unsupported argument %s of type %v", a.Name, a.Type)
			}
		}
		if !r.Effects.IsPure() || len(r.Params) != 0 || r.IsRecursive {
			return bad(r.Span, "expected a pure, nonrecursive, monomorphic function, got %s", r.Name)
		}
		switch r.Name {
		case "initial":
			if !r.Export || len(r.Args) != 1 || !spec.EqualType(r.Args[0].Type, spec.NewUInt()) || !isRecord(r.Ret, "State") {
				return bad(r.Span, "expected export initial(UInt) -> State")
			}
			initial = true
		case "next_turn":
			if !r.Export || len(r.Args) != 2 || !isRecord(r.Args[0].Type, "State") || !isRecord(r.Args[1].Type, "Event") || !isRecord(r.Ret, "Step") {
				return bad(r.Span, "expected export next_turn(State, Event) -> Step")
			}
			turn = true
		case "actor_epoch":
			// An actor that can advance its epoch while alive exposes the
			// committed value to its restart supervisor through this hook.
			if r.Export && (len(r.Args) != 1 || !isRecord(r.Args[0].Type, "State") || !spec.EqualType(r.Ret, spec.NewUInt())) {
				return bad(r.Span, "expected export actor_epoch(State) -> UInt")
			}
		}
	}
	if !initial || !turn {
		return bad(spec.Span{}, "expected exported initial and next_turn")
	}
	return nil
}

// EmitAsyncGo emits the pure functions and one serial owner per invocation.
// Projecting a reply before delivery lets the host choose its result type
// without a second goroutine or another queue that could obscure backpressure.
func EmitAsyncGo(mod *spec.ModuleIR, pkg string) ([]byte, *spec.Diag) {
	return emitAsyncGo(mod, pkg, false)
}

// EmitAsyncGoUnformatted emits the async Go package without running go/format.Source.
func EmitAsyncGoUnformatted(mod *spec.ModuleIR, pkg string) ([]byte, *spec.Diag) {
	return emitAsyncGo(mod, pkg, true)
}

func emitAsyncGo(mod *spec.ModuleIR, pkg string, skipFormat bool) ([]byte, *spec.Diag) {
	if d := CheckAsyncModule(mod); d != nil {
		return nil, d
	}
	return emitGoLibrary(mod, LibraryOptions{Package: pkg, SkipFormat: skipFormat}, true)
}

const goActorRuntime = `
// ErrInvalidEvent leaves the conversation unchanged.
var ErrInvalidEvent = errors.New("invalid event")

// OpenActor starts one serial actor with two buffered event slots.
// The projection must be pure and non-blocking. Drain replies concurrently.
// Close the input after the last send, or cancel ctx to abandon the actor.
// Cancellation may discard an already computed but undelivered reply.
func OpenActor[T any](ctx context.Context, epoch uint64, project func(Reply, error) T) (chan<- Event, <-chan T) {
    in := make(chan Event, 2)
    out := make(chan T)
    go func() {
        defer close(out)
        state, initErr := Initial(epoch)
        for {
            select {
            case <-ctx.Done():
                return
            case event, ok := <-in:
                if !ok || ctx.Err() != nil {
                    return
                }
                var step Step
                err := initErr
                if err == nil {
                    if event.Validate() != nil {
                        err = ErrInvalidEvent
                    } else {
                        step, err = NextTurn(state, event)
                        if err == nil {
                            state = step.State()
                        }
                    }
                }
                result := project(step.Reply(), err)
                select {
                case <-ctx.Done():
                    return
                case out <- result:
                }
            }
        }
    }()
    return in, out
}
`
