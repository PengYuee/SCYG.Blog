package rest

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
)

// 清单入口不消费浏览器 Cookie，也不接受匿名搜索凭证。
func permissionManifest(check func(context.Context, string) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		headers := c.Request.Header.Values("Authorization")
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(headers) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			authProblem(c, http.StatusUnauthorized, "需要同步机器令牌")
			return
		}
		err := check(c.Request.Context(), parts[1])
		switch {
		case errors.Is(err, auth.ErrNoSession):
			authProblem(c, http.StatusUnauthorized, "同步机器令牌无效")
		case errors.Is(err, auth.ErrDenied):
			authProblem(c, http.StatusForbidden, "无权读取权限清单")
		case err != nil:
			authProblem(c, http.StatusServiceUnavailable, "同步身份验证暂不可用")
		default:
			c.Data(http.StatusOK, "application/json", []byte(permissions.Manifest()))
		}
	}
}
