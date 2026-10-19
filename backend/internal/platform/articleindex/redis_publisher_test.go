package articleindex

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type streamWriterStub struct {
	args     *redis.XAddArgs
	deadline time.Time
}

func (s *streamWriterStub) XAdd(ctx context.Context, args *redis.XAddArgs) *redis.StringCmd {
	s.args = args
	s.deadline, _ = ctx.Deadline()
	return redis.NewStringResult("1-0", nil)
}

func TestPublisherExactStreamFieldsWithoutTrim(t *testing.T) {
	writer := &streamWriterStub{}
	publisher := &Publisher{writer: writer, stream: "scyg:article-index", timeout: time.Second}
	if err := publisher.Publish(context.Background(), 42, math.MaxUint64); err != nil {
		t.Fatal(err)
	}
	if writer.deadline.IsZero() {
		t.Fatal("publication has no context deadline")
	}
	want := &redis.XAddArgs{
		Stream: "scyg:article-index",
		Values: []string{"article_id", "42", "version", "18446744073709551615"},
	}
	if !reflect.DeepEqual(writer.args, want) {
		t.Fatalf("unexpected XADD arguments: %#v", writer.args)
	}
}

func TestPublisherRejectsNonpositiveIdentityOrVersion(t *testing.T) {
	for _, input := range []struct {
		id      int64
		version uint64
	}{{id: 0, version: 1}, {id: -1, version: 1}, {id: 1, version: 0}} {
		writer := &streamWriterStub{}
		publisher := &Publisher{writer: writer, stream: "scyg:article-index", timeout: time.Second}
		if err := publisher.Publish(context.Background(), input.id, input.version); err == nil {
			t.Fatalf("accepted invalid identity/version: %+v", input)
		}
		if writer.args != nil {
			t.Fatal("invalid notification reached Redis")
		}
	}
}
