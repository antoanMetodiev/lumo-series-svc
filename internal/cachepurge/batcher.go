package cachepurge

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// MaxTags is how many tags one Cloudflare purge request takes.
const MaxTags = 100

// Sender delivers one batch of tags (see Client.Purge).
type Sender func(ctx context.Context, tags []string) error

// Batcher collects tags from many NOTIFYs and sends them in batches: one
// purge per Flush, at most MaxTags. Cloudflare's free plan allows 5 tag
// purges a minute (a bucket of 25), so a scraper touching 500 titles must
// not turn into 500 requests. A failed send keeps its tags for the next
// Flush. Safe for concurrent use.
type Batcher struct {
	send    Sender
	mu      sync.Mutex
	pending map[string]struct{}
}

func NewBatcher(send Sender) *Batcher {
	return &Batcher{send: send, pending: map[string]struct{}{}}
}

// Add queues tags (duplicates fold).
func (b *Batcher) Add(tags ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, tag := range tags {
		if tag = strings.TrimSpace(tag); tag != "" {
			b.pending[tag] = struct{}{}
		}
	}
}

// AddPayload queues a trigger's NOTIFY payload ("m:12,movies").
func (b *Batcher) AddPayload(payload string) {
	b.Add(strings.Split(payload, ",")...)
}

// Pending is how many distinct tags wait for the next Flush.
func (b *Batcher) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Flush sends everything pending as one purge. More than MaxTags collapse:
// every m:<id> becomes movies-all and every s:<id> series-all (which the
// site puts on every movie / series entry), so the batch always fits. On
// failure the tags go back for the next Flush. Nothing pending: no request.
func (b *Batcher) Flush(ctx context.Context) error {
	b.mu.Lock()
	if len(b.pending) == 0 {
		b.mu.Unlock()
		return nil
	}
	tags := make([]string, 0, len(b.pending))
	for tag := range b.pending {
		tags = append(tags, tag)
	}
	b.pending = map[string]struct{}{}
	b.mu.Unlock()

	batch := Collapse(tags)
	if err := b.send(ctx, batch); err != nil {
		b.Add(batch...)
		return err
	}
	return nil
}

// Collapse returns tags sorted, folding per-title / per-actor tags into
// their "-all" tag when there are more than MaxTags.
func Collapse(tags []string) []string {
	set := map[string]struct{}{}
	for _, tag := range tags {
		set[tag] = struct{}{}
	}
	if len(set) > MaxTags {
		folded := map[string]struct{}{}
		for tag := range set {
			switch {
			case strings.HasPrefix(tag, "m:"):
				folded["movies-all"] = struct{}{}
			case strings.HasPrefix(tag, "s:"):
				folded["series-all"] = struct{}{}
			case strings.HasPrefix(tag, "a:"):
				folded["actors-all"] = struct{}{}
			default:
				folded[tag] = struct{}{}
			}
		}
		set = folded
	}
	out := make([]string, 0, len(set))
	for tag := range set {
		out = append(out, tag)
	}
	sort.Strings(out)
	if len(out) > MaxTags {
		out = out[:MaxTags]
	}
	return out
}
