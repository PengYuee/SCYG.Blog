//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// Test_E2E_cookie_and_csrf 验证凭证选择、写入来源和防跨站标记缺一不可。
func Test_E2E_cookie_and_csrf(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	_, tag := createContent(t, h)
	path := tag.Header.Get("Location")
	before := snapshotDatabase(t, h.ctx, h.dsn)
	for _, cookie := range []string{"__Host-blog-session=e2e", "__Host-blog-session-e2e=" + fullSession} {
		response := h.request(http.MethodGet, path, "", map[string]string{"Cookie": cookie})
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("单枚 Cookie 读取管理标签：%d", response.StatusCode)
		}
		assertUnauthenticatedProblem(t, response)
	}
	for _, headers := range []map[string]string{{"Origin": "https://other.example.test"}, {"X-CSRF-Protection": ""}} {
		headers["If-Match"] = tag.Header.Get("ETag")
		response := h.authenticatedRequest(http.MethodPatch, path, `{"name":"blocked"}`, headers)
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("未拒绝来源或防跨站标记无效的请求：%d", response.StatusCode)
		}
		assertForbiddenProblem(t, response)
	}
	if after := snapshotDatabase(t, h.ctx, h.dsn); !reflect.DeepEqual(before, after) {
		t.Fatal("拒绝后仍修改了内容")
	}
}

// Test_E2E_article_permissions_and_byline 从未公开的字典项开始，跨账号发布和编辑同一篇文章。
func Test_E2E_article_permissions_and_byline(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	articleType, tag := createContent(t, h)
	h.session = creatorSession
	for _, item := range []struct {
		path, name string
		id         int64
	}{
		{"article-types", "e2e-type", locationID(t, articleType)},
		{"tags", "e2e-tag", locationID(t, tag)},
	} {
		var options struct {
			Items []map[string]any `json:"items"`
		}
		response := h.authenticatedRequest(http.MethodGet, "/api/v1/manage/options/"+item.path, "", nil)
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&options) != nil ||
			!reflect.DeepEqual(options.Items, []map[string]any{{"id": float64(item.id), "name": item.name}}) {
			t.Fatalf("%s 编辑选项应只含标识和名称：status=%d items=%v", item.path, response.StatusCode, options.Items)
		}
		managed := h.authenticatedRequest(http.MethodGet, "/api/v1/manage/"+item.path, "", nil)
		if managed.StatusCode != http.StatusForbidden {
			t.Fatalf("仅创建权读取管理字典 %s：%d", item.path, managed.StatusCode)
		}
		assertForbiddenProblem(t, managed)
	}
	body := articleCreatePayload("byline", locationID(t, articleType), locationID(t, tag), articleStatusPublished)
	draftBody := articleCreatePayload("byline", locationID(t, articleType), locationID(t, tag), articleStatusDraft)
	assertWritesForbidden(t, h, []writeCase{
		{"旧页不得以当前账号创建草稿", http.MethodPost, "/api/v1/manage/articles", draftBody, map[string]string{"X-Expected-User-Id": e2eEditor}},
		{"仅创建权直接发布", http.MethodPost, "/api/v1/manage/articles", body, nil},
		{"仅创建权改名标签", http.MethodPatch, tag.Header.Get("Location"), `{"name":"changed"}`, ifMatch(tag.Header.Get("ETag"))},
	})
	draft := resourceSeed(t, createArticle(t, h, articleType, tag, "byline", articleStatusDraft))
	h.session = editorSession
	assertWritesForbidden(t, h, []writeCase{
		{"编辑者发布草稿", http.MethodPost, draft.Location + "/publish", "", ifMatch(draft.ETag)},
	})
	h.session = publisherSession
	published := h.authenticatedRequest(http.MethodPost, draft.Location+"/publish", "", ifMatch(draft.ETag))
	if published.StatusCode != http.StatusOK {
		t.Fatalf("仅发布权发布他人草稿：%d", published.StatusCode)
	}
	h.session = editorSession
	edited := h.authenticatedRequest(http.MethodPatch, draft.Location, `{"content":"edited"}`, ifMatch(published.Header.Get("ETag")))
	if edited.StatusCode != http.StatusOK {
		t.Fatalf("无发布权编辑他人已发布正文：%d", edited.StatusCode)
	}
	var article struct {
		Content string            `json:"content"`
		Author  map[string]string `json:"author"`
	}
	public := h.request(http.MethodGet, strings.Replace(draft.Location, "/manage", "", 1), "", nil)
	if public.StatusCode != http.StatusOK || json.NewDecoder(public.Body).Decode(&article) != nil ||
		article.Content != "edited" || !reflect.DeepEqual(article.Author, map[string]string{"nickname": "原作者", "avatarUrl": "https://iam.example.test/author.png"}) {
		t.Fatalf("匿名阅读未返回新正文和原作者公开署名：status=%d article=%+v", public.StatusCode, article)
	}
}
