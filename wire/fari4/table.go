package fari4

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

// TableABI names the JSON layout written by CompileTables.
const TableABI = "fari.table/1"

const (
	maxTables      = 64
	maxTableInputs = 8
	maxTableRows   = 4096
)

type tableInput struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

type decisionTable struct {
	ordinals []int32 // populated for integer ABI targets

	Name   string       `json:"name"`
	Inputs []tableInput `json:"inputs"`
	Result string       `json:"result"`
	Rows   []string     `json:"rows"`
}

type tableFile struct {
	ABI          string          `json:"abi"`
	SourceSHA256 string          `json:"source_sha256"`
	Tables       []decisionTable `json:"tables"`
}

// CompileTables checks a Fari 4 module and evaluates every exported refrain
// and decision over all of its inputs. Each input must be Bool or a choice
// whose alternatives carry no fields. Each result must be Bool, such a
// choice, or text. The output is deterministic JSON that a host in any
// language can index without running Fari.
//
// Rows are in row-major order. The first input varies slowest and the last
// varies fastest, each in declaration order with false before true.
func CompileTables(src []byte) ([]byte, error) {
	out, err := evaluateTables(src, false)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func evaluateTables(src []byte, integerABI bool) (*tableFile, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "the table target requires a fari 4 module")
	}
	p := normalizeProfile(spec.Profile{}, spec.TargetPlay)
	p.Target = spec.TargetPlay
	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	runMod := normalizeModuleForRuntime(mod, true)
	cfg := interp.DefaultConfig()
	if p.MaxExpandedSteps > 0 {
		cfg.MaxSteps = p.MaxExpandedSteps
	}
	cfg.Phrases = runMod.Phrases

	choices := make(map[spec.NominalID]spec.ChoiceDefIR, len(mod.Choices))
	for _, c := range mod.Choices {
		choices[c.ID] = c
	}
	// domain lists the values of a finite type in declaration order.
	domain := func(t spec.Type) (string, []string, []interp.Value, bool) {
		switch ty := t.(type) {
		case *spec.TPrim:
			if ty.Kind == spec.PrimBool {
				return "Bool", []string{"false", "true"}, []interp.Value{interp.BoolVal(false), interp.BoolVal(true)}, true
			}
		case *spec.TNominal:
			c, ok := choices[ty.ID]
			if !ok || len(ty.Args) != 0 || len(c.Params) != 0 || c.IsGADT || len(c.Variants) == 0 {
				return "", nil, nil, false
			}
			names := make([]string, len(c.Variants))
			values := make([]interp.Value, len(c.Variants))
			for i, v := range c.Variants {
				if len(v.Fields) != 0 || len(v.Exist) != 0 {
					return "", nil, nil, false
				}
				names[i] = v.Name
				values[i] = interp.CtorVal(c.ID, v.Name, v.Tag)
			}
			return ty.ID.Name, names, values, true
		}
		return "", nil, nil, false
	}

	out := tableFile{ABI: TableABI, Tables: []decisionTable{}}
	sum := sha256.Sum256(src)
	out.SourceSHA256 = hex.EncodeToString(sum[:])
	for _, ref := range mod.Refrains {
		if !ref.Export {
			continue
		}
		if len(out.Tables) == maxTables {
			return nil, spec.NewDiag(spec.ErrLimit, ref.Span, "more than %d exported tables", maxTables)
		}
		if len(ref.Params) != 0 {
			return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "exported %q is generic and has no finite table", ref.Name)
		}
		if len(ref.Args) > maxTableInputs {
			return nil, spec.NewDiag(spec.ErrLimit, ref.Span, "%q has more than %d inputs", ref.Name, maxTableInputs)
		}
		table := decisionTable{Name: ref.Name, Inputs: []tableInput{}, Result: ref.Ret.String()}
		var resultOrdinals map[string]int32
		if integerABI {
			if len(ref.Effects.Items) > 0 || ref.Effects.Tail != "" || len(mod.TopLevel) > 0 {
				return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "integer ABI requires a pure library module")
			}
			_, names, _, ok := domain(ref.Ret)
			if !ok {
				return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "integer ABI result of %q must be Bool or a choice without fields", ref.Name)
			}
			resultOrdinals = make(map[string]int32, len(names))
			for i, name := range names {
				resultOrdinals[name] = int32(i)
			}
		}
		domains := make([][]interp.Value, len(ref.Args))
		rows := 1
		for i, arg := range ref.Args {
			typeName, names, values, ok := domain(arg.Type)
			if !ok {
				return nil, spec.NewDiag(spec.ErrTarget, arg.Span, "input %q of %q has type %s; a table input must be Bool or a choice without fields", arg.Name, ref.Name, arg.Type)
			}
			table.Inputs = append(table.Inputs, tableInput{Name: arg.Name, Type: typeName, Values: names})
			domains[i] = values
			var mulOK bool
			rows, mulOK = mulTableRows(rows, len(values), maxTableRows)
			if !mulOK {
				return nil, spec.NewDiag(spec.ErrLimit, ref.Span, "%q has more than %d rows", ref.Name, maxTableRows)
			}
		}
		fast := prepareTableSwitchFastPath(mod, ref)
		table.Rows = make([]string, 0, rows)
		index := make([]int, len(domains))
		for row := 0; row < rows; row++ {
			args := make([]interp.Value, len(domains))
			for i, d := range domains {
				args[i] = d[index[i]]
			}
			if cell, hit := fast.eval(args); hit {
				table.Rows = append(table.Rows, cell)
			} else {
				res, err := interp.Eval(runMod, ref.Name, args, cfg)
				if err != nil {
					return nil, err
				}
				if res.Exit.Tag != spec.ExitNormal && res.Exit.Tag != spec.ExitReturn {
					return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "%q does not return a value for row %d", ref.Name, row)
				}
				cell, ok := tableCell(res.Value)
				if !ok {
					return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "%q returns %s; a table result must be Bool, a choice without fields, or text", ref.Name, ref.Ret)
				}
				table.Rows = append(table.Rows, cell)
			}

			for i := len(index) - 1; i >= 0; i-- {
				index[i]++
				if index[i] < len(domains[i]) {
					break
				}
				index[i] = 0
			}
		}
		if integerABI {
			table.ordinals = make([]int32, len(table.Rows))
			for i, cell := range table.Rows {
				ordinal, ok := resultOrdinals[cell]
				if !ok {
					return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "unknown result %q", cell)
				}
				table.ordinals[i] = ordinal
			}
		}
		out.Tables = append(out.Tables, table)
	}
	if len(out.Tables) == 0 {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "the table target requires an exported refrain or decision")
	}
	return &out, nil
}

// tableCell spells one result. Text must be printable ASCII.
func tableCell(v interp.Value) (string, bool) {
	switch v.Kind {
	case interp.ValBool:
		if v.Bool {
			return "true", true
		}
		return "false", true
	case interp.ValCtor:
		return v.Variant, len(v.Elems) == 0
	case interp.ValString:
		return v.Str, strings.IndexFunc(v.Str, func(r rune) bool { return r < 0x20 || r > 0x7e }) < 0
	}
	return "", false
}

// mulTableRows safely multiplies cur * factor using bits.Mul and bounds the
// product by maxRows, preventing integer wraparound bypasses.
func mulTableRows(cur, factor, maxRows int) (int, bool) {
	if cur < 0 || factor < 0 || maxRows < 0 {
		return 0, false
	}
	if cur == 0 || factor == 0 {
		return 0, true
	}
	hi, lo := bits.Mul(uint(cur), uint(factor))
	if hi != 0 || lo > uint(maxRows) || lo > math.MaxInt {
		return 0, false
	}
	return int(lo), true
}

// CompileRefrainSwitchDAG extracts the top-level pattern match of fnName in mod
// and lowers it into the shared interval-partitioned Maranget SwitchDAG.
func CompileRefrainSwitchDAG(mod *spec.ModuleIR, fnName string) (*bounds.SwitchDAG, spec.CoverageResult, error) {
	if mod == nil {
		return nil, spec.CoverageResult{}, spec.NewDiag(spec.ErrTarget, spec.Span{}, "nil ModuleIR")
	}
	for _, ref := range mod.Refrains {
		if ref.Name != fnName {
			continue
		}
		cs := extractTopLevelCase(ref.Body)
		if cs == nil {
			return nil, spec.CoverageResult{}, spec.NewDiag(spec.ErrTarget, ref.Span, "refrain %q has no top-level match to lower into a SwitchDAG", fnName)
		}
		dag, res, diags := codegen.BuildCaseSwitchDAG(mod, cs, mod.Profile)
		for _, d := range diags {
			if d != nil && d.Code != spec.ErrShadow {
				return nil, spec.CoverageResult{}, d
			}
		}
		return dag, res, nil
	}
	return nil, spec.CoverageResult{}, spec.NewDiag(spec.ErrTarget, spec.Span{}, "refrain %q not found", fnName)
}

// EvalSwitchDAG traverses dag for args, returning the matching 0-based arm index
// and true when a pure leaf is reached cleanly without guards or contains checks.
func EvalSwitchDAG(dag *bounds.SwitchDAG, args ...interp.Value) (int, bool) {
	if dag == nil || dag.Root < 0 || dag.Root >= len(dag.Nodes) {
		return -1, false
	}
	idx := dag.Root
	for steps := 0; steps <= len(dag.Nodes); steps++ {
		if idx < 0 || idx >= len(dag.Nodes) {
			return -1, false
		}
		nd := dag.Nodes[idx]
		switch nd.Kind {
		case bounds.SwitchNodeLeaf:
			return nd.ArmIndex, nd.ArmIndex >= 0
		case bounds.SwitchNodeBool:
			v, ok := resolveSwitchPathVal(nd.Path, args)
			if !ok || v.Kind != interp.ValBool {
				return -1, false
			}
			if v.Bool {
				idx = nd.TrueTarget
			} else {
				idx = nd.FalseTarget
			}
		case bounds.SwitchNodeCtor:
			v, ok := resolveSwitchPathVal(nd.Path, args)
			if !ok {
				return -1, false
			}
			next := nd.DefaultTarget
			for _, cc := range nd.CtorCases {
				if cc.IsTuple {
					if v.Kind == interp.ValTuple && len(v.Elems) == cc.Arity {
						next = cc.Target
						break
					}
				} else if v.Kind == interp.ValCtor && v.Variant == cc.Ctor {
					next = cc.Target
					break
				}
			}
			idx = next
		case bounds.SwitchNodeIntRange:
			v, ok := resolveSwitchPathVal(nd.Path, args)
			if !ok || v.Kind != interp.ValUint {
				return -1, false
			}
			next := nd.DefaultTarget
			for _, ic := range nd.IntCases {
				if uintInSwitchRange(v.Uint, ic.Low, ic.High) {
					next = ic.Target
					break
				}
			}
			idx = next
		case bounds.SwitchNodeStringEq:
			v, ok := resolveSwitchPathVal(nd.Path, args)
			if !ok || v.Kind != interp.ValString {
				return -1, false
			}
			next := nd.DefaultTarget
			for _, sc := range nd.StringCases {
				if v.Str == sc.Value {
					next = sc.Target
					break
				}
			}
			idx = next
		default:
			return -1, false
		}
	}
	return -1, false
}

func resolveSwitchPathVal(path bounds.SwitchPath, args []interp.Value) (interp.Value, bool) {
	if path.Column < 0 || path.Column >= len(args) {
		return interp.Value{}, false
	}
	cur := args[path.Column]
	for _, fieldIdx := range path.Fields {
		if (cur.Kind != interp.ValCtor && cur.Kind != interp.ValTuple) || fieldIdx < 0 || fieldIdx >= len(cur.Elems) {
			return interp.Value{}, false
		}
		cur = cur.Elems[fieldIdx]
	}
	return cur, true
}

func uintInSwitchRange(u uint64, loStr, hiStr string) bool {
	lo, ok1 := parseUintOrBig(loStr)
	hi, ok2 := parseUintOrBig(hiStr)
	if !ok1 || !ok2 {
		return false
	}
	uv := new(big.Int).SetUint64(u)
	return uv.Cmp(lo) >= 0 && uv.Cmp(hi) <= 0
}

func parseUintOrBig(s string) (*big.Int, bool) {
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		return new(big.Int).SetUint64(u), true
	}
	bi, ok := new(big.Int).SetString(s, 10)
	return bi, ok
}

type tableSwitchFastPath struct {
	dag      *bounds.SwitchDAG
	argOrder []int
	armCells []string
	armValid []bool
}

func (f *tableSwitchFastPath) eval(args []interp.Value) (string, bool) {
	if f == nil || f.dag == nil {
		return "", false
	}
	scrutArgs := make([]interp.Value, len(f.argOrder))
	for i, argIdx := range f.argOrder {
		scrutArgs[i] = args[argIdx]
	}
	armIdx, ok := EvalSwitchDAG(f.dag, scrutArgs...)
	if !ok || armIdx < 0 || armIdx >= len(f.armValid) || !f.armValid[armIdx] {
		return "", false
	}
	return f.armCells[armIdx], true
}

func extractTopLevelCase(expr spec.ExprIR) *spec.IRCase {
	for expr != nil {
		switch e := expr.(type) {
		case *spec.IRCase:
			return e
		case *spec.IRReturn:
			expr = e.Value
		case *spec.IRSeq:
			if len(e.Steps) == 1 {
				expr = e.Steps[0]
				continue
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

func exprVarName(expr spec.ExprIR) (string, bool) {
	switch e := expr.(type) {
	case *spec.IRVar:
		return e.Name, true
	case *spec.IRMove:
		return e.Name, true
	case *spec.IRCopy:
		return e.Name, true
	default:
		return "", false
	}
}

func staticTableCellFromExpr(expr spec.ExprIR) (string, bool) {
	for expr != nil {
		switch e := expr.(type) {
		case *spec.IRReturn:
			expr = e.Value
		case *spec.IRSeq:
			if len(e.Steps) == 1 {
				expr = e.Steps[0]
				continue
			}
			return "", false
		case *spec.IRConst:
			switch e.Kind {
			case spec.ConstBool:
				if e.Bool {
					return "true", true
				}
				return "false", true
			case spec.ConstString:
				ok := strings.IndexFunc(e.Str, func(r rune) bool { return r < 0x20 || r > 0x7e }) < 0
				return e.Str, ok
			}
			return "", false
		case *spec.IRCtor:
			if len(e.Args) == 0 {
				return e.Variant, true
			}
			return "", false
		default:
			return "", false
		}
	}
	return "", false
}

func prepareTableSwitchFastPath(mod *spec.ModuleIR, ref spec.RefrainIR) *tableSwitchFastPath {
	cs := extractTopLevelCase(ref.Body)
	if cs == nil || len(cs.Scrutinees) == 0 || len(cs.Arms) == 0 {
		return nil
	}
	paramIdx := make(map[string]int, len(ref.Args))
	for i, a := range ref.Args {
		paramIdx[a.Name] = i
	}
	argOrder := make([]int, len(cs.Scrutinees))
	for i, s := range cs.Scrutinees {
		name, ok := exprVarName(s)
		if !ok {
			return nil
		}
		idx, found := paramIdx[name]
		if !found {
			return nil
		}
		argOrder[i] = idx
	}
	dag, _, diags := codegen.BuildCaseSwitchDAG(mod, cs, mod.Profile)
	if dag == nil {
		return nil
	}
	for _, d := range diags {
		if d != nil && d.Code != spec.ErrShadow {
			return nil
		}
	}
	armCells := make([]string, len(cs.Arms))
	armValid := make([]bool, len(cs.Arms))
	anyConst := false
	for i, arm := range cs.Arms {
		if arm.Guard != nil {
			continue
		}
		if cell, ok := staticTableCellFromExpr(arm.Body); ok {
			armCells[i] = cell
			armValid[i] = true
			anyConst = true
		}
	}
	if !anyConst {
		return nil
	}
	return &tableSwitchFastPath{
		dag:      dag,
		argOrder: argOrder,
		armCells: armCells,
		armValid: armValid,
	}
}
