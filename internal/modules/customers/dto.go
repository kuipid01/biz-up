package customers

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type CreateCustomerDTO struct {
	FirstName string  `json:"first_name"`
	LastName  string  `json:"last_name"`
	Email     *string `json:"email,omitempty"`
	Phone     *string `json:"phone,omitempty"`
	AvatarURL *string `json:"avatar_url,omitempty"`
	Notes     *string `json:"notes,omitempty"`
	Status    string  `json:"status,omitempty"`
}

type UpdateCustomerDTO struct {
	FirstName *string `json:"first_name,omitempty"`
	LastName  *string `json:"last_name,omitempty"`
	Email     *string `json:"email,omitempty"`
	Phone     *string `json:"phone,omitempty"`
	AvatarURL *string `json:"avatar_url,omitempty"`
	Notes     *string `json:"notes,omitempty"`
	Status    *string `json:"status,omitempty"`
}

type CreateIdentityDTO struct {
	Provider   string  `json:"provider"`
	Identifier string  `json:"identifier"`
	ExternalID *string `json:"external_id,omitempty"`
}

type CreateAddressDTO struct {
	Label        string   `json:"label"`
	Recipient    string   `json:"recipient"`
	Phone        *string  `json:"phone,omitempty"`
	AddressLine1 string   `json:"address_line_1"`
	AddressLine2 *string  `json:"address_line_2,omitempty"`
	City         string   `json:"city"`
	State        string   `json:"state"`
	Country      string   `json:"country"`
	PostalCode   *string  `json:"postal_code,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	Landmark     string   `json:"landmark,omitempty"`
	IsDefault    bool     `json:"is_default"`
}

type UpdateAddressDTO struct {
	Label        *string  `json:"label,omitempty"`
	Recipient    *string  `json:"recipient,omitempty"`
	Phone        *string  `json:"phone,omitempty"`
	AddressLine1 *string  `json:"address_line_1,omitempty"`
	AddressLine2 *string  `json:"address_line_2,omitempty"`
	City         *string  `json:"city,omitempty"`
	State        *string  `json:"state,omitempty"`
	Country      *string  `json:"country,omitempty"`
	PostalCode   *string  `json:"postal_code,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	Landmark     *string  `json:"landmark,omitempty"`
	IsDefault    *bool    `json:"is_default,omitempty"`
}

type CustomerImportRowPreview struct {
	ID        uuid.UUID       `json:"id"`
	RowNumber int             `json:"row_number"`
	Data      json.RawMessage `json:"data"`
	Action    string          `json:"action"`
	Status    string          `json:"status"`
	Errors    string          `json:"errors,omitempty"`
}

type CustomerImportPreviewResponse struct {
	ID         uuid.UUID                  `json:"id"`
	FileName   string                     `json:"file_name"`
	Status     ImportStatus               `json:"status"`
	TotalRows  int                        `json:"total_rows"`
	ErrorCount int                        `json:"error_count"`
	CreatedAt  time.Time                  `json:"created_at"`
	Rows       []CustomerImportRowPreview `json:"rows"`
}
