package emailstudio

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Block is one editable section of an email. Props stay generic so the editor
// can evolve a block's fields without a migration, while the renderer owns the
// meaning of every key it reads.
type Block struct {
	ID    string         `json:"id"`
	Type  string         `json:"type"`
	Props map[string]any `json:"props"`
}

const BlockSchemaVersion = 1

var blockTypes = map[string]bool{
	"logo": true, "heading": true, "text": true, "image": true,
	"button": true, "divider": true, "spacer": true, "orderItems": true,
	"orderSummary": true, "social": true, "footer": true, "html": true,
	"product": true, "productGrid": true, "discount": true, "storeDetails": true,
}

// BlockTypes returns the registered block type names in sorted order. The
// editor catalog and the template tests read the same list, so a new block
// cannot exist in one place only.
func BlockTypes() []string {
	types := make([]string, 0, len(blockTypes))
	for name := range blockTypes {
		types = append(types, name)
	}
	sortStrings(types)
	return types
}

// maxBlocks bounds a template so a runaway import cannot create an email that
// no client will render.
const maxBlocks = 60

func ParseBlocks(raw []byte) ([]Block, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var blocks []Block
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("decode blocks: %w", err)
	}
	if blocks == nil {
		blocks = []Block{}
	}
	return blocks, nil
}

func MarshalBlocks(blocks []Block) ([]byte, error) {
	if blocks == nil {
		blocks = []Block{}
	}
	raw, err := json.Marshal(blocks)
	if err != nil {
		return nil, fmt.Errorf("encode blocks: %w", err)
	}
	return raw, nil
}

func ValidateBlocks(blocks []Block) error {
	if len(blocks) > maxBlocks {
		return fmt.Errorf("an email can have at most %d sections", maxBlocks)
	}
	seen := make(map[string]bool, len(blocks))
	for index, block := range blocks {
		if strings.TrimSpace(block.ID) == "" {
			return fmt.Errorf("section %d has no id", index+1)
		}
		if seen[block.ID] {
			return fmt.Errorf("section %d repeats the id %q", index+1, block.ID)
		}
		seen[block.ID] = true
		if !blockTypes[block.Type] {
			return fmt.Errorf("section %d has an unknown type %q", index+1, block.Type)
		}
		if block.Props == nil {
			block.Props = map[string]any{}
		}
		if err := validateBlockProps(index, block); err != nil {
			return err
		}
	}
	return nil
}

func validateBlockProps(index int, block Block) error {
	require := func(key string) error {
		if strings.TrimSpace(propString(block, key)) == "" {
			return fmt.Errorf("section %d (%s) needs %s", index+1, block.Type, key)
		}
		return nil
	}
	switch block.Type {
	case "heading", "text":
		return require("text")
	case "image":
		if err := require("src"); err != nil {
			return err
		}
	case "button":
		if err := require("label"); err != nil {
			return err
		}
		if err := require("href"); err != nil {
			return err
		}
	case "product":
		return require("name")
	case "discount":
		return require("code")
	case "html":
		return require("html")
	}
	return nil
}

func propString(block Block, key string) string {
	value, ok := block.Props[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func propBool(block Block, key string) bool {
	value, ok := block.Props[key]
	if !ok {
		return false
	}
	flag, ok := value.(bool)
	return ok && flag
}

func propInt(block Block, key string, fallback int) int {
	value, ok := block.Props[key]
	if !ok || value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil {
			return int(parsed)
		}
	}
	return fallback
}

// sortStrings sorts names in place. BlockTypes uses it so the editor catalog
// order is stable between runs.
func sortStrings(values []string) { sort.Strings(values) }

// DefaultBlocks is the starting layout for a new template. It is deliberately
// plain: an order email should look credible before a merchant changes a thing.
func DefaultBlocks(emailType string) []Block {
	blocks := []Block{
		{ID: "header", Type: "logo", Props: map[string]any{"align": "left", "width": 140}},
		{ID: "intro", Type: "heading", Props: map[string]any{"text": defaultHeading(emailType), "size": 24, "align": "left"}},
		{ID: "body", Type: "text", Props: map[string]any{"text": defaultBody(emailType), "align": "left"}},
	}
	if isOrderType(emailType) {
		blocks = append(blocks,
			Block{ID: "items", Type: "orderItems", Props: map[string]any{"show_prices": true}},
			Block{ID: "summary", Type: "orderSummary", Props: map[string]any{"show_discount": true}},
			Block{ID: "cta", Type: "button", Props: map[string]any{"label": "View your order", "href": "{{links.order_url}}", "align": "left"}},
		)
	}
	signoff := "Thank you for shopping with {{store.name}}."
	if emailType == "low_stock" {
		signoff = "Open your catalogue to update the stock for this item."
	}
	blocks = append(blocks,
		Block{ID: "signoff", Type: "text", Props: map[string]any{"text": signoff, "align": "left"}},
		Block{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
	)
	return blocks
}

func isOrderType(emailType string) bool {
	switch emailType {
	case "order_confirmation", "payment_receipt", "order_shipped", "order_delivered", "order_cancelled":
		return true
	}
	return false
}

func defaultHeading(emailType string) string {
	switch emailType {
	case "order_confirmation":
		return "Your order is confirmed"
	case "payment_receipt":
		return "Payment received"
	case "order_shipped":
		return "Your order is on its way"
	case "order_delivered":
		return "Your order has been delivered"
	case "order_cancelled":
		return "Your order was cancelled"
	case "welcome":
		return "Welcome to {{store.name}}"
	case "low_stock":
		return "Low stock: {{inventory.product_title}}"
	}
	return "A message from {{store.name}}"
}

func defaultBody(emailType string) string {
	switch emailType {
	case "order_confirmation":
		return "Hi {{customer.first_name}}, we have received order {{order.number}} and will let you know as soon as it ships."
	case "payment_receipt":
		return "Hi {{customer.first_name}}, we have received your payment for order {{order.number}}."
	case "order_shipped":
		return "Hi {{customer.first_name}}, order {{order.number}} has left our store."
	case "order_delivered":
		return "Hi {{customer.first_name}}, order {{order.number}} has been delivered. We hope you love it."
	case "order_cancelled":
		return "Hi {{customer.first_name}}, order {{order.number}} has been cancelled. Contact us if you have any questions."
	case "low_stock":
		return "{{inventory.product_title}} ({{inventory.sku}}) has {{inventory.stock_quantity}} left. Your low-stock threshold is {{inventory.low_stock_threshold}}."
	}
	return "Hi {{customer.first_name}}, thanks for being with us."
}
