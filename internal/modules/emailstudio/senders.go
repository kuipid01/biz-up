package emailstudio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	maxSendersPerBusiness = 5
	maxDomainsPerBusiness = 3
	challengeHost         = "_biztika-verify"
)

// DNSResolver reads TXT records. It is an interface so the ownership check can
// be tested without real DNS.
type DNSResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type netDNS struct{}

func (netDNS) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// SenderDirectory is the provider's sender and domain management API. Email
// Studio only needs these calls, so a different provider can implement this
// without touching the module (Brevo is the current implementation).
type SenderDirectory interface {
	ListSenders(ctx context.Context) ([]email.DirectorySender, error)
	CreateSender(ctx context.Context, name, address string) (email.DirectorySender, error)
	DeleteSender(ctx context.Context, senderID string) error
	CreateDomain(ctx context.Context, domain string) (email.DirectoryDomain, error)
	Domain(ctx context.Context, domain string) (email.DirectoryDomain, error)
	AuthenticateDomain(ctx context.Context, domain string) error
	DeleteDomain(ctx context.Context, domain string) error
}

// SenderDTO is one address the merchant may send from.
type SenderDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Domain    string    `json:"domain"`
	Provider  string    `json:"provider"`
	Status    string    `json:"status"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

type DNSRecordDTO struct {
	Key      string `json:"key"`
	Host     string `json:"host"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Verified bool   `json:"verified"`
}

type SenderDomainDTO struct {
	ID     string `json:"id"`
	Domain string `json:"domain"`
	Status string `json:"status"`
	// ChallengeVerified says this business's own TXT record was found. The
	// domain stays pending until it is, even if the provider already reports
	// the domain authenticated for the shared account.
	ChallengeVerified bool `json:"challenge_verified"`
	// ProviderAuthenticated is Brevo's account-wide answer. True with an
	// unverified challenge means the domain is authenticated but this store has
	// not yet proven it owns it.
	ProviderAuthenticated bool           `json:"provider_authenticated"`
	Records               []DNSRecordDTO `json:"records"`
	LastCheckedAt         *time.Time     `json:"last_checked_at,omitempty"`
}

// SenderListDTO is everything the sending settings need in one request: the
// platform fallback, the merchant's own addresses, and any domains mid-way
// through DNS authentication.
type SenderListDTO struct {
	Provider         string            `json:"provider"`
	Live             bool              `json:"live"`
	PlatformDomain   string            `json:"platform_domain"`
	PlatformFrom     string            `json:"platform_from"`
	PlatformFromName string            `json:"platform_from_name"`
	DefaultSenderID  string            `json:"default_sender_id,omitempty"`
	Senders          []SenderDTO       `json:"senders"`
	Domains          []SenderDomainDTO `json:"domains"`
}

type CreateSenderInput struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type SetDefaultSenderInput struct {
	SenderID string `json:"sender_id"`
}

type CreateSenderDomainInput struct {
	Domain string `json:"domain"`
}

func (s *Service) SetSenderDirectory(directory SenderDirectory) {
	s.directory = directory
}

// Senders lists the merchant's addresses and domains, refreshing verification
// state from the provider first so "verified" is never a stale local guess.
func (s *Service) Senders(ctx context.Context, businessID uuid.UUID) (*SenderListDTO, error) {
	rows, err := s.repo.ListSenderAddresses(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if s.syncSenderStatuses(ctx, rows) {
		if rows, err = s.repo.ListSenderAddresses(ctx, businessID); err != nil {
			return nil, err
		}
	}
	domains, err := s.repo.ListSenderDomains(ctx, businessID)
	if err != nil {
		return nil, err
	}
	out := &SenderListDTO{
		Provider:         s.cfg.Provider,
		Live:             s.cfg.Live && s.cfg.Provider == "brevo",
		PlatformDomain:   s.platformDomain(),
		PlatformFrom:     s.cfg.DefaultFrom,
		PlatformFromName: s.cfg.DefaultFromName,
		Senders:          make([]SenderDTO, 0, len(rows)),
		Domains:          make([]SenderDomainDTO, 0, len(domains)),
	}
	for _, row := range rows {
		dto := senderAddressDTO(row)
		if row.IsDefault {
			out.DefaultSenderID = dto.ID
		}
		out.Senders = append(out.Senders, dto)
	}
	for _, row := range domains {
		out.Domains = append(out.Domains, senderDomainDTO(row))
	}
	return out, nil
}

// syncSenderStatuses asks the provider which of these addresses can send yet
// and stores the answer. Returns true when a row changed.
func (s *Service) syncSenderStatuses(ctx context.Context, rows []SenderAddress) bool {
	if s.directory == nil || len(rows) == 0 {
		return false
	}
	remote, err := s.directory.ListSenders(ctx)
	if err != nil {
		s.logger.Warn("email senders could not be refreshed from the provider",
			"module", "emailstudio", "error", err)
		return false
	}
	byID := map[string]email.DirectorySender{}
	byEmail := map[string]email.DirectorySender{}
	for _, entry := range remote {
		if entry.ID != "" {
			byID[entry.ID] = entry
		}
		byEmail[strings.ToLower(entry.Email)] = entry
	}
	changed := false
	for i := range rows {
		entry, ok := byID[rows[i].ProviderSenderID]
		if !ok || rows[i].ProviderSenderID == "" {
			entry, ok = byEmail[strings.ToLower(rows[i].Email)]
		}
		if !ok {
			continue
		}
		status := "pending"
		if entry.Active {
			status = "verified"
		}
		rowChanged := false
		if entry.ID != "" && rows[i].ProviderSenderID != entry.ID {
			rows[i].ProviderSenderID = entry.ID
			rowChanged = true
		}
		if rows[i].Status != status {
			rows[i].Status = status
			rowChanged = true
		}
		if rowChanged {
			if err := s.repo.SaveSenderAddress(ctx, &rows[i]); err != nil {
				s.logger.Warn("email sender status could not be saved", "module", "emailstudio", "error", err)
				continue
			}
			changed = true
		}
	}
	return changed
}

// AddSender registers an address with the provider and records it for this
// business. An address on the platform domain is normally active immediately
// because that domain is already authenticated; any other domain gets the
// provider's own confirmation email at that address.
func (s *Service) AddSender(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, in CreateSenderInput) (*SenderDTO, error) {
	if s.directory == nil {
		return nil, apperrors.Invalid(fmt.Errorf("adding a sending address needs a connected email provider"))
	}
	address := strings.ToLower(strings.TrimSpace(in.Email))
	local, domain, err := splitEmailAddress(address)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(s.cfg.DefaultFromName)
	}
	if len(name) > 120 {
		return nil, apperrors.Invalid(fmt.Errorf("keep the sender name under 120 characters"))
	}
	if domain == s.platformDomain() && reservedSenderLocal(local) {
		return nil, apperrors.Invalid(fmt.Errorf("%q is reserved — pick an address that belongs to your store", local))
	}
	// A domain authenticated by another store is theirs; sending from it would
	// be spoofing, and the shared provider account would auto-verify us.
	if domain != s.platformDomain() {
		owner, err := s.repo.AuthenticatedSenderDomainOwner(ctx, domain)
		if err != nil {
			return nil, err
		}
		if owner != nil && owner.BusinessID != businessID {
			return nil, apperrors.Conflict(fmt.Errorf("%s is connected to another store", domain))
		}
		// The provider authenticates a domain for the whole account, so a domain
		// verified outside this store would make its addresses auto-verified
		// here. Require this store to own the claim before sending from it.
		if owner == nil && s.directory != nil {
			if remote, lookupErr := s.directory.Domain(ctx, domain); lookupErr == nil && remote.Authenticated {
				return nil, apperrors.Invalid(fmt.Errorf("connect and verify %s before sending from it", domain))
			}
		}
	}
	if existing, err := s.repo.SenderAddressByEmail(ctx, address); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, apperrors.Conflict(fmt.Errorf("that address is already in use"))
	}
	count, err := s.repo.CountSenderAddresses(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if count >= maxSendersPerBusiness {
		return nil, apperrors.Invalid(fmt.Errorf("you can keep up to %d sending addresses; remove one first", maxSendersPerBusiness))
	}

	created, err := s.directory.CreateSender(ctx, name, address)
	if err != nil {
		return nil, providerFailure(err)
	}
	status := "pending"
	if remote, err := s.directory.ListSenders(ctx); err == nil {
		for _, entry := range remote {
			if entry.ID == created.ID || strings.EqualFold(entry.Email, address) {
				if entry.Active {
					status = "verified"
				}
				if entry.ID != "" {
					created.ID = entry.ID
				}
				break
			}
		}
	}
	row := &SenderAddress{
		BusinessID: businessID, Name: name, Email: address, Domain: domain,
		Provider: s.cfg.Provider, ProviderSenderID: created.ID, Status: status,
		CreatedBy: userID,
	}
	if err := s.repo.CreateSenderAddress(ctx, row); err != nil {
		return nil, err
	}
	dto := senderAddressDTO(*row)
	return &dto, nil
}

// SetDefaultSender switches the address customers see. A pending address is
// refused: the provider would reject the send and the email would fail.
func (s *Service) SetDefaultSender(ctx context.Context, businessID uuid.UUID, senderID *uuid.UUID) (*SenderListDTO, error) {
	if senderID != nil {
		row, err := s.repo.GetSenderAddress(ctx, businessID, *senderID)
		if err != nil {
			return nil, err
		}
		if row.Status != "verified" {
			return nil, apperrors.Invalid(fmt.Errorf("confirm %s first — the provider has not verified it yet", row.Email))
		}
	}
	if err := s.repo.SetDefaultSenderAddress(ctx, businessID, senderID); err != nil {
		return nil, err
	}
	return s.Senders(ctx, businessID)
}

func (s *Service) DeleteSender(ctx context.Context, businessID, senderID uuid.UUID) error {
	row, err := s.repo.GetSenderAddress(ctx, businessID, senderID)
	if err != nil {
		return err
	}
	if row.ProviderSenderID != "" && s.directory != nil {
		if err := s.directory.DeleteSender(ctx, row.ProviderSenderID); err != nil {
			return providerFailure(err)
		}
	}
	return s.repo.DeleteSenderAddress(ctx, businessID, senderID)
}

// AddSenderDomain starts DNS authentication for a domain the merchant owns.
// The provider returns the records that have to be published; the domain is
// pending until it reports them verified.
func (s *Service) AddSenderDomain(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, in CreateSenderDomainInput) (*SenderListDTO, error) {
	if s.directory == nil {
		return nil, apperrors.Invalid(fmt.Errorf("domain setup needs a connected email provider"))
	}
	domain := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(in.Domain), "@"))
	if !validDomainName(domain) {
		return nil, apperrors.Invalid(fmt.Errorf("enter a domain like yourstore.com"))
	}
	if domain == s.platformDomain() || strings.HasSuffix(domain, "."+s.platformDomain()) {
		return nil, apperrors.Invalid(fmt.Errorf("%s is Biztika's own domain — add an address on it instead", s.platformDomain()))
	}

	// A claim on a domain is provisional until DNS proves it. Typing someone
	// else's domain must not lock them out, so several businesses may hold a
	// pending claim and only the authenticated one blocks anyone.
	claims, err := s.repo.SenderDomainsByDomain(ctx, domain)
	if err != nil {
		return nil, err
	}
	var existing *SenderDomain
	for i := range claims {
		claim := &claims[i]
		if claim.BusinessID == businessID {
			existing = claim
			continue
		}
		if claim.Status == "authenticated" {
			return nil, apperrors.Conflict(fmt.Errorf("%s is connected to another store", domain))
		}
	}
	if existing == nil {
		count, err := s.repo.CountSenderDomains(ctx, businessID)
		if err != nil {
			return nil, err
		}
		if count >= maxDomainsPerBusiness {
			return nil, apperrors.Invalid(fmt.Errorf("you can connect up to %d domains; remove one first", maxDomainsPerBusiness))
		}
	}

	// The provider account is shared, so a domain anyone already claimed (or
	// added outside Biztika) has records already; creating it again would fail.
	var remote email.DirectoryDomain
	if len(claims) > 0 {
		remote, err = s.directory.Domain(ctx, domain)
		if err != nil {
			return nil, providerFailure(err)
		}
	} else {
		remote, err = s.directory.CreateDomain(ctx, domain)
		if err != nil {
			if existingRemote, lookupErr := s.directory.Domain(ctx, domain); lookupErr == nil {
				remote = existingRemote
			} else {
				return nil, providerFailure(err)
			}
		}
	}
	records, err := json.Marshal(remote.Records)
	if err != nil {
		return nil, err
	}

	if existing != nil {
		// Re-adding is allowed and refreshes the records, but never promotes the
		// claim: only a successful DNS check proves ownership. Older claims get
		// a token now so every claim has its own challenge.
		existing.DNSRecords = models.JSONB(records)
		existing.ProviderAuthenticated = remote.Authenticated
		if existing.ChallengeToken == "" {
			token, err := newChallengeToken()
			if err != nil {
				return nil, err
			}
			existing.ChallengeToken = token
		}
		if err := s.repo.SaveSenderDomain(ctx, existing); err != nil {
			return nil, err
		}
		return s.Senders(ctx, businessID)
	}
	token, err := newChallengeToken()
	if err != nil {
		return nil, err
	}
	row := &SenderDomain{
		BusinessID: businessID, Domain: domain, Provider: s.cfg.Provider,
		Status: "pending", DNSRecords: models.JSONB(records),
		ChallengeToken: token, ProviderAuthenticated: remote.Authenticated,
		CreatedBy: userID,
	}
	if err := s.repo.CreateSenderDomain(ctx, row); err != nil {
		return nil, err
	}
	return s.Senders(ctx, businessID)
}

// CheckSenderDomain re-asks the provider about one domain. Brevo validates on
// its own schedule too, so this is "check now", not a manual override.
func (s *Service) CheckSenderDomain(ctx context.Context, businessID uuid.UUID, rawDomain string) (*SenderListDTO, error) {
	if s.directory == nil {
		return nil, apperrors.Invalid(fmt.Errorf("domain setup needs a connected email provider"))
	}
	domain := strings.ToLower(strings.TrimSpace(rawDomain))
	row, err := s.repo.GetSenderDomain(ctx, businessID, domain)
	if err != nil {
		return nil, err
	}
	// Someone else may have completed DNS verification while this claim waited.
	if owner, err := s.repo.AuthenticatedSenderDomainOwner(ctx, row.Domain); err != nil {
		return nil, err
	} else if owner != nil && owner.BusinessID != businessID {
		return nil, apperrors.Conflict(fmt.Errorf("%s has already been authenticated by another store", row.Domain))
	}
	// Ask the provider to re-check DNS now instead of waiting for its own
	// schedule, then read the fresh state it reports.
	_ = s.directory.AuthenticateDomain(ctx, row.Domain)
	remote, err := s.directory.Domain(ctx, row.Domain)
	if err != nil {
		return nil, providerFailure(err)
	}
	records, err := json.Marshal(remote.Records)
	if err != nil {
		return nil, err
	}
	// The provider's authenticated flag is shared by every claim on the
	// account, so it cannot decide ownership. This claim's own TXT record can:
	// only whoever controls the domain's DNS can publish it.
	onlyours := s.domainChallengeVisible(ctx, row.Domain, row.ChallengeToken)
	now := s.now()
	if row.Status == "authenticated" {
		// Ownership was proven earlier (or grandfathered before challenges).
		// A transient DNS read must not strip a verified domain from the store
		// that already owns it, so only the provider view and records refresh.
		row.DNSRecords = models.JSONB(records)
		row.LastCheckedAt = &now
		row.ProviderAuthenticated = remote.Authenticated
		row.ChallengeVerified = true
		if err := s.repo.SaveSenderDomain(ctx, row); err != nil {
			return nil, err
		}
		return s.Senders(ctx, businessID)
	}
	if remote.Authenticated && onlyours {
		// This business published the records: the claim becomes authenticated
		// and the unverified claims on the same domain are dropped, even if
		// they were made first.
		if err := s.repo.AuthenticateSenderDomainClaim(ctx, row.ID, row.Domain, models.JSONB(records), now); err != nil {
			return nil, err
		}
	} else {
		row.DNSRecords = models.JSONB(records)
		row.LastCheckedAt = &now
		row.Status = "pending"
		row.ChallengeVerified = onlyours
		row.ProviderAuthenticated = remote.Authenticated
		if err := s.repo.SaveSenderDomain(ctx, row); err != nil {
			return nil, err
		}
	}
	return s.Senders(ctx, businessID)
}

func (s *Service) DeleteSenderDomain(ctx context.Context, businessID uuid.UUID, rawDomain string) error {
	domain := strings.ToLower(strings.TrimSpace(rawDomain))
	row, err := s.repo.GetSenderDomain(ctx, businessID, domain)
	if err != nil {
		return err
	}
	count, err := s.repo.CountSendersOnDomain(ctx, businessID, row.Domain)
	if err != nil {
		return err
	}
	if count > 0 {
		return apperrors.Invalid(fmt.Errorf("remove the sending addresses on %s first", row.Domain))
	}
	claims, err := s.repo.SenderDomainsByDomain(ctx, row.Domain)
	if err != nil {
		return err
	}
	// Deleting the provider domain would break any other store's provisional
	// claim, so it only goes when this was the last claim. The authenticated
	// owner takes the pending claims with it.
	if len(claims) <= 1 || row.Status == "authenticated" {
		if s.directory != nil {
			if err := s.directory.DeleteDomain(ctx, row.Domain); err != nil {
				return providerFailure(err)
			}
		}
		if err := s.repo.DeleteOtherSenderDomainClaims(ctx, row.Domain, row.ID, s.now()); err != nil {
			return err
		}
	}
	return s.repo.DeleteSenderDomain(ctx, businessID, row.Domain)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// domainChallengeVisible reports whether this claim's TXT value is published.
// NXDOMAIN, a timeout or a missing record all mean the same thing here: no
// proof of ownership yet.
func (s *Service) domainChallengeVisible(ctx context.Context, domain, token string) bool {
	if token == "" || s.dns == nil {
		return false
	}
	// A resolver that never answers must not hold the settings request open.
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	values, err := s.dns.LookupTXT(lookupCtx, challengeHost+"."+domain)
	if err != nil {
		return false
	}
	for _, value := range values {
		if strings.TrimSpace(value) == token {
			return true
		}
	}
	return false
}

func newChallengeToken() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate domain challenge: %w", err)
	}
	return "bizup-verify=" + hex.EncodeToString(buffer), nil
}

func (s *Service) platformDomain() string {
	_, domain, err := splitEmailAddress(strings.ToLower(strings.TrimSpace(s.cfg.DefaultFrom)))
	if err != nil {
		return ""
	}
	return domain
}

func senderAddressDTO(row SenderAddress) SenderDTO {
	return SenderDTO{
		ID: row.ID.String(), Name: row.Name, Email: row.Email, Domain: row.Domain,
		Provider: row.Provider, Status: row.Status, IsDefault: row.IsDefault,
		CreatedAt: row.CreatedAt,
	}
}

func senderDomainDTO(row SenderDomain) SenderDomainDTO {
	records := []email.DirectoryRecord{}
	if len(row.DNSRecords) > 0 {
		_ = json.Unmarshal(row.DNSRecords, &records)
	}
	out := SenderDomainDTO{
		ID: row.ID.String(), Domain: row.Domain, Status: row.Status,
		ChallengeVerified:     row.ChallengeVerified,
		ProviderAuthenticated: row.ProviderAuthenticated,
		Records:               make([]DNSRecordDTO, 0, len(records)+1), LastCheckedAt: row.LastCheckedAt,
	}
	// The ownership record comes first: it is the one that proves this business
	// controls the domain, not just that the provider authenticated it.
	if row.ChallengeToken != "" {
		out.Records = append(out.Records, DNSRecordDTO{
			Key: "biztika_challenge", Host: challengeHost, Type: "TXT",
			Value: row.ChallengeToken, Verified: row.ChallengeVerified,
		})
	}
	for _, record := range records {
		out.Records = append(out.Records, DNSRecordDTO{
			Key: record.Key, Host: record.Host, Type: record.Type,
			Value: record.Value, Verified: record.Verified,
		})
	}
	return out
}

// providerFailure keeps the provider's own explanation ("domain already
// exists", "email invalid") instead of hiding it behind a generic error.
func providerFailure(err error) error {
	return apperrors.Invalid(fmt.Errorf("%s", err.Error()))
}

// splitEmailAddress is deliberately strict: it is the gate in front of a
// spoofable field, so anything doubtful is rejected.
func splitEmailAddress(raw string) (string, string, error) {
	address := strings.ToLower(strings.TrimSpace(raw))
	if address == "" || len(address) > 255 {
		return "", "", fmt.Errorf("enter a valid email address")
	}
	if strings.ContainsAny(address, " \t\n\r<>,;:\"'()[]") || strings.Count(address, "@") != 1 {
		return "", "", fmt.Errorf("enter a valid email address")
	}
	local, domain, _ := strings.Cut(address, "@")
	if local == "" || len(local) > 64 {
		return "", "", fmt.Errorf("enter a valid email address")
	}
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", "", fmt.Errorf("enter a valid email address")
	}
	for _, ch := range local {
		allowed := ch == '.' || ch == '_' || ch == '-' || ch == '+' ||
			(ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if !allowed {
			return "", "", fmt.Errorf("enter a valid email address")
		}
	}
	if !validDomainName(domain) {
		return "", "", fmt.Errorf("enter a valid email address")
	}
	return local, domain, nil
}

func validDomainName(domain string) bool {
	if len(domain) < 4 || len(domain) > 255 || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z') && !(ch >= '0' && ch <= '9') && ch != '-' {
				return false
			}
		}
	}
	for _, ch := range labels[len(labels)-1] {
		if ch >= 'a' && ch <= 'z' {
			return true
		}
	}
	return false
}

// reservedSenderLocal blocks the names customers (and security teams) expect
// to belong to the platform itself.
func reservedSenderLocal(local string) bool {
	switch local {
	case "admin", "administrator", "billing", "dmarc", "hostmaster", "legal",
		"mailer-daemon", "no-reply", "noreply", "postmaster", "privacy", "root",
		"security", "security-alert", "support", "abuse", "webmaster", "bizup":
		return true
	}
	return false
}
