package rest

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/authentication"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

// AnonymousVerifier 仅接受公共搜索域的凭证。
type AnonymousVerifier interface {
	Verify(string) (string, error)
}

func authenticate(service SessionService, public AnonymousVerifier, origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		authRoute := strings.HasPrefix(path, "/api/v1/auth/")
		if authRoute {
			c.Header("Cache-Control", "no-store")
		}
		if path == "" || publicRoute(c.Request.Method, path) {
			c.Next()
			return
		}
		headers := c.Request.Header.Values("Authorization")
		shared := path == "/api/v1/runs/:runId" || path == "/api/v1/runs/:runId/events" || path == "/api/v1/runs/:runId/cancel"
		if path == "/api/v1/public/ai/search" || shared && len(headers) > 0 {
			anonymousRequest(c, public, headers)
			return
		}
		if len(headers) > 0 {
			authProblem(c, http.StatusUnauthorized, "不接受该认证凭据")
			return
		}
		if c.Request.Method != http.MethodGet && !sameOriginWrite(c.Request, origin) {
			authProblem(c, http.StatusForbidden, "请求来源或防跨站请求标记无效")
			return
		}
		// 退出不能依赖内省成功，否则 Redis 故障时浏览器无法继续单点退出。
		if path == "/api/v1/auth/logout" {
			c.Next()
			return
		}
		cookie := currentSession(c.Request)
		if cookie == nil {
			authProblem(c, http.StatusUnauthorized, "需要登录")
			return
		}
		p, err := service.Authenticate(c.Request.Context(), cookie.Value)
		if errors.Is(err, auth.ErrNoSession) {
			writeCookie(c, cookie.Name, "", -1)
			authProblem(c, http.StatusUnauthorized, "登录会话已失效")
			return
		}
		if err != nil {
			authProblem(c, http.StatusServiceUnavailable, "登录会话暂不可用")
			return
		}
		ctx := auth.WithPrincipal(c.Request.Context(), p)
		c.Request = c.Request.WithContext(observability.WithBlogUser(ctx, p.UserID.String()))
		c.Header("Cache-Control", "no-store")
		// 换号后旧页仍可能携带新 Cookie。预期用户只作比对，恢复会话时不要求页面已知身份。
		expected := c.Request.Header.Values("X-Expected-User-Id")
		if !authRoute && (len(expected) != 1 || expected[0] != p.UserID.String()) {
			authProblem(c, http.StatusForbidden, "无法确认页面用户与当前登录用户一致")
			return
		}
		// 匿名请求已分流。作者的新任务、交互、查询、取消和每次订阅统一检查双权限。
		if (strings.HasPrefix(path, "/api/v1/ai/") || strings.HasPrefix(path, "/api/v1/runs/")) &&
			(!p.Allows(permissions.AiUse) || !p.Allows(permissions.ArticleRead)) {
			authProblem(c, http.StatusForbidden, "需要作者 AI 和管理文章读取权限")
			return
		}
		c.Next()
	}
}

func sameOriginWrite(r *http.Request, origin string) bool {
	origins := r.Header.Values("Origin")
	markers := r.Header.Values("X-CSRF-Protection")
	return len(origins) == 1 && origins[0] == origin && len(markers) == 1 && markers[0] == "1"
}

func anonymousRequest(c *gin.Context, verifier AnonymousVerifier, headers []string) {
	if verifier != nil && len(headers) == 1 {
		parts := strings.Fields(headers[0])
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			if subject, err := verifier.Verify(parts[1]); err == nil {
				ctx := authentication.WithAnonymousSubject(c.Request.Context(), subject)
				c.Request = c.Request.WithContext(ctx)
				c.Next()
				return
			}
		}
	}
	authProblem(c, http.StatusUnauthorized, "匿名搜索凭证无效")
}

func publicRoute(method, path string) bool {
	if method == http.MethodPost {
		return path == "/api/v1/public/ai/session"
	}
	if method != http.MethodGet {
		return false
	}
	switch path {
	case "/api/v1/auth/login", "/api/v1/auth/callback",
		"/api/v1/articles", "/api/v1/articles/:articleId",
		"/api/v1/article-types", "/api/v1/article-types/:articleTypeId",
		"/api/v1/tags", "/api/v1/tags/:tagId", "/media/article-images/:storageKey",
		"/live", "/ready", "/openapi.yaml", "/docs", "/docs/assets/scalar.js":
		return true
	default:
		return false
	}
}

func authProblem(c *gin.Context, status int32, detail string) {
	c.Header("Content-Type", "application/problem+json")
	c.AbortWithStatusJSON(int(status), authProblemBody(c.Request.Context(), c.Request.URL.Path, status, detail))
}

func authProblemBody(ctx context.Context, path string, status int32, detail string) generated.Problem {
	code := "unauthenticated"
	switch status {
	case http.StatusForbidden:
		code = "permission_denied"
	case http.StatusServiceUnavailable:
		code = "service_unavailable"
	}
	return generated.Problem{
		Type: "https://scyg.blog/problems/" + code, Title: detail, Detail: detail, Status: status,
		Instance: path, RequestID: observability.RequestIDFromContext(ctx), Errors: map[string][]string{},
	}
}
