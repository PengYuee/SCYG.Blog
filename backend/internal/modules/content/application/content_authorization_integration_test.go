//go:build integration

package application_test

import (
	"context"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/application"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
)

func (fixture applicationFixture) authorized(t *testing.T) authorizedContent {
	t.Helper()
	blob := image.NewFilesystemBlob(fixture.store, image.DefaultPolicy())
	return newAuthorizedContent(t, fixture.db.GORM(), fixture.clock, blob)
}

func (fixture applicationFixture) otherUser(t *testing.T) user.ID {
	t.Helper()
	users, err := user.NewRepository(fixture.db.GORM())
	if err != nil {
		t.Fatal(err)
	}
	id, err := users.Resolve(t.Context(), "https://iam.example.test", "90000000-0000-4000-8000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestArticleCommandsKeepGrantsIndependent 验证写入结果不附加读权，操作他人文章不改署名。
func TestArticleCommandsKeepGrantsIndependent(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t)
	db := fixture.db.GORM()
	commands, err := application.NewArticleCommands(db, s.articles, s.taxonomy, s.workflow)
	if err != nil {
		t.Fatal(err)
	}
	queries, err := application.NewArticleQueries(db, s.articles, s.taxonomy)
	if err != nil {
		t.Fatal(err)
	}
	other := fixture.otherUser(t)
	creator := principal(operationUser, permissions.ArticleCreate)
	reader := principal(other, permissions.ArticleRead)
	editor := principal(other, permissions.ArticleEdit)
	publisher := principal(other, permissions.ArticlePublish)
	draft, err := commands.Create(creator, operationCreate(fixture, "independent"))
	if err != nil || draft.AuthorID != operationUser || draft.Status != "draft" || draft.ArticleTypeName != "application-test-type" {
		t.Fatalf("create = %+v, err=%v", draft, err)
	}
	get := article.Get{ID: draft.ID}
	list := article.List{Page: 1, PageSize: 10, Status: "draft"}
	_, err = queries.GetManage(editor, get)
	requireCode(t, err, "permission_denied")
	_, err = queries.ListManage(creator, list)
	requireCode(t, err, "permission_denied")
	if got, err := queries.GetManage(reader, get); err != nil || got.AuthorID != operationUser || got.Content != draft.Content {
		t.Fatalf("management detail = %+v, err=%v", got, err)
	}
	page, err := queries.ListManage(reader, list)
	if err != nil || page.TotalItems != 1 || len(page.Items) != 1 || page.Items[0].ID != draft.ID || page.Items[0].AuthorID != operationUser {
		t.Fatalf("management list = %+v, err=%v", page, err)
	}
	publish := article.Publish{ID: draft.ID, Version: draft.Version}
	_, err = commands.Publish(editor, publish)
	requireCode(t, err, "permission_denied")
	published, err := commands.Publish(publisher, publish)
	if err != nil || published.AuthorID != operationUser || published.Status != "published" || published.Version != draft.Version+1 {
		t.Fatalf("publish = %+v, err=%v", published, err)
	}
	edit := article.Patch{ID: draft.ID, Version: published.Version, Content: new("updated public body")}
	_, err = commands.Patch(publisher, edit)
	requireCode(t, err, "permission_denied")
	edited, err := commands.Patch(editor, edit)
	if err != nil || edited.AuthorID != operationUser || edited.Status != "published" || edited.Version != published.Version+1 {
		t.Fatalf("edit = %+v, err=%v", edited, err)
	}
	if got, err := queries.Get(context.Background(), get); err != nil || got.Content != *edit.Content || got.AuthorID != operationUser {
		t.Fatalf("public detail = %+v, err=%v", got, err)
	}
	archive := article.Archive{ID: draft.ID, Version: edited.Version}
	_, err = commands.Archive(publisher, archive)
	requireCode(t, err, "permission_denied")
	archived, err := commands.Archive(principal(other, permissions.ArticleArchive), archive)
	if err != nil || archived.AuthorID != operationUser || archived.Status != "archived" || archived.Version != edited.Version+1 {
		t.Fatalf("archive = %+v, err=%v", archived, err)
	}
	_, err = commands.Patch(editor, article.Patch{ID: draft.ID, Version: archived.Version, Title: new("Forbidden")})
	requireCode(t, err, "failed_precondition")
	deleter := principal(other, permissions.ArticleDelete)
	requireCode(t, s.articles.Delete(deleter, article.Delete{ID: draft.ID, Version: archived.Version}), "failed_precondition")

	input := operationCreate(fixture, "immediate-publication")
	input.Status = article.ArticleCreationStatusPublished
	_, err = commands.Create(creator, input)
	requireCode(t, err, "permission_denied")
	direct, err := commands.Create(principal(operationUser, permissions.ArticleCreate, permissions.ArticlePublish), input)
	if err != nil || direct.Status != "published" || direct.AuthorID != operationUser {
		t.Fatalf("direct publication = %+v, err=%v", direct, err)
	}
	if err := s.articles.Delete(deleter, article.Delete{ID: direct.ID, Version: direct.Version}); err != nil {
		t.Fatal(err)
	}
	_, err = queries.GetManage(reader, article.Get{ID: direct.ID})
	requireCode(t, err, "not_found")
}

// TestUnpublishedTaxonomyOptions 验证未公开使用的字典项可供写作选用而不向访客公开。
func TestUnpublishedTaxonomyOptions(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t).taxonomy
	manager := principal(operationUser, permissions.TaxonomyManage)
	category, err := s.CreateArticleType(manager, taxonomy.CreateArticleType{Name: "Internal"})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := s.CreateTag(manager, taxonomy.CreateTag{Name: "Internal"})
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{permissions.ArticleCreate, permissions.ArticleEdit} {
		t.Run(grant, func(t *testing.T) {
			ctx := principal(operationUser, grant)
			types, err := s.ListArticleTypeOptions(ctx, taxonomy.ListArticleTypes{Page: 1, PageSize: 1, Name: "Internal", Sort: "title"})
			if err != nil || types.TotalItems != 1 || types.TotalPages != 1 || len(types.Items) != 1 || types.Items[0].ID != category.ID || types.Items[0].Name != category.Name {
				t.Fatalf("category options = %+v, err=%v", types, err)
			}
			tags, err := s.ListTagOptions(ctx, taxonomy.ListTags{Page: 1, PageSize: 1, Name: "Internal", Sort: "title"})
			if err != nil || tags.TotalItems != 1 || tags.TotalPages != 1 || len(tags.Items) != 1 || tags.Items[0].ID != tag.ID || tags.Items[0].Name != tag.Name {
				t.Fatalf("tag options = %+v, err=%v", tags, err)
			}
		})
	}
	_, err = s.GetPublicArticleType(t.Context(), taxonomy.GetPublicArticleType{ID: category.ID})
	requireCode(t, err, "not_found")
	_, err = s.GetPublicTag(t.Context(), taxonomy.GetPublicTag{ID: tag.ID})
	requireCode(t, err, "not_found")
}
