//go:build integration

package application_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
)

func uploadAs(t *testing.T, service *image.Service, ctx context.Context) image.Result {
	t.Helper()
	out, err := service.Upload(ctx, image.Upload{Content: bytes.NewReader(applicationImageBytes(t))})
	if err != nil || out.Status != "pending" {
		t.Fatalf("upload = %+v, err=%v", out, err)
	}
	return out
}

func assertReferences(t *testing.T, fixture applicationFixture, id string, want ...int64) {
	t.Helper()
	var ids []int64
	err := fixture.db.GORM().Table("article_image_references").
		Where("image_id = ?", id).Order("article_id").Pluck("article_id", &ids).Error
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("image %s references = %v, want %v, err=%v", id, ids, want, err)
	}
}

// TestSharedImageSurvivesUntilLastReference 验证正式图跨用户共享，只有最后解绑才启动回收。
func TestSharedImageSurvivesUntilLastReference(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t)
	other := fixture.otherUser(t)
	owner := principal(operationUser, permissions.ArticleCreate)
	creator := principal(other, permissions.ArticleCreate)
	editor := principal(other, permissions.ArticleEdit)
	shared := uploadAs(t, s.images, owner)
	first := operationCreate(fixture, "original")
	first.Content = "![original](" + shared.URL + ")"
	original, err := s.workflow.Create(owner, first)
	if err != nil {
		t.Fatal(err)
	}
	committedAt := fixture.clock.Now()
	requireCode(t, s.images.Cancel(owner, image.Delete{ID: shared.ID}), "conflict")
	fixture.clock.now = shared.ExpiresAt.Add(time.Hour)
	second := operationCreate(fixture, "copy")
	second.Content = first.Content + "\n![again](" + shared.URL + ")"
	copyArticle, err := s.workflow.Create(creator, second)
	if err != nil || copyArticle.AuthorID != other.String() {
		t.Fatalf("shared image in new article = %+v, err=%v", copyArticle, err)
	}
	assertReferences(t, fixture, shared.ID, original.ID, copyArticle.ID)
	var stored struct {
		OwnerID     string
		CommittedAt time.Time
	}
	err = fixture.db.GORM().Table("article_images").Select("owner_id, committed_at").Where("id = ?", shared.ID).Take(&stored).Error
	if err != nil || stored.OwnerID != operationUser || !stored.CommittedAt.Equal(committedAt) {
		t.Fatalf("sharing changed first commit: %+v, err=%v", stored, err)
	}
	replacement := uploadAs(t, s.images, editor)
	edited, err := s.workflow.Patch(editor, article.Patch{
		ID: original.ID, Version: original.Version, Content: new("![replacement](" + replacement.URL + ")"),
	})
	if err != nil || edited.AuthorID != operationUser {
		t.Fatalf("replace on another author's article = %+v, err=%v", edited, err)
	}
	assertReferences(t, fixture, replacement.ID, original.ID)
	assertReferences(t, fixture, shared.ID, copyArticle.ID)
	assertImageStatus(t, fixture, shared.ID, "committed")
	media := image.Get{StorageKey: shared.StorageKey}
	if got, err := s.images.GetMedia(t.Context(), media); err != nil || got.Pending || got.ByteSize != shared.ByteSize {
		t.Fatalf("public shared image = %+v, err=%v", got, err)
	}

	plain, err := s.workflow.Patch(editor, article.Patch{ID: copyArticle.ID, Version: copyArticle.Version, Content: new("plain")})
	if err != nil {
		t.Fatal(err)
	}
	assertReferences(t, fixture, shared.ID)
	assertImageStatus(t, fixture, shared.ID, "orphaned")
	_, err = s.images.GetMedia(owner, media)
	requireCode(t, err, "not_found")
	restore := article.Patch{ID: plain.ID, Version: plain.Version, Content: &first.Content}
	_, err = s.workflow.Patch(editor, restore)
	requireCode(t, err, "validation")
	// 文章作者并非上传者。上传者可在宽限期内恢复到别人的文章。
	fixture.clock.now = fixture.clock.Now().Add(time.Hour)
	restored, err := s.workflow.Patch(principal(operationUser, permissions.ArticleEdit), restore)
	if err != nil || restored.AuthorID != other.String() {
		t.Fatalf("owner restore = %+v, err=%v", restored, err)
	}
	assertImageStatus(t, fixture, shared.ID, "committed")
	assertReferences(t, fixture, shared.ID, plain.ID)
	plain, err = s.workflow.Patch(editor, article.Patch{ID: restored.ID, Version: restored.Version, Content: new("removed")})
	if err != nil {
		t.Fatal(err)
	}
	assertReferences(t, fixture, shared.ID)
	assertImageStatus(t, fixture, shared.ID, "orphaned")
	policy := image.DefaultPolicy()
	blob := image.NewFilesystemBlob(fixture.store, policy)
	cleanup, err := image.NewDatabaseCleanup(fixture.db.GORM(), blob, fixture.clock, policy)
	if err != nil {
		t.Fatal(err)
	}
	expires := fixture.clock.Now().Add(policy.OrphanGrace())
	fixture.clock.now = expires.Add(-time.Second)
	if err := cleanup.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertImageStatus(t, fixture, shared.ID, "orphaned")
	if _, err := blob.Load(shared.StorageKey); err != nil {
		t.Fatal(err)
	}
	fixture.clock.now = expires
	restore.Version = plain.Version
	_, err = s.workflow.Patch(principal(operationUser, permissions.ArticleEdit), restore)
	requireCode(t, err, "validation")
	if err := cleanup.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := fixture.db.GORM().Table("article_images").Where("id = ?", shared.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("expired metadata count=%d, err=%v", count, err)
	}
	if _, err := blob.Load(shared.StorageKey); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expired blob error = %v", err)
	}
	if _, err := s.images.GetMedia(t.Context(), image.Get{StorageKey: replacement.StorageKey}); err != nil {
		t.Fatalf("cleanup removed a referenced image: %v", err)
	}
}

// TestPrivateImageRejectionRollsBackRevision 验证全权限也不能挪用临时图，失败时恢复整笔修改。
func TestPrivateImageRejectionRollsBackRevision(t *testing.T) {
	fixture := newApplicationFixture(t)
	s := fixture.authorized(t)
	owner := principal(operationUser, permissions.ArticleEdit)
	other := auth.WithPrincipal(t.Context(), auth.Principal{UserID: fixture.otherUser(t), AllPermissions: true})
	old, private := uploadAs(t, s.images, owner), uploadAs(t, s.images, owner)
	// 按图片 ID 升序加锁处理，让旧图解绑先于新图归属失败，确定性地验证回滚。
	if old.ID > private.ID {
		old, private = private, old
	}
	before := createApplicationArticle(t, fixture, "rollback-image", "![old]("+old.URL+")")
	media := image.Get{StorageKey: private.StorageKey}
	_, err := s.images.GetMedia(other, media)
	requireCode(t, err, "not_found")
	requireCode(t, s.images.Cancel(other, image.Delete{ID: private.ID}), "not_found")
	if got, err := s.images.GetMedia(owner, media); err != nil || !got.Pending {
		t.Fatalf("pending preview = %+v, err=%v", got, err)
	}
	patch := article.Patch{
		ID: before.ID, Version: before.Version, Title: new("different"),
		Content: new("![private](" + private.URL + ")"), TagIDs: &[]int64{},
	}
	assertRejected := func(state string) {
		t.Helper()
		out, err := s.workflow.Patch(other, patch)
		requireCode(t, err, "validation")
		if out.ID != 0 {
			t.Fatalf("rejected %s image exposed result %+v", state, out)
		}
		got, err := s.articles.GetManage(other, article.Get{ID: before.ID})
		if err != nil || got.Version != before.Version || got.Title != before.Title || got.Content != before.Content || !slices.Equal(got.TagIDs, before.TagIDs) {
			t.Fatalf("rejected %s image changed article = %+v, err=%v", state, got, err)
		}
		assertReferences(t, fixture, old.ID, before.ID)
		assertImageStatus(t, fixture, old.ID, "committed")
		assertReferences(t, fixture, private.ID)
		assertImageStatus(t, fixture, private.ID, state)
	}
	assertRejected("pending")
	if err := s.images.Cancel(owner, image.Delete{ID: private.ID}); err != nil {
		t.Fatal(err)
	}
	assertRejected("orphaned")
}
