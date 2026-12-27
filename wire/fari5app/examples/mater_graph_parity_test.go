package examples

import (
	"bytes"
	"container/heap"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

//go:embed mater_graph_declarations.fari
var materGraphDeclarationsSource []byte

//go:embed mater_reducers.fari
var materReducersSource []byte

//go:embed testdata/mater_invalid_loop_bound.fari
var materInvalidLoopBoundSource []byte

const goldenOneDecisionExpectedDigest = "0b5005710b25be004c8e70e1776fff55ee2111ddfe1b0fbef98b546820883316"

type neutralPort struct {
	Name   string `json:"name"`
	From   string `json:"from"`
	Schema string `json:"schema"`
}

type neutralSlot struct {
	Name       string `json:"name"`
	Capability string `json:"capability"`
	Purpose    string `json:"purpose"`
	Schema     string `json:"schema"`
	Ceiling    int64  `json:"ceiling"`
}

type neutralNode struct {
	ID      string        `json:"id"`
	Kind    string        `json:"kind"`
	Output  string        `json:"output"`
	Reducer string        `json:"reducer"`
	Policy  string        `json:"policy"`
	Inputs  []neutralPort `json:"inputs"`
	Slots   []neutralSlot `json:"slots"`
}

type neutralSpec struct {
	Schema string        `json:"schema"`
	Nodes  []neutralNode `json:"nodes"`
}

type neutralSlotRequest struct {
	Name    string `json:"name"`
	Payload string `json:"payload"`
	Cost    int64  `json:"cost"`
}

type neutralReducerOutcome struct {
	Disposition  string               `json:"disposition"`
	Reason       string               `json:"reason"`
	OutputSchema string               `json:"output_schema"`
	Output       string               `json:"output"`
	Slots        []neutralSlotRequest `json:"slots"`
}

type neutralLimits struct {
	MaxSpecBytes int
	MaxNodes     int
	MaxEdges     int
	MaxFanOut    int
	MaxSlots     int
}

func defaultNeutralLimits() neutralLimits {
	return neutralLimits{
		MaxSpecBytes: 65536,
		MaxNodes:     64,
		MaxEdges:     128,
		MaxFanOut:    16,
		MaxSlots:     16,
	}
}

type neutralValidationError struct {
	Class string
	Code  string
	Node  string
	Port  string
	Slot  int
	Msg   string
}

func (e *neutralValidationError) Error() string {
	return fmt.Sprintf("%s/%s (node=%q port=%q slot=%d): %s", e.Class, e.Code, e.Node, e.Port, e.Slot, e.Msg)
}

type compiledNeutralPlan struct {
	Spec       neutralSpec
	Canonical  []byte
	Digest     string
	Order      []string
	nodeByID   map[string]int
	isInput    []bool
	dependents [][]int
	orderNodes []int
}

func isNeutralIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isNeutralPolicy(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

type intHeap []int

func (h intHeap) Len() int           { return len(h) }
func (h intHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h intHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *intHeap) Push(x any)        { *h = append(*h, x.(int)) }
func (h *intHeap) Pop() any {
	old := *h
	n := len(old)
	v := old[n-1]
	*h = old[:n-1]
	return v
}

// compileNeutralGraph implements the neutral CONTRACT.md §1 validator and
// canonical JSON encoder purely inside Fari's test suite without importing Mater.
func compileNeutralGraph(spec neutralSpec, lim neutralLimits) (*compiledNeutralPlan, *neutralValidationError) {
	if lim.MaxSpecBytes <= 0 || lim.MaxNodes <= 0 || lim.MaxEdges <= 0 || lim.MaxFanOut <= 0 || lim.MaxSlots <= 0 {
		return nil, &neutralValidationError{Class: "limit", Code: "invalid_limits", Slot: -1, Msg: "limits must be positive"}
	}
	if len(spec.Nodes) > lim.MaxNodes {
		return nil, &neutralValidationError{Class: "limit", Code: "too_many_nodes", Slot: -1, Msg: "node count exceeds limit"}
	}
	var totalEdges, totalSlots int
	fanOut := make(map[string]int, len(spec.Nodes))
	declared := make(map[string]bool, len(spec.Nodes))
	for _, n := range spec.Nodes {
		declared[n.ID] = true
		totalEdges += len(n.Inputs)
		if totalEdges > lim.MaxEdges {
			return nil, &neutralValidationError{Class: "limit", Code: "too_many_edges", Slot: -1, Msg: "edge count exceeds limit"}
		}
		totalSlots += len(n.Slots)
		if totalSlots > lim.MaxSlots {
			return nil, &neutralValidationError{Class: "limit", Code: "too_many_slots", Slot: -1, Msg: "slot count exceeds limit"}
		}
	}
	for _, n := range spec.Nodes {
		for _, p := range n.Inputs {
			if declared[p.From] {
				fanOut[p.From]++
				if fanOut[p.From] > lim.MaxFanOut {
					return nil, &neutralValidationError{Class: "limit", Code: "fan_out_exceeded", Node: p.From, Slot: -1, Msg: "fan-out exceeds limit"}
				}
			}
		}
	}

	if spec.Schema != "mater.graph/v1" {
		return nil, &neutralValidationError{Class: "decode", Code: "invalid_schema", Slot: -1, Msg: "schema must be mater.graph/v1"}
	}

	nodes := make([]neutralNode, len(spec.Nodes))
	for i, n := range spec.Nodes {
		cp := n
		if n.Inputs == nil {
			cp.Inputs = []neutralPort{}
		} else {
			cp.Inputs = slices.Clone(n.Inputs)
		}
		if n.Slots == nil {
			cp.Slots = []neutralSlot{}
		} else {
			cp.Slots = slices.Clone(n.Slots)
		}
		nodes[i] = cp
	}

	for _, n := range nodes {
		if !isNeutralIdent(n.ID) {
			return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Slot: -1, Msg: "invalid node id"}
		}
	}
	slices.SortStableFunc(nodes, func(a, b neutralNode) int {
		return strings.Compare(a.ID, b.ID)
	})
	seenSlots := make(map[string]bool)
	for i := range nodes {
		n := &nodes[i]
		if i > 0 && n.ID == nodes[i-1].ID {
			return nil, &neutralValidationError{Class: "name", Code: "duplicate_node", Node: n.ID, Slot: -1, Msg: "duplicate node id"}
		}
		if !isNeutralIdent(n.Output) {
			return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Node: n.ID, Slot: -1, Msg: "invalid output schema"}
		}
		if n.Reducer != "" && !isNeutralIdent(n.Reducer) {
			return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Node: n.ID, Slot: -1, Msg: "invalid reducer name"}
		}
		if n.Policy != "" && !isNeutralPolicy(n.Policy) {
			return nil, &neutralValidationError{Class: "name", Code: "invalid_policy", Node: n.ID, Slot: -1, Msg: "invalid policy digest"}
		}
		for _, p := range n.Inputs {
			if !isNeutralIdent(p.Name) {
				return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Node: n.ID, Slot: -1, Msg: "invalid port name"}
			}
		}
		slices.SortStableFunc(n.Inputs, func(a, b neutralPort) int {
			return strings.Compare(a.Name, b.Name)
		})
		for pi, p := range n.Inputs {
			if pi > 0 && p.Name == n.Inputs[pi-1].Name {
				return nil, &neutralValidationError{Class: "name", Code: "duplicate_port", Node: n.ID, Port: p.Name, Slot: -1, Msg: "duplicate port"}
			}
			if !isNeutralIdent(p.From) || !isNeutralIdent(p.Schema) {
				return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Node: n.ID, Port: p.Name, Slot: -1, Msg: "invalid port reference or schema"}
			}
		}
		for si, s := range n.Slots {
			if !isNeutralIdent(s.Name) || !isNeutralIdent(s.Capability) || !isNeutralIdent(s.Purpose) || !isNeutralIdent(s.Schema) {
				return nil, &neutralValidationError{Class: "name", Code: "invalid_name", Node: n.ID, Slot: si, Msg: "invalid slot identifier"}
			}
			if seenSlots[s.Name] {
				return nil, &neutralValidationError{Class: "name", Code: "duplicate_slot", Node: n.ID, Slot: si, Msg: "duplicate slot name"}
			}
			seenSlots[s.Name] = true
		}
	}

	nodeByID := make(map[string]int, len(nodes))
	for i := range nodes {
		nodeByID[nodes[i].ID] = i
	}

	var inputCount, computeCount int
	for i := range nodes {
		n := &nodes[i]
		switch n.Kind {
		case "input":
			inputCount++
			if n.Reducer != "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "input_has_reducer", Node: n.ID, Slot: -1, Msg: "input must not declare reducer"}
			}
			if n.Policy != "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "input_has_policy", Node: n.ID, Slot: -1, Msg: "input must not declare policy"}
			}
			if len(n.Inputs) > 0 {
				return nil, &neutralValidationError{Class: "node_shape", Code: "input_has_ports", Node: n.ID, Port: n.Inputs[0].Name, Slot: -1, Msg: "input must not declare ports"}
			}
			if len(n.Slots) > 0 {
				return nil, &neutralValidationError{Class: "node_shape", Code: "input_has_slots", Node: n.ID, Slot: 0, Msg: "input must not declare slots"}
			}
		case "view":
			computeCount++
			if n.Reducer == "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_reducer", Node: n.ID, Slot: -1, Msg: "view requires reducer"}
			}
			if n.Policy == "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_policy", Node: n.ID, Slot: -1, Msg: "view requires policy"}
			}
			if len(n.Inputs) == 0 {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_ports", Node: n.ID, Slot: -1, Msg: "view requires ports"}
			}
			if len(n.Slots) > 0 {
				return nil, &neutralValidationError{Class: "node_shape", Code: "view_has_slots", Node: n.ID, Slot: 0, Msg: "view must not declare slots"}
			}
		case "decision":
			computeCount++
			if n.Reducer == "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_reducer", Node: n.ID, Slot: -1, Msg: "decision requires reducer"}
			}
			if n.Policy == "" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_policy", Node: n.ID, Slot: -1, Msg: "decision requires policy"}
			}
			if len(n.Inputs) == 0 {
				return nil, &neutralValidationError{Class: "node_shape", Code: "missing_ports", Node: n.ID, Slot: -1, Msg: "decision requires ports"}
			}
			for si, s := range n.Slots {
				if s.Ceiling <= 0 {
					return nil, &neutralValidationError{Class: "node_shape", Code: "invalid_ceiling", Node: n.ID, Slot: si, Msg: "slot ceiling must be positive"}
				}
			}
		default:
			return nil, &neutralValidationError{Class: "node_shape", Code: "invalid_kind", Node: n.ID, Slot: -1, Msg: "invalid node kind"}
		}
		for _, p := range n.Inputs {
			if idx, ok := nodeByID[p.From]; ok && nodes[idx].Kind == "decision" {
				return nil, &neutralValidationError{Class: "node_shape", Code: "decision_as_producer", Node: n.ID, Port: p.Name, Slot: -1, Msg: "decision is terminal"}
			}
		}
	}
	if inputCount == 0 {
		return nil, &neutralValidationError{Class: "node_shape", Code: "missing_input", Slot: -1, Msg: "missing input"}
	}
	if computeCount == 0 {
		return nil, &neutralValidationError{Class: "node_shape", Code: "missing_compute", Slot: -1, Msg: "missing compute"}
	}

	for i := range nodes {
		for _, p := range nodes[i].Inputs {
			if _, ok := nodeByID[p.From]; !ok {
				return nil, &neutralValidationError{Class: "unresolved_edge", Code: "unresolved_edge", Node: nodes[i].ID, Port: p.Name, Slot: -1, Msg: "unknown producer"}
			}
		}
	}

	for i := range nodes {
		for _, p := range nodes[i].Inputs {
			prod := nodes[nodeByID[p.From]]
			if p.Schema != prod.Output {
				return nil, &neutralValidationError{Class: "type", Code: "schema_mismatch", Node: nodes[i].ID, Port: p.Name, Slot: -1, Msg: "port schema mismatch"}
			}
		}
	}

	n := len(nodes)
	outgoing := make([][]int, n)
	dependents := make([][]int, n)
	inDegree := make([]int, n)
	isInput := make([]bool, n)
	for c := 0; c < n; c++ {
		if nodes[c].Kind == "input" {
			isInput[c] = true
		}
		inDegree[c] = len(nodes[c].Inputs)
		for _, p := range nodes[c].Inputs {
			u := nodeByID[p.From]
			outgoing[u] = append(outgoing[u], c)
			if len(dependents[u]) == 0 || dependents[u][len(dependents[u])-1] != c {
				dependents[u] = append(dependents[u], c)
			}
		}
	}

	var h intHeap
	for i := 0; i < n; i++ {
		if inDegree[i] == 0 {
			heap.Push(&h, i)
		}
	}
	orderNodes := make([]int, 0, n)
	order := make([]string, 0, n)
	for h.Len() > 0 {
		u := heap.Pop(&h).(int)
		orderNodes = append(orderNodes, u)
		order = append(order, nodes[u].ID)
		for _, c := range outgoing[u] {
			inDegree[c]--
			if inDegree[c] == 0 {
				heap.Push(&h, c)
			}
		}
	}
	if len(orderNodes) < n {
		// Identify lexicographically smallest node remaining with positive in-degree or self-edge.
		for u := 0; u < n; u++ {
			for _, p := range nodes[u].Inputs {
				if nodeByID[p.From] == u {
					return nil, &neutralValidationError{Class: "cycle", Code: "self_edge", Node: nodes[u].ID, Port: p.Name, Slot: -1, Msg: "self edge"}
				}
			}
		}
		for u := 0; u < n; u++ {
			if inDegree[u] > 0 {
				return nil, &neutralValidationError{Class: "cycle", Code: "cycle", Node: nodes[u].ID, Slot: -1, Msg: "dependency cycle"}
			}
		}
		return nil, &neutralValidationError{Class: "cycle", Code: "cycle", Slot: -1, Msg: "dependency cycle"}
	}

	canonSpec := neutralSpec{Schema: "mater.graph/v1", Nodes: nodes}
	canon, err := json.Marshal(canonSpec)
	if err != nil {
		return nil, &neutralValidationError{Class: "decode", Code: "malformed_json", Slot: -1, Msg: err.Error()}
	}
	if len(canon) > lim.MaxSpecBytes {
		return nil, &neutralValidationError{Class: "limit", Code: "spec_too_large", Slot: -1, Msg: "canonical spec exceeds MaxSpecBytes"}
	}
	sum := sha256.Sum256(canon)
	return &compiledNeutralPlan{
		Spec:       canonSpec,
		Canonical:  canon,
		Digest:     hex.EncodeToString(sum[:]),
		Order:      order,
		nodeByID:   nodeByID,
		isInput:    isInput,
		dependents: dependents,
		orderNodes: orderNodes,
	}, nil
}

func (p *compiledNeutralPlan) affected(changedInputs []string) []string {
	visited := make([]bool, len(p.Spec.Nodes))
	var q []int
	for _, id := range changedInputs {
		idx, ok := p.nodeByID[id]
		if !ok || !p.isInput[idx] || visited[idx] {
			continue
		}
		visited[idx] = true
		q = append(q, idx)
	}
	for head := 0; head < len(q); head++ {
		u := q[head]
		for _, d := range p.dependents[u] {
			if !visited[d] {
				visited[d] = true
				q = append(q, d)
			}
		}
	}
	var out []string
	for pos, idx := range p.orderNodes {
		if visited[idx] && !p.isInput[idx] {
			out = append(out, p.Order[pos])
		}
	}
	return out
}

func decodeEvalGraphDecl(t *testing.T, v eval.Value) neutralSpec {
	t.Helper()
	if v.Kind != eval.ValRecord {
		t.Fatalf("expected ValRecord GraphDecl, got %s (%#v)", v.Kind, v)
	}
	nodeVals := fieldByName(v.Fields, "nodes").Elems
	nodes := make([]neutralNode, len(nodeVals))
	for i, nv := range nodeVals {
		portVals := fieldByName(nv.Fields, "inputs").Elems
		ports := make([]neutralPort, len(portVals))
		for j, pv := range portVals {
			ports[j] = neutralPort{
				Name:   fieldByName(pv.Fields, "name").StrVal,
				From:   fieldByName(pv.Fields, "from_node").StrVal,
				Schema: fieldByName(pv.Fields, "schema").StrVal,
			}
		}
		slotVals := fieldByName(nv.Fields, "slots").Elems
		slots := make([]neutralSlot, len(slotVals))
		for j, sv := range slotVals {
			slots[j] = neutralSlot{
				Name:       fieldByName(sv.Fields, "name").StrVal,
				Capability: fieldByName(sv.Fields, "capability").StrVal,
				Purpose:    fieldByName(sv.Fields, "purpose").StrVal,
				Schema:     fieldByName(sv.Fields, "schema").StrVal,
				Ceiling:    fieldByName(sv.Fields, "ceiling").IntVal,
			}
		}
		nodes[i] = neutralNode{
			ID:      fieldByName(nv.Fields, "id").StrVal,
			Kind:    fieldByName(nv.Fields, "kind").StrVal,
			Output:  fieldByName(nv.Fields, "output").StrVal,
			Reducer: fieldByName(nv.Fields, "reducer").StrVal,
			Policy:  fieldByName(nv.Fields, "policy").StrVal,
			Inputs:  ports,
			Slots:   slots,
		}
	}
	return neutralSpec{
		Schema: fieldByName(v.Fields, "schema").StrVal,
		Nodes:  nodes,
	}
}

func decodeEvalReducerOutcome(t *testing.T, v eval.Value) neutralReducerOutcome {
	t.Helper()
	if v.Kind != eval.ValRecord {
		t.Fatalf("expected ValRecord ReducerOutcome, got %s (%#v)", v.Kind, v)
	}
	slotVals := fieldByName(v.Fields, "slots").Elems
	slots := make([]neutralSlotRequest, len(slotVals))
	for i, sv := range slotVals {
		slots[i] = neutralSlotRequest{
			Name:    fieldByName(sv.Fields, "name").StrVal,
			Payload: fieldByName(sv.Fields, "payload").StrVal,
			Cost:    fieldByName(sv.Fields, "cost").IntVal,
		}
	}
	return neutralReducerOutcome{
		Disposition:  fieldByName(v.Fields, "disposition").StrVal,
		Reason:       fieldByName(v.Fields, "reason").StrVal,
		OutputSchema: fieldByName(v.Fields, "output_schema").StrVal,
		Output:       fieldByName(v.Fields, "output").StrVal,
		Slots:        slots,
	}
}

func assertEmittedGoClean(t *testing.T, pkgFile string, code []byte) {
	t.Helper()
	formatted, err := format.Source(code)
	if err != nil || !bytes.Equal(formatted, code) {
		t.Fatalf("%s is not gofmt-clean: %v", pkgFile, err)
	}
	af, err := parser.ParseFile(token.NewFileSet(), pkgFile, code, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse imports of %s: %v", pkgFile, err)
	}
	for _, imp := range af.Imports {
		pkg := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(pkg, ".") || strings.Contains(pkg, "mater") || strings.Contains(pkg, "fari") || strings.Contains(pkg, "nectere") {
			t.Fatalf("%s imports forbidden non-stdlib package %q", pkgFile, pkg)
		}
	}
}

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestMaterF01GraphDeclarationsAndReducersParity(t *testing.T) {
	// 1. Compile, format-check, and admit both valid Fari 5 applications across targets.
	declCR, declDiags := frontend.Compile("mater_graph_declarations.fari", materGraphDeclarationsSource)
	if declDiags.HasErrors() || declCR == nil || declCR.Program == nil {
		t.Fatalf("compile mater_graph_declarations.fari failed: %s", declDiags.Error())
	}
	redCR, redDiags := frontend.Compile("mater_reducers.fari", materReducersSource)
	if redDiags.HasErrors() || redCR == nil || redCR.Program == nil {
		t.Fatalf("compile mater_reducers.fari failed: %s", redDiags.Error())
	}

	for name, src := range map[string][]byte{
		"mater_graph_declarations.fari": materGraphDeclarationsSource,
		"mater_reducers.fari":           materReducersSource,
	} {
		fmt1, d1 := frontend.Format(src)
		if d1.HasErrors() {
			t.Fatalf("Format(%s) failed: %s", name, d1.Error())
		}
		fmt2, d2 := frontend.Format(fmt1)
		if d2.HasErrors() || !bytes.Equal(fmt1, fmt2) {
			t.Fatalf("Format(%s) not idempotent: %s", name, d2.Error())
		}
	}

	for _, prog := range []*ir.Program{declCR.Program, redCR.Program} {
		for _, target := range []caps.TargetKind{caps.TargetGoLib, caps.TargetGoApp, caps.TargetJSESM, caps.TargetPython} {
			rep, admDiags := caps.Admit(prog, target)
			if !rep.Admitted || admDiags.HasErrors() {
				t.Fatalf("caps.Admit(%s, %s) rejected: %s", prog.Module, target, admDiags.Error())
			}
		}
		if _, err := emitjs.EmitDefault(prog); err != nil {
			t.Fatalf("emitjs(%s) failed: %v", prog.Module, err)
		}
		if _, err := emitpy.EmitDefault(prog); err != nil {
			t.Fatalf("emitpy(%s) failed: %v", prog.Module, err)
		}
	}

	// 2. Compile-time language failure: excessive loop bound MUST fail in frontend.Compile / ir.Verify
	// and emitgo.Emit BEFORE any emitted artifact or neutral graph validator can run.
	badCR, badDiags := frontend.Compile("mater_invalid_loop_bound.fari", materInvalidLoopBoundSource)
	if !badDiags.HasErrors() || !badDiags.HasCode(ir.ErrBound) {
		t.Fatalf("expected compile-time %s for mater_invalid_loop_bound.fari, got diags=%v cr=%v", ir.ErrBound, badDiags, badCR)
	}

	// 3. Reproducibility: emit into TWO clean directories and verify byte-for-byte identical output.
	emitPair := func(prog *ir.Program, vr *ir.VerifyResult, pkg string) (*emitgo.Output, *emitgo.Output) {
		t.Helper()
		o1, err := emitgo.Emit(prog, emitgo.Options{Package: pkg, Target: caps.TargetGoLib, Verified: vr})
		if err != nil {
			t.Fatalf("Emit 1 (%s) failed: %v", pkg, err)
		}
		o2, err := emitgo.Emit(prog, emitgo.Options{Package: pkg, Target: caps.TargetGoLib, Verified: vr})
		if err != nil {
			t.Fatalf("Emit 2 (%s) failed: %v", pkg, err)
		}
		assertEmittedGoClean(t, pkg+".go", o1.Code)
		if !bytes.Equal(o1.Code, o2.Code) {
			t.Fatalf("non-deterministic emitgo output for %s", pkg)
		}
		if o1.SourceDigest != o2.SourceDigest || o1.InterfaceDigest != o2.InterfaceDigest || o1.PlanDigest != o2.PlanDigest {
			t.Fatalf("non-deterministic digests for %s", pkg)
		}
		return o1, o2
	}
	declOut1, declOut2 := emitPair(declCR.Program, declCR.Verify, "matergraph")
	redOut1, redOut2 := emitPair(redCR.Program, redCR.Verify, "materreducers")

	// No source file may contain its own computed hash or the peer artifact hash.
	for _, d := range []string{
		declOut1.SourceDigest, declOut1.InterfaceDigest, declOut1.PlanDigest, sha256HexBytes(declOut1.Code),
		redOut1.SourceDigest, redOut1.InterfaceDigest, redOut1.PlanDigest, sha256HexBytes(redOut1.Code),
	} {
		if strings.Contains(string(materGraphDeclarationsSource), d) {
			t.Fatalf("mater_graph_declarations.fari unexpectedly embeds hash %s", d)
		}
		if strings.Contains(string(materReducersSource), d) {
			t.Fatalf("mater_reducers.fari unexpectedly embeds hash %s", d)
		}
	}

	// Mutating a reducer reason code in a disposable copy MUST alter the reducer artifact digests
	// without touching mater_graph_declarations.fari.
	mutRedSrc := bytes.Replace(materReducersSource, []byte(`"required"`), []byte(`"required_mut"`), 1)
	if bytes.Equal(mutRedSrc, materReducersSource) {
		t.Fatal("failed to mutate reducer source for negative digest test")
	}
	mutCR, mutDiags := frontend.Compile("mater_reducers_mut.fari", mutRedSrc)
	if mutDiags.HasErrors() {
		t.Fatalf("mutated reducer compile failed: %s", mutDiags.Error())
	}
	mutOut, err := emitgo.Emit(mutCR.Program, emitgo.Options{Package: "materreducers", Target: caps.TargetGoLib, Verified: mutCR.Verify})
	if err != nil {
		t.Fatalf("mutated reducer emit failed: %v", err)
	}
	if mutOut.PlanDigest == redOut1.PlanDigest || sha256HexBytes(mutOut.Code) == sha256HexBytes(redOut1.Code) {
		t.Fatal("mutated reducer reason code did not change reducer artifact digests")
	}
	if mutOut.InterfaceDigest != redOut1.InterfaceDigest {
		t.Fatalf("reason-only edit changed InterfaceDigest: %s != %s", mutOut.InterfaceDigest, redOut1.InterfaceDigest)
	}

	// 4. Evaluate via interpreter (eval.EvalFunc) and capture expected neutral records + traps.
	evalOpts := &eval.EvalOptions{}
	evalDecl := func(fn string, args ...eval.Value) neutralSpec {
		res, err := eval.EvalFunc(declCR.Program, fn, args, evalOpts)
		if err != nil {
			t.Fatalf("eval %s failed: %v", fn, err)
		}
		return decodeEvalGraphDecl(t, res.Value)
	}
	reducerPin := sha256HexBytes(redOut1.Code)

	evalSpecs := map[string]neutralSpec{
		"golden_one_decision":          evalDecl("golden_one_decision"),
		"golden_one_decision_reversed": evalDecl("golden_one_decision_reversed"),
		"two_review":                   evalDecl("two_review"),
		"two_review_pinned":            evalDecl("two_review_with_pins", eval.StringVal(redOut1.PlanDigest), eval.StringVal(reducerPin)),
		"two_slots_multi_port":         evalDecl("two_slots_multi_port"),
		"invalid_cycle":                evalDecl("invalid_cycle"),
		"invalid_duplicate_slot":       evalDecl("invalid_duplicate_slot"),
		"invalid_incompatible_port":    evalDecl("invalid_incompatible_port"),
	}

	// Check eval trap outcomes.
	if _, err := eval.EvalFunc(declCR.Program, "two_review_with_pins", []eval.Value{eval.StringVal("short"), eval.StringVal(reducerPin)}, evalOpts); err == nil {
		t.Fatal("eval two_review_with_pins expected trap on short pin")
	}
	for _, trapCall := range []struct {
		fn   string
		args []eval.Value
	}{
		{"normalize", []eval.Value{eval.StringVal("")}},
		{"normalize", []eval.Value{eval.StringVal(strings.Repeat("x", 65))}},
		{"check", []eval.Value{eval.StringVal(""), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)}},
		{"checked_cost_add", []eval.Value{eval.Int64Val(math.MaxInt64), eval.Int64Val(1)}},
	} {
		if _, err := eval.EvalFunc(redCR.Program, trapCall.fn, trapCall.args, evalOpts); err == nil {
			t.Fatalf("eval %s expected trap for %+v", trapCall.fn, trapCall.args)
		}
	}

	evalRed := func(fn string, args ...eval.Value) neutralReducerOutcome {
		res, err := eval.EvalFunc(redCR.Program, fn, args, evalOpts)
		if err != nil {
			t.Fatalf("eval %s failed: %v", fn, err)
		}
		return decodeEvalReducerOutcome(t, res.Value)
	}
	evalOutcomes := map[string]neutralReducerOutcome{
		"norm_0":             evalRed("normalize", eval.StringVal("0")),
		"norm_1":             evalRed("normalize", eval.StringVal("1")),
		"norm_bad":           evalRed("normalize", eval.StringVal("2")),
		"check_keep":         evalRed("check", eval.StringVal("0"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
		"check_req":          evalRed("check", eval.StringVal("1"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
		"alpha_req":          evalRed("check_alpha", eval.StringVal("1"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
		"beta_keep":          evalRed("check_beta", eval.StringVal("0"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
		"check_deny":         evalRed("check_alpha", eval.StringVal("1"), eval.BoolVal(true), eval.BoolVal(true), eval.Int64Val(1), eval.Int64Val(1)),
		"check_missing":      evalRed("check_alpha", eval.StringVal("1"), eval.BoolVal(false), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
		"check_cost_over":    evalRed("check_alpha", eval.StringVal("1"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(2), eval.Int64Val(1)),
		"check_cost_nonpos":  evalRed("check_alpha", eval.StringVal("1"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(0), eval.Int64Val(1)),
		"check_invalid_byte": evalRed("check_beta", eval.StringVal("9"), eval.BoolVal(true), eval.BoolVal(false), eval.Int64Val(1), eval.Int64Val(1)),
	}
	addRes, err := eval.EvalFunc(redCR.Program, "checked_cost_add", []eval.Value{eval.Int64Val(1), eval.Int64Val(2)}, evalOpts)
	if err != nil || addRes.Value.IntVal != 3 {
		t.Fatalf("eval checked_cost_add(1,2) = %+v, err=%v", addRes, err)
	}

	// 5. Run generated Go packages offline in TWO separate clean t.TempDir() directories
	// (zero Fari compiler dependency, GOWORK=off GOPROXY=off) and verify byte-for-byte parity.
	type goDriverReport struct {
		Decls        map[string]neutralSpec            `json:"decls"`
		Outcomes     map[string]neutralReducerOutcome  `json:"outcomes"`
		CostAddOK    int64                             `json:"cost_add_ok"`
		Traps        map[string]string                 `json:"traps"`
		GraphSource  string                            `json:"graph_source_digest"`
		GraphPlan    string                            `json:"graph_plan_digest"`
		RedSource    string                            `json:"red_source_digest"`
		RedPlan      string                            `json:"red_plan_digest"`
	}

	driverMain := fmt.Sprintf(`package main

import (
	"encoding/json"
	"math"
	"os"
	"strings"

	mg "example.com/materf01check/matergraph"
	mr "example.com/materf01check/materreducers"
)

type report struct {
	Decls       map[string]mg.GraphDecl      `+"`json:\"decls\"`"+`
	Outcomes    map[string]mr.ReducerOutcome `+"`json:\"outcomes\"`"+`
	CostAddOK   int64                        `+"`json:\"cost_add_ok\"`"+`
	Traps       map[string]string            `+"`json:\"traps\"`"+`
	GraphSource string                       `+"`json:\"graph_source_digest\"`"+`
	GraphPlan   string                       `+"`json:\"graph_plan_digest\"`"+`
	RedSource   string                       `+"`json:\"red_source_digest\"`"+`
	RedPlan     string                       `+"`json:\"red_plan_digest\"`"+`
}

func trapCode(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func main() {
	traps := map[string]string{}
	if _, err := mg.TryTwoReviewWithPins("short", %q); err != nil {
		traps["short_pin"] = trapCode(err)
	}
	if _, err := mr.TryNormalize(""); err != nil {
		traps["norm_empty"] = trapCode(err)
	}
	if _, err := mr.TryNormalize(strings.Repeat("x", 65)); err != nil {
		traps["norm_65"] = trapCode(err)
	}
	if _, err := mr.TryCheck("", true, false, 1, 1); err != nil {
		traps["check_empty"] = trapCode(err)
	}
	if _, err := mr.TryCheckedCostAdd(math.MaxInt64, 1); err != nil {
		traps["add_overflow"] = trapCode(err)
	}
	costOK, err := mr.TryCheckedCostAdd(1, 2)
	if err != nil {
		panic(err)
	}
	rep := report{
		Decls: map[string]mg.GraphDecl{
			"golden_one_decision":          mg.GoldenOneDecision(),
			"golden_one_decision_reversed": mg.GoldenOneDecisionReversed(),
			"two_review":                   mg.TwoReview(),
			"two_review_pinned":            mg.TwoReviewWithPins(mr.FariPlanDigest, %q),
			"two_slots_multi_port":         mg.TwoSlotsMultiPort(),
			"invalid_cycle":                mg.InvalidCycle(),
			"invalid_duplicate_slot":       mg.InvalidDuplicateSlot(),
			"invalid_incompatible_port":    mg.InvalidIncompatiblePort(),
		},
		Outcomes: map[string]mr.ReducerOutcome{
			"norm_0":             mr.Normalize("0"),
			"norm_1":             mr.Normalize("1"),
			"norm_bad":           mr.Normalize("2"),
			"check_keep":         mr.Check("0", true, false, 1, 1),
			"check_req":          mr.Check("1", true, false, 1, 1),
			"alpha_req":          mr.CheckAlpha("1", true, false, 1, 1),
			"beta_keep":          mr.CheckBeta("0", true, false, 1, 1),
			"check_deny":         mr.CheckAlpha("1", true, true, 1, 1),
			"check_missing":      mr.CheckAlpha("1", false, false, 1, 1),
			"check_cost_over":    mr.CheckAlpha("1", true, false, 2, 1),
			"check_cost_nonpos":  mr.CheckAlpha("1", true, false, 0, 1),
			"check_invalid_byte": mr.CheckBeta("9", true, false, 1, 1),
		},
		CostAddOK:   costOK,
		Traps:       traps,
		GraphSource: mg.FariSourceDigest,
		GraphPlan:   mg.FariPlanDigest,
		RedSource:   mr.FariSourceDigest,
		RedPlan:     mr.FariPlanDigest,
	}
	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		panic(err)
	}
}
`, reducerPin, reducerPin)

	runCleanDir := func(graphCode, redCode []byte) ([]byte, goDriverReport) {
		t.Helper()
		dir := t.TempDir()
		writeStandaloneGoMod(t, dir, "example.com/materf01check")
		for sub, files := range map[string]map[string][]byte{
			"matergraph":    {"matergraph.go": graphCode},
			"materreducers": {"materreducers.go": redCode},
			".":             {"main.go": []byte(driverMain)},
		} {
			subDir := filepath.Join(dir, sub)
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				t.Fatal(err)
			}
			for fname, content := range files {
				if err := os.WriteFile(filepath.Join(subDir, fname), content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if out, err := runOfflineGo(dir, "vet", "./..."); err != nil {
			t.Fatalf("offline go vet failed: %v\n%s", err, string(out))
		}
		raw, err := runOfflineGo(dir, "run", ".")
		if err != nil {
			t.Fatalf("offline go run failed: %v\n%s", err, string(raw))
		}
		var rep goDriverReport
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatalf("decode offline report: %v\nraw: %s", err, string(raw))
		}
		return raw, rep
	}

	rawA, repA := runCleanDir(declOut1.Code, redOut1.Code)
	rawB, repB := runCleanDir(declOut2.Code, redOut2.Code)
	if !bytes.Equal(rawA, rawB) || !reflect.DeepEqual(repA, repB) {
		t.Fatalf("clean directory runs differed:\nA=%s\nB=%s", string(rawA), string(rawB))
	}
	t.Logf("decl source=%s iface=%s plan=%s go_sha256=%s profile=(steps=%d,alloc=%d,depth=%d)",
		declOut1.SourceDigest, declOut1.InterfaceDigest, declOut1.PlanDigest, sha256HexBytes(declOut1.Code),
		declCR.Program.Profile.MaxLoopSteps, declCR.Program.Profile.MaxAllocBytes, declCR.Program.Profile.MaxCallDepth)
	t.Logf("red  source=%s iface=%s plan=%s go_sha256=%s profile=(steps=%d,alloc=%d,depth=%d)",
		redOut1.SourceDigest, redOut1.InterfaceDigest, redOut1.PlanDigest, sha256HexBytes(redOut1.Code),
		redCR.Program.Profile.MaxLoopSteps, redCR.Program.Profile.MaxAllocBytes, redCR.Program.Profile.MaxCallDepth)

	// Verify metadata, traps, and reducer parity.
	if repA.GraphSource != declOut1.SourceDigest || repA.GraphPlan != declOut1.PlanDigest ||
		repA.RedSource != redOut1.SourceDigest || repA.RedPlan != redOut1.PlanDigest {
		t.Fatalf("emitted digest constants mismatch: %+v", repA)
	}
	if repA.CostAddOK != 3 {
		t.Fatalf("CostAddOK = %d, want 3", repA.CostAddOK)
	}
	for _, key := range []string{"short_pin", "norm_empty", "norm_65", "check_empty", "add_overflow"} {
		if !strings.HasPrefix(repA.Traps[key], "F5-BOUND:") {
			t.Fatalf("expected F5-BOUND trap for %s, got %q", key, repA.Traps[key])
		}
	}
	if !reflect.DeepEqual(repA.Outcomes, evalOutcomes) {
		t.Fatalf("eval vs go_lib reducer outcomes mismatch:\neval=%+v\ngo=%+v", evalOutcomes, repA.Outcomes)
	}

	// 6. Verify exact declaration field/length/order parity and shared neutral validator outcomes.
	if !reflect.DeepEqual(repA.Decls, evalSpecs) {
		t.Fatalf("eval vs go_lib declaration records mismatch:\neval=%+v\ngo=%+v", evalSpecs, repA.Decls)
	}

	lim := defaultNeutralLimits()
	goldenA, gErr := compileNeutralGraph(repA.Decls["golden_one_decision"], lim)
	if gErr != nil {
		t.Fatalf("golden_one_decision validation failed: %v", gErr)
	}
	if goldenA.Digest != goldenOneDecisionExpectedDigest {
		t.Fatalf("golden_one_decision digest = %s, want %s", goldenA.Digest, goldenOneDecisionExpectedDigest)
	}
	goldenRev, rErr := compileNeutralGraph(repA.Decls["golden_one_decision_reversed"], lim)
	if rErr != nil {
		t.Fatalf("golden_one_decision_reversed validation failed: %v", rErr)
	}
	if !bytes.Equal(goldenRev.Canonical, goldenA.Canonical) || goldenRev.Digest != goldenA.Digest {
		t.Fatalf("reversed node order changed canonical output/digest:\ngot:  %s (%s)\nwant: %s (%s)",
			string(goldenRev.Canonical), goldenRev.Digest, string(goldenA.Canonical), goldenA.Digest)
	}

	twoRev, tErr := compileNeutralGraph(repA.Decls["two_review"], lim)
	if tErr != nil {
		t.Fatalf("two_review validation failed: %v", tErr)
	}
	if len(twoRev.Spec.Nodes) != 8 {
		t.Fatalf("two_review nodes = %d, want 8", len(twoRev.Spec.Nodes))
	}
	portCount, slotCount := 0, 0
	for _, n := range twoRev.Spec.Nodes {
		portCount += len(n.Inputs)
		slotCount += len(n.Slots)
	}
	if portCount != 6 || slotCount != 2 {
		t.Fatalf("two_review ports=%d slots=%d, want 6 and 2", portCount, slotCount)
	}
	wantOrder := []string{"alpha", "alpha_view", "alpha_ready", "alpha_check", "beta", "beta_view", "beta_ready", "beta_check"}
	if !reflect.DeepEqual(twoRev.Order, wantOrder) {
		t.Fatalf("two_review Kahn order = %v, want %v", twoRev.Order, wantOrder)
	}
	if got := twoRev.affected([]string{"alpha"}); !reflect.DeepEqual(got, []string{"alpha_view", "alpha_ready", "alpha_check"}) {
		t.Fatalf("two_review affected(alpha) = %v", got)
	}
	if got := twoRev.affected([]string{"beta"}); !reflect.DeepEqual(got, []string{"beta_view", "beta_ready", "beta_check"}) {
		t.Fatalf("two_review affected(beta) = %v", got)
	}

	twoPinned, pErr := compileNeutralGraph(repA.Decls["two_review_pinned"], lim)
	if pErr != nil {
		t.Fatalf("two_review_pinned validation failed: %v", pErr)
	}
	if twoPinned.Digest == twoRev.Digest {
		t.Fatal("two_review_pinned must have distinct digest from fixture a/b pins")
	}

	twoSlots, sErr := compileNeutralGraph(repA.Decls["two_slots_multi_port"], lim)
	if sErr != nil {
		t.Fatalf("two_slots_multi_port validation failed: %v", sErr)
	}
	revNode := twoSlots.Spec.Nodes[2]
	if revNode.ID != "review" || revNode.Inputs[0].Name != "a_in" || revNode.Inputs[1].Name != "z_in" {
		t.Fatalf("port canonical sorting failed: %+v", revNode.Inputs)
	}
	if revNode.Slots[0].Name != "second_slot" || revNode.Slots[1].Name != "first_slot" {
		t.Fatalf("slot declaration order was not preserved: %+v", revNode.Slots)
	}

	// Semantic graph errors MUST reach the shared neutral validator and fail with exact class/code.
	if _, err := compileNeutralGraph(repA.Decls["invalid_cycle"], lim); err == nil || err.Class != "cycle" || err.Code != "cycle" || err.Node != "loop_a" {
		t.Fatalf("invalid_cycle got %v, want cycle/cycle node=loop_a", err)
	}
	if _, err := compileNeutralGraph(repA.Decls["invalid_duplicate_slot"], lim); err == nil || err.Class != "name" || err.Code != "duplicate_slot" || err.Node != "review_two" {
		t.Fatalf("invalid_duplicate_slot got %v, want name/duplicate_slot node=review_two", err)
	}
	if _, err := compileNeutralGraph(repA.Decls["invalid_incompatible_port"], lim); err == nil || err.Class != "type" || err.Code != "schema_mismatch" || err.Node != "review" || err.Port != "value" {
		t.Fatalf("invalid_incompatible_port got %v, want type/schema_mismatch node=review port=value", err)
	}
}
