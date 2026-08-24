// Package authmw mirrors GatewayAuthenticationFilter: this service only ever
// gets called by lumo-api-gateway, so instead of verifying a Clerk session
// JWT itself, it trusts two headers the gateway sets after doing that
// verification — X-Internal-Api-Key (proves the caller really is the
// gateway) and X-Clerk-User-Id (the already-verified caller identity).
// Everything except the comment-mutating endpoints stays public, same as
// the Java filter.
package authmw

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
)

const (
	ClerkUserIDHeader = "X-Clerk-User-Id"
	InternalAPIKeyHdr = "X-Internal-Api-Key"
)

type ctxKey struct{}

var clerkUserIDKey = ctxKey{}

// ClerkUserID reads the verified caller id a handler behind Gateway can rely
// on once the request passed the protected-path check.
func ClerkUserID(r *http.Request) string {
	v, _ := r.Context().Value(clerkUserIDKey).(string)
	return v
}

// Gateway wraps a handler, enforcing the gateway trust check only for the
// path prefixes listed in protectedPaths (exact match or "/prefix/..."),
// exactly like SecurityConfig.PROTECTED_PATHS.
func Gateway(internalSecret string, protectedPaths []string) func(http.Handler) http.Handler {
	secretBytes := []byte(internalSecret)

	isProtected := func(path string) bool {
		for _, p := range protectedPaths {
			if path == p || strings.HasPrefix(path, p+"/") {
				return true
			}
		}
		return false
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isProtected(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			provided := r.Header.Get(InternalAPIKeyHdr)
			if provided == "" || subtle.ConstantTimeCompare([]byte(provided), secretBytes) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			clerkUserID := r.Header.Get(ClerkUserIDHeader)
			if strings.TrimSpace(clerkUserID) == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			ctx := context.WithValue(r.Context(), clerkUserIDKey, clerkUserID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
