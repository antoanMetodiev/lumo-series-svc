package series

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"lumo-series-svc/internal/models"
)

var today = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type fakeStore struct {
	list   []CatalogSeries
	have   map[uuid.UUID]map[EpisodeKey]bool
	added  map[uuid.UUID][]models.Episode
	addErr error
	keyErr error
}

func (f *fakeStore) SeriesForEpisodeCheck(context.Context) ([]CatalogSeries, error) {
	return f.list, nil
}
func (f *fakeStore) EpisodeKeys(_ context.Context, id uuid.UUID) (map[EpisodeKey]bool, error) {
	if f.keyErr != nil {
		return nil, f.keyErr
	}
	out := map[EpisodeKey]bool{}
	for k := range f.have[id] {
		out[k] = true
	}
	return out, nil
}
func (f *fakeStore) AddMissingEpisodes(_ context.Context, id uuid.UUID, eps []models.Episode) (int, error) {
	if f.addErr != nil {
		return 0, f.addErr
	}
	if f.added == nil {
		f.added = map[uuid.UUID][]models.Episode{}
	}
	f.added[id] = append(f.added[id], eps...)
	return len(eps), nil
}

type fakeSource struct {
	status      map[string]*TVStatus
	seasons     map[string]map[int][]models.Episode
	statusCalls []string
	seasonCalls []string
	statusErr   error
}

func (f *fakeSource) TVStatus(id string) (*TVStatus, error) {
	f.statusCalls = append(f.statusCalls, id)
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	return f.status[id], nil
}
func (f *fakeSource) SeasonEpisodes(id string, season int) ([]models.Episode, error) {
	f.seasonCalls = append(f.seasonCalls, id+"/"+strconv.Itoa(season))
	return f.seasons[id][season], nil
}

func ep(season, number int) models.Episode {
	s, n := strconv.Itoa(season), strconv.Itoa(number)
	return models.Episode{Season: &s, EpisodeNumber: &n, VideoURL: "https://vidsrc.icu/embed/tv/x/" + s + "/" + n}
}

func keys(pairs ...[2]int) map[EpisodeKey]bool {
	out := map[EpisodeKey]bool{}
	for _, p := range pairs {
		out[EpisodeKey{p[0], p[1]}] = true
	}
	return out
}

func checker(store *fakeStore, src *fakeSource, enriched *[]string) *NewEpisodes {
	return &NewEpisodes{
		store: store, source: src,
		enrich:   func(id string) { *enriched = append(*enriched, id) },
		now:      func() time.Time { return today },
		skipTill: map[string]time.Time{},
	}
}

func epKeys(eps []models.Episode) []EpisodeKey {
	var out []EpisodeKey
	for _, e := range eps {
		k, _ := keyOf(e)
		out = append(out, k)
	}
	return out
}

func TestRunOnce_AddsOnlyTheMissingAiredEpisodes(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: id, TmdbID: "100", Title: "Show"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{id: keys([2]int{1, 1}, [2]int{1, 2}, [2]int{2, 1})},
	}
	src := &fakeSource{
		status: map[string]*TVStatus{"100": {Status: "Returning Series", LastAired: &EpisodeKey{2, 3},
			Seasons: []SeasonInfo{{0, 5, "2020-01-01"}, {1, 2, "2024-01-01"}, {2, 8, "2026-11-20"}}}},
		seasons: map[string]map[int][]models.Episode{"100": {2: {ep(2, 1), ep(2, 2), ep(2, 3)}}},
	}
	var enriched []string
	checked, added, err := checker(store, src, &enriched).RunOnce(t.Context())
	if err != nil || checked != 1 || added != 2 {
		t.Fatalf("RunOnce = %d, %d, %v; want 1 checked, 2 added", checked, added, err)
	}
	if got := epKeys(store.added[id]); !slices.Equal(got, []EpisodeKey{{2, 2}, {2, 3}}) {
		t.Fatalf("added %v, want S2E2 and S2E3", got)
	}
	if !slices.Equal(src.seasonCalls, []string{"100/2"}) {
		t.Fatalf("season calls %v: season 1 is complete and specials are skipped", src.seasonCalls)
	}
	if !slices.Equal(enriched, []string{"100"}) {
		t.Fatalf("enrich calls %v, want the series once (Bulgarian names of the new episodes)", enriched)
	}
}

func TestRunOnce_UpToDateSeriesCostsOneRequest(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: id, TmdbID: "100"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{id: keys([2]int{1, 1}, [2]int{1, 2})},
	}
	src := &fakeSource{status: map[string]*TVStatus{"100": {Status: "Returning Series", LastAired: &EpisodeKey{1, 2},
		Seasons: []SeasonInfo{{1, 2, "2025-01-01"}}}}}
	var enriched []string
	_, added, _ := checker(store, src, &enriched).RunOnce(t.Context())
	if added != 0 || len(src.seasonCalls) != 0 || len(enriched) != 0 || len(src.statusCalls) != 1 {
		t.Fatalf("added %d, season calls %v, enrich %v, status calls %v", added, src.seasonCalls, enriched, src.statusCalls)
	}
}

func TestRunOnce_NewSeason(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: id, TmdbID: "7"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{id: keys([2]int{1, 1}, [2]int{1, 2})},
	}
	src := &fakeSource{
		status: map[string]*TVStatus{"7": {Status: "Returning Series", LastAired: &EpisodeKey{2, 1},
			Seasons: []SeasonInfo{{1, 2, "2024-01-01"}, {2, 10, "2026-12-05"}, {3, 0, ""}}}},
		seasons: map[string]map[int][]models.Episode{"7": {2: {ep(2, 1)}}},
	}
	var enriched []string
	_, added, _ := checker(store, src, &enriched).RunOnce(t.Context())
	if added != 1 || !slices.Equal(epKeys(store.added[id]), []EpisodeKey{{2, 1}}) {
		t.Fatalf("added %d %v, want the first episode of season 2", added, epKeys(store.added[id]))
	}
}

func TestRunOnce_EndedAndCompleteIsSkippedForAWeek(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: id, TmdbID: "9"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{id: keys([2]int{1, 1})},
	}
	src := &fakeSource{status: map[string]*TVStatus{"9": {Status: "Ended", LastAired: &EpisodeKey{1, 1}, Seasons: []SeasonInfo{{1, 1, "2020-01-01"}}}}}
	var enriched []string
	n := checker(store, src, &enriched)
	n.RunOnce(t.Context())
	if checked, _, _ := n.RunOnce(t.Context()); checked != 0 || len(src.statusCalls) != 1 {
		t.Fatalf("second pass checked %d (status calls %v), want the ended series skipped", checked, src.statusCalls)
	}
	n.now = func() time.Time { return today.Add(endedSkip + time.Hour) }
	if checked, _, _ := n.RunOnce(t.Context()); checked != 1 {
		t.Fatalf("after a week checked %d, want it asked again", checked)
	}
}

func TestRunOnce_EndedButIncompleteIsStillFilled(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: id, TmdbID: "9"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{id: keys([2]int{1, 1})},
	}
	src := &fakeSource{
		status:  map[string]*TVStatus{"9": {Status: "Canceled", LastAired: &EpisodeKey{1, 2}, Seasons: []SeasonInfo{{1, 2, "2020-01-01"}}}},
		seasons: map[string]map[int][]models.Episode{"9": {1: {ep(1, 1), ep(1, 2)}}},
	}
	var enriched []string
	n := checker(store, src, &enriched)
	if _, added, _ := n.RunOnce(t.Context()); added != 1 {
		t.Fatalf("added %d, want the missing last episode", added)
	}
	if _, skipped := n.skipTill["9"]; skipped {
		t.Fatal("an incomplete series must not be skipped")
	}
}

func TestRunOnce_OneFailingSeriesDoesNotStopTheRest(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	store := &fakeStore{
		list: []CatalogSeries{{ID: a, TmdbID: "1"}, {ID: b, TmdbID: "2"}},
		have: map[uuid.UUID]map[EpisodeKey]bool{},
	}
	src := &fakeSource{
		status: map[string]*TVStatus{
			"1": nil, // TMDB 404
			"2": {Status: "Returning Series", LastAired: &EpisodeKey{1, 1}, Seasons: []SeasonInfo{{1, 3, "2026-12-01"}}},
		},
		seasons: map[string]map[int][]models.Episode{"2": {1: {ep(1, 1)}}},
	}
	var enriched []string
	checked, added, err := checker(store, src, &enriched).RunOnce(t.Context())
	if err != nil || checked != 2 || added != 1 {
		t.Fatalf("RunOnce = %d, %d, %v; want 2 checked, 1 added", checked, added, err)
	}
}

func TestRunOnce_StoreErrorIsReportedPerSeries(t *testing.T) {
	id := uuid.New()
	store := &fakeStore{list: []CatalogSeries{{ID: id, TmdbID: "1"}}, keyErr: errors.New("db down")}
	src := &fakeSource{status: map[string]*TVStatus{"1": {LastAired: &EpisodeKey{1, 1}}}}
	var enriched []string
	if _, added, err := checker(store, src, &enriched).RunOnce(t.Context()); err != nil || added != 0 {
		t.Fatalf("RunOnce = %d, %v; a per-series error is logged, the pass goes on", added, err)
	}
}

func TestSeasonsToFetch(t *testing.T) {
	st := &TVStatus{LastAired: &EpisodeKey{3, 4}, Seasons: []SeasonInfo{
		{0, 20, "2010-01-01"}, // specials: never
		{1, 10, "2020-01-01"}, // complete
		{2, 10, "2022-01-01"}, // one missing
		{3, 12, "2026-11-01"}, // running: 4 aired, we have 2
		{4, 8, "2027-03-01"},  // future
	}}
	have := map[EpisodeKey]bool{}
	for e := 1; e <= 10; e++ {
		have[EpisodeKey{1, e}] = true
	}
	for e := 1; e <= 9; e++ {
		have[EpisodeKey{2, e}] = true
	}
	have[EpisodeKey{3, 1}], have[EpisodeKey{3, 2}] = true, true
	if got := SeasonsToFetch(st, have, today); !slices.Equal(got, []int{2, 3}) {
		t.Fatalf("SeasonsToFetch = %v, want [2 3]", got)
	}
	if got := SeasonsToFetch(&TVStatus{}, have, today); got != nil {
		t.Fatalf("nothing aired: %v", got)
	}
}

func TestParseTVStatus(t *testing.T) {
	raw := `{"status":"Returning Series","last_episode_to_air":{"season_number":2,"episode_number":5,"air_date":"2026-12-01"},
		"seasons":[{"season_number":0,"episode_count":3,"air_date":"2019-01-01"},{"season_number":1,"episode_count":8,"air_date":"2024-01-01"},
		{"season_number":2,"episode_count":10,"air_date":null}]}`
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		t.Fatal(err)
	}
	st := ParseTVStatus(body)
	if st.Status != "Returning Series" || st.LastAired == nil || *st.LastAired != (EpisodeKey{2, 5}) {
		t.Fatalf("status %+v", st)
	}
	if len(st.Seasons) != 3 || st.Seasons[1] != (SeasonInfo{1, 8, "2024-01-01"}) || st.Seasons[2].AirDate != "" {
		t.Fatalf("seasons %+v", st.Seasons)
	}
	dec = json.NewDecoder(strings.NewReader(`{"status":"In Production","last_episode_to_air":null,"seasons":[]}`))
	dec.UseNumber()
	body = nil
	_ = dec.Decode(&body)
	if st := ParseTVStatus(body); st.LastAired != nil {
		t.Fatalf("not aired yet: %+v", st.LastAired)
	}
}

func TestNewEpisodesDisabledOnRender(t *testing.T) {
	t.Setenv("RENDER", "true")
	if !NewEpisodesDisabled() {
		t.Fatal("must be off on Render (read-only Aiven)")
	}
	t.Setenv("RENDER", "")
	t.Setenv("NEW_EPISODES_DISABLED", "true")
	if !NewEpisodesDisabled() {
		t.Fatal("NEW_EPISODES_DISABLED must turn it off")
	}
	t.Setenv("NEW_EPISODES_DISABLED", "")
	if NewEpisodesDisabled() {
		t.Fatal("on by default on Oracle")
	}
}
