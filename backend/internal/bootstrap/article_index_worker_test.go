package bootstrap

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/articleindex"
)

type indexRunnerStub struct {
	started chan context.Context
}

func (r indexRunnerStub) Replay(ctx context.Context) error {
	r.started <- ctx
	return nil
}

type indexTimerStub struct {
	tick    chan time.Time
	stopped chan struct{}
}

func (t *indexTimerStub) C() <-chan time.Time { return t.tick }
func (t *indexTimerStub) Stop() bool {
	close(t.stopped)
	return true
}

func TestArticleIndexWorkerImmediateDailyUTCAndCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan context.Context, 3)
	workerAPI, err := NewArticleIndexWorker(indexRunnerStub{started: started}, "03:00", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	worker, ok := workerAPI.(*articleIndexWorker)
	if !ok {
		t.Fatal("unexpected article index worker type")
	}
	// 04:00 in UTC+2 is 02:00 UTC: the next daily replay is one hour away.
	now := time.Date(2026, 10, 18, 4, 0, 0, 0, time.FixedZone("local", 2*60*60))
	worker.now = func() time.Time { return now }
	type timerCreation struct {
		delay time.Duration
		timer *indexTimerStub
	}
	created := make(chan timerCreation, 2)
	worker.newTimer = func(delay time.Duration) articleIndexTimer {
		timer := &indexTimerStub{tick: make(chan time.Time, 1), stopped: make(chan struct{})}
		created <- timerCreation{delay: delay, timer: timer}
		return timer
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := worker.Stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("immediate replay missing")
	}
	var first timerCreation
	select {
	case first = <-created:
	case <-ctx.Done():
		t.Fatal("daily timer missing")
	}
	if first.delay != time.Hour {
		t.Fatalf("UTC schedule delay: %v", first.delay)
	}
	// The injected clock advances before the tick is delivered, without wall-clock waiting.
	now = now.Add(time.Hour)
	first.timer.tick <- now
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("scheduled replay missing")
	}
	var second timerCreation
	select {
	case second = <-created:
	case <-ctx.Done():
		t.Fatal("next daily timer missing")
	}
	if second.delay != 24*time.Hour {
		t.Fatalf("next daily replay delay: %v", second.delay)
	}
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-second.timer.stopped:
	default:
		t.Fatal("daily timer was not stopped")
	}
}

type indexCancelRunner struct {
	started chan struct{}
}

func (r indexCancelRunner) Replay(ctx context.Context) error {
	close(r.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestArticleIndexWorkerStopCancelsReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	worker, err := NewArticleIndexWorker(indexCancelRunner{started: started}, "03:00", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("replay did not start")
	}
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

type indexBackfillSource struct{}

func (indexBackfillSource) IndexUpperID(context.Context) (int64, error) { return 7, nil }
func (indexBackfillSource) IndexPendingPage(_ context.Context, after, _ int64, _ int) ([]article.IndexNotification, error) {
	if after == 0 {
		return []article.IndexNotification{{ArticleID: 7, Version: 3}}, nil
	}
	return nil, nil
}

type indexBackfillPublisher struct {
	published chan article.IndexNotification
}

func (p indexBackfillPublisher) Publish(_ context.Context, id int64, version uint64) error {
	p.published <- article.IndexNotification{ArticleID: id, Version: version}
	return nil
}

func TestArticleIndexWorkerBackfillAndManualRepairShareReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	published := make(chan article.IndexNotification, 2)
	replay, err := articleindex.NewReplay(indexBackfillSource{}, indexBackfillPublisher{published: published}, 100)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := NewArticleIndexWorker(replay, "03:00", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-published:
		if value.ArticleID != 7 || value.Version != 3 {
			t.Fatalf("unexpected startup backfill: %+v", value)
		}
	case <-ctx.Done():
		t.Fatal("startup backfill missing")
	}
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	// This is the exact replay method used by cmd/article-index-replay.
	if err := replay.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-published:
		if value.ArticleID != 7 || value.Version != 3 {
			t.Fatalf("unexpected manual repair: %+v", value)
		}
	default:
		t.Fatal("manual repair publication missing")
	}
}
