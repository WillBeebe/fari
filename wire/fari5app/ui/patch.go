package ui

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/uiw5"
)

// PatchOpKind enumerates incremental keyed DOM mutation operations.
type PatchOpKind string

const (
	PatchReplace    PatchOpKind = "replace"
	PatchSetText    PatchOpKind = "set_text"
	PatchSetAttr    PatchOpKind = "set_attr"
	PatchRemoveAttr PatchOpKind = "remove_attr"
	PatchSetClasses PatchOpKind = "set_classes"
	PatchInsert     PatchOpKind = "insert"
	PatchRemove     PatchOpKind = "remove"
	PatchMove       PatchOpKind = "move"
	PatchSetFocus   PatchOpKind = "set_focus"
)

// PatchOp represents one deterministic, minimal DOM patch step.
type PatchOp struct {
	Kind      PatchOpKind `json:"kind"`
	Path      []int       `json:"path"`
	Key       string      `json:"key,omitempty"`
	BeforeKey string      `json:"before_key,omitempty"`
	Index     int         `json:"index,omitempty"`
	FromIndex int         `json:"from_index,omitempty"`
	AttrName  string      `json:"attr_name,omitempty"`
	Value     string      `json:"value,omitempty"`
	Classes   []string    `json:"classes,omitempty"`
	Node      *ViewNode   `json:"node,omitempty"`
}

// PatchPlan is a deterministic incremental DOM patch plan produced by keyed diffing.
type PatchPlan struct {
	Ops            []PatchOp `json:"ops"`
	Inserts        int       `json:"inserts"`
	Removes        int       `json:"removes"`
	Moves          int       `json:"moves"`
	Updates        int       `json:"updates"`
	PreservedFocus bool      `json:"preserved_focus"`
	ActiveFocusKey string    `json:"active_focus_key,omitempty"`
}

// ComputeLIS computes the Longest Increasing Subsequence indices of seq
// (ignoring negative entries) in O(N log N) time, matching the JS runtime's
// computeLIS implementation identically for minimal keyed DOM moves.
func ComputeLIS(seq []int) []int {
	n := len(seq)
	if n == 0 {
		return nil
	}
	if n <= 512 {
		in64 := make([]int64, n)
		for i, v := range seq {
			in64[i] = int64(v)
		}
		res, err := uiw5.TryComputeLis(in64)
		if err == nil && res.Ok {
			out := make([]int, len(res.Indices))
			for i, idx := range res.Indices {
				out[i] = int(idx)
			}
			return out
		}
	}
	return computeLISFallback(seq)
}

func computeLISFallback(seq []int) []int {
	n := len(seq)
	tails := make([]int, 0, n)
	tailIndices := make([]int, 0, n)
	prev := make([]int, n)
	for i := range prev {
		prev[i] = -1
	}
	for i, v := range seq {
		if v < 0 {
			continue
		}
		lo, hi := 0, len(tails)
		for lo < hi {
			mid := (lo + hi) >> 1
			if tails[mid] < v {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo > 0 {
			prev[i] = tailIndices[lo-1]
		}
		if lo == len(tails) {
			tails = append(tails, v)
			tailIndices = append(tailIndices, i)
		} else {
			tails[lo] = v
			tailIndices[lo] = i
		}
	}
	out := make([]int, len(tailIndices))
	k := -1
	if len(tailIndices) > 0 {
		k = tailIndices[len(tailIndices)-1]
	}
	for j := len(out) - 1; j >= 0; j-- {
		out[j] = k
		k = prev[k]
	}
	return out
}

// DiffViewTrees computes a minimal keyed PatchPlan transforming oldTree into newTree.
// When activeFocusKey is present in both trees, its DOM node identity is preserved
// across reorders/updates rather than destroyed and recreated.
func DiffViewTrees(oldTree, newTree *ViewNode, activeFocusKey string) (*PatchPlan, error) {
	plan := &PatchPlan{ActiveFocusKey: activeFocusKey}
	if oldTree == nil && newTree == nil {
		return plan, nil
	}
	if oldTree == nil || newTree == nil {
		plan.Ops = append(plan.Ops, PatchOp{Kind: PatchReplace, Path: []int{}, Node: newTree.Clone()})
		plan.Updates++
		return plan, nil
	}
	if err := diffNode(oldTree, newTree, nil, plan, activeFocusKey); err != nil {
		return nil, err
	}
	if activeFocusKey != "" && containsKey(oldTree, activeFocusKey) && containsKey(newTree, activeFocusKey) {
		plan.PreservedFocus = true
	}
	return plan, nil
}

func diffNode(oldN, newN *ViewNode, path []int, plan *PatchPlan, focusKey string) error {
	if oldN.Kind != newN.Kind || oldN.Tag != newN.Tag || oldN.Key != newN.Key {
		plan.Ops = append(plan.Ops, PatchOp{Kind: PatchReplace, Path: clonePath(path), Key: newN.Key, Node: newN.Clone()})
		plan.Updates++
		return nil
	}
	if oldN.Kind == "text" {
		if oldN.Text != newN.Text {
			plan.Ops = append(plan.Ops, PatchOp{Kind: PatchSetText, Path: clonePath(path), Value: newN.Text})
			plan.Updates++
		}
		return nil
	}

	// Structured rich widgets (table, dialog, form, virtual_list, svg, canvas):
	// diff via replacement when widget metadata changed, OR keyed children reconciliation.
	if oldN.Kind == "table" || oldN.Kind == "dialog" || oldN.Kind == "form" || oldN.Kind == "virtual_list" || oldN.Kind == "svg" || oldN.Kind == "canvas" {
		if !richMetaEqual(oldN, newN) {
			plan.Ops = append(plan.Ops, PatchOp{Kind: PatchReplace, Path: clonePath(path), Key: newN.Key, Node: newN.Clone()})
			plan.Updates++
			return nil
		}
	}

	// Diff classes.
	if !stringSliceEqual(oldN.Classes, newN.Classes) {
		plan.Ops = append(plan.Ops, PatchOp{Kind: PatchSetClasses, Path: clonePath(path), Classes: append([]string(nil), newN.Classes...)})
		plan.Updates++
	}

	// Diff attributes in deterministic sorted order.
	diffAttrMap(oldN.Attrs, newN.Attrs, path, plan)
	diffAttrMap(oldN.AriaAttrs, newN.AriaAttrs, path, plan)

	// Diff children: use LIS keyed reconciliation when children carry keys.
	if hasKeyedChildren(oldN.Children) || hasKeyedChildren(newN.Children) {
		return diffKeyedChildren(oldN.Children, newN.Children, path, plan, focusKey)
	}
	return diffPositionalChildren(oldN.Children, newN.Children, path, plan, focusKey)
}

func diffAttrMap(oldM, newM map[string]string, path []int, plan *PatchPlan) {
	keys := make([]string, 0, len(oldM)+len(newM))
	seen := make(map[string]bool, len(oldM)+len(newM))
	for k := range oldM {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for k := range newM {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		ov, hadOld := oldM[k]
		nv, hasNew := newM[k]
		if !hasNew {
			plan.Ops = append(plan.Ops, PatchOp{Kind: PatchRemoveAttr, Path: clonePath(path), AttrName: k})
			plan.Updates++
		} else if !hadOld || ov != nv {
			plan.Ops = append(plan.Ops, PatchOp{Kind: PatchSetAttr, Path: clonePath(path), AttrName: k, Value: nv})
			plan.Updates++
		}
	}
}

func diffPositionalChildren(oldCh, newCh []*ViewNode, path []int, plan *PatchPlan, focusKey string) error {
	common := min(len(oldCh), len(newCh))
	for i := 0; i < common; i++ {
		if err := diffNode(oldCh[i], newCh[i], appendPath(path, i), plan, focusKey); err != nil {
			return err
		}
	}
	for i := len(oldCh) - 1; i >= common; i-- {
		plan.Ops = append(plan.Ops, PatchOp{Kind: PatchRemove, Path: clonePath(path), Index: i, Key: oldCh[i].Key})
		plan.Removes++
	}
	for i := common; i < len(newCh); i++ {
		plan.Ops = append(plan.Ops, PatchOp{Kind: PatchInsert, Path: clonePath(path), Index: i, Key: newCh[i].Key, Node: newCh[i].Clone()})
		plan.Inserts++
	}
	return nil
}

func diffKeyedChildren(oldCh, newCh []*ViewNode, path []int, plan *PatchPlan, focusKey string) error {
	oldIndex := make(map[string]int, len(oldCh))
	for i, c := range oldCh {
		if c.Key == "" || isUnsafeJSKey(c.Key) {
			return ir.NewDiag(ir.ErrBound, ir.Span{}, "keyed child at index %d has invalid key %q", i, c.Key)
		}
		if _, dup := oldIndex[c.Key]; dup {
			return ir.NewDiag(ir.ErrBound, ir.Span{}, "duplicate old keyed child key %q", c.Key)
		}
		oldIndex[c.Key] = i
	}
	newSet := make(map[string]bool, len(newCh))
	for i, c := range newCh {
		if c.Key == "" || isUnsafeJSKey(c.Key) {
			return ir.NewDiag(ir.ErrBound, ir.Span{}, "new keyed child at index %d has invalid key %q", i, c.Key)
		}
		if newSet[c.Key] {
			return ir.NewDiag(ir.ErrBound, ir.Span{}, "duplicate new keyed child key %q", c.Key)
		}
		newSet[c.Key] = true
	}

	// 1. Remove departed keys (in reverse index order for deterministic application).
	for i := len(oldCh) - 1; i >= 0; i-- {
		k := oldCh[i].Key
		if !newSet[k] {
			plan.Ops = append(plan.Ops, PatchOp{Kind: PatchRemove, Path: clonePath(path), Index: i, Key: k})
			plan.Removes++
		}
	}

	// 2. Build mapping sequence for surviving keys and compute LIS.
	seq := make([]int, len(newCh))
	for i, c := range newCh {
		if oi, ok := oldIndex[c.Key]; ok {
			seq[i] = oi
		} else {
			seq[i] = -1
		}
	}
	lis := ComputeLIS(seq)
	inLIS := make(map[int]bool, len(lis))
	for _, idx := range lis {
		inLIS[idx] = true
	}

	// 3. Emit inserts and non-LIS moves in reverse order anchored by BeforeKey
	// (matching LIS insertBefore semantics so every child lands in exact target order).
	nextKey := ""
	for i := len(newCh) - 1; i >= 0; i-- {
		c := newCh[i]
		if seq[i] == -1 {
			plan.Ops = append(plan.Ops, PatchOp{
				Kind:      PatchInsert,
				Path:      clonePath(path),
				Index:     i,
				Key:       c.Key,
				BeforeKey: nextKey,
				Node:      c.Clone(),
			})
			plan.Inserts++
		} else if !inLIS[i] {
			plan.Ops = append(plan.Ops, PatchOp{
				Kind:      PatchMove,
				Path:      clonePath(path),
				Key:       c.Key,
				BeforeKey: nextKey,
				FromIndex: seq[i],
				Index:     i,
			})
			plan.Moves++
			if focusKey != "" && c.Key == focusKey {
				plan.Ops = append(plan.Ops, PatchOp{
					Kind: PatchSetFocus,
					Path: appendPath(path, i),
					Key:  c.Key,
				})
			}
		}
		nextKey = c.Key
	}

	// 4. Now that all structural removes/inserts/moves are complete, every surviving
	// child sits at its exact final index i; recursively diff in place.
	for i, c := range newCh {
		if seq[i] != -1 {
			if err := diffNode(oldCh[seq[i]], c, appendPath(path, i), plan, focusKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// ApplyPatchPlan applies plan to a clone of root and returns the resulting ViewNode tree.
func ApplyPatchPlan(root *ViewNode, plan *PatchPlan) (*ViewNode, error) {
	if plan == nil || len(plan.Ops) == 0 {
		return root.Clone(), nil
	}
	tree := root.Clone()
	for _, op := range plan.Ops {
		switch op.Kind {
		case PatchReplace:
			if len(op.Path) == 0 {
				tree = op.Node.Clone()
				continue
			}
			parent, idx, err := resolveParent(tree, op.Path)
			if err != nil {
				return nil, err
			}
			parent.Children[idx] = op.Node.Clone()

		case PatchSetText:
			target, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			target.Text = op.Value

		case PatchSetClasses:
			target, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			target.Classes = append([]string(nil), op.Classes...)

		case PatchSetAttr:
			target, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			if len(op.AttrName) >= 5 && op.AttrName[:5] == "aria-" || op.AttrName == "role" {
				if target.AriaAttrs == nil {
					target.AriaAttrs = make(map[string]string)
				}
				target.AriaAttrs[op.AttrName] = op.Value
			} else {
				if target.Attrs == nil {
					target.Attrs = make(map[string]string)
				}
				target.Attrs[op.AttrName] = op.Value
			}

		case PatchRemoveAttr:
			target, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			delete(target.Attrs, op.AttrName)
			delete(target.AriaAttrs, op.AttrName)

		case PatchRemove:
			parent, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			rmIdx := op.Index
			if op.Key != "" {
				for i, c := range parent.Children {
					if c.Key == op.Key {
						rmIdx = i
						break
					}
				}
			}
			if rmIdx < 0 || rmIdx >= len(parent.Children) {
				return nil, fmt.Errorf("patch remove index %d out of bounds (len=%d)", rmIdx, len(parent.Children))
			}
			parent.Children = append(parent.Children[:rmIdx], parent.Children[rmIdx+1:]...)

		case PatchInsert:
			parent, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			idx := op.Index
			if op.Key != "" {
				if op.BeforeKey == "" {
					idx = len(parent.Children)
				} else {
					idx = len(parent.Children)
					for i, c := range parent.Children {
						if c.Key == op.BeforeKey {
							idx = i
							break
						}
					}
				}
			}
			if idx < 0 {
				idx = 0
			}
			if idx > len(parent.Children) {
				idx = len(parent.Children)
			}
			parent.Children = append(parent.Children, nil)
			copy(parent.Children[idx+1:], parent.Children[idx:])
			parent.Children[idx] = op.Node.Clone()

		case PatchMove:
			parent, err := resolveNode(tree, op.Path)
			if err != nil {
				return nil, err
			}
			curIdx := -1
			for i, c := range parent.Children {
				if c.Key == op.Key {
					curIdx = i
					break
				}
			}
			if curIdx < 0 {
				return nil, fmt.Errorf("patch move key %q not found", op.Key)
			}
			moved := parent.Children[curIdx]
			parent.Children = append(parent.Children[:curIdx], parent.Children[curIdx+1:]...)
			dst := op.Index
			if op.BeforeKey == "" {
				dst = len(parent.Children)
			} else {
				dst = len(parent.Children)
				for i, c := range parent.Children {
					if c.Key == op.BeforeKey {
						dst = i
						break
					}
				}
			}
			if dst < 0 {
				dst = 0
			}
			if dst > len(parent.Children) {
				dst = len(parent.Children)
			}
			parent.Children = append(parent.Children, nil)
			copy(parent.Children[dst+1:], parent.Children[dst:])
			parent.Children[dst] = moved

		case PatchSetFocus:
			// Focus restoration is a runtime DOM focus directive (no structural tree change).
		}
	}
	return tree, nil
}

func resolveNode(root *ViewNode, path []int) (*ViewNode, error) {
	curr := root
	for _, idx := range path {
		if curr == nil || idx < 0 || idx >= len(curr.Children) {
			return nil, fmt.Errorf("invalid patch path %v", path)
		}
		curr = curr.Children[idx]
	}
	if curr == nil {
		return nil, fmt.Errorf("nil node at patch path %v", path)
	}
	return curr, nil
}

func resolveParent(root *ViewNode, path []int) (*ViewNode, int, error) {
	if len(path) == 0 {
		return nil, -1, fmt.Errorf("empty patch path has no parent")
	}
	parent, err := resolveNode(root, path[:len(path)-1])
	if err != nil {
		return nil, -1, err
	}
	idx := path[len(path)-1]
	if idx < 0 || idx >= len(parent.Children) {
		return nil, -1, fmt.Errorf("child index %d out of bounds", idx)
	}
	return parent, idx, nil
}

func hasKeyedChildren(ch []*ViewNode) bool {
	if len(ch) == 0 {
		return false
	}
	for _, c := range ch {
		if c.Key != "" {
			return true
		}
	}
	return false
}

func containsKey(n *ViewNode, key string) bool {
	if n == nil || key == "" {
		return false
	}
	if n.Key == key {
		return true
	}
	if n.Table != nil {
		for _, r := range n.Table.Rows {
			if r.Key == key {
				return true
			}
		}
	}
	if n.VirtualList != nil {
		for _, it := range n.VirtualList.Items {
			if containsKey(it, key) {
				return true
			}
		}
	}
	for _, c := range n.Children {
		if containsKey(c, key) {
			return true
		}
	}
	return false
}

func richMetaEqual(a, b *ViewNode) bool {
	// Compare structured widget payloads deterministically.
	switch a.Kind {
	case "table":
		if (a.Table == nil) != (b.Table == nil) {
			return false
		}
		if a.Table == nil {
			return true
		}
		if a.Table.Caption != b.Table.Caption || a.Table.MaxRows != b.Table.MaxRows || a.Table.Truncated != b.Table.Truncated ||
			len(a.Table.Rows) != len(b.Table.Rows) || len(a.Table.Columns) != len(b.Table.Columns) {
			return false
		}
		for i := range a.Table.Columns {
			if a.Table.Columns[i] != b.Table.Columns[i] {
				return false
			}
		}
		for i := range a.Table.Rows {
			if a.Table.Rows[i].Key != b.Table.Rows[i].Key || len(a.Table.Rows[i].Cells) != len(b.Table.Rows[i].Cells) {
				return false
			}
			for j := range a.Table.Rows[i].Cells {
				if a.Table.Rows[i].Cells[j] != b.Table.Rows[i].Cells[j] {
					return false
				}
			}
		}
		return true
	case "dialog":
		return (a.Dialog == nil && b.Dialog == nil) || (a.Dialog != nil && b.Dialog != nil && *a.Dialog == *b.Dialog)
	case "form":
		if (a.Form == nil) != (b.Form == nil) {
			return false
		}
		if a.Form == nil {
			return true
		}
		if a.Form.OnSubmitEvent != b.Form.OnSubmitEvent || a.Form.SubmitLabel != b.Form.SubmitLabel ||
			a.Form.Valid != b.Form.Valid || len(a.Form.Fields) != len(b.Form.Fields) {
			return false
		}
		for i := range a.Form.Fields {
			if a.Form.Fields[i] != b.Form.Fields[i] {
				return false
			}
		}
		return true
	case "virtual_list":
		if (a.VirtualList == nil) != (b.VirtualList == nil) {
			return false
		}
		if a.VirtualList == nil {
			return true
		}
		if a.VirtualList.Window != b.VirtualList.Window || len(a.VirtualList.Items) != len(b.VirtualList.Items) {
			return false
		}
		for i := range a.VirtualList.Items {
			if !viewNodeEqual(a.VirtualList.Items[i], b.VirtualList.Items[i]) {
				return false
			}
		}
		return true
	case "svg":
		if (a.SVG == nil) != (b.SVG == nil) {
			return false
		}
		if a.SVG == nil {
			return true
		}
		if a.SVG.Width != b.SVG.Width || a.SVG.Height != b.SVG.Height ||
			a.SVG.ViewBox != b.SVG.ViewBox || a.SVG.MaxElements != b.SVG.MaxElements {
			return false
		}
		return graphLayoutEqual(a.SVG.Graph, b.SVG.Graph)
	case "canvas":
		if (a.Canvas == nil) != (b.Canvas == nil) {
			return false
		}
		if a.Canvas == nil {
			return true
		}
		if a.Canvas.Width != b.Canvas.Width || a.Canvas.Height != b.Canvas.Height ||
			a.Canvas.MaxOps != b.Canvas.MaxOps || len(a.Canvas.Ops) != len(b.Canvas.Ops) {
			return false
		}
		for i := range a.Canvas.Ops {
			if a.Canvas.Ops[i] != b.Canvas.Ops[i] {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func graphLayoutEqual(a, b *GraphLayout) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	if a.Width != b.Width || a.Height != b.Height || a.ViewBox != b.ViewBox || a.CycleFound != b.CycleFound ||
		len(a.Nodes) != len(b.Nodes) || len(a.Edges) != len(b.Edges) || len(a.CanvasOps) != len(b.CanvasOps) {
		return false
	}
	for i := range a.Nodes {
		if a.Nodes[i] != b.Nodes[i] {
			return false
		}
	}
	for i := range a.Edges {
		if a.Edges[i] != b.Edges[i] {
			return false
		}
	}
	for i := range a.CanvasOps {
		if a.CanvasOps[i] != b.CanvasOps[i] {
			return false
		}
	}
	return true
}

func viewNodeEqual(a, b *ViewNode) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Key != b.Key || a.Text != b.Text {
		return false
	}
	if !stringSliceEqual(a.Classes, b.Classes) || !stringMapEqual(a.Attrs, b.Attrs) ||
		!stringMapEqual(a.AriaAttrs, b.AriaAttrs) || !stringMapEqual(a.Events, b.Events) {
		return false
	}
	if !richMetaEqual(a, b) {
		return false
	}
	if len(a.Children) != len(b.Children) {
		return false
	}
	for i := range a.Children {
		if !viewNodeEqual(a.Children[i], b.Children[i]) {
			return false
		}
	}
	return true
}

func stringMapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		if bv, ok := b[k]; !ok || av != bv {
			return false
		}
	}
	return true
}

func stringSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func clonePath(p []int) []int {
	if len(p) == 0 {
		return []int{}
	}
	cp := make([]int, len(p))
	copy(cp, p)
	return cp
}

func appendPath(p []int, idx int) []int {
	cp := make([]int, len(p)+1)
	copy(cp, p)
	cp[len(p)] = idx
	return cp
}
