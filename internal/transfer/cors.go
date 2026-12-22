package transfer

import (
	"net/http"
	"strings"
)

// CORSMiddleware adds CORS headers for /api/ routes and handles preflight OPTIONS requests.
func CORSMiddleware(allowedOrigins []string, allowAnyInDev bool, next http.Handler) http.Handler {
	allowAll := false
	allowedSet := make(map[string]bool, len(allowedOrigins))
	for _, o := range allowedOrigins {
		norm := strings.TrimRight(strings.TrimSpace(o), "/")
		if norm == "*" {
			allowAll = true
		} else if norm != "" {
			allowedSet[strings.ToLower(norm)] = true
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
		if origin != "" && strings.HasPrefix(r.URL.Path, "/api/") {
			if allowAll || allowAnyInDev || allowedSet[strings.ToLower(origin)] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key, X-Desktop-Secret, X-Mobile-Session")
				w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
			}

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

