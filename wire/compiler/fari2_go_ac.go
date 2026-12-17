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

func writeACDFA(out *bytes.Buffer, alphaName, transName, fnName string, dfa *acDFA) {
	width := dfa.Width()
	elemType := "uint8"
	sentinel := dfa.Sentinel()
	sentinelLit := "0xFF"
	if dfa.UseUint16() {
		elemType = "uint16"
		sentinelLit = "0xFFFF"
	}
	out.Grow(len(dfa.Trans)*5 + dfa.NumStates*6 + 640)

	var scratch [4096]byte
	b := scratch[:0]
	flush := func() {
		if len(b) > 0 {
			out.Write(b)
			b = scratch[:0]
		}
	}
	appendStr := func(s string) {
		if len(b)+len(s) > len(scratch) {
			flush()
		}
		if len(s) > len(scratch) {
			out.WriteString(s)
			return
		}
		b = append(b, s...)
	}
	appendInt := func(v int) {
		if len(b)+24 > len(scratch) {
			flush()
		}
		b = strconv.AppendInt(b, int64(v), 10)
	}

	appendStr("\nvar ")
	appendStr(alphaName)
	appendStr(" = [95]uint8{")
	for i, v := range dfa.Alpha {
		if i > 0 {
			appendStr(", ")
		}
		appendInt(int(v))
	}
	appendStr("}\n\nvar ")
	appendStr(transName)
	appendStr(" = [")
	appendInt(dfa.NumStates)
	appendStr("][")
	appendInt(width)
	appendStr("]")
	appendStr(elemType)
	appendStr("{\n")
	for s := 0; s < dfa.NumStates; s++ {
		appendStr("\t{")
		row := dfa.Trans[s*width : (s+1)*width]
		for c, v := range row {
			if c > 0 {
				appendStr(", ")
			}
			if v == sentinel {
				appendStr(sentinelLit)
			} else {
				appendInt(int(v))
			}
		}
		appendStr("},\n")
	}
	appendStr("}\n\nfunc ")
	appendStr(fnName)
	appendStr("(s string) bool {\n\tif len(s) < ")
	appendInt(dfa.MinLen)
	appendStr(" {\n\t\treturn false\n\t}\n\tvar st ")
	appendStr(elemType)
	appendStr("\n\tfor i := 0; i < len(s); i++ {\n\t\tb := s[i]\n\t\tif b < 32 || b > 126 {\n\t\t\tst = 0\n\t\t\tcontinue\n\t\t}\n\t\tst = ")
	appendStr(transName)
	appendStr("[st][")
	appendStr(alphaName)
	appendStr("[b-32]]\n\t\tif st == ")
	appendStr(sentinelLit)
	appendStr(" {\n\t\t\treturn true\n\t\t}\n\t}\n\treturn false\n}\n")
	flush()
}
