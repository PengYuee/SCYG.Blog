//go:build e2e

package e2e_test

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest"
)

const (
	e2eAuthor        = "0123456789abcdef0123456789abcdef"
	e2eEditor        = "fedcba9876543210fedcba9876543210"
	authorSubject    = "ab445d85-7348-4f6f-9c91-e2cb0d74e7fb"
	editorSubject    = "ae21f5e6-2cb2-470f-937d-8d09daa91d5b"
	fullSession      = "full"
	ordinarySession  = "ordinary"
	creatorSession   = "creator"
	editorSession    = "editor"
	publisherSession = "publisher"
)

type fixtureSession struct {
	rest.SessionService
	h *harness
}

// Authenticate 只替代外部会话查询，不绕开生产 Cookie 选择或动作授权。
func (s fixtureSession) Authenticate(_ context.Context, id string) (auth.Principal, error) {
	p, err := fixturePrincipal(id)
	if err == nil {
		s.h.verified.Add(1)
	}
	return p, err
}

func fixturePrincipal(id string) (auth.Principal, error) {
	p := auth.Principal{UserID: e2eAuthor, Subject: authorSubject}
	switch id {
	case fullSession:
		p.AllPermissions = true
	case ordinarySession:
		// 已获准登录，无业务权限。
	case creatorSession:
		p.Permissions = []string{permissions.ArticleCreate}
	case editorSession:
		p.UserID, p.Subject = e2eEditor, editorSubject
		p.Permissions = []string{permissions.ArticleRead, permissions.ArticleEdit}
	case publisherSession:
		p.UserID, p.Subject = e2eEditor, editorSubject
		p.Permissions = []string{permissions.ArticlePublish}
	default:
		return auth.Principal{}, auth.ErrNoSession
	}
	return p, nil
}

// Display 提供当前账号的 IAM 公开资料。
func (fixtureSession) Display(_ context.Context, _ []string) map[string]user.Profile {
	return map[string]user.Profile{
		authorSubject: {Nickname: "原作者", AvatarURL: "https://iam.example.test/author.png"},
		editorSubject: {Nickname: "编辑者"},
	}
}

// DisplayLocal 只返回实际请求的本站用户资料，避免掩盖错误的署名 ID。
func (s fixtureSession) DisplayLocal(ctx context.Context, ids []string) map[string]user.Profile {
	profiles := s.Display(ctx, nil)
	result := make(map[string]user.Profile, len(ids))
	for _, id := range ids {
		switch id {
		case e2eAuthor:
			result[id] = profiles[authorSubject]
		case e2eEditor:
			result[id] = profiles[editorSubject]
		}
	}
	return result
}

func (h *harness) mountSessionFixture(o rest.Options) (func(*gin.Engine) error, error) {
	session := fixtureSession{o.Login, h}
	o.Login, o.Profiles = session, session
	return rest.New(o)
}
