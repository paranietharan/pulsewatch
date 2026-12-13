package middleware

import (
	"net/http"
	"strings"
)

// CORS enforces a strict Cross-Origin Resource Sharing origin allowlist derived from allowedOriginsCSV.
func CORS(allowedOriginsCSV string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{})
	for _, raw := range strings.Split(allowedOriginsCSV, ",") {
		normalized := strings.TrimRight(strings.TrimSpace(raw), "/")
		if normalized != "" {
			allowed[strings.ToLower(normalized)] = struct{}{}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Origin")
			w.Header().Add("Vary", "Access-Control-Request-Method")
			w.Header().Add("Vary", "Access-Control-Request-Headers")

			origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
			_, isAllowed := allowed[strings.ToLower(origin)]

			if origin != "" && isAllowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Authorization, Content-Type, X-CSRF-Token, X-Request-ID")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Max-Age", "300")
			}

			if r.Method == http.MethodOptions {
				if origin != "" && !isAllowed {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
