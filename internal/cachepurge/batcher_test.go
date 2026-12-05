package cachepurge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu    sync.Mutex
	calls [][]string
	fail  error
}

func (r *recorder) send(_ context.Context, tags []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), tags...))
	return r.fail
}

func (r *recorder) got() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.calls...)
}

func TestFlushSendsNothingWhenEmpty(t *testing.T) {
	rec := &recorder{}
	b := NewBatcher(rec.send)
	if err := b.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rec.got()) != 0 {
		t.Fatalf("sent %v, want nothing", rec.got())
	}
}

func TestPayloadsFoldIntoOneSortedBatch(t *testing.T) {
	rec := &recorder{}
	b := NewBatcher(rec.send)
	b.AddPayload("m:12,movies")
	b.AddPayload("movies,m:12")
	b.AddPayload("actors, m:7 ,")
	if b.Pending() != 4 {
		t.Fatalf("pending = %d, want 4", b.Pending())
	}
	if err := b.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"actors", "m:12", "m:7", "movies"}}
	if got := rec.got(); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	if b.Pending() != 0 {
		t.Fatalf("pending after flush = %d", b.Pending())
	}
}

func TestFailedSendIsRetriedNextFlush(t *testing.T) {
	rec := &recorder{fail: errors.New("429")}
	b := NewBatcher(rec.send)
	b.Add("s:1", "series")
	if err := b.Flush(context.Background()); err == nil {
		t.Fatal("want the send error back")
	}
	b.Add("s:2")
	rec.fail = nil
	if err := b.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := rec.got()
	if len(got) != 2 || !reflect.DeepEqual(got[1], []string{"s:1", "s:2", "series"}) {
		t.Fatalf("retry batch = %v, want the failed tags plus the new one", got)
	}
}

func TestOverflowCollapsesToAllTags(t *testing.T) {
	var tags []string
	for i := 0; i < 150; i++ {
		tags = append(tags, fmt.Sprintf("m:%d", i))
	}
	tags = append(tags, "s:9", "a:nm1", "movies", "actors")
	got := Collapse(tags)
	want := []string{"actors", "actors-all", "movies", "movies-all", "series-all"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Collapse = %v, want %v", got, want)
	}
}

func TestUnderLimitKeepsPerTitleTags(t *testing.T) {
	var tags []string
	for i := 0; i < MaxTags; i++ {
		tags = append(tags, fmt.Sprintf("m:%d", i))
	}
	if got := Collapse(tags); len(got) != MaxTags || got[0] != "m:0" {
		t.Fatalf("exactly %d tags must pass as they are, got %d", MaxTags, len(got))
	}
}

func TestConcurrentAdds(t *testing.T) {
	rec := &recorder{}
	b := NewBatcher(rec.send)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.Add(fmt.Sprintf("m:%d", i%10), "movies")
		}(i)
	}
	wg.Wait()
	if b.Pending() != 11 {
		t.Fatalf("pending = %d, want 11", b.Pending())
	}
}

func TestRunFlusherFlushesOnTickAndOnShutdown(t *testing.T) {
	rec := &recorder{}
	b := NewBatcher(rec.send)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunFlusher(ctx, b, 20*time.Millisecond, t.Logf); close(done) }()
	b.Add("m:1")
	deadline := time.Now().Add(2 * time.Second)
	for len(rec.got()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(rec.got()) != 1 {
		t.Fatalf("tick did not flush: %v", rec.got())
	}
	b.Add("m:2")
	cancel()
	<-done
	got := rec.got()
	if len(got) != 2 || got[1][0] != "m:2" {
		t.Fatalf("shutdown did not flush the rest: %v", got)
	}
}

func TestClientPostsTagsWithSecret(t *testing.T) {
	var gotKey, gotType string
	var gotBody map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Internal-Api-Key")
		gotType = r.Header.Get("Content-Type")
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := NewClient(srv.URL, "s3cret").Purge(context.Background(), []string{"m:1", "movies"}); err != nil {
		t.Fatal(err)
	}
	if gotKey != "s3cret" || gotType != "application/json" {
		t.Fatalf("headers key=%q type=%q", gotKey, gotType)
	}
	if !reflect.DeepEqual(gotBody["tags"], []string{"m:1", "movies"}) {
		t.Fatalf("body %v", gotBody)
	}
}

func TestClientNon2xxIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limited"}`))
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "x").Purge(context.Background(), []string{"m:1"})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err = %v, want a 429 error", err)
	}
}

func TestDefaultURL(t *testing.T) {
	if c := NewClient("", "x"); c.URL != DefaultURL {
		t.Fatalf("URL = %q", c.URL)
	}
}

func TestInstallSQLCoversEveryTable(t *testing.T) {
	sql := InstallSQL()
	for _, tbl := range tables {
		if !strings.Contains(sql, "to_regclass('public."+tbl.name+"')") {
			t.Errorf("no guarded trigger for %s", tbl.name)
		}
	}
	if !strings.Contains(sql, "'"+Version+"'") {
		t.Error("version marker missing")
	}
	if !strings.Contains(sql, "subtitle_checked_by") {
		t.Error("bookkeeping columns must be ignored on movies/series/episodes")
	}
	un := UninstallSQL()
	if !strings.Contains(un, "DROP FUNCTION IF EXISTS cache_purge_notify()") {
		t.Error("uninstall must drop the function")
	}
}
