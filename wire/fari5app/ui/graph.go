package ui

import (
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/ui/internal/uiw5"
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
	d, err := uiw5.TryDefaultGraphLayoutOpts()
	if err != nil {
		return GraphLayoutOptions{NodeWidth: 168, NodeHeight: 52, ColGap: 64, RowGap: 24, Padding: 24, MaxElements: 2048, MaxOps: 4096}
	}
	return GraphLayoutOptions{
		NodeWidth:   int(d.NodeWidth),
		NodeHeight:  int(d.NodeHeight),
		ColGap:      int(d.ColGap),
		RowGap:      int(d.RowGap),
		Padding:     int(d.Padding),
		MaxElements: int(d.MaxElements),
		MaxOps:      int(d.MaxOps),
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
	normOpts, err := uiw5.TryNormalizeGraphLayoutOpts(uiw5.GraphLayoutOpts{
		NodeWidth:   int64(opts.NodeWidth),
		NodeHeight:  int64(opts.NodeHeight),
		ColGap:      int64(opts.ColGap),
		RowGap:      int64(opts.RowGap),
		Padding:     int64(opts.Padding),
		MaxElements: int64(opts.MaxElements),
		MaxOps:      int64(opts.MaxOps),
	})
	if err != nil {
		return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "graph layout options invalid: %v", err)
	}
	opts = GraphLayoutOptions{
		NodeWidth:   int(normOpts.NodeWidth),
		NodeHeight:  int(normOpts.NodeHeight),
		ColGap:      int(normOpts.ColGap),
		RowGap:      int(normOpts.RowGap),
		Padding:     int(normOpts.Padding),
		MaxElements: int(normOpts.MaxElements),
		MaxOps:      int(normOpts.MaxOps),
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

	idxByID := make(map[string]uint32, len(ids))
	for i, id := range ids {
		idxByID[id] = uint32(i)
	}

	// Filter edges to known nodes and sort deterministically by (From, To, Label).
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

	edgePairs := make([]uiw5.GraphEdgeIdx, len(cleanEdges))
	for i, e := range cleanEdges {
		edgePairs[i] = uiw5.GraphEdgeIdx{FromIdx: idxByID[e.From], ToIdx: idxByID[e.To]}
	}

	core, err := uiw5.TryLayoutGraphCore(uint32(len(ids)), edgePairs, normOpts)
	if err != nil || !core.Ok {
		return nil, ir.NewDiag(ir.ErrBound, ir.Span{}, "graph layout core failed (err=%v)", err)
	}

	width := int(core.Width)
	height := int(core.Height)
	placedNodes := make([]PlacedNode, len(core.Nodes))
	for i, pn := range core.Nodes {
		in := nodeMap[ids[pn.NodeIdx]]
		placedNodes[i] = PlacedNode{
			ID:          in.ID,
			Label:       in.Label,
			Status:      in.Status,
			Provisional: in.Provisional,
			Progress:    in.Progress,
			Layer:       int(pn.Layer),
			Row:         int(pn.Row),
			X:           int(pn.X),
			Y:           int(pn.Y),
			Width:       int(pn.Width),
			Height:      int(pn.Height),
		}
	}

	placedEdges := make([]PlacedEdge, len(core.Edges))
	for i, pe := range core.Edges {
		e := cleanEdges[i]
		x1, y1 := int(pe.X1), int(pe.Y1)
		cx1, cy1 := int(pe.Cx1), int(pe.Cy1)
		cx2, cy2 := int(pe.Cx2), int(pe.Cy2)
		x2, y2 := int(pe.X2), int(pe.Y2)
		placedEdges[i] = PlacedEdge{
			From:  e.From,
			To:    e.To,
			Label: e.Label,
			X1:    x1,
			Y1:    y1,
			CX1:   cx1,
			CY1:   cy1,
			CX2:   cx2,
			CY2:   cy2,
			X2:    x2,
			Y2:    y2,
			PathD: fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x1, y1, cx1, cy1, cx2, cy2, x2, y2),
		}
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
		CycleFound: core.CycleFound,
	}, nil
}

func graphStatusColors(status string, provisional bool) (fill, stroke string) {
	if len(status) <= 32 && utf8.ValidString(status) {
		c, err := uiw5.TryGraphStatusColors(status, provisional)
		if err == nil {
			return c.Fill, c.Stroke
		}
	}
	if provisional {
		return "#3b2f10", "#f59e0b"
	}
	return "#1e293b", "#475569"
}
