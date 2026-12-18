package codegen

import "errors"

// LegacyRulingTag is a 1-based tag for the legacy Fari 3 recognizer adapter
// (docs/fari4/08-programs.md). Zero value is invalid.
type LegacyRulingTag uint8

const (
	// LegacyRulingNone represents None (no ruling).
	LegacyRulingNone LegacyRulingTag = 1
	// LegacyRulingSomeDeny represents Some(Deny) (a ruling without a value).
	LegacyRulingSomeDeny LegacyRulingTag = 2
	// LegacyRulingSomeGrant represents Some(Grant(v)) (a ruling with an explicit boolean value, including false).
	LegacyRulingSomeGrant LegacyRulingTag = 3
	// LegacyRulingUnknownPresence represents a collapsed legacy library result where absence cannot be distinguished from the zero value.
	LegacyRulingUnknownPresence LegacyRulingTag = 4
)

// LegacyRuling preserves the three-state Fari 3 recognizer distinction:
//   - None
//   - Some(Deny)
//   - Some(Grant(false)) / Some(Grant(true))
//
// plus UnknownPresence when an older library collapsed absence into the zero
// value. Its Go zero value is invalid.
type LegacyRuling struct {
	Tag     LegacyRulingTag
	Granted bool
}

// LegacyNone constructs None (no ruling).
func LegacyNone() LegacyRuling {
	return LegacyRuling{Tag: LegacyRulingNone}
}

// LegacySomeDeny constructs Some(Deny) (ruling without a value).
func LegacySomeDeny() LegacyRuling {
	return LegacyRuling{Tag: LegacyRulingSomeDeny}
}

// LegacySomeGrant constructs Some(Grant(v)) (ruling with an explicit bool value).
func LegacySomeGrant(v bool) LegacyRuling {
	return LegacyRuling{Tag: LegacyRulingSomeGrant, Granted: v}
}

// LegacyUnknownPresence constructs UnknownPresence without fabricating a
// missing distinction.
func LegacyUnknownPresence() LegacyRuling {
	return LegacyRuling{Tag: LegacyRulingUnknownPresence}
}

// FromLegacyCollapsed adapts a legacy boolean result: when hasPresence is false
// and val is false, it returns UnknownPresence rather than fabricating None or
// Some(Grant(false)).
func FromLegacyCollapsed(val bool, hasPresence bool) LegacyRuling {
	if !hasPresence {
		if val {
			return LegacySomeGrant(true)
		}
		return LegacyUnknownPresence()
	}
	return LegacySomeGrant(val)
}

// IsValid reports whether r has a valid non-zero tag.
func (r LegacyRuling) IsValid() bool {
	return r.Tag >= LegacyRulingNone && r.Tag <= LegacyRulingUnknownPresence
}

// Validate returns an error if r is uninitialized (zero tag) or unknown.
func (r LegacyRuling) Validate() error {
	if !r.IsValid() {
		return errors.New("invalid LegacyRuling: uninitialized zero tag")
	}
	return nil
}
