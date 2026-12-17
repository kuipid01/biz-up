package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Category struct {
	ID         uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID *uuid.UUID     `gorm:"type:uuid;uniqueIndex:categories_business_key,priority:1" json:"business_id,omitempty"`
	Key        string         `gorm:"type:varchar(100);not null;uniqueIndex:categories_business_key,priority:2" json:"key"`
	Name       string         `gorm:"type:varchar(200);not null" json:"name"`
	Status     string         `gorm:"type:varchar(20);not null;default:active;index" json:"status"`
	CreatedAt  time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt  gorm.DeletedAt `gorm:"index" json:"-"`
}

type CategoryAttributeDefinition struct {
	ID              uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	CategoryID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:category_attribute_key,priority:1" json:"category_id"`
	Key             string    `gorm:"type:varchar(100);not null;uniqueIndex:category_attribute_key,priority:2" json:"key"`
	Label           string    `gorm:"type:varchar(200);not null" json:"label"`
	ValueType       string    `gorm:"type:varchar(30);not null" json:"value_type"`
	Required        bool      `gorm:"-" json:"required"`
	Unit            string    `gorm:"type:varchar(50);not null;default:''" json:"unit"`
	ValidationRules JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"validation_rules"`
	CreatedAt       time.Time `gorm:"not null;default:now()" json:"created_at"`
}

type CategoryAttributeSchemaVersion struct {
	ID          uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	CategoryID  uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:category_schema_version,priority:1" json:"category_id"`
	Version     int        `gorm:"not null;uniqueIndex:category_schema_version,priority:2" json:"version"`
	Status      string     `gorm:"type:varchar(20);not null;default:draft" json:"status"`
	PublishedAt *time.Time `gorm:"type:timestamptz" json:"published_at,omitempty"`
	CreatedAt   time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type CategorySchemaAttribute struct {
	SchemaVersionID uuid.UUID `gorm:"type:uuid;primaryKey" json:"schema_version_id"`
	CategoryID      uuid.UUID `gorm:"type:uuid;not null" json:"category_id"`
	DefinitionID    uuid.UUID `gorm:"type:uuid;primaryKey" json:"definition_id"`
	Required        bool      `gorm:"not null;default:false" json:"required"`
	Overrides       JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"overrides"`
}

type BusinessAttributeDefinition struct {
	ID              uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:business_attribute_key,priority:1" json:"business_id"`
	Key             string    `gorm:"type:varchar(100);not null;uniqueIndex:business_attribute_key,priority:2" json:"key"`
	Label           string    `gorm:"type:varchar(200);not null" json:"label"`
	ValueType       string    `gorm:"type:varchar(30);not null" json:"value_type"`
	Unit            string    `gorm:"type:varchar(50);not null;default:''" json:"unit"`
	ValidationRules JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"validation_rules"`
	CreatedAt       time.Time `gorm:"not null;default:now()" json:"created_at"`
}

type BusinessSchemaVersion struct {
	ID                      uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID              uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:business_schema_version,priority:1" json:"business_id"`
	CategoryID              uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:business_schema_version,priority:2" json:"category_id"`
	CategorySchemaVersionID uuid.UUID  `gorm:"type:uuid;not null;index" json:"category_schema_version_id"`
	Version                 int        `gorm:"not null;uniqueIndex:business_schema_version,priority:3" json:"version"`
	Status                  string     `gorm:"type:varchar(20);not null;default:draft" json:"status"`
	PublishedAt             *time.Time `gorm:"type:timestamptz" json:"published_at,omitempty"`
	CreatedAt               time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type BusinessSchemaAttribute struct {
	SchemaVersionID uuid.UUID `gorm:"type:uuid;primaryKey" json:"schema_version_id"`
	BusinessID      uuid.UUID `gorm:"type:uuid;not null" json:"business_id"`
	DefinitionID    uuid.UUID `gorm:"type:uuid;primaryKey" json:"definition_id"`
	Required        bool      `gorm:"not null;default:false" json:"required"`
	Overrides       JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"overrides"`
}

type ProductStatus string

const (
	ProductStatusDraft    ProductStatus = "draft"
	ProductStatusActive   ProductStatus = "active"
	ProductStatusArchived ProductStatus = "archived"
)

type Product struct {
	ID              uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID      uuid.UUID        `gorm:"type:uuid;not null;index:products_business_category_status,priority:1" json:"business_id"`
	CategoryID      uuid.UUID        `gorm:"type:uuid;not null;index:products_business_category_status,priority:2" json:"category_id"`
	SchemaVersionID uuid.UUID        `gorm:"type:uuid;not null;index" json:"schema_version_id"`
	Title           string           `gorm:"type:varchar(250);not null" json:"title"`
	Description     string           `gorm:"type:text;not null;default:''" json:"description"`
	Status          ProductStatus    `gorm:"type:varchar(20);not null;default:draft;index:products_business_category_status,priority:3" json:"status"`
	Attributes      JSONB            `gorm:"type:jsonb;not null;default:'{}'" json:"attributes"`
	ExtraData       JSONB            `gorm:"type:jsonb;not null;default:'{}'" json:"extra_data"`
	Images          JSONB            `gorm:"type:jsonb;not null;default:'[]'" json:"images"`
	Videos          JSONB            `gorm:"type:jsonb;not null;default:'[]'" json:"videos"`
	CreatedAt       time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt       time.Time        `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt       gorm.DeletedAt   `gorm:"index" json:"-"`
	Variants        []ProductVariant `gorm:"foreignKey:ProductID" json:"variants,omitempty"`
}

type ProductVariant struct {
	ID               uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:product_variants_business_sku,priority:1" json:"business_id"`
	ProductID        uuid.UUID      `gorm:"type:uuid;not null;index" json:"product_id"`
	SKU              string         `gorm:"type:varchar(100);not null;uniqueIndex:product_variants_business_sku,priority:2" json:"sku"`
	NormalPriceMinor int64          `gorm:"not null;default:0" json:"normal_price_minor"`
	// StockQuantity is nil when the merchant does not track stock for this
	// variant. A tracked variant can never go below zero.
	StockQuantity     *int           `gorm:"column:stock_quantity" json:"stock_quantity"`
	LowStockThreshold int            `gorm:"column:low_stock_threshold;not null;default:0" json:"low_stock_threshold"`
	Barcode          string         `gorm:"type:varchar(100);not null;default:''" json:"barcode"`
	Status           ProductStatus  `gorm:"type:varchar(20);not null;default:draft;index" json:"status"`
	Options          JSONB          `gorm:"type:jsonb;not null;default:'{}'" json:"options"`
	Attributes       JSONB          `gorm:"type:jsonb;not null;default:'{}'" json:"attributes"`
	ExtraData        JSONB          `gorm:"type:jsonb;not null;default:'{}'" json:"extra_data"`
	Images           JSONB          `gorm:"type:jsonb;not null;default:'[]'" json:"images"`
	Videos           JSONB          `gorm:"type:jsonb;not null;default:'[]'" json:"videos"`
	CreatedAt        time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`
}

type StockMovement struct {
	ID            uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID    uuid.UUID  `gorm:"type:uuid;not null;index:stock_movements_business_created,priority:1" json:"business_id"`
	ProductID     uuid.UUID  `gorm:"type:uuid;not null" json:"product_id"`
	VariantID     uuid.UUID  `gorm:"type:uuid;not null;index:stock_movements_variant_created,priority:2" json:"variant_id"`
	OrderID       *uuid.UUID `gorm:"type:uuid" json:"order_id,omitempty"`
	Delta         int        `gorm:"not null" json:"delta"`
	QuantityAfter int        `gorm:"column:quantity_after;not null" json:"quantity_after"`
	Reason        string     `gorm:"type:varchar(40);not null;default:'manual_edit'" json:"reason"`
	ActorUserID   *uuid.UUID `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	CreatedAt     time.Time  `gorm:"not null;default:now();index:stock_movements_business_created,priority:2;index:stock_movements_variant_created,priority:3" json:"created_at"`
}

func (StockMovement) TableName() string { return "stock_movements" }

type ProductDataProvenance struct {
	ID               uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ProductID        *uuid.UUID `gorm:"type:uuid;index" json:"product_id,omitempty"`
	ProductVariantID *uuid.UUID `gorm:"type:uuid;index" json:"product_variant_id,omitempty"`
	FieldKey         string     `gorm:"type:varchar(150);not null" json:"field_key"`
	Source           string     `gorm:"type:varchar(30);not null" json:"source"`
	PreviousValue    JSONB      `gorm:"type:jsonb" json:"previous_value,omitempty"`
	NewValue         JSONB      `gorm:"type:jsonb" json:"new_value,omitempty"`
	Confidence       *float64   `gorm:"type:numeric(5,4)" json:"confidence,omitempty"`
	ReviewStatus     string     `gorm:"type:varchar(20);not null;default:not_required" json:"review_status"`
	ImportRowID      *uuid.UUID `gorm:"type:uuid;index" json:"import_row_id,omitempty"`
	ActorUserID      *uuid.UUID `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	ReviewedByUserID *uuid.UUID `gorm:"type:uuid" json:"reviewed_by_user_id,omitempty"`
	ReviewedAt       *time.Time `gorm:"type:timestamptz" json:"reviewed_at,omitempty"`
	CreatedAt        time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (ProductDataProvenance) TableName() string {
	return "product_data_provenance"
}

type ProductImport struct {
	ID                uuid.UUID              `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID              `gorm:"type:uuid;not null;index:product_imports_business_status,priority:1" json:"business_id"`
	CreatedByUserID   uuid.UUID              `gorm:"type:uuid;not null" json:"created_by_user_id"`
	SourcePlatform    string                 `gorm:"type:varchar(30);not null;default:custom" json:"source_platform"`
	Status            string                 `gorm:"type:varchar(30);not null;default:uploaded;index:product_imports_business_status,priority:2" json:"status"`
	OriginalFileRef   string                 `gorm:"type:text;not null" json:"original_file_ref"`
	OriginalFilename  string                 `gorm:"type:varchar(255);not null;default:''" json:"original_filename"`
	FileMIMEType      string                 `gorm:"type:varchar(150);not null;default:''" json:"file_mime_type"`
	FileSizeBytes     int64                  `gorm:"not null;default:0" json:"file_size_bytes"`
	FileSHA256        string                 `gorm:"type:char(64);not null" json:"file_sha256"`
	DetectedStructure JSONB                  `gorm:"type:jsonb;not null;default:'{}'" json:"detected_structure"`
	ErrorSummary      JSONB                  `gorm:"type:jsonb;not null;default:'[]'" json:"error_summary"`
	TotalRows         int                    `gorm:"not null;default:0" json:"total_rows"`
	ValidRows         int                    `gorm:"not null;default:0" json:"valid_rows"`
	FailedRows        int                    `gorm:"not null;default:0" json:"failed_rows"`
	ApprovedAt        *time.Time             `gorm:"type:timestamptz" json:"approved_at,omitempty"`
	CompletedAt       *time.Time             `gorm:"type:timestamptz" json:"completed_at,omitempty"`
	CreatedAt         time.Time              `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time              `gorm:"not null;default:now()" json:"updated_at"`
	Rows              []ProductImportRow     `gorm:"foreignKey:ImportID" json:"-"`
	Mappings          []ProductImportMapping `gorm:"foreignKey:ImportID" json:"-"`
}

type ProductImportMapping struct {
	ID                    uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ImportID              uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:product_import_mapping_version,priority:1" json:"import_id"`
	BusinessID            uuid.UUID  `gorm:"type:uuid;not null" json:"business_id"`
	Version               int        `gorm:"not null;uniqueIndex:product_import_mapping_version,priority:2" json:"version"`
	TargetSchemaVersionID uuid.UUID  `gorm:"type:uuid;not null" json:"target_schema_version_id"`
	MappingConfig         JSONB      `gorm:"type:jsonb;not null" json:"mapping_config"`
	Status                string     `gorm:"type:varchar(20);not null;default:draft" json:"status"`
	CreatedByUserID       uuid.UUID  `gorm:"type:uuid;not null" json:"created_by_user_id"`
	ApprovedByUserID      *uuid.UUID `gorm:"type:uuid" json:"approved_by_user_id,omitempty"`
	ApprovedAt            *time.Time `gorm:"type:timestamptz" json:"approved_at,omitempty"`
	CreatedAt             time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type ProductImportRow struct {
	ID               uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ImportID         uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:product_import_row_number,priority:1" json:"import_id"`
	BusinessID       uuid.UUID  `gorm:"type:uuid;not null" json:"business_id"`
	MappingID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"mapping_id"`
	RowNumber        int        `gorm:"not null;uniqueIndex:product_import_row_number,priority:2" json:"row_number"`
	RawData          JSONB      `gorm:"type:jsonb;not null" json:"raw_data"`
	CandidateData    JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"candidate_data"`
	GroupingKey      string     `gorm:"type:varchar(255);not null;default:''" json:"grouping_key"`
	ParentRowID      *uuid.UUID `gorm:"type:uuid" json:"parent_row_id,omitempty"`
	DuplicateMatches JSONB      `gorm:"type:jsonb;not null;default:'[]'" json:"duplicate_matches"`
	ValidationErrors JSONB      `gorm:"type:jsonb;not null;default:'[]'" json:"validation_errors"`
	Status           string     `gorm:"type:varchar(20);not null;default:staged;index" json:"status"`
	ApprovedAt       *time.Time `gorm:"type:timestamptz" json:"approved_at,omitempty"`
	ApprovedByUserID *uuid.UUID `gorm:"type:uuid" json:"approved_by_user_id,omitempty"`
	ResultProductID  *uuid.UUID `gorm:"type:uuid" json:"result_product_id,omitempty"`
	ResultVariantID  *uuid.UUID `gorm:"type:uuid" json:"result_variant_id,omitempty"`
	CreatedAt        time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt        time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

type Customer struct {
	ID         uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID      `gorm:"type:uuid;not null;index" json:"business_id"`
	UserID     *uuid.UUID     `gorm:"type:uuid;index" json:"user_id,omitempty"`
	Status     string         `gorm:"type:varchar(20);not null;default:active" json:"status"`
	CreatedAt  time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt  gorm.DeletedAt `gorm:"index" json:"-"`
}

type CustomerCategoryPreference struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	CustomerID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:customer_category_preference,priority:1" json:"customer_id"`
	CategoryID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:customer_category_preference,priority:2" json:"category_id"`
	Rank       int       `gorm:"not null" json:"rank"`
	CreatedAt  time.Time `gorm:"not null;default:now()" json:"created_at"`
}

type CustomerBudgetPreference struct {
	ID             uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	CustomerID     uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`
	Currency       string    `gorm:"type:char(3);not null" json:"currency"`
	MinAmountMinor *int64    `json:"min_amount_minor,omitempty"`
	MaxAmountMinor *int64    `json:"max_amount_minor,omitempty"`
	UpdatedAt      time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

type CustomerAttributePreference struct {
	ID             uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	CustomerID     uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`
	AttributeKey   string    `gorm:"type:varchar(100);not null" json:"attribute_key"`
	PreferredValue JSONB     `gorm:"type:jsonb;not null" json:"preferred_value"`
	CreatedAt      time.Time `gorm:"not null;default:now()" json:"created_at"`
}

type CustomerSegment struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:customer_segment_business_key,priority:1" json:"business_id"`
	Key        string    `gorm:"type:varchar(100);not null;uniqueIndex:customer_segment_business_key,priority:2" json:"key"`
	Name       string    `gorm:"type:varchar(200);not null" json:"name"`
	Status     string    `gorm:"type:varchar(20);not null;default:active" json:"status"`
}

type CustomerSegmentMembership struct {
	ID            uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"customer_id"`
	SegmentID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"segment_id"`
	EffectiveFrom time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo   *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
}

type BusinessPricingPolicy struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID  `gorm:"type:uuid;not null;index:business_pricing_policy_version,priority:1" json:"business_id"`
	Version            int        `gorm:"not null;uniqueIndex:business_pricing_policy_version,priority:2" json:"version"`
	Currency           string     `gorm:"type:char(3);not null" json:"currency"`
	MinAmountMinor     int64      `gorm:"not null" json:"min_amount_minor"`
	MaxAmountMinor     int64      `gorm:"not null" json:"max_amount_minor"`
	MaxDiscountBPS     int        `gorm:"not null" json:"max_discount_bps"`
	NegotiationEnabled bool       `gorm:"not null;default:false" json:"negotiation_enabled"`
	EffectiveFrom      time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo        *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
	CreatedAt          time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type CategoryPricingPolicy struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	CategoryID         uuid.UUID  `gorm:"type:uuid;not null;index" json:"category_id"`
	Currency           string     `gorm:"type:char(3);not null" json:"currency"`
	ListPriceMinor     *int64     `json:"list_price_minor,omitempty"`
	MinAmountMinor     *int64     `json:"min_amount_minor,omitempty"`
	MaxDiscountBPS     *int       `json:"max_discount_bps,omitempty"`
	NegotiationEnabled *bool      `json:"negotiation_enabled,omitempty"`
	EffectiveFrom      time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo        *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
}

type ProductPricingPolicy struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	ProductID          *uuid.UUID `gorm:"type:uuid;index" json:"product_id,omitempty"`
	ProductVariantID   *uuid.UUID `gorm:"type:uuid;index" json:"product_variant_id,omitempty"`
	Currency           string     `gorm:"type:char(3);not null" json:"currency"`
	ListPriceMinor     *int64     `json:"list_price_minor,omitempty"`
	MinAmountMinor     *int64     `json:"min_amount_minor,omitempty"`
	MaxDiscountBPS     *int       `json:"max_discount_bps,omitempty"`
	NegotiationEnabled *bool      `json:"negotiation_enabled,omitempty"`
	EffectiveFrom      time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo        *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
}

type CustomerPricingPolicy struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"customer_id"`
	ProductID      *uuid.UUID `gorm:"type:uuid;index" json:"product_id,omitempty"`
	Currency       string     `gorm:"type:char(3);not null" json:"currency"`
	PriceMinor     *int64     `json:"price_minor,omitempty"`
	MaxDiscountBPS *int       `json:"max_discount_bps,omitempty"`
	EffectiveFrom  time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo    *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
}

type CustomerSegmentPricingPolicy struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	SegmentID      uuid.UUID  `gorm:"type:uuid;not null;index" json:"segment_id"`
	CategoryID     *uuid.UUID `gorm:"type:uuid;index" json:"category_id,omitempty"`
	Currency       string     `gorm:"type:char(3);not null" json:"currency"`
	PriceMinor     *int64     `json:"price_minor,omitempty"`
	MaxDiscountBPS *int       `json:"max_discount_bps,omitempty"`
	EffectiveFrom  time.Time  `gorm:"not null" json:"effective_from"`
	EffectiveTo    *time.Time `gorm:"type:timestamptz" json:"effective_to,omitempty"`
}

type NegotiationSession struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID uuid.UUID    `gorm:"type:uuid;not null;index" json:"customer_id"`
	VariantID  uuid.UUID    `gorm:"type:uuid;not null;index" json:"variant_id"`
	Status     string       `gorm:"type:varchar(20);not null;index" json:"status"`
	ExpiresAt  time.Time    `gorm:"not null;index" json:"expires_at"`
	CreatedAt  time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time    `gorm:"not null;default:now()" json:"updated_at"`
	Offers     []PriceOffer `gorm:"foreignKey:SessionID" json:"-"`
}

type PriceOffer struct {
	ID                    uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	SessionID             uuid.UUID  `gorm:"type:uuid;not null;index" json:"session_id"`
	AmountMinor           int64      `gorm:"not null" json:"amount_minor"`
	Currency              string     `gorm:"type:char(3);not null" json:"currency"`
	ReferencePriceMinor   int64      `gorm:"not null" json:"reference_price_minor"`
	MinimumAllowedMinor   int64      `gorm:"not null" json:"minimum_allowed_minor"`
	MaximumAllowedMinor   int64      `gorm:"not null" json:"maximum_allowed_minor"`
	PolicyReferences      JSONB      `gorm:"type:jsonb;not null" json:"policy_references"`
	PolicyVersion         int        `gorm:"not null" json:"policy_version"`
	Status                string     `gorm:"type:varchar(20);not null;index" json:"status"`
	AIProposedAmountMinor *int64     `json:"ai_proposed_amount_minor,omitempty"`
	ExpiresAt             time.Time  `gorm:"not null;index" json:"expires_at"`
	SupersedesOfferID     *uuid.UUID `gorm:"type:uuid;index" json:"supersedes_offer_id,omitempty"`
	CreatedAt             time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type PricingAuditLog struct {
	ID          uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID  `gorm:"type:uuid;not null;index:pricing_audit_business_created,priority:1" json:"business_id"`
	SessionID   *uuid.UUID `gorm:"type:uuid;index" json:"session_id,omitempty"`
	OfferID     *uuid.UUID `gorm:"type:uuid;index" json:"offer_id,omitempty"`
	Event       string     `gorm:"type:varchar(50);not null" json:"event"`
	PolicyRefs  JSONB      `gorm:"type:jsonb;not null" json:"policy_refs"`
	Decision    string     `gorm:"type:text;not null" json:"decision"`
	ActorSource string     `gorm:"type:varchar(30);not null" json:"actor_source"`
	CreatedAt   time.Time  `gorm:"not null;default:now();index:pricing_audit_business_created,priority:2" json:"created_at"`
}

type ProductInteraction struct {
	ID         uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID  `gorm:"type:uuid;not null;index:product_interactions_business_created,priority:1" json:"business_id"`
	CustomerID *uuid.UUID `gorm:"type:uuid;index" json:"customer_id,omitempty"`
	ProductID  uuid.UUID  `gorm:"type:uuid;not null;index" json:"product_id"`
	VariantID  *uuid.UUID `gorm:"type:uuid;index" json:"variant_id,omitempty"`
	EventType  string     `gorm:"type:varchar(30);not null" json:"event_type"`
	Source     string     `gorm:"type:varchar(30);not null" json:"source"`
	OccurredAt time.Time  `gorm:"not null;index:product_interactions_business_created,priority:2" json:"occurred_at"`
}

type RecommendationHistory struct {
	ID                 uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID         uuid.UUID `gorm:"type:uuid;not null;index" json:"customer_id"`
	ModelOrRuleVersion string    `gorm:"type:varchar(100);not null" json:"model_or_rule_version"`
	ContextReferences  JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"context_references"`
	Feedback           string    `gorm:"type:varchar(30);not null;default:''" json:"feedback"`
	CreatedAt          time.Time `gorm:"not null;default:now();index" json:"created_at"`
}

type RecommendationItem struct {
	ID                      uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	RecommendationHistoryID uuid.UUID  `gorm:"type:uuid;not null;index" json:"recommendation_history_id"`
	ProductID               uuid.UUID  `gorm:"type:uuid;not null;index" json:"product_id"`
	VariantID               *uuid.UUID `gorm:"type:uuid;index" json:"variant_id,omitempty"`
	Rank                    int        `gorm:"not null" json:"rank"`
	Explanation             string     `gorm:"type:text;not null;default:''" json:"explanation"`
}
