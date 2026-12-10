package series

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/tmdb"
)

// newTestGenerateService builds a GenerateService pointed at a test TMDB
// server, with no repo/actorsRepo — safe for any method that doesn't touch
// the database.
func newTestGenerateService(baseURL string) *GenerateService {
	return &GenerateService{tmdb: tmdb.New(baseURL, "test-api-key")}
}

// --- strOrNil ---

func TestStrOrNil(t *testing.T) {
	if got := strOrNil(""); got != nil {
		t.Errorf("strOrNil(\"\") = %v, want nil", got)
	}
	if got := strOrNil("hello"); got == nil || *got != "hello" {
		t.Errorf("strOrNil(\"hello\") = %v, want pointer to \"hello\"", got)
	}
}

// --- extractDetailsImages ---

func TestExtractDetailsImages_NilArray(t *testing.T) {
	g := &GenerateService{}
	got := g.extractDetailsImages(nil, models.ImageTypeBackdrop, 10)
	if len(got) != 0 {
		t.Errorf("extractDetailsImages(nil, ...) = %v, want empty slice", got)
	}
}

func TestExtractDetailsImages_RespectsLimit(t *testing.T) {
	g := &GenerateService{}
	// The Java `if (count++ == limit) break` is a post-increment check, so a
	// limit of 2 actually keeps 3 images (indices 0, 1, 2), not 2.
	arr := []any{
		map[string]any{"file_path": "/a.jpg"},
		map[string]any{"file_path": "/b.jpg"},
		map[string]any{"file_path": "/c.jpg"},
		map[string]any{"file_path": "/d.jpg"},
	}
	got := g.extractDetailsImages(arr, models.ImageTypePoster, 2)
	if len(got) != 3 {
		t.Fatalf("extractDetailsImages() len = %d, want 3 (off-by-one limit semantics)", len(got))
	}
	for _, img := range got {
		if img.ImageType != models.ImageTypePoster {
			t.Errorf("image type = %q, want POSTER", img.ImageType)
		}
	}
	if got[0].ImageURL != "/a.jpg" || got[2].ImageURL != "/c.jpg" {
		t.Errorf("unexpected image URLs: %+v", got)
	}
}

func TestExtractDetailsImages_SkipsNonObjectElements(t *testing.T) {
	g := &GenerateService{}
	arr := []any{"not an object", map[string]any{"file_path": "/valid.jpg"}}
	got := g.extractDetailsImages(arr, models.ImageTypeBackdrop, 10)
	if len(got) != 1 || got[0].ImageURL != "/valid.jpg" {
		t.Errorf("extractDetailsImages() = %+v, want just the one valid entry", got)
	}
}

// --- getTrailerFromAPI ---

func TestGetTrailerFromAPI_FindsYouTubeTrailer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results": [
			{"type": "Teaser", "site": "YouTube", "key": "teaser123"},
			{"type": "Trailer", "site": "Vimeo", "key": "vimeo456"},
			{"type": "Trailer", "site": "YouTube", "key": "abc123"}
		]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	got := g.getTrailerFromAPI("1399")
	want := "https://www.youtube.com/watch?v=abc123"
	if got != want {
		t.Errorf("getTrailerFromAPI() = %q, want %q (skipping non-YouTube/non-Trailer entries)", got, want)
	}
}

func TestGetTrailerFromAPI_NoMatchReturnsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results": [{"type": "Teaser", "site": "YouTube", "key": "x"}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	if got := g.getTrailerFromAPI("1399"); got != "" {
		t.Errorf("getTrailerFromAPI() = %q, want empty string", got)
	}
}

func TestGetTrailerFromAPI_NonOKStatusReturnsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	if got := g.getTrailerFromAPI("1399"); got != "" {
		t.Errorf("getTrailerFromAPI() = %q, want empty string on a non-200 response", got)
	}
}

// --- extractImages (one backdrop is enough since 2026-12-06; was 8 images) ---

func TestExtractImages_EnoughImages_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"backdrops": [{"file_path":"/b1.jpg"},{"file_path":"/b2.jpg"},{"file_path":"/b3.jpg"},{"file_path":"/b4.jpg"}],
			"posters": [{"file_path":"/p1.jpg"},{"file_path":"/p2.jpg"},{"file_path":"/p3.jpg"},{"file_path":"/p4.jpg"}]
		}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	images, ok := g.extractImages("1399")
	if !ok {
		t.Fatal("extractImages() ok = false, want true")
	}
	if len(images) != 8 {
		t.Errorf("extractImages() len = %d, want 8", len(images))
	}
}

func TestExtractImages_TooFewImages_NotOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"backdrops": [], "posters": [{"file_path":"/p1.jpg"},{"file_path":"/p2.jpg"}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	images, ok := g.extractImages("1399")
	if ok {
		t.Fatal("extractImages() ok = true, want false (no backdrop)")
	}
	if images != nil {
		t.Errorf("extractImages() images = %v, want nil", images)
	}
}

// The Purple Network (230720) had 4 backdrops + 3 posters and was refused
// under the old 8-image rule; one backdrop alone is enough now.
func TestExtractImages_OneBackdropIsEnough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"backdrops": [{"file_path":"/b1.jpg"}], "posters": []}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	images, ok := g.extractImages("230720")
	if !ok || len(images) != 1 {
		t.Fatalf("extractImages() = %d images, ok=%v; want 1, true", len(images), ok)
	}
}

// TestExtractImages_NonOKStatus_StillOK documents the Java code's asymmetry:
// a failed/non-200 response is NOT treated as "too few images" — it's
// "couldn't check, don't skip the series over it".
func TestExtractImages_NonOKStatus_StillOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	images, ok := g.extractImages("1399")
	if !ok {
		t.Error("extractImages() ok = false, want true for a non-200 response (not a content failure)")
	}
	if images != nil {
		t.Errorf("extractImages() images = %v, want nil", images)
	}
}

// --- extractSeasonDetails ---

func TestExtractSeasonDetails_BuildsVidsrcVideoURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [
			{"name": "Winter Is Coming", "air_date": "2011-04-17", "runtime": 62,
			 "still_path": "/x.jpg", "overview": "...", "season_number": 1, "episode_number": 1, "vote_average": 8.5}
		]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	ok := g.extractSeasonDetails("1399", "1", series)

	if !ok {
		t.Fatal("extractSeasonDetails() ok = false, want true")
	}
	if len(series.AllEpisodes) != 1 {
		t.Fatalf("len(AllEpisodes) = %d, want 1", len(series.AllEpisodes))
	}
	ep := series.AllEpisodes[0]
	wantURL := "https://vidsrc.icu/embed/tv/1399/1/1"
	if ep.VideoURL != wantURL {
		t.Errorf("VideoURL = %q, want %q", ep.VideoURL, wantURL)
	}
	if ep.EpisodeTitle == nil || *ep.EpisodeTitle != "Winter Is Coming" {
		t.Errorf("EpisodeTitle = %v, want \"Winter Is Coming\"", ep.EpisodeTitle)
	}
}

func TestExtractSeasonDetails_SkipsEpisodeWithEmptyAirDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [{"name": "No Date", "air_date": "", "season_number": 1, "episode_number": 1}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasonDetails("1399", "1", series)

	if len(series.AllEpisodes) != 0 {
		t.Errorf("AllEpisodes = %+v, want empty (episode has no air_date)", series.AllEpisodes)
	}
}

func TestExtractSeasonDetails_SkipsFutureAirDateEpisode(t *testing.T) {
	future := time.Now().AddDate(1, 0, 0).Format("2006-01-02")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [{"name": "Unaired", "air_date": "` + future + `", "season_number": 1, "episode_number": 5}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasonDetails("1399", "1", series)

	if len(series.AllEpisodes) != 0 {
		t.Errorf("AllEpisodes = %+v, want empty (episode airs in the future)", series.AllEpisodes)
	}
}

// TestExtractSeasonDetails_UnparseableAirDate_NotSkipped documents a real
// quirk of the Java-mirrored logic: the future-date guard is
// `parsed, err := time.Parse(...); if err == nil && parsed.After(now)`, so a
// garbage (non-ISO) air_date fails to parse, err != nil, and the episode is
// NOT skipped — only a successfully-parsed future date is.
func TestExtractSeasonDetails_UnparseableAirDate_NotSkipped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [{"name": "Weird Date", "air_date": "not-a-date", "season_number": 1, "episode_number": 2}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasonDetails("1399", "1", series)

	if len(series.AllEpisodes) != 1 {
		t.Fatalf("len(AllEpisodes) = %d, want 1 (an unparseable air_date does not trigger the future-date skip)", len(series.AllEpisodes))
	}
}

func TestExtractSeasonDetails_NonOKStatus_ReturnsFalse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	ok := g.extractSeasonDetails("1399", "1", series)

	if ok {
		t.Error("extractSeasonDetails() ok = true, want false on a non-200 response")
	}
	if len(series.AllEpisodes) != 0 {
		t.Errorf("AllEpisodes = %+v, want empty", series.AllEpisodes)
	}
}

func TestExtractSeasonDetails_AppendsAcrossMultipleCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [{"name": "Ep", "air_date": "2020-01-01", "season_number": 1, "episode_number": 1}]}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasonDetails("1399", "1", series)
	g.extractSeasonDetails("1399", "2", series)

	if len(series.AllEpisodes) != 2 {
		t.Fatalf("len(AllEpisodes) = %d, want 2 (episodes accumulate across season calls)", len(series.AllEpisodes))
	}
}

// --- extractSeasons ---

func TestExtractSeasons_GenreTrailingCommaBecomesPeriod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [{"name": "Drama"}, {"name": "Crime"}], "seasons": []}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	want := "Drama,Crime."
	if series.Genres != want {
		t.Errorf("Genres = %q, want %q (trailing comma swapped for a period)", series.Genres, want)
	}
}

func TestExtractSeasons_NoGenres_EmptyString(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [], "seasons": []}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	if series.Genres != "" {
		t.Errorf("Genres = %q, want empty string", series.Genres)
	}
}

func TestExtractSeasons_SkipsSeasonWithEmptyAirDate(t *testing.T) {
	seasonDetailsCalled := false
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [], "seasons": [{"air_date": "", "season_number": 1}]}`))
	})
	mux.HandleFunc("/3/tv/1399/season/1", func(w http.ResponseWriter, r *http.Request) {
		seasonDetailsCalled = true
		w.Write([]byte(`{"episodes": []}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	if seasonDetailsCalled {
		t.Error("extractSeasonDetails was called for a season with an empty air_date, want it skipped")
	}
}

func TestExtractSeasons_SkipsSeasonZero(t *testing.T) {
	seasonDetailsCalled := false
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [], "seasons": [{"air_date": "2015-01-01", "season_number": 0}]}`))
	})
	mux.HandleFunc("/3/tv/1399/season/0", func(w http.ResponseWriter, r *http.Request) {
		seasonDetailsCalled = true
		w.Write([]byte(`{"episodes": []}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	if seasonDetailsCalled {
		t.Error("extractSeasonDetails was called for season 0 (specials), want it skipped")
	}
}

func TestExtractSeasons_FutureAirDate_Skipped(t *testing.T) {
	future := time.Now().AddDate(1, 0, 0).Format("2006-01-02")
	seasonDetailsCalled := false
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [], "seasons": [{"air_date": "` + future + `", "season_number": 3}]}`))
	})
	mux.HandleFunc("/3/tv/1399/season/3", func(w http.ResponseWriter, r *http.Request) {
		seasonDetailsCalled = true
		w.Write([]byte(`{"episodes": []}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	if seasonDetailsCalled {
		t.Error("extractSeasonDetails was called for an unaired future season, want it skipped")
	}
}

// TestExtractSeasons_UnparseableAirDate_NotSkipped mirrors the same quirk
// documented on extractSeasonDetails: a garbage season air_date fails to
// parse, so the "skip if after now" check never fires and the season is
// still processed.
func TestExtractSeasons_UnparseableAirDate_NotSkipped(t *testing.T) {
	seasonDetailsCalled := false
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [], "seasons": [{"air_date": "TBD", "season_number": 2}]}`))
	})
	mux.HandleFunc("/3/tv/1399/season/2", func(w http.ResponseWriter, r *http.Request) {
		seasonDetailsCalled = true
		w.Write([]byte(`{"episodes": []}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	g.extractSeasons("1399", series)

	if !seasonDetailsCalled {
		t.Error("extractSeasonDetails was not called, want it invoked despite the unparseable air_date")
	}
}

func TestExtractSeasons_IncludesPastSeasonAndAccumulatesEpisodes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"genres": [{"name": "Drama"}], "seasons": [{"air_date": "2011-04-17", "season_number": 1}]}`))
	})
	mux.HandleFunc("/3/tv/1399/season/1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"episodes": [{"name": "Ep1", "air_date": "2011-04-17", "season_number": 1, "episode_number": 1}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	ok := g.extractSeasons("1399", series)

	if !ok {
		t.Fatal("extractSeasons() ok = false, want true (always true, no failure path)")
	}
	if len(series.AllEpisodes) != 1 {
		t.Fatalf("len(AllEpisodes) = %d, want 1", len(series.AllEpisodes))
	}
	if series.Genres != "Drama." {
		t.Errorf("Genres = %q, want %q", series.Genres, "Drama.")
	}
}

func TestExtractSeasons_NonOKStatus_ReturnsTrueWithNoChanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	series := &models.Series{}
	ok := g.extractSeasons("1399", series)

	if !ok {
		t.Error("extractSeasons() ok = false, want true even on a non-200 response (no failure path exists)")
	}
	if series.Genres != "" || len(series.AllEpisodes) != 0 {
		t.Errorf("series was mutated on a non-200 response: %+v", series)
	}
}

// --- extractDeepActorInfo ---

func TestExtractDeepActorInfo_FullProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"name": "Emilia Clarke",
			"profile_path": "/emilia.jpg",
			"biography": "An actor.",
			"birthday": "1986-10-23",
			"known_for_department": "Acting",
			"popularity": "60.2",
			"place_of_birth": "London, UK",
			"gender": "1",
			"external_ids": {
				"facebook_id": "emilia.fb",
				"instagram_id": "emilia.ig",
				"twitter_id": "emilia.tw",
				"youtube_id": "",
				"imdb_id": "nm3592338"
			}
		}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	actor := g.extractDeepActorInfo("22970")
	if actor == nil {
		t.Fatal("extractDeepActorInfo() = nil, want a populated actor")
	}
	if actor.NameInRealLife != "Emilia Clarke" {
		t.Errorf("NameInRealLife = %q", actor.NameInRealLife)
	}
	if actor.ImdbID == nil || *actor.ImdbID != "nm3592338" {
		t.Errorf("ImdbID = %v, want nm3592338", actor.ImdbID)
	}
	if actor.YoutubeChannel != nil {
		t.Errorf("YoutubeChannel = %v, want nil (empty string -> nil)", actor.YoutubeChannel)
	}
}

// TestExtractDeepActorInfo_NoImdbID_StillReturnsActor documents the
// deliberate difference from lumo-movies-svc: an actor with no imdb_id is
// NOT dropped here — addAllCast falls back to resolving them by
// (name, image) via actors.Repository.FindByNameAndImage.
func TestExtractDeepActorInfo_NoImdbID_StillReturnsActor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"name": "Nobody Famous", "external_ids": {}}`))
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	actor := g.extractDeepActorInfo("1")
	if actor == nil {
		t.Fatal("extractDeepActorInfo() = nil, want a populated actor even without an imdb_id")
	}
	if actor.NameInRealLife != "Nobody Famous" {
		t.Errorf("NameInRealLife = %q, want %q", actor.NameInRealLife, "Nobody Famous")
	}
	if actor.ImdbID != nil {
		t.Errorf("ImdbID = %v, want nil", actor.ImdbID)
	}
}

func TestExtractDeepActorInfo_NonOKStatus_ReturnsNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	if actor := g.extractDeepActorInfo("1"); actor != nil {
		t.Errorf("extractDeepActorInfo() = %+v, want nil on a non-200 response", actor)
	}
}

// --- extractActors ---

func TestExtractActors_SkipsCastEntriesWithoutID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399/credits", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cast": [{"name": "no id field here"}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	actors, ok := g.extractActors(srv.URL + "/3/tv/1399/credits")
	if !ok {
		t.Error("extractActors() ok = false, want true: the credits call worked")
	}
	if len(actors) != 0 {
		t.Errorf("extractActors() = %+v, want empty (no cast entry had an id)", actors)
	}
}

func TestExtractActors_IncludesEveryResolvedCastMember(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/1399/credits", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cast": [{"id": 1}, {"id": 2}]}`))
	})
	mux.HandleFunc("/3/person/1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"name": "Actor One", "external_ids": {"imdb_id": "nm001"}}`))
	})
	mux.HandleFunc("/3/person/2", func(w http.ResponseWriter, r *http.Request) {
		// No imdb_id at all -- still included (see the deep-info test above).
		w.Write([]byte(`{"name": "Actor Two", "external_ids": {}}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	actors, ok := g.extractActors(srv.URL + "/3/tv/1399/credits")
	if !ok {
		t.Error("extractActors() ok = false, want true: the credits call worked")
	}

	if len(actors) != 2 {
		t.Fatalf("extractActors() len = %d, want 2 (neither cast member is dropped for lacking an imdb_id)", len(actors))
	}
}

func TestExtractActors_NonOKStatus_ReturnsNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	g := newTestGenerateService(srv.URL)
	if actors, ok := g.extractActors(srv.URL); actors != nil || ok {
		t.Errorf("extractActors() = %v, want nil on a non-200 response", actors)
	}
}

// --- CheckForNewEpisodes: only the pre-repo validation short-circuit is
// unit-testable without a database. ---

func TestCheckForNewEpisodes_InvalidID_ReturnsErrorBeforeTouchingRepo(t *testing.T) {
	g := &GenerateService{}
	err := g.CheckForNewEpisodes(t.Context(), models.CheckForNewEpRequest{ID: "not-a-uuid", Title: "Show"})
	if err == nil {
		t.Fatal("CheckForNewEpisodes() error = nil, want an error for an invalid id")
	}
}
