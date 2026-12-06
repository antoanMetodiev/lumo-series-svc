// Package semantic is "search by description" on /movies and /series
// (2026-12-06): every title gets an embedding of its title, genres and
// description (EN + BG) from the embed container on the Oracle VM (Ollama,
// multilingual bge-m3, no API and no quota), stored in title_embeddings and
// kept in memory; a query is embedded the same way and the titles are ranked
// by cosine similarity, in Go (a few thousand vectors: milliseconds).
//
// No pgvector: the embeddings are a plain real[] column, so the Aiven
// replicas (logical replication, pgsync) need no extension.
//
// Same file in lumo-movies-svc and lumo-series-svc; only Config differs.
package semantic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Model is the Ollama model; a row made with another model is redone.
const Model = "bge-m3"

// MaxQueryLen caps what a visitor can send (runes).
const MaxQueryLen = 200

// ErrUnavailable: no embed service configured, or it did not answer.
var ErrUnavailable = errors.New("semantic search unavailable")

// Config names this service's catalog table and its title_translations kind.
type Config struct {
	TitleTable string // "movies" | "series"
	Kind       string // title_translations.kind: "movie" | "series"
}

// Embedder turns texts into vectors.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Ollama calls POST {url}/api/embed.
type Ollama struct {
	URL    string
	Client *http.Client
}

func (o *Ollama) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"model": Model, "input": texts})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.URL, "/")+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := o.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: HTTP %d", res.StatusCode)
	}
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embed: %d vectors for %d texts", len(out.Embeddings), len(texts))
	}
	return out.Embeddings, nil
}

// Index is the in-memory copy of title_embeddings.
type Index struct {
	mu   sync.RWMutex
	pos  map[string]int
	ids  []string
	vecs [][]float32 // normalized
}

func NewIndex() *Index { return &Index{pos: map[string]int{}} }

// Put adds or replaces one title's vector.
func (ix *Index) Put(id string, vec []float32) {
	v := normalize(vec)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if i, ok := ix.pos[id]; ok {
		ix.vecs[i] = v
		return
	}
	ix.pos[id] = len(ix.ids)
	ix.ids = append(ix.ids, id)
	ix.vecs = append(ix.vecs, v)
}

func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.ids)
}

// Top returns up to k title ids, most similar to query first.
func (ix *Index) Top(query []float32, k int) []string {
	q := normalize(query)
	ix.mu.RLock()
	type hit struct {
		id    string
		score float32
	}
	hits := make([]hit, 0, len(ix.ids))
	for i, v := range ix.vecs {
		if len(v) != len(q) {
			continue
		}
		var s float32
		for j := range v {
			s += v[j] * q[j]
		}
		hits = append(hits, hit{ix.ids[i], s})
	}
	ix.mu.RUnlock()
	sort.Slice(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	if len(hits) > k {
		hits = hits[:k]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.id
	}
	return out
}

func normalize(v []float32) []float32 {
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if n == 0 {
		return out
	}
	inv := float32(1 / math.Sqrt(n))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

// Service ties the embedder, the index and the database together.
type Service struct {
	cfg   Config
	pool  *pgxpool.Pool
	emb   Embedder
	index *Index

	cacheMu sync.Mutex
	cache   map[string][]float32 // recent queries
}

// New returns nil when embedURL is empty (Render copies: no embed service).
func New(cfg Config, pool *pgxpool.Pool, embedURL string) *Service {
	if embedURL == "" {
		return nil
	}
	return NewWith(cfg, pool, &Ollama{URL: embedURL, Client: &http.Client{Timeout: 60 * time.Second}})
}

func NewWith(cfg Config, pool *pgxpool.Pool, emb Embedder) *Service {
	return &Service{cfg: cfg, pool: pool, emb: emb, index: NewIndex(), cache: map[string][]float32{}}
}

// CleanQuery trims a visitor's text and caps its length; "" = no search.
func CleanQuery(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if r := []rune(q); len(r) > MaxQueryLen {
		q = string(r[:MaxQueryLen])
	}
	return q
}

// Search ranks the catalog by similarity to query: up to k title ids (uuid
// strings), best first.
func (s *Service) Search(ctx context.Context, query string, k int) ([]string, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	key := strings.ToLower(CleanQuery(query))
	if key == "" {
		return nil, nil
	}
	s.cacheMu.Lock()
	vec, ok := s.cache[key]
	s.cacheMu.Unlock()
	if !ok {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		vecs, err := s.emb.Embed(ctx, []string{key})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		vec = vecs[0]
		s.cacheMu.Lock()
		if len(s.cache) >= 1000 {
			s.cache = map[string][]float32{}
		}
		s.cache[key] = vec
		s.cacheMu.Unlock()
	}
	return s.index.Top(vec, k), nil
}

// EnsureTable creates title_embeddings (no FK: orphans are cleaned at Load).
func (s *Service) EnsureTable(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS title_embeddings (
		title_id   uuid PRIMARY KEY,
		model      text NOT NULL,
		embedding  real[] NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now()
	)`)
	return err
}

// Load drops rows of deleted titles and reads the rest into memory.
func (s *Service) Load(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM title_embeddings e WHERE NOT EXISTS (SELECT 1 FROM `+s.cfg.TitleTable+` t WHERE t.id = e.title_id)`); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT title_id::text, embedding FROM title_embeddings WHERE model = $1`, Model)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var vec []float32
		if err := rows.Scan(&id, &vec); err != nil {
			return err
		}
		s.index.Put(id, vec)
	}
	return rows.Err()
}

// pendingSQL: titles without an embedding of the current model, newest first.
// The text: title, genres, description, then the Bulgarian title and
// description when the translations sync has them.
func (s *Service) pendingSQL(withTranslations bool) string {
	bg, join := "", ""
	if withTranslations {
		bg = ", tr.title, tr.description"
		join = ` LEFT JOIN title_translations tr ON tr.kind = $3 AND tr.locale = 'bg' AND tr.tmdb_id = t.tmdb_id`
	}
	return `SELECT t.id::text, left(concat_ws('. ', t.title, t.genres, t.description` + bg + `), 2000)
		FROM ` + s.cfg.TitleTable + ` t` + join + `
		LEFT JOIN title_embeddings e ON e.title_id = t.id AND e.model = $1
		WHERE e.title_id IS NULL
		ORDER BY t.created_at DESC NULLS LAST
		LIMIT $2`
}

// IndexBatch embeds up to n titles that have no embedding yet; how many it did.
func (s *Service) IndexBatch(ctx context.Context, n int) (int, error) {
	var withTr bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('title_translations') IS NOT NULL`).Scan(&withTr); err != nil {
		return 0, err
	}
	args := []any{Model, n}
	if withTr {
		args = append(args, s.cfg.Kind)
	}
	rows, err := s.pool.Query(ctx, s.pendingSQL(withTr), args...)
	if err != nil {
		return 0, err
	}
	ids, texts := []string{}, []string{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			rows.Close()
			return 0, err
		}
		ids, texts = append(ids, id), append(texts, text)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return 0, err
	}
	vecs, err := s.emb.Embed(ctx, texts)
	if err != nil {
		return 0, err
	}
	batch := &pgx.Batch{}
	for i, id := range ids {
		batch.Queue(`INSERT INTO title_embeddings (title_id, model, embedding) VALUES ($1, $2, $3)
			ON CONFLICT (title_id) DO UPDATE SET model = EXCLUDED.model, embedding = EXCLUDED.embedding, created_at = now()`, id, Model, vecs[i])
	}
	if err := s.pool.SendBatch(ctx, batch).Close(); err != nil {
		return 0, err
	}
	for i, id := range ids {
		s.index.Put(id, vecs[i])
	}
	return len(ids), nil
}

// Start loads the index and keeps embedding new titles in the background:
// small batches with a pause (the backfill shares the VM's CPU with the site),
// then a check every 5 minutes.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		log.Printf("semantic: EMBED_URL not set, search by description is off")
		return
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		if err := s.EnsureTable(ctx); err != nil {
			log.Printf("semantic: table: %v", err)
			return
		}
		if err := s.Load(ctx); err != nil {
			log.Printf("semantic: load: %v", err)
		}
		log.Printf("semantic: %d %s in the index", s.index.Len(), s.cfg.TitleTable)
		for {
			n, err := s.IndexBatch(ctx, 8)
			switch {
			case err != nil:
				log.Printf("semantic: index batch: %v", err)
				time.Sleep(time.Minute)
			case n == 0:
				time.Sleep(5 * time.Minute)
			default:
				time.Sleep(2 * time.Second)
			}
		}
	}()
}
