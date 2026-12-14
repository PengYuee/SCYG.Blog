package taxonomy

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm/clause"
)

type articleTypeProjectionRow struct {
	ID        int64      `gorm:"column:id"`
	Name      string     `gorm:"column:name"`
	Image     *string    `gorm:"column:image"`
	Meun      int32      `gorm:"column:meun"`
	Version   int64      `gorm:"column:version"`
	CreatedAt time.Time  `gorm:"column:created_at"`
	UpdatedAt *time.Time `gorm:"column:updated_at"`
}

func (repo *Repository) listArticleTypes(ctx context.Context, name string, page, size int, sortKey string) ([]ArticleTypeResult, int64, error) {
	order, err := taxonomyOrder(sortKey)
	if err != nil {
		return nil, 0, err
	}
	query := repo.db.WithContext(ctx).Table("article_types").Where("is_deleted = false")
	if value := strings.TrimSpace(name); value != "" {
		query = query.Where("name ILIKE ?", "%"+value+"%")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, translateDatabase(err)
	}
	var rows []articleTypeProjectionRow
	columns := "id, name, image, meun, version, created_at, updated_at"
	if err := query.Select(columns).Order(order).Limit(size).Offset((page - 1) * size).Scan(&rows).Error; err != nil {
		return nil, 0, translateDatabase(err)
	}
	items := make([]ArticleTypeResult, len(rows))
	for i, row := range rows {
		items[i], err = articleTypeResultFromProjection(row)
		if err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

type articleTypeSummaryRow struct {
	ID    int64   `gorm:"column:id"`
	Name  string  `gorm:"column:name"`
	Image *string `gorm:"column:image"`
}

func (repo *Repository) articleTypeSummaries(ctx context.Context, ids []int64, lock bool) ([]ArticleTypeSummary, error) {
	var rows []articleTypeSummaryRow
	query := repo.db.WithContext(ctx).Table("article_types").Select("id, name, image").Where("id IN ? AND is_deleted = false", ids).Order("id")
	if lock {
		query = query.Clauses(clause.Locking{Strength: "SHARE"})
	}
	if err := query.Scan(&rows).Error; err != nil {
		return nil, translateDatabase(err)
	}
	if len(rows) != len(ids) {
		return nil, notFound("article_type")
	}
	items := make([]ArticleTypeSummary, len(rows))
	for index, row := range rows {
		name, err := parseName(row.Name)
		if err != nil {
			return nil, ErrInvalidData
		}
		image, err := parseImage(row.Image)
		if err != nil {
			return nil, ErrInvalidData
		}
		items[index] = ArticleTypeSummary{ID: row.ID, Name: name, Image: image}
	}
	return items, nil
}
