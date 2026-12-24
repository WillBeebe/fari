package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// ExpectedGuideBundleSHA256 is the normative 3,700-case Nectere model-guide
// parity digest from docs/fari4/10-conformance.md.
const ExpectedGuideBundleSHA256 = "cf0856a311076ec55869f803850f71c9dbec9fed75b9c190f6ae8b881ed3e035"

// GuideBundle mirrors Nectere's internal/modelguide/bundle.json format.
type GuideBundle struct {
	Guides map[string]GuideEntry `json:"guides"`
}

// GuideEntry is a single model guide in a GuideBundle.
type GuideEntry struct {
	Source string               `json:"source"`
	SHA256 string               `json:"sha256"`
	Rules  map[string]GuideRule `json:"rules"`
}

// GuideRule is one legacy rule entry in a GuideEntry.
type GuideRule struct {
	Deny  string `json:"deny,omitempty"`
	Brief string `json:"brief,omitempty"`
	Score int    `json:"score"`
}

// GuideRole is a 1-based closed choice for Nectere guide roles; zero is invalid.
type GuideRole uint8

const (
	GuideRoleImplement GuideRole = 1
	GuideRoleDesign    GuideRole = 2
	GuideRolePlan      GuideRole = 3
	GuideRoleResearch  GuideRole = 4
	GuideRoleReview    GuideRole = 5
)

func (r GuideRole) IsValid() bool { return r >= GuideRoleImplement && r <= GuideRoleReview }

func (r GuideRole) String() string {
	s, err := codegenw5.TryGuideRoleString(uint8(r))
	if err != nil {
		return ""
	}
	return s
}

// ParseGuideRole validates a legacy role string before invoking the decision (T08-06).
func ParseGuideRole(s string) (GuideRole, error) {
	if !w5ValidUTF8Cap(s, 64) {
		return 0, fmt.Errorf("unknown guide role %q", s)
	}
	r, err := codegenw5.TryParseGuideRole(s)
	if err != nil {
		return 0, err
	}
	if r == 0 {
		return 0, fmt.Errorf("unknown guide role %q", s)
	}
	return GuideRole(r), nil
}

// GuideTier is a 1-based closed choice for Nectere guide tiers; zero is invalid.
type GuideTier uint8

const (
	GuideTierUnspecified GuideTier = 1
	GuideTierTrivial     GuideTier = 2
	GuideTierStandard    GuideTier = 3
	GuideTierComplex     GuideTier = 4
	GuideTierCritical    GuideTier = 5
)

func (t GuideTier) IsValid() bool { return t >= GuideTierUnspecified && t <= GuideTierCritical }

func (t GuideTier) LegacyKey() string {
	s, err := codegenw5.TryGuideTierLegacyKey(uint8(t))
	if err != nil {
		return ""
	}
	return s
}

// ParseGuideTier maps empty tier "" to GuideTierUnspecified and rejects unknown
// tiers before invoking the decision (T08-06).
func ParseGuideTier(s string) (GuideTier, error) {
	if !w5ValidUTF8Cap(s, 64) {
		return 0, fmt.Errorf("unknown guide tier %q", s)
	}
	t, err := codegenw5.TryParseGuideTier(s)
	if err != nil {
		return 0, err
	}
	if t == 0 {
		return 0, fmt.Errorf("unknown guide tier %q", s)
	}
	return GuideTier(t), nil
}

// GuideAdviceTag is a 1-based tag keeping Recommend(0, brief) distinct from
// Decline(reason) (T08-01).
type GuideAdviceTag uint8

const (
	GuideAdviceRecommend GuideAdviceTag = 1
	GuideAdviceDecline   GuideAdviceTag = 2
)

// GuideAdvice is the typed Fari 4 advice choice. Zero value is invalid.
type GuideAdvice struct {
	Tag    GuideAdviceTag
	Score  uint64 // valid 0..100 for Recommend; unused for Decline
	Reason string // validated Line (1..1024 UTF-8 bytes, no NUL/CR/LF)
}

func (a GuideAdvice) IsValid() bool {
	if !w5ValidUTF8Cap(a.Reason, 1024) {
		return false
	}
	ok, err := codegenw5.TryGuideAdviceValid(uint8(a.Tag), a.Score, a.Reason)
	if err != nil {
		return false
	}
	return ok
}

// LegacyBoundary converts typed GuideAdvice to legacy (tag, score, reason) ONLY
// at the legacy boundary: Recommend -> ("grant", score, brief) and Decline ->
// ("deny", 0, reason).
func (a GuideAdvice) LegacyBoundary() (tag string, score int, reason string, err error) {
	if !w5ValidUTF8Cap(a.Reason, 1024) {
		return "", 0, "", errors.New("invalid GuideAdvice")
	}
	legacyTag, lerr := codegenw5.TryGuideAdviceLegacyTag(uint8(a.Tag), a.Score, a.Reason)
	if lerr != nil {
		return "", 0, "", lerr
	}
	switch legacyTag {
	case "grant":
		return "grant", int(a.Score), a.Reason, nil
	case "deny":
		return "deny", 0, a.Reason, nil
	default:
		return "", 0, "", errors.New("invalid GuideAdvice")
	}
}

func validateGuideLine(s string) error {
	if len(s) < 1 || len(s) > 1024 {
		return fmt.Errorf("invalid Line: length %d outside [1,1024]", len(s))
	}
	if !utf8.ValidString(s) {
		return errors.New("invalid Line: not valid UTF-8")
	}
	code, err := codegenw5.TryValidateGuideLine(s)
	if err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("invalid Line: length %d outside [1,1024]", len(s))
	case 2:
		return errors.New("invalid Line: contains forbidden NUL, CR, or LF")
	default:
		return fmt.Errorf("invalid Line: status %d", code)
	}
}

// EvalGuideAdapter validates legacy (role, readOnly, tier) inputs at the
// boundary, maps empty tier -> Unspecified, resolves exact tier key before
// wildcard fallback (including empty tier, T08-05), and returns a typed
// GuideAdvice keeping Recommend(0, line) distinct from Decline(reason) (T08-01).
func EvalGuideAdapter(entry GuideEntry, role string, readOnly bool, tier string) (GuideAdvice, error) {
	r, err := ParseGuideRole(role)
	if err != nil {
		return GuideAdvice{}, err
	}
	t, err := ParseGuideTier(tier)
	if err != nil {
		return GuideAdvice{}, err
	}
	access := "write"
	if readOnly {
		access = "read"
	}
	prefix := r.String() + "/" + access + "/"
	exactKey := prefix + t.LegacyKey()
	rule, ok := entry.Rules[exactKey]
	if !ok {
		rule, ok = entry.Rules[prefix+"*"]
		if !ok {
			return GuideAdvice{}, fmt.Errorf("missing guide rule for %q (and wildcard %q)", exactKey, prefix+"*")
		}
	}
	return ruleToAdvice(rule)
}

func ruleToAdvice(r GuideRule) (GuideAdvice, error) {
	hasDeny := r.Deny != ""
	hasBrief := r.Brief != ""
	if hasDeny != hasBrief && r.Score >= 0 && r.Score <= 100 {
		text := r.Brief
		if hasDeny {
			text = r.Deny
		}
		if w5ValidUTF8Cap(text, 1024) {
			status, err := codegenw5.TryEvalGuideRule(hasDeny, hasBrief, int64(r.Score), text)
			if err != nil {
				return GuideAdvice{}, err
			}
			switch status {
			case 0:
				if hasDeny {
					return GuideAdvice{Tag: GuideAdviceDecline, Reason: r.Deny}, nil
				}
				return GuideAdvice{Tag: GuideAdviceRecommend, Score: uint64(r.Score), Reason: r.Brief}, nil
			case 1:
				return GuideAdvice{}, errors.New("malformed guide rule: must set exactly one of deny or brief")
			case 2:
				return GuideAdvice{}, fmt.Errorf("malformed guide rule: score %d outside [0,100]", r.Score)
			case 3:
				return GuideAdvice{}, fmt.Errorf("malformed guide rule: deny must have score 0, got %d", r.Score)
			case 4:
				return GuideAdvice{}, validateGuideLine(text)
			}
		}
	}
	if hasDeny == hasBrief {
		return GuideAdvice{}, errors.New("malformed guide rule: must set exactly one of deny or brief")
	}
	if r.Score < 0 || r.Score > 100 {
		return GuideAdvice{}, fmt.Errorf("malformed guide rule: score %d outside [0,100]", r.Score)
	}
	if hasDeny {
		if r.Score != 0 {
			return GuideAdvice{}, fmt.Errorf("malformed guide rule: deny must have score 0, got %d", r.Score)
		}
		if err := validateGuideLine(r.Deny); err != nil {
			return GuideAdvice{}, err
		}
		return GuideAdvice{Tag: GuideAdviceDecline, Reason: r.Deny}, nil
	}
	if err := validateGuideLine(r.Brief); err != nil {
		return GuideAdvice{}, err
	}
	return GuideAdvice{Tag: GuideAdviceRecommend, Score: uint64(r.Score), Reason: r.Brief}, nil
}

// TranslateLegacyGuide lowers a legacy Nectere GuideEntry into a typed Fari 4
// ModuleIR matching docs/fari4/08-programs.md (5 roles x 5 tiers x 2 access = 50 cases).
func TranslateLegacyGuide(id string, entry GuideEntry) (*spec.ModuleIR, error) {
	roleTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Role"}}
	tierTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Tier"}}
	workTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Work"}}
	scoreTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Score"}}
	lineTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Line"}, Opaque: true}
	adviceTy := &spec.TNominal{ID: spec.NominalID{Module: id, Name: "Advice"}}
	boolTy := &spec.TPrim{Kind: spec.PrimBool}

	roles := []struct {
		legacy  string
		variant string
	}{
		{"implement", "Implement"},
		{"design", "Design"},
		{"plan", "Plan"},
		{"research", "Research"},
		{"review", "Review"},
	}
	tiers := []struct {
		legacy  string
		variant string
	}{
		{"", "Unspecified"},
		{"trivial", "Trivial"},
		{"standard", "Standard"},
		{"complex", "Complex"},
		{"critical", "Critical"},
	}

	arms := make([]spec.IRCaseArm, 0, 50)
	for _, r := range roles {
		for _, readOnly := range []bool{false, true} {
			for _, t := range tiers {
				adv, err := EvalGuideAdapter(entry, r.legacy, readOnly, t.legacy)
				if err != nil {
					return nil, fmt.Errorf("guide %s (%s/%v/%q): %w", id, r.legacy, readOnly, t.legacy, err)
				}
				var body spec.ExprIR
				lineExpr := &spec.IRPrim{
					Op:   "line",
					Args: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstString, Str: adv.Reason, Type: &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(1024)}}},
					Type: lineTy,
				}
				if adv.Tag == GuideAdviceRecommend {
					body = &spec.IRCtor{
						Choice:  adviceTy.ID,
						Variant: "Recommend",
						Tag:     1,
						Args: []spec.ExprIR{
							&spec.IRConst{Kind: spec.ConstInt, Uint: adv.Score, Type: scoreTy},
							lineExpr,
						},
						Type: adviceTy,
					}
				} else {
					body = &spec.IRCtor{
						Choice:  adviceTy.ID,
						Variant: "Decline",
						Tag:     2,
						Args:    []spec.ExprIR{lineExpr},
						Type:    adviceTy,
					}
				}
				arms = append(arms, spec.IRCaseArm{
					Patterns: []spec.Pattern{
						&spec.CtorPat{Qualifier: "Role", Name: r.variant},
						&spec.CtorPat{Qualifier: "Tier", Name: t.variant},
						&spec.LitPat{Expr: &spec.BoolLitExpr{Value: readOnly}},
					},
					Body: body,
				})
			}
		}
	}

	wVar := &spec.IRVar{Name: "w", Type: workTy}
	mod := &spec.ModuleIR{
		Module:  id,
		Profile: spec.DefaultProfile(),
		Types: []spec.TypeDefIR{
			{
				Export: true,
				Opaque: false,
				ID:     scoreTy.ID,
				Body:   spec.NewRange(spec.NatConst(0), spec.NatConst(100)),
			},
			{
				Export:  true,
				Opaque:  true,
				ID:      lineTy.ID,
				Body:    &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(1024)},
				Derives: map[spec.PredicateKind]bool{spec.PredData: true},
			},
		},
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     roleTy.ID,
				Variants: []spec.VariantIR{
					{Name: "Implement", Tag: 1},
					{Name: "Design", Tag: 2},
					{Name: "Plan", Tag: 3},
					{Name: "Research", Tag: 4},
					{Name: "Review", Tag: 5},
				},
			},
			{
				Export: true,
				ID:     tierTy.ID,
				Variants: []spec.VariantIR{
					{Name: "Unspecified", Tag: 1},
					{Name: "Trivial", Tag: 2},
					{Name: "Standard", Tag: 3},
					{Name: "Complex", Tag: 4},
					{Name: "Critical", Tag: 5},
				},
			},
			{
				Export: true,
				ID:     adviceTy.ID,
				Variants: []spec.VariantIR{
					{
						Name: "Recommend",
						Tag:  1,
						Fields: []spec.FieldIR{
							{Name: "score", Type: scoreTy, FieldID: 1},
							{Name: "brief", Type: lineTy, FieldID: 2},
						},
					},
					{
						Name: "Decline",
						Tag:  2,
						Fields: []spec.FieldIR{
							{Name: "reason", Type: lineTy, FieldID: 1},
						},
					},
				},
			},
		},
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     workTy.ID,
				Fields: []spec.FieldIR{
					{Name: "role", Type: roleTy, FieldID: 1},
					{Name: "tier", Type: tierTy, FieldID: 2},
					{Name: "read_only", Type: boolTy, FieldID: 3},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Export:     true,
				IsDecision: true,
				Name:       "assignment",
				Args:       []spec.ParamIR{{Name: "w", Type: workTy}},
				Ret:        adviceTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{
						&spec.IRField{Target: wVar, Field: "role", Type: roleTy},
						&spec.IRField{Target: wVar, Field: "tier", Type: tierTy},
						&spec.IRField{Target: wVar, Field: "read_only", Type: boolTy},
					},
					Arms: arms,
					Type: adviceTy,
				},
			},
		},
	}
	if entry.SHA256 != "" {
		mod.Interface.SourceDigest = entry.SHA256
	}
	return mod, nil
}

// GuideRow is one legacy boundary row `[id, key, tag, score, reason]`.
type GuideRow struct {
	ID     string
	Key    string
	Tag    string
	Score  int
	Reason string
}

// GuideParityReport summarizes a CheckGuideBundleParity run.
type GuideParityReport struct {
	Guides      int
	Cases       int
	Grants      int
	Denies      int
	SHA256      string
	MatchesSpec bool
	Rows        []GuideRow
}

// CheckGuideBundleParity evaluates all guides in bundle in canonical order
// (sorted guide IDs; roles implement, design, plan, research, review; access
// write, read; tiers "", trivial, standard, complex, critical), encodes the
// compact ASCII-escaped JSON array of [id,key,tag,score,reason] rows with no
// trailing newline, and computes its SHA-256 digest.
func CheckGuideBundleParity(bundle GuideBundle) (GuideParityReport, error) {
	ids := make([]string, 0, len(bundle.Guides))
	for id := range bundle.Guides {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	roles := []string{"implement", "design", "plan", "research", "review"}
	accesses := []struct {
		name     string
		readOnly bool
	}{
		{"write", false},
		{"read", true},
	}
	tiers := []string{"", "trivial", "standard", "complex", "critical"}

	var report GuideParityReport
	report.Guides = len(ids)
	report.Rows = make([]GuideRow, 0, len(ids)*50)

	var buf bytes.Buffer
	buf.WriteByte('[')
	first := true
	for _, id := range ids {
		entry := bundle.Guides[id]
		for _, role := range roles {
			for _, acc := range accesses {
				for _, tier := range tiers {
					adv, err := EvalGuideAdapter(entry, role, acc.readOnly, tier)
					if err != nil {
						return report, fmt.Errorf("guide %s (%s/%s/%s): %w", id, role, acc.name, tier, err)
					}
					tag, score, reason, err := adv.LegacyBoundary()
					if err != nil {
						return report, fmt.Errorf("guide %s (%s/%s/%s): %w", id, role, acc.name, tier, err)
					}
					key := role + "/" + acc.name + "/" + tier
					if tag == "grant" {
						report.Grants++
					} else {
						report.Denies++
					}
					report.Cases++
					report.Rows = append(report.Rows, GuideRow{
						ID:     id,
						Key:    key,
						Tag:    tag,
						Score:  score,
						Reason: reason,
					})
					if !first {
						buf.WriteByte(',')
					}
					first = false
					buf.WriteByte('[')
					writeASCIIJSONString(&buf, id)
					buf.WriteByte(',')
					writeASCIIJSONString(&buf, key)
					buf.WriteByte(',')
					writeASCIIJSONString(&buf, tag)
					buf.WriteByte(',')
					buf.WriteString(strconv.Itoa(score))
					buf.WriteByte(',')
					writeASCIIJSONString(&buf, reason)
					buf.WriteByte(']')
				}
			}
		}
	}
	buf.WriteByte(']')

	sum := sha256.Sum256(buf.Bytes())
	report.SHA256 = hex.EncodeToString(sum[:])
	report.MatchesSpec = report.SHA256 == ExpectedGuideBundleSHA256
	return report, nil
}

// ParseGuideBundleJSON unmarshals a Nectere bundle.json payload.
func ParseGuideBundleJSON(data []byte) (GuideBundle, error) {
	var b GuideBundle
	if err := json.Unmarshal(data, &b); err != nil {
		return GuideBundle{}, err
	}
	return b, nil
}

// writeASCIIJSONString matches Python's json.dumps(..., ensure_ascii=True):
// escapes non-ASCII runes as \uXXXX (lowercase hex) and does NOT HTML-escape
// '<', '>', or '&'.
func writeASCIIJSONString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else if r < 0x7f {
				b.WriteByte(byte(r))
			} else if r <= 0xffff {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				// UTF-16 surrogate pair for code points > U+FFFF.
				r1 := r - 0x10000
				hi := 0xd800 + (r1 >> 10)
				lo := 0xdc00 + (r1 & 0x3ff)
				fmt.Fprintf(b, `\u%04x\u%04x`, hi, lo)
			}
		}
	}
	b.WriteByte('"')
}
