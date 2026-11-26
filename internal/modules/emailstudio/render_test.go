package emailstudio

import (
	"strings"
	"testing"
)

func TestRenderDefaultOrderTemplateResolvesEveryVariable(t *testing.T) {
	blocks := DefaultBlocks("order_confirmation")
	data := SampleData("order_confirmation")

	result, err := RenderEmail("order_confirmation", blocks, data, Settings{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(result.HTML, "BU-1042") {
		t.Fatalf("expected the order number in the rendered email")
	}
	if strings.Contains(result.HTML, "{{") {
		t.Fatalf("unresolved template syntax remained: %s", firstToken(result.HTML))
	}
	if !strings.Contains(result.HTML, "Silk Aso-Oke Set") {
		t.Fatalf("expected order items to render")
	}
	if len(result.Used) == 0 {
		t.Fatalf("expected the used variable list to be reported")
	}
}

func TestRenderEscapesCustomerSuppliedValues(t *testing.T) {
	blocks := []Block{{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}"}}}
	data := SampleData("welcome")
	data["customer"].(map[string]any)["first_name"] = `<script>alert(1)</script>`

	result, err := RenderEmail("welcome", blocks, data, Settings{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(result.HTML, "<script>") {
		t.Fatalf("script markup was not escaped: %s", result.HTML)
	}
	if !strings.Contains(result.HTML, "&lt;script&gt;") {
		t.Fatalf("expected escaped output, got: %s", result.HTML)
	}
}

func TestRenderRejectsUnknownVariable(t *testing.T) {
	blocks := []Block{{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.middle_name}}"}}}
	if _, err := RenderEmail("welcome", blocks, SampleData("welcome"), Settings{}); err == nil {
		t.Fatalf("expected an unknown variable to fail compilation")
	}
}

func TestRenderRejectsLoops(t *testing.T) {
	blocks := []Block{{ID: "body", Type: "text", Props: map[string]any{
		"text": "{{#each order.items}}{{name}}{{/each}}",
	}}}
	if _, err := RenderEmail("order_confirmation", blocks, SampleData("order_confirmation"), Settings{}); err == nil {
		t.Fatalf("expected loops to be rejected in favour of the order items section")
	}
}

func TestRenderConditionalHidesEmptyTracking(t *testing.T) {
	blocks := []Block{{ID: "body", Type: "text", Props: map[string]any{
		"text": "{{#if shipping.tracking_number}}Track: {{shipping.tracking_number}}{{/if}}",
	}}}
	data := SampleData("order_shipped")
	data["shipping"].(map[string]any)["tracking_number"] = ""
	hidden, err := RenderEmail("order_shipped", blocks, data, Settings{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(hidden.HTML, "Track:") {
		t.Fatalf("conditional section rendered without a value: %s", hidden.HTML)
	}
	data["shipping"].(map[string]any)["tracking_number"] = "GIG-1"
	shown, err := RenderEmail("order_shipped", blocks, data, Settings{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(shown.HTML, "Track: GIG-1") {
		t.Fatalf("conditional section did not render with a value")
	}
}

func TestRenderRejectsUnclosedConditional(t *testing.T) {
	blocks := []Block{{ID: "body", Type: "text", Props: map[string]any{"text": "{{#if order.number}}oops"}}}
	if _, err := RenderEmail("order_confirmation", blocks, SampleData("order_confirmation"), Settings{}); err == nil {
		t.Fatalf("expected an unclosed conditional to fail")
	}
}

func TestVariablesAreScopedToEmailType(t *testing.T) {
	for _, variable := range VariablesFor("welcome") {
		if strings.HasPrefix(variable.Path, "order.") {
			t.Fatalf("welcome emails must not offer order variables, found %s", variable.Path)
		}
	}
	found := false
	for _, variable := range VariablesFor("order_confirmation") {
		if variable.Path == "order.number" {
			found = true
		}
	}
	if !found {
		t.Fatalf("order emails must offer the order number")
	}
}

func TestSanitizeRemovesActiveContent(t *testing.T) {
	raw := `<!doctype html><html><head><meta charset="utf-8"></head><body>
		<script>alert(1)</script>
		<div onclick="steal()">Hi</div>
		<a href="javascript:evil()">click</a>
		<form action="/x"><input name="y"></form>
		<table><tr><td style="color: red; position: fixed;">Cell</td></tr></table>
	</body></html>`

	result := Sanitize(raw)
	if len(result.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	for _, forbidden := range []string{"<script", "onclick", "javascript:", "<form", "<input"} {
		if strings.Contains(strings.ToLower(result.HTML), forbidden) {
			t.Fatalf("sanitised output still contains %q: %s", forbidden, result.HTML)
		}
	}
	if !strings.Contains(result.HTML, "Cell") {
		t.Fatalf("sanitising removed legitimate content")
	}
	if strings.Contains(result.Summary, "unchanged") {
		t.Fatalf("expected the removal summary to report changes, got %q", result.Summary)
	}
}

func TestSanitizeKeepsCleanEmailUnchanged(t *testing.T) {
	raw := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><table><tr><td>Hello</td></tr></table></body></html>`
	result := Sanitize(raw)
	if len(result.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if !strings.Contains(result.Summary, "unchanged") {
		t.Fatalf("expected a clean document to report no changes, got %q", result.Summary)
	}
}

func TestBlocksAreValidated(t *testing.T) {
	if err := ValidateBlocks([]Block{{ID: "a", Type: "nope"}}); err == nil {
		t.Fatalf("expected an unknown block type to fail")
	}
	if err := ValidateBlocks([]Block{{ID: "a", Type: "button", Props: map[string]any{"label": "Go"}}}); err == nil {
		t.Fatalf("expected a button without a link to fail")
	}
}

func firstToken(document string) string {
	index := strings.Index(document, "{{")
	if index < 0 {
		return ""
	}
	end := index + 40
	if end > len(document) {
		end = len(document)
	}
	return document[index:end]
}
