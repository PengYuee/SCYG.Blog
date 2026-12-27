//go:build integration

package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/application"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/authentication"
)

// TestArticleCreatorSurvivesOtherEditors 验证无图文章的署名来自创建者，不随操作者变化。
func TestArticleCreatorSurvivesOtherEditors(t *testing.T) {
	fixture := newApplicationFixture(t)
	db := fixture.db.GORM()
	articles, err := article.New(db, article.Dependencies{Clock: fixture.clock, Authorizer: applicationAllowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := application.NewArticleImages(application.Dependencies{
		DB: db, Clock: fixture.clock, Authorizer: applicationAllowAll{},
		CurrentAuthor: authentication.ContextCurrentAuthor{}, Articles: articles, Images: fixture.images,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := operationCreate(fixture, "without-images")
	ctx := context.Background()
	if result, err := workflow.Create(ctx, input); !errors.Is(err, content.ErrPermissionDenied) || result.ID != 0 {
		t.Fatalf("missing author: result=%+v err=%v", result, err)
	}
	users, err := user.NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	const subject = "90000000-0000-4000-8000-000000000002"
	creator, err := users.Resolve(ctx, "https://iam.example.test", subject)
	if err != nil {
		t.Fatal(err)
	}
	created, err := workflow.Create(identityauth.WithPrincipal(ctx, identityauth.Principal{UserID: creator, Subject: subject}), input)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := article.NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	id, err := article.NewArticleID(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkCreator := func(stage string) {
		t.Helper()
		stored, err := repo.Find(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := stored.AuthorID().String(); got != creator.String() {
			t.Fatalf("%s author=%q want %q", stage, got, creator)
		}
	}
	checkCreator("create")
	editor := identityauth.WithPrincipal(ctx, identityauth.Principal{UserID: operationUser})
	edited, err := workflow.Patch(editor, article.Patch{ID: created.ID, Version: created.Version, Title: new("edited")})
	if err != nil {
		t.Fatal(err)
	}
	checkCreator("patch")
	published, err := articles.Publish(editor, article.Publish{ID: edited.ID, Version: edited.Version})
	if err != nil {
		t.Fatal(err)
	}
	checkCreator("publish")
	if _, err := articles.Archive(editor, article.Archive{ID: published.ID, Version: published.Version}); err != nil {
		t.Fatal(err)
	}
	checkCreator("archive")
}
