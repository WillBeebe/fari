package fari4

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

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
		domains := make([][]interp.Value, len(ref.Args))
		rows := 1
		for i, arg := range ref.Args {
			typeName, names, values, ok := domain(arg.Type)
			if !ok {
				return nil, spec.NewDiag(spec.ErrTarget, arg.Span, "input %q of %q has type %s; a table input must be Bool or a choice without fields", arg.Name, ref.Name, arg.Type)
			}
			table.Inputs = append(table.Inputs, tableInput{Name: arg.Name, Type: typeName, Values: names})
			domains[i] = values
			rows *= len(values)
			if rows > maxTableRows {
				return nil, spec.NewDiag(spec.ErrLimit, ref.Span, "%q has more than %d rows", ref.Name, maxTableRows)
			}
		}
		table.Rows = make([]string, 0, rows)
		index := make([]int, len(domains))
		for row := 0; row < rows; row++ {
			args := make([]interp.Value, len(domains))
			for i, d := range domains {
				args[i] = d[index[i]]
			}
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
			for i := len(index) - 1; i >= 0; i-- {
				index[i]++
				if index[i] < len(domains[i]) {
					break
				}
				index[i] = 0
			}
		}
		out.Tables = append(out.Tables, table)
	}
	if len(out.Tables) == 0 {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "the table target requires an exported refrain or decision")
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
