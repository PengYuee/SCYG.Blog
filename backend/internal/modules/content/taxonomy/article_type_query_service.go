package taxonomy

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
)

// ArticleTypeSummary is the read-only category data used in article responses.
type ArticleTypeSummary struct {
	// ID identifies the article category.
	ID int64
	// Name is the category's validated display name.
	Name string
	// Image is the optional category image.
	Image *string
}

// GetArticleType reads one non-deleted article type.
func (service *Service) GetArticleType(ctx context.Context, query GetArticleType) (ArticleTypeResult, error) {
	if err := service.authorizer.Authorize(ctx, ActionManageArticleType, content.Resource{Kind: "article_type", ID: query.ID}); err != nil {
		return ArticleTypeResult{}, permission()
	}
	if err := parseID(query.ID, "article_type_id"); err != nil {
		return ArticleTypeResult{}, err
	}
	entity, err := service.repo.findArticleType(ctx, query.ID, false)
	if err != nil {
		return ArticleTypeResult{}, stable(err)
	}
	return articleTypeResult(entity), nil
}

func (service *Service) listArticleTypes(ctx context.Context, query ListArticleTypes) (ArticleTypePage, error) {
	if err := validPage(query.Page, query.PageSize, query.Sort); err != nil {
		return ArticleTypePage{}, err
	}
	items, total, err := service.repo.listArticleTypes(ctx, query.Name, query.Page, query.PageSize, query.Sort)
	if err != nil {
		return ArticleTypePage{}, stable(err)
	}
	return ArticleTypePage{Items: items, Number: query.Page, Size: query.PageSize, TotalItems: total, TotalPages: pageCount(total, query.PageSize)}, nil
}

// ListManageArticleTypes authorizes before querying article classifications.
func (service *Service) ListManageArticleTypes(ctx context.Context, input ListArticleTypes) (ArticleTypePage, error) {
	if err := service.authorizer.Authorize(ctx, ActionManageArticleType, content.Resource{Kind: "article_type"}); err != nil {
		return ArticleTypePage{}, permission()
	}
	return service.listArticleTypes(ctx, input)
}

// ListArticleTypeOptions 允许编辑器选用未在公开文章中出现的分类。
func (service *Service) ListArticleTypeOptions(ctx context.Context, input ListArticleTypes) (ArticleTypePage, error) {
	if err := service.authorizer.Authorize(ctx, ActionSelectTaxonomy, content.Resource{Kind: "article_type"}); err != nil {
		return ArticleTypePage{}, permission()
	}
	return service.listArticleTypes(ctx, input)
}

// GetArticleTypeSummariesInTx reads all requested live categories on the caller's
// snapshot. lock holds shared category locks until a write transaction completes;
// read-only snapshot transactions must pass false.
func (service *Service) GetArticleTypeSummariesInTx(ctx context.Context, tx *gorm.DB, ids []int64, lock bool) ([]ArticleTypeSummary, error) {
	if tx == nil {
		return nil, stable(errors.New("article type summary transaction is nil"))
	}
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if err := parseID(id, "article_type_id"); err != nil {
			return nil, err
		}
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return []ArticleTypeSummary{}, nil
	}
	repo := &Repository{db: tx}
	items, err := repo.articleTypeSummaries(ctx, unique, lock)
	return items, stable(err)
}
