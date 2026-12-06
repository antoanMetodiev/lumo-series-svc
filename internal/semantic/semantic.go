// Package semantic is "search by description" on /movies and /series
// (2026-12-06): every title gets an embedding of its title, genres and
// description (EN + BG) from the embed container on the Oracle VM (Ollama,
// multilingual bge-m3, no API and no quota), stored with pgvector in
// title_embeddings. A query is embedded the same way; Postgres returns the
// nearest titles through an HNSW index (cosine distance), so it stays fast
// however big the catalog gets.
//
// pgvector: the Oracle Postgres image is postgres:18 + pgvector
// (tools/oracle/postgres/Dockerfile); the Aiven copies have the extension
// turned on (tools/oracle/postgres/aiven-enable-vector.sh), else pgsync could
// not mirror the table and the replication would stop.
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
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Model is the Ollama model; a row made with another model is redone.
const Model = "bge-m3"

// Dims is bge-m3's vector size (the column type).
const Dims = 1024

// indexBatchSize: titles per embed call while indexing. One at a time: the
// embed container has 2 CPUs (~1.3 s per description) and a visitor's search
// must not wait behind a long batch (8 at a time made searches take 15 s).
const indexBatchSize = 1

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

// VectorLiteral is pgvector's text form, "[0.1,0.2,...]" (cast with ::vector).
func VectorLiteral(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// Service ties the embedder and the database together.
type Service struct {
	cfg  Config
	pool *pgxpool.Pool
	emb  Embedder

	cacheMu sync.Mutex
	cache   map[string][]float32 // recent queries
}

// New returns nil when embedURL is empty (Render copies: no embed service).
func New(cfg Config, pool *pgxpool.Pool, embedURL string) *Service {
	if embedURL == "" {
		return nil
	}
	return NewWith(cfg, pool, &Ollama{URL: embedURL, Client: &http.Client{Timeout: 3 * time.Minute}})
}

func NewWith(cfg Config, pool *pgxpool.Pool, emb Embedder) *Service {
	return &Service{cfg: cfg, pool: pool, emb: emb, cache: map[string][]float32{}}
}

// CleanQuery trims a visitor's text and caps its length; "" = no search.
func CleanQuery(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if r := []rune(q); len(r) > MaxQueryLen {
		q = string(r[:MaxQueryLen])
	}
	return q
}

// queryVector embeds a visitor's text (cached: the same search, any case and
// spacing, is embedded once).
func (s *Service) queryVector(ctx context.Context, query string) ([]float32, error) {
	key := strings.ToLower(CleanQuery(query))
	s.cacheMu.Lock()
	vec, ok := s.cache[key]
	s.cacheMu.Unlock()
	if ok {
		return vec, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	vecs, err := s.emb.Embed(ctx, []string{key})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	s.cacheMu.Lock()
	if len(s.cache) >= 1000 {
		s.cache = map[string][]float32{}
	}
	s.cache[key] = vecs[0]
	s.cacheMu.Unlock()
	return vecs[0], nil
}

// searchSQL: the k nearest titles. hnsw.ef_search must be at least k, or the
// HNSW index returns fewer rows (its default is 40).
const searchSQL = `SELECT title_id::text FROM title_embeddings
	WHERE model = $1
	ORDER BY embedding <=> $2::vector
	LIMIT $3`

// Search ranks the catalog by similarity to query: up to k title ids (uuid
// strings), best first. nil for an empty query.
func (s *Service) Search(ctx context.Context, query string, k int) ([]string, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	if CleanQuery(query) == "" {
		return nil, nil
	}
	vec, err := s.queryVector(ctx, query)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL hnsw.ef_search = %d", max(k, 40))); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, searchSQL, Model, VectorLiteral(vec), k)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return ids, err
}

// EnsureTable creates title_embeddings and its HNSW index (no FK: rows of
// deleted titles are cleaned at start). The extension was created once by
// the postgres superuser on Oracle; IF NOT EXISTS is a no-op then.
func (s *Service) EnsureTable(ctx context.Context) error {
	for _, sql := range []string{
		`CREATE EXTENSION IF NOT EXISTS vector`,
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS title_embeddings (
			title_id   uuid PRIMARY KEY,
			model      text NOT NULL,
			embedding  vector(%d) NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now()
		)`, Dims),
		// Same name and definition as in internal/dbindex.
		`CREATE INDEX IF NOT EXISTS title_embeddings_hnsw ON title_embeddings USING hnsw (embedding vector_cosine_ops)`,
	} {
		if _, err := s.pool.Exec(ctx, sql); err != nil {
			return err
		}
	}
	return nil
}

// Cleanup drops the rows of deleted titles; how many.
func (s *Service) Cleanup(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM title_embeddings e WHERE NOT EXISTS (SELECT 1 FROM `+s.cfg.TitleTable+` t WHERE t.id = e.title_id)`)
	return tag.RowsAffected(), err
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
		if len(vecs[i]) != Dims {
			return 0, fmt.Errorf("embed: %d dims, want %d", len(vecs[i]), Dims)
		}
		batch.Queue(`INSERT INTO title_embeddings (title_id, model, embedding) VALUES ($1, $2, $3::vector)
			ON CONFLICT (title_id) DO UPDATE SET model = EXCLUDED.model, embedding = EXCLUDED.embedding, created_at = now()`, id, Model, VectorLiteral(vecs[i]))
	}
	if err := s.pool.SendBatch(ctx, batch).Close(); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// Start keeps embedding new titles in the background: small batches with a
// pause (the backfill shares the VM's CPU with the site), then a check every
// 5 minutes.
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
		if n, err := s.Cleanup(ctx); err != nil {
			log.Printf("semantic: cleanup: %v", err)
		} else if n > 0 {
			log.Printf("semantic: removed %d embeddings of deleted %s", n, s.cfg.TitleTable)
		}
		done := 0
		for {
			n, err := s.IndexBatch(ctx, indexBatchSize)
			switch {
			case err != nil:
				log.Printf("semantic: index batch: %v", err)
				time.Sleep(time.Minute)
			case n == 0:
				if done > 0 {
					log.Printf("semantic: embedded %d %s", done, s.cfg.TitleTable)
					done = 0
				}
				time.Sleep(5 * time.Minute)
			default:
				done += n
				time.Sleep(time.Second)
			}
		}
	}()
}
