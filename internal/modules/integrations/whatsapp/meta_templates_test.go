package whatsapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

// TestEnsureBiztikaTemplatesCreatesMissing proves auto-create: with no
// templates on the account, Biztika creates all four on the store WABA
// with the store token, in UTILITY category, en_US, with example values.
func TestEnsureBiztikaTemplatesCreatesMissing(t *testing.T) {
	created := []meta.CreateTemplateRequest{}
	posts := 0
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/message_templates"):
			if r.Header.Get("Authorization") != "Bearer EAAG-store-token" {
				t.Errorf("list used wrong token %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/message_templates"):
			posts++
			var req meta.CreateTemplateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode create: %v", err)
			}
			created = append(created, req)
			_, _ = w.Write([]byte(`{"id":"tpl-` + req.Name + `","status":"PENDING","category":"UTILITY"}`))
		default:
			t.Errorf("unexpected Meta request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	service := newTestService(newMockRepository(), nil, client)
	service.EnsureBiztikaTemplates(context.Background(), testWABAID, "EAAG-store-token")

	if posts != 4 || len(created) != 4 {
		t.Fatalf("created %d templates, want 4", len(created))
	}
	names := map[string]bool{}
	for _, req := range created {
		names[req.Name] = true
		if req.Category != "UTILITY" || req.Language != "en_US" {
			t.Errorf("template %s category/language = %q/%q", req.Name, req.Category, req.Language)
		}
		if len(req.Components) != 1 || req.Components[0].Type != "BODY" {
			t.Errorf("template %s components = %+v", req.Name, req.Components)
			continue
		}
		body := req.Components[0]
		for _, slot := range []string{"{{1}}", "{{2}}", "{{3}}", "{{4}}"} {
			if !strings.Contains(body.Text, slot) {
				t.Errorf("template %s body missing %s: %q", req.Name, slot, body.Text)
			}
		}
		if body.Example == nil || len(body.Example.BodyText) != 1 || len(body.Example.BodyText[0]) != 4 {
			t.Errorf("template %s missing 4 example values: %+v", req.Name, body.Example)
		}
	}
	for _, want := range []string{"order_confirmed", "delivery_update", "payment_reminder", "abandoned_cart"} {
		if !names[want] {
			t.Errorf("missing auto-created template %q", want)
		}
	}
}

// TestEnsureBiztikaTemplatesSkipsExisting proves a re-signup does not
// duplicate templates the store already has, and a duplicate refusal from
// Meta also counts as success (the create is idempotent in effect).
func TestEnsureBiztikaTemplatesSkipsExisting(t *testing.T) {
	posts := 0
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/message_templates"):
			_, _ = w.Write([]byte(`{"data":[
				{"id":"1","name":"order_confirmed","status":"APPROVED","category":"UTILITY","language":"en_US"},
				{"id":"2","name":"delivery_update","status":"APPROVED","category":"UTILITY","language":"en_US"},
				{"id":"3","name":"payment_reminder","status":"APPROVED","category":"UTILITY","language":"en_US"},
				{"id":"4","name":"abandoned_cart","status":"APPROVED","category":"UTILITY","language":"en_US"}
			]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/message_templates"):
			posts++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Template already exists","code":100}}`))
		default:
			t.Errorf("unexpected Meta request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	service := newTestService(newMockRepository(), nil, client)
	service.EnsureBiztikaTemplates(context.Background(), testWABAID, "EAAG-store-token")
	if posts != 0 {
		t.Fatalf("existing templates must not be re-created, got %d posts", posts)
	}
}

// TestEnsureBiztikaTemplatesNeverFailsSignup proves a Meta outage on the
// template calls is logged and swallowed: the function returns normally so
// the signup path that calls it in the background stays unaffected.
func TestEnsureBiztikaTemplatesNeverFailsSignup(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom","code":1}}`))
	})
	service := newTestService(newMockRepository(), nil, client)
	// Must not panic and must not block on retries.
	service.EnsureBiztikaTemplates(context.Background(), testWABAID, "EAAG-store-token")
}

// TestManualConnectStillSucceedsWhenTemplateEndpointDown proves the
// background hook does not change the manual-connect result.
func TestManualConnectStillSucceedsWhenTemplateEndpointDown(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/phone_numbers"):
			_, _ = w.Write([]byte(wabaPhoneNumbersPayload("123456")))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/subscribed_apps"):
			_, _ = w.Write([]byte(`{"success":true}`))
		case strings.HasSuffix(r.URL.Path, "/message_templates"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"boom","code":1}}`))
		default:
			t.Errorf("unexpected Meta request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")

	resp, err := service.ConnectMetaManual(context.Background(), ConnectMetaManualRequest{
		BusinessID: uuid.New(), AccessToken: "EAAG-dev-token", WABAID: testWABAID, PhoneNumberID: "123456",
	})
	if err != nil {
		t.Fatalf("manual connect must succeed despite template endpoint down: %v", err)
	}
	if resp == nil || resp.ConnectionID == uuid.Nil {
		t.Fatal("manual connect must return a connection")
	}
}

// TestMetaStatusIncludesTemplateStatuses proves the settings feed: each of
// the four Biztika templates reports its Meta status, a missing one reads
// MISSING, and a Meta list failure still returns a full MISSING list
// instead of an error (settings must load).
func TestMetaStatusIncludesTemplateStatuses(t *testing.T) {
	makeService := func(handler func(http.ResponseWriter, *http.Request)) (*Service, *mockRepository, uuid.UUID) {
		client := newMetaClientForTest(t, handler)
		repo := newMockRepository()
		service := newTestService(repo, nil, client)
		service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")
		businessID := uuid.New()
		conn := &models.ChannelConnection{
			ID: uuid.New(), BusinessID: businessID, ChannelType: models.ChannelTypeWhatsApp,
			Provider: ProviderMetaCloud, PhoneNumber: "+2348012345678", PhoneNumberID: "123456",
			BusinessAccountID: testWABAID, Status: models.ChannelConnectionStatusConnected,
			Metadata: models.JSONB(`{"waba_id":"` + testWABAID + `"}`),
		}
		repo.connections[conn.ID] = conn
		// newTestService already installed the test encryptor, so
		// storeMetaToken encrypts exactly as production does.
		if err := service.storeMetaToken(context.Background(), conn.ID, "EAAG-store-token"); err != nil {
			t.Fatalf("store token: %v", err)
		}
		return service, repo, businessID
	}

	// Mixed states: one approved, one pending, one rejected, one absent.
	service, _, businessID := makeService(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/message_templates") {
			t.Errorf("unexpected Meta request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"1","name":"order_confirmed","status":"APPROVED","category":"UTILITY","language":"en_US"},
			{"id":"2","name":"delivery_update","status":"PENDING","category":"UTILITY","language":"en_US"},
			{"id":"3","name":"payment_reminder","status":"REJECTED","category":"UTILITY","language":"en_US"}
		]}`))
	})
	status, err := service.MetaStatus(context.Background(), businessID)
	if err != nil {
		t.Fatalf("MetaStatus: %v", err)
	}
	if len(status.Templates) != 4 {
		t.Fatalf("templates = %d, want 4: %+v", len(status.Templates), status.Templates)
	}
	byName := map[string]string{}
	for _, tmpl := range status.Templates {
		byName[tmpl.Name] = tmpl.Status
	}
	want := map[string]string{
		"order_confirmed": "APPROVED", "delivery_update": "PENDING",
		"payment_reminder": "REJECTED", "abandoned_cart": "MISSING",
	}
	for name, ws := range want {
		if byName[name] != ws {
			t.Errorf("template %s status = %q, want %q", name, byName[name], ws)
		}
	}

	// Meta down: settings still load, every template reads MISSING.
	downService, _, downBusiness := makeService(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom","code":1}}`))
	})
	downStatus, err := downService.MetaStatus(context.Background(), downBusiness)
	if err != nil {
		t.Fatalf("MetaStatus must not fail when Meta is down: %v", err)
	}
	if len(downStatus.Templates) != 4 {
		t.Fatalf("down templates = %d, want 4", len(downStatus.Templates))
	}
	for _, tmpl := range downStatus.Templates {
		if tmpl.Status != "MISSING" {
			t.Errorf("down template %s = %q, want MISSING", tmpl.Name, tmpl.Status)
		}
	}
}

// TestIsTemplateNotApproved proves the warning-log classifier: pending or
// missing template refusals classify as not-approved; unrelated provider
// errors do not.
func TestIsTemplateNotApproved(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&meta.APIError{Status: 400, Code: 132000, Message: "Template not found"}, true},
		{&meta.APIError{Status: 400, Code: 132001, Message: "Template param count mismatch"}, true},
		{fmt.Errorf("meta API error: template is not approved yet"), true},
		{&meta.APIError{Status: 403, Code: 131047, Message: "re-engagement message"}, false},
		{&meta.APIError{Status: 500, Code: 1, Message: "boom"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := meta.IsTemplateNotApproved(c.err); got != c.want {
			t.Errorf("IsTemplateNotApproved(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
