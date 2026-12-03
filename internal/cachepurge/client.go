package cachepurge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// DefaultURL is the site's purge endpoint (my-app app/api/internal/purge-cache).
// It holds the Cloudflare token; this service only knows the shared
// INTERNAL_SERVICE_SECRET it already has.
const DefaultURL = "https://auroraflix.cloud/api/internal/purge-cache"

// Client asks the site to purge cache tags.
type Client struct {
	URL    string
	Secret string
	HTTP   *http.Client
}

func NewClient(url, secret string) *Client {
	if url == "" {
		url = DefaultURL
	}
	return &Client{URL: url, Secret: secret, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// Purge POSTs {"tags": [...]} with the X-Internal-Api-Key header. Anything
// but a 2xx is an error (429 when Cloudflare's rate limit is hit), so the
// Batcher keeps the tags and tries again.
func (c *Client) Purge(ctx context.Context, tags []string) error {
	body, err := json.Marshal(map[string][]string{"tags": tags})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Api-Key", c.Secret)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		snippet, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("purge %v: HTTP %d %s", tags, res.StatusCode, bytes.TrimSpace(snippet))
	}
	return nil
}
