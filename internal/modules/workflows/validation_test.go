package workflows

import "testing"

func graphFixture() Graph {
	return Graph{
		Nodes: []GraphNode{
			{ID: "t1", Type: "trigger_order_placed", Category: "trigger", Label: "Order placed"},
			{ID: "c1", Type: "condition_payment_status", Category: "condition", Label: "Payment status", Config: map[string]any{"field": "payment_status", "value": "paid"}},
			{ID: "d1", Type: "delivery_assign_rider", Category: "delivery", Label: "Assign rider"},
			{ID: "n1", Type: "action_notify_merchant", Category: "action", Label: "Notify merchant", Config: map[string]any{"channel": "whatsapp"}},
			{ID: "n2", Type: "action_notify_customer", Category: "action", Label: "Notify customer", Config: map[string]any{"channel": "whatsapp"}},
		},
		Edges: []GraphEdge{
			{ID: "e1", Source: "t1", Target: "c1"},
			{ID: "e2", Source: "c1", Target: "d1", SourceHandle: "yes", Label: "Yes"},
			{ID: "e3", Source: "c1", Target: "n2", SourceHandle: "no", Label: "No"},
			{ID: "e4", Source: "d1", Target: "n1"},
		},
	}
}

func TestValidateGraphValid(t *testing.T) {
	res := ValidateGraph(graphFixture(), DependencyContext{HasActiveRider: true})
	if !res.Valid {
		t.Fatalf("expected valid, got errors: %+v", res.Errors)
	}
}

func TestValidateGraphMissingTrigger(t *testing.T) {
	g := graphFixture()
	g.Nodes = g.Nodes[1:]
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if res.Valid {
		t.Fatal("expected invalid")
	}
	if !hasCode(res.Errors, "MISSING_TRIGGER") {
		t.Fatalf("expected MISSING_TRIGGER, got %+v", res.Errors)
	}
}

func TestValidateGraphUnsupportedNode(t *testing.T) {
	g := graphFixture()
	g.Nodes[2].Type = "delivery_teleport"
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "UNSUPPORTED_NODE_TYPE") {
		t.Fatalf("expected UNSUPPORTED_NODE_TYPE, got %+v", res.Errors)
	}
	if res.Errors[0].NodeID == "" {
		t.Fatal("issue must include the node id so the frontend can highlight it")
	}
}

func TestValidateGraphMissingRider(t *testing.T) {
	res := ValidateGraph(graphFixture(), DependencyContext{HasActiveRider: false})
	if res.Valid {
		t.Fatal("expected invalid")
	}
	issue, ok := findCode(res.Errors, "MISSING_RIDER_RESOURCE")
	if !ok {
		t.Fatalf("expected MISSING_RIDER_RESOURCE, got %+v", res.Errors)
	}
	if issue.NodeID != "d1" {
		t.Fatalf("expected rider node d1, got %q", issue.NodeID)
	}
	if issue.Resolution.Resource != "rider" {
		t.Fatalf("expected rider resolution, got %+v", issue.Resolution)
	}
}

func TestValidateGraphMissingConfig(t *testing.T) {
	g := graphFixture()
	g.Nodes[3].Config = map[string]any{}
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	// notify_merchant has no required config, so add one that does.
	g.Nodes[3] = GraphNode{ID: "n1", Type: "action_add_tag", Category: "action", Label: "Tag", Config: map[string]any{}}
	res = ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "MISSING_NODE_CONFIG") {
		t.Fatalf("expected MISSING_NODE_CONFIG, got %+v", res.Errors)
	}
}

func TestValidateGraphDanglingEdge(t *testing.T) {
	g := graphFixture()
	g.Edges = append(g.Edges, GraphEdge{ID: "e9", Source: "t1", Target: "ghost"})
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "DANGLING_EDGE") {
		t.Fatalf("expected DANGLING_EDGE, got %+v", res.Errors)
	}
}

func TestValidateGraphRejectsCycle(t *testing.T) {
	g := graphFixture()
	g.Edges = append(g.Edges, GraphEdge{ID: "e5", Source: "n1", Target: "c1"})
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "UNSUPPORTED_CYCLE") {
		t.Fatalf("expected UNSUPPORTED_CYCLE, got %+v", res.Errors)
	}
}

func TestValidateGraphUnreachable(t *testing.T) {
	g := graphFixture()
	g.Nodes = append(g.Nodes, GraphNode{ID: "orphan", Type: "action_add_tag", Category: "action", Label: "Orphan", Config: map[string]any{"tag": "vip"}})
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "UNREACHABLE_NODE") {
		t.Fatalf("expected UNREACHABLE_NODE, got %+v", res.Errors)
	}
}

func TestValidateGraphMissingBranchIsReported(t *testing.T) {
	g := graphFixture()
	g.Edges = g.Edges[:2] // drop the No branch
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Warnings, "MISSING_BRANCH") {
		t.Fatalf("expected MISSING_BRANCH warning, got %+v", res.Warnings)
	}
	if !hasCode(res.Errors, "UNREACHABLE_NODE") {
		t.Fatalf("expected orphaned No-branch node to be unreachable, got %+v", res.Errors)
	}
}

func TestValidateGraphConditionWithoutBranches(t *testing.T) {
	g := graphFixture()
	// Keep the condition but remove every outgoing branch.
	g.Edges = []GraphEdge{{ID: "e1", Source: "t1", Target: "c1"}}
	res := ValidateGraph(g, DependencyContext{HasActiveRider: true})
	if !hasCode(res.Errors, "INVALID_BRANCH") {
		t.Fatalf("expected INVALID_BRANCH, got %+v", res.Errors)
	}
}

func hasCode(list []ValidationIssue, code string) bool {
	_, ok := findCode(list, code)
	return ok
}

func findCode(list []ValidationIssue, code string) (ValidationIssue, bool) {
	for _, i := range list {
		if i.Code == code {
			return i, true
		}
	}
	return ValidationIssue{}, false
}
