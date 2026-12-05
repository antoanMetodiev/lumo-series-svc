package indexnow

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeCatalog struct{ urls []string }

func (f *fakeCatalog) list(context.Context) ([]string, error) { return f.urls, nil }

func newPoller(cat *fakeCatalog, keyLive *bool, sent *[][]string, fail *bool) *Poller {
	return &Poller{
		List: cat.list,
		Submit: func(_ context.Context, urls []string) error {
			if *fail {
				return errors.New("boom")
			}
			*sent = append(*sent, append([]string(nil), urls...))
			return nil
		},
		KeyLive: func(context.Context) bool { return *keyLive },
		Logf:    func(string, ...any) {},
	}
}

func TestFirstRoundOnlySeedsThenNewPagesAreSubmittedOnce(t *testing.T) {
	cat := &fakeCatalog{urls: []string{"a", "b"}}
	live, fail := true, false
	var sent [][]string
	p := newPoller(cat, &live, &sent, &fail)

	if n := p.Tick(context.Background()); n != 0 || len(sent) != 0 {
		t.Fatalf("first round submitted %d (%v), want nothing: a restart must not resubmit the catalog", n, sent)
	}
	cat.urls = []string{"a", "b", "c", "c"}
	if n := p.Tick(context.Background()); n != 1 || len(sent) != 1 || sent[0][0] != "c" {
		t.Fatalf("second round: n=%d sent=%v, want just c once", n, sent)
	}
	if n := p.Tick(context.Background()); n != 0 {
		t.Fatalf("third round resubmitted %d", n)
	}
}

func TestWaitsForTheKeyFileAndRetriesFailures(t *testing.T) {
	cat := &fakeCatalog{urls: []string{"a"}}
	live, fail := false, false
	var sent [][]string
	p := newPoller(cat, &live, &sent, &fail)
	p.Tick(context.Background())

	cat.urls = []string{"a", "new"}
	if n := p.Tick(context.Background()); n != 0 || len(sent) != 0 {
		t.Fatal("submitted before the key file was live")
	}
	live, fail = true, true
	if n := p.Tick(context.Background()); n != 0 {
		t.Fatal("a failed submit counted as sent")
	}
	fail = false
	if n := p.Tick(context.Background()); n != 1 || sent[0][0] != "new" {
		t.Fatalf("the waiting page was not sent once things worked: %v", sent)
	}
}

func TestPageURLMatchesTheSitesCanonical(t *testing.T) {
	cases := []struct {
		kind        Kind
		title, tmdb string
		want        string
	}{
		// app/sitemap.ts: /movies/${encodeURIComponent(title)}-${tmdb}
		{Movies, "Crawlers", "1376400", "https://auroraflix.cloud/movies/Crawlers-1376400"},
		{Movies, "The Hunger Games: Catching Fire", "101299", "https://auroraflix.cloud/movies/The%20Hunger%20Games%3A%20Catching%20Fire-101299"},
		{Movies, "Déjà Vu", "199119", "https://auroraflix.cloud/movies/D%C3%A9j%C3%A0%20Vu-199119"},
		{Movies, "A Dog's Perfect Christmas", "1570488", "https://auroraflix.cloud/movies/A%20Dog's%20Perfect%20Christmas-1570488"},
		{Movies, "Fast & Furious / 7+", "1", "https://auroraflix.cloud/movies/Fast%20%26%20Furious%20%2F%207%2B-1"},
		{Series, "", "1429", "https://auroraflix.cloud/series/1429"},
	}
	for _, c := range cases {
		if got := PageURL(c.kind, c.title, c.tmdb); got != c.want {
			t.Errorf("PageURL(%q) = %s, want %s", c.title, got, c.want)
		}
	}
}

func TestHTTPSubmitterSendsTheIndexNowPayload(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	if err := HTTPSubmitter(srv.Client(), srv.URL)(context.Background(), []string{"https://auroraflix.cloud/series/1"}); err != nil {
		t.Fatal(err)
	}
	if got["host"] != Host || got["key"] != Key || got["keyLocation"] != "https://auroraflix.cloud/"+Key+".txt" {
		t.Errorf("payload = %v", got)
	}
	if list, _ := got["urlList"].([]any); len(list) != 1 {
		t.Errorf("urlList = %v", got["urlList"])
	}
}

func TestHTTPSubmitterReportsRejections(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("key not valid"))
	}))
	defer srv.Close()
	if err := HTTPSubmitter(srv.Client(), srv.URL)(context.Background(), []string{"x"}); err == nil {
		t.Fatal("403 was taken as success")
	}
}

func TestKeyCheckerNeedsExactlyTheKey(t *testing.T) {
	body := Key + "\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" || r.Header.Get("User-Agent") == "Go-http-client/1.1" {
			w.WriteHeader(http.StatusForbidden) // the site's WAF
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	check := HTTPKeyChecker(srv.Client(), srv.URL)
	if !check(context.Background()) {
		t.Fatal("live key not recognised")
	}
	body = "<html>not found</html>"
	if check(context.Background()) {
		t.Fatal("an HTML page counted as the key")
	}
}

func TestDisabledOnRenderAndWhenAsked(t *testing.T) {
	t.Setenv("INDEXNOW_DISABLED", "")
	t.Setenv("CACHE_PURGE_DISABLED", "")
	t.Setenv("RENDER", "")
	if Disabled() {
		t.Fatal("disabled with no env")
	}
	for _, env := range []string{"RENDER", "CACHE_PURGE_DISABLED", "INDEXNOW_DISABLED"} {
		t.Setenv(env, "true")
		if !Disabled() {
			t.Errorf("%s=true did not disable it", env)
		}
		t.Setenv(env, "")
	}
}
