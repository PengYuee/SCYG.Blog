package content_test

import (
	"context"
	"net/http"
	"testing"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

const testAuthorID = "abcdef0123456789abcdef0123456789"

type testProfiles map[string]user.Profile

func articleProfiles() testProfiles {
	return testProfiles{
		testAuthorID: {Nickname: "原作者", AvatarURL: "https://iam.test/avatar/author"},
	}
}

// DisplayLocal 只返回实际请求的作者，使漏查或错用文章 ID 在响应中可见。
func (profiles testProfiles) DisplayLocal(_ context.Context, ids []string) map[string]user.Profile {
	result := make(map[string]user.Profile, len(ids))
	for _, id := range ids {
		profile, ok := profiles[id]
		if !ok {
			profile = user.Profile{Nickname: "博客用户"}
		}
		result[id] = profile
	}
	return result
}

// TestArticleByline 验证公开和管理读取均按原作者署名，资料缺失不影响正文。
func TestArticleByline(t *testing.T) {
	first := validArticleResultForHTTP()
	second := validArticleResultForHTTP()
	second.ID, second.AuthorID, second.Slug, second.Content = 2, "11111111111111111111111111111111", "other", "另一篇正文"
	author := generated.ArticleAuthor{Nickname: "原作者", AvatarURL: "https://iam.test/avatar/author"}
	fallback := generated.ArticleAuthor{Nickname: "博客用户", AvatarURL: ""}

	for _, path := range []string{"/api/v1/articles", "/api/v1/manage/articles"} {
		t.Run(path, func(t *testing.T) {
			service := &testService{articlePage: article.Page{
				Items: []article.Result{second, first}, Number: 1, Size: 20, TotalItems: 2, TotalPages: 1,
			}}
			router := routerForService(t, service)
			var list generated.ArticleList
			getContentJSON(t, router, path, &list)
			if len(list.Items) != 2 || list.Items[0].ID != 2 || list.Items[0].Author != fallback ||
				list.Items[1].ID != 1 || list.Items[1].Author != author {
				t.Fatalf("列表署名与文章不匹配：%+v", list.Items)
			}
			service.article = first
			assertArticleDetail(t, router, path+"/1", first, author)
			service.article = second
			assertArticleDetail(t, router, path+"/2", second, fallback)
		})
	}
}

func assertArticleDetail(t *testing.T, router http.Handler, path string, item article.Result, author generated.ArticleAuthor) {
	t.Helper()
	var detail generated.Article
	getContentJSON(t, router, path, &detail)
	if detail.ID != item.ID || detail.Author != author || detail.Content != item.Content {
		t.Fatalf("%s 详情署名或正文错误：%+v", path, detail)
	}
}
