// Native test driver for the timing conversation. Compiled beside the
// generated Go actor in a temporary package.
package main

import (
	"encoding/json"
	"os"

	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

func main() {
	var all [][]rt.Event
	if err := json.NewDecoder(os.Stdin).Decode(&all); err != nil {
		panic(err)
	}
	for _, events := range all {
		s, err := Initial(7)
		if err != nil {
			panic(err)
		}
		for _, v := range events {
			e, err := Admit(v)
			if err != nil {
				panic(err)
			}
			step, err := NextTurn(s, e)
			if err != nil {
				panic(err)
			}
			if len(os.Args) == 1 || os.Args[1] != "skip-write" {
				s = step.State()
			}
			out, err := OutcomeOf(step)
			if err != nil {
				panic(err)
			}
			if len(os.Args) > 1 && os.Args[1] == "skip-response" {
				out.Jobs[0].Response = 0
			}
			if err := json.NewEncoder(os.Stdout).Encode([]any{s.Epoch(), s.Revision(), s.Closed(), s.Receipt(), out}); err != nil {
				panic(err)
			}
		}
	}
}
