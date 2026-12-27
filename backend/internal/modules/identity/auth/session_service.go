package auth

import (
	"context"
	"errors"

	iam "github.com/PengYuee/SCYG.IAM/sdk/go"
)

func (s *LoginService) refresh(ctx context.Context, token string) (iam.Tokens, error) {
	client, err := s.web(ctx)
	if err != nil {
		return iam.Tokens{}, err
	}
	return client.Refresh(ctx, token)
}

// Authenticate 不复用上次内省结果，也不在会话恢复时创建用户。
func (s *LoginService) Authenticate(ctx context.Context, id string) (Principal, error) {
	client, err := s.web(ctx)
	if err != nil {
		return Principal{}, err
	}
	p, err := s.sessions.Authenticate(ctx, id, client.Introspect)
	if err != nil {
		return Principal{}, err
	}
	if p.ClientID != s.webID {
		return Principal{}, errors.New("登录客户端不匹配")
	}
	local, err := s.users.Lookup(ctx, s.issuer, p.Subject)
	if err != nil {
		return Principal{}, err
	}
	return Principal{UserID: local, Subject: p.Subject, AllPermissions: p.AllPermissions, Permissions: p.Permissions}, nil
}

// End 仅删除指定的本地会话。
func (s *LoginService) End(ctx context.Context, id string) error {
	return s.sessions.Delete(ctx, id)
}

// LogoutURL 由 IAM 根据浏览器的 SSO Cookie 确认退出，不把 ID Token 交给脚本。
func (s *LoginService) LogoutURL(ctx context.Context) (string, error) {
	client, err := s.web(ctx)
	if err != nil {
		return "", err
	}
	return client.LogoutURL("")
}
