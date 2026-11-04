package dto

import (
	"fmt"
	"strings"
	"time"
)

type UpdateProfileRequest struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
}

func (request *UpdateProfileRequest) Validate() error {
	request.FirstName = strings.TrimSpace(request.FirstName)
	request.LastName = strings.TrimSpace(request.LastName)
	request.Phone = strings.TrimSpace(request.Phone)
	if request.FirstName == "" || len(request.FirstName) > 100 ||
		request.LastName == "" || len(request.LastName) > 100 {
		return fmt.Errorf("first_name and last_name are required and must be at most 100 characters")
	}
	if len(request.Phone) > 32 {
		return fmt.Errorf("phone must be at most 32 characters")
	}
	return nil
}

type UserResponse struct {
	ID              string     `json:"id"`
	FirstName       string     `json:"first_name"`
	LastName        string     `json:"last_name"`
	Email           string     `json:"email"`
	Phone           string     `json:"phone"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}
