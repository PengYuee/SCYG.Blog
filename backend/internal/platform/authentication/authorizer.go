package authentication

import (
	"context"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/permissions"
)

// ContextAuthorizer 将内容动作映射为本站权限；资源状态和归属由各业务模块判断。
type ContextAuthorizer struct{}

// Authorize 对未登记动作一律拒绝，包括全权限用户。
func (ContextAuthorizer) Authorize(ctx context.Context, action content.Action, _ content.Resource) error {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return content.ErrPermissionDenied
	}
	var allowed bool
	switch action {
	case article.ActionReadArticle:
		allowed = p.Allows(permissions.ArticleRead)
	case article.ActionCreateArticle:
		allowed = p.Allows(permissions.ArticleCreate)
	case article.ActionReviseArticle:
		allowed = p.Allows(permissions.ArticleEdit)
	case article.ActionPublishArticle:
		allowed = p.Allows(permissions.ArticlePublish)
	case article.ActionArchiveArticle:
		allowed = p.Allows(permissions.ArticleArchive)
	case article.ActionDeleteArticle:
		allowed = p.Allows(permissions.ArticleDelete)
	case taxonomy.ActionManageArticleType, taxonomy.ActionManageTag:
		allowed = p.Allows(permissions.TaxonomyManage)
	case taxonomy.ActionSelectTaxonomy, image.ActionUploadArticleImage, image.ActionDeleteArticleImage:
		allowed = p.Allows(permissions.ArticleCreate) || p.Allows(permissions.ArticleEdit)
	}
	if !allowed {
		return content.ErrPermissionDenied
	}
	return nil
}
