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
	var emitErr error
	sec := func(stage uint8, p, c, name string) {
		if emitErr != nil {
			return
		}
		parts, err := codepolicy.TryEmitSetVarSection(stage, p, c, name)
		if err != nil {
			emitErr = fmt.Errorf("emit set var section %d for %q: %w", stage, name, err)
			return
		}
		emitErr = g.writeEmitParts(out, parts)
	}
	mem := func(mode uint8, members []string) {
		for idx, m := range members {
			if emitErr != nil {
				return
			}
			parts, err := codepolicy.TryEmitSetVarMember(mode, uint64(idx))
			if err != nil {
				emitErr = fmt.Errorf("emit set member: %w", err)
				return
			}
			emitErr = g.writeEmitParts(out, parts, m)
		}
	}
	for _, name := range names {
		if !g.usedSetMap[name] && !g.usedSetFn[name] && !g.usedSetSlice[name] && !g.usedSetAC[name] {
			continue
		}
		p, c := g.setKey(name)
		members := g.uniqueSetMembers(name)
		if g.usedSetMap[name] {
			sec(0, p, c, name)
			mem(0, members)
			sec(1, p, c, name)
		}
		if g.usedSetFn[name] {
			if len(members) > 16 {
				sec(2, p, c, name)
			} else {
				sec(3, p, c, name)
				mem(1, members)
				sec(4, p, c, name)
			}
		}
		if g.usedSetSlice[name] {
			sec(5, p, c, name)
			mem(1, members)
			sec(6, p, c, name)
		}
		if g.usedSetAC[name] {
			sec(7, p, c, name)
		}
	}
	return emitErr
}

func (g *tier1Go) writeHelpers(out *bytes.Buffer) error {
	if g.hoist != nil {
		for _, hs := range g.hoist.list {
			parts, err := codepolicy.TryEmitHoistVar(hs.name, hs.isArr, uint64(len(hs.tokens)))
			if err != nil {
				return fmt.Errorf("emit hoist var %q: %w", hs.name, err)
			}
			if err := g.writeEmitParts(out, parts, formatNumbers(hs.tokens)); err != nil {
				return err
			}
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
