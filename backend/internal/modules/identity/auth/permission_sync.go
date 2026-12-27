package auth

import "context"

// CheckPermissionSync 只接受面向本站 API 的清单同步机器令牌，不建立用户会话。
func (s *LoginService) CheckPermissionSync(ctx context.Context, token string) error {
	client, err := s.web(ctx)
	if err != nil {
		return err
	}
	principal, err := client.Introspect(ctx, token)
	if err != nil {
		return err
	}
	if !principal.Active {
		return ErrNoSession
	}
	if !principal.CanSync("iam-sync", "permissions.read") {
		return ErrDenied
	}
	return nil
}
