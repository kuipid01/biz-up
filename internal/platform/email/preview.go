package email

import (
	"sort"
	"strings"
)

// PreviewSample describes one template shown in the development preview.
// It carries the rendered HTML and plain-text bodies with sample data.
type PreviewSample struct {
	Kind        string            `json:"kind"`
	Title       string            `json:"title"`
	Subject     string            `json:"subject"`
	HTML        string            `json:"html"`
	Text        string            `json:"text"`
	LogoURL     string            `json:"logo_url,omitempty"`
	LogoDarkURL string            `json:"logo_dark_url,omitempty"`
	Extras      map[string]string `json:"extras,omitempty"`
}

// OrderPreview builds the order-confirmation sample used by previews and
// tests. Money goes through Money so the text version matches the app
// formatter. The store is Aisha's Atelier with sample order BU-1042.
func OrderPreview() (htmlBody, text string) {
	store := "Aisha's Atelier"
	rows := []KeyValue{
		{Label: "Subtotal", Value: Money(4850000, "NGN")},
		{Label: "Discount", Value: "-" + Money(200000, "NGN")},
		{Label: "Delivery", Value: Money(200000, "NGN")},
		{Label: "Total", Value: Money(4850000, "NGN"), Bold: true},
	}
	sections := []string{
		Heading("Your order is confirmed", 24, "left"),
		Paragraph("Hi Chidinma, we have received order BU-1042 and will let you know as soon as it ships.", "left"),
		ProductRow(Product{Name: "Silk Aso-Oke Set", Note: "Indigo / Medium", Price: Money(3850000, "NGN")}),
		ProductRow(Product{Name: "Beaded Clutch", Note: "Gold x 2", Price: Money(1000000, "NGN")}),
		KeyValueTable(rows),
		Button("View your order", "https://aishasatelier.com/orders/BU-1042", "left"),
	}
	htmlBody = Document(DocumentInput{
		StoreKind:     true,
		StoreName:     store,
		Title:         store,
		Preheader:     "Order BU-1042 is confirmed. Total " + Money(4850000, "NGN") + ".",
		FooterNote:    "You received this email because you placed an order with " + store + ".",
		FooterAddress: "22 Adeola Odeku Street, Victoria Island, Lagos",
		Sections:      sections,
	})
	text = TextDocument(TextInput{
		Heading:    "Your order is confirmed",
		Paragraphs: []string{"Hi Chidinma, we have received order BU-1042 and will let you know as soon as it ships."},
		KeyValues:  rows,
		Links:      []TextLink{{Label: "View your order", URL: "https://aishasatelier.com/orders/BU-1042"}},
		FooterNote: "You received this email because you placed an order with " + store + ".",
	})
	return htmlBody, text
}

// CodePreview builds a verification-code sample. Kind selects the copy.
func CodePreview(reset bool) (htmlBody, text string) {
	heading := "Verify your email"
	intro := "Use this code to verify your email address. It expires in 10 minutes."
	ignore := "If you did not request this, you can ignore this email."
	code := "123456"
	if reset {
		heading = "Reset your password"
		intro = "Use this code to reset your password. It expires in 10 minutes."
	}
	htmlBody = Document(DocumentInput{
		Title:      "Biztika",
		Preheader:  intro,
		FooterNote: "You received this email because it was requested for your Biztika account.",
		Sections: []string{
			Heading(heading, 24, "left"),
			Paragraph(intro, "left"),
			Notice(code, WarningPair(LightTokens())),
			Paragraph(ignore, "left"),
		},
	})
	text = TextDocument(TextInput{
		Heading:    heading,
		Paragraphs: []string{intro, ignore},
		Code:       code,
		FooterNote: "You received this email because it was requested for your Biztika account.",
	})
	return htmlBody, text
}

// InvitePreview builds the staff-invitation sample.
func InvitePreview() (htmlBody, text string) {
	store := "Aisha's Atelier"
	link := "https://app.biztika.app/invite/sample-token"
	intro := "Adaeze Obi invited you to join " + store + " on Biztika as staff."
	htmlBody = Document(DocumentInput{
		StoreKind:   true,
		StoreName:   store,
		Title:       store,
		Preheader:   intro,
		FooterNote:  "You received this email because you were invited to " + store + ".",
		Sections: []string{
			Heading("You are invited to "+store, 24, "left"),
			Paragraph(intro, "left"),
			Button("Accept invitation", link, "left"),
			Paragraph("This invitation expires in 7 days.", "left"),
		},
	})
	text = TextDocument(TextInput{
		Heading:    "You are invited to " + store,
		Paragraphs: []string{intro, "This invitation expires in 7 days."},
		Links:      []TextLink{{Label: "Accept invitation", URL: link}},
		FooterNote: "You received this email because you were invited to " + store + ".",
	})
	return htmlBody, text
}

// WalletPreview builds the wallet-funded ops alert sample.
func WalletPreview() (htmlBody, text string) {
	rows := []KeyValue{
		{Label: "Amount", Value: Money(10000000, "NGN")},
		{Label: "New balance", Value: Money(14500000, "NGN")},
		{Label: "Reference", Value: "wal_sample"},
		{Label: "Business", Value: "Aisha's Atelier"},
	}
	htmlBody = Document(DocumentInput{
		StoreKind:   true,
		StoreName:   "Aisha's Atelier",
		Title:       "Biztika wallet",
		Preheader:   "Aisha's Atelier funded their Biztika service wallet.",
		FooterNote:  "You received this email because you asked for Biztika wallet funding alerts.",
		Sections: []string{
			Heading("Wallet funded", 24, "left"),
			Paragraph("Aisha's Atelier funded their Biztika service wallet.", "left"),
			KeyValueTable(rows),
		},
	})
	text = TextDocument(TextInput{
		Heading:    "Wallet funded",
		Paragraphs: []string{"Aisha's Atelier funded their Biztika service wallet."},
		KeyValues:  rows,
		FooterNote: "You received this email because you asked for Biztika wallet funding alerts.",
	})
	return htmlBody, text
}

// CampaignPreview builds a marketing sample with the product grid, discount
// code, store details and system unsubscribe line.
func CampaignPreview() (htmlBody, text string) {
	store := "Aisha's Atelier"
	unsubscribe := CurrentBrand().SiteURL
	if unsubscribe == "" {
		unsubscribe = "https://app.biztika.app/unsubscribe"
	} else {
		unsubscribe += "/unsubscribe"
	}
	products := []Product{
		{Name: "Silk Aso-Oke Set", Note: "Indigo / Medium", Price: Money(3850000, "NGN")},
		{Name: "Beaded Clutch", Note: "Gold", Price: Money(1000000, "NGN")},
	}
	htmlBody = Document(DocumentInput{
		StoreKind:      true,
		StoreName:      store,
		Title:          store,
		Preheader:      "New pieces from " + store + ", plus 10% off your next order.",
		FooterNote:     "You received this email from " + store + ".",
		FooterAddress:  "22 Adeola Odeku Street, Victoria Island, Lagos",
		UnsubscribeURL: unsubscribe,
		Sections: []string{
			Heading("New in from "+store, 24, "left"),
			Paragraph("Hi Chidinma, here are two pieces we think you will love.", "left"),
			ProductGrid(products),
			DiscountCode("WELCOME10", "10% off your next order"),
			Button("Shop now", "https://aishasatelier.com", "left"),
			StoreDetails(store, "22 Adeola Odeku Street, Victoria Island, Lagos", "https://aishasatelier.com", "hello@aishasatelier.com"),
		},
	})
	text = TextDocument(TextInput{
		Heading:        "New in from " + store,
		Paragraphs:     []string{"Hi Chidinma, here are two pieces we think you will love.", "Silk Aso-Oke Set (Indigo / Medium) - " + Money(3850000, "NGN"), "Beaded Clutch (Gold) - " + Money(1000000, "NGN"), "Code: WELCOME10"},
		Links:          []TextLink{{Label: "Shop now", URL: "https://aishasatelier.com"}},
		FooterNote:     "You received this email from " + store + ".",
		FooterAddress:  "22 Adeola Odeku Street, Victoria Island, Lagos",
		UnsubscribeURL: unsubscribe,
	})
	return htmlBody, text
}

// WorkflowPreview builds the generic workflow notification sample.
func WorkflowPreview() (htmlBody, text string) {
	body := "Order BU-1042 has been delivered. We hope you love it."
	htmlBody = Document(DocumentInput{
		Title:      "Biztika",
		Preheader:  body,
		FooterNote: "You received this email from Biztika.",
		Sections:   []string{Paragraph(body, "left")},
	})
	return htmlBody, body
}

// PreviewSamples returns every rendered template sample for the development
// preview page, sorted by kind.
func PreviewSamples() []PreviewSample {
	orderHTML, orderText := OrderPreview()
	verifyHTML, verifyText := CodePreview(false)
	resetHTML, resetText := CodePreview(true)
	inviteHTML, inviteText := InvitePreview()
	walletHTML, walletText := WalletPreview()
	campaignHTML, campaignText := CampaignPreview()
	workflowHTML, workflowText := WorkflowPreview()
	samples := []PreviewSample{
		{Kind: "verify_email", Title: "Verify email code", Subject: "Verify your Biztika email", HTML: verifyHTML, Text: verifyText},
		{Kind: "reset_password", Title: "Reset password code", Subject: "Reset your Biztika password", HTML: resetHTML, Text: resetText},
		{Kind: "staff_invite", Title: "Staff invitation", Subject: "You are invited to Aisha's Atelier on Biztika", HTML: inviteHTML, Text: inviteText},
		{Kind: "wallet_funded", Title: "Wallet funded alert", Subject: "Wallet funded: " + Money(10000000, "NGN"), HTML: walletHTML, Text: walletText},
		{Kind: "workflow", Title: "Workflow notification", Subject: "Order BU-1042 has been delivered", HTML: workflowHTML, Text: workflowText},
		{Kind: "order_confirmation", Title: "Order confirmation", Subject: "Your order is confirmed", HTML: orderHTML, Text: orderText},
		{Kind: "campaign", Title: "Campaign", Subject: "New pieces from Aisha's Atelier", HTML: campaignHTML, Text: campaignText},
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].Kind < samples[j].Kind })
	// Trim very long text blocks so the preview page stays light.
	_ = strings.TrimSpace
	return samples
}
