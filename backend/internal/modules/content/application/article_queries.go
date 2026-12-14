package application

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/taxonomy"
)

// ArticleQueries reads articles and their categories from one snapshot.
type ArticleQueries struct {
	db       *gorm.DB
	articles *article.Service
	taxonomy *taxonomy.Service
}

// NewArticleQueries constructs the public and management read paths.
func NewArticleQueries(db *gorm.DB, articles *article.Service, categories *taxonomy.Service) (*ArticleQueries, error) {
	if db == nil || articles == nil || categories == nil {
		return nil, errors.New("article query dependencies are nil")
	}
	return &ArticleQueries{db: db, articles: articles, taxonomy: categories}, nil
}

// Get reads a published article and its category in one repeatable-read snapshot.
func (workflow *ArticleQueries) Get(ctx context.Context, input article.Get) (article.Result, error) {
	return workflow.get(ctx, input, false)
}

// GetManage authorizes and reads an article/category management snapshot.
func (workflow *ArticleQueries) GetManage(ctx context.Context, input article.Get) (article.Result, error) {
	return workflow.get(ctx, input, true)
}

func (workflow *ArticleQueries) get(ctx context.Context, input article.Get, management bool) (article.Result, error) {
	var out article.Result
	err := workflow.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if management {
			out, err = workflow.articles.GetManageInTx(ctx, tx, input)
		} else {
			out, err = workflow.articles.GetInTx(ctx, tx, input)
		}
		if err != nil {
			return err
		}
		out, err = withCategory(ctx, tx, workflow.taxonomy, out, false)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return article.Result{}, stable(err)
	}
	return out, nil
}

// List reads a published page and category summaries in one database snapshot.
func (workflow *ArticleQueries) List(ctx context.Context, input article.List) (article.Page, error) {
	return workflow.list(ctx, input, false)
}

// ListManage authorizes and reads a management page/category snapshot.
func (workflow *ArticleQueries) ListManage(ctx context.Context, input article.List) (article.Page, error) {
	return workflow.list(ctx, input, true)
}

func (workflow *ArticleQueries) list(ctx context.Context, input article.List, management bool) (article.Page, error) {
	var out article.Page
	err := workflow.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if management {
			out, err = workflow.articles.ListManageInTx(ctx, tx, input)
		} else {
			out, err = workflow.articles.ListInTx(ctx, tx, input)
		}
		if err != nil {
			return err
		}
		return attachCategories(ctx, tx, workflow.taxonomy, out.Items, false)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return article.Page{}, stable(err)
	}
	return out, nil
}

// A write locks the category until commit; reads use the caller's snapshot.
func withCategory(ctx context.Context, tx *gorm.DB, service *taxonomy.Service, item article.Result, lock bool) (article.Result, error) {
	items := []article.Result{item}
	err := attachCategories(ctx, tx, service, items, lock)
	return items[0], err
}

func attachCategories(ctx context.Context, tx *gorm.DB, service *taxonomy.Service, items []article.Result, lock bool) error {
	ids := make([]int64, len(items))
	for index, item := range items {
		ids[index] = item.ArticleTypeID
	}
	categories, err := service.GetArticleTypeSummariesInTx(ctx, tx, ids, lock)
	if err != nil {
		return &Error{Code: "internal", Cause: err}
	}
	byID := make(map[int64]taxonomy.ArticleTypeSummary, len(categories))
	for _, category := range categories {
		byID[category.ID] = category
	}
	for index := range items {
		category, exists := byID[items[index].ArticleTypeID]
		if !exists {
			return errors.New("article response category is missing")
		}
		items[index].ArticleTypeName = category.Name
		items[index].ArticleTypeImage = category.Image
	}
	return nil
}
