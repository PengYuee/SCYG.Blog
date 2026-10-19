// Package articleindex publishes article notifications and replays pending versions.
package articleindex

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
)

type streamWriter interface {
	XAdd(context.Context, *redis.XAddArgs) *redis.StringCmd
}

// Publisher owns a bounded, non-retrying Redis stream connection.
type Publisher struct {
	client  *redis.Client
	writer  streamWriter
	stream  string
	timeout time.Duration
}

// NewPublisher opens Redis using the public-search Redis URL and index settings.
func NewPublisher(ctx context.Context, redisURL string, cfg config.ArticleIndex) (*Publisher, error) {
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, errors.New("invalid article index Redis configuration")
	}
	options.MaxRetries = -1
	options.DialTimeout = cfg.PublishTimeout()
	options.ReadTimeout = cfg.PublishTimeout()
	options.WriteTimeout = cfg.PublishTimeout()
	options.ContextTimeoutEnabled = true
	client := redis.NewClient(options)
	bounded, cancel := context.WithTimeout(ctx, cfg.PublishTimeout())
	defer cancel()
	if client.Ping(bounded).Err() != nil {
		_ = client.Close()
		return nil, errors.New("article index Redis unavailable")
	}
	return &Publisher{client: client, writer: client, stream: cfg.Stream(), timeout: cfg.PublishTimeout()}, nil
}

// Publish appends exactly the article identity and version, without stream trimming.
func (p *Publisher) Publish(ctx context.Context, articleID int64, version uint64) error {
	if articleID <= 0 || version == 0 {
		return errors.New("article index notification requires positive article ID and version")
	}
	bounded, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	err := p.writer.XAdd(bounded, &redis.XAddArgs{
		Stream: p.stream,
		Values: []string{"article_id", strconv.FormatInt(articleID, 10), "version", strconv.FormatUint(version, 10)},
	}).Err()
	if err != nil {
		if bounded.Err() != nil {
			return bounded.Err()
		}
		return errors.New("article index publication failed")
	}
	return nil
}

// Close releases the owned Redis pool.
func (p *Publisher) Close() error { return p.client.Close() }
