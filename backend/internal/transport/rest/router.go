// Package rest 组合当前 REST 传输、健康检查与离线文档路由。
package rest

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest/apidocs"
	contentrest "github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest/content"
)

// Options 是当前 REST 传输所需的显式能力依赖。
type Options struct {
	ArticleQueries  contentrest.ArticleQueryService
	ArticleCommands contentrest.ArticleCommandService
	ArticleDeleter  contentrest.ArticleDeleteService
	Taxonomy        contentrest.TaxonomyService
	Images          contentrest.ArticleImageService
	ImagePolicy     image.Policy
	Health          *observability.Health
	DocsEnabled     bool
	// Login 负责本站会话。
	Login SessionService
	// CheckPermissionSync 独立验证 IAM 内网同步调用。
	CheckPermissionSync func(context.Context, string) error
	// Profiles 只补充展示资料。
	Profiles interface {
		ProfileReader
		contentrest.ArticleProfileReader
	}
	// Origin 是浏览器访问 Blog 的可信 HTTPS 源。
	Origin string
	// SettingsURL 是 IAM 个人设置入口。
	SettingsURL string
	// MaxAge 限制浏览器会话的最长有效期。
	MaxAge time.Duration
	// Agent is nil when the integration is disabled.
	Agent *AgentOptions
}

// New constructs the REST route mount with explicit health, login, and token capabilities.
func New(options Options) (func(*gin.Engine) error, error) {
	handler, err := contentrest.NewHandler(options.ArticleQueries, options.ArticleCommands, options.ArticleDeleter, options.Taxonomy, options.Images, options.ImagePolicy, options.Profiles)
	if err != nil {
		return nil, err
	}
	if options.Login == nil || options.Profiles == nil || options.Origin == "" || options.MaxAge < time.Second {
		return nil, errors.New("登录服务配置无效")
	}
	loginHandler := &loginHandler{service: options.Login, profiles: options.Profiles, settingsURL: options.SettingsURL, maxAge: int(options.MaxAge / time.Second)}
	if options.Health == nil {
		return nil, errors.New("健康检查为空")
	}
	return func(engine *gin.Engine) error {
		var public AnonymousVerifier
		if options.Agent != nil && options.Agent.Public != nil {
			public = options.Agent.Public.Tokens
		} else {
			// 关闭的操作沿用真实路由，在浏览器认证前终止，不接管其他未匹配请求。
			disabled := engine.Group("", func(ctx *gin.Context) {
				WriteAgentProblem(ctx, http.StatusNotFound, "该 AI 功能未启用", "")
			})
			agentHandler{}.registerPublic(disabled)
			if options.Agent == nil {
				agentHandler{}.register(disabled)
			}
		}
		// 先注册独立的机器入口，不进入浏览器会话和匿名凭证分流。
		if options.CheckPermissionSync != nil {
			engine.GET("/internal/iam/permissions", permissionManifest(options.CheckPermissionSync))
		}
		engine.Use(authenticate(options.Login, public, options.Origin))
		// 契约校验仅作用于生成路由，避免文档和健康端点被 OpenAPI 内容契约拦截。
		generatedRoutes := engine.Group("")
		if registerErr := handler.Register(generatedRoutes, loginHandler); registerErr != nil {
			return registerErr
		}
		if options.Agent != nil {
			if options.Agent.Client == nil || options.Agent.ReadyTimeout <= 0 || options.Agent.IdleTimeout <= 0 {
				return errors.New("agent 配置无效")
			}
			if options.Agent.Public != nil && (options.Agent.Public.Tokens == nil || options.Agent.Public.Control == nil) {
				return errors.New("public search 配置无效")
			}
			agentHandler{*options.Agent}.register(engine)
		}
		engine.GET("/live", func(ctx *gin.Context) { ctx.JSON(http.StatusOK, gin.H{"message": "服务存活"}) })
		engine.GET("/ready", func(ctx *gin.Context) {
			ready, readyErr := options.Health.Ready(ctx.Request.Context())
			if !ready || readyErr != nil {
				ctx.JSON(http.StatusServiceUnavailable, gin.H{"message": "服务尚未就绪"})
				return
			}
			ctx.JSON(http.StatusOK, gin.H{"message": "服务已就绪"})
		})
		return apidocs.Mount(engine, options.DocsEnabled)
	}, nil
}
