package email

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testDirectory(t *testing.T, handler http.HandlerFunc) *BrevoDirectory {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	directory := NewBrevoDirectory("test-api-key")
	directory.baseURL = server.URL
	directory.client = server.Client()
	return directory
}

func TestBrevoDirectoryListsSendersWithActiveState(t *testing.T) {
	directory := testDirectory(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/senders" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if request.Header.Get("api-key") != "test-api-key" {
			t.Errorf("api key header missing")
		}
		_, _ = writer.Write([]byte(`{"senders":[{"id":7,"name":"Ada","email":"hello@adastore.com","active":true,"ips":[]},{"id":8,"name":"Ada","email":"orders@adastore.com","active":false,"ips":[]}]}`))
	})

	senders, err := directory.ListSenders(context.Background())
	if err != nil {
		t.Fatalf("list senders: %v", err)
	}
	if len(senders) != 2 {
		t.Fatalf("senders = %+v", senders)
	}
	if senders[0].ID != "7" || !senders[0].Active || senders[0].Email != "hello@adastore.com" {
		t.Fatalf("first sender = %+v", senders[0])
	}
	if senders[1].Active {
		t.Fatalf("inactive provider sender read as active: %+v", senders[1])
	}
}

func TestBrevoDirectoryCreatesDomainWithRecords(t *testing.T) {
	directory := testDirectory(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/senders/domains" {
			t.Errorf("%s %s", request.Method, request.URL.Path)
		}
		var body map[string]string
		_ = json.NewDecoder(request.Body).Decode(&body)
		if body["name"] != "adastore.com" {
			t.Errorf("domain body = %+v", body)
		}
		_, _ = writer.Write([]byte(`{
			"id":"1","domain_name":"adastore.com","domain_provider":"Cloudflare",
			"dns_records":{
				"dkim_record":{"type":"TXT","value":"k=rsa;p=MIIB","host_name":"mail._domainkey.","status":false},
				"brevo_code":{"type":"TXT","value":"brevo-code:abc","host_name":"","status":false},
				"dmarc_record":{"type":"TXT","value":"v=DMARC1; p=none","host_name":"_dmarc","status":false}
			}}`))
	})

	domain, err := directory.CreateDomain(context.Background(), "adastore.com")
	if err != nil {
		t.Fatalf("create domain: %v", err)
	}
	if domain.Domain != "adastore.com" || domain.Authenticated {
		t.Fatalf("domain = %+v", domain)
	}
	if len(domain.Records) != 3 {
		t.Fatalf("records = %+v", domain.Records)
	}
	// The ownership code comes first: it is what proves the domain is theirs.
	if domain.Records[0].Key != "brevo_code" || domain.Records[0].Value != "brevo-code:abc" {
		t.Fatalf("first record = %+v", domain.Records[0])
	}
	if domain.Records[1].Key != "dkim_record" || domain.Records[1].Host != "mail._domainkey." {
		t.Fatalf("dkim record = %+v", domain.Records[1])
	}
	if domain.Records[2].Key != "dmarc_record" || domain.Records[2].Host != "_dmarc" {
		t.Fatalf("dmarc record = %+v", domain.Records[2])
	}
}

func TestBrevoDirectoryReadsDomainAuthentication(t *testing.T) {
	directory := testDirectory(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/senders/domains/adastore.com" {
			t.Errorf("path = %q", request.URL.Path)
		}
		// The live response shape: DKIM as two CNAMEs, then ownership and DMARC.
		_, _ = writer.Write([]byte(`{
			"domain":"adastore.com","verified":true,"authenticated":true,
			"dns_records":{
				"dkim_record":null,
				"dkim1Record":{"host_name":"brevo1._domainkey","type":"CNAME","value":"b1.adastore-com.dkim.brevo.com","status":true},
				"dkim2Record":{"host_name":"brevo2._domainkey","type":"CNAME","value":"b2.adastore-com.dkim.brevo.com","status":true},
				"brevo_code":{"host_name":"@","type":"TXT","value":"brevo-code=abc","status":true},
				"dmarc_record":{"host_name":"_dmarc","type":"TXT","value":"v=DMARC1","status":true}
			}}`))
	})

	domain, err := directory.Domain(context.Background(), "adastore.com")
	if err != nil {
		t.Fatalf("domain status: %v", err)
	}
	if !domain.Authenticated || !domain.Verified {
		t.Fatalf("domain = %+v", domain)
	}
	if len(domain.Records) != 4 {
		t.Fatalf("expected the two DKIM records, ownership and DMARC, got %+v", domain.Records)
	}
	if domain.Records[1].Key != "dkim1_record" || domain.Records[2].Key != "dkim2_record" {
		t.Fatalf("DKIM CNAMEs were dropped: %+v", domain.Records)
	}
	for _, record := range domain.Records {
		if !record.Verified {
			t.Fatalf("record not marked verified: %+v", record)
		}
	}
}

func TestBrevoDirectorySurfacesProviderMessage(t *testing.T) {
	directory := testDirectory(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"code":"invalid_parameter","message":"Enter domain name in correct format."}`))
	})

	_, err := directory.CreateDomain(context.Background(), "not a domain")
	if err == nil || err.Error() != "Enter domain name in correct format." {
		t.Fatalf("error = %v", err)
	}
}

func TestBrevoSenderUsesMerchantFromAddress(t *testing.T) {
	var received struct {
		Sender struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"sender"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Errorf("decode: %v", err)
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"messageId":"<accepted@provider>"}`))
	}))
	defer server.Close()

	sender := NewBrevoSender("test-api-key", "biztika@itsplattest.com", "Biztika")
	sender.apiURL = server.URL
	messageID, err := sender.SendWithID(context.Background(), Message{
		To: "buyer@example.com", Subject: "Receipt", Text: "Thanks",
		From: "Ada's Atelier", FromAddress: "hello@adastore.com",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if received.Sender.Email != "hello@adastore.com" {
		t.Fatalf("From address = %q, want the merchant sender", received.Sender.Email)
	}
	if received.Sender.Name != "Ada's Atelier" {
		t.Fatalf("From name = %q", received.Sender.Name)
	}
	if messageID != "<accepted@provider>" {
		t.Fatalf("message id = %q", messageID)
	}
}
