package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

func addSession(req *http.Request, id string) {
	req.AddCookie(&http.Cookie{Name: "__Host-blog-session", Value: "old"})
	req.AddCookie(&http.Cookie{Name: "__Host-blog-session-old", Value: id})
}

func addAuthorSession(req *http.Request, sessionID, expectedUserID string) {
	addSession(req, sessionID)
	req.Header.Set("X-Expected-User-Id", expectedUserID)
}

func sameOrigin(req *http.Request) {
	req.Header.Set("Origin", blogOrigin)
	req.Header.Set("X-CSRF-Protection", "1")
}

func TestSessionRejectsOtherCredentialsAndIsolatesExpiredGeneration(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		err          error
		status       int
	}{
		{"malformed", "Basic token", nil, 401},
		{"legacy author bearer", "Bearer old-author", nil, 401},
		{"expired", "", auth.ErrNoSession, 401},
		{"outage", "", errors.New("introspection unavailable"), 503},
		{"valid", "", nil, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &browserSessions{principal: auth.Principal{UserID: blogUserID, Subject: iamSubject}, authErr: tc.err}
			req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
			addSession(req, "selected")
			req.AddCookie(&http.Cookie{Name: "__Host-blog-session-other", Value: "not-selected"})
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			out := authResponse(t, sessionRouter(t, s), req, tc.status)
			if tc.header == "" && !slices.Equal(s.authenticated, []string{"selected"}) || tc.header != "" && len(s.authenticated) != 0 {
				t.Fatal("unexpected session selection")
			}
			if tc.status == 200 {
				var me generated.AuthSession
				if err := json.Unmarshal(out.Body.Bytes(), &me); err != nil || me.User.ID != blogUserID || me.AllPermissions || me.Permissions == nil || len(me.Permissions) != 0 {
					t.Fatal("ordinary login must return an empty permission list")
				}
			} else if len(s.subjects) != 0 || out.Header().Get("Content-Type") != "application/problem+json" {
				t.Fatal("failed authentication must not read a profile")
			}
			cookies := responseCookies(t, out)
			if errors.Is(tc.err, auth.ErrNoSession) {
				if c := cookies["__Host-blog-session-old"]; len(cookies) != 1 || c == nil || c.MaxAge >= 0 {
					t.Fatal("late 401 may clear only the original generation, never the selector or another generation")
				}
			} else if len(cookies) != 0 {
				t.Fatal("valid session, unrelated credentials or temporary failure must not change cookies")
			}
		})
	}
}

func TestSessionEnforcesPublicAndProtectedPaths(t *testing.T) {
	for _, test := range []struct {
		name   string
		path   string
		status int
	}{
		{name: "public article list", path: "/api/v1/articles", status: 200},
		{name: "public taxonomy", path: "/api/v1/tags", status: 200},
		{name: "public media", path: "/media/article-images/:storageKey", status: 200},
		{name: "public documentation", path: "/openapi.yaml", status: 200},
		{name: "protected management list", path: "/api/v1/manage/articles", status: 401},
		{name: "unknown get route", path: "/unknown", status: 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine := gin.New()
			s := &browserSessions{authErr: errors.New("IAM unavailable")}
			engine.Use(authenticate(s, nil, blogOrigin))
			engine.GET(test.path, func(ctx *gin.Context) { ctx.Status(http.StatusOK) })
			response := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.status == 200 {
				addSession(req, "unused")
			}
			engine.ServeHTTP(response, req)
			if response.Code != test.status || len(s.authenticated) != 0 {
				t.Fatalf("status=%d, want %d", response.Code, test.status)
			}
			if test.status == http.StatusUnauthorized && response.Header().Get("Content-Type") != "application/problem+json" {
				t.Fatalf("content type=%q", response.Header().Get("Content-Type"))
			}
		})
	}
}

// TestBusinessRequestsRequireExpectedUser 即使新账号有全部权限，旧页请求也不得进入业务处理器。
func TestBusinessRequestsRequireExpectedUser(t *testing.T) {
	s := &browserSessions{principal: auth.Principal{UserID: blogUserID, AllPermissions: true}}
	router := gin.New()
	router.Use(authenticate(s, nil, blogOrigin))
	unexpected := func(ctx *gin.Context) { t.Errorf("不应派发 %s", ctx.Request.URL.Path) }
	router.GET("/api/v1/manage/articles", unexpected)
	router.POST("/api/v1/ai/polish", unexpected)
	router.GET("/api/v1/runs/:runId/events", unexpected)
	const previousUser = "fedcba9876543210fedcba9876543210"
	for _, tc := range []struct {
		name, method, path string
		expected           []string
	}{
		{"missing", "GET", "/api/v1/manage/articles", nil},
		{"duplicate", "GET", "/api/v1/manage/articles", []string{blogUserID, blogUserID}},
		{"stale read", "GET", "/api/v1/manage/articles", []string{previousUser}},
		{"stale AI create", "POST", "/api/v1/ai/polish", []string{previousUser}},
		{"stale subscription", "GET", "/api/v1/runs/one/events", []string{previousUser}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			addSession(req, "current")
			sameOrigin(req)
			for _, value := range tc.expected {
				req.Header.Add("X-Expected-User-Id", value)
			}
			before := len(s.authenticated)
			out := authResponse(t, router, req, http.StatusForbidden)
			var problem generated.Problem
			if out.Header().Get("Content-Type") != "application/problem+json" ||
				json.Unmarshal(out.Body.Bytes(), &problem) != nil || problem.Status != http.StatusForbidden ||
				len(responseCookies(t, out)) != 0 || !slices.Equal(s.authenticated[before:], []string{"current"}) {
				t.Fatal("预期用户校验应在认证后返回 403 Problem，不改变登录会话")
			}
		})
	}
}

// TestAuthorAIRequiresBothPermissions 内容接口的拒绝由 bootstrap.TestContentRequiresGrants 走真实业务授权。
func TestAuthorAIRequiresBothPermissions(t *testing.T) {
	s := &browserSessions{principal: auth.Principal{UserID: blogUserID, Subject: iamSubject}}
	router := sessionRouter(t, s)
	for _, target := range []struct{ method, path string }{
		{"POST", "/api/v1/ai/search"},
		{"POST", "/api/v1/ai/write"},
		{"POST", "/api/v1/ai/polish"},
		{"POST", "/api/v1/ai/chat"},
		{"GET", "/api/v1/runs/one"},
		{"GET", "/api/v1/runs/one/events"},
		{"POST", "/api/v1/runs/one/cancel"},
		{"POST", "/api/v1/runs/one/resume"},
	} {
		for _, grants := range [][]string{nil, {"article.read"}, {"ai.use"}, {"article.read", "ai.use.more"}} {
			s.principal.Permissions = grants
			req := httptest.NewRequest(target.method, target.path, nil)
			addAuthorSession(req, "current", blogUserID)
			sameOrigin(req)
			before := len(s.authenticated)
			out := authResponse(t, router, req, 403)
			if out.Header().Get("Content-Type") != "application/problem+json" ||
				len(responseCookies(t, out)) != 0 || !slices.Equal(s.authenticated[before:], []string{"current"}) {
				t.Fatalf("%s %s: 权限不足应保留已确认会话，权限 %v", target.method, target.path, grants)
			}
		}
	}
}

func TestLogoutRequiresSingleTrustedOriginAndCSRFMarker(t *testing.T) {
	s := &browserSessions{}
	router := sessionRouter(t, s)
	for _, tc := range []struct {
		name             string
		origins, markers []string
	}{
		{"missing origin", nil, []string{"1"}},
		{"null origin", []string{"null"}, []string{"1"}},
		{"other origin", []string{"https://other.example.test"}, []string{"1"}},
		{"duplicate origin", []string{blogOrigin, blogOrigin}, []string{"1"}},
		{"missing marker", []string{blogOrigin}, nil},
		{"wrong marker", []string{blogOrigin}, []string{"0"}},
		{"duplicate marker", []string{blogOrigin}, []string{"1", "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
			addSession(req, "active")
			for _, value := range tc.origins {
				req.Header.Add("Origin", value)
			}
			for _, value := range tc.markers {
				req.Header.Add("X-CSRF-Protection", value)
			}
			out := authResponse(t, router, req, 403)
			if len(responseCookies(t, out)) != 0 || len(s.ended) != 0 || s.logouts != 0 {
				t.Fatal("rejected request must not log out")
			}
		})
	}
}

func TestLogoutClearsCredentialsAndReportsLocalAndIAMFailures(t *testing.T) {
	failure := errors.New("unavailable")
	for _, tc := range []struct {
		name              string
		endErr, logoutErr error
		status            int
	}{
		{"success", nil, nil, 200},
		{"local deletion unconfirmed", failure, nil, 503},
		{"IAM URL unavailable", nil, failure, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &browserSessions{authErr: failure, endErr: tc.endErr, logoutErr: tc.logoutErr}
			req := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
			sameOrigin(req)
			addSession(req, "active")
			req.AddCookie(&http.Cookie{Name: "__Host-blog-pending-next", Value: "browser"})
			out := authResponse(t, sessionRouter(t, s), req, tc.status)
			cookies := responseCookies(t, out)
			if len(s.authenticated) != 0 || !slices.Equal(s.ended, []string{"active"}) || s.logouts != 1 || len(cookies) != 2 {
				t.Fatal("logout must end the selected session without introspection and request the IAM URL")
			}
			for _, name := range []string{"__Host-blog-session-old", "__Host-blog-pending-next"} {
				if c := cookies[name]; c == nil || c.MaxAge >= 0 {
					t.Fatal("logout must expire session and pending credentials even on failure")
				}
			}
			if tc.logoutErr != nil {
				var problem generated.Problem
				if out.Header().Get("Content-Type") != "application/problem+json" || json.Unmarshal(out.Body.Bytes(), &problem) != nil || problem.Status != 503 {
					t.Fatal("unavailable logout URL requires a 503 problem")
				}
				return
			}
			var body generated.LogoutResponse
			if out.Header().Get("Content-Type") != "application/json" || json.Unmarshal(out.Body.Bytes(), &body) != nil || body.LogoutURL != "https://iam.example.test/logout" {
				t.Fatal("browser must be able to continue IAM logout even when local deletion failed")
			}
		})
	}
}
