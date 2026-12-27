package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest/content"
)

const (
	blogOrigin = "https://blog.example.test"
	blogUserID = "1234567890abcdef1234567890abcdef"
	iamSubject = "12345678-1234-4567-89ab-123456789abc"
)

// 只替换会话与资料依赖，保留生产路由、中间件和生成的响应写入器。
type browserSessions struct {
	page, binding string
	callback      url.Values
	authenticated []string
	ended         []string
	subjects      []string
	logouts       int
	principal     auth.Principal
	beginErr      error
	callbackErr   error
	authErr       error
	endErr        error
	logoutErr     error
	checkSync     func(context.Context, string) error
}

func (s *browserSessions) Begin(_ context.Context, page string) (auth.Attempt, error) {
	s.page = page
	return auth.Attempt{Location: "https://iam.example.test/login?state=one", State: "one", Binding: "browser"}, s.beginErr
}

func (s *browserSessions) Complete(_ context.Context, query url.Values, binding string) (auth.CallbackResult, error) {
	s.callback, s.binding = query, binding
	return auth.CallbackResult{SessionID: "new-session", ReturnTo: s.page}, s.callbackErr
}

func (s *browserSessions) Authenticate(_ context.Context, id string) (auth.Principal, error) {
	s.authenticated = append(s.authenticated, id)
	return s.principal, s.authErr
}

func (s *browserSessions) End(_ context.Context, id string) error {
	s.ended = append(s.ended, id)
	return s.endErr
}

func (s *browserSessions) LogoutURL(context.Context) (string, error) {
	s.logouts++
	return "https://iam.example.test/logout", s.logoutErr
}

func (s *browserSessions) Display(_ context.Context, subjects []string) map[string]user.Profile {
	s.subjects = append(s.subjects, subjects...)
	return map[string]user.Profile{iamSubject: {Nickname: "读者", AvatarURL: "https://iam.example.test/avatar"}}
}

func (s *browserSessions) DisplayLocal(context.Context, []string) map[string]user.Profile {
	panic("会话与清单不应查询文章署名")
}

func sessionMount(t *testing.T, s *browserSessions) func(*gin.Engine) error {
	t.Helper()
	mount, err := New(Options{
		ArticleQueries:      struct{ content.ArticleQueryService }{},
		ArticleCommands:     struct{ content.ArticleCommandService }{},
		ArticleDeleter:      struct{ content.ArticleDeleteService }{},
		Taxonomy:            struct{ content.TaxonomyService }{},
		Images:              struct{ content.ArticleImageService }{},
		Health:              &observability.Health{},
		Login:               s,
		CheckPermissionSync: s.checkSync,
		Profiles:            s,
		Origin:              blogOrigin,
		SettingsURL:         "https://iam.example.test/settings",
		MaxAge:              time.Hour,
		Agent: &AgentOptions{
			Client: struct{ AgentClient }{}, ReadyTimeout: time.Second, IdleTimeout: time.Second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return mount
}

func sessionRouter(t *testing.T, s *browserSessions) *gin.Engine {
	t.Helper()
	mount := sessionMount(t, s)
	router := gin.New()
	if err := mount(router); err != nil {
		t.Fatal(err)
	}
	return router
}

func authResponse(t *testing.T, router http.Handler, req *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	out := httptest.NewRecorder()
	router.ServeHTTP(out, req)
	if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: status=%d want=%d cache=%q", req.URL.Path, out.Code, status, out.Header().Get("Cache-Control"))
	}
	return out
}

func responseCookies(t *testing.T, out *httptest.ResponseRecorder) map[string]*http.Cookie {
	t.Helper()
	cookies := (&http.Response{Header: out.Header()}).Cookies()
	result := make(map[string]*http.Cookie)
	for _, c := range cookies {
		if !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode {
			t.Fatal("expected host-only Secure HttpOnly SameSite=Lax cookies")
		}
		result[c.Name] = c
	}
	if len(result) != len(out.Header().Values("Set-Cookie")) {
		t.Fatal("invalid or duplicate Set-Cookie")
	}
	return result
}

func beginLogin(t *testing.T, router http.Handler, target string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/auth/login?returnTo="+url.QueryEscape(target), nil)
	out := authResponse(t, router, req, 303)
	cookies := responseCookies(t, out)
	if out.Header().Get("Location") != "https://iam.example.test/login?state=one" || len(cookies) != 1 || out.Body.Len() != 0 {
		t.Fatal("expected IAM redirect with only a pending binding")
	}
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie.Name, "__Host-blog-pending-") && cookie.Value == "browser" && cookie.MaxAge == 300 {
			return cookie
		}
	}
	t.Fatal("missing short-lived login binding")
	return nil
}

func TestLoginHandlerCallbackInstallsSessionAndRestoresMe(t *testing.T) {
	s := &browserSessions{principal: auth.Principal{UserID: blogUserID, Subject: iamSubject, Permissions: []string{"article.read"}}}
	var logs bytes.Buffer
	router := obs04HTTPHandler(t, &logs, sessionMount(t, s))
	const page = "/articles/42?from=home#comments"
	pending := beginLogin(t, router, page)
	logs.Reset()
	req := httptest.NewRequest("GET", "/api/v1/auth/callback?state=one&code=grant", nil)
	req.AddCookie(pending)
	addSession(req, "old-session")
	out := authResponse(t, router, req, 303)
	record := obs04AccessRecord(t, &logs, req, out, 303)
	obs04AssertFields(t, record, nil, "login_stage", "login_stage_result")
	if s.page != page || s.binding != "browser" || s.callback.Get("code") != "grant" || s.callback.Get("state") != "one" ||
		out.Header().Get("Location") != page || out.Body.Len() != 0 || !slices.Equal(s.ended, []string{"old-session"}) {
		t.Fatal("callback did not consume the browser binding, replace the old session and return to the original page")
	}
	cookies := responseCookies(t, out)
	selector := cookies["__Host-blog-session"]
	if selector == nil || selector.Value == "" || selector.Value == "old" || selector.MaxAge != 3600 {
		t.Fatal("missing new session generation")
	}
	session := cookies["__Host-blog-session-"+selector.Value]
	if len(cookies) != 4 || session == nil || session.Value != "new-session" || session.MaxAge != 3600 {
		t.Fatal("missing generation-specific session")
	}
	for _, name := range []string{pending.Name, "__Host-blog-session-old"} {
		if c := cookies[name]; c == nil || c.MaxAge >= 0 {
			t.Fatal("old credentials were not cleared")
		}
	}

	req = httptest.NewRequest("GET", "/api/v1/auth/me?subject=other", nil)
	req.AddCookie(selector)
	req.AddCookie(session)
	out = authResponse(t, router, req, 200)
	var me generated.AuthSession
	decoder := json.NewDecoder(out.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&me); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.authenticated, []string{"new-session"}) || !slices.Equal(s.subjects, []string{iamSubject}) ||
		me.User.ID != blogUserID || me.User.Nickname != "读者" || me.User.AvatarURL != "https://iam.example.test/avatar" ||
		me.SettingsURL != "https://iam.example.test/settings" || me.AllPermissions || !slices.Equal(me.Permissions, []string{"article.read"}) {
		t.Fatal("me must expose only the authenticated user's local ID, display profile, settings and permissions")
	}
}

func TestLoginHandlerKeepsNewSessionWhenOldSessionCleanupFails(t *testing.T) {
	s := &browserSessions{endErr: errors.New("private deletion detail")}
	var logs bytes.Buffer
	router := obs04HTTPHandler(t, &logs, sessionMount(t, s))
	pending := beginLogin(t, router, "/author")
	logs.Reset()
	req := httptest.NewRequest("GET", "/api/v1/auth/callback?state=one&code=private-grant", nil)
	req.AddCookie(pending)
	addSession(req, "old-session")
	out := authResponse(t, router, req, 303)
	cookies := responseCookies(t, out)
	selector := cookies[currentCookie]
	if out.Header().Get("Location") != "/author" || !slices.Equal(s.ended, []string{"old-session"}) ||
		selector == nil || selector.Value == "" || selector.Value == "old" {
		t.Fatal("清理失败时仍应切换会话并返回原页面")
	}
	if session := cookies[sessionPrefix+selector.Value]; session == nil || session.Value != "new-session" || session.MaxAge <= 0 {
		t.Fatal("旧会话清理失败不应撤销新登录")
	}
	record := obs04AccessRecord(t, &logs, req, out, 303)
	obs04AssertFields(t, record, map[string]any{"login_stage": "old_session_cleanup", "login_stage_result": "failed"})
	obs04AssertNotLogged(t, &logs, "state=one", "private-grant", pending.Value, "old-session", "new-session", s.endErr.Error())
}

func TestLoginHandlerRejectsInvalidCallbackWithoutChangingSession(t *testing.T) {
	for _, tc := range []struct {
		query, stage, reason string
		err                  error
	}{
		{"state=other&code=grant", "callback_binding", "invalid", nil},
		{"state=one&state=two&code=grant", "callback_query", "invalid", nil},
		{"state=one&code=expired", "callback_complete", "invalid", auth.ErrInvalidCallback},
		{"state=one&code=grant", "callback_complete", "exchange", auth.ErrExchangeFailed},
		{"state=one&error=access_denied", "callback_complete", "denied", auth.ErrDenied},
		{"state=one&code=grant", "callback_complete", "unavailable", errors.New("session storage unavailable")},
	} {
		t.Run(tc.query, func(t *testing.T) {
			s := &browserSessions{callbackErr: tc.err}
			var logs bytes.Buffer
			router := obs04HTTPHandler(t, &logs, sessionMount(t, s))
			pending := beginLogin(t, router, "//other.example.test/")
			logs.Reset()
			req := httptest.NewRequest("GET", "/api/v1/auth/callback?"+tc.query, nil)
			req.AddCookie(pending)
			addSession(req, "old-session")
			out := authResponse(t, router, req, 303)
			record := obs04AccessRecord(t, &logs, req, out, 303)
			obs04AssertFields(t, record, map[string]any{"login_stage": tc.stage, "login_stage_result": tc.reason})
			obs04AssertNotLogged(t, &logs, "state=", "grant", "expired", "access_denied", pending.Value, "old-session", "new-session")
			if tc.err != nil {
				obs04AssertNotLogged(t, &logs, tc.err.Error())
			}
			if s.page != "/" || out.Header().Get("Location") != "/login?error="+tc.reason || len(s.ended) != 0 {
				t.Fatal("unsafe return target, incorrect error redirect or previous session ended")
			}
			cookies := responseCookies(t, out)
			if tc.err == nil {
				if s.callback != nil || len(cookies) != 0 {
					t.Fatal("mismatched state must not consume another attempt")
				}
			} else if c := cookies[pending.Name]; len(cookies) != 1 || c == nil || c.MaxAge >= 0 || s.binding != "browser" {
				t.Fatal("failed callback must expire only its own pending binding")
			}
		})
	}
}

func TestLoginHandlerWithoutReturnTargetAndUnavailableIAM(t *testing.T) {
	s := &browserSessions{beginErr: errors.New("discovery failed")}
	router := obs04HTTPHandler(t, new(bytes.Buffer), sessionMount(t, s))
	req := httptest.NewRequest("GET", "/api/v1/auth/login", nil)
	req.Header.Set("X-Request-ID", "login-unavailable")
	out := authResponse(t, router, req, 503)
	var problem generated.Problem
	if err := json.Unmarshal(out.Body.Bytes(), &problem); err != nil || problem.Status != 503 ||
		problem.RequestID != "login-unavailable" || problem.Instance != req.URL.Path ||
		problem.Type != "https://scyg.blog/problems/service_unavailable" || strings.Contains(out.Body.String(), s.beginErr.Error()) {
		t.Fatal("登录依赖不可用时应返回关联原请求的脱敏 503 Problem")
	}
	if s.page != "/" || out.Header().Get("Content-Type") != "application/problem+json" ||
		out.Header().Get("Location") != "" || len(responseCookies(t, out)) != 0 {
		t.Fatal("unavailable IAM must not start a browser login")
	}
	s.beginErr = nil
	beginLogin(t, router, "/admin")
	if s.page != "/" {
		t.Fatal("unavailable management page must fall back to home")
	}
	for _, path := range []string{"/author", "/author/articles", "/author/articles/new", "/author/articles/42", "/author/articles/42/edit", "/author/taxonomy", "/author/ai", "/author/ai/runs/run-1"} {
		beginLogin(t, router, path)
		if s.page != path {
			t.Errorf("作者页登录未保留站内目标：%s", path)
		}
	}
	for _, path := range []string{"/author/unknown", "/author/articles/0/edit", "/author/../api/v1/auth/logout", "/author//external.test"} {
		beginLogin(t, router, path)
		if s.page != "/" {
			t.Errorf("不应接受未注册的作者页：%s", path)
		}
	}
}
