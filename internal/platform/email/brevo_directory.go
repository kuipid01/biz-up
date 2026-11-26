package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DirectorySender is one provider sender. Active is the provider's own answer
// to "can this address send yet?" and is the only source of truth for it.
type DirectorySender struct {
	ID     string
	Name   string
	Email  string
	Active bool
}

// DirectoryRecord is one DNS record a provider wants published. Key is the
// provider's own name for it (dkim_record, brevo_code, dmarc_record), kept so
// the UI can label what each record is for.
type DirectoryRecord struct {
	Key      string `json:"key"`
	Host     string `json:"host"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Verified bool   `json:"verified"`
}

// DirectoryDomain is a domain's authentication state plus the records still
// needed to finish it.
type DirectoryDomain struct {
	Domain        string
	Verified      bool
	Authenticated bool
	Records       []DirectoryRecord
}

// BrevoDirectory manages the Brevo account's senders and authenticated
// domains. It talks to the same API the mailer uses but is a separate concern:
// the mailer sends, this configures who may send.
type BrevoDirectory struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

func NewBrevoDirectory(apiKey string) *BrevoDirectory {
	return &BrevoDirectory{
		apiKey:  apiKey,
		baseURL: "https://api.brevo.com/v3",
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (d *BrevoDirectory) ListSenders(ctx context.Context) ([]DirectorySender, error) {
	var payload struct {
		Senders []struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Email  string `json:"email"`
			Active bool   `json:"active"`
		} `json:"senders"`
	}
	if err := d.do(ctx, http.MethodGet, "/senders", nil, &payload); err != nil {
		return nil, err
	}
	out := make([]DirectorySender, 0, len(payload.Senders))
	for _, sender := range payload.Senders {
		out = append(out, DirectorySender{
			ID: strconv.FormatInt(sender.ID, 10), Name: sender.Name,
			Email: sender.Email, Active: sender.Active,
		})
	}
	return out, nil
}

// CreateSender asks Brevo to add the address. Brevo emails the address its own
// confirmation link when the domain is not authenticated, so a fresh sender is
// usually inactive until that link is clicked.
func (d *BrevoDirectory) CreateSender(ctx context.Context, name, address string) (DirectorySender, error) {
	var payload struct {
		ID int64 `json:"id"`
	}
	body := map[string]string{"name": name, "email": address}
	if err := d.do(ctx, http.MethodPost, "/senders", body, &payload); err != nil {
		return DirectorySender{}, err
	}
	return DirectorySender{ID: strconv.FormatInt(payload.ID, 10), Name: name, Email: address}, nil
}

func (d *BrevoDirectory) DeleteSender(ctx context.Context, senderID string) error {
	if strings.TrimSpace(senderID) == "" {
		return nil
	}
	return d.do(ctx, http.MethodDelete, "/senders/"+url.PathEscape(senderID), nil, nil)
}

func (d *BrevoDirectory) CreateDomain(ctx context.Context, domain string) (DirectoryDomain, error) {
	var payload brevoDomainPayload
	body := map[string]string{"name": domain}
	if err := d.do(ctx, http.MethodPost, "/senders/domains", body, &payload); err != nil {
		return DirectoryDomain{}, err
	}
	return payload.domain(domain), nil
}

func (d *BrevoDirectory) Domain(ctx context.Context, domain string) (DirectoryDomain, error) {
	var payload brevoDomainPayload
	if err := d.do(ctx, http.MethodGet, "/senders/domains/"+url.PathEscape(domain), nil, &payload); err != nil {
		return DirectoryDomain{}, err
	}
	return payload.domain(domain), nil
}

// AuthenticateDomain asks Brevo to re-check the DNS records now instead of
// waiting for its own periodic check.
func (d *BrevoDirectory) AuthenticateDomain(ctx context.Context, domain string) error {
	path := "/senders/domains/" + url.PathEscape(domain) + "/authenticate"
	return d.do(ctx, http.MethodPut, path, map[string]string{}, nil)
}

func (d *BrevoDirectory) DeleteDomain(ctx context.Context, domain string) error {
	return d.do(ctx, http.MethodDelete, "/senders/domains/"+url.PathEscape(domain), nil, nil)
}

func (d *BrevoDirectory) do(ctx context.Context, method, path string, body, out any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode provider request: %w", err)
		}
		payload = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, d.baseURL+path, payload)
	if err != nil {
		return fmt.Errorf("create provider request: %w", err)
	}
	request.Header.Set("api-key", d.apiKey)
	request.Header.Set("accept", "application/json")
	if body != nil {
		request.Header.Set("content-type", "application/json")
	}
	response, err := d.client.Do(request)
	if err != nil {
		return fmt.Errorf("contact the email provider: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		reason := brevoErrorDetail(detail)
		if reason == "" {
			reason = fmt.Sprintf("the email provider returned HTTP %d", response.StatusCode)
		}
		return fmt.Errorf("%s", reason)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("read provider response: %w", err)
	}
	return nil
}

// brevoDomainPayload covers both the create and the status response, whose
// DNS record sets share a shape but not a name.
type brevoDomainPayload struct {
	DomainName    string          `json:"domain_name"`
	Domain        string          `json:"domain"`
	Verified      bool            `json:"verified"`
	Authenticated bool            `json:"authenticated"`
	DNSRecords    *brevoDNSRecord `json:"dns_records"`
	Records       *brevoDNSRecord `json:"records"`
}

func (p brevoDomainPayload) domain(fallback string) DirectoryDomain {
	name := p.DomainName
	if name == "" {
		name = p.Domain
	}
	if name == "" {
		name = fallback
	}
	records := p.DNSRecords
	if records == nil {
		records = p.Records
	}
	return DirectoryDomain{
		Domain: name, Verified: p.Verified, Authenticated: p.Authenticated,
		Records: records.records(),
	}
}

type brevoDNSRecord struct {
	// Brevo uses two CNAME records for DKIM on new domains and a single TXT
	// record on older ones. All three names must be read or the two records
	// that actually sign the mail would be hidden from the merchant.
	DKIM1Record *brevoRecord `json:"dkim1Record"`
	DKIM2Record *brevoRecord `json:"dkim2Record"`
	DKIMRecord  *brevoRecord `json:"dkim_record"`
	BrevoCode   *brevoRecord `json:"brevo_code"`
	DMARCRecord *brevoRecord `json:"dmarc_record"`
	// Some responses use a flat record for a single domain.
	HostName string `json:"host_name"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Status   bool   `json:"status"`
}

type brevoRecord struct {
	HostName string `json:"host_name"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Status   bool   `json:"status"`
}

func (r *brevoDNSRecord) records() []DirectoryRecord {
	if r == nil {
		return nil
	}
	out := make([]DirectoryRecord, 0, 5)
	appendRecord := func(key string, record *brevoRecord) {
		if record == nil || (record.Value == "" && record.HostName == "") {
			return
		}
		out = append(out, DirectoryRecord{
			Key: key, Host: record.HostName, Type: record.Type,
			Value: record.Value, Verified: record.Status,
		})
	}
	// Order matters to the customer: the ownership code first, then DKIM,
	// then DMARC. Same order the provider documents.
	appendRecord("brevo_code", r.BrevoCode)
	appendRecord("dkim1_record", r.DKIM1Record)
	appendRecord("dkim2_record", r.DKIM2Record)
	appendRecord("dkim_record", r.DKIMRecord)
	appendRecord("dmarc_record", r.DMARCRecord)
	return out
}
