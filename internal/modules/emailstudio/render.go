package emailstudio

import (
	"fmt"
	"html"
	tmpl "html/template"
	"regexp"
	"strings"
)

// RenderResult is the only thing the rest of the system sends: compiled HTML
// plus the facts a merchant needs to trust it (used variables, warnings).
type RenderResult struct {
	HTML     string   `json:"html"`
	Used     []string `json:"variables_used"`
	Warnings []string `json:"warnings"`
}

var variableToken = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// RenderEmail turns blocks into an email-safe HTML document. Every literal is
// escaped before it reaches the document, and every variable action is written
// by this compiler, never by the merchant: html/template then applies
// contextual escaping to the resolved values.
func RenderEmail(emailType string, blocks []Block, data map[string]any, settings Settings) (RenderResult, error) {
	if err := ValidateBlocks(blocks); err != nil {
		return RenderResult{}, err
	}
	allowed := map[string]bool{}
	for _, variable := range VariablesFor(emailType) {
		allowed[variable.Path] = true
	}
	document := documentHTML(blocks, settings, data)
	compiled, used, warnings, err := compileVariables(document, allowed)
	if err != nil {
		return RenderResult{}, err
	}
	template, err := tmpl.New("email").Option("missingkey=zero").Parse(compiled)
	if err != nil {
		return RenderResult{}, fmt.Errorf("compile email: %w", err)
	}
	var out strings.Builder
	if err := template.Execute(&out, data); err != nil {
		return RenderResult{}, fmt.Errorf("render email: %w", err)
	}
	return RenderResult{HTML: out.String(), Used: used, Warnings: warnings}, nil
}

// VariableError lists every variable problem found in one pass, so the import
// screen can show them together instead of one per attempt.
type VariableError struct {
	Problems []string
}

func (e *VariableError) Error() string { return strings.Join(e.Problems, " ") }

// checkVariable returns a merchant-facing problem, or "" when the path is valid
// for this email. A near miss gets a suggestion, because "store.logo" for
// "store.logo_url" is the commonest import mistake.
func checkVariable(path string, allowed map[string]bool) string {
	if !variableToken.MatchString(path) {
		return fmt.Sprintf("%q is not a variable name. Variables look like {{store.name}} or {{order.number}}.", path)
	}
	if allowed[path] {
		return ""
	}
	if VariablePathExists(path) {
		return fmt.Sprintf("%q exists, but this email type cannot use it. Pick the email type that matches this design, or remove it.", path)
	}
	if suggestion := SuggestVariable(path); suggestion != "" && suggestion != path {
		return fmt.Sprintf("%q is not a known variable. Did you mean %q?", path, suggestion)
	}
	return fmt.Sprintf("%q is not a known variable. Use only the variables listed for this email type.", path)
}

// skipEachBlock jumps past an unsupported loop so its {{this.*}} body does not
// report one error per field.
func skipEachBlock(document string, cursor int) (closed bool, next int) {
	index := strings.Index(document[cursor:], "{{/each}}")
	if index < 0 {
		return false, len(document)
	}
	return true, cursor + index + len("{{/each}}")
}

// compileVariables rewrites the merchant-facing token syntax into Go template
// actions. The grammar is closed on purpose: anything other than a registered
// path, an #if block or an {{else}} branch is a compile error, so a template
// can never call a built-in function or reach outside the data it was given.
// Problems are collected rather than returned on sight.
func compileVariables(document string, allowed map[string]bool) (string, []string, []string, error) {
	var out strings.Builder
	// Non-nil slices: the render contract promises arrays, and encoding/json
	// would otherwise send null for a template with no variables or findings.
	used := []string{}
	warnings := []string{}
	problems := []string{}
	seen := map[string]bool{}
	depth := 0
	cursor := 0
	for {
		start := strings.Index(document[cursor:], "{{")
		if start < 0 {
			out.WriteString(document[cursor:])
			break
		}
		start += cursor
		out.WriteString(document[cursor:start])
		end := strings.Index(document[start:], "}}")
		if end < 0 {
			problems = append(problems, fmt.Sprintf("A variable near %q is never closed with }}.", snippet(document[start:])))
			break
		}
		end += start
		token := strings.TrimSpace(document[start+2 : end])
		cursor = end + 2
		switch {
		case token == "/if":
			if depth == 0 {
				problems = append(problems, "{{/if}} has no matching {{#if}}.")
				break
			}
			depth--
			out.WriteString("{{end}}")
		case token == "else":
			if depth == 0 {
				problems = append(problems, "{{else}} must sit inside a {{#if}} block.")
				break
			}
			out.WriteString("{{else}}")
		case strings.HasPrefix(token, "#if "):
			path := strings.TrimSpace(strings.TrimPrefix(token, "#if "))
			if message := checkVariable(path, allowed); message != "" {
				problems = append(problems, message)
			} else {
				if !seen[path] {
					used = append(used, path)
					seen[path] = true
				}
				out.WriteString("{{if ." + path + "}}")
			}
			depth++
		case token == "#each" || strings.HasPrefix(token, "#each "):
			problems = append(problems, "{{#each}} loops are not supported in imported HTML. Use the Order items block in the editor for repeated order lines.")
			closed, next := skipEachBlock(document, cursor)
			if !closed {
				problems = append(problems, "{{#each}} has no matching {{/each}}.")
			}
			cursor = next
		case strings.HasPrefix(token, "#"):
			problems = append(problems, fmt.Sprintf("%q is not supported. Only {{#if variable}}…{{else}}…{{/if}} blocks are available.", token))
		case strings.HasPrefix(token, "/"):
			problems = append(problems, fmt.Sprintf("%q has no matching opening tag.", token))
		case token == "":
			problems = append(problems, "There is an empty {{}} placeholder.")
		default:
			if message := checkVariable(token, allowed); message != "" {
				problems = append(problems, message)
				break
			}
			if !seen[token] {
				used = append(used, token)
				seen[token] = true
				if strings.HasPrefix(token, "shipping.") || token == "order.number" {
					warnings = append(warnings, "This email uses "+token+"; keep a fallback in mind for orders without shipping details.")
				}
			}
			out.WriteString("{{." + token + "}}")
		}
	}
	if depth != 0 {
		problems = append(problems, fmt.Sprintf("%d {{#if}} block(s) are not closed with {{/if}}.", depth))
	}
	if len(problems) > 0 {
		return "", nil, nil, &VariableError{Problems: dedupe(problems)}
	}
	return out.String(), used, dedupe(warnings), nil
}

func snippet(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 24 {
		return value[:24] + "…"
	}
	return value
}

func dedupe(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func documentHTML(blocks []Block, settings Settings, data map[string]any) string {
	brand := settings.PrimaryColor
	if strings.TrimSpace(brand) == "" {
		brand = "#0B7A3B"
	}
	var body strings.Builder
	for _, block := range blocks {
		body.WriteString(renderBlock(block, brand, data))
	}
	from := html.EscapeString(settings.FromName)
	address := html.EscapeString(settings.FooterAddress)
	if strings.TrimSpace(from) == "" {
		from = "{{store.name}}"
	}
	if strings.TrimSpace(address) == "" {
		address = "{{store.address}}"
	}
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light">
<title>{{store.name}}</title>
<style>
  body { margin:0; padding:0; background:#f4f4f2; }
  table { border-collapse:collapse; }
  img { border:0; outline:none; text-decoration:none; }
  @media only screen and (max-width:620px) {
    .container { width:100% !important; }
    .px { padding-left:20px !important; padding-right:20px !important; }
    .stack { display:block !important; width:100% !important; }
  }
</style>
</head>
<body style="margin:0;padding:0;background:#f4f4f2;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f4f4f2;">
<tr><td align="center" style="padding:24px 12px;">
<table role="presentation" class="container" width="600" cellpadding="0" cellspacing="0" style="width:600px;max-width:600px;background:#ffffff;border-radius:12px;overflow:hidden;">
` + body.String() + `
</table>
<table role="presentation" width="600" cellpadding="0" cellspacing="0" style="width:600px;max-width:600px;">
<tr><td style="padding:18px 32px 8px;font-family:Arial,Helvetica,sans-serif;font-size:11px;line-height:1.6;color:#8a8f87;text-align:center;">
` + from + ` &middot; ` + address + `
</td></tr>
<tr><td style="padding:0 32px 24px;font-family:Arial,Helvetica,sans-serif;font-size:11px;line-height:1.6;color:#8a8f87;text-align:center;">
You received this email because you placed an order with {{store.name}}.
</td></tr>
</table>
</td></tr>
</table>
</body>
</html>`
}

func renderBlock(block Block, brand string, data map[string]any) string {
	align := propString(block, "align")
	if align == "" {
		align = "left"
	}
	cell := func(padding, content string) string {
		return `<tr><td class="px" style="padding:` + padding + ` 32px;font-family:Arial,Helvetica,sans-serif;">` + content + `</td></tr>` + "\n"
	}
	switch block.Type {
	case "logo":
		width := propInt(block, "width", 140)
		return cell("28px", `{{#if store.logo_url}}<img src="{{store.logo_url}}" width="`+fmt.Sprint(width)+`" alt="{{store.name}}" style="display:block;border:0;max-width:100%;height:auto;"><br>{{/if}}<span style="font-family:Arial,Helvetica,sans-serif;font-size:15px;font-weight:700;color:#111510;">{{store.name}}</span>`)
	case "heading":
		size := propInt(block, "size", 24)
		return cell("20px", `<h1 style="margin:0;font-family:Arial,Helvetica,sans-serif;font-size:`+fmt.Sprint(size)+`px;line-height:1.3;font-weight:700;color:#111510;text-align:`+align+`;">`+html.EscapeString(propString(block, "text"))+`</h1>`)
	case "text":
		return cell("10px", `<p style="margin:0;font-family:Arial,Helvetica,sans-serif;font-size:14px;line-height:1.7;color:#4a5049;text-align:`+align+`;">`+escapeParagraph(propString(block, "text"))+`</p>`)
	case "image":
		src := html.EscapeString(propString(block, "src"))
		alt := html.EscapeString(propString(block, "alt"))
		return cell("12px", `<img src="`+src+`" alt="`+alt+`" style="display:block;width:100%;max-width:536px;height:auto;border-radius:8px;">`)
	case "button":
		label := html.EscapeString(propString(block, "label"))
		href := html.EscapeString(propString(block, "href"))
		return cell("16px", `<table role="presentation" cellpadding="0" cellspacing="0" style="margin:0 auto;"><tr><td align="center" bgcolor="`+brand+`" style="border-radius:8px;"><a href="`+href+`" style="display:inline-block;padding:13px 26px;font-family:Arial,Helvetica,sans-serif;font-size:14px;font-weight:700;color:#ffffff;text-decoration:none;border-radius:8px;">`+label+`</a></td></tr></table>`)
	case "divider":
		return cell("14px", `<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td style="border-top:1px solid #e6e7e3;font-size:0;line-height:0;">&nbsp;</td></tr></table>`)
	case "spacer":
		height := propInt(block, "height", 24)
		return `<tr><td style="height:` + fmt.Sprint(height) + `px;line-height:` + fmt.Sprint(height) + `px;font-size:0;">&nbsp;</td></tr>` + "\n"
	case "orderItems":
		return cell("8px", orderItemsTable(data, propBool(block, "show_prices")))
	case "orderSummary":
		return cell("8px", orderSummaryTable(data, propBool(block, "show_discount")))
	case "social":
		return cell("12px", socialRow(data))
	case "footer":
		address := propString(block, "address")
		if strings.TrimSpace(address) == "" {
			address = "{{store.address}}"
		}
		return cell("18px", `<p style="margin:0;font-family:Arial,Helvetica,sans-serif;font-size:11px;line-height:1.7;color:#8a8f87;text-align:center;">`+escapeParagraph(address)+`</p>`)
	case "html":
		// Stored HTML is sanitised on save; sanitise once more at render so a
		// legacy row can never inject markup.
		clean := Sanitize(propString(block, "html"))
		return cell("12px", clean.HTML)
	}
	return ""
}

func escapeParagraph(value string) string {
	escaped := html.EscapeString(value)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	return strings.ReplaceAll(escaped, "\n", "<br>")
}

func orderItemsTable(data map[string]any, showPrices bool) string {
	items := listAt(data, "order.items")
	if len(items) == 0 {
		return ""
	}
	var rows strings.Builder
	rows.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="border:1px solid #ecece8;border-radius:8px;">`)
	for _, item := range items {
		name := html.EscapeString(stringAt(item, "name"))
		variant := html.EscapeString(stringAt(item, "variant"))
		quantity := intAt(item, "quantity", 1)
		price := html.EscapeString(stringAt(item, "line_total"))
		rows.WriteString(`<tr><td style="padding:12px 14px;font-family:Arial,Helvetica,sans-serif;font-size:13px;color:#111510;border-bottom:1px solid #f1f1ee;">` + name)
		if variant != "" {
			rows.WriteString(`<br><span style="font-size:11px;color:#8a8f87;">` + variant + `</span>`)
		}
		rows.WriteString(`</td><td align="right" style="padding:12px 14px;font-family:Arial,Helvetica,sans-serif;font-size:13px;color:#4a5049;border-bottom:1px solid #f1f1ee;white-space:nowrap;">`)
		if showPrices && price != "" {
			rows.WriteString(price)
		} else {
			rows.WriteString("&times; " + fmt.Sprint(quantity))
		}
		rows.WriteString(`</td></tr>`)
	}
	rows.WriteString(`</table>`)
	return rows.String()
}

func orderSummaryTable(data map[string]any, showDiscount bool) string {
	total := html.EscapeString(stringAt(data, "order.total"))
	if total == "" {
		return ""
	}
	row := func(label, value string, strong bool) string {
		style := "font-size:13px;color:#4a5049;"
		if strong {
			style = "font-size:15px;font-weight:700;color:#111510;"
		}
		return `<tr><td style="padding:5px 0;font-family:Arial,Helvetica,sans-serif;` + style + `">` + label + `</td><td align="right" style="padding:5px 0;font-family:Arial,Helvetica,sans-serif;` + style + `">` + html.EscapeString(value) + `</td></tr>`
	}
	var rows strings.Builder
	rows.WriteString(row("Subtotal", stringAt(data, "order.subtotal"), false))
	if showDiscount {
		if discount := stringAt(data, "order.discount_total"); discount != "" && discount != "₦0.00" {
			rows.WriteString(row("Discount", "-"+discount, false))
		}
	}
	if fee := stringAt(data, "order.delivery_fee"); fee != "" {
		rows.WriteString(row("Delivery", fee, false))
	}
	rows.WriteString(row("Total", total, true))
	return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0">` + rows.String() + `</table>`
}

func socialRow(data map[string]any) string {
	return `<p style="margin:0;font-family:Arial,Helvetica,sans-serif;font-size:12px;color:#8a8f87;text-align:center;">` +
		`<a href="{{links.store_url}}" style="color:#0B7A3B;text-decoration:none;">Visit {{store.name}}</a>` +
		`</p>`
}

func stringAt(data map[string]any, path string) string {
	value := valueAt(data, path)
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func intAt(data map[string]any, path string, fallback int) int {
	value := valueAt(data, path)
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	}
	return fallback
}

func listAt(data map[string]any, path string) []map[string]any {
	value := valueAt(data, path)
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, entry := range typed {
			if item, ok := entry.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}

func valueAt(data map[string]any, path string) any {
	current := any(data)
	for _, part := range strings.Split(path, ".") {
		asMap, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = asMap[part]
	}
	return current
}
