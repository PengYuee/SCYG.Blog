package blogcontent

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	blogv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/blog/v1"
)

// 保留既有 RPC 契约。受托读取不允许写入，也不允许凭旧操作标识回放结果。
func writeDenied() error {
	return status.Error(codes.PermissionDenied, "agent write access is unavailable")
}

// CreateArticle 拒绝通过 Agent 创建文章。
func (*Server) CreateArticle(context.Context, *blogv1.CreateArticleRequest) (*blogv1.CreateArticleResponse, error) {
	return nil, writeDenied()
}

// UpdateArticle 拒绝通过 Agent 修订文章。
func (*Server) UpdateArticle(context.Context, *blogv1.UpdateArticleRequest) (*blogv1.UpdateArticleResponse, error) {
	return nil, writeDenied()
}

// PublishArticle 拒绝通过 Agent 发布文章。
func (*Server) PublishArticle(context.Context, *blogv1.PublishArticleRequest) (*blogv1.PublishArticleResponse, error) {
	return nil, writeDenied()
}

// ArchiveArticle 拒绝通过 Agent 归档文章。
func (*Server) ArchiveArticle(context.Context, *blogv1.ArchiveArticleRequest) (*blogv1.ArchiveArticleResponse, error) {
	return nil, writeDenied()
}
