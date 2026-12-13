package handler

import (
	"encoding/json"
	"errors"
	"net/http"
)

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type MessageResponse struct {
	Message string `json:"message"`
}

// JSON writes any data as JSON with the specified status code.
func JSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// JSONError writes a standardized error payload.
func JSONError(w http.ResponseWriter, status int, errCode, message string) {
	JSON(w, status, ErrorResponse{
		Error:   errCode,
		Message: message,
	})
}

// JSONMessage writes a simple confirmation message payload.
func JSONMessage(w http.ResponseWriter, status int, message string) {
	JSON(w, status, MessageResponse{
		Message: message,
	})
}

// DecodeJSON decodes an HTTP JSON body into dst and responds with 413 Payload Too Large or 400 Bad Request on failure.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		JSONError(w, http.StatusBadRequest, "invalid_json", "Request body is required")
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			JSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body exceeds maximum allowed size")
			return false
		}
		JSONError(w, http.StatusBadRequest, "invalid_json", "Malformed JSON request body")
		return false
	}
	return true
}
