package ui

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// GraphNodeInput describes one logical node for deterministic DAG/graph layout.
type GraphNodeInput struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"` // queued, running, provisional, completed, failed, cancelled
	Provisional bool   `json:"provisional,omitempty"`
	Progress    int    `json:"progress,omitempty"`
}

// GraphEdgeInput describes a directed dependency edge From -> To.
type GraphEdgeInput struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

// GraphLayoutOptions controls integer-coordinate layout geometry.
type GraphLayoutOptions struct {
	NodeWidth   int `json:"node_width"`
	NodeHeight  int `json:"node_height"`
	ColGap      int `json:"col_gap"`
	RowGap      int `json:"row_gap"`
	Padding     int `json:"padding"`
	MaxElements int `json:"max_elements"`
	MaxOps      int `json:"max_ops"`
}

// DefaultGraphLayoutOptions returns deterministic default graph geometry.
func DefaultGraphLayoutOptions() GraphLayoutOptions {
	return GraphLayoutOptions{
		NodeWidth:   168,
		NodeHeight:  52,
		ColGap:      64,
		RowGap:      24,
		Padding:     24,
		MaxElements: 2048,
		MaxOps:      4096,
	}
}

// PlacedNode is a laid-out node with exact integer coordinates.
type PlacedNode struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"`
	Provisional bool   `json:"provisional,omitempty"`
	Progress    int    `json:"progress,omitempty"`
	Layer       int    `json:"layer"`
	Row         int    `json:"row"`
	X           int    `json:"x"`
	Y           int    `json:"y"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

// PlacedEdge is a laid-out directed cubic Bezier edge between two placed nodes.
type PlacedEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
	X1    int    `json:"x1"`
	Y1    int    `json:"y1"`
	CX1   int    `json:"cx1"`
	CY1   int    `json:"cy1"`
	CX2   int    `json:"cx2"`
	CY2   int    `json:"cy2"`
	X2    int    `json:"x2"`
	Y2    int    `json:"y2"`
	PathD string `json:"path_d"`
}

// CanvasDrawOp is a deterministic, serializable 2D canvas draw instruction.
type CanvasDrawOp struct {
	Op     string `json:"op"` // clear, rect, line, bezier, text
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	W      int    `json:"w,omitempty"`
	H      int    `json:"h,omitempty"`
	X2     int    `json:"x2,omitempty"`
	Y2     int    `json:"y2,omitempty"`
	CX1    int    `json:"cx1,omitempty"`
	CY1    int    `json:"cy1,omitempty"`
	CX2    int    `json:"cx2,omitempty"`
	CY2    int    `json:"cy2,omitempty"`
	Fill   string `json:"fill,omitempty"`
	Stroke string `json:"stroke,omitempty"`
	Text   string `json:"text,omitempty"`
	Key    string `json:"key,omitempty"`
}

// GraphLayout is the deterministic integer-coordinate graph layout shared across
// Go SSR SVG rendering, Canvas2D draw plans, and the JS interactive runtime.
type GraphLayout struct {
	Width      int            `json:"width"`
	Height     int            `json:"height"`
	ViewBox    string         `json:"view_box"`
	Nodes      []PlacedNode   `json:"nodes"`
	Edges      []PlacedEdge   `json:"edges"`
	CanvasOps  []CanvasDrawOp `json:"canvas_ops"`
	CycleFound bool           `json:"cycle_found,omitempty"`
}

// LayoutGraph computes a deterministic layered DAG layout using pure integer
// arithmetic so Go SSR and JavaScript produce identical coordinates and draw ops.
func LayoutGraph(nodes []GraphNodeInput, edges []GraphEdgeInput, opts GraphLayoutOptions) (*GraphLayout, error) {
	if opts.NodeWidth <= 0 {
		opts.NodeWidth = 168
	}
	if opts.NodeHeight <= 0 {
		opts.NodeHeight = 52
	}
	if opts.ColGap <= 0 {
		opts.ColGap = 64
	}
	if opts.RowGap <= 0 {
		opts.RowGap = 24
	}
	if opts.Padding <= 0 {
		opts.Padding = 24
	}
	if opts.MaxElements <= 0 {
		opts.MaxElements = 2048
	}
	if opts.MaxOps <= 0 {
		opts.MaxOps = 4096
	}
	if len(nodes) > MaxGraphNodes {
		return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "graph node count %d exceeds limit %d", len(nodes), MaxGraphNodes)
	}
	if len(edges) > MaxGraphEdges {
		return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "graph edge count %d exceeds limit %d", len(edges), MaxGraphEdges)
	}

	// Deduplicate and sort nodes deterministically by ID.
	nodeMap := make(map[string]GraphNodeInput, len(nodes))
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.ID == "" || isUnsafeJSKey(n.ID) {
			return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "invalid graph node id %q", n.ID)
		}
		if _, dup := nodeMap[n.ID]; dup {
			return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "duplicate graph node id %q", n.ID)
		}
		nodeMap[n.ID] = n
		ids = append(ids, n.ID)
	}
	sort.Strings(ids)

	// Filter edges to known nodes and sort deterministically by (From, To, Label).
	adj := make(map[string][]string, len(ids))
	inDeg := make(map[string]int, len(ids))
	for _, id := range ids {
		inDeg[id] = 0
	}
	cleanEdges := make([]GraphEdgeInput, 0, len(edges))
	for _, e := range edges {
		if _, ok1 := nodeMap[e.From]; !ok1 {
			continue
		}
		if _, ok2 := nodeMap[e.To]; !ok2 {
			continue
		}
		cleanEdges = append(cleanEdges, e)
	}
	sort.Slice(cleanEdges, func(i, j int) bool {
		if cleanEdges[i].From != cleanEdges[j].From {
			return cleanEdges[i].From < cleanEdges[j].From
		}
		if cleanEdges[i].To != cleanEdges[j].To {
			return cleanEdges[i].To < cleanEdges[j].To
		}
		return cleanEdges[i].Label < cleanEdges[j].Label
	})
	for _, e := range cleanEdges {
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}

	// Kahn's topological sort with deterministic lexicographical ready queue + longest-path layering.
	layer := make(map[string]int, len(ids))
	ready := make([]string, 0, len(ids))
	for _, id := range ids {
		if inDeg[id] == 0 {
			ready = append(ready, id)
		}
	}
	processed := 0
	for len(ready) > 0 {
		// Ready is kept sorted lexicographically for determinism.
		curr := ready[0]
		ready = ready[1:]
		processed++
		for _, nxt := range adj[curr] {
			if layer[curr]+1 > layer[nxt] {
				layer[nxt] = layer[curr] + 1
			}
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				ready = insertSorted(ready, nxt)
			}
		}
	}

	cycleFound := processed < len(ids)
	if cycleFound {
		// Assign deterministic fallback layers to cycle members without infinite loops.
		maxL := 0
		for _, l := range layer {
			if l > maxL {
				maxL = l
			}
		}
		for _, id := range ids {
			if inDeg[id] > 0 {
				layer[id] = maxL + 1
			}
		}
	}

	// Group nodes by layer (already sorted by ID).
	maxLayer := 0
	byLayer := make(map[int][]string)
	for _, id := range ids {
		l := layer[id]
		if l > maxLayer {
			maxLayer = l
		}
		byLayer[l] = append(byLayer[l], id)
	}

	maxRows := 0
	for l := 0; l <= maxLayer; l++ {
		if len(byLayer[l]) > maxRows {
			maxRows = len(byLayer[l])
		}
	}
	if maxRows == 0 {
		maxRows = 1
	}

	numCols := maxLayer + 1
	if len(ids) == 0 {
		numCols = 1
	}
	width := opts.Padding*2 + numCols*opts.NodeWidth + (numCols-1)*opts.ColGap
	height := opts.Padding*2 + maxRows*opts.NodeHeight + (maxRows-1)*opts.RowGap

	placedByID := make(map[string]PlacedNode, len(ids))
	placedNodes := make([]PlacedNode, 0, len(ids))
	for l := 0; l <= maxLayer; l++ {
		col := byLayer[l]
		for rowIdx, id := range col {
			in := nodeMap[id]
			x := opts.Padding + l*(opts.NodeWidth+opts.ColGap)
			y := opts.Padding + rowIdx*(opts.NodeHeight+opts.RowGap)
			pn := PlacedNode{
				ID:          in.ID,
				Label:       in.Label,
				Status:      in.Status,
				Provisional: in.Provisional,
				Progress:    in.Progress,
				Layer:       l,
				Row:         rowIdx,
				X:           x,
				Y:           y,
				Width:       opts.NodeWidth,
				Height:      opts.NodeHeight,
			}
			placedByID[id] = pn
			placedNodes = append(placedNodes, pn)
		}
	}

	placedEdges := make([]PlacedEdge, 0, len(cleanEdges))
	for _, e := range cleanEdges {
		src := placedByID[e.From]
		dst := placedByID[e.To]
		x1 := src.X + src.Width
		y1 := src.Y + src.Height/2
		x2 := dst.X
		y2 := dst.Y + dst.Height/2
		midX := (x1 + x2) / 2
		pe := PlacedEdge{
			From:  e.From,
			To:    e.To,
			Label: e.Label,
			X1:    x1,
			Y1:    y1,
			CX1:   midX,
			CY1:   y1,
			CX2:   midX,
			CY2:   y2,
			X2:    x2,
			Y2:    y2,
			PathD: fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x1, y1, midX, y1, midX, y2, x2, y2),
		}
		placedEdges = append(placedEdges, pe)
	}

	// Build bounded Canvas2D draw op plan matching SVG geometry.
	ops := make([]CanvasDrawOp, 0, 1+len(placedEdges)+len(placedNodes)*2)
	ops = append(ops, CanvasDrawOp{Op: "clear", X: 0, Y: 0, W: width, H: height, Fill: "#0f172a"})
	for _, e := range placedEdges {
		if len(ops) >= opts.MaxOps {
			break
		}
		ops = append(ops, CanvasDrawOp{
			Op:     "bezier",
			X:      e.X1,
			Y:      e.Y1,
			CX1:    e.CX1,
			CY1:    e.CY1,
			CX2:    e.CX2,
			CY2:    e.CY2,
			X2:     e.X2,
			Y2:     e.Y2,
			Stroke: "#64748b",
			Key:    e.From + "->" + e.To,
		})
	}
	for _, n := range placedNodes {
		if len(ops)+2 > opts.MaxOps {
			break
		}
		fill, stroke := graphStatusColors(n.Status, n.Provisional)
		ops = append(ops, CanvasDrawOp{
			Op:     "rect",
			X:      n.X,
			Y:      n.Y,
			W:      n.Width,
			H:      n.Height,
			Fill:   fill,
			Stroke: stroke,
			Key:    n.ID,
		})
		ops = append(ops, CanvasDrawOp{
			Op:   "text",
			X:    n.X + 12,
			Y:    n.Y + 30,
			Fill: "#f8fafc",
			Text: n.Label,
			Key:  n.ID + ":label",
		})
	}

	return &GraphLayout{
		Width:      width,
		Height:     height,
		ViewBox:    fmt.Sprintf("0 0 %d %d", width, height),
		Nodes:      placedNodes,
		Edges:      placedEdges,
		CanvasOps:  ops,
		CycleFound: cycleFound,
	}, nil
}

func graphStatusColors(status string, provisional bool) (fill, stroke string) {
	if provisional {
		return "#3b2f10", "#f59e0b"
	}
	switch status {
	case "completed":
		return "#0f2e24", "#10b981"
	case "running":
		return "#172554", "#3b82f6"
	case "failed":
		return "#3b1116", "#ef4444"
	case "cancelled":
		return "#1e293b", "#94a3b8"
	default:
		return "#1e293b", "#475569"
	}
}

func insertSorted(list []string, item string) []string {
	idx := sort.SearchStrings(list, item)
	list = append(list, "")
	copy(list[idx+1:], list[idx:])
	list[idx] = item
	return list
}
