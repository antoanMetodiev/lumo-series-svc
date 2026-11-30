package series

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Input checks of the /admin takedown routes — they answer before touching
// the database, so a Takedown without a pool is enough.
func TestTakedownHandlers_RejectBadInput(t *testing.T) {
	mux := http.NewServeMux()
	NewTakedown(nil).Register(mux)

	for _, tc := range []struct {
		path, body string
	}{
		{"/admin/remove-title", `not json`},
		{"/admin/remove-title", `{}`},
		{"/admin/remove-title", `{"tmdbId":"abc"}`},
		{"/admin/remove-title", `{"tmdbId":"12; DROP TABLE series"}`},
		{"/admin/remove-title", `{"tmdbId":""}`},
		{"/admin/restore-title", `{"tmdbId":"-5"}`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s %s = %d, want 400", tc.path, tc.body, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/remove-title", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /admin/remove-title = %d, want 405", rec.Code)
	}
}
