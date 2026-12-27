package bootstrap_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/httpserver"
)

func TestDisabledAgentOversizeRequestKeepsProblemDetails(t *testing.T) {
	handler := accessHandler(t, &bytes.Buffer{}, t.TempDir())
	const path = "/api/v1/public/ai/search"
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(strings.Repeat("x", int(httpserver.MaxRequestBodyBytes)+1)))
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	var problem struct {
		Status   int    `json:"status"`
		Instance string `json:"instance"`
		Request  string `json:"requestId"`
	}
	if out.Code != http.StatusRequestEntityTooLarge || out.Header().Get("Content-Type") != "application/problem+json" ||
		json.Unmarshal(out.Body.Bytes(), &problem) != nil || problem.Status != out.Code || problem.Instance != path ||
		problem.Request == "" || problem.Request != out.Header().Get("X-Request-ID") {
		t.Fatalf("关闭 Agent 后超限请求应返回可追踪的 413 Problem：%d %s", out.Code, out.Body)
	}
}

// TestContentRequiresGrants 让合法请求进入真实内容服务，排除认证、来源及契约提前拦截。
func TestContentRequiresGrants(t *testing.T) {
	handler := accessHandler(t, &bytes.Buffer{}, t.TempDir())
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	part, err := writer.CreateFormFile("file", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write([]byte("must-not-reach-decoder")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, body, media string }{
		{"articles", "", ""},
		{"articles", `{"title":"draft","slug":"draft","digest":"summary","content":"text","articleTypeId":1,"tagIds":[],"status":1}`, "application/json"},
		{"article-images", upload.String(), writer.FormDataContentType()},
		{"tags", `{"name":"tag"}`, "application/json"},
		{"tags", "", ""},
		{"tags/1", "", ""},
		{"article-types", "", ""},
		{"article-types/1", "", ""},
		{"options/tags", "", ""},
		{"options/article-types", "", ""},
	} {
		method := http.MethodGet
		if tc.body != "" {
			method = http.MethodPost
		}
		t.Run(method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(method, "/api/v1/manage/"+tc.path, strings.NewReader(tc.body))
			req.AddCookie(&http.Cookie{Name: "__Host-blog-session", Value: "generation"})
			req.AddCookie(&http.Cookie{Name: "__Host-blog-session-generation", Value: "private-credential"})
			req.Header.Set("X-Expected-User-Id", logAuthorID)
			if tc.media != "" {
				req.Header.Set("Origin", "https://blog.example.test")
				req.Header.Set("X-CSRF-Protection", "1")
				req.Header.Set("Content-Type", tc.media)
			}
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, req)
			var problem struct{ Type, Detail string }
			if out.Code != 403 || out.Header().Get("Content-Type") != "application/problem+json" ||
				json.Unmarshal(out.Body.Bytes(), &problem) != nil || !strings.HasSuffix(problem.Type, "/permission_denied") ||
				problem.Detail != "没有执行该操作的权限" ||
				len(out.Header().Values("Set-Cookie")) != 0 || out.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("期望会话有效但缺少业务权限，实际 %d %s", out.Code, out.Body)
			}
		})
	}
}
