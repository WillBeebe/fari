package spec

import (
	"sort"

	"github.com/WillBeebe/fari/wire/limits"
)

// Closed versioned go_custody profile constants and bounds.
const (
	CustodyProfileName    = "go-custody-v1"
	CustodyABIVersion     = "fari.custody/1"
	CustodyIssuerModule   = "custody"
	CustodyMinModulusBits = 3072
	CustodyMaxModulusBits = 8192
	CustodyMinAuthorities = 2
	CustodyMaxAuthorities = 64
)

// CustodyTypeSpec defines an issuer-owned nominal type admitted exclusively by
// TargetGoCustody. User code cannot declare or forge lookalikes.
type CustodyTypeSpec struct {
	Name       string
	Lineage    uint64
	Scoped     bool
	Use        UseDiscipline
	Secret     bool
	PublicProj bool
}

// CustodyOpSpec defines a closed custody primitive operation, its orchestration
// work cost, and its separate provider quota classification (provider crypto
// work is metered independently from Fari orchestration steps).
type CustodyOpSpec struct {
	Name          string
	StaticArity   int
	ArgCount      int
	EffectKind    EffectKind // empty when pure
	ProviderQuota string     // "none" or separate provider resource quota bucket
	Cost          PrimitiveCost
}

var custodyTypeTable = map[string]CustodyTypeSpec{
	"DealerSecret": {
		Name:    "DealerSecret",
		Lineage: 1,
		Scoped:  true,
		Use:     UseLinear,
		Secret:  true,
	},
	"ShareLease": {
		Name:    "ShareLease",
		Lineage: 2,
		Scoped:  true,
		Use:     UseLinear,
		Secret:  true,
	},
	"NextLeaseOrClosed": {
		Name:    "NextLeaseOrClosed",
		Lineage: 3,
		Scoped:  true,
		Use:     UseLinear,
		Secret:  true,
	},
	"TallyKeyLease": {
		Name:    "TallyKeyLease",
		Lineage: 4,
		Scoped:  true,
		Use:     UseLinear,
		Secret:  true,
	},
	"Ciphertext": {
		Name:    "Ciphertext",
		Lineage: 5,
		Scoped:  true,
		Use:     UseReusable,
		Secret:  false,
	},
	"CustodySnapshot": {
		Name:    "CustodySnapshot",
		Lineage: 6,
		Scoped:  true,
		Use:     UseReusable,
		Secret:  false,
	},
	"ShareProof": {
		Name:    "ShareProof",
		Lineage: 7,
		Scoped:  true,
		Use:     UseReusable,
		Secret:  false,
	},
	"PlaintextTally": {
		Name:    "PlaintextTally",
		Lineage: 8,
		Scoped:  true,
		Use:     UseAffine,
		Secret:  true,
	},
	"VerifiedTally": {
		Name:    "VerifiedTally",
		Lineage: 9,
		Scoped:  true,
		Use:     UseAffine,
		Secret:  true,
	},
	"PublicBundle": {
		Name:       "PublicBundle",
		Lineage:    10,
		Scoped:     true,
		Use:        UseReusable,
		Secret:     false,
		PublicProj: true,
	},
	"PublishedTally": {
		Name:       "PublishedTally",
		Lineage:    11,
		Scoped:     true,
		Use:        UseReusable,
		Secret:     false,
		PublicProj: true,
	},
	"CleanReceipt": {
		Name:       "CleanReceipt",
		Lineage:    12,
		Scoped:     false,
		Use:        UseReusable,
		Secret:     false,
		PublicProj: true,
	},
	"CleanFailure": {
		Name:       "CleanFailure",
		Lineage:    13,
		Scoped:     false,
		Use:        UseReusable,
		Secret:     false,
		PublicProj: true,
	},
	"CustodyParams": {
		Name:       "CustodyParams",
		Lineage:    14,
		Scoped:     false,
		Use:        UseReusable,
		Secret:     false,
		PublicProj: true,
	},
}

var custodyOpTable = map[string]CustodyOpSpec{
	"checkStaticParams": {
		Name:          "checkStaticParams",
		StaticArity:   3,
		ArgCount:      0,
		ProviderQuota: "none",
		Cost:          PrimitiveCost{Steps: 1},
	},
	"checkStaticModulus": {
		Name:          "checkStaticModulus",
		StaticArity:   1,
		ArgCount:      0,
		ProviderQuota: "none",
		Cost:          PrimitiveCost{Steps: 1},
	},
	"refineParams": {
		Name:          "refineParams",
		StaticArity:   0,
		ArgCount:      3,
		ProviderQuota: "none",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"refineModulus": {
		Name:          "refineModulus",
		StaticArity:   0,
		ArgCount:      1,
		ProviderQuota: "none",
		Cost:          PrimitiveCost{Steps: 1},
	},
	"beginSetup": {
		Name:          "beginSetup",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffCommit,
		ProviderQuota: "dealer_keygen",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"finishSetup": {
		Name:          "finishSetup",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffCommit,
		ProviderQuota: "dealer_distribute",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"abortSetup": {
		Name:          "abortSetup",
		StaticArity:   0,
		ArgCount:      1,
		EffectKind:    EffCommit,
		ProviderQuota: "dealer_cleanup",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"contribute": {
		Name:          "contribute",
		StaticArity:   0,
		ArgCount:      3,
		EffectKind:    EffCommit,
		ProviderQuota: "partial_decrypt",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"closeLease": {
		Name:          "closeLease",
		StaticArity:   0,
		ArgCount:      1,
		EffectKind:    EffCommit,
		ProviderQuota: "share_cleanup",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"closeNextLease": {
		Name:          "closeNextLease",
		StaticArity:   0,
		ArgCount:      1,
		EffectKind:    EffCommit,
		ProviderQuota: "share_cleanup",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"verifyCiphertext": {
		Name:          "verifyCiphertext",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffRead,
		ProviderQuota: "ballot_verify",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"verifyShareProof": {
		Name:          "verifyShareProof",
		StaticArity:   0,
		ArgCount:      3,
		EffectKind:    EffRead,
		ProviderQuota: "partial_verify",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"combineTally": {
		Name:          "combineTally",
		StaticArity:   0,
		ArgCount:      3,
		EffectKind:    EffCommit,
		ProviderQuota: "threshold_combine",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"beginTallyKey": {
		Name:          "beginTallyKey",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffCommit,
		ProviderQuota: "single_keygen",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"decryptTally": {
		Name:          "decryptTally",
		StaticArity:   0,
		ArgCount:      3,
		EffectKind:    EffCommit,
		ProviderQuota: "single_decrypt",
		Cost:          PrimitiveCost{Steps: 4},
	},
	"abortTallyKey": {
		Name:          "abortTallyKey",
		StaticArity:   0,
		ArgCount:      1,
		EffectKind:    EffCommit,
		ProviderQuota: "single_cleanup",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"verifyTally": {
		Name:          "verifyTally",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffRead,
		ProviderQuota: "tally_verify",
		Cost:          PrimitiveCost{Steps: 2},
	},
	"releaseTally": {
		Name:          "releaseTally",
		StaticArity:   0,
		ArgCount:      2,
		EffectKind:    EffRelease,
		ProviderQuota: "none",
		Cost:          PrimitiveCost{Steps: 2},
	},
}

// CustodyTypeNames returns all issuer-owned custody nominal names in deterministic order.
func CustodyTypeNames() []string {
	out := make([]string, 0, len(custodyTypeTable))
	for k := range custodyTypeTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CustodyOpNames returns all reserved custody operation names in deterministic order.
func CustodyOpNames() []string {
	out := make([]string, 0, len(custodyOpTable))
	for k := range custodyOpTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// LookupCustodyType returns the trusted issuer specification for name.
func LookupCustodyType(name string) (CustodyTypeSpec, bool) {
	cs, ok := custodyTypeTable[name]
	return cs, ok
}

// LookupCustodyOp returns the trusted specification for a custody primitive.
func LookupCustodyOp(name string) (CustodyOpSpec, bool) {
	op, ok := custodyOpTable[name]
	return op, ok
}

// IsReservedCustodyType reports whether name is a reserved go_custody nominal
// or domain alias name that user declarations cannot shadow.
func IsReservedCustodyType(name string) bool {
	if name == "ModulusBits" || name == "Authorities" {
		return true
	}
	_, ok := custodyTypeTable[name]
	return ok
}

// IsReservedCustodyOp reports whether name is a reserved go_custody operation.
func IsReservedCustodyOp(name string) bool {
	_, ok := custodyOpTable[name]
	return ok
}

// CustodyNominalType constructs the canonical issuer-owned *TNominal for name.
func CustodyNominalType(name string, scope ScopeID) (*TNominal, bool) {
	cs, ok := custodyTypeTable[name]
	if !ok {
		return nil, false
	}
	var args []StaticVal
	if cs.Scoped {
		args = []StaticVal{{Kind: Kind{Tag: KindScope}, Scope: scope}}
	}
	return &TNominal{
		ID:      NominalID{Module: CustodyIssuerModule, Name: cs.Name, Lineage: cs.Lineage},
		Opaque:  true,
		Args:    args,
		Derives: map[PredicateKind]bool{},
		Use:     cs.Use,
	}, true
}

// IsCustodyIssuerNominal reports whether t (unwrapped) carries the reserved
// custody issuer module identity (even if malformed).
func IsCustodyIssuerNominal(t Type) bool {
	if t == nil {
		return false
	}
	in, _ := UnwrapLabel(Deref(t))
	nom, ok := in.(*TNominal)
	return ok && nom.ID.Module == CustodyIssuerModule
}

// ValidateCustodyNominal verifies that nom conforms strictly to the trusted
// issuer-owned CustodyTypeSpec (lineage, opacity, discipline, empty derives,
// and scope argument shape). Returns an error description when malformed.
func ValidateCustodyNominal(nom *TNominal) (CustodyTypeSpec, ScopeID, string) {
	if nom == nil || nom.ID.Module != CustodyIssuerModule {
		return CustodyTypeSpec{}, "", "not a custody issuer nominal"
	}
	cs, ok := custodyTypeTable[nom.ID.Name]
	if !ok {
		return CustodyTypeSpec{}, "", "unknown issuer custody type " + nom.ID.Name
	}
	if nom.ID.Lineage != cs.Lineage {
		return CustodyTypeSpec{}, "", "tampered lineage on custody type " + cs.Name
	}
	if !nom.Opaque {
		return CustodyTypeSpec{}, "", "custody type " + cs.Name + " must be opaque"
	}
	if nom.Use != cs.Use {
		return CustodyTypeSpec{}, "", "tampered use discipline on custody type " + cs.Name
	}
	for k, v := range nom.Derives {
		if v {
			return CustodyTypeSpec{}, "", "custody type " + cs.Name + " cannot derive " + string(k)
		}
	}
	if cs.Scoped {
		if len(nom.Args) != 1 || nom.Args[0].Kind.Tag != KindScope || nom.Args[0].Scope == "" {
			return CustodyTypeSpec{}, "", "scoped custody type " + cs.Name + " requires exactly 1 non-empty Scope argument"
		}
		return cs, nom.Args[0].Scope, ""
	}
	if len(nom.Args) != 0 {
		return CustodyTypeSpec{}, "", "unscoped custody type " + cs.Name + " accepts 0 static arguments"
	}
	return cs, "", ""
}

// LookupCustodyNominal extracts the verified CustodyTypeSpec and ScopeID from t.
func LookupCustodyNominal(t Type) (CustodyTypeSpec, ScopeID, bool) {
	if t == nil {
		return CustodyTypeSpec{}, "", false
	}
	in, _ := UnwrapLabel(Deref(t))
	nom, ok := in.(*TNominal)
	if !ok || nom.ID.Module != CustodyIssuerModule {
		return CustodyTypeSpec{}, "", false
	}
	cs, sc, errMsg := ValidateCustodyNominal(nom)
	if errMsg != "" {
		return CustodyTypeSpec{}, "", false
	}
	return cs, sc, true
}

// IsCustodyHandleType reports whether t (unwrapped) is an issuer-owned custody nominal.
func IsCustodyHandleType(t Type) bool {
	return IsCustodyIssuerNominal(t)
}

// IsCustodySecretType reports whether t (unwrapped) is a private custody secret
// capability or unreleased tally (fails closed on malformed custody nominals).
func IsCustodySecretType(t Type) bool {
	if t == nil {
		return false
	}
	in, _ := UnwrapLabel(Deref(t))
	nom, ok := in.(*TNominal)
	if !ok || nom.ID.Module != CustodyIssuerModule {
		return false
	}
	cs, ok := custodyTypeTable[nom.ID.Name]
	if !ok {
		return true // fail closed on unknown custody issuer nominal
	}
	return cs.Secret
}

// ContainsCustodyType reports whether t structurally contains any issuer-owned custody type.
func ContainsCustodyType(t Type) bool {
	return walkTypePred(t, IsCustodyHandleType)
}

// ContainsCustodySecret reports whether t structurally contains any private custody secret.
func ContainsCustodySecret(t Type) bool {
	return walkTypePred(t, IsCustodySecretType)
}

func walkTypePred(t Type, pred func(Type) bool) bool {
	if t == nil {
		return false
	}
	t = Deref(t)
	if pred(t) {
		return true
	}
	switch x := t.(type) {
	case *TLabeled:
		return walkTypePred(x.Inner, pred)
	case *TSeq:
		return walkTypePred(x.Elem, pred)
	case *TTuple:
		for _, e := range x.Elems {
			if walkTypePred(e, pred) {
				return true
			}
		}
	case *TRecord:
		for _, f := range x.Fields {
			if walkTypePred(f.Type, pred) {
				return true
			}
		}
	case *TOption:
		return walkTypePred(x.Elem, pred)
	case *TResult:
		return walkTypePred(x.Ok, pred) || walkTypePred(x.Err, pred)
	case *TNominal:
		for _, a := range x.Args {
			if (a.Kind.Tag == KindType || a.Kind.Tag == KindData) && walkTypePred(a.Type, pred) {
				return true
			}
			if a.Kind.Tag == KindRow && a.Row != nil && walkTypePred(a.Row, pred) {
				return true
			}
		}
	case *TFn:
		for _, p := range x.Params {
			if walkTypePred(p, pred) {
				return true
			}
		}
		return walkTypePred(x.Ret, pred)
	case *TExists:
		for _, w := range x.Where {
			if walkTypePred(w.TypeArg, pred) {
				return true
			}
		}
		return walkTypePred(x.Body, pred)
	case *TIndex:
		return walkTypePred(x.Key, pred) || walkTypePred(x.Value, pred)
	case *TSet:
		return walkTypePred(x.Key, pred)
	case *TTree:
		return walkTypePred(x.Elem, pred)
	case *TTicket:
		return walkTypePred(x.Payload, pred)
	case *TRound:
		return walkTypePred(x.Payload, pred)
	case *TReply:
		return walkTypePred(x.Payload, pred)
	case *TSnapshot:
		return walkTypePred(x.Elem, pred)
	case *TPatch:
		return walkTypePred(x.Elem, pred)
	case *TEvent:
		return walkTypePred(x.Elem, pred)
	case *TCodec:
		return walkTypePred(x.Elem, pred) || walkTypePred(x.Alphabet, pred)
	case *TPreserved:
		return walkTypePred(x.Elem, pred)
	}
	return false
}

// GoCustodyPrimitiveWorkTable returns the closed static orchestration work table
// for the go_custody profile. Banned IO, audio, recording, publishing, stream,
// actor, generic release, generic encoding, and inspection primitives are
// deliberately absent.
func GoCustodyPrimitiveWorkTable() map[string]PrimitiveCost {
	tbl := map[string]PrimitiveCost{
		// Safe pure orchestration primitives only.
		"len":             {Steps: 1},
		"head":            {Steps: 1},
		"first_of":        {Steps: 1},
		"at":              {Steps: 1},
		"get":             {Steps: 1},
		"append":          {Steps: 1, PerElement: 1},
		"map":             {Steps: 1, PerElement: 1},
		"filter":          {Steps: 1, PerElement: 1},
		"partition":       {Steps: 1, PerElement: 1},
		"zip":             {Steps: 1, PerElement: 1},
		"zip_checked":     {Steps: 1, PerElement: 1},
		"zip_shortest":    {Steps: 1, PerElement: 1},
		"freeze":          {Steps: 1},
		"fields":          {Steps: 1},
		"narrow":          {Steps: 1},
		"eq":              {Steps: 1},
		"checked_add":     {Steps: 1},
		"checked_sub":     {Steps: 1},
		"checked_mul":     {Steps: 1},
		"checked_div":     {Steps: 1},
		"checked_percent": {Steps: 1},
		"move":            {Steps: 0},
		"copy":            {Steps: 1},
		"drop":            {Steps: 1},
	}
	for name, op := range custodyOpTable {
		tbl[name] = op.Cost
	}
	return tbl
}

// GoCustodyProfile returns the closed, versioned go-custody-v1 conformance profile.
func GoCustodyProfile() Profile {
	return Profile{
		Name:                   CustodyProfileName,
		Target:                 TargetGoCustody,
		MaxTypeNesting:         DefaultMaxTypeNesting,
		MaxStaticBinders:       DefaultMaxStaticBinders,
		MaxOpenRowTails:        DefaultMaxOpenRowTails,
		MaxTypeNodes:           DefaultMaxTypeNodes,
		MaxClosedInstances:     DefaultMaxClosedInstances,
		MaxCoeffBits:           DefaultMaxCoeffBits,
		MaxConstraintsPerBody:  DefaultMaxConstraintsPerBody,
		MaxProofStepsAndSplits: DefaultMaxProofStepsAndSplits,
		MaxFiniteEnum:          DefaultMaxFiniteEnum,
		MaxExpandedSteps:       DefaultMaxExpandedSteps,
		MaxTokensPerFile:       DefaultMaxTokensPerFile,
		MaxParseNesting:        DefaultMaxParseNesting,
		MaxDecls:               DefaultMaxDecls,
		MaxMountedOccurrences:  DefaultMaxMountedCompact,
		AllowAnimation:         false,
		Wire:                   limits.V1,
		Primitives:             GoCustodyPrimitiveWorkTable(),
	}
}
