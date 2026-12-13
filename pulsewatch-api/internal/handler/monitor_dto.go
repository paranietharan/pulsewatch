package handler

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"pulsewatch-api/internal/models"
	contracts "pulsewatch-contracts"
)

var validHTTPMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true,
}

var validMonitorStatuses = map[string]bool{
	"PENDING": true, "UP": true, "DOWN": true, "DEGRADED": true,
}

type CreateMonitorRequest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	Method             string            `json:"method"`
	IntervalSeconds    int               `json:"interval_seconds"`
	TimeoutSeconds     int               `json:"timeout_seconds"`
	ExpectedStatusCode int               `json:"expected_status_code"`
	Headers            map[string]string `json:"headers"`
	Body               string            `json:"body"`
	SSLCheckEnabled    *bool             `json:"ssl_check_enabled"`
	FailureThreshold   int               `json:"failure_threshold"`
	RecoveryThreshold  int               `json:"recovery_threshold"`
	AlertChannelIDs    []uuid.UUID       `json:"alert_channel_ids"`
}

func (r *CreateMonitorRequest) Validate(guards ...*contracts.URLGuard) error {
	guard := resolveGuard(guards)

	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return fmt.Errorf("name is required")
	}
	if len(r.Name) > 150 {
		return fmt.Errorf("name cannot exceed 150 characters")
	}
	if strings.ContainsAny(r.Name, "\r\n") {
		return fmt.Errorf("name cannot contain newline characters")
	}

	r.URL = strings.TrimSpace(r.URL)
	if r.URL == "" {
		return fmt.Errorf("url is required")
	}
	if _, err := guard.ValidateTargetURL(r.URL); err != nil {
		return fmt.Errorf("invalid target url: %w", err)
	}

	if r.Method == "" {
		r.Method = "GET"
	} else {
		r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
		if !validHTTPMethods[r.Method] {
			return fmt.Errorf("unsupported HTTP method: %s", r.Method)
		}
	}

	if r.IntervalSeconds == 0 {
		r.IntervalSeconds = 60
	} else if r.IntervalSeconds < 10 || r.IntervalSeconds > 86400 {
		return fmt.Errorf("interval_seconds must be between 10 and 86400")
	}

	if r.TimeoutSeconds == 0 {
		r.TimeoutSeconds = 10
	} else if r.TimeoutSeconds < 1 || r.TimeoutSeconds > 60 {
		return fmt.Errorf("timeout_seconds must be between 1 and 60")
	}
	if r.TimeoutSeconds > r.IntervalSeconds {
		return fmt.Errorf("timeout_seconds cannot be greater than interval_seconds")
	}

	if r.ExpectedStatusCode == 0 {
		r.ExpectedStatusCode = 200
	} else if r.ExpectedStatusCode < 100 || r.ExpectedStatusCode > 599 {
		return fmt.Errorf("expected_status_code must be between 100 and 599")
	}

	if r.FailureThreshold == 0 {
		r.FailureThreshold = 3
	} else if r.FailureThreshold < 1 || r.FailureThreshold > 10 {
		return fmt.Errorf("failure_threshold must be between 1 and 10")
	}

	if r.RecoveryThreshold == 0 {
		r.RecoveryThreshold = 2
	} else if r.RecoveryThreshold < 1 || r.RecoveryThreshold > 10 {
		return fmt.Errorf("recovery_threshold must be between 1 and 10")
	}

	if r.Headers == nil {
		r.Headers = make(map[string]string)
	}
	for k, v := range r.Headers {
		if strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("headers cannot contain newline characters")
		}
	}

	return nil
}

type UpdateMonitorRequest struct {
	Name               *string           `json:"name"`
	URL                *string           `json:"url"`
	Method             *string           `json:"method"`
	IntervalSeconds    *int              `json:"interval_seconds"`
	TimeoutSeconds     *int              `json:"timeout_seconds"`
	ExpectedStatusCode *int              `json:"expected_status_code"`
	Headers            map[string]string `json:"headers"`
	Body               *string           `json:"body"`
	SSLCheckEnabled    *bool             `json:"ssl_check_enabled"`
	FailureThreshold   *int              `json:"failure_threshold"`
	RecoveryThreshold  *int              `json:"recovery_threshold"`
	AlertChannelIDs    *[]uuid.UUID      `json:"alert_channel_ids"`
}

func (r *UpdateMonitorRequest) Validate(guards ...*contracts.URLGuard) error {
	guard := resolveGuard(guards)

	if r.Name != nil {
		trimmed := strings.TrimSpace(*r.Name)
		if trimmed == "" {
			return fmt.Errorf("name cannot be empty")
		}
		if len(trimmed) > 150 {
			return fmt.Errorf("name cannot exceed 150 characters")
		}
		if strings.ContainsAny(trimmed, "\r\n") {
			return fmt.Errorf("name cannot contain newline characters")
		}
		*r.Name = trimmed
	}

	if r.URL != nil {
		trimmed := strings.TrimSpace(*r.URL)
		if trimmed == "" {
			return fmt.Errorf("url cannot be empty")
		}
		if _, err := guard.ValidateTargetURL(trimmed); err != nil {
			return fmt.Errorf("invalid target url: %w", err)
		}
		*r.URL = trimmed
	}

	if r.Method != nil {
		upper := strings.ToUpper(strings.TrimSpace(*r.Method))
		if !validHTTPMethods[upper] {
			return fmt.Errorf("unsupported HTTP method: %s", upper)
		}
		*r.Method = upper
	}

	if r.IntervalSeconds != nil && (*r.IntervalSeconds < 10 || *r.IntervalSeconds > 86400) {
		return fmt.Errorf("interval_seconds must be between 10 and 86400")
	}
	if r.TimeoutSeconds != nil && (*r.TimeoutSeconds < 1 || *r.TimeoutSeconds > 60) {
		return fmt.Errorf("timeout_seconds must be between 1 and 60")
	}
	if r.ExpectedStatusCode != nil && (*r.ExpectedStatusCode < 100 || *r.ExpectedStatusCode > 599) {
		return fmt.Errorf("expected_status_code must be between 100 and 599")
	}
	if r.FailureThreshold != nil && (*r.FailureThreshold < 1 || *r.FailureThreshold > 10) {
		return fmt.Errorf("failure_threshold must be between 1 and 10")
	}
	if r.RecoveryThreshold != nil && (*r.RecoveryThreshold < 1 || *r.RecoveryThreshold > 10) {
		return fmt.Errorf("recovery_threshold must be between 1 and 10")
	}
	for k, v := range r.Headers {
		if strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("headers cannot contain newline characters")
		}
	}

	return nil
}

type CreateAlertChannelRequest struct {
	Type   string          `json:"type"`
	Name   string          `json:"name"`
	Config json.RawMessage `json:"config"`
}

func (r *CreateAlertChannelRequest) Validate(guards ...*contracts.URLGuard) error {
	guard := resolveGuard(guards)

	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	if r.Type != "EMAIL" && r.Type != "WEBHOOK" {
		return fmt.Errorf("type must be either EMAIL or WEBHOOK")
	}

	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return fmt.Errorf("name is required")
	}
	if len(r.Name) > 100 {
		return fmt.Errorf("name cannot exceed 100 characters")
	}

	normalizedConfig, err := validateAndNormalizeChannelConfig(r.Type, r.Config, guard, "")
	if err != nil {
		return err
	}
	r.Config = normalizedConfig
	return nil
}

type UpdateAlertChannelRequest struct {
	Name      *string         `json:"name"`
	Config    json.RawMessage `json:"config"`
	IsEnabled *bool           `json:"is_enabled"`
}

func validateAndNormalizeChannelConfig(chType string, raw json.RawMessage, guard *contracts.URLGuard, existingSecret string) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil, fmt.Errorf("config is required")
	}

	switch chType {
	case "EMAIL":
		var cfg struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("invalid EMAIL config JSON")
		}
		email, err := validateBareEmail(cfg.Email)
		if err != nil {
			return nil, fmt.Errorf("invalid alert email: %w", err)
		}
		return json.Marshal(map[string]string{"email": email})

	case "WEBHOOK":
		var cfg struct {
			URL    string `json:"url"`
			Secret string `json:"secret,omitempty"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("invalid WEBHOOK config JSON")
		}
		cfg.URL = strings.TrimSpace(cfg.URL)
		if cfg.URL == "" {
			return nil, fmt.Errorf("webhook config url is required")
		}
		if _, err := guard.ValidateTargetURL(cfg.URL); err != nil {
			return nil, fmt.Errorf("invalid webhook target url: %w", err)
		}
		if len(cfg.Secret) > 256 {
			return nil, fmt.Errorf("webhook secret cannot exceed 256 characters")
		}
		if cfg.Secret == models.MaskedSecretPlaceholder {
			cfg.Secret = existingSecret
		}
		out := map[string]string{"url": cfg.URL}
		if cfg.Secret != "" {
			out["secret"] = cfg.Secret
		}
		return json.Marshal(out)

	default:
		return nil, fmt.Errorf("unsupported channel type: %s", chType)
	}
}

type AcknowledgeIncidentRequest struct {
	Message string `json:"message"`
}

func resolveGuard(guards []*contracts.URLGuard) *contracts.URLGuard {
	if len(guards) > 0 && guards[0] != nil {
		return guards[0]
	}
	return contracts.NewURLGuard(false, 10)
}

type PaginatedResponse struct {
	Data       any `json:"data"`
	Total      int `json:"total"`
	Page       int `json:"page"`
	Limit      int `json:"limit"`
	TotalPages int `json:"total_pages"`
}
