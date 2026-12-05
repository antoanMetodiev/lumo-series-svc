// Package indexnow tells search engines (Bing, Yandex, Seznam, Naver — and
// through Bing also DuckDuckGo and Yahoo) about every new movie / series page
// within minutes, via the IndexNow protocol (https://www.indexnow.org).
// Google doesn't use IndexNow; it finds new pages through the sitemap and the
// home page.
//
// It polls instead of hooking the inserts: titles are added by this service,
// the generators, "check for new episodes" (delete + re-add) and the
// scrapers, so the database is the one place that sees them all. Every
// Interval it reads the catalog's (narrow) URL list, and URLs it hasn't seen
// since it started are submitted. The first read only seeds the set, so a
// restart never resubmits the whole catalog; titles added while the service
// was down are still in the sitemap.
//
// Nothing is sent until https://auroraflix.cloud/<Key>.txt serves the key
// (IndexNow rejects the batch otherwise); it is checked again each round.
//
// Runs on Oracle only: off when CACHE_PURGE_DISABLED=true or RENDER=true
// (the Render backup copies), or INDEXNOW_DISABLED=true.
//
// This package is identical in lumo-movies-svc and lumo-series-svc.
package indexnow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// Host is the site whose pages are submitted.
	Host = "auroraflix.cloud"
	// Key is IndexNow's ownership proof, served publicly by my-app at
	// /<Key>.txt (public/c10fc203908ef1519d247adf9363955e.txt). Not a secret.
	Key = "c10fc203908ef1519d247adf9363955e"
	// Endpoint shares each submission with every IndexNow search engine.
	Endpoint = "https://api.indexnow.org/indexnow"
	// Interval between catalog reads.
	Interval = 10 * time.Minute
	// maxPerRequest is IndexNow's limit per POST.
	maxPerRequest = 10000
)

// Kind picks which catalog the service has.
type Kind string

const (
	Movies Kind = "movies"
	Series Kind = "series"
)

// Lister returns the URLs of every public page of the catalog.
type Lister func(ctx context.Context) ([]string, error)

// Submitter sends one batch of URLs.
type Submitter func(ctx context.Context, urls []string) error

// KeyChecker reports whether the key file is live on the site.
type KeyChecker func(ctx context.Context) bool

// Disabled reports whether this process must not submit (see package doc).
func Disabled() bool {
	return os.Getenv("INDEXNOW_DISABLED") == "true" || os.Getenv("CACHE_PURGE_DISABLED") == "true" || os.Getenv("RENDER") == "true"
}

// Start runs the poller in the background until ctx ends.
func Start(ctx context.Context, pool *pgxpool.Pool, kind Kind) {
	if Disabled() {
		log.Printf("indexnow: disabled on this instance")
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	p := &Poller{
		List:     PoolLister(pool, kind),
		Submit:   HTTPSubmitter(client, Endpoint),
		KeyLive:  HTTPKeyChecker(client, "https://"+Host+"/"+Key+".txt"),
		Logf:     log.Printf,
		Interval: Interval,
	}
	go p.Run(context.WithoutCancel(ctx), ctx.Done())
}

// Poller remembers the URLs it has seen and submits the new ones.
type Poller struct {
	List     Lister
	Submit   Submitter
	KeyLive  KeyChecker
	Logf     func(format string, args ...any)
	Interval time.Duration

	seen   map[string]struct{}
	seeded bool
}

// Run polls every Interval until done is closed.
func (p *Poller) Run(ctx context.Context, done <-chan struct{}) {
	p.Tick(ctx)
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			p.Tick(ctx)
		}
	}
}

// Tick does one round and returns how many URLs were submitted.
func (p *Poller) Tick(ctx context.Context) int {
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	urls, err := p.List(readCtx)
	cancel()
	if err != nil {
		p.Logf("indexnow: read catalog: %v", err)
		return 0
	}
	if !p.seeded {
		p.seen = make(map[string]struct{}, len(urls))
		for _, u := range urls {
			p.seen[u] = struct{}{}
		}
		p.seeded = true
		p.Logf("indexnow: watching %d pages", len(urls))
		return 0
	}

	var fresh []string
	added := map[string]struct{}{}
	for _, u := range urls {
		if _, ok := p.seen[u]; ok {
			continue
		}
		if _, dup := added[u]; dup {
			continue
		}
		added[u] = struct{}{}
		fresh = append(fresh, u)
	}
	if len(fresh) == 0 {
		return 0
	}
	if !p.KeyLive(ctx) {
		p.Logf("indexnow: %d new pages wait: key file not live yet", len(fresh))
		return 0
	}

	sent := 0
	for start := 0; start < len(fresh); start += maxPerRequest {
		batch := fresh[start:min(start+maxPerRequest, len(fresh))]
		if err := p.Submit(ctx, batch); err != nil {
			// Not marked seen: tried again next round.
			p.Logf("indexnow: submit %d pages: %v", len(batch), err)
			continue
		}
		for _, u := range batch {
			p.seen[u] = struct{}{}
		}
		sent += len(batch)
	}
	if sent > 0 {
		p.Logf("indexnow: submitted %d new pages", sent)
	}
	return sent
}

// PoolLister reads the catalog's page URLs, built exactly like my-app's
// app/sitemap.ts (movies: /movies/<encodeURIComponent(title)>-<tmdb>,
// series: /series/<tmdb>). Two narrow columns, no sorting.
func PoolLister(pool *pgxpool.Pool, kind Kind) Lister {
	return func(ctx context.Context) ([]string, error) {
		query := `SELECT title, tmdb_id FROM movies WHERE tmdb_id IS NOT NULL AND tmdb_id <> '' AND title IS NOT NULL AND title <> ''`
		if kind == Series {
			query = `SELECT ''::text, tmdb_id FROM series WHERE tmdb_id IS NOT NULL AND tmdb_id <> ''`
		}
		rows, err := pool.Query(ctx, query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var urls []string
		for rows.Next() {
			var title, tmdb string
			if err := rows.Scan(&title, &tmdb); err != nil {
				return nil, err
			}
			urls = append(urls, PageURL(kind, title, tmdb))
		}
		return urls, rows.Err()
	}
}

// PageURL is a title's canonical URL on the site.
func PageURL(kind Kind, title, tmdbID string) string {
	if kind == Series {
		return "https://" + Host + "/series/" + EncodeURIComponent(tmdbID)
	}
	return "https://" + Host + "/movies/" + EncodeURIComponent(title) + "-" + EncodeURIComponent(tmdbID)
}

// EncodeURIComponent matches JavaScript's: everything but A–Z a–z 0–9 and
// - _ . ! ~ * ' ( ) is percent-encoded as UTF-8 (Go's url.PathEscape keeps
// : @ & = + $ , which would give a different URL than the site's canonical).
func EncodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// HTTPSubmitter POSTs a batch to an IndexNow endpoint.
func HTTPSubmitter(client *http.Client, endpoint string) Submitter {
	return func(ctx context.Context, urls []string) error {
		body, _ := json.Marshal(map[string]any{
			"host":        Host,
			"key":         Key,
			"keyLocation": "https://" + Host + "/" + Key + ".txt",
			"urlList":     urls,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("User-Agent", "AuroraFlix-IndexNow/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
			return nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
}

// HTTPKeyChecker is true once keyURL answers 200 with exactly the key. It
// sets its own User-Agent: the site's WAF blocks Go's default one.
func HTTPKeyChecker(client *http.Client, keyURL string) KeyChecker {
	return func(ctx context.Context) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, keyURL, nil)
		if err != nil {
			return false
		}
		req.Header.Set("User-Agent", "AuroraFlix-IndexNow/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == Key
	}
}
