package content

import (
	"context"

	generated "github.com/PengYuee/SCYG.Blog/backend/internal/generated/openapi"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
)

// ListArticleTypeOptions 仅向编辑器返回分类标识和名称。
func (handler *Handler) ListArticleTypeOptions(ctx context.Context, request generated.ListArticleTypeOptionsRequestObject) (generated.ListArticleTypeOptionsResponseObject, error) {
	page, size := pageValues(request.Params.Page, request.Params.PageSize)
	result, err := handler.taxonomy.ListArticleTypeOptions(requestContext(ctx), taxonomy.ListArticleTypes{Page: page, PageSize: size, Sort: "-createdAt"})
	if err != nil {
		return nil, err
	}
	meta, err := pageInfo(result.Number, result.Size, result.TotalItems, result.TotalPages, len(result.Items))
	if err != nil {
		return nil, err
	}
	items := make([]generated.TaxonomyOption, len(result.Items))
	for i, item := range result.Items {
		items[i] = generated.TaxonomyOption{ID: item.ID, Name: item.Name}
	}
	return generated.ListArticleTypeOptions200JSONResponse{Items: items, Page: meta}, nil
}

// ListTagOptions 仅向编辑器返回标签标识和名称。
func (handler *Handler) ListTagOptions(ctx context.Context, request generated.ListTagOptionsRequestObject) (generated.ListTagOptionsResponseObject, error) {
	page, size := pageValues(request.Params.Page, request.Params.PageSize)
	result, err := handler.taxonomy.ListTagOptions(requestContext(ctx), taxonomy.ListTags{Page: page, PageSize: size, Sort: "-createdAt"})
	if err != nil {
		return nil, err
	}
	meta, err := pageInfo(result.Number, result.Size, result.TotalItems, result.TotalPages, len(result.Items))
	if err != nil {
		return nil, err
	}
	items := make([]generated.TaxonomyOption, len(result.Items))
	for i, item := range result.Items {
		items[i] = generated.TaxonomyOption{ID: item.ID, Name: item.Name}
	}
	return generated.ListTagOptions200JSONResponse{Items: items, Page: meta}, nil
}
