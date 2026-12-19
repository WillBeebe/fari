package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/format"
	"go/token"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CustodyOptions configures deterministic Go custody driver emission for
// Fari 4 modules checked and independently rechecked under TargetGoCustody.
type CustodyOptions struct {
	// Package is the Go package name for the generated driver file. Must be a
	// valid importable Go identifier (not "_" or "main").
	Package string
	// SourceDigest optionally overrides the embedded source SHA-256 hex digest.
	SourceDigest string
}

type custodyHandleMeta struct {
	fariName  string
	goName    string
	kindConst string
	mintName  string
	scoped    bool
}

var custodyHandles = []custodyHandleMeta{
	{fariName: "DealerSecret", goName: "dealerSecret", kindConst: "custodyKindDealerSecret", mintName: "mintDealerSecretHandle", scoped: true},
	{fariName: "ShareLease", goName: "shareLease", kindConst: "custodyKindShareLease", mintName: "mintShareLeaseHandle", scoped: true},
	{fariName: "NextLeaseOrClosed", goName: "nextLeaseOrClosed", kindConst: "custodyKindNextLeaseOrClosed", mintName: "mintNextLeaseOrClosedHandle", scoped: true},
	{fariName: "TallyKeyLease", goName: "tallyKeyLease", kindConst: "custodyKindTallyKeyLease", mintName: "mintTallyKeyLeaseHandle", scoped: true},
	{fariName: "Ciphertext", goName: "ciphertext", kindConst: "custodyKindCiphertext", mintName: "mintCiphertextHandle", scoped: true},
	{fariName: "CustodySnapshot", goName: "custodySnapshot", kindConst: "custodyKindCustodySnapshot", mintName: "mintCustodySnapshotHandle", scoped: true},
	{fariName: "ShareProof", goName: "shareProof", kindConst: "custodyKindShareProof", mintName: "mintShareProofHandle", scoped: true},
	{fariName: "PlaintextTally", goName: "plaintextTally", kindConst: "custodyKindPlaintextTally", mintName: "mintPlaintextTallyHandle", scoped: true},
	{fariName: "VerifiedTally", goName: "verifiedTally", kindConst: "custodyKindVerifiedTally", mintName: "mintVerifiedTallyHandle", scoped: true},
	{fariName: "PublicBundle", goName: "publicBundle", kindConst: "custodyKindPublicBundle", mintName: "mintPublicBundleHandle", scoped: true},
	{fariName: "PublishedTally", goName: "publishedTally", kindConst: "custodyKindPublishedTally", mintName: "mintPublishedTallyHandle", scoped: true},
	{fariName: "CleanReceipt", goName: "cleanReceipt", kindConst: "custodyKindCleanReceipt", mintName: "mintCleanReceiptHandle", scoped: false},
	{fariName: "CleanFailure", goName: "cleanFailure", kindConst: "custodyKindCleanFailure", mintName: "mintCleanFailureHandle", scoped: false},
	{fariName: "CommitPermit", goName: "commitPermit", kindConst: "custodyKindCommitPermit", mintName: "mintCommitPermitHandle", scoped: true},
	{fariName: "WritePermit", goName: "writePermit", kindConst: "custodyKindWritePermit", mintName: "mintWritePermitHandle", scoped: true},
	{fariName: "ReleasePermit", goName: "releasePermit", kindConst: "custodyKindReleasePermit", mintName: "mintReleasePermitHandle", scoped: true},
}

var custodyHandleByName = func() map[string]custodyHandleMeta {
	m := make(map[string]custodyHandleMeta, len(custodyHandles))
	for _, h := range custodyHandles {
		m[h.fariName] = h
	}
	return m
}()

// EmitGoCustody lowers an independently kernel-rechecked TargetGoCustody
// ModuleIR into deterministic, gofmt-canonical, stdlib-only Go source with:
//   - a closed package-private custodyHost interface (14 custody operations),
//   - a narrow package-private custodyDriver and handle structs (zero raw-byte
//     constructors or accessors, zero exported handles, redacted formatting),
//   - zero private table lowering or opaque-byte emitters,
//   - exact source SHA-256 digest and CustodyABI = "fari.custody/1".
func EmitGoCustody(mod *spec.ModuleIR, opt CustodyOptions) ([]byte, *spec.Diag) {
	if !token.IsIdentifier(opt.Package) || opt.Package == "_" || opt.Package == "main" {
		return nil, spec.NewDiag(
			spec.ErrTarget,
			spec.Span{},
			"go_custody expects an importable Go package name, got %q",
			opt.Package,
		)
	}
	if mod == nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target requires a non-nil ModuleIR")
	}
	if !mod.Admission.Rechecked || !mod.Admission.Admitted {
		return nil, spec.NewDiag(
			spec.ErrProof,
			spec.Span{},
			"go_custody refuses un-rechecked or unadmitted ModuleIR (Rechecked=%v Admitted=%v)",
			mod.Admission.Rechecked, mod.Admission.Admitted,
		)
	}
	if mod.Admission.Target != spec.TargetGoCustody || mod.Profile.Target != spec.TargetGoCustody || mod.Profile.Name != spec.CustodyProfileName {
		return nil, spec.NewDiag(
			spec.ErrTarget,
			spec.Span{},
			"go_custody requires profile %q and target %q (got profile=%q target=%q admission=%q)",
			spec.CustodyProfileName, spec.TargetGoCustody, mod.Profile.Name, mod.Profile.Target, mod.Admission.Target,
		)
	}
	if _, d := CheckTargetAdmission(mod, spec.TargetGoCustody); d != nil {
		return nil, d
	}
	if len(mod.TopLevel) > 0 {
		return nil, spec.NewDiag(spec.ErrTarget, mod.TopLevel[0].IRSpan(), "go_custody forbids top-level statements")
	}
	if len(mod.Protocols) > 0 {
		return nil, spec.NewDiag(spec.ErrTarget, mod.Protocols[0].Span, "go_custody forbids session protocols")
	}
	for _, td := range mod.Types {
		if spec.IsReservedCustodyType(td.ID.Name) || isPermitName(td.ID.Name) {
			return nil, spec.NewDiag(spec.ErrAuth, td.Span, "go_custody forbids shadowing reserved type %q", td.ID.Name)
		}
		if td.Opaque {
			return nil, spec.NewDiag(spec.ErrTarget, td.Span, "go_custody forbids user-declared opaque type %q (no raw-byte opaque emitter)", td.ID.Name)
		}
	}
	for _, rd := range mod.Records {
		if spec.IsReservedCustodyType(rd.ID.Name) || isPermitName(rd.ID.Name) {
			return nil, spec.NewDiag(spec.ErrAuth, rd.Span, "go_custody forbids shadowing reserved type %q", rd.ID.Name)
		}
	}
	for _, cd := range mod.Choices {
		if spec.IsReservedCustodyType(cd.ID.Name) || isPermitName(cd.ID.Name) {
			return nil, spec.NewDiag(spec.ErrAuth, cd.Span, "go_custody forbids shadowing reserved type %q", cd.ID.Name)
		}
	}
	for _, ref := range mod.Refrains {
		if spec.IsReservedCustodyOp(ref.Name) {
			return nil, spec.NewDiag(spec.ErrAuth, ref.Span, "go_custody forbids shadowing reserved custody op %q", ref.Name)
		}
		if d := walkExprIR(ref.Body, func(cur spec.ExprIR) *spec.Diag {
			switch x := cur.(type) {
			case *spec.IRFrameSend:
				return spec.NewDiag(spec.ErrTarget, x.Span, "go_custody forbids stream frame sends in %s", ref.Name)
			case *spec.IRServe:
				return spec.NewDiag(spec.ErrTarget, x.Span, "go_custody forbids serve statements in %s", ref.Name)
			case *spec.IRAbort:
				return spec.NewDiag(spec.ErrTarget, x.Span, "go_custody forbids IRAbort in %s", ref.Name)
			case *spec.IRUsing:
				return spec.NewDiag(spec.ErrTarget, x.Span, "go_custody forbids using statements in %s", ref.Name)
			case *spec.IRPrim:
				if isCustodyCodegenBannedOp(x.Op) {
					return spec.NewDiag(spec.ErrTarget, x.Span, "go_custody forbids primitive %q in %s", x.Op, ref.Name)
				}
			}
			return nil
		}); d != nil {
			return nil, d
		}
	}

	e := newCustodyEmitter(mod, opt)
	if d := e.emitAll(); d != nil {
		return nil, d
	}

	raw := e.assemble()
	formatted, err := format.Source(raw)
	if err != nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "internal custody codegen format error: %v", err)
	}
	return formatted, nil
}

func isPermitName(name string) bool {
	return name == "CommitPermit" || name == "WritePermit" || name == "ReleasePermit" || name == "SendPermit"
}

func isCustodyCodegenBannedOp(op string) bool {
	switch op {
	case "play", "play_cue", "publish", "release", "submit", "await", "all", "any",
		"open_writer", "append_writer", "finish_writer", "encode", "decode",
		"decode_preserved", "reemit", "derive_packed1", "inspect", "checksum",
		"same_receipt", "same_tokens", "neq_tokens", "compose_patch", "propose", "commit",
		"payload_pcm", "source_pcm", "windowed_search", "verify_receipt", "record", "present",
		"supervise", "clock", "now", "sleep":
		return true
	default:
		return false
	}
}

type custodyEmitter struct {
	mod          *spec.ModuleIR
	opt          CustodyOptions
	sourceDigest string

	imports map[string]bool
	body    bytes.Buffer

	records  map[string]spec.RecordDefIR
	choices  map[string]spec.ChoiceDefIR
	types    map[string]spec.TypeDefIR
	refrains map[string]spec.RefrainIR

	privateRecord map[string]bool
	privateChoice map[string]bool
	privateType   map[string]bool

	tmpSeq     int
	typeParams map[string]bool
	natParams  map[string]string
	curRet     spec.Type
}

func newCustodyEmitter(mod *spec.ModuleIR, opt CustodyOptions) *custodyEmitter {
	digest := opt.SourceDigest
	if digest == "" {
		digest = mod.Interface.SourceDigest
	}
	if digest == "" && mod.Source != nil && len(mod.Source.Bytes) > 0 {
		sum := sha256.Sum256(mod.Source.Bytes)
		digest = hex.EncodeToString(sum[:])
	}
	e := &custodyEmitter{
		mod:           mod,
		opt:           opt,
		sourceDigest:  digest,
		imports:       map[string]bool{"errors": true},
		records:       make(map[string]spec.RecordDefIR, len(mod.Records)),
		choices:       make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		types:         make(map[string]spec.TypeDefIR, len(mod.Types)),
		refrains:      make(map[string]spec.RefrainIR, len(mod.Refrains)),
		privateRecord: make(map[string]bool),
		privateChoice: make(map[string]bool),
		privateType:   make(map[string]bool),
	}
	for _, r := range mod.Records {
		e.records[r.ID.Name] = r
	}
	for _, c := range mod.Choices {
		e.choices[c.ID.Name] = c
	}
	for _, t := range mod.Types {
		e.types[t.ID.Name] = t
	}
	for _, rf := range mod.Refrains {
		e.refrains[rf.Name] = rf
	}
	e.computePrivateUserTypes()
	return e
}

// computePrivateUserTypes marks any user record or choice that transitively
// contains a custody handle or permit as package-private so no custody handle
// can ever leak across the generated package boundary.
func (e *custodyEmitter) computePrivateUserTypes() {
	var containsPrivate func(t spec.Type, seen map[string]bool) bool
	containsPrivate = func(t spec.Type, seen map[string]bool) bool {
		if t == nil {
			return false
		}
		t, _ = spec.UnwrapLabel(spec.Deref(t))
		if spec.ContainsCustodyType(t) {
			return true
		}
		switch x := t.(type) {
		case *spec.TPermit:
			return true
		case *spec.TSeq:
			return containsPrivate(x.Elem, seen)
		case *spec.TOption:
			return containsPrivate(x.Elem, seen)
		case *spec.TResult:
			return containsPrivate(x.Ok, seen) || containsPrivate(x.Err, seen)
		case *spec.TTuple:
			for _, el := range x.Elems {
				if containsPrivate(el, seen) {
					return true
				}
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				if containsPrivate(f.Type, seen) {
					return true
				}
			}
		case *spec.TNominal:
			if seen[x.ID.Name] {
				return false
			}
			seen[x.ID.Name] = true
			defer delete(seen, x.ID.Name)
			if e.privateRecord[x.ID.Name] || e.privateChoice[x.ID.Name] || e.privateType[x.ID.Name] {
				return true
			}
			if td, ok := e.types[x.ID.Name]; ok && containsPrivate(td.Body, seen) {
				return true
			}
			if rd, ok := e.records[x.ID.Name]; ok {
				for _, f := range rd.Fields {
					if containsPrivate(f.Type, seen) {
						return true
					}
				}
			}
			if cd, ok := e.choices[x.ID.Name]; ok {
				for _, v := range cd.Variants {
					for _, f := range v.Fields {
						if containsPrivate(f.Type, seen) {
							return true
						}
					}
				}
			}
			for _, a := range x.Args {
				if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && containsPrivate(a.Type, seen) {
					return true
				}
			}
		}
		return false
	}

	for changed := true; changed; {
		changed = false
		for _, td := range e.mod.Types {
			if e.privateType[td.ID.Name] {
				continue
			}
			if containsPrivate(td.Body, map[string]bool{}) {
				e.privateType[td.ID.Name] = true
				changed = true
			}
		}
		for _, rd := range e.mod.Records {
			if e.privateRecord[rd.ID.Name] {
				continue
			}
			for _, f := range rd.Fields {
				if containsPrivate(f.Type, map[string]bool{}) {
					e.privateRecord[rd.ID.Name] = true
					changed = true
					break
				}
			}
		}
		for _, cd := range e.mod.Choices {
			if e.privateChoice[cd.ID.Name] {
				continue
			}
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					if containsPrivate(f.Type, map[string]bool{}) {
						e.privateChoice[cd.ID.Name] = true
						changed = true
						break
					}
				}
				if e.privateChoice[cd.ID.Name] {
					break
				}
			}
		}
	}
}

func (e *custodyEmitter) useImport(pkg string) { e.imports[pkg] = true }

func (e *custodyEmitter) freshTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("c4v%d", e.tmpSeq)
}

func (e *custodyEmitter) pushTypeParams(params []spec.Binder) func() {
	prevT := e.typeParams
	prevN := e.natParams
	nextT := make(map[string]bool, len(params))
	nextN := make(map[string]string, len(params))
	for _, b := range params {
		if isGoTypeKind(b.Kind) {
			nextT[b.Name] = true
		}
		if b.Kind.Tag == spec.KindNat {
			nextN[b.Name] = "nat" + exportIdent(b.Name)
		}
	}
	e.typeParams = nextT
	e.natParams = nextN
	return func() {
		e.typeParams = prevT
		e.natParams = prevN
	}
}

func (e *custodyEmitter) captureBody(fn func()) []byte {
	prev := e.body
	e.body = bytes.Buffer{}
	defer func() { e.body = prev }()
	fn()
	return append([]byte(nil), e.body.Bytes()...)
}

func (e *custodyEmitter) emitAll() *spec.Diag {
	e.emitConstantsAndRuntime()

	// Emit user declarations in deterministic order.
	for _, td := range e.mod.Types {
		if d := e.emitUserTypeDef(td); d != nil {
			return d
		}
	}
	for _, cd := range e.mod.Choices {
		if d := e.emitUserChoiceDef(cd); d != nil {
			return d
		}
	}
	for _, rd := range e.mod.Records {
		if d := e.emitUserRecordDef(rd); d != nil {
			return d
		}
	}
	for _, ref := range e.mod.Refrains {
		if d := e.emitRefrain(ref); d != nil {
			return d
		}
	}
	return nil
}

func (e *custodyEmitter) emitConstantsAndRuntime() {
	fmt.Fprintf(&e.body, `// CustodyABI identifies the generated Fari 4 go_custody ABI version.
const CustodyABI = %q

// CustodyProfile identifies the closed Fari 4 profile that verified this driver.
const CustodyProfile = %q

`, spec.CustodyABIVersion, spec.CustodyProfileName)
	if e.sourceDigest != "" {
		fmt.Fprintf(&e.body, "// SourceSHA256 is the exact SHA-256 digest of the Fari 4 custody source.\nconst SourceSHA256 = %q\n\n", e.sourceDigest)
	}

	e.body.WriteString(`const (
	custodyRedactedString                   = "<custody:redacted>"
	custodyFailureInvalidParamsSlot  uint64 = 1
	custodyMinModulusBits            uint64 = 3072
	custodyMaxModulusBits            uint64 = 8192
	custodyMinAuthorities            uint64 = 2
	custodyMaxAuthorities            uint64 = 64
)

type custodyValidator interface {
	Validate() error
}

func custodyValidateAny(v any) error {
	if vv, ok := v.(custodyValidator); ok {
		return vv.Validate()
	}
	return nil
}

type custodyKind uint8

const (
	custodyKindDealerSecret custodyKind = iota + 1
	custodyKindShareLease
	custodyKindNextLeaseOrClosed
	custodyKindTallyKeyLease
	custodyKindCiphertext
	custodyKindCustodySnapshot
	custodyKindShareProof
	custodyKindPlaintextTally
	custodyKindVerifiedTally
	custodyKindPublicBundle
	custodyKindPublishedTally
	custodyKindCleanReceipt
	custodyKindCleanFailure
	custodyKindCommitPermit
	custodyKindWritePermit
	custodyKindReleasePermit
)

type custodyHandle struct {
	scopeID uint64
	slotID  uint64
	gen     uint64
	kind    custodyKind
}

func (h custodyHandle) valid(want custodyKind, scoped bool) error {
	if h.kind != want || h.slotID == 0 || h.gen == 0 {
		return errors.New("invalid or zero custody handle")
	}
	if scoped && h.scopeID == 0 {
		return errors.New("invalid custody handle: missing scope")
	}
	return nil
}

func custodyScopeMatch(a, b uint64) error {
	if a == 0 || b == 0 || a != b {
		return errors.New("custody scope mismatch")
	}
	return nil
}

`)

	// Emit distinct package-private handle structs with zero raw-byte constructors
	// or accessors and strict formatting/serialization redaction.
	for _, h := range custodyHandles {
		fmt.Fprintf(&e.body, "type %s struct {\n\th custodyHandle\n}\n\n", h.goName)
		if h.scoped {
			fmt.Fprintf(&e.body, `func %s(scopeID, slotID, gen uint64) (%s, error) {
	v := %s{h: custodyHandle{scopeID: scopeID, slotID: slotID, gen: gen, kind: %s}}
	if err := v.Validate(); err != nil {
		return %s{}, err
	}
	return v, nil
}

func (v %s) handleMeta() (scopeID, slotID, gen uint64, ok bool) {
	if err := v.Validate(); err != nil {
		return 0, 0, 0, false
	}
	return v.h.scopeID, v.h.slotID, v.h.gen, true
}

`, h.mintName, h.goName, h.goName, h.kindConst, h.goName, h.goName)
		} else {
			fmt.Fprintf(&e.body, `func %s(slotID, gen uint64) (%s, error) {
	v := %s{h: custodyHandle{slotID: slotID, gen: gen, kind: %s}}
	if err := v.Validate(); err != nil {
		return %s{}, err
	}
	return v, nil
}

func (v %s) handleMeta() (slotID, gen uint64, ok bool) {
	if err := v.Validate(); err != nil {
		return 0, 0, false
	}
	return v.h.slotID, v.h.gen, true
}

`, h.mintName, h.goName, h.goName, h.kindConst, h.goName, h.goName)
		}
		fmt.Fprintf(&e.body, `func (v %s) Validate() error {
	return v.h.valid(%s, %t)
}

func (v %s) String() string { return custodyRedactedString }

func (v %s) GoString() string { return custodyRedactedString }

func (v %s) MarshalText() ([]byte, error) {
	return nil, errors.New("custody handle cannot be serialized")
}

func (v %s) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody handle cannot be serialized")
}

`, h.goName, h.kindConst, h.scoped, h.goName, h.goName, h.goName, h.goName)
	}

	// Emit validated CustodyParams, custodyResult, custodyOption, closed custodyHost, and custodyDriver.
	e.body.WriteString(`type custodyParams struct {
	bits          uint64
	t             uint64
	n             uint64
	thresholdMode bool
}

func newCustodyParams(bits, t, n uint64) (custodyParams, error) {
	p := custodyParams{bits: bits, t: t, n: n, thresholdMode: true}
	if err := p.Validate(); err != nil {
		return custodyParams{}, err
	}
	return p, nil
}

func newCustodyModulusParams(bits uint64) (custodyParams, error) {
	p := custodyParams{bits: bits}
	if err := p.Validate(); err != nil {
		return custodyParams{}, err
	}
	return p, nil
}

func refineCustodyParams(bits, t, n uint64) custodyResult[custodyParams, cleanFailure] {
	p, err := newCustodyParams(bits, t, n)
	if err != nil {
		return custodyErr[custodyParams, cleanFailure](cleanFailure{
			h: custodyHandle{slotID: custodyFailureInvalidParamsSlot, gen: 1, kind: custodyKindCleanFailure},
		})
	}
	return custodyOk[custodyParams, cleanFailure](p)
}

func refineCustodyModulus(bits uint64) custodyResult[custodyParams, cleanFailure] {
	p, err := newCustodyModulusParams(bits)
	if err != nil {
		return custodyErr[custodyParams, cleanFailure](cleanFailure{
			h: custodyHandle{slotID: custodyFailureInvalidParamsSlot, gen: 1, kind: custodyKindCleanFailure},
		})
	}
	return custodyOk[custodyParams, cleanFailure](p)
}

func (p custodyParams) Validate() error {
	if p.bits < custodyMinModulusBits || p.bits > custodyMaxModulusBits || p.bits%2 != 0 {
		return errors.New("invalid custody modulus bits: require even bits in [3072, 8192]")
	}
	if p.thresholdMode {
		if p.t < custodyMinAuthorities || p.t > p.n || p.n > custodyMaxAuthorities {
			return errors.New("invalid custody threshold parameters: require 2 <= t <= n <= 64")
		}
	}
	return nil
}

func (p custodyParams) modulusBits() uint64 { return p.bits }
func (p custodyParams) threshold() uint64   { return p.t }
func (p custodyParams) authorities() uint64 { return p.n }
func (p custodyParams) hasThreshold() bool  { return p.thresholdMode }
func (p custodyParams) String() string      { return custodyRedactedString }
func (p custodyParams) GoString() string    { return custodyRedactedString }
func (p custodyParams) MarshalText() ([]byte, error) {
	return nil, errors.New("custody params cannot be serialized directly")
}
func (p custodyParams) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody params cannot be serialized directly")
}

type custodyResultTag uint8

const (
	custodyResultTagOk  custodyResultTag = 1
	custodyResultTagErr custodyResultTag = 2
)

type custodyResult[Ok any, Err any] struct {
	tag custodyResultTag
	ok  Ok
	err Err
}

func custodyOk[Ok any, Err any](v Ok) custodyResult[Ok, Err] {
	return custodyResult[Ok, Err]{tag: custodyResultTagOk, ok: v}
}

func custodyErr[Ok any, Err any](e Err) custodyResult[Ok, Err] {
	return custodyResult[Ok, Err]{tag: custodyResultTagErr, err: e}
}

func (r custodyResult[Ok, Err]) isOk() bool  { return r.tag == custodyResultTagOk }
func (r custodyResult[Ok, Err]) isErr() bool { return r.tag == custodyResultTagErr }

func (r custodyResult[Ok, Err]) okValue() (Ok, bool) {
	if r.tag != custodyResultTagOk {
		var zero Ok
		return zero, false
	}
	return r.ok, true
}

func (r custodyResult[Ok, Err]) errValue() (Err, bool) {
	if r.tag != custodyResultTagErr {
		var zero Err
		return zero, false
	}
	return r.err, true
}

func (r custodyResult[Ok, Err]) Validate() error {
	switch r.tag {
	case custodyResultTagOk:
		return custodyValidateAny(r.ok)
	case custodyResultTagErr:
		return custodyValidateAny(r.err)
	default:
		return errors.New("invalid custodyResult: uninitialized zero tag")
	}
}

func (r custodyResult[Ok, Err]) String() string   { return custodyRedactedString }
func (r custodyResult[Ok, Err]) GoString() string { return custodyRedactedString }
func (r custodyResult[Ok, Err]) MarshalText() ([]byte, error) {
	return nil, errors.New("custody result cannot be serialized")
}
func (r custodyResult[Ok, Err]) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody result cannot be serialized")
}

type custodyOptionTag uint8

const (
	custodyOptionTagNone custodyOptionTag = 1
	custodyOptionTagSome custodyOptionTag = 2
)

type custodyOption[T any] struct {
	tag custodyOptionTag
	val T
}

func custodyNone[T any]() custodyOption[T] {
	return custodyOption[T]{tag: custodyOptionTagNone}
}

func custodySome[T any](v T) custodyOption[T] {
	return custodyOption[T]{tag: custodyOptionTagSome, val: v}
}

func (o custodyOption[T]) isSome() bool { return o.tag == custodyOptionTagSome }

func (o custodyOption[T]) unwrap() (T, bool) {
	if o.tag != custodyOptionTagSome {
		var zero T
		return zero, false
	}
	return o.val, true
}

func (o custodyOption[T]) Validate() error {
	switch o.tag {
	case custodyOptionTagNone:
		return nil
	case custodyOptionTagSome:
		return custodyValidateAny(o.val)
	default:
		return errors.New("invalid custodyOption: uninitialized zero tag")
	}
}

func (o custodyOption[T]) String() string   { return custodyRedactedString }
func (o custodyOption[T]) GoString() string { return custodyRedactedString }
func (o custodyOption[T]) MarshalText() ([]byte, error) {
	return nil, errors.New("custody option cannot be serialized")
}
func (o custodyOption[T]) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody option cannot be serialized")
}

// custodyHost is the closed package-private host capability interface for the
// Fari 4 go_custody driver. Raw cryptographic key material never crosses this boundary.
type custodyHost interface {
	beginSetup(params custodyParams, permit commitPermit) (custodyResult[dealerSecret, cleanFailure], error)
	finishSetup(secret dealerSecret, permit commitPermit) (custodyResult[publicBundle, cleanFailure], error)
	abortSetup(secret dealerSecret) (cleanReceipt, error)
	contribute(lease shareLease, snap custodySnapshot, permit commitPermit) (nextLeaseOrClosed, error)
	closeLease(lease shareLease) (cleanReceipt, error)
	closeNextLease(next nextLeaseOrClosed) (cleanReceipt, error)
	verifyCiphertext(ct ciphertext, bundle publicBundle) (custodyResult[ciphertext, cleanFailure], error)
	verifyShareProof(proof shareProof, snap custodySnapshot, bundle publicBundle) (custodyResult[shareProof, cleanFailure], error)
	combineTally(snap custodySnapshot, bundle publicBundle, permit commitPermit) (custodyResult[plaintextTally, cleanFailure], error)
	beginTallyKey(params custodyParams, permit commitPermit) (custodyResult[tallyKeyLease, cleanFailure], error)
	decryptTally(lease tallyKeyLease, snap custodySnapshot, permit commitPermit) (custodyResult[plaintextTally, cleanFailure], error)
	abortTallyKey(lease tallyKeyLease) (cleanReceipt, error)
	verifyTally(tally plaintextTally, bundle publicBundle) (custodyResult[verifiedTally, cleanFailure], error)
	releaseTally(tally verifiedTally, permit releasePermit) (publishedTally, error)
}

type custodyDriver struct {
	host custodyHost
}

func newCustodyDriver(h custodyHost) (*custodyDriver, error) {
	if h == nil {
		return nil, errors.New("custody host must not be nil")
	}
	return &custodyDriver{host: h}, nil
}

func (d *custodyDriver) String() string   { return custodyRedactedString }
func (d *custodyDriver) GoString() string { return custodyRedactedString }
func (d *custodyDriver) MarshalText() ([]byte, error) {
	return nil, errors.New("custody driver cannot be serialized")
}
func (d *custodyDriver) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody driver cannot be serialized")
}

type custodyRangeError struct{}

func (custodyRangeError) Validate() error { return nil }

`)
}

func (e *custodyEmitter) userTypeGoName(name string, isPrivate bool) string {
	if isPrivate {
		return lowerIdent(name)
	}
	return exportIdent(name)
}

func (e *custodyEmitter) emitUserTypeDef(td spec.TypeDefIR) *spec.Diag {
	if td.Opaque {
		return spec.NewDiag(spec.ErrTarget, td.Span, "go_custody forbids user opaque type %q", td.ID.Name)
	}
	defer e.pushTypeParams(td.Params)()
	isPriv := e.privateType[td.ID.Name]
	goName := e.userTypeGoName(td.ID.Name, isPriv)
	tpDecl := typeParamDecl(td.Params)

	body := spec.Deref(td.Body)
	body, _ = spec.UnwrapLabel(body)
	if q, ok := body.(*spec.TQuantity); ok && len(typeParamBinders(td.Params)) == 0 {
		fmt.Fprintf(&e.body, "type %s uint64\n\n", goName)
		if lo, hi, hasBounds := constUint64Bounds(q.Low, q.High); hasBounds {
			if cond := uint64RangeCond("uint64(v)", lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "func (v %s) Validate() error {\n\tif %s {\n\t\treturn errors.New(%q)\n\t}\n\treturn nil\n}\n\n",
					goName, cond, fmt.Sprintf("invalid %s: value out of range [%d, %d]", goName, lo, hi))
			} else {
				fmt.Fprintf(&e.body, "func (v %s) Validate() error { return nil }\n\n", goName)
			}
		}
		return nil
	}
	fmt.Fprintf(&e.body, "type %s%s = %s\n\n", goName, tpDecl, e.goType(td.Body))
	return nil
}

func (e *custodyEmitter) emitUserChoiceDef(cd spec.ChoiceDefIR) *spec.Diag {
	defer e.pushTypeParams(cd.Params)()
	isPriv := e.privateChoice[cd.ID.Name]
	goName := e.userTypeGoName(cd.ID.Name, isPriv)
	tpDecl := typeParamDecl(cd.Params)
	fullType := goName + typeParamArgs(cd.Params)

	if isNullaryChoice(cd) {
		fmt.Fprintf(&e.body, "type %s uint8\n\nconst (\n", goName)
		for i, v := range cd.Variants {
			if i == 0 {
				fmt.Fprintf(&e.body, "\t%s%s %s = iota + 1\n", goName, exportIdent(v.Name), goName)
			} else {
				fmt.Fprintf(&e.body, "\t%s%s\n", goName, exportIdent(v.Name))
			}
		}
		fmt.Fprintf(&e.body, ")\n\n")
		fmt.Fprintf(&e.body, "func (v %s) Validate() error {\n\tif v < 1 || v > %d {\n\t\treturn errors.New(%q)\n\t}\n\treturn nil\n}\n\n",
			goName, len(cd.Variants), fmt.Sprintf("invalid %s: uninitialized zero or unknown variant", goName))
		return nil
	}

	tagName := goName + "Tag"
	fmt.Fprintf(&e.body, "type %s uint8\n\nconst (\n", tagName)
	for i, v := range cd.Variants {
		if i == 0 {
			fmt.Fprintf(&e.body, "\t%s%s %s = iota + 1\n", tagName, exportIdent(v.Name), tagName)
		} else {
			fmt.Fprintf(&e.body, "\t%s%s\n", tagName, exportIdent(v.Name))
		}
	}
	fmt.Fprintf(&e.body, ")\n\n")

	fmt.Fprintf(&e.body, "type %s%s struct {\n\ttag %s\n", goName, tpDecl, tagName)
	for _, v := range cd.Variants {
		vp := lowerIdent(v.Name)
		for fi, f := range v.Fields {
			fn := variantFieldName(f, fi)
			fmt.Fprintf(&e.body, "\t%s_%s %s\n", vp, lowerIdent(fn), e.goType(f.Type))
		}
	}
	fmt.Fprintf(&e.body, "}\n\n")
	fmt.Fprintf(&e.body, "func (v %s) Tag() %s { return v.tag }\n\n", fullType, tagName)
	fmt.Fprintf(&e.body, "func (v %s) Validate() error {\n\tswitch v.tag {\n", fullType)
	for _, v := range cd.Variants {
		vp := lowerIdent(v.Name)
		fmt.Fprintf(&e.body, "\tcase %s%s:\n", tagName, exportIdent(v.Name))
		for fi, f := range v.Fields {
			fn := variantFieldName(f, fi)
			e.emitValidateCheck(fmt.Sprintf("v.%s_%s", vp, lowerIdent(fn)), f.Type, "", "\t\t")
		}
		fmt.Fprintf(&e.body, "\t\treturn nil\n")
	}
	fmt.Fprintf(&e.body, "\tdefault:\n\t\treturn errors.New(%q)\n\t}\n}\n\n", fmt.Sprintf("invalid %s: uninitialized zero or unknown tag", goName))

	if isPriv {
		e.emitRedactedMethods(fullType)
	}

	ctorPrefix := "New"
	if isPriv {
		ctorPrefix = "new"
	}
	for _, v := range cd.Variants {
		vExp := exportIdent(v.Name)
		vp := lowerIdent(v.Name)
		params := make([]string, 0, len(v.Fields))
		for fi, f := range v.Fields {
			fn := variantFieldName(f, fi)
			params = append(params, fmt.Sprintf("%s %s", lowerIdent(fn), e.goType(f.Type)))
		}
		zeroLit := fullType + "{}"
		fmt.Fprintf(&e.body, "func %s%s%s%s(%s) (%s, error) {\n", ctorPrefix, exportIdent(cd.ID.Name), vExp, tpDecl, strings.Join(params, ", "), fullType)
		for fi, f := range v.Fields {
			fn := variantFieldName(f, fi)
			e.emitValidateCheck(lowerIdent(fn), f.Type, zeroLit, "\t")
		}
		fmt.Fprintf(&e.body, "\treturn %s{\n\t\ttag: %s%s,\n", fullType, tagName, vExp)
		for fi, f := range v.Fields {
			ln := lowerIdent(variantFieldName(f, fi))
			fmt.Fprintf(&e.body, "\t\t%s_%s: %s,\n", vp, ln, e.copyExpr(ln, f.Type))
		}
		fmt.Fprintf(&e.body, "\t}, nil\n}\n\n")

		for fi, f := range v.Fields {
			fn := variantFieldName(f, fi)
			ln := lowerIdent(fn)
			accName := vExp + exportIdent(fn)
			if isPriv {
				accName = lowerIdent(v.Name) + exportIdent(fn)
			}
			goTy := e.goType(f.Type)
			fmt.Fprintf(&e.body, "func (v %s) %s() (%s, bool) {\n\tif v.tag != %s%s {\n\t\tvar zero %s\n\t\treturn zero, false\n\t}\n\treturn %s, true\n}\n\n",
				fullType, accName, goTy, tagName, vExp, goTy, e.copyExpr(fmt.Sprintf("v.%s_%s", vp, ln), f.Type))
		}
	}
	return nil
}

func (e *custodyEmitter) emitUserRecordDef(rd spec.RecordDefIR) *spec.Diag {
	defer e.pushTypeParams(rd.Params)()
	isPriv := e.privateRecord[rd.ID.Name]
	goName := e.userTypeGoName(rd.ID.Name, isPriv)
	tpDecl := typeParamDecl(rd.Params)
	fullType := goName + typeParamArgs(rd.Params)
	zeroLit := fullType + "{}"

	fmt.Fprintf(&e.body, "type %s%s struct {\n", goName, tpDecl)
	for _, f := range rd.Fields {
		fmt.Fprintf(&e.body, "\t%s %s\n", lowerIdent(f.Name), e.goType(f.Type))
	}
	fmt.Fprintf(&e.body, "}\n\n")

	ctorPrefix := "New"
	if isPriv {
		ctorPrefix = "new"
	}
	params := make([]string, 0, len(rd.Fields))
	for _, f := range rd.Fields {
		params = append(params, fmt.Sprintf("%s %s", lowerIdent(f.Name), e.goType(f.Type)))
	}
	fmt.Fprintf(&e.body, "func %s%s%s(%s) (%s, error) {\n", ctorPrefix, exportIdent(rd.ID.Name), tpDecl, strings.Join(params, ", "), fullType)
	for _, f := range rd.Fields {
		e.emitValidateCheck(lowerIdent(f.Name), f.Type, zeroLit, "\t")
	}
	fmt.Fprintf(&e.body, "\treturn %s{\n", fullType)
	for _, f := range rd.Fields {
		ln := lowerIdent(f.Name)
		fmt.Fprintf(&e.body, "\t\t%s: %s,\n", ln, e.copyExpr(ln, f.Type))
	}
	fmt.Fprintf(&e.body, "\t}, nil\n}\n\n")

	fmt.Fprintf(&e.body, "func (r %s) Validate() error {\n", fullType)
	for _, f := range rd.Fields {
		e.emitValidateCheck("r."+lowerIdent(f.Name), f.Type, "", "\t")
	}
	fmt.Fprintf(&e.body, "\treturn nil\n}\n\n")

	if isPriv {
		e.emitRedactedMethods(fullType)
	}
	for _, f := range rd.Fields {
		ln := lowerIdent(f.Name)
		accName := exportIdent(f.Name)
		if isPriv {
			accName = lowerIdent(f.Name) + "Val"
		}
		fmt.Fprintf(&e.body, "func (r %s) %s() %s { return %s }\n\n", fullType, accName, e.goType(f.Type), e.copyExpr("r."+ln, f.Type))
	}
	return nil
}

func (e *custodyEmitter) emitRedactedMethods(recvType string) {
	fmt.Fprintf(&e.body, `func (v %s) String() string   { return custodyRedactedString }
func (v %s) GoString() string { return custodyRedactedString }
func (v %s) MarshalText() ([]byte, error) {
	return nil, errors.New("custody aggregate cannot be serialized")
}
func (v %s) MarshalJSON() ([]byte, error) {
	return nil, errors.New("custody aggregate cannot be serialized")
}

`, recvType, recvType, recvType, recvType)
}

func (e *custodyEmitter) refrainMethodName(ref spec.RefrainIR) string {
	var name string
	if ref.Export || ref.IsDecision {
		name = exportIdent(ref.Name)
	} else {
		name = lowerIdent(ref.Name)
	}
	switch name {
	case "String", "GoString", "MarshalText", "MarshalJSON", "Validate", "host":
		return "custodyFn_" + name
	}
	return name
}

func (e *custodyEmitter) refrainGenericFuncName(ref spec.RefrainIR) string {
	return "custodyGeneric_" + lowerIdent(ref.Name)
}

func (e *custodyEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	defer e.pushTypeParams(ref.Params)()
	prevRet := e.curRet
	e.curRet = ref.Ret
	defer func() { e.curRet = prevRet }()

	tpBinders := typeParamBinders(ref.Params)
	goName := e.refrainMethodName(ref)
	if len(tpBinders) > 0 {
		goName = e.refrainGenericFuncName(ref)
	}
	tpDecl := typeParamDecl(ref.Params)
	retTy := e.goType(ref.Ret)
	zeroRet := e.zeroValue(ref.Ret)

	var params []string
	if len(tpBinders) > 0 {
		params = append(params, "d *custodyDriver")
	}
	for _, b := range ref.Params {
		if b.Kind.Tag == spec.KindNat {
			params = append(params, fmt.Sprintf("%s uint64", e.natParams[b.Name]))
		}
	}
	for _, a := range ref.Args {
		params = append(params, fmt.Sprintf("%s %s", e.localIdent(a.Name), e.goType(a.Type)))
	}

	if len(tpBinders) > 0 {
		fmt.Fprintf(&e.body, "func %s%s(%s) (%s, error) {\n", goName, tpDecl, strings.Join(params, ", "), retTy)
	} else {
		fmt.Fprintf(&e.body, "func (d *custodyDriver) %s(%s) (%s, error) {\n", goName, strings.Join(params, ", "), retTy)
	}
	fmt.Fprintf(&e.body, "\tif d == nil || d.host == nil {\n\t\treturn %s, errors.New(\"nil custody driver\")\n\t}\n", zeroRet)

	// Validate every inbound argument and enforce cross-argument scope matching
	// for all handles/permits sharing the same Fari ScopeID.
	scopeAnchor := map[spec.ScopeID]string{}
	for _, a := range ref.Args {
		an := e.localIdent(a.Name)
		e.emitValidateCheck(an, a.Type, zeroRet, "\t")
		if sc, ok := custodyHandleScopeOf(a.Type); ok && sc != "" {
			if prev, exists := scopeAnchor[sc]; exists {
				fmt.Fprintf(&e.body, "\tif err := custodyScopeMatch(%s.h.scopeID, %s.h.scopeID); err != nil {\n\t\treturn %s, err\n\t}\n",
					prev, an, zeroRet)
			} else {
				scopeAnchor[sc] = an
			}
		}
	}

	// Never perform switch-table lowering on custody modules (zero private table lowering).
	resExpr, exited, d := e.emitExpr(ref.Body, "\t", zeroRet)
	if d != nil {
		return d
	}
	if !exited {
		resExpr = e.convertExpr(resExpr, exprTypeOf(ref.Body), ref.Ret, "\t", zeroRet)
		fmt.Fprintf(&e.body, "\treturn %s, nil\n", e.copyExpr(resExpr, ref.Ret))
	}
	fmt.Fprintf(&e.body, "}\n\n")
	return nil
}

func custodyHandleScopeOf(t spec.Type) (spec.ScopeID, bool) {
	if t == nil {
		return "", false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	if cs, sc, ok := spec.LookupCustodyNominal(in); ok && cs.Scoped {
		return sc, true
	}
	if pm, ok := in.(*spec.TPermit); ok && pm.Scope != "" {
		return pm.Scope, true
	}
	return "", false
}

func (e *custodyEmitter) localIdent(name string) string {
	id := lowerIdent(name)
	switch id {
	case "d", "err", "errors", "nil", "true", "false":
		return "c4l_" + id
	}
	if strings.HasPrefix(id, "c4v") {
		return "c4l_" + id
	}
	return id
}

func (e *custodyEmitter) unwrapAlias(t spec.Type) spec.Type {
	for depth := 0; depth < maxAliasDepth && t != nil; depth++ {
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		nom, ok := t.(*spec.TNominal)
		if !ok {
			return t
		}
		if nom.ID.Module == spec.CustodyIssuerModule {
			return t
		}
		td, ok := e.types[nom.ID.Name]
		if !ok || td.Opaque {
			return t
		}
		body := spec.Deref(td.Body)
		body, _ = spec.UnwrapLabel(body)
		if _, isQty := body.(*spec.TQuantity); isQty {
			return t
		}
		if len(td.Params) > 0 && len(nom.Args) == len(td.Params) {
			body = substType(body, makeParamSubst(td.Params, nom.Args))
		}
		t = body
	}
	return t
}

func (e *custodyEmitter) goType(t spec.Type) string {
	if t == nil {
		return "struct{}"
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit, spec.PrimNever:
			return "struct{}"
		case spec.PrimBool:
			return "bool"
		case spec.PrimToken:
			return "uint16"
		case spec.PrimGlyph:
			return "uint8"
		default:
			return "struct{}"
		}
	case *spec.TQuantity, *spec.TFin:
		return "uint64"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "[]byte"
		}
		return "string"
	case *spec.TVar:
		if isGoTypeKind(x.Kind) && e.typeParams[x.Name] {
			return exportIdent(x.Name)
		}
		return "any"
	case *spec.TPermit:
		if hm, ok := custodyHandleByName[x.Kind]; ok {
			return hm.goName
		}
		return "commitPermit"
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return "struct{}"
		}
		parts := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			parts[i] = fmt.Sprintf("F%d %s", i, e.goType(el))
		}
		return fmt.Sprintf("struct{ %s }", strings.Join(parts, "; "))
	case *spec.TRecord:
		return "map[string]any"
	case *spec.TSeq:
		return "[]" + e.goType(x.Elem)
	case *spec.TOption:
		return fmt.Sprintf("custodyOption[%s]", e.goType(x.Elem))
	case *spec.TResult:
		return fmt.Sprintf("custodyResult[%s, %s]", e.goType(x.Ok), e.goType(x.Err))
	case *spec.TNominal:
		if x.ID.Module == spec.CustodyIssuerModule {
			if x.ID.Name == "CustodyParams" {
				return "custodyParams"
			}
			if hm, ok := custodyHandleByName[x.ID.Name]; ok {
				return hm.goName
			}
		}
		if x.ID.Name == "RangeError" && (x.ID.Module == "prelude" || x.ID.Module == "builtin" || x.ID.Module == "") {
			if _, userDefined := e.types[x.ID.Name]; !userDefined {
				return "custodyRangeError"
			}
		}
		isPriv := e.privateRecord[x.ID.Name] || e.privateChoice[x.ID.Name] || e.privateType[x.ID.Name]
		name := e.userTypeGoName(x.ID.Name, isPriv)
		var targs []string
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				targs = append(targs, e.goType(a.Type))
			}
		}
		if len(targs) > 0 {
			return fmt.Sprintf("%s[%s]", name, strings.Join(targs, ", "))
		}
		return name
	default:
		return "struct{}"
	}
}

func (e *custodyEmitter) zeroValue(t spec.Type) string {
	if t == nil {
		return "struct{}{}"
	}
	orig, _ := spec.UnwrapLabel(spec.Deref(t))
	u := e.unwrapAlias(orig)
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimBool:
			return "false"
		case spec.PrimToken, spec.PrimGlyph:
			return "0"
		default:
			return "struct{}{}"
		}
	case *spec.TQuantity, *spec.TFin:
		return "0"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "nil"
		}
		return `""`
	case *spec.TSeq, *spec.TRecord:
		return "nil"
	case *spec.TVar:
		if gt := e.goType(orig); gt != "any" {
			return fmt.Sprintf("*new(%s)", gt)
		}
		return "nil"
	case *spec.TNominal:
		if x.ID.Module == spec.CustodyIssuerModule {
			return e.goType(orig) + "{}"
		}
		if cd, ok := e.choices[x.ID.Name]; ok && isNullaryChoice(cd) {
			return "0"
		}
		if td, ok := e.types[x.ID.Name]; ok && !td.Opaque {
			if _, ok := spec.Deref(td.Body).(*spec.TQuantity); ok {
				return "0"
			}
		}
		return e.goType(orig) + "{}"
	default:
		gt := e.goType(orig)
		if gt == "any" {
			return "nil"
		}
		return gt + "{}"
	}
}

func (e *custodyEmitter) hasValidateMethod(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TOption, *spec.TResult, *spec.TPermit:
		return true
	case *spec.TNominal:
		if x.ID.Module == spec.CustodyIssuerModule {
			return true
		}
		if _, ok := e.choices[x.ID.Name]; ok {
			return true
		}
		if _, ok := e.records[x.ID.Name]; ok {
			return true
		}
		if td, ok := e.types[x.ID.Name]; ok && !td.Opaque {
			if q, ok := spec.Deref(td.Body).(*spec.TQuantity); ok {
				_, _, hasBounds := constUint64Bounds(q.Low, q.High)
				return hasBounds
			}
		}
	}
	return false
}

func (e *custodyEmitter) emitValidateCheck(expr string, t spec.Type, zeroRet, indent string) {
	if t == nil {
		return
	}
	retErr := func(errExpr string) {
		if zeroRet == "" {
			fmt.Fprintf(&e.body, "%sreturn %s\n", indent+"\t", errExpr)
		} else {
			fmt.Fprintf(&e.body, "%sreturn %s, %s\n", indent+"\t", zeroRet, errExpr)
		}
	}
	if e.hasValidateMethod(t) {
		fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n", indent, expr)
		retErr("err")
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(expr, lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
				retErr(fmt.Sprintf("errors.New(%q)", fmt.Sprintf("value out of range [%d, %d]", lo, hi)))
				fmt.Fprintf(&e.body, "%s}\n", indent)
			}
		}
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() {
			fmt.Fprintf(&e.body, "%sif %s >= %d {\n", indent, expr, c.Uint64())
			retErr(fmt.Sprintf("errors.New(%q)", fmt.Sprintf("Fin index out of range [0, %d)", c.Uint64())))
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TBytes:
		if x.Kind == spec.BytesUtf8 {
			e.useImport("unicode/utf8")
			fmt.Fprintf(&e.body, "%sif !utf8.ValidString(%s) {\n", indent, expr)
			retErr(`errors.New("invalid UTF-8 string")`)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(fmt.Sprintf("uint64(len(%s))", expr), lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
				retErr(fmt.Sprintf("errors.New(%q)", fmt.Sprintf("length out of range [%d, %d]", lo, hi)))
				fmt.Fprintf(&e.body, "%s}\n", indent)
			}
		}
	case *spec.TSeq:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(fmt.Sprintf("uint64(len(%s))", expr), lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
				retErr(fmt.Sprintf("errors.New(%q)", fmt.Sprintf("sequence length out of range [%d, %d]", lo, hi)))
				fmt.Fprintf(&e.body, "%s}\n", indent)
			}
		}
		if e.hasValidateMethod(x.Elem) {
			el := e.freshTmp()
			fmt.Fprintf(&e.body, "%sfor _, %s := range %s {\n", indent, el, expr)
			e.emitValidateCheck(el, x.Elem, zeroRet, indent+"\t")
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TTuple:
		for i, el := range x.Elems {
			e.emitValidateCheck(fmt.Sprintf("%s.F%d", expr, i), el, zeroRet, indent)
		}
	case *spec.TVar:
		fmt.Fprintf(&e.body, "%sif err := custodyValidateAny(%s); err != nil {\n", indent, expr)
		retErr("err")
		fmt.Fprintf(&e.body, "%s}\n", indent)
	}
}

func (e *custodyEmitter) copyExpr(expr string, t spec.Type) string {
	if t == nil {
		return expr
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return fmt.Sprintf("append([]byte(nil), %s...)", expr)
		}
	case *spec.TSeq:
		return fmt.Sprintf("append([]%s(nil), %s...)", e.goType(x.Elem), expr)
	}
	return expr
}

func (e *custodyEmitter) convertExpr(expr string, actualTy, wantTy spec.Type, indent, zeroRet string) string {
	if wantTy == nil || actualTy == nil || isNeverType(actualTy) {
		return expr
	}
	wantGo := e.goType(wantTy)
	actualGo := e.goType(actualTy)
	if wantGo == actualGo || wantGo == "any" {
		return expr
	}
	if e.isUint64Backed(wantTy) && e.isUint64Backed(actualTy) {
		return fmt.Sprintf("%s(%s)", wantGo, expr)
	}
	return expr
}

func (e *custodyEmitter) isUint64Backed(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TNominal:
		if td, ok := e.types[x.ID.Name]; ok && !td.Opaque {
			_, isQty := spec.Deref(td.Body).(*spec.TQuantity)
			return isQty
		}
	}
	return false
}

func (e *custodyEmitter) assemble() []byte {
	var out bytes.Buffer
	out.WriteString("// Code generated by faric from Fari source 4. DO NOT EDIT.\n")
	if e.sourceDigest != "" {
		fmt.Fprintf(&out, "// Source SHA256: %s\n", e.sourceDigest)
	}
	fmt.Fprintf(&out, "\npackage %s\n\n", e.opt.Package)

	if len(e.imports) > 0 {
		imps := make([]string, 0, len(e.imports))
		for k := range e.imports {
			imps = append(imps, k)
		}
		sort.Strings(imps)
		if len(imps) == 1 {
			fmt.Fprintf(&out, "import %q\n\n", imps[0])
		} else {
			out.WriteString("import (\n")
			for _, imp := range imps {
				fmt.Fprintf(&out, "\t%q\n", imp)
			}
			out.WriteString(")\n\n")
		}
	}
	out.Write(e.body.Bytes())
	return out.Bytes()
}
