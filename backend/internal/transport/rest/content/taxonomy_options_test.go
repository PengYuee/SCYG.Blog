package content_test

import (
	"context"
	"testing"
	"time"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
)

// ListArticleTypeOptions 提供带图片、排序和版本的分类，编辑器不应收到这些字段。
func (*testService) ListArticleTypeOptions(_ context.Context, query taxonomy.ListArticleTypes) (taxonomy.ArticleTypePage, error) {
	return taxonomy.ArticleTypePage{
		Items:  []taxonomy.ArticleTypeResult{validArticleTypeResult("cover.png", 7)},
		Number: query.Page, Size: query.PageSize, TotalItems: 4, TotalPages: 2,
	}, nil
}

// ListTagOptions 提供尚未出现在公开字典的标签。
func (*testService) ListTagOptions(_ context.Context, query taxonomy.ListTags) (taxonomy.TagPage, error) {
	return taxonomy.TagPage{
		Items:  []taxonomy.TagResult{{ID: 9, Name: "新标签", Version: 3, CreatedAt: time.Unix(1, 0).UTC()}},
		Number: query.Page, Size: query.PageSize, TotalItems: 4, TotalPages: 2,
	}, nil
}

// TestEditorOptions 验证两种选项都保留指定页和总数，且不泄露任何管理字段。
func TestEditorOptions(t *testing.T) {
	router, _ := testRouter(t)
	for _, tc := range []struct {
		path string
		want generated.TaxonomyOption
	}{
		{"/api/v1/manage/options/article-types", generated.TaxonomyOption{ID: 1, Name: "News"}},
		{"/api/v1/manage/options/tags", generated.TaxonomyOption{ID: 9, Name: "新标签"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var result generated.TaxonomyOptionList
			getContentJSON(t, router, tc.path+"?page=2&pageSize=3", &result)
			if len(result.Items) != 1 || result.Items[0] != tc.want {
				t.Fatalf("选项 = %+v，期望仅有 %+v", result.Items, tc.want)
			}
			if result.Page != (generated.PageInfo{Number: 2, Size: 3, TotalItems: 4, TotalPages: 2}) {
				t.Fatalf("分页信息错误：%+v", result.Page)
			}
		})
	}
}
