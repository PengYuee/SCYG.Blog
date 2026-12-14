package application

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
)

// ArticleCommands commits article changes only when the category can be returned.
type ArticleCommands struct {
	db       *gorm.DB
	articles *article.Service
	taxonomy *taxonomy.Service
	images   *ArticleImages
}

// NewArticleCommands constructs the write path for category-bearing results.
func NewArticleCommands(db *gorm.DB, articles *article.Service, categories *taxonomy.Service, images *ArticleImages) (*ArticleCommands, error) {
	if db == nil || articles == nil || categories == nil || images == nil {
		return nil, errors.New("article command dependencies are nil")
	}
	return &ArticleCommands{db: db, articles: articles, taxonomy: categories, images: images}, nil
}

// Create checks blobs before opening the write transaction.
func (workflow *ArticleCommands) Create(ctx context.Context, input article.Create) (article.Result, error) {
	prepared, err := workflow.images.PrepareCreate(ctx, input)
	if err != nil {
		return article.Result{}, stable(err)
	}
	return workflow.write(ctx, func(tx *gorm.DB) (article.Result, error) {
		return workflow.images.CreateInTx(ctx, tx, prepared)
	})
}

// Patch saves the prepared article and replaces its image references together.
func (workflow *ArticleCommands) Patch(ctx context.Context, input article.Patch) (article.Result, error) {
	prepared, err := workflow.images.PreparePatch(ctx, input)
	if err != nil {
		return article.Result{}, stable(err)
	}
	return workflow.write(ctx, func(tx *gorm.DB) (article.Result, error) {
		return workflow.images.PatchInTx(ctx, tx, prepared)
	})
}

// Publish returns the published version with its category.
func (workflow *ArticleCommands) Publish(ctx context.Context, input article.Publish) (article.Result, error) {
	return workflow.write(ctx, func(tx *gorm.DB) (article.Result, error) {
		return workflow.articles.PublishInTx(ctx, tx, input)
	})
}

// Archive returns the archived version with its category.
func (workflow *ArticleCommands) Archive(ctx context.Context, input article.Archive) (article.Result, error) {
	return workflow.write(ctx, func(tx *gorm.DB) (article.Result, error) {
		return workflow.articles.ArchiveInTx(ctx, tx, input)
	})
}

func (workflow *ArticleCommands) write(ctx context.Context, change func(*gorm.DB) (article.Result, error)) (article.Result, error) {
	var out article.Result
	err := workflow.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		item, err := change(tx)
		if err != nil {
			return err
		}
		out, err = withCategory(ctx, tx, workflow.taxonomy, item, true)
		return err
	})
	if err != nil {
		return article.Result{}, stable(err)
	}
	workflow.articles.NotifyCommitted(ctx, out)
	return out, nil
}
