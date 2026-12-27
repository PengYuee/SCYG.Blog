package taxonomy

import (
	"context"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
)

// GetTag reads one non-deleted tag.
func (service *Service) GetTag(ctx context.Context, query GetTag) (TagResult, error) {
	if err := service.authorizer.Authorize(ctx, ActionManageTag, content.Resource{Kind: "tag", ID: query.ID}); err != nil {
		return TagResult{}, permission()
	}
	if err := parseID(query.ID, "tag_id"); err != nil {
		return TagResult{}, err
	}
	entity, err := service.repo.findTag(ctx, query.ID, false)
	if err != nil {
		return TagResult{}, stable(err)
	}
	return tagResult(entity), nil
}

func (service *Service) listTags(ctx context.Context, query ListTags) (TagPage, error) {
	if err := validPage(query.Page, query.PageSize, query.Sort); err != nil {
		return TagPage{}, err
	}
	items, total, err := service.repo.listTags(ctx, query.Name, query.Page, query.PageSize, query.Sort)
	if err != nil {
		return TagPage{}, stable(err)
	}
	return TagPage{Items: items, Number: query.Page, Size: query.PageSize, TotalItems: total, TotalPages: pageCount(total, query.PageSize)}, nil
}

// ListManageTags authorizes management access before executing a paginated query.
func (service *Service) ListManageTags(ctx context.Context, input ListTags) (TagPage, error) {
	if err := service.authorizer.Authorize(ctx, ActionManageTag, content.Resource{Kind: "tag"}); err != nil {
		return TagPage{}, permission()
	}
	return service.listTags(ctx, input)
}

// ListTagOptions 允许编辑器选用未在公开文章中出现的标签。
func (service *Service) ListTagOptions(ctx context.Context, input ListTags) (TagPage, error) {
	if err := service.authorizer.Authorize(ctx, ActionSelectTaxonomy, content.Resource{Kind: "tag"}); err != nil {
		return TagPage{}, permission()
	}
	return service.listTags(ctx, input)
}

// TagsByIDs resolves only the tags linked by a bounded article projection.
// The caller must already have authorized access to that article projection.
func (service *Service) TagsByIDs(ctx context.Context, ids []int64) ([]TagResult, error) {
	return service.repo.tagsByIDs(ctx, ids)
}
