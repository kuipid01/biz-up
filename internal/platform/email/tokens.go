package email

// Tokens are the email colour values. They are literal copies of the app
// tokens in frontend/src/app/globals.css, because email clients cannot read
// that file. tokens_test.go parses that file and fails when the two drift.
//
// Every function in this file is commented, per project rules.
type Tokens struct {
	Canvas      string
	Surface     string
	Subtle      string
	Line        string
	Ink         string
	InkSoft     string
	Muted       string
	Accent      string
	AccentHover string
	AccentSoft  string
	AccentInk   string
	OnAccent    string
	Success     string
	SuccessSoft string
	SuccessLine string
	Warning     string
	WarningSoft string
	WarningLine string
	Danger      string
	DangerSoft  string
	DangerLine  string
	Info        string
	InfoSoft    string
	InfoLine    string
}

// LightTokens returns the light email colours, copied from the light token
// block in globals.css.
func LightTokens() Tokens {
	return Tokens{
		Canvas: "#f6f1e8", Surface: "#ffffff", Subtle: "#eee7da", Line: "#e2d9c8",
		Ink: "#1c1b19", InkSoft: "#4b463e", Muted: "#665f54",
		Accent: "#0b7a3b", AccentHover: "#086530", AccentSoft: "#e3f0df", AccentInk: "#075a2b", OnAccent: "#ffffff",
		Success: "#0b6b43", SuccessSoft: "#e3f3eb", SuccessLine: "#b5dec7",
		Warning: "#8a4b00", WarningSoft: "#fbefd9", WarningLine: "#ebcb93",
		Danger: "#b3261e", DangerSoft: "#fce9e7", DangerLine: "#f0bdb8",
		Info: "#1b5496", InfoSoft: "#e5effa", InfoLine: "#b4cde8",
	}
}

// DarkTokens returns the dark email colours, copied from the dark token
// block in globals.css.
func DarkTokens() Tokens {
	return Tokens{
		Canvas: "#0f0e0b", Surface: "#17150f", Subtle: "#201d16", Line: "#2d2920",
		Ink: "#f3eee4", InkSoft: "#c9c2b4", Muted: "#9a9384",
		Accent: "#3fbf7f", AccentHover: "#5dd598", AccentSoft: "#12291c", AccentInk: "#7fdda8", OnAccent: "#04130b",
		Success: "#4fd08f", SuccessSoft: "#0f2a1f", SuccessLine: "#1d5239",
		Warning: "#f2b24c", WarningSoft: "#2e2210", WarningLine: "#5a431a",
		Danger: "#ff8a80", DangerSoft: "#331616", DangerLine: "#6a2a27",
		Info: "#7db4f5", InfoSoft: "#11243b", InfoLine: "#25476f",
	}
}

// Pair holds a tone colour with its soft background and border line. Name
// is the CSS tone name ("success", "warning", "danger", "info") so the
// dark-mode style block can override the light inline colours.
type Pair struct {
	Name string
	Fg   string
	Soft string
	Line string
}

// SuccessPair returns the success tone pair for a token set.
func SuccessPair(t Tokens) Pair {
	return Pair{Name: "success", Fg: t.Success, Soft: t.SuccessSoft, Line: t.SuccessLine}
}

// WarningPair returns the warning tone pair for a token set.
func WarningPair(t Tokens) Pair {
	return Pair{Name: "warning", Fg: t.Warning, Soft: t.WarningSoft, Line: t.WarningLine}
}

// DangerPair returns the danger tone pair for a token set.
func DangerPair(t Tokens) Pair {
	return Pair{Name: "danger", Fg: t.Danger, Soft: t.DangerSoft, Line: t.DangerLine}
}

// InfoPair returns the info tone pair for a token set.
func InfoPair(t Tokens) Pair {
	return Pair{Name: "info", Fg: t.Info, Soft: t.InfoSoft, Line: t.InfoLine}
}

// FontStack is the email font stack: IBM Plex Sans first, then safe system
// fonts. Email clients cannot load the app web font, so this is the closest
// safe equivalent.
const FontStack = "'IBM Plex Sans',-apple-system,'Segoe UI',Arial,sans-serif"

// SerifStack is used only for a short accent word, never for body text.
const SerifStack = "Georgia,'Times New Roman',serif"

// CSS returns the style block for a rendered email. It sets the light colours
// as classes and overrides them under prefers-color-scheme: dark. Clients
// that ignore the style block still get the light inline colours, which stay
// readable on their forced dark canvas because the card is near-white.
func CSS(t Tokens) string {
	d := DarkTokens()
	return `<style>
:root{color-scheme:light dark;}
body{margin:0;padding:0;background:` + t.Canvas + `;}
table{border-collapse:collapse;}
img{border:0;outline:none;text-decoration:none;-ms-interpolation-mode:bicubic;}
.em-canvas{background:` + t.Canvas + ` !important;}
.em-surface{background:` + t.Surface + ` !important;}
.em-subtle{background:` + t.Subtle + ` !important;}
.em-line{border-color:` + t.Line + ` !important;}
.em-ink{color:` + t.Ink + ` !important;}
.em-inksoft{color:` + t.InkSoft + ` !important;}
.em-muted{color:` + t.Muted + ` !important;}
.em-accent{color:` + t.AccentInk + ` !important;}
.em-accentsoft{background:` + t.AccentSoft + ` !important;}
.em-btn{background:` + t.Ink + ` !important;color:` + t.Canvas + ` !important;}
.em-success{color:` + t.Success + ` !important;}
.em-success-soft{background:` + t.SuccessSoft + ` !important;}
.em-success-line{border-color:` + t.SuccessLine + ` !important;}
.em-warning{color:` + t.Warning + ` !important;}
.em-warning-soft{background:` + t.WarningSoft + ` !important;}
.em-warning-line{border-color:` + t.WarningLine + ` !important;}
.em-danger{color:` + t.Danger + ` !important;}
.em-danger-soft{background:` + t.DangerSoft + ` !important;}
.em-danger-line{border-color:` + t.DangerLine + ` !important;}
.em-info{color:` + t.Info + ` !important;}
.em-info-soft{background:` + t.InfoSoft + ` !important;}
.em-info-line{border-color:` + t.InfoLine + ` !important;}
@media only screen and (max-width:620px){
.container{width:100% !important;}
.px{padding-left:20px !important;padding-right:20px !important;}
.stack{display:block !important;width:100% !important;}
.mobile-center{text-align:center !important;}
}
@media (prefers-color-scheme:dark){
body{background:` + d.Canvas + ` !important;}
.em-canvas{background:` + d.Canvas + ` !important;}
.em-surface{background:` + d.Surface + ` !important;}
.em-subtle{background:` + d.Subtle + ` !important;}
.em-line{border-color:` + d.Line + ` !important;}
.em-ink{color:` + d.Ink + ` !important;}
.em-inksoft{color:` + d.InkSoft + ` !important;}
.em-muted{color:` + d.Muted + ` !important;}
.em-accent{color:` + d.AccentInk + ` !important;}
.em-accentsoft{background:` + d.AccentSoft + ` !important;}
.em-btn{background:` + d.Ink + ` !important;color:` + d.Canvas + ` !important;}
.em-success{color:` + d.Success + ` !important;}
.em-success-soft{background:` + d.SuccessSoft + ` !important;}
.em-success-line{border-color:` + d.SuccessLine + ` !important;}
.em-warning{color:` + d.Warning + ` !important;}
.em-warning-soft{background:` + d.WarningSoft + ` !important;}
.em-warning-line{border-color:` + d.WarningLine + ` !important;}
.em-danger{color:` + d.Danger + ` !important;}
.em-danger-soft{background:` + d.DangerSoft + ` !important;}
.em-danger-line{border-color:` + d.DangerLine + ` !important;}
.em-info{color:` + d.Info + ` !important;}
.em-info-soft{background:` + d.InfoSoft + ` !important;}
.em-info-line{border-color:` + d.InfoLine + ` !important;}
.em-logo-light{display:none !important;}
.em-logo-dark{display:block !important;}
}
.em-logo-dark{display:none;}
</style>`
}
