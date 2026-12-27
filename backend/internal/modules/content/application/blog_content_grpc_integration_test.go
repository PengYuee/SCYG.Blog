//go:build integration

package application_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	agentv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/agent/v1"
	blogv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/blog/v1"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/grpc/blogcontent"
)

func blogContentClient(t *testing.T, deps blogcontent.Dependencies) blogv1.BlogContentServiceClient {
	t.Helper()
	server := grpc.NewServer()
	if _, err := blogcontent.Register(server, deps); err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1024 * 1024)
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close(); <-serveErrors })
	connection, err := grpc.NewClient("passthrough:///blog-content", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return blogv1.NewBlogContentServiceClient(connection)
}

// TestBlogContentGRPCDelegatesOnlyArticleRead 使用正式授权器验证受托读取不包含字典管理权。
func TestBlogContentGRPCDelegatesOnlyArticleRead(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t)
	users, err := user.NewRepository(fixture.db.GORM())
	if err != nil {
		t.Fatal(err)
	}
	client := blogContentClient(t, blogcontent.Dependencies{
		Articles: s.articles, Taxonomy: s.taxonomy, Users: users,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	reader := fixture.otherUser(t).String()
	draft := createApplicationArticle(t, fixture, "delegated", "private body")
	got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{
		UserId: reader, ArticleId: draft.ID, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR,
	})
	if err != nil || got.GetArticle().GetContent() != draft.Content || len(got.GetArticle().GetTags()) != 1 || got.Article.Tags[0].Id != fixture.tagID {
		t.Fatalf("delegated draft = %v, err=%v", got, err)
	}
	tags, err := client.ListTags(ctx, &blogv1.ListTagsRequest{UserId: reader, Page: 1, PageSize: 1})
	if status.Code(err) != codes.PermissionDenied || tags != nil {
		t.Fatalf("unscoped tags = %v, err=%v", tags, err)
	}
	types, err := client.ListArticleTypes(ctx, &blogv1.ListArticleTypesRequest{UserId: reader, Page: 1, PageSize: 1})
	if status.Code(err) != codes.PermissionDenied || types != nil {
		t.Fatalf("unscoped article types = %v, err=%v", types, err)
	}
}

// TestBlogContentGRPCManagementLifecycle 用可切换策略保留授权和拒绝两种协议投影的覆盖。
func TestBlogContentGRPCManagementLifecycle(t *testing.T) {
	fixture, operations, articles, _, policy := operationFixture(t)
	taxonomies, err := taxonomy.New(fixture.db.GORM(), taxonomy.Dependencies{Clock: fixture.clock, Authorizer: policy})
	if err != nil {
		t.Fatal(err)
	}
	users, err := user.NewRepository(fixture.db.GORM())
	if err != nil {
		t.Fatal(err)
	}
	client := blogContentClient(t, blogcontent.Dependencies{Articles: articles, Taxonomy: taxonomies, Users: users})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reader, err := users.Resolve(ctx, "https://iam.example.test", "90000000-0000-4000-8000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	// 用业务命令准备数据，读回必须走真实 RPC。Agent 没有写入或回放权限。
	readBack := func(id int64) *blogv1.Article {
		t.Helper()
		resp, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: operationUser, ArticleId: id, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR})
		if err != nil || resp.GetArticle().GetId() != id {
			t.Fatalf("read back %d: %v %v", id, resp, err)
		}
		return resp.Article
	}
	seed := func(key, title, body string, state article.ArticleCreationStatus) *blogv1.Article {
		t.Helper()
		input := operationCreate(fixture, title)
		input.Content, input.Status = body, state
		out, err := operations.Create(ctx, key, input)
		if err != nil {
			t.Fatal(err)
		}
		return readBack(out.ID)
	}
	key := "50000000-0000-4000-8000-000000000001"
	created, err := client.CreateArticle(ctx, &blogv1.CreateArticleRequest{UserId: operationUser, OperationId: key, Status: blogv1.ArticleStatus_ARTICLE_STATUS_DRAFT, ArticleTypeId: fixture.typeID, Title: "grpc-article", Slug: "grpc-article", Digest: "digest", Content: "body", TagIds: []int64{fixture.tagID}})
	if status.Code(err) != codes.PermissionDenied || created != nil {
		t.Fatalf("internal creation=%v err=%v", created, err)
	}
	// 同键的下一次命令可能命中回放，必须先独立检查拒绝后的库内状态。
	assertNoOperation := func(id string) {
		t.Helper()
		var count int64
		if err := fixture.db.GORM().WithContext(ctx).Table("article_operations").Where("operation_id = ?", id).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("被拒绝的操作留下了账本记录：count=%d err=%v", count, err)
		}
	}
	assertNoOperation(key)
	var count int64
	if err := fixture.db.GORM().WithContext(ctx).Table("articles").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("创建被拒后文章表应为空：count=%d err=%v", count, err)
	}
	first := seed(key, "grpc-article", "body", article.ArticleCreationStatusDraft)
	if len(first.Tags) != 1 || first.Tags[0].Id != fixture.tagID || first.Tags[0].Name != "application-test-tag" {
		t.Fatalf("tag projection=%+v", first.Tags)
	}
	patched, err := operations.Patch(ctx, "50000000-0000-4000-8000-000000000002", article.Patch{ID: first.Id, Version: first.Version, Title: new("grpc-patched")})
	if err != nil || len(readBack(patched.ID).Tags) != 1 {
		t.Fatalf("absent tags=%+v err=%v", patched, err)
	}
	empty := []int64{}
	cleared, err := operations.Patch(ctx, "50000000-0000-4000-8000-000000000003", article.Patch{ID: first.Id, Version: patched.Version, TagIDs: &empty})
	if err != nil || len(readBack(cleared.ID).Tags) != 0 {
		t.Fatalf("empty tags=%+v err=%v", cleared, err)
	}
	published, err := operations.Publish(ctx, "50000000-0000-4000-8000-000000000004", article.Publish{ID: first.Id, Version: cleared.Version})
	if err != nil || readBack(published.ID).Status != blogv1.ArticleStatus_ARTICLE_STATUS_PUBLISHED {
		t.Fatalf("publish=%+v err=%v", published, err)
	}
	replay, err := client.UpdateArticle(ctx, &blogv1.UpdateArticleRequest{UserId: operationUser, OperationId: key, ArticleId: -1, ExpectedVersion: 0, Title: new("")})
	if status.Code(err) != codes.PermissionDenied || replay != nil {
		t.Fatalf("advanced replay=%+v err=%v", replay, err)
	}
	deniedReplay, err := client.CreateArticle(ctx, &blogv1.CreateArticleRequest{UserId: reader.String(), OperationId: key})
	if status.Code(err) != codes.PermissionDenied || deniedReplay != nil {
		t.Fatalf("current-reader replay=%+v err=%v", deniedReplay, err)
	}
	archived, err := operations.Archive(ctx, "50000000-0000-4000-8000-000000000005", article.Archive{ID: first.Id, Version: published.Version})
	if err != nil || readBack(archived.ID).Status != blogv1.ArticleStatus_ARTICLE_STATUS_ARCHIVED {
		t.Fatalf("archive=%+v err=%v", archived, err)
	}
	got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: operationUser, ArticleId: first.Id, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR})
	if err != nil || got.GetArticle().GetTitle() != "grpc-patched" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	found, err := client.SearchArticles(ctx, &blogv1.SearchArticlesRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, Page: 1, PageSize: 1, Query: "grpc", Status: blogv1.ArticleStatus_ARTICLE_STATUS_ARCHIVED, ArticleTypeId: fixture.typeID, Sort: "title"})
	if err != nil || found.GetTotalItems() != 1 || len(found.GetArticles()) != 1 || found.GetTotalPages() != 1 {
		t.Fatalf("search=%+v err=%v", found, err)
	}
	drafts, err := client.SearchArticles(ctx, &blogv1.SearchArticlesRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, Status: blogv1.ArticleStatus_ARTICLE_STATUS_DRAFT})
	if err != nil || drafts.GetTotalItems() != 0 {
		t.Fatalf("status filter=%+v err=%v", drafts, err)
	}
	// Real public reads must exclude archived, draft and soft-deleted content,
	// including their bodies, even though the author can still read private rows.
	publicArticle := seed("50000000-0000-4000-8000-000000000010", "grpc-public", "public body", article.ArticleCreationStatusPublished)
	privateArticle := seed("50000000-0000-4000-8000-000000000011", "grpc-private", "private body", article.ArticleCreationStatusDraft)
	deletedArticle := seed("50000000-0000-4000-8000-000000000012", "grpc-deleted", "deleted body", article.ArticleCreationStatusPublished)
	if err := fixture.db.GORM().Exec(`UPDATE articles SET is_deleted=true, deleted_at=CURRENT_TIMESTAMP WHERE id=?`, deletedArticle.Id).Error; err != nil {
		t.Fatal(err)
	}
	const anonymous = "anonymous:12345678-1234-4234-8234-123456789abc"
	policy.denied.Store(true)
	if got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, ArticleId: privateArticle.Id}); status.Code(err) != codes.PermissionDenied || got != nil {
		t.Fatalf("未授权的关联用户读取草稿：%v err=%v", got, err)
	}
	if found, err := client.SearchArticles(ctx, &blogv1.SearchArticlesRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, Status: blogv1.ArticleStatus_ARTICLE_STATUS_DRAFT}); status.Code(err) != codes.PermissionDenied || found != nil {
		t.Fatalf("未授权的关联用户检索草稿：%v err=%v", found, err)
	}
	for _, state := range []blogv1.ArticleStatus{blogv1.ArticleStatus_ARTICLE_STATUS_UNSPECIFIED, blogv1.ArticleStatus_ARTICLE_STATUS_PUBLISHED} {
		visible, err := client.SearchArticles(ctx, &blogv1.SearchArticlesRequest{UserId: anonymous, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_PUBLIC, Query: "grpc", Status: state, ArticleTypeId: fixture.typeID, TagId: fixture.tagID, Page: 1, PageSize: 1, Sort: "title"})
		if err != nil || visible.GetTotalItems() != 1 || visible.GetTotalPages() != 1 || len(visible.GetArticles()) != 1 || visible.Articles[0].Id != publicArticle.Id || visible.Articles[0].Content != "public body" {
			t.Fatalf("public search=%+v err=%v", visible, err)
		}
	}
	publicGet, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: anonymous, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_PUBLIC, ArticleId: publicArticle.Id})
	if err != nil || publicGet.GetArticle().GetContent() != "public body" || len(publicGet.GetArticle().GetTags()) != 1 {
		t.Fatalf("public get=%+v err=%v", publicGet, err)
	}
	for _, id := range []int64{first.Id, privateArticle.Id, deletedArticle.Id} {
		if got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: anonymous, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_PUBLIC, ArticleId: id}); status.Code(err) != codes.NotFound || got != nil {
			t.Fatalf("private/deleted public get id=%d result=%+v err=%v", id, got, err)
		}
	}
	policy.denied.Store(false)
	for _, id := range []int64{first.Id, privateArticle.Id} {
		if got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, ArticleId: id}); err != nil || got.GetArticle().GetId() != id {
			t.Fatalf("author private get id=%d result=%+v err=%v", id, got, err)
		}
	}
	if got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: operationUser, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR, ArticleId: deletedArticle.Id}); status.Code(err) != codes.NotFound || got != nil {
		t.Fatalf("author deleted get=%+v err=%v", got, err)
	}
	// Moving published content to archived must immediately remove it from public
	// reads; neither the RPC nor the public repository may return stale content.
	const archiveKey = "50000000-0000-4000-8000-000000000013"
	if _, err := client.ArchiveArticle(ctx, &blogv1.ArchiveArticleRequest{UserId: operationUser, OperationId: archiveKey, ArticleId: publicArticle.Id, ExpectedVersion: publicArticle.Version}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("internal archive=%v", err)
	}
	assertNoOperation(archiveKey)
	if current := readBack(publicArticle.Id); current.Version != publicArticle.Version || current.Status != blogv1.ArticleStatus_ARTICLE_STATUS_PUBLISHED {
		t.Fatalf("被拒绝的归档修改了公开文章：%v", current)
	}
	if _, err := operations.Archive(ctx, archiveKey, article.Archive{ID: publicArticle.Id, Version: publicArticle.Version}); err != nil {
		t.Fatal(err)
	}
	if got, err := client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: anonymous, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_PUBLIC, ArticleId: publicArticle.Id}); status.Code(err) != codes.NotFound || got != nil {
		t.Fatalf("newly archived public get=%+v err=%v", got, err)
	}
	if visible, err := client.SearchArticles(ctx, &blogv1.SearchArticlesRequest{UserId: anonymous, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_PUBLIC, Query: "grpc"}); err != nil || visible.GetTotalItems() != 0 || len(visible.GetArticles()) != 0 {
		t.Fatalf("newly archived public search=%+v err=%v", visible, err)
	}
	tags, err := client.ListTags(ctx, &blogv1.ListTagsRequest{UserId: operationUser, Query: "application-test-tag", Page: 1, PageSize: 1})
	if err != nil || tags.GetTotalItems() != 1 || tags.Tags[0].Id != fixture.tagID {
		t.Fatalf("tags=%+v err=%v", tags, err)
	}
	types, err := client.ListArticleTypes(ctx, &blogv1.ListArticleTypesRequest{UserId: operationUser, Query: "application-test-type", Page: 1, PageSize: 1})
	if err != nil || types.GetTotalItems() != 1 || types.ArticleTypes[0].Id != fixture.typeID {
		t.Fatalf("types=%+v err=%v", types, err)
	}
	_, err = client.CreateArticle(ctx, &blogv1.CreateArticleRequest{UserId: operationUser, OperationId: "not-a-uuid"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("invalid key=%v", err)
	}
	_, err = client.PublishArticle(ctx, &blogv1.PublishArticleRequest{UserId: operationUser, OperationId: "50000000-0000-4000-8000-000000000006", ArticleId: first.Id, ExpectedVersion: first.Version})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("internal publish=%v", err)
	}
	if _, err := operations.Publish(ctx, "50000000-0000-4000-8000-000000000006", article.Publish{ID: first.Id, Version: first.Version}); !errors.Is(err, article.ErrStaleVersion) {
		t.Fatalf("stale version=%v", err)
	}
	policy.denied.Store(true)
	_, err = client.ListTags(ctx, &blogv1.ListTagsRequest{UserId: operationUser})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("taxonomy permission=%v", err)
	}
	_, err = client.UpdateArticle(ctx, &blogv1.UpdateArticleRequest{UserId: operationUser, OperationId: key})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("replay permission=%v", err)
	}
	policy.denied.Store(false)
	_, err = client.UpdateArticle(ctx, &blogv1.UpdateArticleRequest{UserId: "22222222222222222222222222222222", OperationId: key})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unknown identity replay=%v", err)
	}
	_, err = client.GetArticle(ctx, &blogv1.GetArticleRequest{UserId: "22222222222222222222222222222222", ArticleId: first.Id, ContentScope: agentv1.ContentScope_CONTENT_SCOPE_AUTHOR})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unknown identity=%v", err)
	}
}
