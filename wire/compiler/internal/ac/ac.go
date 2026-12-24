// Package ac builds compact, target-agnostic deterministic Aho-Corasick DFAs
// for boolean multi-substring matching over printable ASCII (32..126).
package ac

import (
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/compiler/internal/acpolicy"
)

// MaxTableEntries caps NumStates*(AlphaSize+1) so generated transition tables
// stay compact; callers fall back to sequential scanning when Build returns nil.
const MaxTableEntries = 65536

// DFA is a compiled, alphabet-compressed Aho-Corasick transition table.
type DFA struct {
	Alpha     [95]uint8 // maps printable ASCII b in [32,126] (index b-32) to 0 (unseen) or 1..AlphaSize
	AlphaSize int       // distinct printable ASCII bytes in kept patterns (1..95)
	NumStates int       // reachable non-accepting states (>= 1)
	MinLen    int       // minimum pattern length (>= 1)
	Trans     []uint16  // flat NumStates*(AlphaSize+1); Sentinel() indicates a match
}

// Width returns the number of columns per state (unseen class 0 plus AlphaSize).
func (d *DFA) Width() int { return d.AlphaSize + 1 }

// UseUint16 reports whether state indices require 16-bit entries instead of uint8.
func (d *DFA) UseUint16() bool { return d.NumStates > 254 }

// Sentinel returns the accepting transition value (0xFF for uint8, 0xFFFF for uint16).
func (d *DFA) Sentinel() uint16 {
	if d.UseUint16() {
		return 0xFFFF
	}
	return 0xFF
}

// Build builds a deterministic single-pass Aho-Corasick DFA over >=4 non-empty
// printable ASCII (32..126) phrases when NumStates*(AlphaSize+1) <= MaxTableEntries.
// Returns nil when ineligible or above budget so callers fall back to slice scan.
func Build(members []string) *DFA {
	if len(members) < 4 || len(members) > 8192 {
		return nil
	}
	for _, m := range members {
		if len(m) == 0 || len(m) > 4096 || !utf8.ValidString(m) {
			return nil
		}
	}
	res, err := acpolicy.TryBuildDfa(members)
	if err != nil || !res.Ok {
		return nil
	}
	dfa := &DFA{
		AlphaSize: int(res.AlphaSize),
		NumStates: int(res.NumStates),
		MinLen:    int(res.MinLen),
		Trans:     res.Trans,
	}
	copy(dfa.Alpha[:], res.Alpha)
	return dfa
}
