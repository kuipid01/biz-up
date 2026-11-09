package dto

import (
	"fmt"
	"strings"
	"time"

	"github.com/kuipid01/bizup/internal/platform/validator"
)

type RegisterRequest struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Password  string `json:"password"`
}

func (request *RegisterRequest) Validate() error {
	request.FirstName = strings.TrimSpace(request.FirstName)
	request.LastName = strings.TrimSpace(request.LastName)
	if request.FirstName == "" || len(request.FirstName) > 100 {
		return fmt.Errorf("first_name is required and must be at most 100 characters")
	}
	if request.LastName == "" || len(request.LastName) > 100 {
		return fmt.Errorf("last_name is required and must be at most 100 characters")
	}
	email, err := validator.NormalizeEmail(request.Email)
	if err != nil {
		return err
	}
	request.Email = email
	if err := validator.ValidatePassword(request.Password); err != nil {
		return err
	}
	return nil
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (request *LoginRequest) Validate() error {
	email, err := validator.NormalizeEmail(request.Email)
	if err != nil {
		return err
	}
	request.Email = email
	if strings.TrimSpace(request.Password) == "" || len(request.Password) > 72 {
		return fmt.Errorf("email or password is incorrect")
	}
	return nil
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (request RefreshRequest) Validate() error {
	if strings.TrimSpace(request.RefreshToken) == "" || len(request.RefreshToken) > 128 {
		return fmt.Errorf("refresh_token is required")
	}
	return nil
}

type EmailRequest struct {
	Email string `json:"email"`
}

func (request *EmailRequest) Validate() error {
	email, err := validator.NormalizeEmail(request.Email)
	if err != nil {
		return err
	}
	request.Email = email
	return nil
}

type VerifyEmailRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

func (request *VerifyEmailRequest) Validate() error {
	email, err := validator.NormalizeEmail(request.Email)
	if err != nil {
		return err
	}
	request.Email = email
	if !validOneTimeCode(request.Code) {
		return fmt.Errorf("code must be a 6-digit code")
	}
	return nil
}

type ResetPasswordRequest struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}

func (request *ResetPasswordRequest) Validate() error {
	email, err := validator.NormalizeEmail(request.Email)
	if err != nil {
		return err
	}
	request.Email = email
	if !validOneTimeCode(request.Code) {
		return fmt.Errorf("code must be a 6-digit code")
	}
	return validator.ValidatePassword(request.NewPassword)
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (request *ChangePasswordRequest) Validate() error {
	if request.CurrentPassword == "" || len(request.CurrentPassword) > 72 {
		return fmt.Errorf("current_password is required")
	}
	return validator.ValidatePassword(request.NewPassword)
}

func validOneTimeCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

type UserResponse struct {
	ID              string     `json:"id"`
	FirstName       string     `json:"first_name"`
	LastName        string     `json:"last_name"`
	Email           string     `json:"email"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
}

type TokenResponse struct {
	TokenType        string       `json:"token_type"`
	AccessToken      string       `json:"access_token"`
	RefreshToken     string       `json:"refresh_token"`
	AccessExpiresIn  int64        `json:"access_expires_in"`
	RefreshExpiresIn int64        `json:"refresh_expires_in"`
	User             UserResponse `json:"user"`
}

type RegistrationResponse struct {
	EmailVerificationRequired bool         `json:"email_verification_required"`
	User                      UserResponse `json:"user"`
}
