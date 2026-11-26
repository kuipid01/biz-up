package emailstudio

// LibraryTemplate is a ready-made design Nile offers. The metadata and price
// live in email_template_library; the blocks live here so they are type-checked
// and can never drift from the renderer's schema.
type LibraryTemplate struct {
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Category    string  `json:"category"`
	EmailType   string  `json:"email_type"`
	Thumbnail   string  `json:"thumbnail_url"`
	IsPremium   bool    `json:"is_premium"`
	PriceMinor  int64   `json:"price_minor"`
	Currency    string  `json:"currency"`
	Version     int     `json:"version"`
	Blocks      []Block `json:"-"`
}

var libraryCatalog = []LibraryTemplate{
	{
		Key: "minimal-order", Name: "Minimal order", Category: "minimal",
		Description: "A quiet, typographic confirmation with the items front and centre.",
		EmailType:   "order_confirmation", Version: 1, Currency: "NGN",
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 120, "align": "left"}},
			{ID: "spacer-1", Type: "spacer", Props: map[string]any{"height": 20}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "Order {{order.number}} confirmed", "size": 26}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}, thank you. We are preparing your order and will email you the moment it ships."}},
			{ID: "divider", Type: "divider", Props: map[string]any{}},
			{ID: "items", Type: "orderItems", Props: map[string]any{"show_prices": true}},
			{ID: "summary", Type: "orderSummary", Props: map[string]any{"show_discount": true}},
			{ID: "cta", Type: "button", Props: map[string]any{"label": "View order", "href": "{{links.order_url}}"}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
	{
		Key: "luxury-order", Name: "Luxury order", Category: "luxury",
		Description: "Generous spacing, a centred wordmark and a restrained palette.",
		EmailType:   "order_confirmation", Version: 1, IsPremium: true, PriceMinor: 20000, Currency: "NGN",
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 160, "align": "center"}},
			{ID: "spacer-1", Type: "spacer", Props: map[string]any{"height": 32}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "Thank you, {{customer.first_name}}", "size": 30, "align": "center"}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Your order {{order.number}} has been received and is being prepared with care.", "align": "center"}},
			{ID: "spacer-2", Type: "spacer", Props: map[string]any{"height": 16}},
			{ID: "items", Type: "orderItems", Props: map[string]any{"show_prices": true}},
			{ID: "summary", Type: "orderSummary", Props: map[string]any{"show_discount": true}},
			{ID: "spacer-3", Type: "spacer", Props: map[string]any{"height": 12}},
			{ID: "cta", Type: "button", Props: map[string]any{"label": "Track your order", "href": "{{links.order_url}}", "align": "center"}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
	{
		Key: "fashion-launch", Name: "Fashion drop", Category: "fashion",
		Description: "Image-led announcement for a new collection or product drop.",
		EmailType:   "welcome", Version: 1,
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 120}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "The new collection is here", "size": 28}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}, we just released pieces we think you will love."}},
			{ID: "image", Type: "image", Props: map[string]any{"src": "https://images.unsplash.com/photo-1490481651871-ab68de25d43d?w=1200", "alt": "New collection"}},
			{ID: "cta", Type: "button", Props: map[string]any{"label": "Shop the collection", "href": "{{links.store_url}}"}},
			{ID: "divider", Type: "divider", Props: map[string]any{}},
			{ID: "signoff", Type: "text", Props: map[string]any{"text": "With love,<br>{{store.name}}"}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
	{
		Key: "beauty-welcome", Name: "Beauty welcome", Category: "beauty",
		Description: "A warm first email with room for a welcome offer.",
		EmailType:   "welcome", Version: 1,
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 130, "align": "center"}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "Welcome to {{store.name}}", "size": 26, "align": "center"}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}, we are so glad you are here. Expect thoughtful products and honest advice.", "align": "center"}},
			{ID: "button", Type: "button", Props: map[string]any{"label": "Start shopping", "href": "{{links.store_url}}", "align": "center"}},
			{ID: "social", Type: "social", Props: map[string]any{}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
	{
		Key: "electronics-receipt", Name: "Electronics receipt", Category: "electronics",
		Description: "Compact payment receipt with a clear order summary.",
		EmailType:   "payment_receipt", Version: 1,
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 120}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "Payment received for {{order.number}}", "size": 22}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}, we have confirmed your payment of {{order.total}}. This email is your receipt."}},
			{ID: "summary", Type: "orderSummary", Props: map[string]any{"show_discount": true}},
			{ID: "items", Type: "orderItems", Props: map[string]any{"show_prices": true}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
	{
		Key: "shipping-update", Name: "On the way", Category: "modern",
		Description: "Shipping update with tracking details shown only when they exist.",
		EmailType:   "order_shipped", Version: 1,
		Blocks: []Block{
			{ID: "logo", Type: "logo", Props: map[string]any{"width": 120}},
			{ID: "heading", Type: "heading", Props: map[string]any{"text": "Order {{order.number}} is on its way", "size": 24}},
			{ID: "body", Type: "text", Props: map[string]any{"text": "Hi {{customer.first_name}}, your parcel has left our store{{#if shipping.carrier}} with {{shipping.carrier}}{{/if}}."}},
			{ID: "body-2", Type: "text", Props: map[string]any{"text": "{{#if shipping.tracking_number}}Tracking number: {{shipping.tracking_number}}{{/if}}"}},
			{ID: "cta", Type: "button", Props: map[string]any{"label": "Track delivery", "href": "{{shipping.tracking_url}}"}},
			{ID: "divider", Type: "divider", Props: map[string]any{}},
			{ID: "signoff", Type: "text", Props: map[string]any{"text": "Thank you for shopping with {{store.name}}."}},
			{ID: "footer", Type: "footer", Props: map[string]any{"address": "{{store.address}}"}},
		},
	},
}

func Library() []LibraryTemplate {
	out := make([]LibraryTemplate, len(libraryCatalog))
	copy(out, libraryCatalog)
	return out
}

func LibraryTemplateByKey(key string) (LibraryTemplate, bool) {
	for _, template := range libraryCatalog {
		if template.Key == key {
			return template, true
		}
	}
	return LibraryTemplate{}, false
}
