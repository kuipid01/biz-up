package workflows

import (
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestRiderDeleteRouteIsNotRegistered(t *testing.T) {
	app := fiber.New()
	RegisterRoutes(app.Group("/businesses/:businessID"), NewHandler(nil))

	var deleteRegistered bool
	for _, route := range app.GetRoutes() {
		if route.Method+" "+route.Path == "DELETE /businesses/:businessID/automations/riders/:riderID" {
			deleteRegistered = true
		}
	}
	if deleteRegistered {
		t.Fatal("DELETE /automations/riders/:riderID must not be registered; use DELETE /deliveries/riders/:riderID")
	}
}
