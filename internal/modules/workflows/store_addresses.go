package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// StoreAddress is an address the merchant saved in Biztika once, usable with any
// carrier. Carriers keep their own address ids, so a saved address is pushed to
// the selected carrier the first time a setup refers to it and the resulting id
// is remembered per provider.
type StoreAddress struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Phone     string  `json:"phone"`
	Email     string  `json:"email"`
	Line1     string  `json:"line1"`
	City      string  `json:"city"`
	State     string  `json:"state"`
	Country   string  `json:"country"`
	Zip       string  `json:"zip"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
}

// storeRefPrefix marks a setup value that points at a saved address rather than
// a carrier address id.
const storeRefPrefix = "store:"

func storeRef(id string) string { return storeRefPrefix + id }

func storeRefID(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, storeRefPrefix) {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(value, storeRefPrefix)), true
}

func (a StoreAddress) addressInput() AddressInput {
	return AddressInput{
		Name:      a.Name,
		Phone:     normalizePhone(a.Country, a.Phone),
		Email:     a.Email,
		Address:   a.Line1,
		City:      a.City,
		State:     a.State,
		Country:   a.Country,
		Zip:       a.Zip,
		Latitude:  a.Latitude,
		Longitude: a.Longitude,
	}
}

// ─── Storage ─────────────────────────────────────────────────────────────────

const shippingAddressesKey = "shipping_addresses"

func (r *Repository) ShippingAddresses(ctx context.Context, businessID uuid.UUID) ([]StoreAddress, error) {
	// ::text keeps the driver from returning a byte slice the scan has to guess at.
	var raw string
	err := r.db.WithContext(ctx).
		Raw(`SELECT coalesce(metadata->'`+shippingAddressesKey+`', '[]'::jsonb)::text FROM businesses WHERE id = ?`, businessID).
		Scan(&raw).Error
	if err != nil {
		return nil, fmt.Errorf("read shipping addresses: %w", err)
	}
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return nil, nil
	}
	var addresses []StoreAddress
	if err := json.Unmarshal([]byte(raw), &addresses); err != nil {
		return nil, fmt.Errorf("decode shipping addresses: %w", err)
	}
	return addresses, nil
}

func (r *Repository) AppendShippingAddress(ctx context.Context, businessID uuid.UUID, address StoreAddress) ([]StoreAddress, error) {
	addresses, err := r.ShippingAddresses(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return r.putShippingAddresses(ctx, businessID, append(addresses, address))
}

func (r *Repository) UpdateShippingAddress(ctx context.Context, businessID uuid.UUID, address StoreAddress) ([]StoreAddress, error) {
	addresses, err := r.ShippingAddresses(ctx, businessID)
	if err != nil {
		return nil, err
	}
	found := false
	for index := range addresses {
		if addresses[index].ID == address.ID {
			addresses[index] = address
			found = true
			break
		}
	}
	if !found {
		return nil, apperrors.Invalid(fmt.Errorf("that saved address no longer exists"))
	}
	return r.putShippingAddresses(ctx, businessID, addresses)
}

func (r *Repository) DeleteShippingAddress(ctx context.Context, businessID uuid.UUID, addressID string) ([]StoreAddress, error) {
	addresses, err := r.ShippingAddresses(ctx, businessID)
	if err != nil {
		return nil, err
	}
	kept := make([]StoreAddress, 0, len(addresses))
	for _, address := range addresses {
		if address.ID != addressID {
			kept = append(kept, address)
		}
	}
	if len(kept) == len(addresses) {
		return nil, apperrors.Invalid(fmt.Errorf("that saved address no longer exists"))
	}
	return r.putShippingAddresses(ctx, businessID, kept)
}

func (r *Repository) putShippingAddresses(ctx context.Context, businessID uuid.UUID, addresses []StoreAddress) ([]StoreAddress, error) {
	payload, err := json.Marshal(addresses)
	if err != nil {
		return nil, fmt.Errorf("encode shipping addresses: %w", err)
	}
	// jsonb_set keeps every other metadata key intact.
	if err := r.db.WithContext(ctx).Exec(
		`UPDATE businesses SET metadata = jsonb_set(coalesce(metadata, '{}'::jsonb), '{`+shippingAddressesKey+`}', ?::jsonb), updated_at = now() WHERE id = ?`,
		string(payload), businessID,
	).Error; err != nil {
		return nil, fmt.Errorf("save shipping addresses: %w", err)
	}
	return addresses, nil
}

// ─── Service ─────────────────────────────────────────────────────────────────

func (s *Service) ShippingAddresses(ctx context.Context, businessID uuid.UUID) ([]StoreAddress, error) {
	return s.repo.ShippingAddresses(ctx, businessID)
}

func (s *Service) CreateShippingAddress(ctx context.Context, businessID uuid.UUID, input AddressInput) (StoreAddress, error) {
	if err := validateAddressInput(input); err != nil {
		return StoreAddress{}, err
	}
	country := strings.ToUpper(strings.TrimSpace(input.Country))
	if country == "" {
		country = "NG"
	}
	address := StoreAddress{
		ID:        uuid.NewString(),
		Name:      strings.TrimSpace(input.Name),
		Phone:     normalizePhone(country, input.Phone),
		Email:     strings.TrimSpace(input.Email),
		Line1:     strings.TrimSpace(input.Address),
		City:      strings.TrimSpace(input.City),
		State:     strings.TrimSpace(input.State),
		Country:   country,
		Zip:       strings.TrimSpace(input.Zip),
		Latitude:  input.Latitude,
		Longitude: input.Longitude,
	}
	addresses, err := s.repo.AppendShippingAddress(ctx, businessID, address)
	if err != nil {
		return StoreAddress{}, err
	}
	_ = addresses
	return address, nil
}

// phoneDigits keeps only the digits of a typed phone number.
func phoneDigits(phone string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
}

// dialCode is the country calling code used to make a local number
// international. "" means the country is unknown, so the number is left alone.
func dialCode(country string) string {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "NG", "NGA", "NIGERIA":
		return "234"
	case "GH", "GHA", "GHANA":
		return "233"
	case "KE", "KEN", "KENYA":
		return "254"
	case "ZA", "ZAF", "SOUTH AFRICA":
		return "27"
	case "CI", "CIV", "CÔTE D'IVOIRE", "COTE D'IVOIRE", "IVORY COAST":
		return "225"
	case "EG", "EGY", "EGYPT":
		return "20"
	case "UG", "UGA", "UGANDA":
		return "256"
	}
	return ""
}

// normalizePhone turns a number as typed into international (E.164) form.
// Carriers such as Terminal Africa reject anything else, and merchants type a
// local number ("0915 701 6669") far more often than the international one.
// A number that already looks international is kept as it is.
func normalizePhone(country, phone string) string {
	trimmed := strings.TrimSpace(phone)
	if trimmed == "" {
		return ""
	}
	digits := phoneDigits(trimmed)
	code := dialCode(country)
	switch {
	case strings.HasPrefix(trimmed, "+"):
		if len(digits) >= 7 {
			return "+" + digits
		}
		return trimmed
	case strings.HasPrefix(digits, "00") && len(digits) > 8:
		return "+" + digits[2:]
	case code != "" && strings.HasPrefix(digits, code) && len(digits) > len(code)+6:
		// "2349157016669" without the plus.
		return "+" + digits
	case code != "" && len(digits) >= 7:
		// A national number: drop the trunk zero, then add the country code.
		national := strings.TrimPrefix(digits, "0")
		if national == "" {
			return trimmed
		}
		return "+" + code + national
	}
	return trimmed
}

func validateAddressInput(input AddressInput) error {
	switch {
	case strings.TrimSpace(input.Name) == "":
		return apperrors.Invalid(fmt.Errorf("add the contact name for this address"))
	case strings.TrimSpace(input.Phone) == "":
		return apperrors.Invalid(fmt.Errorf("add a phone number for this address"))
	case len(phoneDigits(input.Phone)) < 7:
		return apperrors.Invalid(fmt.Errorf("add a complete phone number for this address, for example +2348012345678"))
	case strings.TrimSpace(input.Address) == "":
		return apperrors.Invalid(fmt.Errorf("add the street address"))
	case strings.TrimSpace(input.City) == "":
		return apperrors.Invalid(fmt.Errorf("add the city"))
	case strings.TrimSpace(input.State) == "":
		return apperrors.Invalid(fmt.Errorf("add the state"))
	}
	return nil
}

// UpdateShippingAddress edits a saved address and pushes the change to every
// carrier that already holds a copy of it.
func (s *Service) UpdateShippingAddress(ctx context.Context, businessID uuid.UUID, addressID string, input AddressInput) (StoreAddress, []string, error) {
	if strings.TrimSpace(addressID) == "" {
		return StoreAddress{}, nil, apperrors.Invalid(fmt.Errorf("that saved address no longer exists"))
	}
	if err := validateAddressInput(input); err != nil {
		return StoreAddress{}, nil, err
	}
	country := strings.ToUpper(strings.TrimSpace(input.Country))
	if country == "" {
		country = "NG"
	}
	updated := StoreAddress{
		ID:        addressID,
		Name:      strings.TrimSpace(input.Name),
		Phone:     normalizePhone(country, input.Phone),
		Email:     strings.TrimSpace(input.Email),
		Line1:     strings.TrimSpace(input.Address),
		City:      strings.TrimSpace(input.City),
		State:     strings.TrimSpace(input.State),
		Country:   country,
		Zip:       strings.TrimSpace(input.Zip),
		Latitude:  input.Latitude,
		Longitude: input.Longitude,
	}
	if _, err := s.repo.UpdateShippingAddress(ctx, businessID, updated); err != nil {
		return StoreAddress{}, nil, err
	}
	return updated, s.pushAddressToCarriers(ctx, businessID, updated), nil
}

// pushAddressToCarriers refreshes the carrier copy of a saved address. Only
// carriers that already hold a copy are touched, and a carrier failure never
// blocks the Biztika edit — it is reported as a note instead.
func (s *Service) pushAddressToCarriers(ctx context.Context, businessID uuid.UUID, address StoreAddress) []string {
	providers, err := s.repo.ListProviders(ctx, businessID)
	if err != nil {
		return []string{"Saved here, but the carriers could not be reached to update their copy."}
	}
	notes := make([]string, 0, len(providers))
	for _, provider := range providers {
		if !provider.IsConnected {
			continue
		}
		stored := storedProviderConfig(provider)
		ref := ""
		if codes, ok := stored["store_address_codes"].(map[string]any); ok {
			if value, ok := codes[address.ID].(string); ok {
				ref = strings.TrimSpace(value)
			}
		}
		if ref == "" {
			continue
		}
		adapter, err := newDeliveryAdapter(provider.Slug, providerConfigMap(provider), s.repo.DB())
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s's copy was not updated: %v.", provider.Name, err))
			continue
		}
		updater, ok := adapter.(addressUpdater)
		if !ok {
			continue
		}
		if err := updater.UpdateAddress(ctx, ref, address.addressInput()); err != nil {
			notes = append(notes, fmt.Sprintf("%s's copy was not updated: %v.", provider.Name, err))
			continue
		}
		if provider.Slug == ProviderShipbubble {
			notes = append(notes, fmt.Sprintf("%s's copy has the new contact details; it keeps the street it already verified.", provider.Name))
			continue
		}
		notes = append(notes, fmt.Sprintf("%s's copy was updated.", provider.Name))
	}
	return notes
}

func (s *Service) DeleteShippingAddress(ctx context.Context, businessID uuid.UUID, addressID string) error {
	_, err := s.repo.DeleteShippingAddress(ctx, businessID, addressID)
	return err
}

// storeRefResolver turns "store:<id>" setup values into carrier address ids,
// creating the address on the carrier the first time and caching the result in
// the provider config so repeated saves never duplicate it.
func (s *Service) storeRefResolver(ctx context.Context, businessID uuid.UUID, adapter deliveryAdapter, stored map[string]any) func(string) (string, error) {
	codes := map[string]string{}
	if raw, ok := stored["store_address_codes"].(map[string]any); ok {
		for key, value := range raw {
			if text, ok := value.(string); ok && text != "" {
				codes[key] = text
			}
		}
	}

	return func(value string) (string, error) {
		id, ok := storeRefID(value)
		if !ok {
			return strings.TrimSpace(value), nil
		}
		if code, ok := codes[id]; ok {
			return code, nil
		}
		addresses, err := s.repo.ShippingAddresses(ctx, businessID)
		if err != nil {
			return "", err
		}
		var saved *StoreAddress
		for index := range addresses {
			if addresses[index].ID == id {
				saved = &addresses[index]
				break
			}
		}
		if saved == nil {
			return "", apperrors.Invalid(fmt.Errorf("that saved address no longer exists — pick another one"))
		}
		creator, ok := adapter.(addressCreator)
		if !ok {
			return "", apperrors.Invalid(fmt.Errorf("%s cannot store addresses", adapter.Slug()))
		}
		created, err := creator.CreateAddress(ctx, saved.addressInput())
		if err != nil {
			return "", err
		}
		code := created.ID
		if created.AddressCode > 0 {
			code = strconv.Itoa(created.AddressCode)
		}
		if strings.TrimSpace(code) == "" {
			return "", fmt.Errorf("the carrier did not return an address id")
		}
		codes[id] = code
		stored["store_address_codes"] = codes
		return code, nil
	}
}
