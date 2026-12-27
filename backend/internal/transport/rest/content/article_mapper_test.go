package content

import (
	"math"
	"strings"
	"testing"
	"time"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

func Test_ContentREST_response_mapping_rejects_invalid_article_identity(t *testing.T) {
	// Given
	item := validArticleResult()
	item.ID = 0

	// When
	_, err := mapArticle(item, user.Profile{Nickname: "博客用户"})

	// Then
	if err == nil {
		t.Fatal("mapArticle() error = nil")
	}
}

func Test_ContentREST_response_mapping_rejects_overflow_version(t *testing.T) {
	// Given
	item := validArticleResult()
	item.Version = math.MaxUint64

	// When
	_, err := mapArticle(item, user.Profile{Nickname: "博客用户"})

	// Then
	if err == nil {
		t.Fatal("mapArticle() error = nil")
	}
}

func Test_ContentREST_response_mapping_preserves_article_counters(t *testing.T) {
	// Given
	item := validArticleResult()
	item.Support, item.Comment, item.Visited = 7, 8, 9

	// When
	dto, err := mapArticle(item, user.Profile{Nickname: "博客用户"})
	// Then
	if err != nil {
		t.Fatalf("mapArticle() error = %v", err)
	}
	if dto.Support != 7 || dto.Comment != 8 || dto.Visited != 9 {
		t.Fatalf("counters = %d/%d/%d", dto.Support, dto.Comment, dto.Visited)
	}
}

func Test_ContentREST_response_mapping_accepts_max_contract_identity_and_version(t *testing.T) {
	// Given
	item := validArticleResult()
	item.ID, item.ArticleTypeID, item.TagIDs, item.Version = math.MaxInt64, math.MaxInt64, []int64{math.MaxInt64}, math.MaxInt64

	// When
	dto, err := mapArticle(item, user.Profile{Nickname: "博客用户"})
	etag, tagErr := entityTag(item.Version)

	// Then
	if err != nil || tagErr != nil {
		t.Fatalf("mapping errors = %v / %v", err, tagErr)
	}
	if dto.ID != math.MaxInt64 || dto.Version != math.MaxInt64 || etag != `"9223372036854775807"` {
		t.Fatalf("dto/etag = %#v / %q", dto, etag)
	}
}

func Test_ContentREST_response_mapping_rejects_invalid_article_text(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*article.Result)
	}{
		{"empty title", func(item *article.Result) { item.Title = "" }},
		{"whitespace title", func(item *article.Result) { item.Title = " \t" }},
		{"long title", func(item *article.Result) { item.Title = strings.Repeat("a", 121) }},
		{"control title", func(item *article.Result) { item.Title = "bad\x00title" }},
		{"invalid utf8 title", func(item *article.Result) { item.Title = string([]byte{0xff}) }},
		{"illegal slug", func(item *article.Result) { item.Slug = "Bad Slug" }},
		{"empty digest", func(item *article.Result) { item.Digest = "" }},
		{"empty content", func(item *article.Result) { item.Content = "" }},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			item := validArticleResult()
			testCase.mutate(&item)
			if _, err := mapArticle(item, user.Profile{Nickname: "博客用户"}); err == nil {
				t.Fatalf("mapArticle(%s) error = nil", testCase.name)
			}
		})
	}
}

func Test_ContentREST_response_mapping_rejects_noncanonical_slug(t *testing.T) {
	tests := []string{"UPPER", " Mixed ", " leading", "trailing ", "Go-Lang", "ＦＯＯ"}
	for _, slug := range tests {
		t.Run(slug, func(t *testing.T) {
			// Given
			item := validArticleResult()
			item.Slug = slug

			// When
			_, err := mapArticle(item, user.Profile{Nickname: "博客用户"})

			// Then
			if err == nil {
				t.Fatalf("mapArticle(%q) 未拒绝非规范 slug", slug)
			}
		})
	}
}

func Test_ContentREST_response_mapping_accepts_canonical_slug_boundaries(t *testing.T) {
	tests := []string{"a", strings.Repeat("a", 160), "a-b-0"}
	for _, slug := range tests {
		t.Run(slug[:1], func(t *testing.T) {
			item := validArticleResult()
			item.Slug = slug
			if _, err := mapArticle(item, user.Profile{Nickname: "博客用户"}); err != nil {
				t.Fatalf("mapArticle(%q) 错误 = %v", slug, err)
			}
		})
	}
}

func Test_ContentREST_sort_values_preserve_openapi_camel_case(t *testing.T) {
	publicSort := generated.ListArticlesParamsSortCreatedAt
	if got := sortValue(&publicSort); got != "createdAt" {
		t.Fatalf("public sort = %q, want createdAt", got)
	}
	manageSort := generated.ListManageArticlesParamsSortMinusTitle
	if got := sortValue(&manageSort); got != "-title" {
		t.Fatalf("manage sort = %q, want -title", got)
	}
	taxonomySortValue := generated.ListManageArticleTypesParamsSortMinusUpdatedAt
	if got := sortValue(&taxonomySortValue); got != "-updatedAt" {
		t.Fatalf("taxonomy sort = %q, want -updatedAt", got)
	}
	tagSortValue := generated.UpdatedAt
	if got := sortValue(&tagSortValue); got != "updatedAt" {
		t.Fatalf("tag sort = %q, want updatedAt", got)
	}
	var defaultSort *generated.ListArticlesParamsSort
	if got := sortValue(defaultSort); got != "-createdAt" {
		t.Fatalf("default sort = %q, want -createdAt", got)
	}
}

func validArticleResult() article.Result {
	now := time.Unix(1, 0).UTC()
	return article.Result{ID: 1, AuthorID: "abcdef0123456789abcdef0123456789", ArticleTypeID: 2, ArticleTypeName: "News", Title: "Title", Slug: "title", Digest: "Digest", Content: "Body", Status: "published", TagIDs: []int64{3}, Version: 1, CreatedAt: now, ModifiedAt: now}
}
