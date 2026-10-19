package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

type failingIndexPublisher struct {
	calls   int
	id      int64
	version uint64
}

func (publisher *failingIndexPublisher) Publish(ctx context.Context, id int64, version uint64) error {
	publisher.calls++
	publisher.id, publisher.version = id, version
	if ctx.Err() != nil {
		return errors.New("request cancellation leaked into committed publish")
	}
	return errors.New("redis://private:secret@host unavailable")
}

func TestArticleIndexCommitNotificationFailureIsLoggedAndDetached(t *testing.T) {
	var logs bytes.Buffer
	publisher := &failingIndexPublisher{}
	notifier := articleIndexNotifier{publisher: publisher, logger: slog.New(slog.NewTextHandler(&logs, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// This has no error result: a committed business write is already durable.
	notifier.ArticleCommitted(ctx, 17, 4)
	if publisher.calls != 1 || publisher.id != 17 || publisher.version != 4 {
		t.Fatalf("publication=%+v", publisher)
	}
	if !strings.Contains(logs.String(), "article_id=17") || !strings.Contains(logs.String(), "version=4") || strings.Contains(logs.String(), "secret") {
		t.Fatalf("unsafe or missing failure log: %s", logs.String())
	}
}

type indexLifecycleWorker struct {
	name   string
	events *[]string
	err    error
}

func (worker indexLifecycleWorker) Start(context.Context) error {
	*worker.events = append(*worker.events, "start "+worker.name)
	return nil
}

func (worker indexLifecycleWorker) Stop(context.Context) error {
	*worker.events = append(*worker.events, "stop "+worker.name)
	return worker.err
}

func TestArticleIndexLifecycleStopsBothWorkersOnIndexStopFailure(t *testing.T) {
	var events []string
	sentinel := errors.New("index stop failed")
	worker := articleIndexCleanupWorker{
		images: indexLifecycleWorker{name: "images", events: &events},
		index:  indexLifecycleWorker{name: "index", events: &events, err: sentinel},
	}
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := worker.Stop(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("stop=%v", err)
	}
	if strings.Join(events, ",") != "start images,start index,stop index,stop images" {
		t.Fatalf("lifecycle=%v", events)
	}
}
