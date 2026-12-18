package cost

import (
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CheckCausalGraph verifies that a reactive activation graph terminates between
// external inputs (Chapter 07). It runs Tarjan's SCC algorithm and checks:
//   - no unknown effects on any node
//   - no unbounded fan-out on any node
//   - no budget renewal on any node (T07-04)
//   - no external root with an incoming internal producer
//   - no ambient clock without a causal path from an external root (T07-06)
//   - no cycles or non-decreasing SCCs (T07-03, T07-05)
//
// Any violation returns F4-CAUSE with a deterministic witness.
func (an *Analyzer) CheckCausalGraph(nodes []spec.ActivationNode, edges []spec.ActivationEdge, span spec.Span) *spec.Diag {
	nodeMap := make(map[string]spec.ActivationNode, len(nodes))
	nodeIDs := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if _, exists := nodeMap[n.ID]; !exists {
			nodeIDs = append(nodeIDs, n.ID)
		}
		nodeMap[n.ID] = n
	}
	sort.Strings(nodeIDs)

	// 1. Node-level static prohibitions.
	for _, id := range nodeIDs {
		n := nodeMap[id]
		nSpan := n.Span
		if nSpan.IsZero() {
			nSpan = span
		}
		if n.UnknownEffect {
			return spec.NewDiag(
				spec.ErrCause,
				nSpan,
				"activation node %q has an unknown effect",
				n.ID,
			).WithWitness(n.ID)
		}
		if n.UnboundedFan {
			return spec.NewDiag(
				spec.ErrCause,
				nSpan,
				"activation node %q has unbounded fan-out",
				n.ID,
			).WithWitness(n.ID)
		}
		if n.RenewsBudget {
			return spec.NewDiag(
				spec.ErrCause,
				nSpan,
				"activation node %q renews its own or parent budget",
				n.ID,
			).WithWitness(n.ID)
		}
	}

	// Build deterministic adjacency list and check external-root incoming edges.
	adj := make(map[string][]string, len(nodeIDs))
	selfLoop := make(map[string]bool)
	for _, e := range edges {
		if _, ok := nodeMap[e.From]; !ok {
			nodeMap[e.From] = spec.ActivationNode{ID: e.From}
			nodeIDs = append(nodeIDs, e.From)
		}
		if _, ok := nodeMap[e.To]; !ok {
			nodeMap[e.To] = spec.ActivationNode{ID: e.To}
			nodeIDs = append(nodeIDs, e.To)
		}
		if dst := nodeMap[e.To]; dst.ExternalRoot {
			eSpan := e.Span
			if eSpan.IsZero() {
				eSpan = span
			}
			return spec.NewDiag(
				spec.ErrCause,
				eSpan,
				"external root %q cannot have incoming internal producer %q",
				e.To, e.From,
			).WithWitness(fmt.Sprintf("%s -> %s", e.From, e.To))
		}
		if e.From == e.To {
			selfLoop[e.From] = true
		}
		adj[e.From] = append(adj[e.From], e.To)
	}
	sort.Strings(nodeIDs)
	for id := range adj {
		sort.Strings(adj[id])
	}

	// 2. Reachability from external roots for ambient clock check (T07-06).
	reachableFromRoot := make(map[string]bool, len(nodeIDs))
	var queue []string
	for _, id := range nodeIDs {
		if nodeMap[id].ExternalRoot {
			reachableFromRoot[id] = true
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if !reachableFromRoot[nxt] {
				reachableFromRoot[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	for _, id := range nodeIDs {
		n := nodeMap[id]
		if n.AmbientClock && !reachableFromRoot[id] {
			nSpan := n.Span
			if nSpan.IsZero() {
				nSpan = span
			}
			return spec.NewDiag(
				spec.ErrCause,
				nSpan,
				"ambient clock node %q has no causal path from an external root",
				n.ID,
			).WithWitness(n.ID)
		}
	}

	// 3. Tarjan's SCC algorithm to detect any cycle / non-decreasing SCC.
	sccs := tarjanSCC(nodeIDs, adj)
	for _, scc := range sccs {
		if len(scc) > 1 {
			cyclePath := findCyclePath(scc, adj)
			return spec.NewDiag(
				spec.ErrCause,
				span,
				"causal activation cycle detected: %s",
				strings.Join(cyclePath, " -> "),
			).WithWitness(strings.Join(cyclePath, " -> "))
		}
		if len(scc) == 1 && selfLoop[scc[0]] {
			id := scc[0]
			cycle := fmt.Sprintf("%s -> %s", id, id)
			return spec.NewDiag(
				spec.ErrCause,
				span,
				"causal activation self-cycle detected: %s",
				cycle,
			).WithWitness(cycle)
		}
	}

	return nil
}

func tarjanSCC(nodeIDs []string, adj map[string][]string) [][]string {
	index := 0
	indices := make(map[string]int, len(nodeIDs))
	lowlink := make(map[string]int, len(nodeIDs))
	onStack := make(map[string]bool, len(nodeIDs))
	var stack []string
	var sccs [][]string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		index++
		indices[v] = index
		lowlink[v] = index
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			sort.Strings(comp)
			sccs = append(sccs, comp)
		}
	}

	for _, id := range nodeIDs {
		if indices[id] == 0 {
			strongConnect(id)
		}
	}
	return sccs
}

// findCyclePath returns a deterministic simple cycle witness inside scc.
func findCyclePath(scc []string, adj map[string][]string) []string {
	inSCC := make(map[string]bool, len(scc))
	for _, id := range scc {
		inSCC[id] = true
	}
	start := scc[0]
	// BFS from start's neighbors inside scc back to start.
	parent := make(map[string]string, len(scc))
	visited := make(map[string]bool, len(scc))
	var queue []string
	for _, nxt := range adj[start] {
		if !inSCC[nxt] {
			continue
		}
		if nxt == start {
			return []string{start, start}
		}
		if !visited[nxt] {
			visited[nxt] = true
			parent[nxt] = start
			queue = append(queue, nxt)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if !inSCC[nxt] {
				continue
			}
			if nxt == start {
				// Reconstruct path: start -> ... -> cur -> start.
				rev := []string{start, cur}
				for p := cur; p != start; p = parent[p] {
					if parent[p] != start {
						rev = append(rev, parent[p])
					}
				}
				rev = append(rev, start)
				for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
					rev[i], rev[j] = rev[j], rev[i]
				}
				return rev
			}
			if !visited[nxt] {
				visited[nxt] = true
				parent[nxt] = cur
				queue = append(queue, nxt)
			}
		}
	}
	return append(append([]string(nil), scc...), start)
}
