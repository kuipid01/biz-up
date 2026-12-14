package email

import (
	"html"
	"net/url"
	"strings"
)

// Brand holds the platform identity every email shares: the Biztika site
// address and the two logo image addresses (light and dark). It is set once
// at startup from configuration, following the same pattern as the Paystack
// base URL. When no logo address is set, emails show the word Biztika as
// plain text so they never reference a broken image.
type Brand struct {
	SiteURL     string
	LogoURL     string
	LogoDarkURL string
}

var brand Brand

// ConfigureBrand sets the platform identity used by every rendered email.
// Call it once during startup, before any mail is sent.
func ConfigureBrand(b Brand) {
	brand = Brand{
		SiteURL:     strings.TrimRight(strings.TrimSpace(b.SiteURL), "/"),
		LogoURL:     strings.TrimSpace(b.LogoURL),
		LogoDarkURL: strings.TrimSpace(b.LogoDarkURL),
	}
}

// CurrentBrand returns the configured platform identity.
func CurrentBrand() Brand { return brand }

// IsSafeURL reports whether value is an absolute http or https web address
// with no spaces or control characters. Email content may link and load
// images only from such addresses.
func IsSafeURL(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t\r\n\"'<>") {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

// IsSafeLinkValue reports whether value may be used in an href or src while
// a template is still being compiled. Besides a safe absolute address, a
// registered variable placeholder such as {{links.order_url}} is allowed;
// the compiler resolves it before the email is sent and the final send path
// re-checks the resolved address.
func IsSafeLinkValue(value string) bool {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "{{") && strings.HasSuffix(value, "}}") {
		return true
	}
	return IsSafeURL(value)
}

// Esc escapes text for HTML content and attributes.
func Esc(value string) string { return html.EscapeString(value) }

// EscText escapes text for a text node. The apostrophe stays readable:
// html.EscapeString turns it into &#39;, which some inboxes show raw.
func EscText(value string) string {
	return strings.ReplaceAll(html.EscapeString(value), "&#39;", "'")
}

// DocumentInput describes one complete email document. Sections are HTML
// fragments produced by the component helpers in this package, never raw
// merchant markup.
type DocumentInput struct {
	// StoreKind leads with the store name or logo. Platform emails lead with
	// the Biztika logo. Store emails carry a small Biztika footer line.
	StoreKind bool
	StoreName string
	// StoreLogoURL is the store logo address, or a {{store.logo_url}}
	// placeholder while an Email Studio template is being compiled.
	StoreLogoURL string
	// Title is the document title (the store name, or Biztika).
	Title string
	// Preheader is the hidden inbox preview line.
	Preheader string
	// Sections are the body rows, top to bottom.
	Sections []string
	// FooterNote is one plain line above the footer, for example why the
	// recipient received this email.
	FooterNote string
	// FooterAddress is the sender address line, shown when set.
	FooterAddress string
	// UnsubscribeURL adds a system unsubscribe line when it is a safe
	// absolute address. It is used for marketing mail only.
	UnsubscribeURL string
}

// logoAlt is the alternative text every Biztika logo carries.
const logoAlt = "Biztika"

// platformLogoHTML renders the Biztika logo for the email header. When a
// logo address is configured it links to the Biztika site; otherwise it
// falls back to the word Biztika in bold text.
func platformLogoHTML(t Tokens) string {
	b := brand
	word := `<span class="em-ink" style="font-family:` + FontStack + `;font-size:17px;font-weight:700;color:` + t.Ink + `;">Biztika</span>`
	if !IsSafeURL(b.LogoURL) {
		return word
	}
	img := `<img class="em-logo-light" src="` + Esc(b.LogoURL) + `" width="144" height="28" alt="` + logoAlt + `" style="display:block;border:0;max-width:144px;height:auto;">`
	// The dark variant only shows where the client honours the dark media
	// query. Everywhere else the light logo shows on the near-white card.
	if IsSafeURL(b.LogoDarkURL) {
		img += `<img class="em-logo-dark" src="` + Esc(b.LogoDarkURL) + `" width="144" height="28" alt="` + logoAlt + `" style="display:none;border:0;max-width:144px;height:auto;">`
	}
	if IsSafeURL(b.SiteURL) {
		return `<a href="` + Esc(b.SiteURL) + `" style="text-decoration:none;">` + img + `</a>`
	}
	return img
}

// platformLogoSmallHTML renders the small Biztika logo used in store email
// footers, with the same text fallback as the header logo.
func platformLogoSmallHTML(t Tokens) string {
	b := brand
	if !IsSafeURL(b.LogoURL) {
		return `<span style="font-family:` + FontStack + `;font-size:12px;font-weight:700;color:` + t.Ink + `;">Biztika</span>`
	}
	img := `<img class="em-logo-light" src="` + Esc(b.LogoURL) + `" width="72" height="14" alt="` + logoAlt + `" style="display:inline-block;vertical-align:middle;border:0;max-width:72px;height:auto;">`
	if IsSafeURL(b.LogoDarkURL) {
		img += `<img class="em-logo-dark" src="` + Esc(b.LogoDarkURL) + `" width="72" height="14" alt="` + logoAlt + `" style="display:none;vertical-align:middle;border:0;max-width:72px;height:auto;">`
	}
	if IsSafeURL(b.SiteURL) {
		return `<a href="` + Esc(b.SiteURL) + `" style="text-decoration:none;">` + img + `</a>`
	}
	return img
}

// storeHeaderHTML renders the leading header for a store email: the store
// logo when one is set, otherwise the store name in bold. A template
// placeholder for the logo keeps the guarded image form.
func storeHeaderHTML(t Tokens, in DocumentInput) string {
	name := strings.TrimSpace(in.StoreName)
	if name == "" {
		name = "Biztika"
	}
	logo := strings.TrimSpace(in.StoreLogoURL)
	if strings.HasPrefix(logo, "{{") && strings.HasSuffix(logo, "}}") {
		return `{{#if store.logo_url}}<img src="` + Esc(logo) + `" width="160" alt="{{store.name}}" style="display:block;border:0;max-width:160px;height:auto;">{{else}}<span class="em-ink" style="font-family:` + FontStack + `;font-size:18px;font-weight:700;color:` + t.Ink + `;">` + EscText(name) + `</span>{{/if}}`
	}
	if IsSafeURL(logo) {
		return `<img src="` + Esc(logo) + `" width="160" alt="` + EscText(name) + `" style="display:block;border:0;max-width:160px;height:auto;">`
	}
	return `<span class="em-ink" style="font-family:` + FontStack + `;font-size:18px;font-weight:700;color:` + t.Ink + `;">` + EscText(name) + `</span>`
}

// footerHTML renders the shared footer: the sender address when set, the
// reason line, the Biztika credit for store mail, and the system
// unsubscribe line for marketing mail.
func footerHTML(t Tokens, in DocumentInput) string {
	var lines []string
	if strings.TrimSpace(in.FooterAddress) != "" {
		lines = append(lines, `<div>`+EscText(in.FooterAddress)+`</div>`)
	}
	if strings.TrimSpace(in.FooterNote) != "" {
		lines = append(lines, `<div>`+EscText(in.FooterNote)+`</div>`)
	}
	if in.StoreKind {
		lines = append(lines, `<div>Sent with `+platformLogoSmallHTML(t)+`</div>`)
	}
	if IsSafeLinkValue(in.UnsubscribeURL) {
		lines = append(lines, `<div><a class="em-accent" href="`+Esc(in.UnsubscribeURL)+`" style="color:`+t.AccentInk+`;text-decoration:underline;">Unsubscribe</a></div>`)
	}
	if len(lines) == 0 {
		return ""
	}
	return `<tr><td class="px em-muted" style="padding:18px 32px 26px;font-family:` + FontStack + `;font-size:12px;line-height:1.7;color:` + t.Muted + `;text-align:center;">` + strings.Join(lines, "") + `</td></tr>`
}

// Document renders one complete email: cream canvas, one white card with a
// hairline border and 16px corners, the header, the given sections, and the
// footer. It is table based with inline styles so stripped styling in an
// inbox still leaves a readable light email.
func Document(in DocumentInput) string {
	t := LightTokens()
	title := strings.TrimSpace(in.Title)
	if title == "" {
		if in.StoreKind && strings.TrimSpace(in.StoreName) != "" {
			title = in.StoreName
		} else {
			title = "Biztika"
		}
	}
	var header string
	if in.StoreKind {
		header = storeHeaderHTML(t, in)
	} else {
		header = platformLogoHTML(t)
	}
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<meta name=\"color-scheme\" content=\"light dark\">\n<title>" + Esc(title) + "</title>\n")
	b.WriteString(CSS(t))
	b.WriteString("\n</head>\n<body class=\"em-canvas\" style=\"margin:0;padding:0;background:" + t.Canvas + ";\">\n")
	if strings.TrimSpace(in.Preheader) != "" {
		b.WriteString(`<div style="display:none;max-height:0;overflow:hidden;opacity:0;" aria-hidden="true">` + Esc(in.Preheader) + `</div>` + "\n")
	}
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="em-canvas" style="background:` + t.Canvas + `;"><tr><td align="center" style="padding:24px 12px;">` + "\n")
	b.WriteString(`<table role="presentation" class="container em-surface" width="600" cellpadding="0" cellspacing="0" style="width:600px;max-width:600px;background:` + t.Surface + `;border:1px solid ` + t.Line + `;border-radius:16px;overflow:hidden;">` + "\n")
	b.WriteString(`<tr><td class="px" style="padding:28px 32px 4px;font-family:` + FontStack + `;">` + header + "</td></tr>\n")
	for _, section := range in.Sections {
		b.WriteString(section)
		if !strings.HasSuffix(section, "\n") {
			b.WriteString("\n")
		}
	}
	b.WriteString("</table>\n")
	b.WriteString(`<table role="presentation" width="600" cellpadding="0" cellspacing="0" style="width:600px;max-width:600px;">` + "\n")
	if f := footerHTML(t, in); f != "" {
		b.WriteString(f + "\n")
	}
	b.WriteString("</table>\n</td></tr></table>\n</body>\n</html>")
	return b.String()
}

// TextInput describes the plain-text body that accompanies an HTML email.
// Links are listed in full so the text version never loses an address.
type TextInput struct {
	Heading        string
	Paragraphs     []string
	KeyValues      []KeyValue
	Code           string
	Links          []TextLink
	FooterNote     string
	FooterAddress  string
	UnsubscribeURL string
}

// TextLink is one labelled absolute link for the plain-text body.
type TextLink struct {
	Label string
	URL   string
}

// TextDocument renders the plain-text version of an email, with the same
// heading, paragraphs, values, code and links as the HTML version.
func TextDocument(in TextInput) string {
	var lines []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			lines = append(lines, value)
		}
	}
	add(in.Heading)
	for _, paragraph := range in.Paragraphs {
		add(paragraph)
	}
	for _, kv := range in.KeyValues {
		if strings.TrimSpace(kv.Label) != "" && strings.TrimSpace(kv.Value) != "" {
			lines = append(lines, kv.Label+": "+kv.Value)
		}
	}
	if strings.TrimSpace(in.Code) != "" {
		lines = append(lines, "Code: "+strings.TrimSpace(in.Code))
	}
	for _, link := range in.Links {
		if IsSafeURL(link.URL) {
			label := strings.TrimSpace(link.Label)
			if label != "" {
				lines = append(lines, label+": "+link.URL)
			} else {
				lines = append(lines, link.URL)
			}
		}
	}
	add(in.FooterAddress)
	add(in.FooterNote)
	if IsSafeURL(in.UnsubscribeURL) {
		lines = append(lines, "Unsubscribe: "+in.UnsubscribeURL)
	}
	return strings.Join(lines, "\n\n")
}
