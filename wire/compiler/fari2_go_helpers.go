// Fari 2 Go emission of set variables, hoisted slice literals, and runtime helper functions.

package compiler

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/WillBeebe/fari/wire/compiler/internal/codepolicy"
	"github.com/WillBeebe/fari/wire/limits"
)

func (g *tier1Go) writeEmitParts(out *bytes.Buffer, parts []codepolicy.EmitPart, args ...string) error {
	for _, p := range parts {
		switch p.Kind {
		case codepolicy.EmitPartKind_PartText():
			out.WriteString(p.Text)
		case codepolicy.EmitPartKind_PartUint():
			var buf [24]byte
			out.Write(strconv.AppendUint(buf[:0], p.Num, 10))
		case codepolicy.EmitPartKind_PartQuote():
			quoteBuf(out, p.Text)
		case codepolicy.EmitPartKind_PartTabs():
			writeGoIndent(out, int(p.Tabs))
		case codepolicy.EmitPartKind_PartArg():
			out.WriteString(args[p.Num])
		case codepolicy.EmitPartKind_PartQuoteArg():
			quoteBuf(out, args[p.Num])
		case codepolicy.EmitPartKind_PartAcSlot():
			if dfa := g.getACDFA(p.Text, g.uniqueSetMembers(p.Text)); dfa != nil {
				if err := writeACDFA(out, g.setVar("aca_", p.Text), g.setVar("act_", p.Text), g.setVar("hasc_", p.Text), dfa); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (g *tier1Go) writeSetVars(out *bytes.Buffer, names []string) error {
	for _, name := range names {
		if !g.usedSetMap[name] && !g.usedSetFn[name] && !g.usedSetSlice[name] && !g.usedSetAC[name] {
			continue
		}
		p, c := g.setKey(name)
		members := g.uniqueSetMembers(name)
		if g.usedSetMap[name] {
			out.WriteString("\nvar ")
			out.WriteString(p)
			out.WriteString("setm_")
			out.WriteString(c)
			out.WriteString(" = map[string]struct{}{")
			for idx, m := range members {
				if idx > 0 {
					out.WriteString(", ")
				}
				quoteBuf(out, m)
				out.WriteString(": {}")
			}
			out.WriteString("}\n")
		}
		if g.usedSetFn[name] {
			if len(members) > 16 {
				out.WriteString("\nfunc ")
				out.WriteString(p)
				out.WriteString("has_")
				out.WriteString(c)
				out.WriteString("(s string) bool {\n\t_, ok := ")
				out.WriteString(p)
				out.WriteString("setm_")
				out.WriteString(c)
				out.WriteString("[s]\n\treturn ok\n}\n")
			} else {
				out.WriteString("\nfunc ")
				out.WriteString(p)
				out.WriteString("has_")
				out.WriteString(c)
				out.WriteString("(s string) bool {\n\tswitch s {\n\tcase ")
				for idx, m := range members {
					if idx > 0 {
						out.WriteString(", ")
					}
					quoteBuf(out, m)
				}
				out.WriteString(":\n\t\treturn true\n\t}\n\treturn false\n}\n")
			}
		}
		if g.usedSetSlice[name] {
			out.WriteString("\nvar ")
			out.WriteString(p)
			out.WriteString("sets_")
			out.WriteString(c)
			out.WriteString(" = []string{")
			for idx, m := range members {
				if idx > 0 {
					out.WriteString(", ")
				}
				quoteBuf(out, m)
			}
			out.WriteString("}\n")
		}
		if g.usedSetAC[name] {
			if dfa := g.getACDFA(name, members); dfa != nil {
				if err := writeACDFA(out, g.setVar("aca_", name), g.setVar("act_", name), g.setVar("hasc_", name), dfa); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (g *tier1Go) writeHelpers(out *bytes.Buffer) error {
	if g.hoist != nil {
		var scratch [24]byte
		for _, hs := range g.hoist.list {
			out.WriteString("\nvar ")
			out.WriteString(hs.name)
			out.WriteString(" = ")
			if hs.isArr {
				out.WriteByte('[')
				out.Write(strconv.AppendUint(scratch[:0], uint64(len(hs.tokens)), 10))
				out.WriteString("]uint16{")
			} else {
				out.WriteString("[]uint16{")
			}
			out.WriteString(formatNumbers(hs.tokens))
			out.WriteString("}\n")
		}
	}
	if err := g.writeSetVars(out, g.setOrd); err != nil {
		return err
	}
	res, err := codepolicy.TryEmitGoRuntimeHelpers(codepolicy.HelperEmitReq{
		Prefix:            g.prefix,
		Version:           int32(g.version),
		MaxInputSymbols:   uint64(limits.V1.InputSymbols),
		MaxInputTextBytes: uint64(limits.V1.InputTextBytes),
		NeedErrors:        g.needErrors,
		NeedSlices:        g.needSlices,
		NeedStrings:       g.needStrings,
		NeedMathBits:      g.needMathBits,
		NeedEncUint:       g.needEncUint,
		NeedDecUint:       g.needDecUint,
		NeedEncText:       g.needEncText,
		NeedDecText:       g.needDecText,
		NeedParseGlyphs:   g.needParseGlyphs,
		NeedRawAscii:      g.needRawASCII,
		NeedEncBool:       g.needEncBool,
		NeedDecBool:       g.needDecBool,
		NeedFirstOf:       g.needFirstOf,
		NeedAfter:         g.needAfter,
		NeedCountOf:       g.needCountOf,
		NeedLower:         g.needLower,
		NeedTrim:          g.needTrim,
		NeedFirstOfStr:    g.needFirstOfStr,
		NeedAfterStr:      g.needAfterStr,
		NeedCountOfStr:    g.needCountOfStr,
		NeedLowerStr:      g.needLowerStr,
		NeedTrimStr:       g.needTrimStr,
		NeedValidateText:  g.needValidateText,
		NeedNibbleCmp:     g.needNibbleCmp,
		NeedAnyInFn:       g.needAnyInFn,
		NeedAllInFn:       g.needAllInFn,
		NeedNoneInFn:      g.needNoneInFn,
		NeedAnyInMap:      g.needAnyInMap,
		NeedAllInMap:      g.needAllInMap,
		NeedNoneInMap:     g.needNoneInMap,
		NeedAnyInEq:       g.needAnyInEq,
		NeedAllInEq:       g.needAllInEq,
		NeedNoneInEq:      g.needNoneInEq,
		NeedHasPrefix:     g.needHasPrefix,
		NeedHasSuffix:     g.needHasSuffix,
		NeedHasContains:   g.needHasContains,
	})
	if err != nil {
		return fmt.Errorf("emit go runtime helpers: %w", err)
	}
	g.needErrors = res.NeedErrors
	g.needSlices = res.NeedSlices
	g.needStrings = res.NeedStrings
	g.needMathBits = res.NeedMathBits
	return g.writeEmitParts(out, res.Parts)
}
