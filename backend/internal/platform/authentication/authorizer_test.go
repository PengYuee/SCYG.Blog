package authentication

import (
	"errors"
	"slices"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

// TestContentGrantsAreIndependent 任何单项授权都不能隐含其他文章动作或字典维护。
func TestContentGrantsAreIndependent(t *testing.T) {
	id, err := identityauthTestID()
	if err != nil {
		t.Fatal(err)
	}
	policy := ContextAuthorizer{}
	for _, tc := range []struct {
		action content.Action
		grants []string
	}{
		{article.ActionReadArticle, []string{"article.read"}},
		{article.ActionCreateArticle, []string{"article.create"}},
		{article.ActionReviseArticle, []string{"article.edit"}},
		{article.ActionPublishArticle, []string{"article.publish"}},
		{article.ActionArchiveArticle, []string{"article.archive"}},
		{article.ActionDeleteArticle, []string{"article.delete"}},
		{taxonomy.ActionManageArticleType, []string{"taxonomy.manage"}},
		{taxonomy.ActionManageTag, []string{"taxonomy.manage"}},
		{taxonomy.ActionSelectTaxonomy, []string{"article.create", "article.edit"}},
		{image.ActionUploadArticleImage, []string{"article.create", "article.edit"}},
		{image.ActionDeleteArticleImage, []string{"article.create", "article.edit"}},
		{"content.future", nil},
	} {
		t.Run(string(tc.action), func(t *testing.T) {
			check := func(p auth.Principal, want bool) {
				t.Helper()
				err := policy.Authorize(auth.WithPrincipal(t.Context(), p), tc.action, content.Resource{})
				if (want && err != nil) || (!want && !errors.Is(err, content.ErrPermissionDenied)) {
					t.Errorf("权限=%v 全权限=%v 预期放行=%v，实际错误=%v", p.Permissions, p.AllPermissions, want, err)
				}
			}
			check(auth.Principal{UserID: id}, false)
			check(auth.Principal{AllPermissions: true}, false)
			check(auth.Principal{UserID: id, AllPermissions: true}, len(tc.grants) != 0)
			for _, code := range []string{"article.read", "article.create", "article.edit", "article.publish", "article.archive", "article.delete", "taxonomy.manage", "ai.use", "article.edit_own"} {
				check(auth.Principal{UserID: id, Permissions: []string{code}}, slices.Contains(tc.grants, code))
			}
		})
	}
}
