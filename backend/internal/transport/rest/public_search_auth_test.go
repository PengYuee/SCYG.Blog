package rest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/agent/v1"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/authentication"
)

func TestPublicSearchHTTPAuthenticationDomains(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	public, err := authentication.NewPublicSearchTokens(secret, "blog", time.Hour, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	// 旧作者凭证仍在有效期内，也不能当作公共搜索凭证。
	now := time.Now()
	authorToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "blog", "sub": blogUserID, "username": "author", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}).SignedString(secret)
	if err != nil {
		t.Fatal(err)
	}
	publicToken, _, err := public.Issue()
	if err != nil {
		t.Fatal(err)
	}
	subject, err := public.Verify(publicToken)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &browserSessions{principal: identityauth.Principal{UserID: blogUserID, Subject: iamSubject}}
	engine := gin.New()
	engine.Use(authenticate(sessions, public, blogOrigin))
	engine.POST("/api/v1/public/ai/session", func(ctx *gin.Context) {
		if _, ok := identityauth.PrincipalFromContext(ctx.Request.Context()); ok {
			t.Error("anonymous issuance must ignore the logged-in user")
		}
		ctx.Status(http.StatusNoContent)
	})
	handler := func(ctx *gin.Context) {
		_, isAuthor := identityauth.PrincipalFromContext(ctx.Request.Context())
		got, isPublic := authentication.AnonymousSubject(ctx.Request.Context())
		if isAuthor || !isPublic || got != subject {
			t.Error("request must use only the verified anonymous subject")
		}
		ctx.Status(http.StatusNoContent)
	}
	engine.POST("/api/v1/public/ai/search", handler)
	engine.GET("/api/v1/runs/:runId", handler)
	engine.GET("/api/v1/runs/:runId/events", handler)
	engine.POST("/api/v1/runs/:runId/cancel", handler)
	engine.POST("/api/v1/runs/:runId/resume", handler)
	engine.POST("/api/v1/ai/write", handler)
	engine.POST("/api/v1/manage/articles", handler)
	check := func(method, path, token string, want int, withSession bool) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if withSession {
			addSession(req, "active")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s %s cookie=%t: %d wanted %d", method, path, withSession, response.Code, want)
		}
		if len(sessions.authenticated) != 0 || len(responseCookies(t, response)) != 0 {
			t.Fatalf("%s %s unexpectedly used or changed a Blog session", method, path)
		}
	}
	check("GET", "/api/v1/runs/one", "", 401, false)
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{"POST", "/api/v1/public/ai/session", "", 204},
		{"POST", "/api/v1/public/ai/search", "", 401},
		{"POST", "/api/v1/public/ai/search", publicToken, 204},
		{"POST", "/api/v1/public/ai/search", authorToken, 401},
		{"GET", "/api/v1/runs/one", publicToken, 204},
		{"GET", "/api/v1/runs/one/events", publicToken, 204},
		{"POST", "/api/v1/runs/one/cancel", publicToken, 204},
		{"POST", "/api/v1/runs/one/resume", publicToken, 401},
		{"POST", "/api/v1/ai/write", publicToken, 401},
		{"POST", "/api/v1/manage/articles", publicToken, 401},
		{"GET", "/api/v1/runs/one", authorToken, 401},
		{"GET", "/api/v1/runs/one/events", authorToken, 401},
		{"POST", "/api/v1/runs/one/cancel", authorToken, 401},
		{"POST", "/api/v1/runs/one/resume", authorToken, 401},
	} {
		// 访客和已登录浏览器都只能按同一套匿名规则处理这些请求。
		check(tc.method, tc.path, tc.token, tc.want, false)
		check(tc.method, tc.path, tc.token, tc.want, true)
	}
}

func TestAgentScopeIsCheckedAndRetryAfterIsTransportOnly(t *testing.T) {
	engine := gin.New()
	engine.GET("/scope", func(ctx *gin.Context) {
		ctx.Request = ctx.Request.WithContext(authentication.WithAnonymousSubject(ctx.Request.Context(), "anonymous:subject"))
		run := testAgentRun()
		agentHandler{}.respond(ctx, 200, run, nil)
	})
	engine.GET("/rate", func(ctx *gin.Context) {
		seconds := uint32(0)
		failure, err := status.New(codes.ResourceExhausted, "private").WithDetails(&pb.PublicError{Code: "quota_exhausted", Message: "稍后重试", RetryAfterSeconds: &seconds})
		if err != nil {
			t.Fatal(err)
		}
		agentFailure(ctx, failure.Err())
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest("GET", "/scope", nil))
	if response.Code != 404 || strings.Contains(response.Body.String(), "recipeId") {
		t.Fatal("cross-scope Run exposed")
	}
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest("GET", "/rate", nil))
	body := response.Body.String()
	if response.Code != 429 || response.Header().Get("Retry-After") != "0" || !strings.Contains(body, `"code":"quota_exhausted"`) || !strings.Contains(body, "稍后重试") || strings.Contains(body, "retry_after") || strings.Contains(body, "private") {
		t.Fatalf("unsafe rate-limit mapping: %d %s", response.Code, body)
	}
}
