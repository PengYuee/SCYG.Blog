package taxonomy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/persistence"
)

type typedNilClock struct{}

func (*typedNilClock) Now() time.Time { return time.Time{} }

func Test_NewService_rejectsTypedNilClock(t *testing.T) {
	var clock *typedNilClock
	_, err := NewService(&Repository{db: &gorm.DB{}}, Dependencies{Clock: clock})
	if err == nil || err.Error() != "taxonomy clock is nil" {
		t.Fatalf("error = %v, want typed-nil clock rejection", err)
	}
}

func Test_ArticleTypeModel_nullableModifiedTime_fallsBackToCreationTime(t *testing.T) {
	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	entity, err := entityFromArticleType(articleTypeModel{ID: 1, Name: "News", Version: 1, AuditFields: persistence.NewAuditFields(created, time.Time{}, time.Time{})})
	if err != nil {
		t.Fatalf("map article type: %v", err)
	}
	if !entity.Modified.Equal(created) {
		t.Fatalf("modified time = %v, want creation time %v", entity.Modified, created)
	}
}

func Test_TagModel_nullableModifiedTime_fallsBackToCreationTime(t *testing.T) {
	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	entity, err := entityFromTag(tagModel{ID: 1, Name: "Go", Version: 1, AuditFields: persistence.NewAuditFields(created, time.Time{}, time.Time{})})
	if err != nil {
		t.Fatalf("map tag: %v", err)
	}
	if !entity.Modified.Equal(created) {
		t.Fatalf("modified time = %v, want creation time %v", entity.Modified, created)
	}
}

func TestTagResultsPreserveOrderAndModificationTimes(t *testing.T) {
	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	updated := created.Add(time.Hour)
	rows := []tagProjectionRow{
		{ID: 2, Name: " Rust ", Version: 3, CreatedAt: created, UpdatedAt: &updated},
		{ID: 1, Name: "Go", Version: 1, CreatedAt: created},
	}
	items, err := tagResults(rows)
	if err != nil || len(items) != 2 {
		t.Fatalf("tags = %+v, err = %v", items, err)
	}
	if items[0].ID != 2 || items[0].Name != "Rust" || items[0].Version != 3 || !items[0].ModifiedAt.Equal(updated) ||
		items[1].ID != 1 || !items[1].ModifiedAt.Equal(created) {
		t.Fatalf("unexpected tags: %+v", items)
	}
	rows[1].Version = 0
	if partial, err := tagResults(rows); !errors.Is(err, ErrInvalidData) || partial != nil {
		t.Fatalf("invalid tag returned partial results: %+v, err = %v", partial, err)
	}
}

func TestArticleTypeProjectionKeepsImageAndLegacyTimestamp(t *testing.T) {
	created := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	image := "news.png"
	row := articleTypeProjectionRow{ID: 1, Name: " News ", Image: &image, Meun: 7, Version: 2, CreatedAt: created}
	item, err := articleTypeResultFromProjection(row)
	if err != nil {
		t.Fatal(err)
	}
	image = "changed.png"
	if item.Name != "News" || item.Image == nil || *item.Image != "news.png" || item.Meun != 7 || !item.ModifiedAt.Equal(created) {
		t.Fatalf("unexpected article type: %+v", item)
	}
}

func TestTaxonomyOrder_usesOpenAPISortValues(t *testing.T) {
	tests := map[string]string{
		"createdAt":  "created_at ASC, id ASC",
		"-createdAt": "created_at DESC, id DESC",
		"title":      "name ASC, id ASC",
		"-title":     "name DESC, id DESC",
		"updatedAt":  "COALESCE(updated_at, created_at) ASC, id ASC",
		"-updatedAt": "COALESCE(updated_at, created_at) DESC, id DESC",
	}
	for sortKey, want := range tests {
		t.Run(sortKey, func(t *testing.T) {
			got, err := taxonomyOrder(sortKey)
			if err != nil || got != want {
				t.Fatalf("taxonomyOrder(%q) = %q, %v; want %q", sortKey, got, err, want)
			}
		})
	}
	for _, sortKey := range []string{"created_at", "-created_at", "updated_at", "-updated_at"} {
		if _, err := taxonomyOrder(sortKey); err == nil {
			t.Fatalf("taxonomyOrder(%q) accepted a database-style sort key", sortKey)
		}
	}
}

func Test_CreateArticleType_authorizesBeforeDetailValidation(t *testing.T) {
	service := &Service{authorizer: content.DenyAll{}}
	_, err := service.CreateArticleType(context.Background(), CreateArticleType{Name: "News", Meun: -1})
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodePermissionDenied {
		t.Fatalf("error = %v, want permission_denied", err)
	}
}

func Test_TranslateDatabase_mapsConstraintCodes(t *testing.T) {
	for _, testCase := range []struct {
		name string
		code string
		want Code
	}{
		{name: "unique", code: "23505", want: CodeAlreadyExists},
		{name: "foreign key", code: "23503", want: CodeFailedPrecondition},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			err := translateDatabase(&pgconn.PgError{Code: testCase.code})
			var failure *Error
			if !errors.As(err, &failure) || failure.Code != testCase.want {
				t.Fatalf("error = %v, want %s", err, testCase.want)
			}
		})
	}
}
