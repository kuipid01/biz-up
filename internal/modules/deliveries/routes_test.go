package deliveries

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestListRouteAnswersWithoutTrailingSlash(t *testing.T) {
	app := fiber.New()
	group := app.Group("/businesses/:businessID", func(c fiber.Ctx) error { return c.Next() })
	group.Get("/deliveries/", func(c fiber.Ctx) error { return c.SendString("list") })

	response, err := app.Test(httptest.NewRequest("GET", "/businesses/b0c60079-a01e-40f3-9d59-7491199e0e3f/deliveries", nil))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("GET /deliveries returned %d, want 200", response.StatusCode)
	}
}

func TestRegisterRoutesWiresEveryOperation(t *testing.T) {
	app := fiber.New()
	RegisterRoutes(app.Group("/businesses/:businessID"), NewHandler(nil))
	RegisterPublicRoutes(app, NewHandler(nil))

	wanted := map[string]bool{
		"GET /businesses/:businessID/deliveries/overview":                       false,
		"GET /businesses/:businessID/deliveries/riders":                         false,
		"POST /businesses/:businessID/deliveries/riders/:riderID/access-link":   false,
		"DELETE /businesses/:businessID/deliveries/riders/:riderID/access-link": false,
		"POST /businesses/:businessID/deliveries/riders/:riderID/photo":         false,
		"DELETE /businesses/:businessID/deliveries/riders/:riderID":             false,
		"GET /businesses/:businessID/deliveries/candidates":                     false,
		"GET /businesses/:businessID/deliveries/orders/:orderID":                false,
		"POST /businesses/:businessID/deliveries/orders/:orderID/assign":        false,
		"GET /businesses/:businessID/deliveries/":                               false,
		"POST /businesses/:businessID/deliveries/":                              false,
		"GET /businesses/:businessID/deliveries/:deliveryID":                    false,
		"POST /businesses/:businessID/deliveries/:deliveryID/assign":            false,
		"POST /businesses/:businessID/deliveries/:deliveryID/transition":        false,
		"POST /businesses/:businessID/deliveries/:deliveryID/proof":             false,
		"POST /public/rider/session":                                            false,
		"GET /public/rider/session":                                             false,
		"POST /public/rider/logout":                                             false,
		"POST /public/rider/deliveries/:deliveryID/tracking":                    false,
		"POST /public/rider/deliveries/:deliveryID/transition":                  false,
		"POST /public/rider/deliveries/:deliveryID/proof":                       false,
	}
	for _, route := range app.GetRoutes() {
		key := route.Method + " " + route.Path
		if _, ok := wanted[key]; ok {
			wanted[key] = true
		}
	}
	for key, found := range wanted {
		if !found {
			t.Fatalf("route %s was not registered", key)
		}
	}
}
