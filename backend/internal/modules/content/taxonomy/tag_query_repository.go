package taxonomy

import (
	"context"
	"strings"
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
	query := repo.db.WithContext(ctx).Table("tags").Where("is_deleted = false")
	if value := strings.TrimSpace(name); value != "" {
		query = query.Where("name ILIKE ?", "%"+value+"%")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, translateDatabase(err)
	}
	var rows []tagProjectionRow
	columns := "id, name, version, created_at, updated_at"
	if err := query.Select(columns).Order(order).Limit(size).Offset((page - 1) * size).Scan(&rows).Error; err != nil {
		return nil, 0, translateDatabase(err)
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
