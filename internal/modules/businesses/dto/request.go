package dto

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type CreateBusinessRequest struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	BusinessType string          `json:"business_type"`
	Country      string          `json:"country"`
	Currency     string          `json:"currency"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
}

type UpdateBusinessRequest struct {
	Name         *string          `json:"name"`
	Description  *string          `json:"description"`
	BusinessType *string          `json:"business_type"`
	Country      *string          `json:"country"`
	Currency     *string          `json:"currency"`
	Metadata     *json.RawMessage `json:"metadata"`
}

func (request *UpdateBusinessRequest) Validate() error {
	if request.Name == nil && request.Description == nil && request.BusinessType == nil &&
		request.Country == nil && request.Currency == nil && request.Metadata == nil {
		return fmt.Errorf("at least one business field must be provided")
	}
	if request.Name != nil {
		*request.Name = strings.TrimSpace(*request.Name)
		if *request.Name == "" || len(*request.Name) > 200 {
			return fmt.Errorf("name is required and must be at most 200 characters")
		}
	}
	if request.Description != nil {
		*request.Description = strings.TrimSpace(*request.Description)
		if len(*request.Description) > 2000 {
			return fmt.Errorf("description must be at most 2000 characters")
		}
	}
	if request.BusinessType != nil {
		*request.BusinessType = strings.TrimSpace(*request.BusinessType)
		if *request.BusinessType == "" || len(*request.BusinessType) > 100 {
			return fmt.Errorf("business_type is required and must be at most 100 characters")
		}
	}
	if request.Country != nil {
		*request.Country = strings.ToUpper(strings.TrimSpace(*request.Country))
		if len(*request.Country) != 2 {
			return fmt.Errorf("country must be an ISO 3166-1 alpha-2 code")
		}
		for _, character := range *request.Country {
			if character < 'A' || character > 'Z' {
				return fmt.Errorf("country code must contain uppercase ASCII letters")
			}
		}
	}
	if request.Currency != nil {
		*request.Currency = strings.ToUpper(strings.TrimSpace(*request.Currency))
		if len(*request.Currency) != 3 {
			return fmt.Errorf("currency must be an ISO 4217 code")
		}
		for _, character := range *request.Currency {
			if character < 'A' || character > 'Z' {
				return fmt.Errorf("currency code must contain uppercase ASCII letters")
			}
		}
	}
	if request.Metadata != nil {
		if len(*request.Metadata) > 32768 {
			return fmt.Errorf("metadata must not exceed 32 KiB")
		}
		var metadata map[string]json.RawMessage
		if err := json.Unmarshal(*request.Metadata, &metadata); err != nil || metadata == nil {
			return fmt.Errorf("metadata must be a JSON object")
		}
	}
	return nil
}

func (request *CreateBusinessRequest) Validate() error {
	request.Name = strings.TrimSpace(request.Name)
	request.Description = strings.TrimSpace(request.Description)
	request.BusinessType = strings.TrimSpace(request.BusinessType)
	request.Country = strings.ToUpper(strings.TrimSpace(request.Country))
	request.Currency = strings.ToUpper(strings.TrimSpace(request.Currency))
	if request.Name == "" || len(request.Name) > 200 ||
		len(request.Description) > 2000 ||
		request.BusinessType == "" || len(request.BusinessType) > 100 {
		return fmt.Errorf("name and business_type are required; description must be at most 2000 characters")
	}
	if len(request.Country) != 2 || len(request.Currency) != 3 {
		return fmt.Errorf("country must be an ISO 3166-1 alpha-2 code and currency an ISO 4217 code")
	}
	for _, character := range request.Country + request.Currency {
		if character < 'A' || character > 'Z' {
			return fmt.Errorf("country and currency codes must contain letters only")
		}
	}
	if len(request.Metadata) == 0 {
		request.Metadata = json.RawMessage(`{}`)
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(request.Metadata, &metadata); err != nil || metadata == nil {
		return fmt.Errorf("metadata must be a JSON object")
	}
	if len(request.Metadata) > 32768 {
		return fmt.Errorf("metadata must not exceed 32 KiB")
	}
	return nil
}

type BusinessResponse struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	BusinessType         string          `json:"business_type"`
	Country              string          `json:"country"`
	Currency             string          `json:"currency"`
	Metadata             json.RawMessage `json:"metadata"`
	Status               string          `json:"status"`
	DeletionRequestedAt  *time.Time      `json:"deletion_requested_at,omitempty"`
	DeletionScheduledFor *time.Time      `json:"deletion_scheduled_for,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

// DeleteWorkspaceRequest confirms voluntary workspace deletion. ConfirmName
// must exactly match the workspace name; Password is checked when the owner
// account has a password.
type DeleteWorkspaceRequest struct {
	ConfirmName string `json:"confirm_name"`
	Password    string `json:"password"`
}
