package blogcontent

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	blogv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/blog/v1"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
)

// ArticleIndexSource exposes trusted indexing capabilities without user impersonation.
type ArticleIndexSource interface {
	GetIndexSource(context.Context, int64) (article.IndexSource, error)
	ConfirmIndexed(context.Context, int64, uint64) (article.IndexSource, error)
}

type articleIndexServer struct {
	blogv1.UnimplementedArticleIndexSourceServiceServer
	source ArticleIndexSource
}

// RegisterArticleIndexSource registers the distinct trusted service on the internal server.
func RegisterArticleIndexSource(server *grpc.Server, source ArticleIndexSource) error {
	if server == nil || source == nil {
		return errors.New("article index source dependencies are incomplete")
	}
	blogv1.RegisterArticleIndexSourceServiceServer(server, &articleIndexServer{source: source})
	return nil
}

func (server *articleIndexServer) GetArticleIndexSource(ctx context.Context, request *blogv1.GetArticleIndexSourceRequest) (*blogv1.GetArticleIndexSourceResponse, error) {
	if request == nil || request.ArticleId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "positive article_id required")
	}
	value, err := server.source.GetIndexSource(ctx, request.ArticleId)
	if err != nil {
		return nil, rpcError(err)
	}
	source := &blogv1.ArticleIndexSource{ArticleId: value.ArticleID, Version: value.Version, IndexedVersion: value.IndexedVersion, IsDeleted: value.IsDeleted}
	if !value.IsDeleted {
		state, err := wireStatus(value.Status)
		if err != nil {
			return nil, err
		}
		source.Title, source.Digest, source.Content, source.Status = value.Title, value.Digest, value.Content, state
		source.ArticleTypeId, source.TagIds = value.ArticleTypeID, value.TagIDs
	}
	return &blogv1.GetArticleIndexSourceResponse{Source: source}, nil
}

func (server *articleIndexServer) ConfirmArticleIndexed(ctx context.Context, request *blogv1.ConfirmArticleIndexedRequest) (*blogv1.ConfirmArticleIndexedResponse, error) {
	if request == nil || request.ArticleId <= 0 || request.Version == 0 {
		return nil, status.Error(codes.InvalidArgument, "positive article_id and version required")
	}
	value, err := server.source.ConfirmIndexed(ctx, request.ArticleId, request.Version)
	if err != nil {
		return nil, rpcError(err)
	}
	return &blogv1.ConfirmArticleIndexedResponse{ArticleId: value.ArticleID, Version: value.Version, IndexedVersion: value.IndexedVersion}, nil
}
