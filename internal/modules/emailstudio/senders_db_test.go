package emailstudio

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/email"
)

// fakeSenderDirectory stands in for the provider's sender/domain API. It
// mirrors the one rule the service depends on: an address is only active when
// its domain is authenticated or the test marks it verified.
type fakeSenderDirectory struct {
	mu            sync.Mutex
	senders       []email.DirectorySender
	domains       map[string]email.DirectoryDomain
	authenticated map[string]bool
	nextID        int
	err           error
}

func newFakeDirectory(authenticated ...string) *fakeSenderDirectory {
	fake := &fakeSenderDirectory{
		domains:       map[string]email.DirectoryDomain{},
		authenticated: map[string]bool{},
	}
	for _, domain := range authenticated {
		fake.authenticated[domain] = true
	}
	return fake
}

func (f *fakeSenderDirectory) ListSenders(ctx context.Context) ([]email.DirectorySender, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]email.DirectorySender(nil), f.senders...), nil
}

func (f *fakeSenderDirectory) CreateSender(ctx context.Context, name, address string) (email.DirectorySender, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return email.DirectorySender{}, f.err
	}
	f.nextID++
	domain := address[strings.LastIndex(address, "@")+1:]
	sender := email.DirectorySender{
		ID: fmt.Sprintf("s%d", f.nextID), Name: name, Email: address,
		Active: f.authenticated[domain],
	}
	f.senders = append(f.senders, sender)
	return sender, nil
}

func (f *fakeSenderDirectory) DeleteSender(ctx context.Context, senderID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.senders[:0]
	for _, sender := range f.senders {
		if sender.ID != senderID {
			kept = append(kept, sender)
		}
	}
	f.senders = kept
	return nil
}

func (f *fakeSenderDirectory) CreateDomain(ctx context.Context, domain string) (email.DirectoryDomain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return email.DirectoryDomain{}, f.err
	}
	if _, exists := f.domains[domain]; exists {
		// The provider account already knows this domain, which is what a second
		// store claiming the same name would hit.
		return email.DirectoryDomain{}, fmt.Errorf("domain already exists")
	}
	entry := email.DirectoryDomain{
		Domain: domain,
		Records: []email.DirectoryRecord{
			{Key: "brevo_code", Host: "", Type: "TXT", Value: "brevo-code:" + domain},
			{Key: "dkim_record", Host: "mail._domainkey", Type: "TXT", Value: "k=rsa; p=MIIB"},
			{Key: "dmarc_record", Host: "_dmarc", Type: "TXT", Value: "v=DMARC1; p=none"},
		},
	}
	f.domains[domain] = entry
	return entry, nil
}

func (f *fakeSenderDirectory) Domain(ctx context.Context, domain string) (email.DirectoryDomain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := f.domains[domain]
	entry.Domain = domain
	if f.authenticated[domain] {
		entry.Authenticated = true
		entry.Verified = true
		for i := range entry.Records {
			entry.Records[i].Verified = true
		}
	}
	return entry, nil
}

func (f *fakeSenderDirectory) AuthenticateDomain(ctx context.Context, domain string) error {
	return nil
}

func (f *fakeSenderDirectory) DeleteDomain(ctx context.Context, domain string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.domains, domain)
	return nil
}

func (f *fakeSenderDirectory) activate(emailAddress string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.senders {
		if strings.EqualFold(f.senders[i].Email, emailAddress) {
			f.senders[i].Active = true
		}
	}
}

type captureSender struct{ messages []email.Message }

func (c *captureSender) SendWithID(ctx context.Context, message email.Message) (string, error) {
	c.messages = append(c.messages, message)
	return "captured-1", nil
}

// fakeDNS serves the TXT records a test publishes. Only a test can publish a
// challenge, which is exactly the property the ownership check relies on.
type fakeDNS struct {
	mu      sync.Mutex
	records map[string][]string
}

func newFakeDNS() *fakeDNS { return &fakeDNS{records: map[string][]string{}} }

func (f *fakeDNS) LookupTXT(ctx context.Context, name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	values, ok := f.records[name]
	if !ok {
		return nil, fmt.Errorf("no TXT records for %s", name)
	}
	return append([]string(nil), values...), nil
}

func (f *fakeDNS) publish(name, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[name] = append(f.records[name], value)
}

func (f *fakeDNS) unpublish(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.records, name)
}

// publishChallenge puts the claim's own ownership record live, the way the
// domain's real owner would at their DNS provider.
func publishChallenge(t *testing.T, domain SenderDomainDTO, dns *fakeDNS) {
	t.Helper()
	for _, record := range domain.Records {
		if record.Key == "biztika_challenge" {
			dns.publish(record.Host+"."+domain.Domain, record.Value)
			return
		}
	}
	t.Fatalf("claim for %s has no ownership record: %+v", domain.Domain, domain.Records)
}

func newSenderService(t *testing.T, directory SenderDirectory, sender Sender) (*Service, studioFixture) {
	t.Helper()
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	service := NewService(NewRepository(db), sender, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{
		Provider:        "brevo",
		Live:            false,
		DefaultFrom:     "biztika@itsplattest.com",
		DefaultFromName: "Biztika",
	})
	service.SetSenderDirectory(directory)
	service.dns = newFakeDNS()
	return service, fixture
}

func TestAddSenderOnPlatformDomainIsVerified(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, fixture := newSenderService(t, directory, &captureSender{})
	ctx := context.Background()

	sender, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{
		Name: "Ada's Atelier", Email: "Hello@ItsPlatTest.com",
	})
	if err != nil {
		t.Fatalf("add sender: %v", err)
	}
	if sender.Status != "verified" {
		t.Fatalf("an address on the authenticated platform domain should be verified, got %q", sender.Status)
	}
	if sender.Email != "hello@itsplattest.com" {
		t.Fatalf("address should be normalised, got %q", sender.Email)
	}
	if sender.Domain != "itsplattest.com" {
		t.Fatalf("domain should be derived from the address, got %q", sender.Domain)
	}
}

func TestOwnDomainSenderNeedsVerificationBeforeDefault(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, fixture := newSenderService(t, directory, &captureSender{})
	ctx := context.Background()

	sender, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{
		Name: "Ada's Atelier", Email: "orders@adastore.example",
	})
	if err != nil {
		t.Fatalf("add sender: %v", err)
	}
	if sender.Status != "pending" {
		t.Fatalf("a sender on an unverified domain should be pending, got %q", sender.Status)
	}
	if _, err := service.SetDefaultSender(ctx, fixture.businessID, mustUUID(t, sender.ID)); err == nil {
		t.Fatal("an unverified address must not become the default sender")
	}

	// The merchant clicks the provider's confirmation link; the next listing
	// reflects that and the address becomes usable.
	directory.activate("orders@adastore.example")
	list, err := service.Senders(ctx, fixture.businessID)
	if err != nil {
		t.Fatalf("list senders: %v", err)
	}
	if len(list.Senders) != 1 || list.Senders[0].Status != "verified" {
		t.Fatalf("refresh should pick up provider verification, got %+v", list.Senders)
	}

	updated, err := service.SetDefaultSender(ctx, fixture.businessID, mustUUID(t, sender.ID))
	if err != nil {
		t.Fatalf("set default: %v", err)
	}
	if updated.DefaultSenderID != sender.ID {
		t.Fatalf("default should be the chosen sender, got %q", updated.DefaultSenderID)
	}
	stored, err := service.repo.DefaultSenderAddress(ctx, fixture.businessID)
	if err != nil || stored == nil {
		t.Fatalf("default sender should be readable: %v", err)
	}
	if stored.Email != "orders@adastore.example" {
		t.Fatalf("delivery would use %q", stored.Email)
	}

	// Switching back to the platform address clears the selection.
	restored, err := service.SetDefaultSender(ctx, fixture.businessID, nil)
	if err != nil {
		t.Fatalf("clear default: %v", err)
	}
	if restored.DefaultSenderID != "" {
		t.Fatalf("platform fallback should have no sender id, got %q", restored.DefaultSenderID)
	}
}

func TestAddSenderRejectsReservedAndDuplicateAddresses(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, fixture := newSenderService(t, directory, &captureSender{})
	ctx := context.Background()

	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "security@itsplattest.com"}); err == nil {
		t.Fatal("reserved platform addresses must be refused")
	}
	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "not-an-email"}); err == nil {
		t.Fatal("invalid addresses must be refused")
	}
	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "hello@itsplattest.com"}); err != nil {
		t.Fatalf("first claim should succeed: %v", err)
	}
	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "hello@itsplattest.com"}); err == nil {
		t.Fatal("the same address must not be added twice")
	}
}

func TestSenderDomainLifecycle(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, fixture := newSenderService(t, directory, &captureSender{})
	ctx := context.Background()

	list, err := service.AddSenderDomain(ctx, fixture.businessID, nil, CreateSenderDomainInput{Domain: "AdaStore.example"})
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	if len(list.Domains) != 1 {
		t.Fatalf("expected one domain, got %d", len(list.Domains))
	}
	domain := list.Domains[0]
	if domain.Domain != "adastore.example" {
		t.Fatalf("domain should be normalised, got %q", domain.Domain)
	}
	if domain.Status != "pending" || len(domain.Records) != 4 {
		t.Fatalf("a new domain is pending with Brevo's records plus the ownership record, got %+v", domain)
	}
	if domain.Records[0].Key != "biztika_challenge" || domain.ChallengeVerified {
		t.Fatalf("the ownership record should come first and start unverified: %+v", domain)
	}
	if _, err := service.AddSenderDomain(ctx, fixture.businessID, nil, CreateSenderDomainInput{Domain: "itsplattest.com"}); err == nil {
		t.Fatal("the platform domain must not be connectable as a merchant domain")
	}

	// Once the records are live the provider authenticates the domain.
	directory.authenticated["adastore.example"] = true
	publishChallenge(t, domain, service.dns.(*fakeDNS))
	checked, err := service.CheckSenderDomain(ctx, fixture.businessID, "adastore.example")
	if err != nil {
		t.Fatalf("check domain: %v", err)
	}
	if checked.Domains[0].Status != "authenticated" || !checked.Domains[0].ChallengeVerified {
		t.Fatalf("domain should be authenticated with its challenge, got %+v", checked.Domains[0])
	}

	// An authenticated claim is never downgraded by a later check, even if the
	// ownership record cannot be read at that moment.
	service.dns.(*fakeDNS).unpublish("_biztika-verify.adastore.example")
	again, err := service.CheckSenderDomain(ctx, fixture.businessID, "adastore.example")
	if err != nil {
		t.Fatalf("re-check: %v", err)
	}
	if again.Domains[0].Status != "authenticated" || !again.Domains[0].ChallengeVerified {
		t.Fatalf("verified ownership must persist, got %+v", again.Domains[0])
	}
	publishChallenge(t, again.Domains[0], service.dns.(*fakeDNS))

	sender, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{
		Name: "Ada's Atelier", Email: "hello@adastore.example",
	})
	if err != nil {
		t.Fatalf("add sender on authenticated domain: %v", err)
	}
	if sender.Status != "verified" {
		t.Fatalf("senders on an authenticated domain are verified, got %q", sender.Status)
	}

	if err := service.DeleteSenderDomain(ctx, fixture.businessID, "adastore.example"); err == nil {
		t.Fatal("a domain still used by a sender must not be removed")
	}
	if err := service.DeleteSender(ctx, fixture.businessID, *mustUUID(t, sender.ID)); err != nil {
		t.Fatalf("delete sender: %v", err)
	}
	if err := service.DeleteSenderDomain(ctx, fixture.businessID, "adastore.example"); err != nil {
		t.Fatalf("delete unused domain: %v", err)
	}
}

// A merchant who types someone else's domain only holds a provisional claim:
// the store that actually publishes the DNS records must still be able to take
// the domain, and only verification may make it exclusive.
func TestUnverifiedDomainClaimIsTakenOverByWhoeverAuthenticates(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, squatter := newSenderService(t, directory, &captureSender{})
	owner := newStudioFixture(t, studioDB(t))
	ctx := context.Background()
	domain := "shared-" + uuid.NewString()[:8] + ".example"

	if _, err := service.AddSenderDomain(ctx, squatter.businessID, nil, CreateSenderDomainInput{Domain: domain}); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	// The real owner is not blocked by the existing provisional claim and gets
	// the provider's records instead of a "domain already exists" failure.
	ownerList, err := service.AddSenderDomain(ctx, owner.businessID, nil, CreateSenderDomainInput{Domain: domain})
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if len(ownerList.Domains) != 1 || len(ownerList.Domains[0].Records) == 0 {
		t.Fatalf("second claim should carry the DNS records, got %+v", ownerList.Domains)
	}

	// Re-adding your own pending claim is idempotent, not a conflict.
	if again, err := service.AddSenderDomain(ctx, owner.businessID, nil, CreateSenderDomainInput{Domain: domain}); err != nil {
		t.Fatalf("re-claim: %v", err)
	} else if len(again.Domains) != 1 {
		t.Fatalf("re-claim created a duplicate: %+v", again.Domains)
	}

	// Brevo's shared flag goes true as soon as the real owner's DNS is live.
	// Clicking Check without publishing this claim's own record must not grant
	// the domain to whoever clicks first.
	directory.authenticated[domain] = true
	squatCheck, err := service.CheckSenderDomain(ctx, squatter.businessID, domain)
	if err != nil {
		t.Fatalf("squatter check: %v", err)
	}
	if squatCheck.Domains[0].Status != "pending" || squatCheck.Domains[0].ChallengeVerified {
		t.Fatalf("a shared provider flag must not grant ownership, got %+v", squatCheck.Domains[0])
	}
	// The page must be able to say Brevo verified the domain while the
	// ownership record is missing, rather than calling it plain "pending".
	if !squatCheck.Domains[0].ProviderAuthenticated {
		t.Fatalf("provider authentication should still be reported, got %+v", squatCheck.Domains[0])
	}

	// The real owner publishes the ownership record and verifies.
	publishChallenge(t, ownerList.Domains[0], service.dns.(*fakeDNS))
	checked, err := service.CheckSenderDomain(ctx, owner.businessID, domain)
	if err != nil {
		t.Fatalf("owner check: %v", err)
	}
	if checked.Domains[0].Status != "authenticated" {
		t.Fatalf("owner should own the domain, got %q", checked.Domains[0].Status)
	}

	// The provisional claim made first is dropped; its owner can no longer
	// check or re-claim the domain.
	squatterList, err := service.Senders(ctx, squatter.businessID)
	if err != nil {
		t.Fatalf("squatter list: %v", err)
	}
	if len(squatterList.Domains) != 0 {
		t.Fatalf("provisional claim should be gone, got %+v", squatterList.Domains)
	}
	if _, err := service.CheckSenderDomain(ctx, squatter.businessID, domain); err == nil {
		t.Fatal("the dropped claim must not be checkable")
	}
	if _, err := service.AddSenderDomain(ctx, squatter.businessID, nil, CreateSenderDomainInput{Domain: domain}); err == nil {
		t.Fatal("an authenticated domain must not be claimable by another store")
	}

	// Nor may another store send from the owner's domain.
	if _, err := service.AddSender(ctx, squatter.businessID, nil, CreateSenderInput{Email: "hello@" + domain}); err == nil {
		t.Fatal("sending from another store's authenticated domain must be refused")
	}
}

func TestRemovingAuthenticatedDomainDropsProvisionalClaims(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	service, owner := newSenderService(t, directory, &captureSender{})
	other := newStudioFixture(t, studioDB(t))
	ctx := context.Background()
	ownedDomain := "owned-" + uuid.NewString()[:8] + ".example"

	if _, err := service.AddSenderDomain(ctx, other.businessID, nil, CreateSenderDomainInput{Domain: ownedDomain}); err != nil {
		t.Fatalf("provisonal claim: %v", err)
	}
	ownerList, err := service.AddSenderDomain(ctx, owner.businessID, nil, CreateSenderDomainInput{Domain: ownedDomain})
	if err != nil {
		t.Fatalf("owner claim: %v", err)
	}
	directory.authenticated[ownedDomain] = true
	publishChallenge(t, ownerList.Domains[0], service.dns.(*fakeDNS))
	if _, err := service.CheckSenderDomain(ctx, owner.businessID, ownedDomain); err != nil {
		t.Fatalf("owner check: %v", err)
	}
	if err := service.DeleteSenderDomain(ctx, owner.businessID, ownedDomain); err != nil {
		t.Fatalf("delete owned domain: %v", err)
	}
	otherList, err := service.Senders(ctx, other.businessID)
	if err != nil {
		t.Fatalf("other list: %v", err)
	}
	if len(otherList.Domains) != 0 {
		t.Fatalf("no claim should survive the provider domain being removed, got %+v", otherList.Domains)
	}
}

// A domain the provider already authenticates for someone else must not become
// a sending address here just because the account-wide flag is true.
func TestSendingFromProviderAuthenticatedDomainNeedsOwnership(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com", "someone.example")
	service, fixture := newSenderService(t, directory, &captureSender{})
	ctx := context.Background()

	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "hello@someone.example"}); err == nil {
		t.Fatal("an address on another store's authenticated domain must be refused")
	}

	// Claiming and verifying it first makes the same address acceptable.
	list, err := service.AddSenderDomain(ctx, fixture.businessID, nil, CreateSenderDomainInput{Domain: "someone.example"})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	directory.authenticated["someone.example"] = true
	publishChallenge(t, list.Domains[0], service.dns.(*fakeDNS))
	if _, err := service.CheckSenderDomain(ctx, fixture.businessID, "someone.example"); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{Email: "hello@someone.example"}); err != nil {
		t.Fatalf("address on the verified domain: %v", err)
	}
}

func TestDeliveryUsesDefaultSenderAddress(t *testing.T) {
	directory := newFakeDirectory("itsplattest.com")
	capture := &captureSender{}
	service, fixture := newSenderService(t, directory, capture)
	ctx := context.Background()

	sender, err := service.AddSender(ctx, fixture.businessID, nil, CreateSenderInput{
		Name: "Ada's Atelier", Email: "hello@itsplattest.com",
	})
	if err != nil {
		t.Fatalf("add sender: %v", err)
	}
	if _, err := service.SetDefaultSender(ctx, fixture.businessID, mustUUID(t, sender.ID)); err != nil {
		t.Fatalf("set default: %v", err)
	}
	settings, err := service.repo.GetSettings(ctx, fixture.businessID)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	service.applyDefaults(settings)

	// deliver is the single place a message reaches the provider, so asserting
	// here proves the chosen address travels with the email.
	send := &Send{BusinessID: fixture.businessID, Subject: "Receipt", Recipient: fixture.email}
	service.deliver(ctx, send, fixture.email, "Receipt", RenderResult{HTML: "<p>Thanks</p>", Text: "Thanks"}, settings)

	if len(capture.messages) != 1 {
		t.Fatalf("expected one message, got %d", len(capture.messages))
	}
	if capture.messages[0].FromAddress != "hello@itsplattest.com" {
		t.Fatalf("message should come from the default sender, got %q", capture.messages[0].FromAddress)
	}
	if capture.messages[0].From != "Ada's Atelier" {
		t.Fatalf("message should carry the sender name, got %q", capture.messages[0].From)
	}

	// Without a default sender, delivery falls back to the platform address
	// and no FromAddress override is sent.
	if _, err := service.SetDefaultSender(ctx, fixture.businessID, nil); err != nil {
		t.Fatalf("clear default: %v", err)
	}
	service.deliver(ctx, &Send{BusinessID: fixture.businessID, Subject: "Receipt 2", Recipient: fixture.email},
		fixture.email, "Receipt 2", RenderResult{HTML: "<p>Thanks</p>", Text: "Thanks"}, settings)
	if capture.messages[1].FromAddress != "" {
		t.Fatalf("platform fallback should not override the address, got %q", capture.messages[1].FromAddress)
	}
}

func mustUUID(t *testing.T, raw string) *uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return &id
}
