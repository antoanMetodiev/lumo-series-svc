package cachepurge

import (
	"context"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// FlushEvery is how often pending tags go out. Two services share the
// account's 5-a-minute purge budget (bucket of 25); every 15 s each is
// 8 a minute together at the very worst — only during a burst of changes,
// which the bucket absorbs, and a refused batch is simply retried.
const FlushEvery = 15 * time.Second

// Listen holds one connection of its own (not from the pool: LISTEN needs a
// connection that stays put) on Channel and feeds every payload to b,
// reconnecting with backoff until ctx ends. A NOTIFY sent while it was
// reconnecting is lost — the site's cache TTLs (minutes) are the backstop.
func Listen(ctx context.Context, connConfig *pgx.ConnConfig, b *Batcher, logf func(string, ...any)) {
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := listenOnce(ctx, connConfig, b)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		logf("cachepurge: listener stopped (%v), reconnecting in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func listenOnce(ctx context.Context, connConfig *pgx.ConnConfig, b *Batcher) error {
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		b.AddPayload(n.Payload)
	}
}

// RunFlusher flushes b every interval until ctx ends, then once more.
func RunFlusher(ctx context.Context, b *Batcher, interval time.Duration, logf func(string, ...any)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := b.Flush(final); err != nil {
				logf("cachepurge: last flush failed: %v", err)
			}
			cancel()
			return
		case <-ticker.C:
			if err := b.Flush(ctx); err != nil {
				logf("cachepurge: purge failed, will retry: %v", err)
			}
		}
	}
}

// Start installs the triggers and runs the listener and flusher in the
// background. secret empty (local dev) or disabled: nothing runs. Errors
// are logged, never fatal — the site still works on cache TTLs alone.
func Start(ctx context.Context, pool *pgxpool.Pool, url, secret string, disabled bool) {
	if disabled || secret == "" {
		log.Printf("cachepurge: off (disabled=%v, secret set=%v)", disabled, secret != "")
		return
	}
	b := NewBatcher(NewClient(url, secret).Purge)
	go func() {
		// In the background: a table lock can hold this up for seconds, and
		// the service must not wait for it to start serving.
		installed, err := Install(ctx, pool)
		switch {
		case err != nil:
			log.Printf("cachepurge: installing triggers failed (will retry on next start): %v", err)
		case installed:
			log.Printf("cachepurge: triggers %s installed", Version)
		}
		go RunFlusher(ctx, b, FlushEvery, log.Printf)
		log.Printf("cachepurge: listening on %q, purging every %s", Channel, FlushEvery)
		Listen(ctx, pool.Config().ConnConfig.Copy(), b, log.Printf)
	}()
}
