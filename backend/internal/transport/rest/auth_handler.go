package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

// SessionService 提供浏览器登录所需的业务能力，不向传输层返回 IAM 令牌。
type SessionService interface {
	// Begin 保存本站返回页和一次性登录上下文，返回授权地址及浏览器绑定。
	Begin(context.Context, string) (auth.Attempt, error)
	// Complete 消费绑定并核验准入，只有用户关联和本站会话均已保存才返回成功。
	Complete(context.Context, url.Values, string) (auth.CallbackResult, error)
	// Authenticate 只查已有用户关联；仅 ErrNoSession 表示会话失效，其他错误按暂不可用处理。
	Authenticate(context.Context, string) (auth.Principal, error)
	// End 仅删除指定的本站会话，不结束 IAM 单点登录。
	End(context.Context, string) error
	// LogoutURL 返回浏览器继续统一退出的地址，不代表退出已完成。
	LogoutURL(context.Context) (string, error)
}

// ProfileReader 仅补充已确认身份的公开资料。
type ProfileReader interface {
	// Display 按 IAM 主体批量读取展示资料，缺失或暂不可用时返回占位资料。
	Display(context.Context, []string) map[string]user.Profile
}

type loginHandler struct {
	service     SessionService
	profiles    ProfileReader
	settingsURL string
	maxAge      int
}

// 只允许已注册的本站页面。作者页由导航守卫根据恢复后的权限决定是否进入。
var allowedPage = regexp.MustCompile(`^/(?:articles|articles?/[1-9][0-9]*|ai/search(?:/runs/[a-zA-Z0-9_~-]+)?|main|author(?:/(?:articles(?:/new|/[1-9][0-9]*(?:/edit)?)?|taxonomy|ai(?:/runs/[a-zA-Z0-9._~-]+)?))?)?$`)

func returnPage(raw string) string {
	target, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsAny(raw, "\\\r\n\t") || target.RawPath != "" || !allowedPage.MatchString(target.Path) {
		return "/"
	}
	return target.String()
}

// 生成的适配器传入 Gin 上下文。服务使用 HTTP 请求的取消信号和认证主体。
func browserRequest(ctx context.Context) (*gin.Context, context.Context, error) {
	c, ok := ctx.(*gin.Context)
	if !ok || c == nil || c.Request == nil {
		return nil, nil, errors.New("认证请求上下文无效")
	}
	return c, c.Request.Context(), nil
}

// Login 设置一次性浏览器绑定，失败时不启动跳转。
func (h *loginHandler) Login(ctx context.Context, req generated.LoginRequestObject) (generated.LoginResponseObject, error) {
	c, request, err := browserRequest(ctx)
	if err != nil {
		return nil, err
	}
	page := "/"
	if req.Params.ReturnTo != nil {
		page = returnPage(*req.Params.ReturnTo)
	}
	return h.startLogin(request, c, page), nil
}

func (h *loginHandler) startLogin(ctx context.Context, c *gin.Context, page string) generated.LoginResponseObject {
	attempt, err := h.service.Begin(ctx, page)
	if err != nil {
		problem := authProblemBody(ctx, c.Request.URL.Path, http.StatusServiceUnavailable, "统一登录暂不可用")
		return generated.Login503ApplicationProblemPlusJSONResponse{
			AuthUnavailableApplicationProblemPlusJSONResponse: generated.AuthUnavailableApplicationProblemPlusJSONResponse(problem),
		}
	}
	writeCookie(c, pendingName(attempt.State), attempt.Binding, int(auth.PendingTTL/time.Second))
	return generated.Login303Response{Headers: generated.Login303ResponseHeaders{Location: attempt.Location}}
}

func callbackRedirect(location string) generated.AuthCallback303Response {
	return generated.AuthCallback303Response{Headers: generated.AuthCallback303ResponseHeaders{Location: location}}
}

func callbackFailure(ctx context.Context, c *gin.Context, stage, result string) generated.AuthCallback303Response {
	c.Request = c.Request.WithContext(observability.WithLoginFailure(ctx, stage, result))
	return callbackRedirect("/login?error=" + result)
}

// AuthCallback 只在回调关联、换码、准入和本地会话全部完成后安装 Cookie。
func (h *loginHandler) AuthCallback(ctx context.Context, _ generated.AuthCallbackRequestObject) (generated.AuthCallbackResponseObject, error) {
	c, request, err := browserRequest(ctx)
	if err != nil {
		return nil, err
	}
	return h.completeLogin(request, c), nil
}

// 已识别的回调失败也以 303 返回登录页，不交给通用的 500 处理器。
func (h *loginHandler) completeLogin(ctx context.Context, c *gin.Context) generated.AuthCallback303Response {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(query["state"]) != 1 || query.Get("state") == "" {
		return callbackFailure(ctx, c, "callback_query", "invalid")
	}
	name := pendingName(query.Get("state"))
	cookie, err := c.Request.Cookie(name)
	if err != nil || cookie.Value == "" {
		return callbackFailure(ctx, c, "callback_binding", "invalid")
	}
	writeCookie(c, name, "", -1)
	result, err := h.service.Complete(ctx, query, cookie.Value)
	switch {
	case errors.Is(err, auth.ErrInvalidCallback):
		return callbackFailure(ctx, c, "callback_complete", "invalid")
	case errors.Is(err, auth.ErrDenied):
		return callbackFailure(ctx, c, "callback_complete", "denied")
	case errors.Is(err, auth.ErrExchangeFailed):
		return callbackFailure(ctx, c, "callback_complete", "exchange")
	case err != nil:
		return callbackFailure(ctx, c, "callback_complete", "unavailable")
	}
	if err := h.endLocal(ctx, c.Request); err != nil {
		// 新用户关联和会话已保存，旧会话清理失败不撤销新登录。
		c.Request = c.Request.WithContext(observability.WithLoginFailure(ctx, "old_session_cleanup", "failed"))
	}
	installSession(c, result.SessionID, h.maxAge)
	return callbackRedirect(returnPage(result.ReturnTo))
}

// GetSession 使用本次中间件已认证的主体，不再次内省。
func (h *loginHandler) GetSession(ctx context.Context, _ generated.GetSessionRequestObject) (generated.GetSessionResponseObject, error) {
	_, request, err := browserRequest(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := auth.PrincipalFromContext(request)
	if !ok {
		return nil, auth.ErrNoSession
	}
	profile := h.profiles.Display(request, []string{p.Subject})[p.Subject]
	return generated.GetSession200JSONResponse{
		User:        generated.AuthUser{ID: p.UserID.String(), Nickname: profile.Nickname, AvatarURL: profile.AvatarURL},
		SettingsURL: h.settingsURL, AllPermissions: p.AllPermissions, Permissions: append([]string{}, p.Permissions...),
	}, nil
}

// Logout 清除旧代次并交给浏览器继续退出，不把本地退出当作全局成功。
func (h *loginHandler) Logout(ctx context.Context, _ generated.LogoutRequestObject) (generated.LogoutResponseObject, error) {
	c, request, err := browserRequest(ctx)
	if err != nil {
		return nil, err
	}
	clearSessions(c, true)
	return h.logoutResponse(request, c.Request), nil
}

func (h *loginHandler) logoutResponse(ctx context.Context, r *http.Request) generated.LogoutResponseObject {
	localErr := h.endLocal(ctx, r)
	location, err := h.service.LogoutURL(ctx)
	if err != nil {
		problem := authProblemBody(ctx, r.URL.Path, http.StatusServiceUnavailable, "已清除本站凭证，未能发起统一退出")
		return generated.Logout503ApplicationProblemPlusJSONResponse(problem)
	}
	if localErr != nil {
		// Redis 删除未确认，仍须引导浏览器结束 IAM 会话。
		return generated.Logout503JSONResponse{LogoutURL: location}
	}
	return generated.Logout200JSONResponse{LogoutURL: location}
}

func (h *loginHandler) endLocal(ctx context.Context, r *http.Request) error {
	if cookie := currentSession(r); cookie != nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := h.service.End(ctx, cookie.Value); err != nil {
			return errors.New("本站旧会话删除失败")
		}
	}
	return nil
}
