// Fari 2 Go emission of set variables, hoisted slice literals, and runtime helper functions.

package compiler

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/WillBeebe/fari/wire/limits"
)

// ---------- Helpers Emission ----------

func (g *tier1Go) writeSetVars(out *bytes.Buffer, names []string) {
	for _, name := range names {
		if !g.usedSetMap[name] && !g.usedSetFn[name] && !g.usedSetSlice[name] && !g.usedSetAC[name] {
			continue
		}
		members := g.uniqueSetMembers(name)
		if g.usedSetMap[name] {
			out.WriteString("\nvar ")
			out.WriteString(g.setVar("setm_", name))
			out.WriteString(" = map[string]struct{}{")
			for i, m := range members {
				if i > 0 {
					out.WriteString(", ")
				}
				quoteBuf(out, m)
				out.WriteString(": {}")
			}
			out.WriteString("}\n")
		}
		if g.usedSetFn[name] {
			fnName := g.setVar("has_", name)
			out.WriteString("\nfunc ")
			out.WriteString(fnName)
			out.WriteString("(s string) bool {\n")
			if len(members) > 16 {
				out.WriteString("\t_, ok := ")
				out.WriteString(g.setVar("setm_", name))
				out.WriteString("[s]\n\treturn ok\n}\n")
			} else {
				out.WriteString("\tswitch s {\n\tcase ")
				for i, m := range members {
					if i > 0 {
						out.WriteString(", ")
					}
					quoteBuf(out, m)
				}
				out.WriteString(":\n\t\treturn true\n\t}\n\treturn false\n}\n")
			}
		}
		if g.usedSetSlice[name] {
			out.WriteString("\nvar ")
			out.WriteString(g.setVar("sets_", name))
			out.WriteString(" = []string{")
			for i, m := range members {
				if i > 0 {
					out.WriteString(", ")
				}
				quoteBuf(out, m)
			}
			out.WriteString("}\n")
		}
		if g.usedSetAC[name] {
			if dfa := g.getACDFA(name, members); dfa != nil {
				writeACDFA(out, g.setVar("aca_", name), g.setVar("act_", name), g.setVar("hasc_", name), dfa)
			}
		}
	}
}

func (g *tier1Go) writeHoistedVars(out *bytes.Buffer) {
	if g.hoist == nil {
		return
	}
	for _, hs := range g.hoist.list {
		out.WriteString("\nvar ")
		out.WriteString(hs.name)
		out.WriteString(" = ")
		if hs.isArr {
			out.WriteByte('[')
			out.WriteString(strconv.Itoa(len(hs.tokens)))
			out.WriteString("]uint16{")
		} else {
			out.WriteString("[]uint16{")
		}
		writeNumbers(out, hs.tokens)
		out.WriteString("}\n")
	}
}

func (g *tier1Go) writeHelpers(out *bytes.Buffer) {
	g.writeHoistedVars(out)
	g.writeSetVars(out, g.setOrd)
	if g.needEncUint {
		fmt.Fprintf(out, `
func %s(n uint64) []uint16 {
	if n == 0 {
		return []uint16{0}
	}
	var buf [16]uint16
	i := 16
	for n > 0 {
		i--
		buf[i] = uint16(n & 15)
		n >>= 4
	}
	return append([]uint16(nil), buf[i:]...)
}
`, g.h("encodeUint64"))
	}
	if g.needDecUint {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (uint64, error) {
	if len(w) == 0 || len(w) > 16 || (len(w) > 1 && w[0] == 0) {
		return 0, errors.New("expected canonical unsigned integer")
	}
	var n uint64
	for _, s := range w {
		if s > 15 {
			return 0, errors.New("expected canonical unsigned integer")
		}
		n = n<<4 | uint64(s)
	}
	return n, nil
}
`, g.h("decodeUint64"))
	}
	if g.needValidateText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) error {
	if len(s) > %d {
		return errors.New("string input exceeds %d ASCII bytes")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 {
			return errors.New("expected printable ASCII in string input")
		}
	}
	return nil
}
`, g.h("validateText"), limits.V1.InputTextBytes, limits.V1.InputTextBytes)
	}
	if g.needEncText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("string input exceeds %d ASCII bytes")
	}
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 {
			return nil, errors.New("expected printable ASCII in string input")
		}
		out = append(out, uint16(ch>>4), uint16(ch&15))
	}
	return out, nil
}
`, g.h("encodeText"), limits.V1.InputTextBytes, limits.V1.InputTextBytes)
	}
	if g.needFirstOf || g.needAfter || g.needLower || g.needTrim {
		g.needDecText = true
		g.needStrings = true
		g.needRawASCII = true
	}
	if g.needCountOf {
		g.needDecText = true
		g.needStrings = true
	}
	if g.needDecText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (string, error) {
	if len(w)%%2 != 0 {
		return "", errors.New("expected printable ASCII")
	}
	b := make([]byte, len(w)/2)
	for i := range b {
		hi, lo := w[2*i], w[2*i+1]
		if hi > 15 || lo > 15 {
			return "", errors.New("expected printable ASCII")
		}
		ch := hi<<4 | lo
		if ch < 32 || ch > 126 {
			return "", errors.New("expected printable ASCII")
		}
		b[i] = byte(ch)
	}
	return string(b), nil
}
`, g.h("decodeText"))
	}
	if g.needRawASCII {
		fmt.Fprintf(out, `
func %s(s string) []uint16 {
	if len(s) == 0 {
		return []uint16{}
	}
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 {
			ch = '?'
		}
		out = append(out, uint16(ch>>4), uint16(ch&15))
	}
	return out
}
`, g.h("encodeASCII"))
	}
	if g.needEncBool {
		fmt.Fprintf(out, `
func %s(b bool) []uint16 {
	if b {
		return []uint16{1}
	}
	return []uint16{0}
}
`, g.h("encodeBool"))
	}
	if g.needNibbleCmp {
		g.needMathBits = true
		fmt.Fprintf(out, `
func %s(a, b uint64) int {
	if a == b {
		return 0
	}
	if a == 0 {
		return -1
	}
	if b == 0 {
		return 1
	}
	la := bits.LeadingZeros64(a) &^ 3
	lb := bits.LeadingZeros64(b) &^ 3
	ta, tb := a<<la, b<<lb
	if ta < tb {
		return -1
	}
	if ta > tb {
		return 1
	}
	if la > lb {
		return -1
	}
	return 1
}
`, g.h("cmpNibbleUint64"))
	}
	if g.needFirstOfStr {
		fmt.Fprintf(out, `
func %s(s string) string {
	i, n := 0, len(s)
	for i < n && s[i] == ' ' {
		i++
	}
	if i == n {
		return ""
	}
	j := i + 1
	for j < n && s[j] != ' ' {
		j++
	}
	return s[i:j]
}
`, g.h("firstOfStr"))
	}
	if g.needAfterStr {
		g.needStrings = true
		fmt.Fprintf(out, `
func %s(s string) string {
	i, n := 0, len(s)
	for i < n && s[i] == ' ' {
		i++
	}
	for i < n && s[i] != ' ' {
		i++
	}
	for i < n && s[i] == ' ' {
		i++
	}
	if i == n {
		return ""
	}
	rest := s[i:]
	prevSpace := false
	clean := true
	for k := 0; k < len(rest); k++ {
		if rest[k] == ' ' {
			if prevSpace || k == len(rest)-1 {
				clean = false
				break
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
	}
	if clean {
		return rest
	}
	var b strings.Builder
	b.Grow(len(rest))
	for k := 0; k < len(rest); {
		for k < len(rest) && rest[k] == ' ' {
			k++
		}
		if k == len(rest) {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		start := k
		for k < len(rest) && rest[k] != ' ' {
			k++
		}
		b.WriteString(rest[start:k])
	}
	return b.String()
}
`, g.h("afterStr"))
	}
	if g.needCountOfStr {
		fmt.Fprintf(out, `
func %s(s string) uint64 {
	var count uint64
	i, n := 0, len(s)
	for i < n {
		for i < n && s[i] == ' ' {
			i++
		}
		if i == n {
			break
		}
		count++
		for i < n && s[i] != ' ' {
			i++
		}
	}
	return count
}
`, g.h("countOfStr"))
	}
	if g.needLowerStr {
		fmt.Fprintf(out, `
func %s(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := []byte(s)
	for i := 0; i < len(b); i++ {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
`, g.h("lowerStr"))
	}
	if g.needTrimStr {
		fmt.Fprintf(out, `
func %s(s string) string {
	i, j := 0, len(s)
	for i < j && s[i] == ' ' {
		i++
	}
	for j > i && s[j-1] == ' ' {
		j--
	}
	return s[i:j]
}
`, g.h("trimStr"))
	}
	type spaceScanSpec struct {
		need  bool
		name  string
		sig   string
		isAll bool
		check string
		ret   string
	}
	scanSpecs := []spaceScanSpec{
		{g.needAnyInEq, "anyInEq", "(s, m string)", false, "s[i:j] == m", "true"},
		{g.needAllInEq, "allInEq", "(s, m string)", true, "s[i:j] != m", "false"},
		{g.needNoneInEq, "noneInEq", "(s, m string)", false, "s[i:j] == m", "false"},
		{g.needAnyInFn, "anyInFn", "(s string, fn func(string) bool)", false, "fn(s[i:j])", "true"},
		{g.needAllInFn, "allInFn", "(s string, fn func(string) bool)", true, "!fn(s[i:j])", "false"},
		{g.needNoneInFn, "noneInFn", "(s string, fn func(string) bool)", false, "fn(s[i:j])", "false"},
		{g.needAnyInMap, "anyInMap", "(s string, m map[string]struct{})", false, "_, ok := m[s[i:j]]; ok", "true"},
		{g.needAllInMap, "allInMap", "(s string, m map[string]struct{})", true, "_, ok := m[s[i:j]]; !ok", "false"},
		{g.needNoneInMap, "noneInMap", "(s string, m map[string]struct{})", false, "_, ok := m[s[i:j]]; ok", "false"},
	}
	for _, sp := range scanSpecs {
		if sp.need {
			emitSpaceScanHelper(out, g.h(sp.name), sp.sig, sp.isAll, sp.check, sp.ret)
		}
	}
	strPreds := []struct {
		need bool
		name string
		fn   string
	}{
		{g.needHasPrefix, "hasPrefix", "strings.HasPrefix"},
		{g.needHasSuffix, "hasSuffix", "strings.HasSuffix"},
		{g.needHasContains, "hasContains", "strings.Contains"},
	}
	for _, sp := range strPreds {
		if sp.need {
			g.needStrings = true
			emitStrListPredHelper(out, g.h(sp.name), sp.fn)
		}
	}
	if g.needDecBool {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (bool, error) {
	if len(w) != 1 || w[0] > 1 {
		return false, errors.New("expected boolean")
	}
	return w[0] == 1, nil
}
`, g.h("decodeBool"))
	}
	if g.needParseGlyphs && g.version != 3 {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("input exceeds %d symbols")
	}
	out := make([]uint16, 0, len(s)/4)
	for len(s) >= 4 {
		_ = s[3]
		d1, d2 := s[1]-'0', s[2]-'0'
		if s[0] != '<' || s[3] != '>' || d1 > 1 || d2 > 9 || (d1 == 1 && d2 > 5) {
			return nil, errors.New("expected <00> through <15> in glyph input")
		}
		out = append(out, uint16(10*d1+d2))
		s = s[4:]
	}
	if len(s) > 0 {
		return nil, errors.New("expected <00> through <15> in glyph input")
	}
	return out, nil
}
`, g.h("parseGlyphs"), 4*limits.V1.InputSymbols, limits.V1.InputSymbols)
	}
}

func emitSpaceScanHelper(out *bytes.Buffer, name, sig string, isAll bool, check, hitRet string) {
	initFound := ""
	setFound := ""
	finalRet := "false"
	if isAll {
		initFound = "\tfound := false\n"
		setFound = "\t\tfound = true\n"
		finalRet = "found"
	} else if hitRet == "false" {
		finalRet = "true"
	}
	fmt.Fprintf(out, `
func %s%s bool {
%s	i, n := 0, len(s)
	for i < n {
		for i < n && s[i] == ' ' {
			i++
		}
		if i == n {
			break
		}
%s		j := i + 1
		for j < n && s[j] != ' ' {
			j++
		}
		if %s {
			return %s
		}
		i = j + 1
	}
	return %s
}
`, name, sig, initFound, setFound, check, hitRet, finalRet)
}

func emitStrListPredHelper(out *bytes.Buffer, name, stdlibFn string) {
	fmt.Fprintf(out, `
func %s(s string, list []string) bool {
	for _, m := range list {
		if %s(s, m) {
			return true
		}
	}
	return false
}
`, name, stdlibFn)
}
