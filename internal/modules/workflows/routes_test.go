package workflows

import (
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestRiderDeleteRouteIsNotRegistered(t *testing.T) {
	app := fiber.New()
	RegisterRoutes(app.Group("/businesses/:businessID"), NewHandler(nil))

	var listRegistered, updateRegistered, deleteRegistered bool
	for _, route := range app.GetRoutes() {
		switch route.Method + " " + route.Path {
		case "GET /businesses/:businessID/automations/riders":
			listRegistered = true
		case "PATCH /businesses/:businessID/automations/riders/:riderID":
			updateRegistered = true
		case "DELETE /businesses/:businessID/automations/riders/:riderID":
			deleteRegistered = true
		}
	}

	if !listRegistered || !updateRegistered {
		t.Fatalf("expected rider list/update routes, got list=%v update=%v", listRegistered, updateRegistered)
	}
	if deleteRegistered {
		t.Fatal("DELETE /automations/riders/:riderID must not be registered; use DELETE /deliveries/riders/:riderID")
	}
}
