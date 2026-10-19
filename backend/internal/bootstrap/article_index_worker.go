package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

const articleIndexErrorKey = "error"

// ArticleIndexRunner is the shared scheduled and manual replay entrypoint.
type ArticleIndexRunner interface {
	Replay(context.Context) error
}

type articleIndexTimer interface {
	C() <-chan time.Time
	Stop() bool
}

type systemArticleIndexTimer struct{ timer *time.Timer }

func (t systemArticleIndexTimer) C() <-chan time.Time { return t.timer.C }
func (t systemArticleIndexTimer) Stop() bool          { return t.timer.Stop() }

type articleIndexWorker struct {
	runner   ArticleIndexRunner
	logger   *slog.Logger
	hour     int
	minute   int
	now      func() time.Time
	newTimer func(time.Duration) articleIndexTimer
	mutex    sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
}

// NewArticleIndexWorker constructs an immediate, then daily UTC replay worker.
// The caller owns the runner's resources and closes them after Stop returns.
func NewArticleIndexWorker(runner ArticleIndexRunner, dailyAt string, logger *slog.Logger) (CleanupWorker, error) {
	at, err := time.Parse("15:04", dailyAt)
	if err != nil || at.Format("15:04") != dailyAt {
		return nil, errors.New("article index daily time must be UTC HH:MM")
	}
	if nilLike(runner) || logger == nil {
		return nil, errors.New("article index runner and logger are required")
	}
	return &articleIndexWorker{
		runner: runner, logger: logger, hour: at.Hour(), minute: at.Minute(), now: time.Now,
		newTimer: func(delay time.Duration) articleIndexTimer {
			return systemArticleIndexTimer{timer: time.NewTimer(delay)}
		},
	}, nil
}

// Start starts one managed replay loop and is idempotent.
func (w *articleIndexWorker) Start(parent context.Context) error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.done != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	w.cancel, w.done = cancel, make(chan struct{})
	go w.run(ctx, w.done)
	return nil
}

func (w *articleIndexWorker) run(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	for {
		if ctx.Err() != nil {
			return
		}
		if err := w.runner.Replay(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.logger.WarnContext(ctx, "article index replay failed; retrying at next daily schedule", slog.Any(articleIndexErrorKey, err))
		}
		if ctx.Err() != nil {
			return
		}
		now := w.now().UTC()
		next := time.Date(now.Year(), now.Month(), now.Day(), w.hour, w.minute, 0, 0, time.UTC)
		if !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
		timer := w.newTimer(next.Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C():
			timer.Stop()
		}
	}
}

// Stop cancels in-flight replay and waits within the caller's shutdown deadline.
func (w *articleIndexWorker) Stop(ctx context.Context) error {
	w.mutex.Lock()
	done, cancel := w.done, w.cancel
	w.mutex.Unlock()
	if done == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
