package email

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// tokenValue reads one CSS custom property from globals.css text. It returns
// "" when the property is not present.
func tokenValue(css, name string) string {
	match := regexp.MustCompile(`--` + regexp.QuoteMeta(name) + `\s*:\s*(#[0-9a-fA-F]{3,8})\s*;`).FindStringSubmatch(css)
	if len(match) < 2 {
		return ""
	}
	return strings.ToLower(match[1])
}

// TestTokensMatchGlobalsCSS fails when the email token copies drift from the
// app tokens in globals.css. The first block is light, the second is dark.
func TestTokensMatchGlobalsCSS(t *testing.T) {
	path := "../../../frontend/src/app/globals.css"
	// The test runs from the backend folder, so also try the repo layout.
	if _, err := os.Stat(path); err != nil {
		path = "../../../../frontend/src/app/globals.css"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("globals.css not found from %s: %v", path, err)
	}
	css := string(raw)
	darkAt := strings.Index(css, `[data-theme="dark"]`)
	if darkAt < 0 {
		t.Fatal("dark theme block not found in globals.css")
	}
	lightCSS, darkCSS := css[:darkAt], css[darkAt:]
	pairs := []struct {
		email string
		css   string
	}{
		{LightTokens().Canvas, "canvas"}, {LightTokens().Surface, "surface"},
		{LightTokens().Subtle, "subtle"}, {LightTokens().Line, "line"},
		{LightTokens().Ink, "ink"}, {LightTokens().InkSoft, "ink-soft"},
		{LightTokens().Muted, "muted"}, {LightTokens().Accent, "accent"},
		{LightTokens().AccentSoft, "accent-soft"}, {LightTokens().AccentInk, "accent-ink"},
		{LightTokens().OnAccent, "on-accent"},
		{LightTokens().Success, "success"}, {LightTokens().SuccessSoft, "success-soft"},
		{LightTokens().SuccessLine, "success-line"},
		{LightTokens().Warning, "warning"}, {LightTokens().WarningSoft, "warning-soft"},
		{LightTokens().WarningLine, "warning-line"},
		{LightTokens().Danger, "danger"}, {LightTokens().DangerSoft, "danger-soft"},
		{LightTokens().DangerLine, "danger-line"},
	}
	for _, pair := range pairs {
		if got := tokenValue(lightCSS, pair.css); got != strings.ToLower(pair.email) {
			t.Errorf("light --%s = %s, email token = %s", pair.css, got, pair.email)
		}
	}
	darkPairs := []struct {
		email string
		css   string
	}{
		{DarkTokens().Canvas, "canvas"}, {DarkTokens().Surface, "surface"},
		{DarkTokens().Line, "line"}, {DarkTokens().Ink, "ink"}, {DarkTokens().Accent, "accent"},
	}
	for _, pair := range darkPairs {
		if got := tokenValue(darkCSS, pair.css); got != strings.ToLower(pair.email) {
			t.Errorf("dark --%s = %s, email token = %s", pair.css, got, pair.email)
		}
	}
}
