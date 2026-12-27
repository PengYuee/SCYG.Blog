package auth

import (
	"context"
	"slices"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

// Principal is the authenticated identity carried by a request context.
type Principal struct {
	// UserID 是业务数据使用的稳定本地标识。
	UserID user.ID
	// Subject 仅用于关联本次已验证身份的展示资料。
	Subject string
	// Permissions 与 AllPermissions 来自本次内省，不写入本地用户。
	Permissions    []string
	AllPermissions bool
}

type principalContextKey struct{}

// Allows 只匹配完整权限编码；全权限不替代身份、资源归属和状态检查。
func (p Principal) Allows(code string) bool {
	return p.UserID.String() != "" && code != "" && (p.AllPermissions || slices.Contains(p.Permissions, code))
}

// WithPrincipal returns a context carrying an authenticated principal.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

// PrincipalFromContext returns the authenticated principal, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	return principal, ok
}
