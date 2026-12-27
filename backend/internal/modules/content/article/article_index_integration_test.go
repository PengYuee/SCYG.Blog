//go:build integration

package article

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"gorm.io/gorm"
)

type indexTestNotifier func(context.Context, int64, uint64)

func (notify indexTestNotifier) ArticleCommitted(ctx context.Context, id int64, version uint64) {
	notify(ctx, id, version)
}

func TestArticleIndexPostgresConfirmMonotonicPreservesBusinessFields(t *testing.T) {
	fixture := openArticleIntegrationFixture(t)
	ctx := context.Background()
	created, err := fixture.service.Create(ctx, Create{Status: ArticleCreationStatusDraft, ArticleTypeID: fixture.typeID, Title: "Index", Slug: "index", Digest: "digest", Content: "body", TagIDs: []int64{fixture.tagID}}, fixture.author)
	if err != nil {
		t.Fatal(err)
	}
	source, err := fixture.service.GetIndexSource(ctx, created.ID)
	if err != nil || source.IndexedVersion != 0 || source.Content != "body" || !reflect.DeepEqual(source.TagIDs, []int64{fixture.tagID}) {
		t.Fatalf("source=%+v error=%v", source, err)
	}
	published, err := fixture.service.Publish(ctx, Publish{ID: created.ID, Version: created.Version})
	if err != nil {
		t.Fatal(err)
	}
	before, err := fixture.service.GetManage(ctx, Get{ID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, confirmation := range []uint64{2, 1, 2} {
		out, err := fixture.service.ConfirmIndexed(ctx, created.ID, confirmation)
		if err != nil || out.IndexedVersion != 2 || out.Version != published.Version {
			t.Fatalf("confirm %d=%+v error=%v", confirmation, out, err)
		}
	}
	if _, err := fixture.service.ConfirmIndexed(ctx, created.ID, 3); !isArticleCode(err, CodeFailedPrecondition) {
		t.Fatalf("future confirmation=%v", err)
	}
	if _, err := fixture.service.ConfirmIndexed(ctx, created.ID, math.MaxUint64); !isArticleCode(err, CodeFailedPrecondition) {
		t.Fatalf("overflowing future confirmation=%v", err)
	}
	after, err := fixture.service.GetManage(ctx, Get{ID: created.ID})
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("confirmation edited business data: before=%+v after=%+v error=%v", before, after, err)
	}
	if err := fixture.service.Delete(ctx, Delete{ID: created.ID, Version: published.Version}); err != nil {
		t.Fatal(err)
	}
	deleted, err := fixture.service.GetIndexSource(ctx, created.ID)
	if err != nil || !deleted.IsDeleted || deleted.Version != 3 || deleted.IndexedVersion != 2 || deleted.Content != "" {
		t.Fatalf("deleted source=%+v error=%v", deleted, err)
	}
	if _, err := fixture.service.ConfirmIndexed(ctx, created.ID, 3); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func() error{
		func() error { _, err := fixture.service.GetIndexSource(ctx, created.ID+1000); return err },
		func() error { _, err := fixture.service.ConfirmIndexed(ctx, created.ID+1000, 1); return err },
		func() error {
			_, err := fixture.service.ConfirmIndexed(ctx, created.ID+1000, math.MaxUint64)
			return err
		},
	} {
		if err := read(); !isArticleCode(err, CodeNotFound) {
			t.Fatalf("missing article=%v", err)
		}
	}
}

func TestArticleIndexPostgresKeysetIncludesDeletedAndFixedUpperID(t *testing.T) {
	fixture := openArticleIntegrationFixture(t)
	ctx := context.Background()
	create := func(title string) Result {
		t.Helper()
		out, err := fixture.service.Create(ctx, Create{Status: ArticleCreationStatusDraft, ArticleTypeID: fixture.typeID, Title: title, Slug: title, Digest: "digest", Content: "body"}, fixture.author)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first, second := create("first"), create("second")
	if err := fixture.service.Delete(ctx, Delete{ID: second.ID, Version: second.Version}); err != nil {
		t.Fatal(err)
	}
	upper, err := fixture.service.IndexUpperID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	create("outside-scan")
	page, err := fixture.service.IndexPendingPage(ctx, 0, upper, 1)
	if err != nil || len(page) != 1 || page[0].ArticleID != first.ID {
		t.Fatalf("first page=%+v error=%v", page, err)
	}
	page, err = fixture.service.IndexPendingPage(ctx, first.ID, upper, 1)
	if err != nil || len(page) != 1 || page[0].ArticleID != second.ID || page[0].Version != 2 {
		t.Fatalf("deleted page=%+v error=%v", page, err)
	}
	if _, err := fixture.service.ConfirmIndexed(ctx, second.ID, 2); err != nil {
		t.Fatal(err)
	}
	page, err = fixture.service.IndexPendingPage(ctx, first.ID, upper, 1)
	if err != nil || len(page) != 0 {
		t.Fatalf("completed/beyond-upper page=%+v error=%v", page, err)
	}
}

func TestArticleIndexPostgresStandaloneNotifiesOnlyCommittedVersions(t *testing.T) {
	fixture := openArticleIntegrationFixture(t)
	ctx := context.Background()
	var notifications []IndexNotification
	service := fixture.service.WithIndexNotifier(indexTestNotifier(func(ctx context.Context, id int64, version uint64) {
		// Reading via the original pool proves publication happens after COMMIT,
		// rather than while the write is still invisible in a transaction.
		source, err := fixture.service.GetIndexSource(ctx, id)
		if err != nil || source.Version != version {
			t.Fatalf("notification before commit: source=%+v version=%d error=%v", source, version, err)
		}
		notifications = append(notifications, IndexNotification{ArticleID: id, Version: version})
	}))
	input := Create{Status: ArticleCreationStatusDraft, ArticleTypeID: fixture.typeID, Title: "notify", Slug: "notify", Digest: "digest", Content: "body"}
	first, err := service.Create(ctx, input, fixture.author)
	if err != nil {
		t.Fatal(err)
	}
	revised, err := service.Revise(ctx, Revise{ID: first.ID, Version: 1, ArticleTypeID: fixture.typeID, Title: "revised", Slug: "notify", Digest: "digest", Content: "new body"})
	if err != nil {
		t.Fatal(err)
	}
	published, err := service.Publish(ctx, Publish{ID: first.ID, Version: revised.Version})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := service.Archive(ctx, Archive{ID: first.ID, Version: published.Version})
	if err != nil {
		t.Fatal(err)
	}
	deletable, err := service.Create(ctx, Create{Status: ArticleCreationStatusDraft, ArticleTypeID: fixture.typeID, Title: "deletion", Slug: "deletion", Digest: "digest", Content: "body"}, fixture.author)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, Delete{ID: deletable.ID, Version: deletable.Version}); err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, Delete{ID: deletable.ID, Version: deletable.Version}); err == nil {
		t.Fatal("stale deletion succeeded")
	}
	rollback := errors.New("rollback")
	err = fixture.db.GORM().Transaction(func(tx *gorm.DB) error {
		input.Slug = "rolled-back"
		if _, err := service.CreateInTx(ctx, tx, input, fixture.author); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) || len(notifications) != 6 {
		t.Fatalf("rollback=%v notifications=%+v", err, notifications)
	}
	for i, notification := range notifications[:4] {
		if notification.ArticleID != first.ID || notification.Version != uint64(i+1) {
			t.Fatalf("notification %d=%+v", i, notification)
		}
	}
	for i, notification := range notifications[4:] {
		if notification.ArticleID != deletable.ID || notification.Version != uint64(i+1) {
			t.Fatalf("deletion notification %d=%+v", i, notification)
		}
	}
	if _, err := service.ConfirmIndexed(ctx, first.ID, archived.Version); err != nil || len(notifications) != 6 {
		t.Fatalf("confirmation notified: error=%v notifications=%+v", err, notifications)
	}
}
