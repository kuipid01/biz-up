package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// BankDirectory resolves the settlement bank list and account names through
// Paystack. The secret never leaves the server.
type BankDirectory interface {
	ListBanks(ctx context.Context) ([]PaystackBank, error)
	ResolveAccount(ctx context.Context, bankCode, accountNumber string) (*PaystackResolvedAccount, error)
}

type PaystackBank struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	Currency  string `json:"currency"`
	Type      string `json:"type"`
	Active    bool   `json:"active"`
	IsDeleted bool   `json:"is_deleted"`
}

type PaystackResolvedAccount struct {
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
}

type paystackBankDirectory struct {
	secret string
	base   string
	client *http.Client
}

func NewPaystackBankDirectory(secret, base string) *paystackBankDirectory {
	if strings.TrimSpace(base) == "" {
		base = "https://api.paystack.co"
	}
	return &paystackBankDirectory{
		secret: strings.TrimSpace(secret),
		base:   strings.TrimRight(base, "/"),
		client: &http.Client{Timeout: 20 * time.Second},
	}
}

func (p *paystackBankDirectory) configured() bool {
	return p != nil && p.secret != ""
}

type paystackAPIError struct {
	Status  int
	Message string
}

func (e *paystackAPIError) Error() string {
	return fmt.Sprintf("paystack: %s (HTTP %d)", e.Message, e.Status)
}

type paystackEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Meta    struct {
		Total     int `json:"total"`
		Page      int `json:"page"`
		PageCount int `json:"pageCount"`
	} `json:"meta"`
}

func (p *paystackBankDirectory) do(ctx context.Context, path string, out any) (*paystackEnvelope, error) {
	if !p.configured() {
		return nil, fmt.Errorf("bank verification is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build paystack request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.secret)
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("paystack request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	var envelope paystackEnvelope
	_ = json.Unmarshal(raw, &envelope)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Status {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return &envelope, &paystackAPIError{Status: resp.StatusCode, Message: message}
	}

	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return &envelope, fmt.Errorf("decode paystack response: %w", err)
		}
	}
	return &envelope, nil
}

func (p *paystackBankDirectory) ListBanks(ctx context.Context) ([]PaystackBank, error) {
	if !p.configured() {
		return nil, fmt.Errorf("bank verification is not configured; PAYSTACK_SECRET_KEY is required")
	}

	all := make([]PaystackBank, 0, 64)
	seen := make(map[string]struct{})
	for page := 1; page <= 10; page++ {
		query := url.Values{}
		query.Set("currency", "NGN")
		query.Set("perPage", "100")
		query.Set("page", fmt.Sprintf("%d", page))

		var banks []PaystackBank
		envelope, err := p.do(ctx, "/bank?"+query.Encode(), &banks)
		if err != nil {
			return nil, err
		}
		if len(banks) == 0 {
			break
		}
		for _, bank := range banks {
			if bank.IsDeleted || !bank.Active || strings.TrimSpace(bank.Code) == "" {
				continue
			}
			if _, exists := seen[bank.Code]; exists {
				continue
			}
			seen[bank.Code] = struct{}{}
			all = append(all, bank)
		}
		if envelope.Meta.PageCount > 0 && page >= envelope.Meta.PageCount {
			break
		}
	}

	sort.Slice(all, func(i, j int) bool {
		return strings.ToLower(all[i].Name) < strings.ToLower(all[j].Name)
	})
	return all, nil
}

func (p *paystackBankDirectory) ResolveAccount(ctx context.Context, bankCode, accountNumber string) (*PaystackResolvedAccount, error) {
	if !p.configured() {
		return nil, fmt.Errorf("bank verification is not configured; PAYSTACK_SECRET_KEY is required")
	}

	query := url.Values{}
	query.Set("bank_code", bankCode)
	query.Set("account_number", accountNumber)

	var account PaystackResolvedAccount
	if _, err := p.do(ctx, "/bank/resolve?"+query.Encode(), &account); err != nil {
		return nil, err
	}
	if strings.TrimSpace(account.AccountName) == "" {
		return nil, fmt.Errorf("paystack did not return an account name")
	}
	return &account, nil
}
