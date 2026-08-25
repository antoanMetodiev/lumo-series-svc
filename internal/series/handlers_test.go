package series

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

var errUnrelated = errors.New("some other failure")

// --- queryInt ---

func TestQueryInt_ParsesValidValue(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?page=3", nil)
	if got := queryInt(r, "page", 0); got != 3 {
		t.Errorf("queryInt() = %d, want 3", got)
	}
}

func TestQueryInt_MissingParamUsesDefault(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := queryInt(r, "page", 7); got != 7 {
		t.Errorf("queryInt() = %d, want default 7", got)
	}
}

func TestQueryInt_NonNumericUsesDefault(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?size=not-a-number", nil)
	if got := queryInt(r, "size", 30); got != 30 {
		t.Errorf("queryInt() = %d, want default 30 for a non-numeric value", got)
	}
}

func TestQueryInt_NegativeValueParsesAsIs(t *testing.T) {
	// Not validated/clamped anywhere — mirrors the Java controller, which
	// never checked either.
	r := httptest.NewRequest(http.MethodGet, "/?page=-1", nil)
	if got := queryInt(r, "page", 0); got != -1 {
		t.Errorf("queryInt() = %d, want -1", got)
	}
}

// --- optStr ---

func TestOptStr_PresentValue(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?genre=Drama", nil)
	got := optStr(r, "genre")
	if got == nil || *got != "Drama" {
		t.Errorf("optStr() = %v, want pointer to \"Drama\"", got)
	}
}

func TestOptStr_MissingParamReturnsNil(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := optStr(r, "genre"); got != nil {
		t.Errorf("optStr() = %v, want nil", got)
	}
}

func TestOptStr_EmptyValueReturnsNil(t *testing.T) {
	// ?genre= (present but blank) is treated the same as absent — matches
	// the SQL layer's own "$1::text IS NULL" optional-filter pattern.
	r := httptest.NewRequest(http.MethodGet, "/?genre=", nil)
	if got := optStr(r, "genre"); got != nil {
		t.Errorf("optStr() = %v, want nil for an empty value", got)
	}
}

// --- writeServiceError status code mapping ---

func TestWriteServiceError_CommentNotFound_404(t *testing.T) {
	rec := httptest.NewRecorder()
	writeServiceError(rec, ErrCommentNotFound)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for ErrCommentNotFound", rec.Code)
	}
}

func TestWriteServiceError_CommentNotOwned_403(t *testing.T) {
	rec := httptest.NewRecorder()
	writeServiceError(rec, ErrCommentNotOwned)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for ErrCommentNotOwned", rec.Code)
	}
}

// TestWriteServiceError_SeriesNotFound_500 documents a deliberate difference
// from lumo-movies-svc: unlike ErrMovieNotFound (which maps to 404 there),
// ErrSeriesNotFound has no case here at all -- SeriesNotFoundException
// carries no @ResponseStatus in the Java source, so it falls through to
// Spring's default of 500, and this Go port preserves that exactly.
func TestWriteServiceError_SeriesNotFound_500(t *testing.T) {
	rec := httptest.NewRecorder()
	writeServiceError(rec, ErrSeriesNotFound)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 for ErrSeriesNotFound (no @ResponseStatus in the Java original)", rec.Code)
	}
}

func TestWriteServiceError_UnknownError_500(t *testing.T) {
	rec := httptest.NewRecorder()
	writeServiceError(rec, errUnrelated)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 for an unrecognized error", rec.Code)
	}
}

// --- getNext10Comments / getSeriesCommentsReactions: id-parsing failures
// return before ever calling h.svc, so these are safe to exercise with a
// nil Service/GenerateService (a real call would need a database). ---

func TestGetNext10Comments_InvalidSeriesID_Returns500(t *testing.T) {
	h := &Handlers{}
	r := httptest.NewRequest(http.MethodGet, "/get-next-10-series-comments?currentCinemaRecordId=not-a-uuid", nil)
	rec := httptest.NewRecorder()

	h.getNext10Comments(rec, r)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 for an invalid currentCinemaRecordId", rec.Code)
	}
}

func TestGetNext10Comments_MissingSeriesID_Returns500(t *testing.T) {
	h := &Handlers{}
	r := httptest.NewRequest(http.MethodGet, "/get-next-10-series-comments", nil)
	rec := httptest.NewRecorder()

	h.getNext10Comments(rec, r)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 when currentCinemaRecordId is missing entirely", rec.Code)
	}
}

func TestGetSeriesCommentsReactions_InvalidCommentID_Returns500(t *testing.T) {
	h := &Handlers{}
	r := httptest.NewRequest(http.MethodGet, "/get-series-comments-reactions?commentIds=not-a-uuid", nil)
	rec := httptest.NewRecorder()

	h.getSeriesCommentsReactions(rec, r)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 for an invalid id in commentIds", rec.Code)
	}
}

// TestGetSeriesCommentsReactions_OneValidOneInvalid_Returns500 documents
// that a single bad id anywhere in the comma-separated list fails the whole
// request, matching the loop's early return on the first parse error.
func TestGetSeriesCommentsReactions_OneValidOneInvalid_Returns500(t *testing.T) {
	h := &Handlers{}
	r := httptest.NewRequest(http.MethodGet, "/get-series-comments-reactions?commentIds=550e8400-e29b-41d4-a716-446655440000,not-a-uuid", nil)
	rec := httptest.NewRecorder()

	h.getSeriesCommentsReactions(rec, r)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 when any id in the list fails to parse", rec.Code)
	}
}
