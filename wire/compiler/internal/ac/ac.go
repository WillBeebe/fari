// Package ac builds compact, target-agnostic deterministic Aho-Corasick DFAs
// for boolean multi-substring matching over printable ASCII (32..126).
//
// Because callers only ask whether any pattern occurs, all accepting states
// collapse into a single terminal sentinel (0xFF when NumStates <= 254, else
// 0xFFFF). Both the Go backend and future backends (such as Fari 2 Rust) can
// emit static lookup tables directly from the resulting flat transition slice.
package ac

import (
	"slices"
	"strings"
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

type edge struct {
	sym  uint8
	next int
}

type node struct {
	edges  []edge
	fail   int
	accept bool
}

// Build builds a deterministic single-pass Aho-Corasick DFA over >=4 non-empty
// printable ASCII (32..126) phrases when NumStates*(AlphaSize+1) <= MaxTableEntries.
// Returns nil when ineligible or above budget so callers fall back to slice scan.
func Build(members []string) *DFA {
	if len(members) < 4 {
		return nil
	}
	minLen := len(members[0])
	for _, m := range members {
		if len(m) == 0 {
			return nil
		}
		if len(m) < minLen {
			minLen = len(m)
		}
		for i := 0; i < len(m); i++ {
			if m[i] < 32 || m[i] > 126 {
				return nil
			}
		}
	}

	sorted := slices.Clone(members)
	slices.Sort(sorted)
	kept := sorted[:0]
	for _, m := range sorted {
		if len(kept) > 0 && strings.HasPrefix(m, kept[len(kept)-1]) {
			continue
		}
		kept = append(kept, m)
	}

	var present [95]bool
	for _, m := range kept {
		for i := 0; i < len(m); i++ {
			present[m[i]-32] = true
		}
	}
	var alpha [95]uint8
	alphaSize := 0
	for i, ok := range present {
		if ok {
			alphaSize++
			alpha[i] = uint8(alphaSize)
		}
	}
	width := alphaSize + 1
	maxStates := MaxTableEntries / width
	if maxStates < 1 {
		return nil
	}

	const maxTrieNodes = MaxTableEntries * 4
	nodes := make([]node, 1, min(len(kept)*8+1, maxStates+len(kept)))
	// Because kept is sorted lexicographically and alpha preserves ASCII order,
	// outgoing edges on every node are inserted in strictly ascending sym order.
	for _, m := range kept {
		u := 0
		for i := 0; i < len(m); i++ {
			sym := alpha[m[i]-32]
			edges := nodes[u].edges
			if n := len(edges); n > 0 && edges[n-1].sym == sym {
				u = edges[n-1].next
			} else {
				next := len(nodes)
				if next >= maxTrieNodes {
					return nil
				}
				nodes = append(nodes, node{})
				nodes[u].edges = append(nodes[u].edges, edge{sym: sym, next: next})
				u = next
			}
		}
		nodes[u].accept = true
	}

	var rootNext [96]int
	id := make([]int, len(nodes))
	for i := range id {
		id[i] = -1
	}
	id[0] = 0
	queue := make([]int, 1, min(len(nodes), maxStates))
	queue[0] = 0
	for _, e := range nodes[0].edges {
		rootNext[e.sym] = e.next
		if !nodes[e.next].accept {
			if len(queue) >= maxStates {
				return nil
			}
			id[e.next] = len(queue)
			queue = append(queue, e.next)
		}
	}
	findEdge := func(u int, sym uint8) int {
		if u == 0 {
			return rootNext[sym]
		}
		for _, e := range nodes[u].edges {
			if e.sym == sym {
				return e.next
			}
			if e.sym > sym {
				return 0
			}
		}
		return 0
	}
	for qi := 1; qi < len(queue); qi++ {
		u := queue[qi]
		fu := nodes[u].fail
		for _, e := range nodes[u].edges {
			f := fu
			var fv int
			for {
				fv = findEdge(f, e.sym)
				if fv != 0 || f == 0 {
					break
				}
				f = nodes[f].fail
			}
			v := e.next
			nodes[v].fail = fv
			if nodes[fv].accept {
				nodes[v].accept = true
			}
			if !nodes[v].accept {
				if len(queue) >= maxStates {
					return nil
				}
				id[v] = len(queue)
				queue = append(queue, v)
			}
		}
	}

	numStates := len(queue)
	dfa := &DFA{
		Alpha:     alpha,
		AlphaSize: alphaSize,
		NumStates: numStates,
		MinLen:    minLen,
		Trans:     make([]uint16, numStates*width),
	}
	sentinel := dfa.Sentinel()
	for sid, u := range queue {
		row := dfa.Trans[sid*width : (sid+1)*width]
		if sid > 0 {
			fSid := id[nodes[u].fail]
			copy(row, dfa.Trans[fSid*width:(fSid+1)*width])
		}
		for _, e := range nodes[u].edges {
			if nodes[e.next].accept {
				row[e.sym] = sentinel
			} else {
				row[e.sym] = uint16(id[e.next])
			}
		}
	}
	return dfa
}
