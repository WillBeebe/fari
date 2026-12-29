package player

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func playApplication(source []byte, selected string) ([]compiler.PlayEvent, error) {
	compiled, diags := frontend.Compile("score.fari", source)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%s", diags.Error())
	}
	for _, fn := range compiled.Program.Functions {
		if !fn.Export || !fn.Effects.IsPure() || len(fn.Params) != 0 || (selected != "" && selected != fn.Name) {
			continue
		}
		events := []compiler.PlayEvent{{Step: fn.Span.Start.Line}}
		limits := eval.DefaultLimits()
		limits.MaxAllocBytes = 8 << 20
		limits.MaxOutputBytes = 4096
		result, err := eval.EvalFunc(compiled.Program, fn.Name, nil, &eval.EvalOptions{
			Limits: &limits,
			OnStep: func(span ir.Span) {
				line := span.Start.Line
				if line > 0 && len(events) < 9999 && line != events[len(events)-1].Step {
					events = append(events, compiler.PlayEvent{Step: line})
				}
			},
		})
		if err != nil {
			return events, err
		}
		events = append(events, compiler.PlayEvent{Output: fn.Name + " returned " + result.Value.String()})
		return events, nil
	}
	return nil, fmt.Errorf("F5-TARGET: choose an exported pure function with no parameters")
}
