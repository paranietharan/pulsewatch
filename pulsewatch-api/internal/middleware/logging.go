package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	contracts "pulsewatch-contracts"
)

type responseWriterWrapper struct {
	http.ResponseWriter
	statusCode  int
	bytes       int
	wroteHeader bool
}

func (w *responseWriterWrapper) WriteHeader(code int) {
	if !w.wroteHeader {
		w.statusCode = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseWriterWrapper) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// RequestLogger validates/generates X-Request-ID, attaches it to context, records metrics, and logs HTTP requests.
func RequestLogger(logger *slog.Logger, metrics ...*contracts.Metrics) func(http.Handler) http.Handler {
	var m *contracts.Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := sanitizeRequestID(r.Header.Get("X-Request-ID"))
			if reqID == "" {
				reqID = uuid.New().String()
			}
			w.Header().Set("X-Request-ID", reqID)

			ctx := context.WithValue(r.Context(), RequestIDKey, reqID)
			ctx = contracts.WithCorrelationID(ctx, reqID)
			r = r.WithContext(ctx)

			wrapper := &responseWriterWrapper{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}

			start := time.Now()
			next.ServeHTTP(wrapper, r)
			duration := time.Since(start)

			if m != nil {
				m.IncCounter(fmt.Sprintf(`pulsewatch_http_requests_total{method=%q,status="%d"}`, r.Method, wrapper.statusCode), 1)
				m.IncCounter("pulsewatch_http_request_duration_ms_sum", duration.Milliseconds())
			}

			logger.Info("HTTP request",
				"request_id", reqID,
				"method", r.Method,
				"path", r.URL.Path,
				"status", wrapper.statusCode,
				"duration_ms", duration.Milliseconds(),
				"ip", GetClientIP(r),
			)
		})
	}
}

// GetRequestID extracts the request correlation ID from context if present.
func GetRequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(RequestIDKey).(string)
	return val
}

func sanitizeRequestID(raw string) string {
	if len(raw) == 0 || len(raw) > 64 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			return ""
		}
	}
	return raw
}
