//go:build integration

package application_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"

	module "github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/application"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/operation"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
)

type applicationIndexNotifier func(context.Context, int64, uint64)

func (notify applicationIndexNotifier) ArticleCommitted(ctx context.Context, id int64, version uint64) {
	notify(ctx, id, version)
}

func TestArticleIndexPostgresOuterCommitOwnersAndIdempotentReplay(t *testing.T) {
	for _, owner := range []string{"images", "responses", "operations"} {
		t.Run(owner, func(t *testing.T) {
			fixture := newApplicationFixture(t)
			ctx := context.Background()
			articles, err := article.New(fixture.db.GORM(), article.Dependencies{Clock: fixture.clock, Authorizer: applicationAllowAll{}})
			if err != nil {
				t.Fatal(err)
			}
			var notifications []article.IndexNotification
			articles = articles.WithIndexNotifier(applicationIndexNotifier(func(ctx context.Context, id int64, version uint64) {
				source, err := articles.GetIndexSource(ctx, id)
				if err != nil || source.Version != version {
					t.Fatalf("not committed: source=%+v version=%d error=%v", source, version, err)
				}
				notifications = append(notifications, article.IndexNotification{ArticleID: id, Version: version})
			}))
			author, err := module.NewAuthorID(operationUser)
			if err != nil {
				t.Fatal(err)
			}
			images, err := application.NewArticleImages(application.Dependencies{DB: fixture.db.GORM(), Clock: fixture.clock, Authorizer: applicationAllowAll{}, CurrentAuthor: module.NewFixedCurrentAuthorProvider(author), Articles: articles, Images: fixture.images})
			if err != nil {
				t.Fatal(err)
			}
			categories, err := taxonomy.New(fixture.db.GORM(), taxonomy.Dependencies{Clock: fixture.clock, Authorizer: applicationAllowAll{}})
			if err != nil {
				t.Fatal(err)
			}
			responses, err := application.NewArticleResponses(fixture.db.GORM(), articles, categories, images)
			if err != nil {
				t.Fatal(err)
			}
			ledger, err := operation.New(fixture.db.GORM())
			if err != nil {
				t.Fatal(err)
			}
			operations, err := application.NewArticleOperations(application.OperationDependencies{DB: fixture.db.GORM(), Articles: articles, ArticleImages: images, Operations: ledger})
			if err != nil {
				t.Fatal(err)
			}
			create, patch, publish, archive := images.Create, images.Patch, images.Publish, images.Archive
			if owner == "responses" {
				create, patch, publish, archive = responses.Create, responses.Patch, responses.Publish, responses.Archive
			}
			if owner == "operations" {
				create = func(ctx context.Context, in article.Create) (article.Result, error) {
					return operations.Create(ctx, "10000000-0000-4000-8000-000000000001", in)
				}
				patch = func(ctx context.Context, in article.Patch) (article.Result, error) {
					return operations.Patch(ctx, "10000000-0000-4000-8000-000000000002", in)
				}
				publish = func(ctx context.Context, in article.Publish) (article.Result, error) {
					return operations.Publish(ctx, "10000000-0000-4000-8000-000000000003", in)
				}
				archive = func(ctx context.Context, in article.Archive) (article.Result, error) {
					return operations.Archive(ctx, "10000000-0000-4000-8000-000000000004", in)
				}
			}
			first, err := create(ctx, operationCreate(fixture, "index-owner"))
			if err != nil {
				t.Fatal(err)
			}
			second, err := patch(ctx, article.Patch{ID: first.ID, Version: first.Version, Title: new("patched")})
			if err != nil {
				t.Fatal(err)
			}
			third, err := publish(ctx, article.Publish{ID: first.ID, Version: second.Version})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := archive(ctx, article.Archive{ID: first.ID, Version: third.Version}); err != nil {
				t.Fatal(err)
			}
			if owner == "operations" {
				if _, err := create(ctx, article.Create{}); err != nil {
					t.Fatal(err)
				}
			}
			if len(notifications) != 4 {
				t.Fatalf("duplicate/missing nested notifications=%+v", notifications)
			}
			for i, notification := range notifications {
				if notification.ArticleID != first.ID || notification.Version != uint64(i+1) {
					t.Fatalf("notification %d=%+v", i, notification)
				}
			}
			// Fail the outer success ledger after the article has been written.
			// Its rollback must not leak a nested article notification.
			sentinel := errors.New("fail completion")
			callback := "test:fail_index_operation_completion"
			if err := fixture.db.GORM().Callback().Raw().Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
				if strings.Contains(tx.Statement.SQL.String(), "UPDATE article_operations SET article_id") {
					tx.AddError(sentinel)
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fixture.db.GORM().Callback().Raw().Remove(callback) })
			_, err = operations.Create(ctx, "10000000-0000-4000-8000-000000000005", operationCreate(fixture, "outer-rollback"))
			if err == nil || len(notifications) != 4 {
				t.Fatalf("outer rollback=%v notifications=%+v", err, notifications)
			}
			var count int64
			if err := fixture.db.GORM().Table("articles").Where("slug = ?", "outer-rollback").Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("outer rollback article count=%d error=%v", count, err)
			}
		})
	}
}
