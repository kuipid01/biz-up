package emailstudio

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Issue is one finding from HTML validation. Blocking issues stop a save;
// warnings are shown and accepted.
type Issue struct {
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
}

type SanitizeResult struct {
	HTML     string         `json:"sanitized_html"`
	Errors   []Issue        `json:"errors"`
	Warnings []Issue        `json:"warnings"`
	Removed  map[string]int `json:"removed"`
	Summary  string         `json:"summary"`
}

var allowedTags = map[atom.Atom]bool{
	atom.A: true, atom.B: true, atom.Body: true, atom.Center: true, atom.Div: true,
	atom.Em: true, atom.Font: true, atom.H1: true, atom.H2: true, atom.H3: true,
	atom.H4: true, atom.H5: true, atom.H6: true, atom.Head: true, atom.Hr: true,
	atom.Html: true, atom.I: true, atom.Img: true, atom.Li: true, atom.Meta: true,
	atom.Ol: true, atom.P: true, atom.Small: true, atom.Span: true, atom.Strong: true,
	atom.Style: true, atom.Table: true, atom.Tbody: true, atom.Td: true, atom.Th: true,
	atom.Thead: true, atom.Title: true, atom.Tr: true, atom.U: true, atom.Ul: true,
	atom.Br: true,
}

var droppedSubtree = map[atom.Atom]bool{
	atom.Script: true, atom.Iframe: true, atom.Object: true, atom.Embed: true,
	atom.Form: true, atom.Input: true, atom.Textarea: true, atom.Select: true,
	atom.Button: true, atom.Link: true, atom.Base: true, atom.Video: true,
	atom.Audio: true, atom.Svg: true, atom.Math: true,
}

var allowedAttributes = map[string]bool{
	"href": true, "src": true, "alt": true, "title": true, "width": true,
	"height": true, "align": true, "valign": true, "bgcolor": true, "color": true,
	"charset": true, "name": true, "content": true, "http-equiv": true,
	"style": true, "class": true, "colspan": true, "rowspan": true, "target": true,
	"rel": true, "role": true, "border": true, "cellpadding": true, "cellspacing": true,
	// lang is inert and lets a merchant keep the language of their document.
	"lang": true,
}

var allowedCSS = map[string]bool{
	"color": true, "background": true, "background-color": true,
	"font-family": true, "font-size": true, "font-weight": true, "font-style": true,
	"line-height": true, "letter-spacing": true, "text-align": true,
	"text-decoration": true, "text-transform": true, "padding": true,
	"padding-top": true, "padding-right": true, "padding-bottom": true,
	"padding-left": true, "margin": true, "margin-top": true, "margin-right": true,
	"margin-bottom": true, "margin-left": true, "border": true, "border-top": true,
	"border-right": true, "border-bottom": true, "border-left": true,
	"border-radius": true, "border-collapse": true, "border-color": true,
	"border-width": true, "border-style": true, "width": true, "max-width": true,
	"min-width": true, "height": true, "max-height": true, "min-height": true,
	"display": true, "vertical-align": true, "white-space": true, "overflow": true,
	// Hiding a preheader needs opacity/max-height; object-fit keeps thumbnails
	// from stretching.
	"opacity": true, "object-fit": true, "object-position": true,
}

// Sanitize rebuilds an imported document from an allowlist. It never returns
// the original markup: what it returns is exactly what would be sent.
func Sanitize(raw string) SanitizeResult {
	// Non-nil slices: the API contract promises arrays, and encoding/json
	// would otherwise send null for a document with no findings.
	result := SanitizeResult{
		Errors:   []Issue{},
		Warnings: []Issue{},
		Removed:  map[string]int{},
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		result.Errors = append(result.Errors, Issue{Message: "The HTML is empty."})
		return result
	}
	document, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		result.Errors = append(result.Errors, Issue{Message: "This HTML could not be parsed: " + err.Error()})
		return result
	}
	sanitizeNode(document, &result)
	var out strings.Builder
	if err := html.Render(&out, document); err != nil {
		result.Errors = append(result.Errors, Issue{Message: "This HTML could not be rebuilt safely."})
		return result
	}
	result.HTML = out.String()
	result.Warnings = append(result.Warnings, compatibilityWarnings(raw, document)...)
	result.Summary = removalSummary(result.Removed)
	return result
}

func sanitizeNode(node *html.Node, result *SanitizeResult) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		switch child.Type {
		case html.CommentNode:
			node.RemoveChild(child)
			result.Removed["comments"]++
		case html.ElementNode:
			if droppedSubtree[child.DataAtom] {
				name := child.Data
				node.RemoveChild(child)
				result.Removed[name]++
			} else if !allowedTags[child.DataAtom] {
				unwrap(node, child, result)
			} else {
				sanitizeAttributes(child, result)
				if child.DataAtom == atom.Meta && !isSafeMeta(child) {
					node.RemoveChild(child)
					result.Removed["meta"]++
				} else {
					sanitizeNode(child, result)
				}
			}
		}
		child = next
	}
}

func unwrap(parent, node *html.Node, result *SanitizeResult) {
	result.Removed[node.Data]++
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		node.RemoveChild(child)
		parent.InsertBefore(child, node)
		child = next
	}
	parent.RemoveChild(node)
}

func isSafeMeta(node *html.Node) bool {
	for _, attribute := range node.Attr {
		if attribute.Key == "charset" {
			return true
		}
		if attribute.Key == "name" && (strings.EqualFold(attribute.Val, "viewport") || strings.EqualFold(attribute.Val, "color-scheme")) {
			return true
		}
	}
	return false
}

func sanitizeAttributes(node *html.Node, result *SanitizeResult) {
	kept := node.Attr[:0]
	for _, attribute := range node.Attr {
		key := strings.ToLower(attribute.Key)
		if strings.HasPrefix(key, "on") {
			result.Removed["event handlers"]++
			continue
		}
		if strings.HasPrefix(key, "aria-") || strings.HasPrefix(key, "data-") {
			kept = append(kept, attribute)
			continue
		}
		if !allowedAttributes[key] {
			result.Removed["attributes"]++
			continue
		}
		if key == "href" || key == "src" {
			problem, ok := checkURLAttribute(attribute.Val)
			if !ok {
				result.Removed["unsafe links"]++
				if problem != "" {
					result.Errors = append(result.Errors, Issue{Message: problem})
				}
				continue
			}
		}
		if key == "style" {
			cleaned, removed := sanitizeStyle(attribute.Val)
			result.Removed["css declarations"] += removed
			attribute.Val = cleaned
		}
		kept = append(kept, attribute)
	}
	node.Attr = kept
}

// templatePath reports whether value is exactly one variable placeholder, and
// returns its path: "{{store.logo_url}}" gives "store.logo_url".
func templatePath(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(trimmed, "{{") || !strings.HasSuffix(trimmed, "}}") {
		return "", false
	}
	path := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	if variableToken.MatchString(path) {
		return path, true
	}
	return "", false
}

// checkURLAttribute decides whether an href/src survives sanitising. A value is
// kept when it is a literal URL, or exactly one URL variable; anything else is
// dropped with a message that says what to use instead. The variable itself is
// still checked against the email type by the template compiler.
func checkURLAttribute(value string) (problem string, ok bool) {
	if path, isTemplate := templatePath(value); isTemplate {
		if IsURLVariable(path) {
			return "", true
		}
		if VariablePathExists(path) {
			return fmt.Sprintf("%q is not a web address, so it cannot fill this link or image. %s", path, linkHint), false
		}
		problem := fmt.Sprintf("%q is not a known variable.", path)
		if suggestion := SuggestVariable(path); suggestion != "" {
			problem = fmt.Sprintf("%q is not a known variable. Did you mean %q?", path, suggestion)
		}
		return problem, false
	}
	if safeURL(value) {
		return "", true
	}
	if strings.Contains(value, "{{") {
		return fmt.Sprintf("%q mixes text with a variable. Use one link variable on its own, e.g. href=\"{{links.order_url}}\".", value), false
	}
	return "", false
}

func safeURL(value string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "data:image/") {
		return true
	}
	for _, prefix := range []string{"https://", "http://", "mailto:", "tel:"} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func sanitizeStyle(value string) (string, int) {
	removed := 0
	kept := make([]string, 0, 8)
	for _, declaration := range strings.Split(value, ";") {
		declaration = strings.TrimSpace(declaration)
		if declaration == "" {
			continue
		}
		parts := strings.SplitN(declaration, ":", 2)
		if len(parts) != 2 {
			removed++
			continue
		}
		property := strings.ToLower(strings.TrimSpace(parts[0]))
		propertyValue := strings.TrimSpace(parts[1])
		if !allowedCSS[property] || strings.Contains(propertyValue, "expression(") ||
			strings.Contains(strings.ToLower(propertyValue), "javascript:") {
			removed++
			continue
		}
		kept = append(kept, property+": "+propertyValue)
	}
	return strings.Join(kept, "; "), removed
}

func compatibilityWarnings(raw string, document *html.Node) []Issue {
	var warnings []Issue
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "<!doctype") {
		warnings = append(warnings, Issue{Message: "Add <!doctype html> so email clients render in standards mode."})
	}
	if !strings.Contains(lower, "name=\"viewport\"") && !strings.Contains(lower, "name='viewport'") {
		warnings = append(warnings, Issue{Message: "Add a viewport meta tag so the email scales on phones."})
	}
	if strings.Contains(lower, "display:flex") || strings.Contains(lower, "display: flex") {
		warnings = append(warnings, Issue{Message: "Flexbox is not supported in Outlook; use tables for layout."})
	}
	if strings.Contains(lower, "display:grid") {
		warnings = append(warnings, Issue{Message: "CSS grid is not supported in most email clients."})
	}
	if strings.Contains(lower, "@import") || strings.Contains(lower, "rel=\"stylesheet\"") {
		warnings = append(warnings, Issue{Message: "External stylesheets are blocked by many clients; inline the styles instead."})
	}
	var walk func(*html.Node)
	missingAlt := 0
	wide := 0
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.DataAtom == atom.Img {
			hasAlt := false
			width := ""
			for _, attribute := range node.Attr {
				if attribute.Key == "alt" {
					hasAlt = true
				}
				if attribute.Key == "width" {
					width = attribute.Val
				}
			}
			if !hasAlt {
				missingAlt++
			}
			if width != "" && width[0] != '%' {
				if pixels, err := strconv.Atoi(strings.TrimSuffix(width, "px")); err == nil && pixels > 640 {
					wide++
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(document)
	if missingAlt > 0 {
		warnings = append(warnings, Issue{Message: fmt.Sprintf("%d image(s) have no alt text.", missingAlt)})
	}
	if wide > 0 {
		warnings = append(warnings, Issue{Message: fmt.Sprintf("%d image(s) are wider than 640px and will overflow.", wide)})
	}
	return warnings
}

func removalSummary(removed map[string]int) string {
	if len(removed) == 0 {
		return "The HTML passed every check unchanged."
	}
	keys := make([]string, 0, len(removed))
	for key := range removed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", removed[key], key))
	}
	return "Removed " + strings.Join(parts, ", ") + ". The original is kept so you can compare."
}
