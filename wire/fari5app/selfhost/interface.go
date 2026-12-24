// Package selfhost implements P6 Compiler Self-Hosting & 3-Stage Byte-for-Byte
// Reproducible Bootstrap for the Fari 5 Application Profile.
//
// Five compiler passes (lexer tables, parser tables/AST arena, type/effect/linear
// scope checker, plan verifier, and constant-folding/cost-scheduling optimizer)
// are authored in Fari 5 under passes/, compiled to standalone Go packages under
// gen/, and linked into cmd/selfhostc alongside the Go seed compiler core
// (frontend, ir, caps, emitgo).
package selfhost

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/format"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/ircheckpolicy"
)

// ProvenanceSeed marks generated pass libraries produced directly by the pure Go
// seed compiler before any self-hosted stage has executed.
const ProvenanceSeed = "seed"

// PassSpec identifies one self-hosted Fari 5 compiler pass.
type PassSpec struct {
	Name      string // logical pass name, e.g. "lexer_tables"
	SourceRel string // path relative to wire/fari5app/selfhost, e.g. "passes/lexer_tables.fari"
	GenRel    string // generated Go path relative to wire/fari5app/selfhost, e.g. "gen/lexertables/pass_gen.go"
	GoPackage string // emitted Go package identifier, e.g. "lexertables"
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

// LinkedPassProvenance captures the embedded digests of one gen/<pkg> pass
// compiled into a selfhostc binary.
type LinkedPassProvenance struct {
	Module          string `json:"module"`
	GoPackage       string `json:"go_package"`
	SourceDigest    string `json:"source_digest"`
	InterfaceDigest string `json:"interface_digest"`
	PlanDigest      string `json:"plan_digest"`
	AuditDigest     string `json:"audit_digest"`
	CompilerDigest  string `json:"compiler_digest"`
}

// CompilerProvenance records the exact pass libraries linked into a selfhostc
// stage binary and the deterministic digest binding them.
type CompilerProvenance struct {
	CompilerDigest string                 `json:"compiler_digest"`
	Passes         []LinkedPassProvenance `json:"passes"`
}

func renderIrParts(parts []ircheckpolicy.IrPart) string {
	var b bytes.Buffer
	for _, p := range parts {
		switch p.Kind {
		case ircheckpolicy.IrPartKind_IrText():
			b.WriteString(p.Text)
		case ircheckpolicy.IrPartKind_IrQuote():
			fmt.Fprintf(&b, "%q", p.Text)
		case ircheckpolicy.IrPartKind_IrUint():
			fmt.Fprintf(&b, "%d", p.Num)
		}
	}
	return b.String()
}

// ComputeCompilerDigest computes the deterministic SHA-256 identity of a
// selfhostc binary's 5 linked pass libraries.
//
// It binds each pass's Module, GoPackage, SourceDigest, InterfaceDigest,
// PlanDigest, and AuditDigest (intentionally excluding the pass's prior
// CompilerDigest so Seed -> Stage 1 -> Stage 2 -> Stage 3 transitions from
// seed to Stage-1 provenance and converges cleanly at Stage 2 == Stage 3).
func ComputeCompilerDigest(passes []LinkedPassProvenance) string {
	sorted := make([]LinkedPassProvenance, len(passes))
	copy(sorted, passes)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Module != sorted[j].Module {
			return sorted[i].Module < sorted[j].Module
		}
		return sorted[i].GoPackage < sorted[j].GoPackage
	})
	items := make([]ircheckpolicy.ProvEntry, len(sorted))
	for i, p := range sorted {
		items[i] = ircheckpolicy.ProvEntry{
			ModuleName: p.Module, GoPkg: p.GoPackage, SourceDigest: p.SourceDigest,
			InterfaceDigest: p.InterfaceDigest, PlanDigest: p.PlanDigest, AuditDigest: p.AuditDigest,
		}
	}
	if parts, err := ircheckpolicy.TryFormatCompilerProvenancePayload(items); err == nil {
		return SHA256Hex([]byte(renderIrParts(parts)))
	}
	var b bytes.Buffer
	b.WriteString("fari/selfhost/compiler-provenance/1\x00")
	for _, p := range sorted {
		fmt.Fprintf(&b, "%s|%s|%s|%s|%s|%s\n", p.Module, p.GoPackage, p.SourceDigest, p.InterfaceDigest, p.PlanDigest, p.AuditDigest)
	}
	return SHA256Hex(b.Bytes())
}

// PassAuditSummary captures the deterministic telemetry emitted by all 5 self-hosted
// compiler passes during compilation of a Fari 5 module.
type PassAuditSummary struct {
	LexTokensScanned        uint64 `json:"lex_tokens_scanned"`
	LexLines                uint64 `json:"lex_lines"`
	LexKeywordsClassified   uint64 `json:"lex_keywords_classified"`
	DeclCount               uint64 `json:"decl_count"`
	AstNodesVerified        uint64 `json:"ast_nodes_verified"`
	AstParenChecks          uint64 `json:"ast_paren_checks"`
	AstParensNeeded         uint64 `json:"ast_parens_needed"`
	AstPrecedenceChecksum   uint64 `json:"ast_precedence_checksum"`
	CheckedSymbols          uint64 `json:"checked_symbols"`
	CheckedBinaryOps        uint64 `json:"checked_binary_ops"`
	SkippedReusableScopeOps uint64 `json:"skipped_reusable_scope_ops"`
	PlanValid               bool   `json:"plan_valid"`
	PlanWorstSteps          uint64 `json:"plan_worst_steps"`
	PlanTotalSteps          uint64 `json:"plan_total_steps"`
	PlanReachableNodes      uint64 `json:"plan_reachable_nodes"`
	OptInputInsts           uint64 `json:"opt_input_insts"`
	OptFoldedConsts         uint64 `json:"opt_folded_consts"`
	OptDeadEliminated       uint64 `json:"opt_dead_eliminated"`
	OptOutputInsts          uint64 `json:"opt_output_insts"`
	OptPlanChecksum         uint64 `json:"opt_plan_checksum"`
}

// ComputeAuditDigest returns the canonical SHA-256 digest of a PassAuditSummary.
func ComputeAuditDigest(audit PassAuditSummary) (string, error) {
	raw, err := json.Marshal(audit)
	if err != nil {
		return "", fmt.Errorf("marshal pass audit summary: %w", err)
	}
	return SHA256Hex(append([]byte("fari/selfhost/pass-audit/1\x00"), raw...)), nil
}

// AttachProvenance appends deterministic self-hosted pass provenance constants
// to generated Go code and returns gofmt-formatted source.
func AttachProvenance(goCode []byte, auditDigest, compilerDigest string) ([]byte, error) {
	code, err := ircheckpolicy.TryCheckAttachProvenance(bytes.Contains(goCode, []byte("FariSelfHostAuditDigest")), bytes.Contains(goCode, []byte("FariSelfHostCompilerDigest")), auditDigest, compilerDigest)
	if err != nil {
		return nil, fmt.Errorf("check selfhost provenance: %w", err)
	}
	switch code {
	case 1:
		return nil, fmt.Errorf("selfhost provenance digests must be non-empty (audit=%q compiler=%q)", auditDigest, compilerDigest)
	case 2:
		return nil, fmt.Errorf("generated Go already contains selfhost provenance constants")
	}
	var buf bytes.Buffer
	buf.Write(goCode)
	if len(goCode) > 0 && goCode[len(goCode)-1] != '\n' {
		buf.WriteByte('\n')
	}
	parts, err := ircheckpolicy.TryFormatProvenanceConsts(auditDigest, compilerDigest)
	if err != nil {
		return nil, fmt.Errorf("format selfhost provenance consts: %w", err)
	}
	buf.WriteString(renderIrParts(parts))
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("gofmt generated Go with provenance: %w", err)
	}
	return formatted, nil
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
	ABI                    string            `json:"abi"`
	Edition                string            `json:"edition"`
	Module                 string            `json:"module"`
	GoPackage              string            `json:"go_package"`
	SourceDigest           string            `json:"source_digest"`
	CanonicalSourceDigest  string            `json:"canonical_source_digest"`
	InterfaceDigest        string            `json:"interface_digest"`
	PlanDigest             string            `json:"plan_digest"`
	SelfHostAuditDigest    string            `json:"selfhost_audit_digest"`
	SelfHostCompilerDigest string            `json:"selfhost_compiler_digest"`
	ExportedTypes          []string          `json:"exported_types"`
	ExportedFunctions      []ExportedFuncSig `json:"exported_functions"`
	SelfHostAudit          PassAuditSummary  `json:"selfhost_audit"`
}

// BuildInterfaceArtifact constructs the canonical sorted fari.application/1 interface artifact.
func BuildInterfaceArtifact(prog *ir.Program, vres *ir.VerifyResult, goPkg string, audit PassAuditSummary, auditDigest, compilerDigest string) InterfaceArtifact {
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
		ABI:                    ir.ABI,
		Edition:                ir.Edition,
		Module:                 prog.Module,
		GoPackage:              goPkg,
		SourceDigest:           vres.SourceDigest,
		CanonicalSourceDigest:  vres.CanonicalSourceDigest,
		InterfaceDigest:        vres.InterfaceDigest,
		PlanDigest:             vres.PlanDigest,
		SelfHostAuditDigest:    auditDigest,
		SelfHostCompilerDigest: compilerDigest,
		ExportedTypes:          expTypes,
		ExportedFunctions:      expFuncs,
		SelfHostAudit:          audit,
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
