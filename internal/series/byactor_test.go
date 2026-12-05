package series

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"lumo-series-svc/internal/tmdb"
)

func TestPickActorSeries_RealRolesOnly(t *testing.T) {
	cast := []any{
		map[string]any{"id": float64(100), "character": "Edward Cullen", "genre_ids": []any{float64(18)}},
		map[string]any{"id": float64(200), "character": "Self", "genre_ids": []any{float64(35)}},
		map[string]any{"id": float64(300), "character": "Guest", "genre_ids": []any{float64(10767)}}, // talk show
		map[string]any{"id": float64(400), "character": "Himself - Guest", "genre_ids": []any{}},
		map[string]any{"id": float64(500), "character": "", "genre_ids": []any{float64(10764)}}, // reality
		map[string]any{"id": float64(600), "character": "Narrator", "genre_ids": []any{float64(99)}},
		map[string]any{"id": float64(100), "character": "Edward (voice)"}, // same series twice
		"not an object",
		map[string]any{"character": "No id"},
		map[string]any{"id": float64(700), "character": "Selfridge"}, // a name, not "Self"
	}
	got := pickActorSeries(cast)
	want := []string{"100", "600", "700"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pickActorSeries() = %v, want %v", got, want)
	}
}

func TestPickActorSeries_Capped(t *testing.T) {
	var cast []any
	for i := 1; i <= maxActorSeries+15; i++ {
		cast = append(cast, map[string]any{"id": float64(i), "character": "Role"})
	}
	if got := pickActorSeries(cast); len(got) != maxActorSeries {
		t.Fatalf("got %d ids, want the cap %d", len(got), maxActorSeries)
	}
}

func TestAddSeriesByActor_AddsOnlyMissingSeries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/3/find/nm1500155"):
			if r.URL.Query().Get("external_source") != "imdb_id" {
				t.Errorf("find without external_source: %s", r.URL)
			}
			w.Write([]byte(`{"person_results":[{"id":11288,"name":"Robert Pattinson"}]}`))
		case r.URL.Path == "/3/person/11288/tv_credits":
			w.Write([]byte(`{"cast":[
				{"id":1,"character":"Role A"},
				{"id":2,"character":"Self","genre_ids":[10767]},
				{"id":3,"character":"Role B"},
				{"id":4,"character":"Role C"}
			]}`))
		default:
			t.Errorf("unexpected TMDB call %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	var added []string
	g := &GenerateService{
		tmdb:           tmdb.New(srv.URL, "k"),
		existsByTmdbID: func(_ context.Context, id string) bool { return id == "3" },
		addByID: func(_ context.Context, id string) {
			mu.Lock()
			defer mu.Unlock()
			added = append(added, id)
		},
	}
	g.AddSeriesByActor(context.Background(), "nm1500155")

	sort.Strings(added)
	if strings.Join(added, ",") != "1,4" {
		t.Fatalf("added %v, want [1 4] (2 is a talk-show guest spot, 3 is already in the catalog)", added)
	}
}

func TestAddSeriesByActor_UnknownPersonAddsNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"person_results":[]}`))
	}))
	defer srv.Close()

	called := false
	g := &GenerateService{tmdb: tmdb.New(srv.URL, "k"), addByID: func(context.Context, string) { called = true }}
	g.AddSeriesByActor(context.Background(), "nm0000001")
	if called {
		t.Fatal("added a series for an actor TMDB doesn't know")
	}
}

func TestAddSeriesByActorHandler_RejectsNonPersonIDs(t *testing.T) {
	h := &Handlers{gen: &GenerateService{}}
	for _, id := range []string{"tt1234567", "abc", "nm12"} {
		req := httptest.NewRequest(http.MethodPost, "/add-series-by-actor/"+id, nil)
		req.SetPathValue("imdb_id", id)
		rec := httptest.NewRecorder()
		h.addSeriesByActor(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", id, rec.Code)
		}
	}
}

func TestPersonIDRe(t *testing.T) {
	for id, want := range map[string]bool{"nm1500155": true, "nm0000093": true, "tt1234567": false, "nm12": false, "nmabcde": false} {
		if personIDRe.MatchString(id) != want {
			t.Errorf("personIDRe(%q) = %v, want %v", id, !want, want)
		}
	}
}
