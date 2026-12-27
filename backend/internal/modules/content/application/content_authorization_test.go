package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/application"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/authentication"
)

const operationUser = "abcdef0123456789abcdef0123456789"

func principal(id user.ID, grants ...string) context.Context {
	return auth.WithPrincipal(context.Background(), auth.Principal{UserID: id, Permissions: grants})
}

type authorizedContent struct {
	articles *article.Service
	taxonomy *taxonomy.Service
	images   *image.Service
	workflow *application.ArticleImages
}

func newAuthorizedContent(t *testing.T, db *gorm.DB, clock content.Clock, blob image.Blob) authorizedContent {
	t.Helper()
	policy := authentication.ContextAuthorizer{}
	author := authentication.ContextCurrentAuthor{}
	articles, err := article.New(db, article.Dependencies{Authorizer: policy, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	dictionary, err := taxonomy.New(db, taxonomy.Dependencies{Authorizer: policy, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	images, err := image.New(db, image.Dependencies{
		Authorizer: policy, CurrentAuthor: author, Clock: clock, Blob: blob, Policy: image.DefaultPolicy(),
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := application.NewArticleImages(application.Dependencies{
		DB: db, Clock: clock, Authorizer: policy, CurrentAuthor: author, Articles: articles, Images: images,
	})
	if err != nil {
		t.Fatal(err)
	}
	return authorizedContent{articles: articles, taxonomy: dictionary, images: images, workflow: workflow}
}

type authorizationClock struct{}

func (authorizationClock) Now() time.Time { return time.Unix(1, 0) }

// 只走预检和授权拒绝路径，均不得访问数据库或文件。
func beforePersistence(t *testing.T) authorizedContent {
	t.Helper()
	return newAuthorizedContent(t, &gorm.DB{}, authorizationClock{}, image.NewFilesystemBlob(nil, image.DefaultPolicy()))
}

func requireCode(t *testing.T, err error, want string) {
	t.Helper()
	var failure interface{ StableCode() string }
	if !errors.As(err, &failure) || failure.StableCode() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestCreatePublishedRequiresBothGrants 验证直接创建为公开文章的双权限和落库前复核。
func TestCreatePublishedRequiresBothGrants(t *testing.T) {
	s := beforePersistence(t)
	input := article.Create{
		Status: article.ArticleCreationStatusPublished, ArticleTypeID: 1,
		Title: "Public", Slug: "public", Digest: "digest", Content: "body",
	}
	both := principal(operationUser, permissions.ArticleCreate, permissions.ArticlePublish)
	prepared, err := s.workflow.PrepareCreate(both, input)
	if err != nil {
		t.Fatal(err)
	}
	author, err := content.NewAuthorID(operationUser)
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{permissions.ArticleCreate, permissions.ArticlePublish} {
		t.Run(grant, func(t *testing.T) {
			ctx := principal(operationUser, grant)
			_, err := s.articles.Create(ctx, input, author)
			requireCode(t, err, "permission_denied")
			_, err = s.workflow.PrepareCreate(ctx, input)
			requireCode(t, err, "permission_denied")
			_, err = s.workflow.CreateInTx(ctx, &gorm.DB{}, prepared)
			requireCode(t, err, "permission_denied")
		})
	}
}

// TestArticleServicesRejectUnrelatedGrants 验证服务和预检不会把另一项文章权限当作授权。
func TestArticleServicesRejectUnrelatedGrants(t *testing.T) {
	s := beforePersistence(t)
	reader := principal(operationUser, permissions.ArticleRead)
	editor := principal(operationUser, permissions.ArticleEdit)
	_, err := s.articles.GetManage(editor, article.Get{ID: 1})
	requireCode(t, err, "permission_denied")
	_, err = s.articles.ListManage(editor, article.List{Page: 1, PageSize: 10})
	requireCode(t, err, "permission_denied")
	_, err = s.articles.Revise(reader, article.Revise{
		ID: 1, Version: 1, ArticleTypeID: 1, Title: "Edit", Slug: "edit", Digest: "digest", Content: "body",
	})
	requireCode(t, err, "permission_denied")
	_, err = s.workflow.PreparePatch(reader, article.Patch{ID: 1, Version: 1, Title: new("Edit")})
	requireCode(t, err, "permission_denied")
	_, err = s.articles.Publish(editor, article.Publish{ID: 1, Version: 1})
	requireCode(t, err, "permission_denied")
	_, err = s.articles.Archive(principal(operationUser, permissions.ArticlePublish), article.Archive{ID: 1, Version: 1})
	requireCode(t, err, "permission_denied")
	err = s.articles.Delete(principal(operationUser, permissions.ArticleArchive), article.Delete{ID: 1, Version: 1})
	requireCode(t, err, "permission_denied")
	_, err = s.images.Upload(reader, image.Upload{})
	requireCode(t, err, "permission_denied")
	requireCode(t, s.images.Cancel(reader, image.Delete{ID: "11111111111111111111111111111111"}), "permission_denied")
}

// TestTaxonomySelectionDoesNotGrantManagement 验证选用字典项与管理字典是不同能力。
func TestTaxonomySelectionDoesNotGrantManagement(t *testing.T) {
	s := beforePersistence(t).taxonomy
	types := taxonomy.ListArticleTypes{Page: 1, PageSize: 10, Sort: "title"}
	tags := taxonomy.ListTags{Page: 1, PageSize: 10, Sort: "title"}
	manager := principal(operationUser, permissions.TaxonomyManage)
	_, err := s.ListArticleTypeOptions(manager, types)
	requireCode(t, err, "permission_denied")
	_, err = s.ListTagOptions(manager, tags)
	requireCode(t, err, "permission_denied")

	writer := principal(operationUser, permissions.ArticleCreate, permissions.ArticleEdit, permissions.ArticleRead)
	_, err = s.ListManageArticleTypes(writer, types)
	requireCode(t, err, "permission_denied")
	_, err = s.ListManageTags(writer, tags)
	requireCode(t, err, "permission_denied")
	_, err = s.GetArticleType(writer, taxonomy.GetArticleType{ID: 1})
	requireCode(t, err, "permission_denied")
	_, err = s.GetTag(writer, taxonomy.GetTag{ID: 1})
	requireCode(t, err, "permission_denied")
	_, err = s.CreateArticleType(writer, taxonomy.CreateArticleType{Name: "News"})
	requireCode(t, err, "permission_denied")
	_, err = s.CreateTag(writer, taxonomy.CreateTag{Name: "Go"})
	requireCode(t, err, "permission_denied")
	_, err = s.PatchArticleType(writer, taxonomy.PatchArticleType{ID: 1, Version: 1, Name: new("Updated")})
	requireCode(t, err, "permission_denied")
	_, err = s.RenameTag(writer, taxonomy.RenameTag{ID: 1, Version: 1, Name: "Updated"})
	requireCode(t, err, "permission_denied")
	requireCode(t, s.DeleteArticleType(writer, taxonomy.DeleteArticleType{ID: 1, Version: 1}), "permission_denied")
	requireCode(t, s.DeleteTag(writer, taxonomy.DeleteTag{ID: 1, Version: 1}), "permission_denied")
}
