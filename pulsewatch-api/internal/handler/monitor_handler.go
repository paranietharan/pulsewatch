package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pulsewatch-api/internal/middleware"
	"pulsewatch-api/internal/models"
	"pulsewatch-api/internal/repository"
	contracts "pulsewatch-contracts"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type MonitorHandler struct {
	repo   *repository.MonitorRepository
	logger *slog.Logger
	guard  *contracts.URLGuard
}

func NewMonitorHandler(repo *repository.MonitorRepository, opts ...any) *MonitorHandler {
	h := &MonitorHandler{
		repo:   repo,
		logger: slog.Default(),
		guard:  contracts.NewURLGuard(false, 10),
	}
	for _, opt := range opts {
		switch v := opt.(type) {
		case *slog.Logger:
			if v != nil {
				h.logger = v
			}
		case *contracts.URLGuard:
			if v != nil {
				h.guard = v
			}
		}
	}
	return h
}

func (h *MonitorHandler) logInternalError(r *http.Request, msg string, err error) {
	h.logger.Error(msg,
		"request_id", middleware.GetRequestID(r.Context()),
		"method", r.Method,
		"path", r.URL.Path,
		"error", err,
	)
}

func (h *MonitorHandler) CreateMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var req CreateMonitorRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := req.Validate(h.guard); err != nil {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}

	sslEnabled := true
	if req.SSLCheckEnabled != nil {
		sslEnabled = *req.SSLCheckEnabled
	}

	monitor := models.Monitor{
		ID:                 uuid.New(),
		UserID:             userID,
		Name:               req.Name,
		URL:                req.URL,
		Method:             req.Method,
		IntervalSeconds:    req.IntervalSeconds,
		TimeoutSeconds:     req.TimeoutSeconds,
		ExpectedStatusCode: req.ExpectedStatusCode,
		Headers:            req.Headers,
		Body:               req.Body,
		Status:             "PENDING",
		IsActive:           true,
		SSLCheckEnabled:    sslEnabled,
		FailureThreshold:   req.FailureThreshold,
		RecoveryThreshold:  req.RecoveryThreshold,
		NextCheckAt:        time.Now().UTC(),
	}

	if err := h.repo.Create(r.Context(), &monitor, req.AlertChannelIDs); err != nil {
		if errors.Is(err, repository.ErrAlertChannelNotFound) {
			JSONError(w, http.StatusUnprocessableEntity, "invalid_alert_channel", "one or more alert_channel_ids do not exist or do not belong to user")
			return
		}
		h.logInternalError(r, "Failed to create monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to create monitor")
		return
	}

	JSON(w, http.StatusCreated, monitor)
}

func (h *MonitorHandler) ListMonitors(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}
	status := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != "" && !validMonitorStatuses[status] {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", "status filter must be one of PENDING, UP, DOWN, or DEGRADED")
		return
	}

	monitors, total, err := h.repo.ListByUserID(r.Context(), userID, page, limit, status)
	if err != nil {
		h.logInternalError(r, "Failed to list monitors", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch monitors")
		return
	}

	if monitors == nil {
		monitors = []models.Monitor{}
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}

	JSON(w, http.StatusOK, PaginatedResponse{
		Data:       monitors,
		Total:      total,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
	})
}

func (h *MonitorHandler) GetMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	monitor, err := h.repo.GetByIDAndUserID(r.Context(), monitorID, userID)
	if err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to fetch monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch monitor")
		return
	}

	JSON(w, http.StatusOK, monitor)
}

func (h *MonitorHandler) UpdateMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	var req UpdateMonitorRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := req.Validate(h.guard); err != nil {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}

	monitor, err := h.repo.GetByIDAndUserID(r.Context(), monitorID, userID)
	if err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to load monitor for update", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch monitor")
		return
	}

	if req.Name != nil {
		monitor.Name = *req.Name
	}
	if req.URL != nil {
		monitor.URL = *req.URL
	}
	if req.Method != nil {
		monitor.Method = *req.Method
	}
	if req.IntervalSeconds != nil {
		monitor.IntervalSeconds = *req.IntervalSeconds
	}
	if req.TimeoutSeconds != nil {
		monitor.TimeoutSeconds = *req.TimeoutSeconds
	}
	if monitor.TimeoutSeconds > monitor.IntervalSeconds {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", "timeout_seconds cannot be greater than interval_seconds")
		return
	}
	if req.ExpectedStatusCode != nil {
		monitor.ExpectedStatusCode = *req.ExpectedStatusCode
	}
	if req.Headers != nil {
		monitor.Headers = req.Headers
	}
	if req.Body != nil {
		monitor.Body = *req.Body
	}
	if req.SSLCheckEnabled != nil {
		monitor.SSLCheckEnabled = *req.SSLCheckEnabled
	}
	if req.FailureThreshold != nil {
		monitor.FailureThreshold = *req.FailureThreshold
	}
	if req.RecoveryThreshold != nil {
		monitor.RecoveryThreshold = *req.RecoveryThreshold
	}

	if err := h.repo.Update(r.Context(), monitor, req.AlertChannelIDs); err != nil {
		if errors.Is(err, repository.ErrAlertChannelNotFound) {
			JSONError(w, http.StatusUnprocessableEntity, "invalid_alert_channel", "one or more alert_channel_ids do not exist or do not belong to user")
			return
		}
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to update monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to update monitor")
		return
	}

	JSON(w, http.StatusOK, monitor)
}

func (h *MonitorHandler) DeleteMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	if err := h.repo.Delete(r.Context(), monitorID, userID); err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to delete monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to delete monitor")
		return
	}

	JSONMessage(w, http.StatusOK, "monitor deleted successfully")
}

func (h *MonitorHandler) EnableMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	if err := h.repo.SetEnabled(r.Context(), monitorID, userID, true); err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to enable monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to enable monitor")
		return
	}

	JSONMessage(w, http.StatusOK, "monitor enabled successfully")
}

func (h *MonitorHandler) DisableMonitor(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	if err := h.repo.SetEnabled(r.Context(), monitorID, userID, false); err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to disable monitor", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to disable monitor")
		return
	}

	JSONMessage(w, http.StatusOK, "monitor disabled successfully")
}

func (h *MonitorHandler) GetResults(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}

	results, total, err := h.repo.GetResults(r.Context(), monitorID, userID, page, limit)
	if err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to fetch monitor results", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch monitor results")
		return
	}

	if results == nil {
		results = []models.Heartbeat{}
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}

	JSON(w, http.StatusOK, PaginatedResponse{
		Data:       results,
		Total:      total,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
	})
}

func (h *MonitorHandler) GetIncidents(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}

	incidents, total, err := h.repo.GetIncidents(r.Context(), monitorID, userID, page, limit)
	if err != nil {
		if errors.Is(err, repository.ErrMonitorNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "monitor not found")
			return
		}
		h.logInternalError(r, "Failed to fetch incidents", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch incidents")
		return
	}

	if incidents == nil {
		incidents = []models.Incident{}
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}

	JSON(w, http.StatusOK, PaginatedResponse{
		Data:       incidents,
		Total:      total,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
	})
}

func (h *MonitorHandler) AcknowledgeIncident(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	monitorID, err := uuid.Parse(chi.URLParam(r, "monitorID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid monitor ID format")
		return
	}
	incidentID, err := uuid.Parse(chi.URLParam(r, "incidentID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid incident ID format")
		return
	}

	var req AcknowledgeIncidentRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !DecodeJSON(w, r, &req) {
			return
		}
	}
	req.Message = strings.TrimSpace(req.Message)
	if len(req.Message) > 500 {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", "message cannot exceed 500 characters")
		return
	}

	inc, err := h.repo.AcknowledgeIncident(r.Context(), monitorID, incidentID, userID, req.Message)
	if err != nil {
		if errors.Is(err, repository.ErrIncidentNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "incident not found")
			return
		}
		h.logInternalError(r, "Failed to acknowledge incident", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to acknowledge incident")
		return
	}

	JSON(w, http.StatusOK, inc)
}

func (h *MonitorHandler) GetDashboardSummary(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	summary, err := h.repo.GetDashboardSummary(r.Context(), userID)
	if err != nil {
		h.logInternalError(r, "Failed to calculate dashboard summary", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to calculate dashboard summary")
		return
	}

	JSON(w, http.StatusOK, summary)
}

func (h *MonitorHandler) ListAlertChannels(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	channels, err := h.repo.ListAlertChannels(r.Context(), userID)
	if err != nil {
		h.logInternalError(r, "Failed to fetch alert channels", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch alert channels")
		return
	}

	sanitized := make([]models.AlertChannel, 0, len(channels))
	for _, ch := range channels {
		sanitized = append(sanitized, ch.Sanitized())
	}

	JSON(w, http.StatusOK, sanitized)
}

func (h *MonitorHandler) CreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var req CreateAlertChannelRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	if err := req.Validate(h.guard); err != nil {
		JSONError(w, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}

	channel := models.AlertChannel{
		ID:        uuid.New(),
		UserID:    userID,
		Type:      req.Type,
		Name:      req.Name,
		Config:    req.Config,
		IsEnabled: true,
	}

	if err := h.repo.CreateAlertChannel(r.Context(), &channel); err != nil {
		h.logInternalError(r, "Failed to create alert channel", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to create alert channel")
		return
	}

	JSON(w, http.StatusCreated, channel.Sanitized())
}

func (h *MonitorHandler) UpdateAlertChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	channelID, err := uuid.Parse(chi.URLParam(r, "channelID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid alert channel ID format")
		return
	}

	var req UpdateAlertChannelRequest
	if !DecodeJSON(w, r, &req) {
		return
	}

	channel, err := h.repo.GetAlertChannelByIDAndUserID(r.Context(), channelID, userID)
	if err != nil {
		if errors.Is(err, repository.ErrAlertChannelNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "alert channel not found")
			return
		}
		h.logInternalError(r, "Failed to load alert channel", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to fetch alert channel")
		return
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 100 {
			JSONError(w, http.StatusUnprocessableEntity, "validation_error", "name must be between 1 and 100 characters")
			return
		}
		channel.Name = trimmed
	}
	if req.IsEnabled != nil {
		channel.IsEnabled = *req.IsEnabled
	}
	if len(req.Config) > 0 {
		var existingCfg struct {
			Secret string `json:"secret"`
		}
		_ = json.Unmarshal(channel.Config, &existingCfg)

		normalized, valErr := validateAndNormalizeChannelConfig(channel.Type, req.Config, h.guard, existingCfg.Secret)
		if valErr != nil {
			JSONError(w, http.StatusUnprocessableEntity, "validation_error", valErr.Error())
			return
		}
		channel.Config = normalized
	}

	if err := h.repo.UpdateAlertChannel(r.Context(), channel); err != nil {
		if errors.Is(err, repository.ErrAlertChannelNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "alert channel not found")
			return
		}
		h.logInternalError(r, "Failed to update alert channel", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to update alert channel")
		return
	}

	JSON(w, http.StatusOK, channel.Sanitized())
}

func (h *MonitorHandler) DeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		JSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	channelID, err := uuid.Parse(chi.URLParam(r, "channelID"))
	if err != nil {
		JSONError(w, http.StatusBadRequest, "bad_request", "invalid alert channel ID format")
		return
	}

	if err := h.repo.DeleteAlertChannel(r.Context(), channelID, userID); err != nil {
		if errors.Is(err, repository.ErrAlertChannelNotFound) {
			JSONError(w, http.StatusNotFound, "not_found", "alert channel not found")
			return
		}
		h.logInternalError(r, "Failed to delete alert channel", err)
		JSONError(w, http.StatusInternalServerError, "internal_error", "failed to delete alert channel")
		return
	}

	JSONMessage(w, http.StatusOK, "alert channel deleted successfully")
}
