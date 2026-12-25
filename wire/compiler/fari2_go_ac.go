package compiler

import (
	"bytes"
	"strconv"

	"github.com/WillBeebe/fari/wire/compiler/internal/ac"
)

const acMaxTableEntries = ac.MaxTableEntries

type acDFA = ac.DFA

func buildACDFA(members []string) *acDFA {
	return ac.Build(members)
}

func writeACDFA(out *bytes.Buffer, alphaName, transName, fnName string, dfa *acDFA) error {
	width := dfa.Width()
	useU16 := dfa.UseUint16()
	elemType := "uint8"
	sentinel := uint16(255)
	sentinelLit := "0xFF"
	if useU16 {
		elemType = "uint16"
		sentinel = 65535
		sentinelLit = "0xFFFF"
	}
	var scratch [24]byte
	out.WriteString("\nvar ")
	out.WriteString(alphaName)
	out.WriteString(" = [95]uint8{")
	for i := 0; i < 95; i++ {
		if i > 0 {
			out.WriteString(", ")
		}
		out.Write(strconv.AppendUint(scratch[:0], uint64(dfa.Alpha[i]), 10))
	}
	out.WriteString("}\n\nvar ")
	out.WriteString(transName)
	out.WriteString(" = [")
	out.Write(strconv.AppendUint(scratch[:0], uint64(dfa.NumStates), 10))
	out.WriteString("][")
	out.Write(strconv.AppendUint(scratch[:0], uint64(width), 10))
	out.WriteString("]")
	out.WriteString(elemType)
	out.WriteString("{\n")

	for s := 0; s < dfa.NumStates; s++ {
		row := dfa.Trans[s*width : (s+1)*width]
		out.WriteString("\t{")
		for c, v := range row {
			if c > 0 {
				out.WriteString(", ")
			}
			if v == sentinel {
				out.WriteString(sentinelLit)
			} else {
				out.Write(strconv.AppendUint(scratch[:0], uint64(v), 10))
			}
		}
		out.WriteString("},\n")
	}

	out.WriteString("}\n\nfunc ")
	out.WriteString(fnName)
	out.WriteString("(s string) bool {\n\tif len(s) < ")
	out.Write(strconv.AppendUint(scratch[:0], uint64(dfa.MinLen), 10))
	out.WriteString(" {\n\t\treturn false\n\t}\n\tvar st ")
	out.WriteString(elemType)
	out.WriteString("\n\tfor i := 0; i < len(s); i++ {\n\t\tb := s[i]\n\t\tif b < 32 || b > 126 {\n\t\t\tst = 0\n\t\t\tcontinue\n\t\t}\n\t\tst = ")
	out.WriteString(transName)
	out.WriteString("[st][")
	out.WriteString(alphaName)
	out.WriteString("[b-32]]\n\t\tif st == ")
	out.WriteString(sentinelLit)
	out.WriteString(" {\n\t\t\treturn true\n\t\t}\n\t}\n\treturn false\n}\n")
	return nil
}
