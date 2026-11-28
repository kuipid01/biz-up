package whatsapp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/crypto"
)

const testWABAID = "102290129340398"

func wabaPhoneNumbersPayload(id string) string {
	return `{"data":[{"id":"` + id + `","display_phone_number":"+234 801 234 5678","verified_name":"Biztika Dev"}]}`
}

func TestConnectMetaManualChecksWABAMembershipAndSubscribes(t *testing.T) {
	var (
		listedPath        string
		subscribePath     string
		subscribeAuth     string
		subscribeAttempts int
	)
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v21.0/"+testWABAID+"/phone_numbers":
			listedPath = r.URL.Path
			_, _ = w.Write([]byte(wabaPhoneNumbersPayload("123456")))
		case r.Method == http.MethodPost && r.URL.Path == "/v21.0/"+testWABAID+"/subscribed_apps":
			subscribeAttempts++
			subscribePath = r.URL.Path
			subscribeAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			t.Errorf("unexpected Meta request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")

	businessID := uuid.New()
	response, err := service.ConnectMetaManual(context.Background(), ConnectMetaManualRequest{
		BusinessID:    businessID,
		AccessToken:   "EAAG-dev-token",
		WABAID:        testWABAID,
		PhoneNumberID: "123456",
	})
	if err != nil {
		t.Fatalf("ConnectMetaManual returned error: %v", err)
	}

	if listedPath == "" {
		t.Error("expected the WABA phone numbers to be listed before subscribing")
	}
	if subscribePath != "/v21.0/"+testWABAID+"/subscribed_apps" || subscribeAttempts != 1 {
		t.Errorf("expected one subscription for the WABA, got %d (%s)", subscribeAttempts, subscribePath)
	}
	if subscribeAuth != "Bearer EAAG-dev-token" {
		t.Errorf("app subscription used authorization %q", subscribeAuth)
	}
	if response.PhoneNumber != "+2348012345678" {
		t.Errorf("unexpected phone number %q", response.PhoneNumber)
	}
	if response.DisplayName != "Biztika Dev" {
		t.Errorf("unexpected display name %q", response.DisplayName)
	}
	if response.WABAID != testWABAID {
		t.Errorf("unexpected waba id %q", response.WABAID)
	}

	stored, err := repo.ByID(context.Background(), response.ConnectionID)
	if err != nil || stored == nil {
		t.Fatalf("expected a stored connection: %v", err)
	}
	if stored.Provider != ProviderMetaCloud || stored.BusinessID != businessID || stored.PhoneNumberID != "123456" {
		t.Errorf("unexpected stored connection: %+v", stored)
	}

	credential, err := repo.GetCredential(context.Background(), response.ConnectionID, models.ChannelCredentialTypeAccessToken)
	if err != nil || credential == nil {
		t.Fatalf("expected a stored access token: %v", err)
	}
	if !crypto.IsEncrypted(credential.ValueEncrypted) {
		t.Errorf("expected the meta access token to be encrypted at rest")
	}
	if token, err := service.decryptCredential(credential.ValueEncrypted); err != nil || token != "EAAG-dev-token" {
		t.Errorf("unexpected stored token %q (%v)", token, err)
	}
}

func TestConnectMetaManualRejectsNumberOutsideWABA(t *testing.T) {
	subscribed := false
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			// The WABA exists but owns a different number.
			_, _ = w.Write([]byte(wabaPhoneNumbersPayload("999999")))
		default:
			subscribed = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true}`))
		}
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	_, err := service.ConnectMetaManual(context.Background(), ConnectMetaManualRequest{
		BusinessID:    uuid.New(),
		AccessToken:   "EAAG-dev-token",
		WABAID:        testWABAID,
		PhoneNumberID: "123456",
	})
	if err == nil {
		t.Fatal("expected a number outside the WABA to be rejected")
	}
	if !strings.Contains(err.Error(), "does not belong") {
		t.Errorf("unexpected error: %v", err)
	}
	if subscribed {
		t.Error("a number outside the WABA must not cause a subscription")
	}
	if len(repo.connections) != 0 || len(repo.credentials) != 0 {
		t.Errorf("a rejected number must store nothing, got %d connections and %d credentials",
			len(repo.connections), len(repo.credentials))
	}
}

func TestConnectMetaManualStoresNothingWhenSubscriptionFails(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(wabaPhoneNumbersPayload("123456")))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"(#100) Invalid parameter","type":"OAuthException","code":100}}`))
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	_, err := service.ConnectMetaManual(context.Background(), ConnectMetaManualRequest{
		BusinessID:    uuid.New(),
		AccessToken:   "EAAG-dev-token",
		WABAID:        testWABAID,
		PhoneNumberID: "123456",
	})
	if err == nil {
		t.Fatal("expected the failed WABA subscription to fail the connection")
	}
	if !strings.Contains(err.Error(), "Invalid parameter") {
		t.Errorf("error should carry Meta's reason, got %v", err)
	}
	if len(repo.connections) != 0 || len(repo.credentials) != 0 {
		t.Errorf("a failed subscription must store nothing, got %d connections and %d credentials",
			len(repo.connections), len(repo.credentials))
	}
}
