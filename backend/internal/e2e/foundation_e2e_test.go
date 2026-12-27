//go:build e2e

package e2e_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

func Test_E2E_migrations_roundtrip(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	if err := h.app.Shutdown(h.ctx); err != nil {
		t.Fatalf("迁移叙事关闭应用失败：%v", err)
	}
	h.app = nil
	h.migrateDown()
	h.migrateUp()
	pool := openPool(t, h.dsn)
	defer pool.Close()
	var version int
	if err := pool.QueryRowContext(h.ctx, `SELECT version FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("读取迁移版本失败：%v", err)
	}
	if version != int(migrations.CurrentVersion) {
		t.Fatalf("迁移版本错误：%d", version)
	}
}

func Test_E2E_scalar_is_offline_and_self_hosted(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	response := h.request(http.MethodGet, "/docs", "", nil)
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取 Scalar 页面失败：%v", err)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "/docs/assets/scalar.js") {
		t.Fatalf("Scalar 未使用本地资源：status=%d", response.StatusCode)
	}
	assertLocalReferences(t, h, string(body))
}

func Test_E2E_public_reads_hide_drafts(t *testing.T) {
	h := newHarness(t, nil)
	// 每个真实请求使用独立 App/Engine，避免 Gin Context 在数据库收尾前复用。
	h.restartPerRequest = true
	defer h.close()
	articleType, tag := createContent(t, h)
	draft := createArticle(t, h, articleType, tag, "draft", articleStatusDraft)
	published := createArticle(t, h, articleType, tag, "published", articleStatusPublished)
	publishedBody, _ := io.ReadAll(published.Body)
	if published.Header.Get("ETag") != `"1"` || !strings.Contains(string(publishedBody), `"status":2`) || !strings.Contains(string(publishedBody), `"version":1`) {
		t.Fatalf("直接发布初始响应错误：etag=%s body=%s", published.Header.Get("ETag"), publishedBody)
	}
	response := h.request(http.MethodGet, "/api/v1/articles", "", nil)
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || strings.Contains(string(body), "e2e-draft") || !strings.Contains(string(body), "e2e-published") {
		t.Fatalf("公开列表可见性错误：%s", body)
	}
	publicDraftLocation := strings.Replace(draft.Header.Get("Location"), "/manage", "", 1)
	publicPublishedLocation := strings.Replace(published.Header.Get("Location"), "/manage", "", 1)
	if hidden := h.request(http.MethodGet, publicDraftLocation, "", nil); hidden.StatusCode != http.StatusNotFound {
		t.Fatalf("公开详情暴露草稿：%d", hidden.StatusCode)
	}
	if visible := h.request(http.MethodGet, publicPublishedLocation, "", nil); visible.StatusCode != http.StatusOK {
		t.Fatalf("公开详情未返回直接发布文章：%d", visible.StatusCode)
	}
	publish := h.authenticatedRequest(http.MethodPost, draft.Header.Get("Location")+"/publish", "", map[string]string{"If-Match": draft.Header.Get("ETag")})
	if publish.StatusCode != http.StatusOK {
		t.Fatalf("管理端发布草稿失败：%d", publish.StatusCode)
	}
	if visible := h.request(http.MethodGet, publicDraftLocation, "", nil); visible.StatusCode != http.StatusOK {
		t.Fatalf("发布后文章不可见：%d", visible.StatusCode)
	}
	archive := h.authenticatedRequest(http.MethodPost, draft.Header.Get("Location")+"/archive", "", map[string]string{"If-Match": publish.Header.Get("ETag")})
	if archive.StatusCode != http.StatusOK {
		t.Fatalf("管理端归档文章失败：%d", archive.StatusCode)
	}
	if hidden := h.request(http.MethodGet, publicDraftLocation, "", nil); hidden.StatusCode != http.StatusNotFound {
		t.Fatalf("归档后文章仍公开：%d", hidden.StatusCode)
	}
}

func Test_E2E_isolated_content_performs_real_crud(t *testing.T) {
	h := newHarness(t, nil)
	h.restartPerRequest = true
	defer h.close()
	articleType, tag := createContent(t, h)
	article := createArticle(t, h, articleType, tag, "crud", articleStatusDraft)
	for _, location := range []string{articleType.Header.Get("Location"), tag.Header.Get("Location"), article.Header.Get("Location")} {
		if got := h.authenticatedRequest(http.MethodGet, location, "", nil); got.StatusCode != http.StatusOK {
			t.Fatalf("读取已创建资源失败：%s status=%d", location, got.StatusCode)
		}
	}
	articlePatch := h.authenticatedRequest(http.MethodPatch, article.Header.Get("Location"), "{\"title\":\"e2e-crud-updated\"}", map[string]string{"If-Match": article.Header.Get("ETag")})
	if articlePatch.StatusCode != http.StatusOK {
		t.Fatalf("更新 Article 失败：%d", articlePatch.StatusCode)
	}
	if deleted := h.authenticatedRequest(http.MethodDelete, article.Header.Get("Location"), "", map[string]string{"If-Match": articlePatch.Header.Get("ETag")}); deleted.StatusCode != http.StatusNoContent {
		t.Fatalf("删除 Article 失败：%d", deleted.StatusCode)
	}
	for _, resource := range []*http.Response{tag, articleType} {
		if deleted := h.authenticatedRequest(http.MethodDelete, resource.Header.Get("Location"), "", map[string]string{"If-Match": resource.Header.Get("ETag")}); deleted.StatusCode != http.StatusNoContent {
			t.Fatalf("删除 taxonomy 失败：%d", deleted.StatusCode)
		}
	}
}

func Test_E2E_deny_all_rejects_authenticated_writes(t *testing.T) {
	seed := newHarness(t, nil)
	defer seed.close()
	articleType, tag := createContent(t, seed)
	article := createArticle(t, seed, articleType, tag, "denied", articleStatusDraft)
	seedType, seedTag, seedArticle := resourceSeed(t, articleType), resourceSeed(t, tag), resourceSeed(t, article)
	writes := deniedWrites(seedType, seedTag, seedArticle)
	seed.session = ordinarySession
	assertWritesForbidden(t, seed, writes)
	if err := seed.app.Shutdown(seed.ctx); err != nil {
		t.Fatalf("关闭 seed 应用失败：%v", err)
	}
	seed.app = nil

	production := newHarnessWithDatabase(t, content.DenyAll{}, seed)
	defer production.close()
	production.session = fullSession
	assertWritesForbidden(t, production, writes)
}

func assertWritesForbidden(t *testing.T, production *harness, writes []writeCase) {
	t.Helper()
	for _, write := range writes {
		before := snapshotDatabase(t, production.ctx, production.dsn)
		verified := production.verified.Load()
		response := production.authenticatedRequest(write.Method, write.Path, write.Body, write.Headers)
		if production.verified.Load() == verified {
			t.Fatalf("%s 在会话认证前被拒绝，不能证明管理授权边界", write.Name)
		}
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("%s 未返回403：%d", write.Name, response.StatusCode)
		}
		assertForbiddenProblem(t, response)
		if len(response.Cookies()) != 0 {
			t.Fatalf("%s 的403不应更改会话 Cookie", write.Name)
		}
		after := snapshotDatabase(t, production.ctx, production.dsn)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("%s 的403后数据库发生变化：before=%+v after=%+v", write.Name, before, after)
		}
	}
}

func Test_E2E_production_rejects_unauthenticated_writes(t *testing.T) {
	seed := newHarness(t, nil)
	articleType, tag := createContent(t, seed)
	article := createArticle(t, seed, articleType, tag, "unauthenticated", articleStatusDraft)
	seedType, seedTag, seedArticle := resourceSeed(t, articleType), resourceSeed(t, tag), resourceSeed(t, article)
	if err := seed.app.Shutdown(seed.ctx); err != nil {
		t.Fatalf("关闭 seed 应用失败：%v", err)
	}
	seed.app = nil
	production := newHarnessWithDatabase(t, nil, seed)
	defer production.close()
	for _, write := range deniedWrites(seedType, seedTag, seedArticle) {
		before := snapshotDatabase(t, production.ctx, production.dsn)
		response := production.request(write.Method, write.Path, write.Body, write.Headers)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s 未返回401：%d", write.Name, response.StatusCode)
		}
		assertUnauthenticatedProblem(t, response)
		after := snapshotDatabase(t, production.ctx, production.dsn)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("%s 的401后数据库发生变化：before=%+v after=%+v", write.Name, before, after)
		}
	}
}

func Test_E2E_stale_etag_is_rejected(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	_, tag := createContent(t, h)
	location := tag.Header.Get("Location")
	oldETag := tag.Header.Get("ETag")
	success := h.authenticatedRequest(http.MethodPatch, location, `{"name":"fresh"}`, map[string]string{"If-Match": oldETag})
	if success.StatusCode != http.StatusOK {
		t.Fatalf("建立 stale 前置更新失败：%d", success.StatusCode)
	}
	replayETag, sequenceErr := staleReplayETag(oldETag, success.Header.Get("ETag"))
	if sequenceErr != nil {
		t.Fatalf("构造 stale ETag 序列失败：%v", sequenceErr)
	}
	before := snapshotTag(t, h.ctx, h.dsn, locationID(t, tag))
	response := h.authenticatedRequest(http.MethodPatch, location, `{"name":"stale"}`, map[string]string{"If-Match": replayETag})
	if response.StatusCode != http.StatusPreconditionFailed {
		failureBody, readErr := io.ReadAll(response.Body)
		if readErr != nil {
			t.Fatalf("读取 stale 失败响应失败：%v", readErr)
		}
		t.Fatalf("过期 ETag 未返回412：status=%d body=%s", response.StatusCode, failureBody)
	}
	after := snapshotTag(t, h.ctx, h.dsn, locationID(t, tag))
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("412 后实体发生变化：before=%+v after=%+v", before, after)
	}
}

func Test_E2E_readiness_fails_during_database_outage(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	setDatabaseConnectionsAllowed(t, h, false)
	defer setDatabaseConnectionsAllowed(t, h, true)
	waitCtx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	if err := waitHTTPStatus(waitCtx, h.client, h.baseURL+"/ready", http.StatusServiceUnavailable); err != nil {
		t.Fatalf("数据库故障后 readiness 未撤回：%v", err)
	}
	setDatabaseConnectionsAllowed(t, h, true)
	if err := waitHTTPStatus(waitCtx, h.client, h.baseURL+"/ready", http.StatusOK); err != nil {
		t.Fatalf("数据库恢复后 readiness 未恢复：%v", err)
	}
}

func Test_E2E_restart_preserves_committed_data(t *testing.T) {
	h := newHarness(t, nil)
	defer h.close()
	_, _ = createContent(t, h)
	if err := h.app.Shutdown(h.ctx); err != nil {
		t.Fatalf("重启前关闭失败：%v", err)
	}
	h.start(nil)
	response := h.authenticatedRequest(http.MethodGet, "/api/v1/manage/tags?page=1&pageSize=20", "", nil)
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "e2e-tag") {
		t.Fatalf("重启后读取持久化数据失败：status=%d body=%s", response.StatusCode, body)
	}
}

func Test_E2E_sigterm_closes_runtime(t *testing.T) {
	assertSignalSubprocessShutdown(t)
}

func createContent(t *testing.T, h *harness) (*http.Response, *http.Response) {
	t.Helper()
	pool := openPool(t, h.dsn)
	defer pool.Close()
	if _, err := pool.ExecContext(h.ctx, `INSERT INTO users(id, iam_issuer, iam_user_id, created_at)
		VALUES ($1, 'https://iam.example.test/', $2, CURRENT_TIMESTAMP),
		       ($3, 'https://iam.example.test/', $4, CURRENT_TIMESTAMP)`, e2eAuthor, authorSubject, e2eEditor, editorSubject); err != nil {
		t.Fatalf("准备文章署名用户：%v", err)
	}
	h.session = fullSession
	typeResponse := h.authenticatedRequest(http.MethodPost, "/api/v1/manage/article-types", `{"name":"e2e-type","menu":1}`, nil)
	tagResponse := h.authenticatedRequest(http.MethodPost, "/api/v1/manage/tags", `{"name":"e2e-tag"}`, nil)
	for _, response := range []*http.Response{typeResponse, tagResponse} {
		if response.StatusCode != http.StatusCreated || response.Header.Get("Location") == "" || response.Header.Get("ETag") == "" {
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatalf("读取 taxonomy 创建失败响应失败：%v", err)
			}
			t.Fatalf("创建 taxonomy 失败：status=%d location=%s etag=%s body=%s", response.StatusCode, response.Header.Get("Location"), response.Header.Get("ETag"), body)
		}
	}
	return typeResponse, tagResponse
}

type articleStatus int

const (
	articleStatusDraft     articleStatus = 1
	articleStatusPublished articleStatus = 2
)

func articleCreatePayload(suffix string, articleTypeID, tagID int64, status articleStatus) string {
	return fmt.Sprintf("{\"title\":\"e2e-%s\",\"slug\":\"e2e-%s\",\"digest\":\"digest\",\"content\":\"content\",\"articleTypeId\":%d,\"tagIds\":[%d],\"status\":%d}", suffix, suffix, articleTypeID, tagID, status)
}

func staleReplayETag(created, updated string) (string, error) {
	if created == "" || updated == "" || created == updated {
		return "", fmt.Errorf("ETag 前置序列无效")
	}
	return created, nil
}

func createArticle(t *testing.T, h *harness, articleType, tag *http.Response, suffix string, status articleStatus) *http.Response {
	t.Helper()
	body := articleCreatePayload(suffix, locationID(t, articleType), locationID(t, tag), status)
	response := h.authenticatedRequest(http.MethodPost, "/api/v1/manage/articles", body, nil)
	if response.StatusCode != http.StatusCreated {
		failureBody, readErr := io.ReadAll(response.Body)
		if readErr != nil {
			t.Fatalf("读取 Article 失败响应失败：%v", readErr)
		}
		t.Fatalf("创建 Article 失败：status=%d body=%s", response.StatusCode, failureBody)
	}
	return response
}

func locationID(t *testing.T, response *http.Response) int64 {
	t.Helper()
	parts := strings.Split(strings.TrimSuffix(response.Header.Get("Location"), "/"), "/")
	id, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		t.Fatalf("解析 Location 主键失败：%v", err)
	}
	return id
}

func openPool(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("打开 E2E SQL 连接失败：%v", err)
	}
	return pool
}
