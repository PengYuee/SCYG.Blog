package articleindex

import (
	"context"
	"errors"
	"fmt"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
)

// ReplaySource supplies a bounded keyset view, including pending deleted articles.
type ReplaySource interface {
	IndexUpperID(context.Context) (int64, error)
	IndexPendingPage(context.Context, int64, int64, int) ([]article.IndexNotification, error)
}

// NotificationPublisher appends one article version to the notification stream.
type NotificationPublisher interface {
	Publish(context.Context, int64, uint64) error
}

// Replay republishes pending versions within one captured article ID upper bound.
type Replay struct {
	source    ReplaySource
	publisher NotificationPublisher
	pageSize  int
}

// NewReplay constructs the entrypoint shared by the worker and manual command.
func NewReplay(source ReplaySource, publisher NotificationPublisher, pageSize int) (*Replay, error) {
	if source == nil || publisher == nil || pageSize <= 0 {
		return nil, errors.New("article index replay requires source, publisher and positive page size")
	}
	return &Replay{source: source, publisher: publisher, pageSize: pageSize}, nil
}

// Replay scans keyset pages serially and returns query or publication failures.
func (r *Replay) Replay(ctx context.Context) error {
	upper, err := r.source.IndexUpperID(ctx)
	if err != nil {
		return fmt.Errorf("read article index upper ID: %w", err)
	}
	for after := int64(0); after < upper; {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := r.source.IndexPendingPage(ctx, after, upper, r.pageSize)
		if err != nil {
			return fmt.Errorf("read pending article index page: %w", err)
		}
		if len(page) == 0 {
			return nil
		}
		for _, notification := range page {
			if err := r.publisher.Publish(ctx, notification.ArticleID, notification.Version); err != nil {
				return fmt.Errorf("publish article index notification %d: %w", notification.ArticleID, err)
			}
		}
		after = page[len(page)-1].ArticleID
	}
	return nil
}
