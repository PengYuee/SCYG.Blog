package auth_test

import (
	"errors"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

// TestSyncIntrospection 经发布版 SDK 验证真实机器声明，不能借用个人全权限或其他机器令牌。
func TestSyncIntrospection(t *testing.T) {
	f := newLoginFixture(t)
	f.claims["all_permissions"] = true
	f.claims["scope"] = "permissions.read"
	if err := f.service.CheckPermissionSync(t.Context(), "opaque"); !errors.Is(err, auth.ErrDenied) {
		t.Fatalf("个人令牌不能同步：%v", err)
	}
	for _, tc := range []struct {
		name, client, audience, scope string
		active                        bool
		want                          error
	}{
		{"同步身份", "iam-sync", "blog-api", "permissions.read", true, nil},
		{"其他机器", "blog-service", "blog-api", "permissions.read", true, auth.ErrDenied},
		{"其他用途", "iam-sync", "blog-api", "profiles.read", true, auth.ErrDenied},
		{"混合用途", "iam-sync", "blog-api", "permissions.read profiles.read", true, auth.ErrDenied},
		{"已失效", "iam-sync", "blog-api", "permissions.read", false, auth.ErrNoSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.claims = map[string]any{
				"iss": testIssuer, "sub": tc.client, "client_id": tc.client, "aud": tc.audience,
				"token_type": "Bearer", "scope": tc.scope, "active": tc.active,
			}
			if err := f.service.CheckPermissionSync(t.Context(), "opaque"); !errors.Is(err, tc.want) {
				t.Fatalf("同步结果=%v，期望 %v", err, tc.want)
			}
		})
	}
	f.claims = map[string]any{
		"iss": testIssuer, "sub": "iam-sync", "client_id": "iam-sync", "aud": "other-api",
		"token_type": "Bearer", "scope": "permissions.read", "active": true,
	}
	if err := f.service.CheckPermissionSync(t.Context(), "opaque"); err == nil {
		t.Fatal("不能接受签发给其他应用的令牌")
	}
	if f.users.resolves != 0 || len(f.store.values) != 0 {
		t.Fatal("机器调用不应创建本地用户或会话")
	}
}
