package emailstudio

import (
	"fmt"
	"html"
	tmpl "html/template"
	"regexp"
	"strings"

	platformmail "github.com/kuipid01/bizup/internal/platform/email"
)

// RenderResult is the only thing the rest of the system sends: compiled HTML
// plus the facts a merchant needs to trust it (used variables, warnings).
type RenderResult struct {
	HTML     string   `json:"html"`
	Text     string   `json:"text"`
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
	document := documentHTMLFor(emailType, blocks, settings, data)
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
	return RenderResult{
		HTML:     out.String(),
		Text:     plainTextFor(emailType, blocks, data, settings),
		Used:     used,
		Warnings: warnings,
	}, nil
}

// plainTextFor builds the plain-text version from the same blocks and data
// as the HTML version, so links keep their full addresses. Literal blocks
// are read directly; variable tokens are resolved with the same rules as
// the subject line.
func plainTextFor(emailType string, blocks []Block, data map[string]any, settings Settings) string {
	var lines []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			lines = append(lines, value)
		}
	}
	for _, block := range blocks {
		switch block.Type {
		case "heading", "text", "footer":
			value := propString(block, "text")
			if block.Type == "footer" {
				value = propString(block, "address")
			}
			add(resolveText(value, data))
		case "button":
			label := resolveText(propString(block, "label"), data)
			href := resolveText(propString(block, "href"), data)
			if label != "" && platformmail.IsSafeURL(href) {
				lines = append(lines, label+": "+href)
			}
		case "orderItems":
			for _, item := range listAt(data, "order.items") {
				line := stringAt(item, "name")
				if variant := stringAt(item, "variant"); variant != "" {
					line += " (" + variant + ")"
				}
				if total := stringAt(item, "line_total"); total != "" && propBool(block, "show_prices") {
					line += " - " + total
				}
				add(line)
			}
		case "orderSummary":
			for _, row := range summaryRows(data, propBool(block, "show_discount")) {
				lines = append(lines, row.Label+": "+row.Value)
			}
		case "product":
			add(productLine(productFromBlock(block), data))
		case "productGrid":
			for _, item := range productsFromBlock(block) {
				add(productLine(item, data))
			}
		case "discount":
			if code := strings.TrimSpace(propString(block, "code")); code != "" {
				lines = append(lines, "Code: "+code)
			}
		case "storeDetails":
			add(resolveText("{{store.name}}", data))
			add(resolveText("{{store.address}}", data))
		case "social":
			if url := strings.TrimSpace(resolveText("{{links.store_url}}", data)); platformmail.IsSafeURL(url) {
				lines = append(lines, "Store: "+url)
			}
		case "image":
			if alt := strings.TrimSpace(propString(block, "alt")); alt != "" {
				add(alt)
			}
		}
	}
	if settings.FooterAddress != "" {
		add(settings.FooterAddress)
	}
	if isMarketingType(emailType) {
		if url := strings.TrimSpace(resolveText("{{links.unsubscribe_url}}", data)); platformmail.IsSafeURL(url) {
			lines = append(lines, "Unsubscribe: "+url)
		}
	}
	text := strings.Join(lines, "\n\n")
	if len(text) > 6000 {
		text = text[:6000]
	}
	return text
}

// summaryRows returns the order summary rows for the text version.
func summaryRows(data map[string]any, showDiscount bool) []platformmail.KeyValue {
	var rows []platformmail.KeyValue
	if value := stringAt(data, "order.subtotal"); value != "" {
		rows = append(rows, platformmail.KeyValue{Label: "Subtotal", Value: value})
	}
	if showDiscount {
		if discount := stringAt(data, "order.discount_total"); discount != "" {
			rows = append(rows, platformmail.KeyValue{Label: "Discount", Value: "-" + discount})
		}
	}
	if fee := stringAt(data, "order.delivery_fee"); fee != "" {
		rows = append(rows, platformmail.KeyValue{Label: "Delivery", Value: fee})
	}
	if total := stringAt(data, "order.total"); total != "" {
		rows = append(rows, platformmail.KeyValue{Label: "Total", Value: total, Bold: true})
	}
	return rows
}

// productLine renders one product as a text line with its full link.
func productLine(product platformmail.Product, data map[string]any) string {
	line := resolveText(product.Name, data)
	if strings.TrimSpace(product.Note) != "" {
		line += " (" + resolveText(product.Note, data) + ")"
	}
	if strings.TrimSpace(product.Price) != "" {
		line += " - " + resolveText(product.Price, data)
	}
	if url := strings.TrimSpace(resolveText(product.URL, data)); platformmail.IsSafeURL(url) {
		line += "\n" + url
	}
	return line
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

// documentHTMLFor renders with the email type known, so marketing mail can
// carry the system unsubscribe line.
func documentHTMLFor(emailType string, blocks []Block, settings Settings, data map[string]any) string {
	sections := make([]string, 0, len(blocks))
	for _, block := range blocks {
		sections = append(sections, renderBlock(block, data))
	}
	footerNote := "You received this email because you placed an order with {{store.name}}."
	unsubscribe := ""
	if isMarketingType(emailType) {
		footerNote = "You received this email from {{store.name}}."
		unsubscribe = "{{links.unsubscribe_url}}"
	}
	return platformmail.Document(platformmail.DocumentInput{
		StoreKind:      true,
		StoreName:      "{{store.name}}",
		StoreLogoURL:   "{{store.logo_url}}",
		Title:          "{{store.name}}",
		Preheader:      preheaderFor(blocks),
		FooterNote:     footerNote,
		FooterAddress:  settings.FooterAddress,
		UnsubscribeURL: unsubscribe,
		Sections:       sections,
	})
}

// isMarketingType reports whether an email type carries a system
// unsubscribe line. Transactional order mail never does.
func isMarketingType(emailType string) bool {
	return emailType == "campaign" || emailType == "welcome"
}

// preheaderFor picks the first non-empty heading or text block as the hidden
// preview line, capped so the inbox shows a useful snippet.
func preheaderFor(blocks []Block) string {
	for _, block := range blocks {
		if block.Type == "heading" || block.Type == "text" {
			value := strings.TrimSpace(propString(block, "text"))
			if value != "" {
				if len(value) > 140 {
					value = value[:140]
				}
				return value
			}
		}
	}
	return ""
}

// renderBlock turns one merchant block into unified email HTML. Text props
// keep their {{variable}} placeholders so the compiler can resolve them;
// literal values are escaped here, and html/template escapes resolved
// values again at execution time.
func renderBlock(block Block, data map[string]any) string {
	align := propString(block, "align")
	if align == "" {
		align = "left"
	}
	switch block.Type {
	case "logo":
		return platformmail.LogoBlock("{{store.logo_url}}", "{{store.name}}")
	case "heading":
		return headingBlock(propString(block, "text"), propInt(block, "size", 24), align)
	case "text":
		return textBlock(propString(block, "text"), align)
	case "image":
		return platformmail.Image(propString(block, "src"), propString(block, "alt"))
	case "button":
		return platformmail.Button(propString(block, "label"), propString(block, "href"), align)
	case "divider":
		return platformmail.Divider()
	case "spacer":
		return platformmail.Spacer(propInt(block, "height", 24))
	case "orderItems":
		return orderItemsSection(data, propBool(block, "show_prices"))
	case "orderSummary":
		return orderSummarySection(data, propBool(block, "show_discount"))
	case "product":
		return platformmail.ProductRow(productFromBlock(block))
	case "productGrid":
		return platformmail.ProductGrid(productsFromBlock(block))
	case "discount":
		return platformmail.DiscountCode(propString(block, "code"), propString(block, "note"))
	case "storeDetails":
		return platformmail.StoreDetails("{{store.name}}", "{{store.address}}", "{{store.website}}", "{{store.support_email}}")
	case "social":
		return platformmail.Social([]platformmail.SocialLink{
			{Label: "Visit {{store.name}}", URL: "{{links.store_url}}"},
		})
	case "footer":
		address := propString(block, "address")
		if strings.TrimSpace(address) == "" {
			address = "{{store.address}}"
		}
		return platformmail.Paragraph(address, "center")
	case "html":
		// Stored HTML is sanitised on save; sanitise once more at render so a
		// legacy row can never inject markup. Imported templates only.
		clean := Sanitize(propString(block, "html"))
		return cellHTML("12px", clean.HTML)
	}
	return ""
}

// textBlock renders a text block, keeping variable placeholders intact for
// the compiler. The shared Paragraph component escapes its input, so a
// placeholder would be escaped too; this block keeps the placeholder form
// and escapes only the literal parts around it.
func textBlock(text, align string) string {
	t2 := platformmail.LightTokens()
	a := "left"
	switch strings.ToLower(strings.TrimSpace(align)) {
	case "center":
		a = "center"
	case "right":
		a = "right"
	}
	body := escapeParagraphKeepingTokens(text)
	return cellHTML("10px", `<p class="em-inksoft" style="margin:0;font-family:`+platformmail.FontStack+`;font-size:14px;line-height:20px;color:`+t2.InkSoft+`;text-align:`+a+`;">`+body+`</p>`)
}

// headingBlock renders a heading, keeping variable placeholders intact.
func headingBlock(text string, size int, align string) string {
	t2 := platformmail.LightTokens()
	if size <= 0 || size > 24 {
		size = 24
	}
	lineHeight := "32px"
	if size < 24 {
		size = 16
		lineHeight = "24px"
	}
	a := "left"
	switch strings.ToLower(strings.TrimSpace(align)) {
	case "center":
		a = "center"
	case "right":
		a = "right"
	}
	return cellHTML("18px", `<h1 class="em-ink" style="margin:0;font-family:`+platformmail.FontStack+`;font-size:`+fmt.Sprint(size)+`px;line-height:`+lineHeight+`;font-weight:600;letter-spacing:-0.01em;color:`+t2.Ink+`;text-align:`+a+`;">`+escapeParagraphKeepingTokens(text)+`</h1>`)
}

// escd escapes one literal text run.
func escd(value string) string { return html.EscapeString(value) }

// escapeParagraphKeepingTokens escapes literal text but leaves {{...}} and
// {{#if}}...{{/if}} token syntax untouched for the variable compiler.
func escapeParagraphKeepingTokens(text string) string {
	var out strings.Builder
	rest := text
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			out.WriteString(escd(rest))
			break
		}
		out.WriteString(escd(rest[:start]))
		end := strings.Index(rest[start:], "}}")
		if end < 0 {
			out.WriteString(escd(rest[start:]))
			break
		}
		end += start + 2
		out.WriteString(rest[start:end])
		rest = rest[end:]
	}
	return strings.ReplaceAll(out.String(), "\n", "<br>")
}

// cellHTML wraps content in one padded card row, matching the shared
// component padding.
func cellHTML(topPadding, content string) string {
	return `<tr><td class="px" style="padding:` + topPadding + ` 32px;font-family:` + platformmail.FontStack + `;">` + content + `</td></tr>` + "\n"
}

// productFromBlock reads one product block into a shared product row.
func productFromBlock(block Block) platformmail.Product {
	return platformmail.Product{
		Name: propString(block, "name"), Note: propString(block, "note"),
		Price: propString(block, "price"), Image: propString(block, "image"),
		URL: propString(block, "href"),
	}
}

// productsFromBlock reads the items list of a product grid block.
func productsFromBlock(block Block) []platformmail.Product {
	raw, ok := block.Props["items"].([]any)
	if !ok {
		if list, ok2 := block.Props["items"].([]map[string]any); ok2 {
			_ = list
		}
		return sampleProducts()
	}
	var out []platformmail.Product
	for _, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, platformmail.Product{
			Name: stringValue(item, "name"), Note: stringValue(item, "note"),
			Price: stringValue(item, "price"), Image: stringValue(item, "image"),
			URL: stringValue(item, "href"),
		})
	}
	if len(out) == 0 {
		return sampleProducts()
	}
	return out
}

// sampleProducts are the editor preview products for a new grid block.
func sampleProducts() []platformmail.Product {
	return []platformmail.Product{
		{Name: "Silk Aso-Oke Set", Note: "Indigo / Medium", Price: "NGN 38,500"},
		{Name: "Beaded Clutch", Note: "Gold", Price: "NGN 10,000"},
	}
}

// stringValue reads a string field from a decoded block item.
func stringValue(item map[string]any, key string) string {
	if value, ok := item[key].(string); ok {
		return value
	}
	return ""
}

func orderItemsSection(data map[string]any, showPrices bool) string {
	items := listAt(data, "order.items")
	if len(items) == 0 {
		return ""
	}
	var sections []string
	for _, item := range items {
		name := stringAt(item, "name")
		note := stringAt(item, "variant")
		price := ""
		if showPrices {
			price = stringAt(item, "line_total")
		} else {
			price = fmt.Sprintf("x %d", intAt(item, "quantity", 1))
		}
		sections = append(sections, platformmail.ProductRow(platformmail.Product{
			Name: name, Note: note, Price: price, Image: stringAt(item, "image_url"),
		}))
	}
	return strings.Join(sections, "")
}

// orderSummarySection renders subtotal, discount, delivery and total rows.
func orderSummarySection(data map[string]any, showDiscount bool) string {
	total := stringAt(data, "order.total")
	if total == "" {
		return ""
	}
	rows := []platformmail.KeyValue{}
	if value := stringAt(data, "order.subtotal"); value != "" {
		rows = append(rows, platformmail.KeyValue{Label: "Subtotal", Value: value})
	}
	if showDiscount {
		if discount := stringAt(data, "order.discount_total"); discount != "" && discount != "NGN 0" && discount != "\u20a60.00" && discount != "₦0.00" {
			rows = append(rows, platformmail.KeyValue{Label: "Discount", Value: "-" + discount})
		}
	}
	if fee := stringAt(data, "order.delivery_fee"); fee != "" {
		rows = append(rows, platformmail.KeyValue{Label: "Delivery", Value: fee})
	}
	rows = append(rows, platformmail.KeyValue{Label: "Total", Value: total, Bold: true})
	return platformmail.KeyValueTable(rows)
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
