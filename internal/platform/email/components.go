package email

import (
	"fmt"
	"strings"
)

// KeyValue is one label and value row in a money or details table.
type KeyValue struct {
	Label string
	Value string
	Bold  bool
}

// cell wraps content in one padded row of the email card.
func cell(t Tokens, topPadding, content string) string {
	return `<tr><td class="px" style="padding:` + topPadding + ` 32px;font-family:` + FontStack + `;">` + content + `</td></tr>` + "\n"
}

// alignStyle returns the text-align value for a block, defaulting to left.
// Any other value is treated as left so content can never inject style.
func alignStyle(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "center":
		return "center"
	case "right":
		return "right"
	}
	return "left"
}

// Heading renders a page or section heading. Level 24 is the page size from
// the app type scale; smaller values step down to the section size.
func Heading(text string, size int, align string) string {
	t := LightTokens()
	if size <= 0 {
		size = 24
	}
	if size > 24 {
		size = 24
	}
	weight := "600"
	lineHeight := "32px"
	if size < 24 {
		weight = "600"
		lineHeight = "24px"
		size = 16
	}
	return cell(t, "18px", `<h1 class="em-ink" style="margin:0;font-family:`+FontStack+`;font-size:`+fmt.Sprint(size)+`px;line-height:`+lineHeight+`;font-weight:`+weight+`;letter-spacing:-0.01em;color:`+t.Ink+`;text-align:`+alignStyle(align)+`;">`+Esc(text)+`</h1>`)
}

// Paragraph renders body text. Line breaks become <br> and links inside the
// text stay plain text, because merchant text is never markup.
func Paragraph(text, align string) string {
	t := LightTokens()
	return cell(t, "10px", `<p class="em-inksoft" style="margin:0;font-family:`+FontStack+`;font-size:14px;line-height:20px;color:`+t.InkSoft+`;text-align:`+alignStyle(align)+`;">`+escapeParagraph(text)+`</p>`)
}

// escapeParagraph escapes text and turns line breaks into <br>.
func escapeParagraph(value string) string {
	escaped := Esc(value)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	return strings.ReplaceAll(escaped, "\n", "<br>")
}

// Button renders the one primary action: a dark ink pill at least 44px tall,
// with a table cell fallback inside the anchor style for Outlook.
func Button(label, href, align string) string {
	t := LightTokens()
	label = strings.TrimSpace(label)
	href = strings.TrimSpace(href)
	if label == "" || !IsSafeLinkValue(href) {
		return ""
	}
	inner := `<table role="presentation" cellpadding="0" cellspacing="0" align="` + alignStyle(align) + `" style="margin:0;"><tr><td align="center" bgcolor="` + t.Ink + `" class="em-btn" style="border-radius:999px;background:` + t.Ink + `;"><a class="em-btn" href="` + Esc(href) + `" target="_blank" style="display:inline-block;padding:13px 28px;min-height:44px;font-family:` + FontStack + `;font-size:13px;line-height:18px;font-weight:600;text-decoration:none;border-radius:999px;">` + Esc(label) + `</a></td></tr></table>`
	return cell(t, "16px", inner)
}

// Notice renders a soft tone box for confirmations, warnings and errors.
func Notice(text string, tone Pair) string {
	t := LightTokens()
	if strings.TrimSpace(text) == "" {
		return ""
	}
	toneClass := ""
	if tone.Name != "" {
		toneClass = " em-" + tone.Name + " em-" + tone.Name + "-soft em-" + tone.Name + "-line"
	}
	return cell(t, "12px", `<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td class="`+toneClass+`" style="padding:14px 16px;border:1px solid `+tone.Line+`;border-radius:12px;background:`+tone.Soft+`;font-family:`+FontStack+`;font-size:13px;line-height:20px;color:`+tone.Fg+`;">`+escapeParagraph(text)+`</td></tr></table>`)
}

// KeyValueTable renders label and value rows, with values right aligned.
// The last row may be bold for a total.
func KeyValueTable(rows []KeyValue) string {
	t := LightTokens()
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0">`)
	for _, row := range rows {
		if strings.TrimSpace(row.Label) == "" || strings.TrimSpace(row.Value) == "" {
			continue
		}
		labelClass := "em-inksoft"
		labelStyle := `padding:6px 0;font-family:` + FontStack + `;font-size:13px;line-height:20px;color:` + t.InkSoft + `;`
		valueStyle := `padding:6px 0;font-family:` + FontStack + `;font-size:13px;line-height:20px;color:` + t.Ink + `;text-align:right;white-space:nowrap;`
		if row.Bold {
			valueStyle += "font-weight:600;"
			labelStyle += "font-weight:600;color:" + t.Ink + ";"
			labelClass = "em-ink"
		}
		b.WriteString(`<tr><td class="` + labelClass + `" style="` + labelStyle + `">` + Esc(row.Label) + `</td><td align="right" class="em-ink" style="` + valueStyle + `">` + Esc(row.Value) + `</td></tr>`)
	}
	b.WriteString(`</table>`)
	return cell(t, "8px", b.String())
}

// Money formats a minor-unit amount with the currency symbol and thousand
// separators, using the same rule as the app money formatter. NGN uses the
// ₦ symbol. A zero-cent amount shows no decimals, matching the app.
func Money(minor int64, currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	symbol := map[string]string{"NGN": "₦", "USD": "$", "GHS": "GH₵", "KES": "KSh", "ZAR": "R", "XOF": "CFA "}[currency]
	if symbol == "" {
		if currency == "" {
			currency = "NGN"
			symbol = "₦"
		} else {
			symbol = currency + " "
		}
	}
	negative := minor < 0
	if negative {
		minor = -minor
	}
	whole := minor / 100
	cents := minor % 100
	digits := fmt.Sprint(whole)
	var grouped strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteByte(byte(d))
	}
	value := symbol + grouped.String()
	// Match the app formatter: whole amounts carry no decimals in email
	// tables, but a total of exactly zero still reads clearly.
	if cents != 0 {
		value += fmt.Sprintf(".%02d", cents)
	}
	if negative {
		value = "-" + value
	}
	return value
}

// Product is one product shown in a product row or grid.
type Product struct {
	Name  string
	Note  string
	Price string
	Image string
	URL   string
}

// ProductRow renders one product: an optional image, then name, note and
// price. Unsafe image or link addresses are dropped, never rendered.
func ProductRow(p Product) string {
	t := LightTokens()
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr>`)
	if IsSafeLinkValue(p.Image) {
		cellImg := `<img src="` + Esc(strings.TrimSpace(p.Image)) + `" width="56" height="56" alt="` + Esc(name) + `" style="display:block;width:56px;height:56px;border-radius:8px;object-fit:cover;">`
		if IsSafeLinkValue(p.URL) {
			cellImg = `<a href="` + Esc(strings.TrimSpace(p.URL)) + `" style="text-decoration:none;">` + cellImg + `</a>`
		}
		b.WriteString(`<td width="68" valign="top" style="padding-right:12px;">` + cellImg + `</td>`)
	}
	b.WriteString(`<td class="em-ink" valign="top" style="font-family:` + FontStack + `;font-size:13px;line-height:20px;color:` + t.Ink + `;">`)
	if IsSafeLinkValue(p.URL) {
		b.WriteString(`<a class="em-accent" href="` + Esc(strings.TrimSpace(p.URL)) + `" style="color:` + t.AccentInk + `;text-decoration:none;">` + Esc(name) + `</a>`)
	} else {
		b.WriteString(Esc(name))
	}
	if strings.TrimSpace(p.Note) != "" {
		b.WriteString(`<br><span class="em-muted" style="color:` + t.Muted + `;font-size:12px;">` + Esc(p.Note) + `</span>`)
	}
	b.WriteString(`</td>`)
	if strings.TrimSpace(p.Price) != "" {
		b.WriteString(`<td align="right" class="em-inksoft" valign="top" nowrap style="font-family:` + FontStack + `;font-size:13px;line-height:20px;color:` + t.InkSoft + `;white-space:nowrap;">` + Esc(p.Price) + `</td>`)
	}
	b.WriteString(`</tr></table>`)
	return cell(t, "8px", b.String())
}

// ProductGrid renders products two across on wide screens. Each column is a
// table cell, so the grid stacks safely when a client ignores the style.
func ProductGrid(items []Product) string {
	t := LightTokens()
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr>`)
	for i, p := range items {
		if i > 0 && i%2 == 0 {
			b.WriteString(`</tr><tr>`)
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		b.WriteString(`<td class="stack" width="50%" valign="top" style="padding:0 6px 16px;font-family:` + FontStack + `;">`)
		if IsSafeLinkValue(p.Image) {
			img := `<img src="` + Esc(strings.TrimSpace(p.Image)) + `" width="252" alt="` + Esc(name) + `" style="display:block;width:100%;max-width:252px;height:auto;border-radius:8px;">`
			if IsSafeLinkValue(p.URL) {
				img = `<a href="` + Esc(strings.TrimSpace(p.URL)) + `" style="text-decoration:none;">` + img + `</a>`
			}
			b.WriteString(img)
		}
		b.WriteString(`<div class="em-ink" style="padding-top:8px;font-size:13px;line-height:20px;color:` + t.Ink + `;">`)
		if IsSafeLinkValue(p.URL) {
			b.WriteString(`<a class="em-accent" href="` + Esc(strings.TrimSpace(p.URL)) + `" style="color:` + t.AccentInk + `;text-decoration:none;">` + Esc(name) + `</a>`)
		} else {
			b.WriteString(Esc(name))
		}
		if strings.TrimSpace(p.Note) != "" {
			b.WriteString(`<br><span class="em-muted" style="color:` + t.Muted + `;font-size:12px;">` + Esc(p.Note) + `</span>`)
		}
		if strings.TrimSpace(p.Price) != "" {
			b.WriteString(`<br><span class="em-inksoft" style="color:` + t.InkSoft + `;">` + Esc(p.Price) + `</span>`)
		}
		b.WriteString(`</div></td>`)
	}
	b.WriteString(`</tr></table>`)
	return cell(t, "8px", strings.TrimSpace(b.String()))
}

// DiscountCode renders a promotion code in a dashed soft box. The code is
// plain text, so a merchant can also read it in the text version.
func DiscountCode(code, note string) string {
	t := LightTokens()
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	inner := `<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center" class="em-line em-accentsoft" style="padding:16px;border:1px dashed ` + t.Line + `;border-radius:12px;background:` + t.AccentSoft + `;text-align:center;"><div class="em-muted" style="font-family:` + FontStack + `;font-size:12px;line-height:16px;color:` + t.Muted + `;">Use this code</div><div class="em-ink" style="font-family:` + FontStack + `;font-size:20px;line-height:28px;font-weight:700;letter-spacing:0.08em;color:` + t.Ink + `;">` + Esc(code) + `</div>`
	if strings.TrimSpace(note) != "" {
		inner += `<div class="em-inksoft" style="font-family:` + FontStack + `;font-size:12px;line-height:16px;color:` + t.InkSoft + `;">` + Esc(note) + `</div>`
	}
	inner += `</td></tr></table>`
	return cell(t, "12px", inner)
}

// Divider renders the hairline separator.
func Divider() string {
	t := LightTokens()
	return cell(t, "14px", `<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td class="em-line" style="border-top:1px solid `+t.Line+`;font-size:0;line-height:0;">&nbsp;</td></tr></table>`)
}

// Spacer renders empty vertical space, capped so a template cannot bury the
// real content under a tall blank gap.
func Spacer(height int) string {
	if height < 0 {
		height = 0
	}
	if height > 64 {
		height = 64
	}
	return `<tr><td style="height:` + fmt.Sprint(height) + `px;line-height:` + fmt.Sprint(height) + `px;font-size:0;">&nbsp;</td></tr>` + "\n"
}

// SocialLink is one labelled store link in the social row.
type SocialLink struct {
	Label string
	URL   string
}

// Social renders a centred row of safe links.
func Social(links []SocialLink) string {
	t := LightTokens()
	var parts []string
	for _, link := range links {
		if strings.TrimSpace(link.Label) == "" || !IsSafeLinkValue(link.URL) {
			continue
		}
		parts = append(parts, `<a class="em-accent" href="`+Esc(strings.TrimSpace(link.URL))+`" style="color:`+t.AccentInk+`;text-decoration:none;">`+Esc(link.Label)+`</a>`)
	}
	if len(parts) == 0 {
		return ""
	}
	return cell(t, "12px", `<p style="margin:0;font-family:`+FontStack+`;font-size:12px;line-height:16px;text-align:center;">`+strings.Join(parts, ` <span class="em-muted" style="color:`+t.Muted+`;">&middot;</span> `)+`</p>`)
}

// StoreDetails renders the sender name, address, website and support email
// as a small centred block. Empty values are skipped.
func StoreDetails(name, address, website, supportEmail string) string {
	t := LightTokens()
	var lines []string
	if strings.TrimSpace(name) != "" {
		lines = append(lines, `<div class="em-ink" style="color:`+t.Ink+`;font-weight:600;">`+Esc(name)+`</div>`)
	}
	if strings.TrimSpace(address) != "" {
		lines = append(lines, `<div>`+Esc(address)+`</div>`)
	}
	if IsSafeLinkValue(website) {
		lines = append(lines, `<div><a class="em-accent" href="`+Esc(strings.TrimSpace(website))+`" style="color:`+t.AccentInk+`;text-decoration:none;">`+Esc(website)+`</a></div>`)
	}
	if strings.TrimSpace(supportEmail) != "" {
		lines = append(lines, `<div>`+Esc(supportEmail)+`</div>`)
	}
	if len(lines) == 0 {
		return ""
	}
	return cell(t, "14px", `<div class="em-muted" style="font-family:`+FontStack+`;font-size:12px;line-height:18px;color:`+t.Muted+`;text-align:center;">`+strings.Join(lines, "")+`</div>`)
}

// Image renders one full-width image with alt text. Unsafe addresses are
// dropped so a broken or hostile source never reaches the inbox.
func Image(src, alt string) string {
	if !IsSafeLinkValue(src) {
		return ""
	}
	return cell(LightTokens(), "12px", `<img src="`+Esc(strings.TrimSpace(src))+`" alt="`+Esc(alt)+`" style="display:block;width:100%;max-width:536px;height:auto;border-radius:8px;">`)
}

// LogoBlock renders a store logo block inside a merchant template. It keeps
// the guarded placeholder form so the compiler can resolve the store logo.
func LogoBlock(logoURL, storeName string) string {
	t := LightTokens()
	name := strings.TrimSpace(storeName)
	if name == "" {
		name = "Biztika"
	}
	logo := strings.TrimSpace(logoURL)
	if strings.HasPrefix(logo, "{{") && strings.HasSuffix(logo, "}}") {
		return cell(t, "10px", `{{#if store.logo_url}}<img src="`+Esc(logo)+`" width="160" alt="{{store.name}}" style="display:block;border:0;max-width:160px;height:auto;">{{/if}}<span class="em-ink" style="font-family:`+FontStack+`;font-size:15px;font-weight:700;color:`+t.Ink+`;">`+Esc(name)+`</span>`)
	}
	if IsSafeURL(logo) {
		return cell(t, "10px", `<img src="`+Esc(logo)+`" width="160" alt="`+Esc(name)+`" style="display:block;border:0;max-width:160px;height:auto;">`)
	}
	return cell(t, "10px", `<span class="em-ink" style="font-family:`+FontStack+`;font-size:15px;font-weight:700;color:`+t.Ink+`;">`+Esc(name)+`</span>`)
}
