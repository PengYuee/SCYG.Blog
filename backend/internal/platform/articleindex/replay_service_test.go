package articleindex

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
)

type replaySourceStub struct {
	calls [][3]int64
	err   error
}

func (*replaySourceStub) IndexUpperID(context.Context) (int64, error) { return 8, nil }
func (s *replaySourceStub) IndexPendingPage(_ context.Context, after, upper int64, limit int) ([]article.IndexNotification, error) {
	s.calls = append(s.calls, [3]int64{after, upper, int64(limit)})
	if s.err != nil {
		return nil, s.err
	}
	switch after {
	case 0:
		return []article.IndexNotification{{ArticleID: 2, Version: 3}, {ArticleID: 5, Version: 7}}, nil
	case 5:
		return []article.IndexNotification{{ArticleID: 8, Version: 9}}, nil
	default:
		return nil, nil
	}
}

type publisherStub struct {
	published []article.IndexNotification
	err       error
}

func (p *publisherStub) Publish(_ context.Context, id int64, version uint64) error {
	p.published = append(p.published, article.IndexNotification{ArticleID: id, Version: version})
	return p.err
}

func TestReplayFixedUpperKeyset(t *testing.T) {
	source, publisher := &replaySourceStub{}, &publisherStub{}
	replay, err := NewReplay(source, publisher, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.Replay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(source.calls, [][3]int64{{0, 8, 2}, {5, 8, 2}}) {
		t.Fatalf("unexpected keyset calls: %v", source.calls)
	}
	if !reflect.DeepEqual(publisher.published, []article.IndexNotification{{ArticleID: 2, Version: 3}, {ArticleID: 5, Version: 7}, {ArticleID: 8, Version: 9}}) {
		t.Fatalf("unexpected publications: %v", publisher.published)
	}
}

func TestReplayReturnsFailures(t *testing.T) {
	failure := errors.New("unavailable")
	for _, queryFailure := range []bool{false, true} {
		source, publisher := &replaySourceStub{}, &publisherStub{}
		if queryFailure {
			source.err = failure
		} else {
			publisher.err = failure
		}
		replay, err := NewReplay(source, publisher, 2)
		if err != nil {
			t.Fatal(err)
		}
		if err := replay.Replay(context.Background()); !errors.Is(err, failure) {
			t.Fatalf("failure lost: %v", err)
		}
		if len(source.calls) != 1 || len(publisher.published) > 1 {
			t.Fatal("replay continued after failure")
		}
	}
}
