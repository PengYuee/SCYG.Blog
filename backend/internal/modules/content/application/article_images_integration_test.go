//go:build integration

package application_test

import (
	"bytes"
	"context"
	stdsql "database/sql"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	module "github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/application"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	featureimage "github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/blobstorage"
	platformdatabase "github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
	qadatabase "github.com/PengYuee/SCYG.Blog/backend/internal/qa/database"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

type applicationAllowAll struct{}

func (applicationAllowAll) Authorize(context.Context, module.Action, module.Resource) error {
	return nil
}

type applicationClock struct{ now time.Time }

func (clock *applicationClock) Now() time.Time { return clock.now }

func applicationImageBytes(t *testing.T) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, 2, 2))
	source.Set(0, 0, color.White)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, source, nil); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

type applicationFixture struct {
	db       *platformdatabase.Database
	store    *blobstorage.Filesystem
	workflow *application.ArticleImages
	images   *featureimage.Service
	clock    *applicationClock
	typeID   int64
	tagID    int64
}

func newApplicationFixture(t *testing.T) applicationFixture {
	t.Helper()
	configPath := os.Getenv("QA_CONFIG")
	if configPath == "" {
		t.Fatal("QA_CONFIG is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	isolated, err := qadatabase.New(ctx, configPath, "article_images_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cleanupCancel()
		if err := isolated.Close(cleanupCtx); err != nil {
			t.Error(err)
		}
	})
	migrationDB, err := stdsql.Open("pgx", isolated.DSN())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.New(migrationDB, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Up(); err != nil {
		t.Fatal(err)
	}
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := platformdatabase.New(ctx, platformdatabase.Options{DSN: isolated.DSN(), Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	store, err := blobstorage.New(root)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = store.Close()
		_ = db.Close()
	})
	clock := &applicationClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	author, err := module.NewAuthorID(operationUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.GORM().Exec(`INSERT INTO users (id, iam_issuer, iam_user_id, created_at)
		VALUES (?, 'https://iam.example.test', '90000000-0000-4000-8000-000000000001', ?)`, author.String(), clock.Now()).Error; err != nil {
		t.Fatal(err)
	}
	authorizer := applicationAllowAll{}
	articleService, err := article.New(db.GORM(), article.Dependencies{Authorizer: authorizer, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	policy := featureimage.DefaultPolicy()
	imageService, err := featureimage.New(db.GORM(), featureimage.Dependencies{Authorizer: authorizer, CurrentAuthor: module.NewFixedCurrentAuthorProvider(author), Blob: featureimage.NewFilesystemBlob(store, policy), Clock: clock, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := application.NewArticleImages(application.Dependencies{DB: db.GORM(), Authorizer: authorizer, CurrentAuthor: module.NewFixedCurrentAuthorProvider(author), Clock: clock, Articles: articleService, Images: imageService})
	if err != nil {
		t.Fatal(err)
	}
	var typeID, tagID int64
	if err := db.GORM().Raw(`INSERT INTO article_types (name) VALUES (?) RETURNING id`, "application-test-type").Scan(&typeID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.GORM().Raw(`INSERT INTO tags (name) VALUES (?) RETURNING id`, "application-test-tag").Scan(&tagID).Error; err != nil {
		t.Fatal(err)
	}
	return applicationFixture{db: db, store: store, workflow: workflow, images: imageService, clock: clock, typeID: typeID, tagID: tagID}
}

func uploadApplicationImage(t *testing.T, fixture applicationFixture) featureimage.Result {
	t.Helper()
	result, err := fixture.images.Upload(context.Background(), featureimage.Upload{Content: bytes.NewReader(applicationImageBytes(t))})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func createApplicationArticle(t *testing.T, fixture applicationFixture, title, content string) article.Result {
	t.Helper()
	result, err := fixture.workflow.Create(context.Background(), article.Create{Status: article.ArticleCreationStatusDraft, ArticleTypeID: fixture.typeID, Title: title, Slug: title, Digest: "digest", Content: content, TagIDs: []int64{fixture.tagID}})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestArticleImagesTransactionsAndReferenceLifecycle(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t)
	first := uploadAs(t, s.images, principal(fixture.otherUser(t), permissions.ArticleCreate))
	input := operationCreate(fixture, "rolled-back")
	input.Content = "![image](" + first.URL + ")"
	rolledBack, err := s.workflow.Create(principal(operationUser, permissions.ArticleCreate), input)
	requireCode(t, err, "validation")
	assertImageStatus(t, fixture, first.ID, "pending")
	assertReferences(t, fixture, first.ID)
	if rolledBack.ID != 0 {
		t.Fatalf("rolled-back result exposed id %d", rolledBack.ID)
	}
	var articleCount int64
	if err := fixture.db.GORM().Table("articles").Where("title = ?", "rolled-back").Count(&articleCount).Error; err != nil {
		t.Fatal(err)
	}
	if articleCount != 0 {
		t.Fatalf("rolled-back article count=%d", articleCount)
	}

	second := uploadApplicationImage(t, fixture)
	third := uploadApplicationImage(t, fixture)
	firstArticle := createApplicationArticle(t, fixture, "first-article", "![image](/media/article-images/"+second.StorageKey+")")
	secondArticle := createApplicationArticle(t, fixture, "second-article", "![image](/media/article-images/"+second.StorageKey+")")
	patched, err := fixture.workflow.Patch(context.Background(), article.Patch{ID: firstArticle.ID, Version: firstArticle.Version, Content: new("![image](/media/article-images/" + third.StorageKey + ")")})
	if err != nil {
		t.Fatal(err)
	}
	if patched.Version != firstArticle.Version+1 {
		t.Fatalf("patched version=%d", patched.Version)
	}
	assertImageStatus(t, fixture, second.ID, "committed")
	assertImageStatus(t, fixture, third.ID, "committed")
	if _, err := fixture.workflow.Patch(context.Background(), article.Patch{ID: secondArticle.ID, Version: secondArticle.Version, Content: new("plain body")}); err != nil {
		t.Fatal(err)
	}
	assertImageStatus(t, fixture, second.ID, "orphaned")

	current, err := fixture.workflow.Patch(context.Background(), article.Patch{ID: secondArticle.ID, Version: secondArticle.Version + 1, Content: new("updated body")})
	if err != nil {
		t.Fatal(err)
	}
	staleContent := "![missing](/media/article-images/missing.jpg)"
	_, err = fixture.workflow.Patch(context.Background(), article.Patch{ID: current.ID, Version: secondArticle.Version + 1, Content: &staleContent})
	var appErr *application.Error
	if !errors.As(err, &appErr) || appErr.Code != "stale_version" {
		t.Fatalf("stale patch error=%v", err)
	}
}

func assertImageStatus(t *testing.T, fixture applicationFixture, id, want string) {
	t.Helper()
	var status string
	if err := fixture.db.GORM().Table("article_images").Where("id = ?", id).Pluck("status", &status).Error; err != nil {
		t.Fatal(err)
	}
	if status != want {
		t.Fatalf("image %s status=%q want %q", id, status, want)
	}
}

type unavailableImageReads struct {
	featureimage.Blob
	loads int
}

func (blob *unavailableImageReads) Load(string) ([]byte, error) {
	blob.loads++
	return nil, featureimage.ErrStorageUnavailable
}

// TestArticlePatchSkipsUnchangedImages 验证正文不变时跳过解析，保留原图时不读文件或重建引用。
func TestArticlePatchSkipsUnchangedImages(t *testing.T) {
	fixture := newApplicationFixture(t)
	uploaded := uploadApplicationImage(t, fixture)
	body := "![original](" + uploaded.URL + ")"
	current := createApplicationArticle(t, fixture, "retained", body)
	linkedAt := fixture.clock.Now()
	fixture.clock.now = linkedAt.Add(time.Hour)
	blob := &unavailableImageReads{Blob: featureimage.NewFilesystemBlob(fixture.store, featureimage.DefaultPolicy())}
	s := newAuthorizedContent(t, fixture.db.GORM(), fixture.clock, blob)
	editor := principal(fixture.otherUser(t), permissions.ArticleEdit)
	for _, patch := range []article.Patch{
		{Title: new("Title only")},
		{Digest: new("New digest"), Content: &body},
		{Content: new("![new caption](" + uploaded.URL + ")")},
	} {
		patch.ID, patch.Version = current.ID, current.Version
		if patch.Content == nil || *patch.Content == body {
			preview, err := s.articles.PreviewPatch(editor, patch)
			if err != nil || len(preview.PreviousKeys) != 0 || len(preview.Keys) != 0 {
				t.Fatalf("unchanged body returned image inputs: %+v err=%v", preview, err)
			}
		}
		next, err := s.workflow.Patch(editor, patch)
		if err != nil || next.Version != current.Version+1 || next.AuthorID != operationUser || blob.loads != 0 {
			t.Fatalf("retained image: article=%+v loads=%d err=%v", next, blob.loads, err)
		}
		current = next
	}
	var timestamps []time.Time
	err := fixture.db.GORM().Table("article_image_references").
		Where("article_id = ? AND image_id = ?", current.ID, uploaded.ID).Pluck("created_at", &timestamps).Error
	if err != nil || len(timestamps) != 1 || !timestamps[0].Equal(linkedAt) {
		t.Fatalf("retained reference creation time = %v, want %v, err=%v", timestamps, linkedAt, err)
	}
}
