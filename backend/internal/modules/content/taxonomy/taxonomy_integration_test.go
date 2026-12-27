//go:build integration

package taxonomy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
	qadatabase "github.com/PengYuee/SCYG.Blog/backend/internal/qa/database"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

type fixedClock struct{ now time.Time }

func (clock fixedClock) Now() time.Time { return clock.now }

type allowAll struct{}

func (allowAll) Authorize(context.Context, content.Action, content.Resource) error { return nil }

type postgresFixture struct {
	db      *database.Database
	service *Service
}

const taxonomyAuthor = "abcdef0123456789abcdef0123456789"

func openPostgresFixture(t *testing.T) postgresFixture {
	t.Helper()
	configPath := os.Getenv("QA_CONFIG")
	if configPath == "" {
		t.Fatal("QA_CONFIG is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	isolated, err := qadatabase.New(ctx, configPath, "content_taxonomy_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := isolated.Close(cleanupCtx); err != nil {
			t.Error(err)
		}
	})
	pool, err := sql.Open("pgx", isolated.DSN())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.New(pool, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = runner.Up(); err != nil {
		t.Fatal(err)
	}
	if err = runner.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := database.New(ctx, database.Options{DSN: isolated.DSN(), Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.GORM().Exec(`TRUNCATE article_image_references, article_images, article_tags, articles, tags, article_types RESTART IDENTITY CASCADE`).Error; err != nil {
			t.Error(err)
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.GORM().Exec(`TRUNCATE article_image_references, article_images, article_tags, articles, tags, article_types RESTART IDENTITY CASCADE`).Error; err != nil {
		t.Fatal(err)
	}
	clock := fixedClock{now: time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)}
	if err := db.GORM().Exec(`INSERT INTO users (id, iam_issuer, iam_user_id, created_at)
		VALUES (?, 'https://iam.example.test', '10000000-0000-4000-8000-000000000001', ?)`, taxonomyAuthor, clock.Now()).Error; err != nil {
		t.Fatal(err)
	}
	service, err := New(db.GORM(), Dependencies{Clock: clock, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	return postgresFixture{db: db, service: service}
}

func taxonomyFailure(t *testing.T, err error, want Code) {
	t.Helper()
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestEditorOptionsUseOneSnapshot 统计后由另一连接提交新标签，本页与下次请求各自保持一致。
func TestEditorOptionsUseOneSnapshot(t *testing.T) {
	fixture := openPostgresFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, err := fixture.service.CreateTag(ctx, CreateTag{Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	var added TagResult
	var insertErr error
	inserted := false
	err = fixture.db.GORM().Callback().Query().After("gorm:query").Register("test:insert_after_count", func(tx *gorm.DB) {
		if _, counting := tx.Statement.Dest.(*int64); !counting || inserted || tx.Error != nil {
			return
		}
		// 通过原服务取得新事务，而非复用 tx 的只读连接。
		inserted = true
		added, insertErr = fixture.service.CreateTag(ctx, CreateTag{Name: "Second"})
	})
	if err != nil {
		t.Fatal(err)
	}
	input := ListTags{Page: 1, PageSize: 10, Sort: "title"}
	current, err := fixture.service.ListTagOptions(ctx, input)
	if !inserted || insertErr != nil {
		t.Fatalf("未在计数与取页之间提交新标签：%v", insertErr)
	}
	if err != nil || current.TotalItems != 1 || len(current.Items) != 1 || current.Items[0].ID != first.ID {
		t.Fatalf("当前页不应混入稍后提交的标签：%+v，%v", current, err)
	}
	next, err := fixture.service.ListTagOptions(ctx, input)
	if err != nil || next.TotalItems != 2 || len(next.Items) != 2 || next.Items[0].ID != first.ID || next.Items[1].ID != added.ID {
		t.Fatalf("新请求应看到两个标签：%+v，%v", next, err)
	}
}

// TestPublicTaxonomyUsesOneSnapshot 发布草稿首次公开分类或标签时，只有下一次请求能看到新项。
func TestPublicTaxonomyUsesOneSnapshot(t *testing.T) {
	fixture := openPostgresFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := fixture.db.GORM().WithContext(ctx)
	if err := db.Exec(`INSERT INTO article_types (id, name) VALUES (1, 'News'), (2, 'Guides')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO tags (id, name) VALUES (1, 'Go'), (2, 'Rust')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO articles (id, author_id, article_type_id, title, slug, digest, content, status) VALUES
		(1, ?, 1, 'First', 'first', 'digest', 'content', 2),
		(2, ?, 2, 'Second', 'second', 'digest', 'content', 1),
		(3, ?, 2, 'Third', 'third', 'digest', 'content', 1)`, taxonomyAuthor, taxonomyAuthor, taxonomyAuthor).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO article_tags (article_id, tag_id) VALUES (1, 1), (3, 2)`).Error; err != nil {
		t.Fatal(err)
	}

	// 计数完成后用独立连接提交发布，再让原查询取页。
	var publishID int64
	err := db.Callback().Query().After("gorm:query").Register("test:publish_after_count", func(tx *gorm.DB) {
		if _, counting := tx.Statement.Dest.(*int64); !counting || publishID == 0 || tx.Error != nil {
			return
		}
		result := db.Exec(`UPDATE articles SET status = 2, version = 2, updated_at = now()
			WHERE id = ? AND status = 1 AND version = 1 AND is_deleted = false`, publishID)
		if result.Error != nil || result.RowsAffected != 1 {
			t.Fatalf("发布文章 %d：影响 %d 行，%v", publishID, result.RowsAffected, result.Error)
		}
		publishID = 0
	})
	if err != nil {
		t.Fatal(err)
	}

	publishID = 2
	typeQuery := ListPublicArticleTypes{Page: 1, PageSize: 10}
	types, err := fixture.service.ListPublicArticleTypes(ctx, typeQuery)
	if err != nil || publishID != 0 || types.TotalItems != 1 || len(types.Items) != 1 || types.Items[0].ID != 1 {
		t.Fatalf("发布期间应只看到原分类：%+v，%v", types, err)
	}
	types, err = fixture.service.ListPublicArticleTypes(ctx, typeQuery)
	if err != nil || types.TotalItems != 2 || len(types.Items) != 2 || types.Items[0].ID != 1 || types.Items[1].ID != 2 {
		t.Fatalf("新请求应看到两个分类：%+v，%v", types, err)
	}

	publishID = 3
	tagQuery := ListPublicTags{Page: 1, PageSize: 10}
	tags, err := fixture.service.ListPublicTags(ctx, tagQuery)
	if err != nil || publishID != 0 || tags.TotalItems != 1 || len(tags.Items) != 1 || tags.Items[0].ID != 1 {
		t.Fatalf("发布期间应只看到原标签：%+v，%v", tags, err)
	}
	tags, err = fixture.service.ListPublicTags(ctx, tagQuery)
	if err != nil || tags.TotalItems != 2 || len(tags.Items) != 2 || tags.Items[0].ID != 1 || tags.Items[1].ID != 2 {
		t.Fatalf("新请求应看到两个标签：%+v，%v", tags, err)
	}
}

func Test_TaxonomyService_Postgres_preservesConstraintsAndDeletionRules(t *testing.T) {
	fixture := openPostgresFixture(t)
	ctx := context.Background()
	typeResult, err := fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "News", Meun: 7})
	if err != nil || typeResult.ID <= 0 || typeResult.Version != 1 {
		t.Fatalf("create article type = %#v, err=%v", typeResult, err)
	}
	_, err = fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "News"})
	taxonomyFailure(t, err, CodeAlreadyExists)

	tagResult, err := fixture.service.CreateTag(ctx, CreateTag{Name: "Go"})
	if err != nil || tagResult.ID <= 0 || tagResult.Version != 1 {
		t.Fatalf("create tag = %#v, err=%v", tagResult, err)
	}
	_, err = fixture.service.PatchArticleType(ctx, PatchArticleType{ID: typeResult.ID, Version: 2, Name: new("Other")})
	taxonomyFailure(t, err, CodeStaleVersion)

	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	if err := fixture.db.GORM().Exec(`INSERT INTO articles (id, author_id, article_type_id, title, slug, digest, content, status, version, created_at, is_deleted) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, false)`, 1, taxonomyAuthor, typeResult.ID, "Title", "title", "digest", "content", 1, 1, created).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.GORM().Exec(`INSERT INTO article_tags (article_id, tag_id) VALUES (?, ?)`, 1, tagResult.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.GORM().Exec(`INSERT INTO article_tags (article_id, tag_id) VALUES (?, ?)`, 1, 999999).Error; err == nil {
		t.Fatal("invalid tag reference was accepted")
	} else {
		taxonomyFailure(t, translateDatabase(err), CodeFailedPrecondition)
	}
	if err := fixture.service.DeleteTag(ctx, DeleteTag{ID: tagResult.ID, Version: 1}); err == nil {
		t.Fatal("active article reference was allowed to delete tag")
	} else {
		taxonomyFailure(t, err, CodeFailedPrecondition)
	}
	archiveType, err := fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "Archive"})
	if err != nil {
		t.Fatalf("create second article type: %v", err)
	}
	if page, err := fixture.service.ListManageArticleTypes(ctx, ListArticleTypes{Page: 1, PageSize: 1, Sort: "title"}); err != nil || page.TotalItems != 2 || page.TotalPages != 2 || len(page.Items) != 1 || page.Items[0].ID != archiveType.ID {
		t.Fatalf("list article types = %#v, err=%v", page, err)
	}
	if page, err := fixture.service.ListManageArticleTypes(ctx, ListArticleTypes{Page: 2, PageSize: 1, Sort: "title"}); err != nil || len(page.Items) != 1 || page.Items[0].ID != typeResult.ID {
		t.Fatalf("second article type page = %#v, err=%v", page, err)
	}
	rustTag, err := fixture.service.CreateTag(ctx, CreateTag{Name: "Rust"})
	if err != nil {
		t.Fatalf("create second tag: %v", err)
	}
	if page, err := fixture.service.ListManageTags(ctx, ListTags{Page: 1, PageSize: 1, Sort: "-title"}); err != nil || page.TotalItems != 2 || len(page.Items) != 1 || page.Items[0].ID != rustTag.ID {
		t.Fatalf("list tags = %#v, err=%v", page, err)
	}
	if err := fixture.service.DeleteArticleType(ctx, DeleteArticleType{ID: typeResult.ID, Version: 1}); err == nil {
		t.Fatal("active article reference was allowed to delete article type")
	} else {
		taxonomyFailure(t, err, CodeFailedPrecondition)
	}
	if err := fixture.db.GORM().Exec(`UPDATE articles SET is_deleted = true, deleted_at = ?, updated_at = ?, version = 2 WHERE id = 1`, created, created).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.DeleteArticleType(ctx, DeleteArticleType{ID: typeResult.ID, Version: 1}); err != nil {
		t.Fatalf("soft-deleted article reference blocked type deletion: %v", err)
	}
	if err := fixture.service.DeleteTag(ctx, DeleteTag{ID: tagResult.ID, Version: 1}); err != nil {
		t.Fatalf("soft-deleted article reference blocked tag deletion: %v", err)
	}
}

func Test_TaxonomyService_Postgres_publicQueriesCountOnlyPublishedArticles(t *testing.T) {
	fixture := openPostgresFixture(t)
	ctx := context.Background()

	news, err := fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "News"})
	if err != nil {
		t.Fatal(err)
	}
	guides, err := fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "Guides"})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := fixture.service.CreateArticleType(ctx, CreateArticleType{Name: "Hidden"})
	if err != nil {
		t.Fatal(err)
	}
	goTag, err := fixture.service.CreateTag(ctx, CreateTag{Name: "Go"})
	if err != nil {
		t.Fatal(err)
	}
	draftTag, err := fixture.service.CreateTag(ctx, CreateTag{Name: "Draft"})
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	articles := []struct {
		id, articleTypeID int64
		status            int
		deleted           bool
	}{
		{id: 101, articleTypeID: news.ID, status: 2},
		{id: 102, articleTypeID: news.ID, status: 2},
		{id: 103, articleTypeID: guides.ID, status: 2},
		{id: 104, articleTypeID: hidden.ID, status: 1},
		{id: 105, articleTypeID: hidden.ID, status: 2, deleted: true},
		{id: 106, articleTypeID: news.ID, status: 3},
	}
	for _, value := range articles {
		var deletedAt *time.Time
		if value.deleted {
			deletedAt = &created
		}
		if err := fixture.db.GORM().Exec(`INSERT INTO articles (id, author_id, article_type_id, title, slug, digest, content, status, version, created_at, deleted_at, is_deleted) VALUES (?, ?, ?, ?, ?, 'digest', 'content', ?, 1, ?, ?, ?)`, value.id, taxonomyAuthor, value.articleTypeID, fmt.Sprintf("Title %d", value.id), fmt.Sprintf("title-%d", value.id), value.status, created, deletedAt, value.deleted).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range [][2]int64{{101, goTag.ID}, {102, goTag.ID}, {103, goTag.ID}, {104, draftTag.ID}, {105, draftTag.ID}, {106, goTag.ID}} {
		if err := fixture.db.GORM().Exec(`INSERT INTO article_tags (article_id, tag_id) VALUES (?, ?)`, relation[0], relation[1]).Error; err != nil {
			t.Fatal(err)
		}
	}

	types, err := fixture.service.ListPublicArticleTypes(ctx, ListPublicArticleTypes{Page: 1, PageSize: 10})
	if err != nil || types.TotalItems != 2 || len(types.Items) != 2 || types.Items[0].ID != news.ID || types.Items[0].ArticleCount != 2 || types.Items[1].ID != guides.ID || types.Items[1].ArticleCount != 1 {
		t.Fatalf("public article types=%#v err=%v", types, err)
	}
	tags, err := fixture.service.ListPublicTags(ctx, ListPublicTags{Page: 1, PageSize: 10})
	if err != nil || tags.TotalItems != 1 || len(tags.Items) != 1 || tags.Items[0].ID != goTag.ID || tags.Items[0].ArticleCount != 3 {
		t.Fatalf("public tags=%#v err=%v", tags, err)
	}
	detail, err := fixture.service.GetPublicArticleType(ctx, GetPublicArticleType{ID: news.ID})
	if err != nil || detail.ArticleCount != 2 {
		t.Fatalf("public article type detail=%#v err=%v", detail, err)
	}
	tagDetail, err := fixture.service.GetPublicTag(ctx, GetPublicTag{ID: goTag.ID})
	if err != nil || tagDetail.ID != goTag.ID || tagDetail.ArticleCount != 3 {
		t.Fatalf("public tag detail=%#v err=%v", tagDetail, err)
	}
	if _, err := fixture.service.GetPublicArticleType(ctx, GetPublicArticleType{ID: hidden.ID}); err == nil {
		t.Fatal("article type without published articles was publicly visible")
	} else {
		taxonomyFailure(t, err, CodeNotFound)
	}
	if _, err := fixture.service.GetPublicTag(ctx, GetPublicTag{ID: draftTag.ID}); err == nil {
		t.Fatal("tag without published articles was publicly visible")
	} else {
		taxonomyFailure(t, err, CodeNotFound)
	}
}
