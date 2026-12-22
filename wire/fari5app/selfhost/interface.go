// Package selfhost implements P6 Substantial Compiler Self-Hosting & 3-Stage
// Byte-for-Byte Reproducible Bootstrap for the Fari 5 Application Profile.
//
// Five substantial compiler passes are authored in Fari 5 under passes/ using
// bounded ADTs, arena IDs, builders, symbol tables, sets, and worklists, then
// compiled to standalone Go packages under gen/ and executed inside cmd/selfhostc.
package selfhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// PassSpec identifies one self-hosted Fari 5 compiler pass.
type PassSpec struct {
	Name       string // logical pass name, e.g. "lexer_tables"
	SourceRel  string // path relative to wire/fari5app/selfhost, e.g. "passes/lexer_tables.fari"
	GenRel     string // generated Go path relative to wire/fari5app/selfhost, e.g. "gen/lexertables/pass_gen.go"
	GoPackage  string // emitted Go package identifier, e.g. "lexertables"
}

// DefaultPasses returns the canonical 5 self-hosted Fari 5 compiler passes in pipeline order.
func DefaultPasses() []PassSpec {
	return []PassSpec{
		{
			Name:      "lexer_tables",
			SourceRel: "passes/lexer_tables.fari",
			GenRel:    "gen/lexertables/pass_gen.go",
			GoPackage: "lexertables",
		},
		{
			Name:      "parser_tables",
			SourceRel: "passes/parser_tables.fari",
			GenRel:    "gen/parsertables/pass_gen.go",
			GoPackage: "parsertables",
		},
		{
			Name:      "type_effect_check",
			SourceRel: "passes/type_effect_check.fari",
			GenRel:    "gen/typeeffectcheck/pass_gen.go",
			GoPackage: "typeeffectcheck",
		},
		{
			Name:      "plan_verify",
			SourceRel: "passes/plan_verify.fari",
			GenRel:    "gen/planverify/pass_gen.go",
			GoPackage: "planverify",
		},
		{
			Name:      "lower_opt",
			SourceRel: "passes/lower_opt.fari",
			GenRel:    "gen/loweropt/pass_gen.go",
			GoPackage: "loweropt",
		},
	}
}

// PassAuditSummary captures the deterministic telemetry emitted by all 5 self-hosted
// compiler passes during compilation of a Fari 5 module.
type PassAuditSummary struct {
	LexTokensScanned   uint64 `json:"lex_tokens_scanned"`
	LexLines           uint64 `json:"lex_lines"`
	DeclCount          uint64 `json:"decl_count"`
	AstNodesVerified   uint64 `json:"ast_nodes_verified"`
	CheckedSymbols     uint64 `json:"checked_symbols"`
	PlanValid          bool   `json:"plan_valid"`
	PlanWorstSteps     uint64 `json:"plan_worst_steps"`
	PlanTotalSteps     uint64 `json:"plan_total_steps"`
	PlanReachableNodes uint64 `json:"plan_reachable_nodes"`
	OptFoldedConsts    uint64 `json:"opt_folded_consts"`
	OptDeadEliminated  uint64 `json:"opt_dead_eliminated"`
	OptOutputInsts     uint64 `json:"opt_output_insts"`
	OptPlanChecksum    uint64 `json:"opt_plan_checksum"`
}

// ExportedFuncSig describes one exported function in a fari.application/1 interface JSON.
type ExportedFuncSig struct {
	Name       string   `json:"name"`
	IsDecision bool     `json:"is_decision"`
	Params     []string `json:"params"`
	Return     string   `json:"return"`
	Effects    []string `json:"effects,omitempty"`
}

// InterfaceArtifact is the canonical, deterministic fari.application/1 interface JSON
// emitted alongside generated Go code for every compiled module.
type InterfaceArtifact struct {
	ABI                   string            `json:"abi"`
	Edition               string            `json:"edition"`
	Module                string            `json:"module"`
	GoPackage             string            `json:"go_package"`
	SourceDigest          string            `json:"source_digest"`
	CanonicalSourceDigest string            `json:"canonical_source_digest"`
	InterfaceDigest       string            `json:"interface_digest"`
	PlanDigest            string            `json:"plan_digest"`
	ExportedTypes         []string          `json:"exported_types"`
	ExportedFunctions     []ExportedFuncSig `json:"exported_functions"`
	SelfHostAudit         PassAuditSummary  `json:"selfhost_audit"`
}

// BuildInterfaceArtifact constructs the canonical sorted fari.application/1 interface artifact.
func BuildInterfaceArtifact(prog *ir.Program, vres *ir.VerifyResult, goPkg string, audit PassAuditSummary) InterfaceArtifact {
	var expTypes []string
	for _, td := range prog.Types {
		if td.Export {
			expTypes = append(expTypes, td.Name)
		}
	}
	sort.Strings(expTypes)

	var expFuncs []ExportedFuncSig
	for _, fn := range prog.Functions {
		if !fn.Export {
			continue
		}
		ps := make([]string, len(fn.Params))
		for i, p := range fn.Params {
			ps[i] = p.Name + ": " + p.Type.String()
		}
		effs := make([]string, len(fn.Effects))
		for i, e := range fn.Effects {
			effs[i] = string(e)
		}
		sort.Strings(effs)
		expFuncs = append(expFuncs, ExportedFuncSig{
			Name:       fn.Name,
			IsDecision: fn.IsDecision,
			Params:     ps,
			Return:     fn.Return.String(),
			Effects:    effs,
		})
	}
	sort.Slice(expFuncs, func(i, j int) bool { return expFuncs[i].Name < expFuncs[j].Name })

	return InterfaceArtifact{
		ABI:                   ir.ABI,
		Edition:               ir.Edition,
		Module:                prog.Module,
		GoPackage:             goPkg,
		SourceDigest:          vres.SourceDigest,
		CanonicalSourceDigest: vres.CanonicalSourceDigest,
		InterfaceDigest:       vres.InterfaceDigest,
		PlanDigest:            vres.PlanDigest,
		ExportedTypes:         expTypes,
		ExportedFunctions:     expFuncs,
		SelfHostAudit:         audit,
	}
}

// MarshalCanonicalInterface renders a deterministic, indented UTF-8 JSON document with trailing newline.
func MarshalCanonicalInterface(art InterfaceArtifact) ([]byte, error) {
	raw, err := json.MarshalIndent(art, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// SHA256Hex computes the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
