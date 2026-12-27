package authentication

import (
	"context"
	"testing"

	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

func TestContextCurrentAuthor_readsPrincipalSubject(t *testing.T) {
	principal := identityauth.Principal{}
	principal.UserID, _ = identityauthTestID()
	ctx := identityauth.WithPrincipal(context.Background(), principal)
	author, err := (ContextCurrentAuthor{}).CurrentAuthor(ctx)
	if err != nil || author.String() != principal.UserID.String() {
		t.Fatalf("author=%s err=%v", author.String(), err)
	}
}

func TestContextCurrentAuthor_requiresFormalPrincipal(t *testing.T) {
	for _, ctx := range []context.Context{t.Context(), WithAnonymousSubject(t.Context(), "anonymous:ec137eae-d572-4660-8f2c-9dc977b1f659")} {
		if _, err := (ContextCurrentAuthor{}).CurrentAuthor(ctx); err == nil {
			t.Fatal("未登录或匿名搜索不能提供文章作者")
		}
	}
}

func identityauthTestID() (user.ID, error) {
	return user.ParseID("00000000000000000000000000000001")
}
