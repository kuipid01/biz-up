package meta

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendTextPostsToMessagesEndpoint(t *testing.T) {
	var captured struct {
		path   string
		auth   string
		method string
		body   map[string]any
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		captured.auth = r.Header.Get("Authorization")
		captured.method = r.Method

		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured.body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"messaging_product":"whatsapp","messages":[{"id":"wamid.TEST123"}]}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())

	id, err := client.SendText(context.Background(), "123456", "EAAG-token", "+234 801 234 5678", "Hello there")
	if err != nil {
		t.Fatalf("SendText returned error: %v", err)
	}
	if id != "wamid.TEST123" {
		t.Fatalf("expected message id wamid.TEST123, got %q", id)
	}
	if captured.method != http.MethodPost {
		t.Errorf("expected POST, got %s", captured.method)
	}
	if captured.path != "/v21.0/123456/messages" {
		t.Errorf("unexpected path %s", captured.path)
	}
	if captured.auth != "Bearer EAAG-token" {
		t.Errorf("unexpected authorization header %q", captured.auth)
	}
	if captured.body["to"] != "2348012345678" {
		t.Errorf("recipient was not normalised: %v", captured.body["to"])
	}
	if captured.body["type"] != "text" {
		t.Errorf("expected type text, got %v", captured.body["type"])
	}
	text, _ := captured.body["text"].(map[string]any)
	if text["body"] != "Hello there" {
		t.Errorf("unexpected text body: %v", text)
	}
}

func TestSendTemplateBuildsBodyParameters(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.TPL"}]}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	if _, err := client.SendTemplate(context.Background(), "42", "token", "2348012345678", "order_update", "", []string{"Ada", "NGN 5,000"}); err != nil {
		t.Fatalf("SendTemplate returned error: %v", err)
	}

	if body["type"] != "template" {
		t.Fatalf("expected template type, got %v", body["type"])
	}
	template, _ := body["template"].(map[string]any)
	if template["name"] != "order_update" {
		t.Errorf("unexpected template name: %v", template["name"])
	}
	language, _ := template["language"].(map[string]any)
	if language["code"] != "en_US" {
		t.Errorf("expected default language en_US, got %v", language["code"])
	}
	components, _ := template["components"].([]any)
	if len(components) != 1 {
		t.Fatalf("expected one component, got %d", len(components))
	}
	component, _ := components[0].(map[string]any)
	parameters, _ := component["parameters"].([]any)
	if len(parameters) != 2 {
		t.Fatalf("expected two parameters, got %d", len(parameters))
	}
}

func TestPhoneNumberReturnsDisplayDetails(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"id":"123","display_phone_number":"+1 555 010 0000","verified_name":"Biztika Test","quality_rating":"GREEN"}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	details, err := client.PhoneNumber(context.Background(), "123", "token")
	if err != nil {
		t.Fatalf("PhoneNumber returned error: %v", err)
	}
	if details.DisplayPhoneNumber != "+1 555 010 0000" {
		t.Errorf("unexpected display number %q", details.DisplayPhoneNumber)
	}
	if details.VerifiedName != "Biztika Test" {
		t.Errorf("unexpected verified name %q", details.VerifiedName)
	}
	if !strings.Contains(path, "fields=display_phone_number") {
		t.Errorf("expected fields query, got %s", path)
	}
}

func TestAPIErrorIncludesGraphDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"(#100) Invalid parameter","type":"OAuthException","code":100,"error_data":{"details":"Missing phone number"},"fbtrace_id":"abc"}}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	_, err := client.SendText(context.Background(), "123", "token", "2348012345678", "hi")
	if err == nil {
		t.Fatal("expected error")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.Code != 100 {
		t.Errorf("expected code 100, got %d", apiErr.Code)
	}
	if !strings.Contains(apiErr.Error(), "Missing phone number") {
		t.Errorf("expected details in error, got %s", apiErr.Error())
	}
}

func TestDownloadMediaUsesBearerToken(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("jpeg-bytes"))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	data, contentType, err := client.DownloadMedia(context.Background(), server.URL+"/media", "secret")
	if err != nil {
		t.Fatalf("DownloadMedia returned error: %v", err)
	}
	if string(data) != "jpeg-bytes" {
		t.Errorf("unexpected media bytes %q", string(data))
	}
	if contentType != "image/jpeg" {
		t.Errorf("unexpected content type %q", contentType)
	}
	if auth != "Bearer secret" {
		t.Errorf("unexpected auth header %q", auth)
	}
}

func TestExchangeCodeUsesAppCredentialsServerSide(t *testing.T) {
	var gotQuery map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/oauth/access_token" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		gotQuery = map[string]string{
			"client_id":     r.URL.Query().Get("client_id"),
			"client_secret": r.URL.Query().Get("client_secret"),
			"code":          r.URL.Query().Get("code"),
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("token exchange must not send a bearer token")
		}
		_, _ = w.Write([]byte(`{"access_token":"EAAG-business-token","token_type":"bearer","expires_in":5184000}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	token, err := client.ExchangeCode(context.Background(), "app-id", "app-secret", "one-time-code")
	if err != nil {
		t.Fatalf("ExchangeCode returned error: %v", err)
	}
	if token.AccessToken != "EAAG-business-token" {
		t.Fatalf("unexpected token %q", token.AccessToken)
	}
	if gotQuery["client_id"] != "app-id" || gotQuery["client_secret"] != "app-secret" || gotQuery["code"] != "one-time-code" {
		t.Fatalf("unexpected query %v", gotQuery)
	}
}

func TestExchangeCodeRequiresCode(t *testing.T) {
	client := NewClientWithBaseURL("https://graph.example.test", "v21.0", nil)
	if _, err := client.ExchangeCode(context.Background(), "app-id", "secret", " "); err == nil {
		t.Fatal("expected an error for an empty code")
	}
}

func TestSubscribeAppPostsToWABA(t *testing.T) {
	var method, path, auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	if err := client.SubscribeApp(context.Background(), "waba-1", "EAAG-business-token"); err != nil {
		t.Fatalf("SubscribeApp returned error: %v", err)
	}
	if method != http.MethodPost || path != "/v21.0/waba-1/subscribed_apps" {
		t.Fatalf("unexpected request %s %s", method, path)
	}
	if auth != "Bearer EAAG-business-token" {
		t.Fatalf("unexpected authorization header %q", auth)
	}
}

func TestRegisterPhoneNumberPostsPIN(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/999/register" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	if err := client.RegisterPhoneNumber(context.Background(), "999", "token", "123456"); err != nil {
		t.Fatalf("RegisterPhoneNumber returned error: %v", err)
	}
	if body["messaging_product"] != "whatsapp" || body["pin"] != "123456" {
		t.Fatalf("unexpected body %v", body)
	}
}

func TestRegisterPhoneNumberRejectsNonSixDigitPIN(t *testing.T) {
	client := NewClientWithBaseURL("https://graph.example.test", "v21.0", nil)
	if err := client.RegisterPhoneNumber(context.Background(), "999", "token", "12ab"); err == nil {
		t.Fatal("expected an error for a non-numeric pin")
	}
}

func TestRefreshTokenExchangesCurrentToken(t *testing.T) {
	var query map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/oauth/access_token" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		query = map[string]string{
			"grant_type":        r.URL.Query().Get("grant_type"),
			"fb_exchange_token": r.URL.Query().Get("fb_exchange_token"),
			"set_60":            r.URL.Query().Get("set_token_expires_in_60_days"),
		}
		_, _ = w.Write([]byte(`{"access_token":"EAAG-renewed","expires_in":5184000}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	token, err := client.RefreshToken(context.Background(), "app-id", "app-secret", "EAAG-current")
	if err != nil {
		t.Fatalf("RefreshToken returned error: %v", err)
	}
	if token.AccessToken != "EAAG-renewed" || token.ExpiresIn != 5184000 {
		t.Fatalf("unexpected token %+v", token)
	}
	if query["grant_type"] != "fb_exchange_token" || query["fb_exchange_token"] != "EAAG-current" || query["set_60"] != "true" {
		t.Fatalf("unexpected query %v", query)
	}
}

func TestRefreshTokenRetriesWithoutSixtyDayFlag(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("set_token_expires_in_60_days") != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid parameter","type":"OAuthException","code":100}}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"EAAG-renewed"}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	token, err := client.RefreshToken(context.Background(), "app-id", "app-secret", "EAAG-current")
	if err != nil {
		t.Fatalf("RefreshToken returned error: %v", err)
	}
	if calls != 2 || token.AccessToken != "EAAG-renewed" {
		t.Fatalf("expected fallback retry, calls=%d token=%+v", calls, token)
	}
}

func TestSendInteractiveButtonsBuildsPayload(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/777/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.BTN"}]}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	id, err := client.SendInteractive(context.Background(), "777", "token", "+2348012345678", &InteractiveMessage{
		Type:   "buttons",
		Body:   "What would you like to do?",
		Header: "Order options",
		Footer: "Reply with a button",
		Buttons: []InteractiveButton{
			{ID: "track", Title: "Track order"},
			{ID: "cancel", Title: "Cancel"},
		},
	})
	if err != nil {
		t.Fatalf("SendInteractive returned error: %v", err)
	}
	if id != "wamid.BTN" {
		t.Fatalf("unexpected message id %q", id)
	}
	if body["type"] != "interactive" {
		t.Fatalf("expected interactive type, got %v", body["type"])
	}
	interactive, _ := body["interactive"].(map[string]any)
	if interactive["type"] != "button" {
		t.Fatalf("expected button interactive type, got %v", interactive["type"])
	}
	interactiveBody, _ := interactive["body"].(map[string]any)
	if interactiveBody["text"] != "What would you like to do?" {
		t.Errorf("unexpected body %v", interactiveBody)
	}
	header, _ := interactive["header"].(map[string]any)
	if header["type"] != "text" || header["text"] != "Order options" {
		t.Errorf("unexpected header %v", header)
	}
	action, _ := interactive["action"].(map[string]any)
	buttons, _ := action["buttons"].([]any)
	if len(buttons) != 2 {
		t.Fatalf("expected two buttons, got %d", len(buttons))
	}
	first, _ := buttons[0].(map[string]any)
	reply, _ := first["reply"].(map[string]any)
	if first["type"] != "reply" || reply["id"] != "track" || reply["title"] != "Track order" {
		t.Errorf("unexpected first button %v", first)
	}
}

func TestSendInteractiveListBuildsPayload(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.LIST"}]}`))
	}))
	defer server.Close()

	client := NewClientWithBaseURL(server.URL, "v21.0", server.Client())
	if _, err := client.SendInteractive(context.Background(), "777", "token", "2348012345678", &InteractiveMessage{
		Type:       "list",
		Body:       "Choose a delivery option",
		ButtonText: "View options",
		Sections: []InteractiveSection{
			{
				Title: "Delivery",
				Rows: []InteractiveRow{
					{ID: "pickup", Title: "Pickup", Description: "Collect at the store"},
					{ID: "dropoff", Title: "Delivery", Description: "Send to my address"},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SendInteractive returned error: %v", err)
	}

	interactive, _ := body["interactive"].(map[string]any)
	if interactive["type"] != "list" {
		t.Fatalf("expected list interactive type, got %v", interactive["type"])
	}
	action, _ := interactive["action"].(map[string]any)
	if action["button"] != "View options" {
		t.Errorf("unexpected list button %v", action["button"])
	}
	sections, _ := action["sections"].([]any)
	if len(sections) != 1 {
		t.Fatalf("expected one section, got %d", len(sections))
	}
	section, _ := sections[0].(map[string]any)
	rows, _ := section["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("expected two rows, got %d", len(rows))
	}
	first, _ := rows[0].(map[string]any)
	if first["id"] != "pickup" || first["title"] != "Pickup" {
		t.Errorf("unexpected first row %v", first)
	}
}

func TestSendInteractiveRejectsInvalidShapes(t *testing.T) {
	client := NewClientWithBaseURL("https://graph.example.test", "v21.0", nil)
	cases := []struct {
		name    string
		message *InteractiveMessage
	}{
		{name: "nil", message: nil},
		{name: "missing body", message: &InteractiveMessage{Type: "buttons"}},
		{name: "unknown type", message: &InteractiveMessage{Type: "carousel", Body: "hi"}},
		{name: "too many buttons", message: &InteractiveMessage{Type: "buttons", Body: "hi", Buttons: []InteractiveButton{
			{ID: "1", Title: "One"}, {ID: "2", Title: "Two"}, {ID: "3", Title: "Three"}, {ID: "4", Title: "Four"},
		}}},
		{name: "long button title", message: &InteractiveMessage{Type: "buttons", Body: "hi", Buttons: []InteractiveButton{{ID: "1", Title: "This title is far too long"}}}},
		{name: "list without sections", message: &InteractiveMessage{Type: "list", Body: "hi", ButtonText: "Open"}},
		{name: "list without button text", message: &InteractiveMessage{Type: "list", Body: "hi", Sections: []InteractiveSection{{Rows: []InteractiveRow{{ID: "a", Title: "A"}}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.SendInteractive(context.Background(), "1", "token", "2348012345678", tc.message); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestIsTokenError(t *testing.T) {
	if !IsTokenError(&APIError{Code: 190}) {
		t.Fatal("code 190 must be a token error")
	}
	if !IsTokenError(&APIError{Type: "OAuthException"}) {
		t.Fatal("OAuthException must be a token error")
	}
	if IsTokenError(&APIError{Code: 100}) {
		t.Fatal("code 100 is not a token error")
	}
	if IsTokenError(nil) {
		t.Fatal("nil is not a token error")
	}
}
