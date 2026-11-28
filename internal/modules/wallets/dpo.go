package wallets

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DPOPayURL is overridable for tests and local mocks.
var DPOPayURL = "https://secure.3gdirectpay.com/payv2.php"

// DPOGateway collects payments through DPO Pay's hosted checkout. It is used
// for the English-speaking markets Paystack does not serve and for USD fallback.
type DPOGateway struct {
	companyToken string
	serviceType  string
	base         string
	client       *http.Client
}

func NewDPOGateway(companyToken, serviceType, baseURL string) *DPOGateway {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://secure.3gdirectpay.com/API/v6/"
	}
	return &DPOGateway{
		companyToken: strings.TrimSpace(companyToken),
		serviceType:  strings.TrimSpace(serviceType),
		base:         strings.TrimRight(baseURL, "/") + "/",
		client:       &http.Client{Timeout: 25 * time.Second},
	}
}

func (g *DPOGateway) Configured() bool {
	return g != nil && g.companyToken != "" && g.serviceType != ""
}

func (g *DPOGateway) VerifySignature(body []byte, signature string) bool {
	// DPO callbacks are not signed. The callback handler must verify the
	// transaction against DPO before crediting anything.
	return g.Configured()
}

type dpoCreateRequest struct {
	XMLName      xml.Name       `xml:"API3G"`
	CompanyToken string         `xml:"CompanyToken"`
	Request      string         `xml:"Request"`
	Transaction  dpoTransaction `xml:"Transaction"`
	Services     dpoServices    `xml:"Services"`
}

type dpoTransaction struct {
	PaymentAmount    string `xml:"PaymentAmount"`
	PaymentCurrency  string `xml:"PaymentCurrency"`
	CompanyRef       string `xml:"CompanyRef"`
	CompanyRefUnique int    `xml:"CompanyRefUnique"`
	RedirectURL      string `xml:"RedirectURL,omitempty"`
	BackURL          string `xml:"BackURL,omitempty"`
	PTL              int    `xml:"PTL"`
	CustomerEmail    string `xml:"customerEmail,omitempty"`
}

type dpoServices struct {
	Service []dpoService `xml:"Service"`
}

type dpoService struct {
	ServiceType        string `xml:"ServiceType"`
	ServiceDescription string `xml:"ServiceDescription"`
	ServiceDate        string `xml:"ServiceDate"`
}

type dpoResponse struct {
	Result                   string `xml:"Result"`
	ResultExplanation        string `xml:"ResultExplanation"`
	TransToken               string `xml:"TransToken"`
	TransRef                 string `xml:"TransRef"`
	TransactionAmount        string `xml:"TransactionAmount"`
	TransactionCurrency      string `xml:"TransactionCurrency"`
	TransactionFinalAmount   string `xml:"TransactionFinalAmount"`
	TransactionFinalCurrency string `xml:"TransactionFinalCurrency"`
	CompanyRef               string `xml:"CompanyRef"`
}

func (g *DPOGateway) post(ctx context.Context, payload any, out any) error {
	if !g.Configured() {
		return fmt.Errorf("DPO Pay is not configured")
	}
	raw, err := xml.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode DPO request: %w", err)
	}
	body := append([]byte(xml.Header), raw...)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build DPO request: %w", err)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("Accept", "application/xml")
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("DPO request failed: %w", err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("DPO returned HTTP %d", resp.StatusCode)
	}
	if err := xml.Unmarshal(rawResp, out); err != nil {
		return fmt.Errorf("decode DPO response: %w", err)
	}
	return nil
}

func appendReference(rawURL, reference string) string {
	if strings.TrimSpace(rawURL) == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsed.Query()
	query.Set("reference", reference)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func (g *DPOGateway) Initialize(ctx context.Context, req InitializeRequest) (*InitializeResult, error) {
	serviceDate := time.Now().UTC().Format("2006/01/02 15:04")
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	payload := dpoCreateRequest{
		CompanyToken: g.companyToken,
		Request:      "createToken",
		Transaction: dpoTransaction{
			PaymentAmount:    majorAmount(req.AmountMinor, currency),
			PaymentCurrency:  currency,
			CompanyRef:       req.Reference,
			CompanyRefUnique: 1,
			RedirectURL:      appendReference(req.CallbackURL, req.Reference),
			BackURL:          appendReference(req.CallbackURL, req.Reference),
			PTL:              30,
			CustomerEmail:    req.Email,
		},
		Services: dpoServices{Service: []dpoService{{
			ServiceType: g.serviceType, ServiceDescription: "Biztika service wallet funding", ServiceDate: serviceDate,
		}}},
	}
	var out dpoResponse
	if err := g.post(ctx, payload, &out); err != nil {
		return nil, err
	}
	if out.Result != "000" || out.TransToken == "" {
		return nil, fmt.Errorf("DPO createToken failed (%s): %s", out.Result, out.ResultExplanation)
	}
	return &InitializeResult{
		AuthorizationURL: DPOPayURL + "?ID=" + url.QueryEscape(out.TransToken),
		Reference:        req.Reference,
	}, nil
}

func (g *DPOGateway) Verify(ctx context.Context, reference string) (*Payment, error) {
	payload := struct {
		XMLName          xml.Name `xml:"API3G"`
		CompanyToken     string   `xml:"CompanyToken"`
		Request          string   `xml:"Request"`
		TransactionToken string   `xml:"TransactionToken,omitempty"`
		CompanyRef       string   `xml:"CompanyRef,omitempty"`
	}{
		CompanyToken: g.companyToken, Request: "verifyToken", CompanyRef: reference,
	}
	var out dpoResponse
	if err := g.post(ctx, payload, &out); err != nil {
		return nil, err
	}
	status := "pending"
	switch out.Result {
	case "000":
		status = "success"
	case "901", "903", "904":
		status = "failed"
	case "900":
		status = "pending"
	case "802", "950":
		return nil, fmt.Errorf("DPO verify failed (%s): %w", out.Result, ErrPaymentNotFound)
	default:
		status = "pending"
	}
	currency := strings.ToUpper(strings.TrimSpace(out.TransactionFinalCurrency))
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(out.TransactionCurrency))
	}
	amountText := strings.TrimSpace(out.TransactionFinalAmount)
	if amountText == "" {
		amountText = strings.TrimSpace(out.TransactionAmount)
	}
	amount, _ := parseMajorAmount(amountText, currency)
	return &Payment{
		Status: status, Reference: reference, Amount: amount, Currency: currency,
		ProviderReference: strings.TrimSpace(out.TransRef),
	}, nil
}

func majorAmount(minor int64, currency string) string {
	exponent := currencyExponent(currency)
	scale := int64(1)
	for i := 0; i < exponent; i++ {
		scale *= 10
	}
	if exponent == 0 {
		return strconv.FormatInt(minor, 10)
	}
	return fmt.Sprintf("%d.%0*d", minor/scale, exponent, minor%scale)
}

func parseMajorAmount(value, currency string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("missing payment amount")
	}
	parts := strings.SplitN(value, ".", 2)
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}
	exponent := currencyExponent(currency)
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > exponent {
		fraction = fraction[:exponent]
	}
	for len(fraction) < exponent {
		fraction += "0"
	}
	scale := int64(1)
	for i := 0; i < exponent; i++ {
		scale *= 10
	}
	frac := int64(0)
	if fraction != "" {
		frac, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, err
		}
	}
	return whole*scale + frac, nil
}
