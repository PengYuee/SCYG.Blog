package contracttest

import (
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// TestArticleAuthorContract 公开署名只包含展示资料，客户端不能指定或替换作者。
func TestArticleAuthorContract(t *testing.T) {
	document := loadAuthoritativeSpec(t)
	assertSchemaRequired(t, document, "Article", []string{"author"})
	article := requireSchema(t, document.Components.Schemas, "Article").Value
	author := requireSchema(t, article.Properties, "author")
	if author.Ref != "#/components/schemas/ArticleAuthor" || article.Properties["authorId"] != nil {
		t.Fatal("文章应返回公开署名，不应返回本地作者 ID")
	}
	assertClosedFields(t, document, "ArticleAuthor", "nickname", "avatarUrl")
	if err := author.Value.VisitJSON(map[string]any{"nickname": "博客用户", "avatarUrl": ""}); err != nil {
		t.Fatalf("资料不可用时的占位署名不符合契约：%v", err)
	}
	for _, name := range []string{"ArticleCreate", "ArticlePatch"} {
		input := requireSchema(t, document.Components.Schemas, name).Value
		if input.AdditionalProperties.Has == nil || *input.AdditionalProperties.Has ||
			input.Properties["author"] != nil || input.Properties["authorId"] != nil {
			t.Fatalf("%s 不应接受客户端指定的作者", name)
		}
	}
}

// TestEditorOptionsContract 两个编辑器入口应使用同一个精简分页契约。
func TestEditorOptionsContract(t *testing.T) {
	document := loadAuthoritativeSpec(t)
	all := operations(document)
	for _, path := range []string{"/api/v1/manage/options/article-types", "/api/v1/manage/options/tags"} {
		op := all["GET "+path]
		if op == nil {
			t.Fatalf("缺少 GET %s", path)
		}
		assertProblemResponse(t, op, "403")
		assertProblemResponse(t, op, "503")
		schema := assertJSONSuccess(t, op, "200")
		if schema.Ref != "#/components/schemas/TaxonomyOptionList" {
			t.Fatalf("%s 应返回选项而非管理列表：%s", path, schema.Ref)
		}
	}
	assertClosedFields(t, document, "TaxonomyOptionList", "items", "page")
	assertClosedFields(t, document, "TaxonomyOption", "id", "name")
	properties := requireSchema(t, document.Components.Schemas, "TaxonomyOptionList").Value.Properties
	items := requireSchema(t, properties, "items").Value.Items
	page := requireSchema(t, properties, "page")
	if items == nil || items.Ref != "#/components/schemas/TaxonomyOption" || page.Ref != "#/components/schemas/PageInfo" {
		t.Fatal("编辑器分页必须返回精简选项和分页信息")
	}
}

func assertClosedFields(t *testing.T, document *openapi3.T, name string, fields ...string) {
	t.Helper()
	assertSchemaRequired(t, document, name, fields)
	assertExactProperties(t, document, name, fields)
	schema := requireSchema(t, document.Components.Schemas, name).Value
	if schema.AdditionalProperties.Has == nil || *schema.AdditionalProperties.Has {
		t.Fatalf("%s 应仅包含 %v", name, fields)
	}
}
