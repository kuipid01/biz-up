package workflows

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func TestCatalogueEndpointExposesPaletteMetadata(t *testing.T) {
	app := fiber.New()
	handler := NewHandler(&Service{})
	app.Get("/catalogue",
		func(c fiber.Ctx) error {
			c.Locals("business_id", uuid.New())
			return c.Next()
		},
		handler.Catalogue,
	)

	response, err := app.Test(httptest.NewRequest("GET", "/catalogue", nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != 200 {
		t.Fatalf("expected 200, got %d: %s", response.StatusCode, raw)
	}

	var body struct {
		Nodes []NodeSpec `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Nodes) == 0 {
		t.Fatal("expected a non-empty node catalogue")
	}

	var hasTrigger, hasRecommendation bool
	for _, node := range body.Nodes {
		if node.Type == "trigger_order_placed" && node.Category == "trigger" {
			hasTrigger = true
		}
		if node.Type == "delivery_assign_rider" && len(node.RecommendedAfter) > 0 {
			hasRecommendation = true
		}
		// Every required key must be editable in the panel generated from this
		// catalogue, otherwise validation would demand an invisible field.
		for _, key := range node.RequiredConfig {
			found := false
			for _, field := range node.ConfigSchema {
				if field.Key == key {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s requires %q but has no config field", node.Type, key)
			}
		}
	}
	if !hasTrigger {
		t.Error("expected the order placed trigger in the catalogue")
	}
	if !hasRecommendation {
		t.Error("expected rider recommendations in the catalogue")
	}
}

func TestCatalogueSchemasMatchEngineKeys(t *testing.T) {
	flowWait, ok := SpecFor("flow_wait")
	if !ok {
		t.Fatal("expected flow_wait")
	}
	waitKeys := map[string]bool{}
	for _, field := range flowWait.ConfigSchema {
		waitKeys[field.Key] = true
	}
	for _, key := range []string{"minutes", "hours", "days"} {
		if !waitKeys[key] {
			t.Errorf("flow_wait is missing the %q field", key)
		}
	}
	amount, ok := SpecFor("condition_order_amount")
	if !ok {
		t.Fatal("expected condition_order_amount")
	}
	keys := map[string]bool{}
	for _, field := range amount.ConfigSchema {
		keys[field.Key] = true
	}
	for _, key := range []string{"field", "operator", "value"} {
		if !keys[key] {
			t.Errorf("condition_order_amount is missing the %q field", key)
		}
	}
}
