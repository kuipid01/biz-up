package emailstudio

import (
	"context"
	"strings"
	"testing"
)

func TestSanitizeKeepsLinkAndImageVariables(t *testing.T) {
	raw := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head>` +
		`<body><a href="{{links.order_url}}"><img src="{{store.logo_url}}" alt="Logo"></a></body></html>`

	result := Sanitize(raw)
	if len(result.Errors) > 0 {
		t.Fatalf("a URL variable must be allowed in href/src, got: %v", result.Errors)
	}
	if !strings.Contains(result.HTML, `src="{{store.logo_url}}"`) {
		t.Fatalf("image variable was dropped: %s", result.HTML)
	}
	if !strings.Contains(result.HTML, `href="{{links.order_url}}"`) {
		t.Fatalf("link variable was dropped: %s", result.HTML)
	}
}

func TestSanitizeExplainsVariableThatIsNotAURL(t *testing.T) {
	result := Sanitize(`<img src="{{store.name}}" alt="Logo">`)
	if len(result.Errors) == 0 {
		t.Fatal("expected a blocking error for a text variable used as a URL")
	}
	message := result.Errors[0].Message
	if !strings.Contains(message, "not a web address") || !strings.Contains(message, "store.logo_url") {
		t.Fatalf("error does not say what to use instead: %q", message)
	}
}

func TestValidateHTMLScopesVariablesToEmailType(t *testing.T) {
	service := &Service{}
	raw := `<!doctype html><html><body><p>{{order.number}}</p></body></html>`

	campaign := service.ValidateHTML(context.Background(), raw, "campaign")
	if len(campaign.Errors) == 0 {
		t.Fatal("campaign emails have no order variables; expected a blocking error")
	}
	if !strings.Contains(campaign.Errors[0].Message, "email type") {
		t.Fatalf("error should explain the type mismatch, got %q", campaign.Errors[0].Message)
	}

	order := service.ValidateHTML(context.Background(), raw, "order_confirmation")
	if len(order.Errors) > 0 {
		t.Fatalf("order confirmation emails allow order.number, got: %v", order.Errors)
	}
}

func TestValidateHTMLReportsEveryProblemInOnePass(t *testing.T) {
	raw := `<!doctype html><html><body>` +
		`<p>{{store.logo}}</p><p>{{order.date}}</p><p>{{current_year}}</p>` +
		`</body></html>`

	result := (&Service{}).ValidateHTML(context.Background(), raw, "order_confirmation")
	if len(result.Errors) != 3 {
		t.Fatalf("expected one error per bad variable, got %d: %v", len(result.Errors), result.Errors)
	}
	joined := ""
	for _, issue := range result.Errors {
		joined += issue.Message + " "
	}
	if !strings.Contains(joined, `Did you mean "store.logo_url"`) {
		t.Fatalf("expected a suggestion for store.logo, got %q", joined)
	}
}

func TestValidateHTMLAcceptsElseBranch(t *testing.T) {
	// customer.first_name appears only in the else branch, so finding it proves
	// the branch rendered (the footer always renders store.name).
	raw := `<!doctype html><html><body>` +
		`{{#if store.logo_url}}<img src="{{store.logo_url}}" alt="Logo">{{else}}{{customer.first_name}}{{/if}}` +
		`</body></html>`

	result := (&Service{}).ValidateHTML(context.Background(), raw, "campaign")
	if len(result.Errors) > 0 {
		t.Fatalf("the else branch must compile, got: %v", result.Errors)
	}

	rendered, err := RenderEmail("campaign", []Block{{
		ID: "imported", Type: "html", Props: map[string]any{"html": result.HTML},
	}}, SampleData("campaign"), Settings{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(rendered.HTML, "Chidinma") {
		t.Fatalf("expected the else branch to render the customer name: %s", rendered.HTML)
	}
	if strings.Contains(rendered.HTML, "{{else}}") || strings.Contains(rendered.HTML, "{{#if") {
		t.Fatalf("template syntax leaked into the rendered email: %s", rendered.HTML)
	}
}

func TestValidateHTMLReportsLoopAsOneClearError(t *testing.T) {
	raw := `<!doctype html><html><body>` +
		`{{#each order.items}}{{this.name}}{{this.image}}{{/each}}` +
		`</body></html>`

	result := (&Service{}).ValidateHTML(context.Background(), raw, "order_confirmation")
	if len(result.Errors) != 1 {
		t.Fatalf("a loop should be one error, not one per field: %v", result.Errors)
	}
	if !strings.Contains(result.Errors[0].Message, "Order items block") {
		t.Fatalf("error should point at the Order items block, got %q", result.Errors[0].Message)
	}
}
