package customers

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Customer struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`

	FirstName string  `gorm:"type:varchar(100);not null" json:"first_name"`
	LastName  string  `gorm:"type:varchar(100);not null;default:''" json:"last_name"`
	Email     *string `gorm:"type:varchar(255)" json:"email,omitempty"`
	Phone     *string `gorm:"type:varchar(50)" json:"phone,omitempty"`

	AvatarURL *string `gorm:"type:text" json:"avatar_url,omitempty"`
	Notes     *string `gorm:"type:text" json:"notes,omitempty"`

	Status string   `gorm:"type:varchar(32);not null;default:'active'" json:"status"`
	Tags   []string `gorm:"type:jsonb;serializer:json;not null;default:'[]'" json:"tags"`

	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

type CustomerIdentity struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`

	Provider   string  `gorm:"type:varchar(64);not null" json:"provider"`
	Identifier string  `gorm:"type:varchar(255);not null" json:"identifier"`
	ExternalID *string `gorm:"type:varchar(255)" json:"external_id,omitempty"`

	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

type CustomerSource struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`

	SourceType string  `gorm:"type:varchar(64);not null" json:"source_type"`
	SourceID   *string `gorm:"type:varchar(255)" json:"source_id,omitempty"`

	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
}

type CustomerAddress struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`

	Label     string  `gorm:"type:varchar(64);not null;default:''" json:"label"`
	Recipient string  `gorm:"type:varchar(100);not null;default:''" json:"recipient"`
	Phone     *string `gorm:"type:varchar(50)" json:"phone,omitempty"`

	// The table spells these with an underscore, which GORM would not infer.
	AddressLine1 string  `gorm:"column:address_line_1;type:varchar(255);not null" json:"address_line_1"`
	AddressLine2 *string `gorm:"column:address_line_2;type:varchar(255)" json:"address_line_2,omitempty"`
	City         string  `gorm:"type:varchar(100);not null;default:''" json:"city"`
	State        string  `gorm:"type:varchar(100);not null;default:''" json:"state"`
	Country      string  `gorm:"type:varchar(100);not null;default:''" json:"country"`
	PostalCode   *string `gorm:"type:varchar(32)" json:"postal_code,omitempty"`

	Latitude  *float64 `gorm:"type:double precision" json:"latitude,omitempty"`
	Longitude *float64 `gorm:"type:double precision" json:"longitude,omitempty"`
	Landmark  string   `gorm:"type:varchar(255);not null;default:''" json:"landmark,omitempty"`

	IsDefault  bool       `gorm:"not null;default:false" json:"is_default"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`

	CreatedAt time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// Import Statuses
type ImportStatus string

const (
	ImportStatusPending             ImportStatus = "pending"
	ImportStatusProcessing          ImportStatus = "processing"
	ImportStatusCompleted           ImportStatus = "completed"
	ImportStatusCompletedWithErrors ImportStatus = "completed_with_errors"
	ImportStatusFailed              ImportStatus = "failed"
)

type CustomerImport struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Status     ImportStatus `gorm:"type:varchar(50);not null;default:'pending'" json:"status"`
	FileName   string       `gorm:"type:varchar(255);not null" json:"file_name"`
	TotalRows  int          `gorm:"not null;default:0" json:"total_rows"`
	ErrorCount int          `gorm:"not null;default:0" json:"error_count"`
	CreatedAt  time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

type CustomerImportRow struct {
	ID        uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ImportID  uuid.UUID `gorm:"type:uuid;not null;index" json:"import_id"`
	RowNumber int       `gorm:"not null" json:"row_number"`
	RawData   string    `gorm:"type:text;not null" json:"raw_data"`                       // JSON representation of row
	Action    string    `gorm:"type:varchar(20);not null;default:'create'" json:"action"` // create, update, skip, conflict
	Status    string    `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Errors    string    `gorm:"type:text;not null;default:''" json:"errors,omitempty"`
	CreatedAt time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

// CustomerDeletionResult summarises what one customer deletion removed or
// anonymised. It carries counts only, never personal data.
type CustomerDeletionResult struct {
	ConversationsDeleted   int `json:"conversations_deleted"`
	OrdersAnonymised       int `json:"orders_anonymised"`
	DeliveriesAnonymised   int `json:"deliveries_anonymised"`
	ImportRowsRemoved      int `json:"import_rows_removed"`
	MediaObjectsQueued     int `json:"media_objects_queued"`
}
