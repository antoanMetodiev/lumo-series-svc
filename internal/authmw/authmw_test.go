package authmw

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

var protectedPaths = []string{
	"/post-series-comment", "/update-series-comment", "/delete-series-comment", "/react-series-comment",
}

func newDownstream(t *testing.T, wantCalled bool, wantClerkUserID string) http.Handler {
	t.Helper()
	called := false
	t.Cleanup(func() {
		if called != wantCalled {
			t.Errorf("downstream handler called = %v, want %v", called, wantCalled)
		}
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if got := ClerkUserID(r); got != wantClerkUserID {
			t.Errorf("ClerkUserID(r) = %q, want %q", got, wantClerkUserID)
		}
		w.WriteHeader(http.StatusOK)
	})
}

// --- Unprotected paths: always pass through, no headers required ---

func TestGateway_UnprotectedPath_PassesThroughWithoutHeaders(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, true, ""))

	req := httptest.NewRequest(http.MethodGet, "/get-series-details?id=123", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestGateway_UnprotectedPath_EvenWithoutAnyAuthConfigured(t *testing.T) {
	// An empty internal secret shouldn't matter at all for a public path.
	handler := Gateway("", protectedPaths)(newDownstream(t, true, ""))

	req := httptest.NewRequest(http.MethodGet, "/get-next-thirty-series", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

// --- Protected paths: exact match and "/prefix/..." match ---

func TestGateway_ProtectedPath_ExactMatch_RequiresAuth(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodPost, "/post-series-comment", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestGateway_ProtectedPath_SubPathAlsoRequiresAuth(t *testing.T) {
	// Mirrors the Java filter's `uri.equals(prefix) || uri.startsWith(prefix + "/")`.
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodPost, "/post-series-comment/something-else", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// TestGateway_SimilarButUnlistedPath_NotTreatedAsProtected guards against a
// naive strings.HasPrefix(uri, prefix) implementation (without the "/"
// boundary) that would wrongly treat e.g. "/post-series-comment-extra" as
// the same protected resource as "/post-series-comment".
func TestGateway_SimilarButUnlistedPath_NotTreatedAsProtected(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, true, ""))

	req := httptest.NewRequest(http.MethodPost, "/post-series-comment-extra", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (this path isn't actually in the protected list)", rec.Code)
	}
}

// --- Protected path auth failure modes ---

func TestGateway_ProtectedPath_MissingInternalKey_Unauthorized(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodDelete, "/delete-series-comment", nil)
	req.Header.Set(ClerkUserIDHeader, "user_123")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 when X-Internal-Api-Key is absent", rec.Code)
	}
}

func TestGateway_ProtectedPath_WrongInternalKey_Unauthorized(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodDelete, "/delete-series-comment", nil)
	req.Header.Set(InternalAPIKeyHdr, "totally-wrong-key")
	req.Header.Set(ClerkUserIDHeader, "user_123")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for a wrong X-Internal-Api-Key", rec.Code)
	}
}

func TestGateway_ProtectedPath_CorrectKeyButNoClerkUserID_Unauthorized(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodPut, "/update-series-comment", nil)
	req.Header.Set(InternalAPIKeyHdr, "supersecret")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 when X-Clerk-User-Id is absent", rec.Code)
	}
}

func TestGateway_ProtectedPath_BlankClerkUserID_Unauthorized(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, false, ""))

	req := httptest.NewRequest(http.MethodPut, "/update-series-comment", nil)
	req.Header.Set(InternalAPIKeyHdr, "supersecret")
	req.Header.Set(ClerkUserIDHeader, "   ") // whitespace-only, mirrors Java's .isBlank()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for a whitespace-only X-Clerk-User-Id", rec.Code)
	}
}

// --- Happy path ---

func TestGateway_ProtectedPath_ValidAuth_Passes(t *testing.T) {
	handler := Gateway("supersecret", protectedPaths)(newDownstream(t, true, "user_abc123"))

	req := httptest.NewRequest(http.MethodPost, "/react-series-comment", nil)
	req.Header.Set(InternalAPIKeyHdr, "supersecret")
	req.Header.Set(ClerkUserIDHeader, "user_abc123")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

// TestClerkUserID_OutsideMiddleware_ReturnsEmpty makes sure reading the
// context value on a request that never went through Gateway() doesn't
// panic and just yields the zero value.
func TestClerkUserID_OutsideMiddleware_ReturnsEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := ClerkUserID(req); got != "" {
		t.Errorf("ClerkUserID() = %q, want empty string outside the middleware", got)
	}
}
