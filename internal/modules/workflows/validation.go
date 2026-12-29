package workflows

import (
	"fmt"
	"net/mail"
	"net/url"
	"strings"
)

type Resolution struct {
	Type     string `json:"type"`
	Resource string `json:"resource,omitempty"`
	Message  string `json:"message"`
}

type ValidationIssue struct {
	Code       string     `json:"code"`
	NodeID     string     `json:"node_id,omitempty"`
	Field      string     `json:"field,omitempty"`
	Severity   string     `json:"severity"`
	Message    string     `json:"message"`
	Resolution Resolution `json:"resolution"`
}

type ValidationResult struct {
	Valid    bool              `json:"valid"`
	Errors   []ValidationIssue `json:"errors"`
	Warnings []ValidationIssue `json:"warnings"`
}

// DependencyContext tells validation what the business has actually configured.
type DependencyContext struct {
	HasActiveRider       bool
	ConnectedProvider    bool
	ConnectedChannels    map[string]bool
	HasMerchantRecipient bool
}

func issue(code, nodeID, field, severity, message string, res Resolution) ValidationIssue {
	return ValidationIssue{
		Code: code, NodeID: nodeID, Field: field, Severity: severity,
		Message: message, Resolution: res,
	}
}

// ValidateGraph performs server-side structural, configuration and dependency
// validation. Positions are irrelevant: order comes from edges.
func ValidateGraph(g Graph, deps DependencyContext) ValidationResult {
	res := ValidationResult{Errors: []ValidationIssue{}, Warnings: []ValidationIssue{}}
	g.Normalize()

	if len(g.Nodes) == 0 {
		res.Errors = append(res.Errors, issue("EMPTY_GRAPH", "", "", "error",
			"This workflow has no nodes.", Resolution{Type: "add_node", Message: "Add a trigger node to start."}))
		return res
	}

	byID := map[string]GraphNode{}
	for _, n := range g.Nodes {
		if n.ID == "" {
			res.Errors = append(res.Errors, issue("MISSING_NODE_ID", "", "", "error",
				"A node is missing its id.", Resolution{Type: "fix_node", Message: "Re-add the node."}))
			continue
		}
		if _, dup := byID[n.ID]; dup {
			res.Errors = append(res.Errors, issue("DUPLICATE_NODE_ID", n.ID, "", "error",
				"Two nodes share the same id.", Resolution{Type: "fix_node", Message: "Re-create one of the nodes."}))
			continue
		}
		byID[n.ID] = n
	}

	triggers := 0
	for _, n := range g.Nodes {
		spec, ok := SpecFor(n.Type)
		if !ok {
			res.Errors = append(res.Errors, issue("UNSUPPORTED_NODE_TYPE", n.ID, "type", "error",
				fmt.Sprintf("Node type %q is not supported by the engine.", n.Type),
				Resolution{Type: "replace_node", Message: "Choose a supported node from the catalogue."}))
			continue
		}
		if spec.Category == "trigger" {
			triggers++
		}
		validateNodeConfig(n, spec, &res)
		validateNodeDependencies(n, spec, deps, &res)
	}

	if triggers == 0 {
		res.Errors = append(res.Errors, issue("MISSING_TRIGGER", "", "", "error",
			"Every workflow needs a trigger.",
			Resolution{Type: "add_node", Resource: "trigger", Message: "Add a trigger node so the workflow knows when to run."}))
	}
	if triggers > 1 {
		res.Warnings = append(res.Warnings, issue("MULTIPLE_TRIGGERS", "", "", "warning",
			"This workflow has more than one trigger; each will start its own path.", Resolution{Type: "none", Message: "Keep one trigger unless intentional."}))
	}

	seenEdges := map[string]bool{}
	adjacency := map[string][]string{}
	for _, e := range g.Edges {
		if e.ID == "" {
			res.Errors = append(res.Errors, issue("MISSING_EDGE_ID", "", "", "error",
				"A connection is missing its id.", Resolution{Type: "fix_edge", Message: "Re-draw the connection."}))
		}
		key := e.Source + "->" + e.Target + ":" + e.SourceHandle
		if seenEdges[key] {
			res.Errors = append(res.Errors, issue("DUPLICATE_EDGE", e.Source, "", "error",
				"Duplicate connection between the same nodes.", Resolution{Type: "remove_edge", Message: "Remove the duplicate connection."}))
		}
		seenEdges[key] = true
		if e.Source == e.Target {
			res.Errors = append(res.Errors, issue("SELF_CONNECTION", e.Source, "", "error",
				"A node cannot connect to itself.", Resolution{Type: "remove_edge", Message: "Connect it to a different node."}))
		}
		_, srcOK := byID[e.Source]
		_, dstOK := byID[e.Target]
		if !srcOK || !dstOK {
			res.Errors = append(res.Errors, issue("DANGLING_EDGE", e.Source, "", "error",
				"A connection references a node that no longer exists.", Resolution{Type: "remove_edge", Message: "Delete the orphaned connection."}))
			continue
		}
		adjacency[e.Source] = append(adjacency[e.Source], e.Target)
	}

	for _, n := range g.Nodes {
		spec, ok := SpecFor(n.Type)
		if !ok || len(spec.Branches) == 0 {
			continue
		}
		handles := map[string]bool{}
		for _, e := range g.Outgoing(n.ID) {
			if e.SourceHandle != "" {
				handles[e.SourceHandle] = true
			}
		}
		if len(handles) == 0 {
			res.Errors = append(res.Errors, issue("INVALID_BRANCH", n.ID, "", "error",
				fmt.Sprintf("%s needs a Yes and No connection.", n.Label),
				Resolution{Type: "connect_branch", Message: "Connect both outcomes to continue."}))
			continue
		}
		for _, b := range spec.Branches {
			if !handles[b] {
				res.Warnings = append(res.Warnings, issue("MISSING_BRANCH", n.ID, b, "warning",
					fmt.Sprintf("The %q branch has no destination and will end here.", b),
					Resolution{Type: "connect_branch", Message: "Add a node for this outcome or accept the early end."}))
			}
		}
	}

	if cycle := findCycle(g, byID, adjacency); cycle != "" {
		res.Errors = append(res.Errors, issue("UNSUPPORTED_CYCLE", cycle, "", "error",
			"This workflow loops back on itself, which is not supported.",
			Resolution{Type: "remove_edge", Message: "Remove the connection that creates the loop."}))
	}

	reachable := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		if reachable[id] {
			return
		}
		reachable[id] = true
		for _, next := range adjacency[id] {
			walk(next)
		}
	}
	for _, n := range g.Nodes {
		if spec, ok := SpecFor(n.Type); ok && spec.Category == "trigger" {
			walk(n.ID)
		}
	}
	for _, n := range g.Nodes {
		if _, ok := SpecFor(n.Type); !ok {
			continue
		}
		if triggers > 0 && !reachable[n.ID] {
			res.Errors = append(res.Errors, issue("UNREACHABLE_NODE", n.ID, "", "error",
				fmt.Sprintf("%q is not connected to a trigger.", n.Label),
				Resolution{Type: "connect_node", Message: "Connect it to the workflow or remove it."}))
		}
	}

	res.Valid = len(res.Errors) == 0
	return res
}

func validateNodeConfig(n GraphNode, spec NodeSpec, res *ValidationResult) {
	for _, key := range spec.RequiredConfig {
		if _, ok := n.Config[key]; ok {
			continue
		}
		res.Errors = append(res.Errors, issue("MISSING_NODE_CONFIG", n.ID, key, "error",
			fmt.Sprintf("%s needs %q to be configured.", n.Label, key),
			Resolution{Type: "configure_node", Message: "Open the node and complete its settings."}))
	}

	// An email step must carry an address: publishing a workflow whose email
	// node is addressed to a phone number would only fail at delivery time.
	if strings.EqualFold(stringValue(n.Config["channel"]), "email") || spec.RequiresChannel == "email" {
		raw, _ := n.Config["recipient"].(string)
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			if _, err := mail.ParseAddress(trimmed); err != nil {
				res.Errors = append(res.Errors, issue("INVALID_RECIPIENT", n.ID, "recipient", "error",
					fmt.Sprintf("%s sends email, but %q is not an email address.", n.Label, trimmed),
					Resolution{Type: "configure_node", Message: "Enter an email address for this step."}))
			}
		}
	}

	switch n.Type {
	case "condition_order_amount":
		if _, ok := toFloat(n.Config["value"]); !ok {
			res.Errors = append(res.Errors, issue("INVALID_NODE_CONFIG", n.ID, "value", "error",
				"Order amount must be a number.", Resolution{Type: "configure_node", Message: "Enter a numeric amount."}))
		}
	case "action_apply_discount":
		if p, ok := toFloat(n.Config["percent"]); !ok || p < 0 || p > 100 {
			res.Errors = append(res.Errors, issue("INVALID_NODE_CONFIG", n.ID, "percent", "error",
				"Discount must be between 0 and 100.", Resolution{Type: "configure_node", Message: "Enter a valid percentage."}))
		}
	case "action_webhook":
		raw, _ := n.Config["url"].(string)
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			res.Errors = append(res.Errors, issue("INVALID_NODE_CONFIG", n.ID, "url", "error",
				"Webhook URL must be a valid http(s) URL.", Resolution{Type: "configure_node", Message: "Enter a full URL."}))
		}
	case "flow_wait":
		if mins, ok := toFloat(n.Config["minutes"]); !ok || mins < 0 {
			res.Errors = append(res.Errors, issue("INVALID_NODE_CONFIG", n.ID, "minutes", "error",
				"Wait duration must be zero or more minutes.", Resolution{Type: "configure_node", Message: "Enter a valid duration."}))
		}
		for _, key := range []string{"hours","days","duration"} {
			if raw, exists := n.Config[key]; exists {
				if value, ok := toFloat(raw); !ok || value < 0 {
					res.Errors = append(res.Errors, issue("INVALID_NODE_CONFIG", n.ID, key, "error",
						fmt.Sprintf("Wait %s must be zero or more.", key), Resolution{Type:"configure_node", Message:"Enter a valid duration."}))
				}
			}
		}
	}
}

func validateNodeDependencies(n GraphNode, spec NodeSpec, deps DependencyContext, res *ValidationResult) {
	if spec.RequiresRider && !deps.HasActiveRider {
		res.Errors = append(res.Errors, issue("MISSING_RIDER_RESOURCE", n.ID, "rider_resource_id", "error",
			"No delivery rider is configured for this workflow.",
			Resolution{Type: "create_resource", Resource: "rider", Message: "Add a delivery rider in Resources, then validate again."}))
	}
	if spec.RequiresProvider && !deps.ConnectedProvider && !deps.HasActiveRider {
		res.Errors = append(res.Errors, issue("MISSING_PROVIDER_CONNECTION", n.ID, "provider", "error",
			"No connected delivery provider or active rider is available.",
			Resolution{Type: "connect_integration", Resource: "provider", Message: "Connect a delivery provider or add your own rider."}))
	}
	if spec.RequiresChannel != "" && deps.ConnectedChannels != nil && !deps.ConnectedChannels[spec.RequiresChannel] {
		res.Warnings = append(res.Warnings, issue("MISSING_NOTIFICATION_CHANNEL", n.ID, "channel", "warning",
			fmt.Sprintf("The %s channel is not connected; notifications will be recorded as requested.", spec.RequiresChannel),
			Resolution{Type: "connect_integration", Resource: spec.RequiresChannel, Message: "Connect the channel in settings to deliver messages."}))
	}
	if spec.RequiresChannel == "email" {
		if _, ok := n.Config["recipient"]; !ok {
			res.Warnings = append(res.Warnings, issue("MISSING_RECIPIENT", n.ID, "recipient", "warning",
				"This email step has no explicit recipient and will fall back to the customer.",
				Resolution{Type: "configure_node", Message: "Set a recipient in the node settings."}))
		}
	}
}

func findCycle(g Graph, byID map[string]GraphNode, adj map[string][]string) string {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := map[string]int{}
	var cycleAt string
	var dfs func(string) bool
	dfs = func(id string) bool {
		color[id] = grey
		for _, next := range adj[id] {
			switch color[next] {
			case grey:
				cycleAt = next
				return true
			case white:
				if dfs(next) {
					return true
				}
			}
		}
		color[id] = black
		return false
	}
	for id := range byID {
		if color[id] == white && dfs(id) {
			return cycleAt
		}
	}
	return ""
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case jsonNumber:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// jsonNumber mirrors encoding/json.Number without importing JSON into callers.
type jsonNumber interface{ Float64() (float64, error) }
