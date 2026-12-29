package emailstudio

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
)

// Template is a merchant-owned email design. Blocks are the source of truth;
// compiled HTML is only ever produced by the renderer.
type Template struct {
	ID               uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID      `gorm:"type:uuid;not null;index" json:"business_id"`
	Name             string         `gorm:"type:varchar(160);not null" json:"name"`
	Description      string         `gorm:"type:text;not null;default:''" json:"description"`
	Category         string         `gorm:"type:varchar(40);not null;default:'general'" json:"category"`
	EmailType        string         `gorm:"column:email_type;type:varchar(40);not null" json:"email_type"`
	Status           string         `gorm:"type:varchar(16);not null;default:'draft'" json:"status"`
	Blocks           models.JSONB   `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	SchemaVersion    int            `gorm:"not null;default:1" json:"schema_version"`
	PublishedVersion *int           `json:"published_version,omitempty"`
	IsDefaultFor     *string        `gorm:"column:is_default_for;type:varchar(40)" json:"is_default_for,omitempty"`
	SourceHTML       string         `gorm:"column:source_html;type:text;not null;default:''" json:"-"`
	LibraryKey       *string        `gorm:"column:library_key;type:varchar(80)" json:"library_key,omitempty"`
	ForkedFromID     *uuid.UUID     `gorm:"column:forked_from_id;type:uuid" json:"forked_from_id,omitempty"`
	CreatedBy        *uuid.UUID     `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt        time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Template) TableName() string { return "email_templates" }

// TemplateVersion is immutable once written. An automation always resolves the
// published version, so editing a design cannot change what customers receive
// until the merchant publishes again.
type TemplateVersion struct {
	ID            uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	TemplateID    uuid.UUID    `gorm:"type:uuid;not null;index" json:"template_id"`
	BusinessID    uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Version       int          `gorm:"not null" json:"version"`
	Blocks        models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	CompiledHTML  string       `gorm:"column:compiled_html;type:text;not null;default:''" json:"-"`
	Variables     models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	SchemaVersion int          `gorm:"not null;default:1" json:"schema_version"`
	CreatedBy     *uuid.UUID   `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time    `gorm:"not null;default:now()" json:"created_at"`
}

func (TemplateVersion) TableName() string { return "email_template_versions" }

type TemplatePurchase struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	LibraryKey   string     `gorm:"column:library_key;type:varchar(80);not null" json:"library_key"`
	PurchasedBy  *uuid.UUID `gorm:"column:purchased_by;type:uuid" json:"purchased_by,omitempty"`
	PriceMinor   int64      `gorm:"not null;default:0" json:"price_minor"`
	Currency     string     `gorm:"type:varchar(3);not null;default:'NGN'" json:"currency"`
	UsageEventID *uuid.UUID `gorm:"column:usage_event_id;type:uuid" json:"usage_event_id,omitempty"`
	CreatedAt    time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (TemplatePurchase) TableName() string { return "email_template_purchases" }

type Settings struct {
	BusinessID     uuid.UUID    `gorm:"type:uuid;primaryKey" json:"business_id"`
	FromName       string       `gorm:"type:varchar(120);not null;default:''" json:"from_name"`
	FromEmail      string       `gorm:"type:varchar(255);not null;default:''" json:"from_email"`
	ReplyTo        string       `gorm:"type:varchar(255);not null;default:''" json:"reply_to"`
	LogoURL        string       `gorm:"column:logo_url;type:text;not null;default:''" json:"logo_url"`
	PrimaryColor   string       `gorm:"type:varchar(9);not null;default:'#0B7A3B'" json:"primary_color"`
	AccentColor    string       `gorm:"column:accent_color;type:varchar(9);not null;default:'#0B7A3B'" json:"accent_color"`
	FontFamily     string       `gorm:"type:varchar(40);not null;default:'sans'" json:"font_family"`
	FooterAddress  string       `gorm:"column:footer_address;type:text;not null;default:''" json:"footer_address"`
	LowStockAlertEmail string   `gorm:"column:low_stock_alert_email;type:varchar(255);not null;default:''" json:"low_stock_alert_email"`
	SocialLinks    models.JSONB `gorm:"column:social_links;type:jsonb;not null;default:'{}'" json:"-"`
	SenderVerified bool         `gorm:"not null;default:false" json:"sender_verified"`
	CreatedAt      time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt      time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

func (Settings) TableName() string { return "business_email_settings" }

// SenderAddress is one address a merchant may send from. Status mirrors the
// provider: an address is only usable once the provider reports it active.
type SenderAddress struct {
	ID               uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID      `gorm:"type:uuid;not null;index" json:"business_id"`
	Name             string         `gorm:"type:varchar(120);not null;default:''" json:"name"`
	Email            string         `gorm:"type:varchar(255);not null" json:"email"`
	Domain           string         `gorm:"type:varchar(255);not null" json:"domain"`
	Provider         string         `gorm:"type:varchar(20);not null;default:'brevo'" json:"provider"`
	ProviderSenderID string         `gorm:"column:provider_sender_id;type:varchar(64);not null;default:''" json:"provider_sender_id"`
	Status           string         `gorm:"type:varchar(16);not null;default:'pending'" json:"status"`
	IsDefault        bool           `gorm:"column:is_default;not null;default:false" json:"is_default"`
	CreatedBy        *uuid.UUID     `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt        time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`
}

func (SenderAddress) TableName() string { return "email_sender_addresses" }

// SenderDomain is a merchant-owned domain being authenticated with the
// provider. The DNS records are kept as returned so the settings page can show
// them again without another provider round trip.
type SenderDomain struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Domain     string       `gorm:"type:varchar(255);not null" json:"domain"`
	Provider   string       `gorm:"type:varchar(20);not null;default:'brevo'" json:"provider"`
	Status     string       `gorm:"type:varchar(16);not null;default:'pending'" json:"status"`
	DNSRecords models.JSONB `gorm:"column:dns_records;type:jsonb;not null;default:'[]'" json:"-"`
	// ChallengeToken is a per-claim TXT value. Publishing it is the only proof
	// that this business controlled the domain, because the provider's own
	// authentication is shared by every claim on the account.
	ChallengeToken    string `gorm:"column:challenge_token;type:varchar(80);not null;default:''" json:"challenge_token"`
	ChallengeVerified bool   `gorm:"column:challenge_verified;not null;default:false" json:"challenge_verified"`
	// ProviderAuthenticated mirrors Brevo's account-wide domain flag. It is kept
	// so the settings page can explain that Brevo already verified the domain
	// while this claim's ownership record is still missing.
	ProviderAuthenticated bool           `gorm:"column:provider_authenticated;not null;default:false" json:"provider_authenticated"`
	LastCheckedAt         *time.Time     `gorm:"column:last_checked_at" json:"last_checked_at,omitempty"`
	CreatedBy             *uuid.UUID     `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt             time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt             time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt             gorm.DeletedAt `gorm:"index" json:"-"`
}

func (SenderDomain) TableName() string { return "email_sender_domains" }

type Automation struct {
	ID           uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID   uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	EventKey     string       `gorm:"column:event_key;type:varchar(40);not null" json:"event_key"`
	Enabled      bool         `gorm:"not null;default:false" json:"enabled"`
	TemplateID   *uuid.UUID   `gorm:"column:template_id;type:uuid" json:"template_id,omitempty"`
	Subject      string       `gorm:"type:varchar(200);not null;default:''" json:"subject"`
	DelaySeconds int          `gorm:"not null;default:0" json:"delay_seconds"`
	Conditions   models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	CreatedAt    time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt    time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

func (Automation) TableName() string { return "email_automations" }

type Send struct {
	ID                uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	AutomationID      *uuid.UUID   `gorm:"column:automation_id;type:uuid" json:"automation_id,omitempty"`
	TemplateID        *uuid.UUID   `gorm:"column:template_id;type:uuid" json:"template_id,omitempty"`
	TemplateVersion   int          `gorm:"not null;default:0" json:"template_version"`
	EventKey          string       `gorm:"column:event_key;type:varchar(40);not null;default:''" json:"event_key"`
	EntityID          string       `gorm:"column:entity_id;type:varchar(80);not null;default:''" json:"entity_id"`
	Category          string       `gorm:"type:varchar(16);not null;default:'transactional'" json:"category"`
	Recipient         string       `gorm:"type:varchar(255);not null;default:''" json:"recipient"`
	Subject           string       `gorm:"type:varchar(255);not null;default:''" json:"subject"`
	Status            string       `gorm:"type:varchar(24);not null;default:'queued'" json:"status"`
	Provider          string       `gorm:"type:varchar(20);not null;default:'brevo'" json:"provider"`
	ProviderMessageID string       `gorm:"column:provider_message_id;type:varchar(255);not null;default:''" json:"provider_message_id"`
	IdempotencyKey    string       `gorm:"column:idempotency_key;type:varchar(200);not null;uniqueIndex" json:"-"`
	HTML              string       `gorm:"type:text;not null;default:''" json:"-"`
	Variables         models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	Error             string       `gorm:"type:text;not null;default:''" json:"error"`
	DryRun            bool         `gorm:"column:dry_run;not null;default:false" json:"dry_run"`
	QueuedAt          time.Time    `gorm:"not null;default:now()" json:"queued_at"`
	AcceptedAt        *time.Time   `json:"accepted_at,omitempty"`
	DeliveredAt       *time.Time   `json:"delivered_at,omitempty"`
	FailedAt          *time.Time   `json:"failed_at,omitempty"`
	CreatedAt         time.Time    `gorm:"not null;default:now()" json:"created_at"`
}

func (Send) TableName() string { return "email_sends" }

type ProviderEvent struct {
	ID              uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	SendID          *uuid.UUID   `gorm:"column:send_id;type:uuid" json:"send_id,omitempty"`
	BusinessID      *uuid.UUID   `gorm:"column:business_id;type:uuid" json:"business_id,omitempty"`
	Provider        string       `gorm:"type:varchar(20);not null" json:"provider"`
	ProviderEventID string       `gorm:"column:provider_event_id;type:varchar(180);not null" json:"provider_event_id"`
	EventType       string       `gorm:"column:event_type;type:varchar(40);not null" json:"event_type"`
	Payload         models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	ReceivedAt      time.Time    `gorm:"not null;default:now()" json:"received_at"`
}

func (ProviderEvent) TableName() string { return "email_provider_events" }

// OrderEmailContext is everything a transactional email needs, assembled from
// the order, its items, the customer and (when present) the shipment.
type OrderEmailContext struct {
	OrderID        uuid.UUID
	OrderNumber    string
	Currency       string
	Subtotal       int64
	Discount       int64
	DeliveryFee    int64
	Total          int64
	PaymentStatus  string
	OrderStatus    string
	CreatedAt      time.Time
	CustomerFirst  string
	CustomerLast   string
	CustomerEmail  string
	CustomerPhone  string
	Items          []OrderItemEmail
	Carrier        string
	TrackingNumber string
	TrackingURL    string
}

// CustomerEmailContext is the recipient data for events that are not tied to
// an order, such as a new customer welcome or an abandoned cart reminder.
type CustomerEmailContext struct {
	CustomerID uuid.UUID
	FirstName  string
	LastName   string
	Email      string
	Phone      string
}

type OrderItemEmail struct {
	Name      string
	Variant   string
	Quantity  int
	UnitPrice int64
	Total     int64
}
