package handler

import (
	"errors"
	"net/mail"
	"strings"
)

func validateBareEmail(raw string) (string, error) {
	clean := strings.TrimSpace(strings.ToLower(raw))
	if clean == "" {
		return "", errors.New("email is required")
	}
	if len(clean) > 255 {
		return "", errors.New("email must not exceed 255 characters")
	}
	if strings.ContainsAny(clean, "\r\n") {
		return "", errors.New("invalid email address format")
	}
	parsed, err := mail.ParseAddress(clean)
	if err != nil || !strings.EqualFold(parsed.Address, clean) {
		return "", errors.New("invalid email address format")
	}
	return clean, nil
}

type SignupRequest struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Password  string `json:"password"`
}

func (r *SignupRequest) Validate() error {
	r.FirstName = strings.TrimSpace(r.FirstName)
	r.LastName = strings.TrimSpace(r.LastName)

	if r.FirstName == "" {
		return errors.New("first_name is required")
	}
	if len(r.FirstName) > 100 {
		return errors.New("first_name must not exceed 100 characters")
	}
	if len(r.LastName) > 100 {
		return errors.New("last_name must not exceed 100 characters")
	}
	if strings.ContainsAny(r.FirstName, "\r\n") || strings.ContainsAny(r.LastName, "\r\n") {
		return errors.New("name must not contain newline characters")
	}

	email, err := validateBareEmail(r.Email)
	if err != nil {
		return err
	}
	r.Email = email

	if len(r.Password) < 8 {
		return errors.New("password must be at least 8 characters long")
	}
	if len(r.Password) > 72 {
		return errors.New("password must not exceed 72 bytes")
	}
	return nil
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (r *LoginRequest) Validate() error {
	r.Email = strings.TrimSpace(strings.ToLower(r.Email))
	if r.Email == "" {
		return errors.New("email is required")
	}
	if len(r.Email) > 255 {
		return errors.New("email must not exceed 255 characters")
	}
	if r.Password == "" {
		return errors.New("password is required")
	}
	if len(r.Password) > 72 {
		return errors.New("password must not exceed 72 bytes")
	}
	return nil
}

type RefreshTokenRequest struct {
	RefreshToken string `json:"refresh_token,omitempty"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email"`
}

func (r *ForgotPasswordRequest) Validate() error {
	email, err := validateBareEmail(r.Email)
	if err != nil {
		return err
	}
	r.Email = email
	return nil
}

type ResetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
	Password    string `json:"password,omitempty"`
}

func (r *ResetPasswordRequest) Validate() error {
	r.Token = strings.TrimSpace(r.Token)
	if r.Token == "" {
		return errors.New("reset token is required")
	}
	if r.NewPassword == "" && r.Password != "" {
		r.NewPassword = r.Password
	}
	if len(r.NewPassword) < 8 {
		return errors.New("password must be at least 8 characters long")
	}
	if len(r.NewPassword) > 72 {
		return errors.New("password must not exceed 72 bytes")
	}
	return nil
}

type VerifyEmailRequest struct {
	Token string `json:"token"`
}

func (r *VerifyEmailRequest) Validate() error {
	r.Token = strings.TrimSpace(r.Token)
	if r.Token == "" {
		return errors.New("verification token is required")
	}
	return nil
}

type ResendVerificationRequest struct {
	Email string `json:"email"`
}

func (r *ResendVerificationRequest) Validate() error {
	email, err := validateBareEmail(r.Email)
	if err != nil {
		return err
	}
	r.Email = email
	return nil
}
