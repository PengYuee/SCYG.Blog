package blogcontent

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	blogv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/blog/v1"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

type testIndexSource struct {
	t       *testing.T
	deleted atomic.Bool
}

func (source *testIndexSource) GetIndexSource(ctx context.Context, id int64) (article.IndexSource, error) {
	source.t.Helper()
	if _, present := identityauth.PrincipalFromContext(ctx); present {
		source.t.Error("index RPC impersonated a user")
	}
	if id == 99 {
		return article.IndexSource{}, &article.Error{Code: article.CodeNotFound}
	}
	return article.IndexSource{ArticleID: id, Version: 3, IndexedVersion: 1, IsDeleted: source.deleted.Load(), Title: "title", Digest: "digest", Content: "body", Status: "draft", ArticleTypeID: 4, TagIDs: []int64{5}}, nil
}

func (source *testIndexSource) ConfirmIndexed(_ context.Context, id int64, version uint64) (article.IndexSource, error) {
	if version > 3 {
		return article.IndexSource{}, &article.Error{Code: article.CodeFailedPrecondition}
	}
	return article.IndexSource{ArticleID: id, Version: 3, IndexedVersion: version}, nil
}

func TestArticleIndexSourceRPCTrustedSnapshotDeletionAndErrors(t *testing.T) {
	source := &testIndexSource{t: t}
	server := grpc.NewServer()
	if err := RegisterArticleIndexSource(server, source); err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1024 * 1024)
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-exited; err != nil {
			t.Error(err)
		}
		_ = listener.Close()
	})
	connection, err := grpc.NewClient("passthrough:///index", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	client := blogv1.NewArticleIndexSourceServiceClient(connection)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	response, err := client.GetArticleIndexSource(ctx, &blogv1.GetArticleIndexSourceRequest{ArticleId: 1})
	if err != nil || response.Source.Content != "body" || response.Source.Version != 3 || response.Source.IndexedVersion != 1 || response.Source.Status != blogv1.ArticleStatus_ARTICLE_STATUS_DRAFT {
		t.Fatalf("source=%v error=%v", response, err)
	}
	source.deleted.Store(true)
	response, err = client.GetArticleIndexSource(ctx, &blogv1.GetArticleIndexSourceRequest{ArticleId: 1})
	if err != nil || !response.Source.IsDeleted || response.Source.Content != "" || response.Source.Title != "" || len(response.Source.TagIds) != 0 {
		t.Fatalf("deleted=%v error=%v", response, err)
	}
	for id, code := range map[int64]codes.Code{0: codes.InvalidArgument, 99: codes.NotFound} {
		if _, err := client.GetArticleIndexSource(ctx, &blogv1.GetArticleIndexSourceRequest{ArticleId: id}); status.Code(err) != code {
			t.Fatalf("id=%d error=%v want=%v", id, err, code)
		}
	}
	if _, err := client.ConfirmArticleIndexed(ctx, &blogv1.ConfirmArticleIndexedRequest{ArticleId: 1, Version: 4}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("future confirmation=%v", err)
	}
	confirmed, err := client.ConfirmArticleIndexed(ctx, &blogv1.ConfirmArticleIndexedRequest{ArticleId: 1, Version: 2})
	if err != nil || confirmed.IndexedVersion != 2 || confirmed.Version != 3 {
		t.Fatalf("confirmation=%v error=%v", confirmed, err)
	}
}
