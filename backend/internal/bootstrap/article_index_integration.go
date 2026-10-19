package bootstrap

import (
	"context"
	"errors"
	"log/slog"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/articleindex"
)

const (
	articleIndexIDKey      = "article_id"
	articleIndexVersionKey = "version"
)

// articleIndexNotifier separates committed business writes from best-effort Redis I/O.
type articleIndexNotifier struct {
	publisher articleindex.NotificationPublisher
	logger    *slog.Logger
}

func (notifier articleIndexNotifier) ArticleCommitted(ctx context.Context, id int64, version uint64) {
	// A request cancelled just after COMMIT must not suppress its publication.
	// The publisher applies its own configured timeout to this detached attempt.
	if err := notifier.publisher.Publish(context.WithoutCancel(ctx), id, version); err != nil {
		// Do not include arbitrary Redis error text or connection credentials.
		notifier.logger.ErrorContext(ctx, "article index notification failed; daily replay will retry", slog.Int64(articleIndexIDKey, id), slog.Uint64(articleIndexVersionKey, version))
	}
}

type articleIndexCleanupWorker struct {
	images CleanupWorker
	index  CleanupWorker
}

func (worker articleIndexCleanupWorker) Start(ctx context.Context) error {
	if err := worker.images.Start(ctx); err != nil {
		return err
	}
	return worker.index.Start(ctx)
}

func (worker articleIndexCleanupWorker) Stop(ctx context.Context) error {
	// Cancel indexing before either Redis or the database can be closed.
	return errors.Join(worker.index.Stop(ctx), worker.images.Stop(ctx))
}
