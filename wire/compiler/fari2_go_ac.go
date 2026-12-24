package compiler

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/WillBeebe/fari/wire/compiler/internal/ac"
	"github.com/WillBeebe/fari/wire/compiler/internal/acpolicy"
)

const acMaxTableEntries = ac.MaxTableEntries

type acDFA = ac.DFA

func buildACDFA(members []string) *acDFA {
	return ac.Build(members)
}

func writeAcParts(out *bytes.Buffer, parts []acpolicy.AcPart, args ...string) {
	var scratch [24]byte
	for _, p := range parts {
		switch p.Kind {
		case acpolicy.AcPartKind_AcText():
			out.WriteString(p.Text)
		case acpolicy.AcPartKind_AcUint():
			out.Write(strconv.AppendUint(scratch[:0], p.Num, 10))
		case acpolicy.AcPartKind_AcArg():
			out.WriteString(args[p.Num])
		}
	}
}

func writeACDFA(out *bytes.Buffer, alphaName, transName, fnName string, dfa *acDFA) error {
	head, err := acpolicy.TryEmitDfaHead(dfa.Alpha[:], uint32(dfa.NumStates), uint32(dfa.AlphaSize))
	if err != nil {
		return fmt.Errorf("emit AC DFA head: %w", err)
	}
	writeAcParts(out, head, alphaName, transName, fnName)
	width := dfa.Width()
	useU16 := dfa.UseUint16()
	for s := 0; s < dfa.NumStates; s++ {
		row, err := acpolicy.TryEmitDfaRow(dfa.Trans[s*width:(s+1)*width], useU16)
		if err != nil {
			return fmt.Errorf("emit AC DFA row %d: %w", s, err)
		}
		writeAcParts(out, row, alphaName, transName, fnName)
	}
	tail, err := acpolicy.TryEmitDfaTail(uint32(dfa.NumStates), uint32(dfa.MinLen))
	if err != nil {
		return fmt.Errorf("emit AC DFA tail: %w", err)
	}
	writeAcParts(out, tail, alphaName, transName, fnName)
	return nil
}
