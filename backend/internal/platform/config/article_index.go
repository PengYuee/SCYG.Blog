package config

import (
	"strings"
	"time"
)

// ArticleIndex contains immutable notification and replay settings.
type ArticleIndex struct{ raw rawArticleIndex }

// Enabled controls automatic notification publishing and replay.
func (c ArticleIndex) Enabled() bool { return c.raw.Enabled }

// Stream is the Redis stream shared with the article index consumer.
func (c ArticleIndex) Stream() string { return c.raw.Stream }

// DailyAt is the daily replay time in UTC, formatted as HH:MM.
func (c ArticleIndex) DailyAt() string { return c.raw.DailyAt }

// PageSize bounds each keyset replay query.
func (c ArticleIndex) PageSize() int { return c.raw.PageSize }

// PublishTimeout bounds one Redis publication.
func (c ArticleIndex) PublishTimeout() time.Duration { return c.raw.PublishTimeout }

// ArticleIndex returns immutable article indexing settings.
func (c Config) ArticleIndex() ArticleIndex { return c.articleIndex }

type rawArticleIndex struct {
	Enabled        bool          `mapstructure:"enabled"`
	Stream         string        `mapstructure:"stream"`
	DailyAt        string        `mapstructure:"daily_at"`
	PageSize       int           `mapstructure:"page_size"`
	PublishTimeout time.Duration `mapstructure:"publish_timeout"`
}

func validateArticleIndex(raw rawArticleIndex) (ArticleIndex, error) {
	if strings.TrimSpace(raw.Stream) == "" {
		return ArticleIndex{}, invalid("article_index.stream", "must not be empty")
	}
	at, err := time.Parse("15:04", raw.DailyAt)
	if err != nil || at.Format("15:04") != raw.DailyAt {
		return ArticleIndex{}, invalid("article_index.daily_at", "must be UTC HH:MM")
	}
	if raw.PageSize <= 0 {
		return ArticleIndex{}, invalid("article_index.page_size", "must be positive")
	}
	if raw.PublishTimeout <= 0 {
		return ArticleIndex{}, invalid("article_index.publish_timeout", "must be positive")
	}
	return ArticleIndex{raw: raw}, nil
}
