package rest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest/content"
)

func mountAgentRoutes(t *testing.T, sessions *browserSessions, agent *AgentOptions) http.Handler {
	t.Helper()
	mount, err := New(Options{
		ArticleQueries:  struct{ content.ArticleQueryService }{},
		ArticleCommands: struct{ content.ArticleCommandService }{},
		ArticleDeleter:  struct{ content.ArticleDeleteService }{},
		Taxonomy:        struct{ content.TaxonomyService }{},
		Images:          struct{ content.ArticleImageService }{},
		Health:          &observability.Health{},
		Login:           sessions,
		Profiles:        sessions,
		Origin:          blogOrigin,
		MaxAge:          time.Hour,
		Agent:           agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	return obs04HTTPHandler(t, new(bytes.Buffer), mount)
}

func assertAgentDisabled(t *testing.T, handler http.Handler, method, path string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	addSession(req, "active")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	var problem generated.Problem
	if out.Code != http.StatusNotFound || out.Header().Get("Content-Type") != "application/problem+json" ||
		json.Unmarshal(out.Body.Bytes(), &problem) != nil || problem.Status != http.StatusNotFound ||
		problem.Type != "https://scyg.blog/problems/agent" || problem.Title == "" || problem.Detail == "" ||
		problem.Instance != path || problem.RequestID == "" || problem.RequestID != out.Header().Get("X-Request-ID") ||
		problem.Errors == nil || len(responseCookies(t, out)) != 0 {
		t.Fatalf("%s %s 应返回 404 Problem 且不改变会话：%d %s", method, path, out.Code, out.Body)
	}
}

// TestDisabledAgentRoutes 只对已约定的操作返回 Problem，不能接管未知地址或旧登录接口。
func TestDisabledAgentRoutes(t *testing.T) {
	sessions := &browserSessions{}
	handler := mountAgentRoutes(t, sessions, nil)
	assertAgentDisabled(t, handler, "POST", "/api/v1/public/ai/session")
	assertAgentDisabled(t, handler, "POST", "/api/v1/public/ai/search")
	assertAgentDisabled(t, handler, "POST", "/api/v1/ai/write")
	assertAgentDisabled(t, handler, "GET", "/api/v1/runs/one/events")
	assertAgentDisabled(t, handler, "POST", "/api/v1/runs/one/cancel")
	for _, path := range []string{"/missing", "/api/v1/ai/unknown", "/api/v1/runs/one", "/api/v1/auth/login"} {
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, httptest.NewRequest(http.MethodPost, path, nil))
		if out.Code != http.StatusNotFound || out.Body.String() != "404 page not found" {
			t.Fatalf("POST %s 应保留默认 404：%d %s", path, out.Code, out.Body)
		}
	}
	if len(sessions.authenticated) != 0 {
		t.Fatal("关闭的 Agent 操作不应认证浏览器会话")
	}
}

// TestDisabledPublicSearch 仅关闭公共搜索时，作者仍按正式会话查询任务。
func TestDisabledPublicSearch(t *testing.T) {
	sessions := &browserSessions{principal: auth.Principal{UserID: blogUserID, AllPermissions: true}}
	client := &ownerBoundary{}
	handler := mountAgentRoutes(t, sessions, &AgentOptions{Client: client, ReadyTimeout: time.Second, IdleTimeout: time.Second})
	assertAgentDisabled(t, handler, "POST", "/api/v1/public/ai/session")
	assertAgentDisabled(t, handler, "POST", "/api/v1/public/ai/search")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID, nil)
	addAuthorSession(req, "current", blogUserID)
	authResponse(t, handler, req, http.StatusOK)
	if len(sessions.authenticated) != 1 || sessions.authenticated[0] != "current" || client.userID != blogUserID {
		t.Fatal("仅作者任务查询应认证并转发当前身份")
	}
}
