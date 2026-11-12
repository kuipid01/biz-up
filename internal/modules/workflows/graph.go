package workflows

import (
	"encoding/json"
	"fmt"
)

type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type GraphNode struct {
	ID          string         `json:"id"`
	Type        string         `json:"type"`
	Category    string         `json:"category"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	Config      map[string]any `json:"config,omitempty"`
	Position    *Position      `json:"position,omitempty"`
}

type GraphEdge struct {
	ID           string `json:"id"`
	Source       string `json:"source"`
	Target       string `json:"target"`
	SourceHandle string `json:"source_handle,omitempty"`
	TargetHandle string `json:"target_handle,omitempty"`
	Label        string `json:"label,omitempty"`
}

type Graph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

func (g *Graph) Normalize() {
	if g.Nodes == nil {
		g.Nodes = []GraphNode{}
	}
	if g.Edges == nil {
		g.Edges = []GraphEdge{}
	}
	for i := range g.Nodes {
		if g.Nodes[i].Config == nil {
			g.Nodes[i].Config = map[string]any{}
		}
		if g.Nodes[i].Category == "" {
			g.Nodes[i].Category = categoryForType(g.Nodes[i].Type)
		}
	}
}

func (g Graph) Node(id string) (GraphNode, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return GraphNode{}, false
}

func (g Graph) Outgoing(id string) []GraphEdge {
	out := make([]GraphEdge, 0)
	for _, e := range g.Edges {
		if e.Source == id {
			out = append(out, e)
		}
	}
	return out
}

func ParseGraph(raw []byte) (Graph, error) {
	var g Graph
	if len(raw) == 0 {
		return Graph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}, nil
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		return Graph{}, fmt.Errorf("parse workflow graph: %w", err)
	}
	g.Normalize()
	return g, nil
}

func categoryForType(t string) string {
	switch {
	case len(t) >= 8 && t[:8] == "trigger_":
		return "trigger"
	case len(t) >= 10 && t[:10] == "condition_":
		return "condition"
	case len(t) >= 9 && t[:9] == "delivery_":
		return "delivery"
	case len(t) >= 5 && t[:5] == "flow_":
		return "flow"
	default:
		return "action"
	}
}
