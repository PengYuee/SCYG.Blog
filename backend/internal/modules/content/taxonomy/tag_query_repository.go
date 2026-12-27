package taxonomy

import (
	"context"
	"time"
)

type tagProjectionRow struct {
	ID        int64      `gorm:"column:id"`
	Name      string     `gorm:"column:name"`
	Version   int64      `gorm:"column:version"`
	CreatedAt time.Time  `gorm:"column:created_at"`
	UpdatedAt *time.Time `gorm:"column:updated_at"`
}

func (repo *Repository) listTags(ctx context.Context, name string, page, size int, sortKey string) ([]TagResult, int64, error) {
	order, err := taxonomyOrder(sortKey)
	if err != nil {
		return nil, 0, err
	}
	var rows []tagProjectionRow
	columns := "id, name, version, created_at, updated_at"
	total, err := repo.readPage(ctx, "tags", columns, name, order, page, size, &rows)
	if err != nil {
		return nil, 0, err
	}
	items, err := tagResults(rows)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (repo *Repository) tagsByIDs(ctx context.Context, ids []int64) ([]TagResult, error) {
	if len(ids) == 0 {
		return []TagResult{}, nil
	}
	var rows []tagProjectionRow
	if err := repo.db.WithContext(ctx).Table("tags").Select("id, name, version, created_at, updated_at").Where("id IN ? AND is_deleted = false", ids).Order("id").Scan(&rows).Error; err != nil {
		return nil, translateDatabase(err)
	}
	items, err := tagResults(rows)
	return items, stable(err)
}
