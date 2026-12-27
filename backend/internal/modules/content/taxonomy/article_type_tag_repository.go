package taxonomy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
)

// Repository is the concrete taxonomy persistence boundary.
type Repository struct{ db *gorm.DB }

// 同一页的总数和列表必须来自同一快照，避免并发增删或发布文章导致条数不符。
func (repo *Repository) withPageSnapshot(ctx context.Context, read func(*gorm.DB) error) error {
	err := repo.db.WithContext(ctx).Transaction(read, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return translateDatabase(err)
}

func (repo *Repository) readPage(ctx context.Context, table, columns, name, order string, page, size int, rows any) (int64, error) {
	var total int64
	err := repo.withPageSnapshot(ctx, func(tx *gorm.DB) error {
		query := tx.Table(table).Where("is_deleted = false")
		if value := strings.TrimSpace(name); value != "" {
			query = query.Where("name ILIKE ?", "%"+value+"%")
		}
		if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			return err
		}
		return query.Select(columns).Order(order).Limit(size).Offset((page - 1) * size).Scan(rows).Error
	})
	return total, err
}

// NewRepository creates a taxonomy repository over one GORM handle.
func NewRepository(db *gorm.DB) (*Repository, error) {
	if db == nil {
		return nil, errors.New("taxonomy database is nil")
	}
	return &Repository{db: db}, nil
}

func (repo *Repository) classifyMiss(ctx context.Context, table string, id int64, expected uint64) error {
	var row struct {
		Version   uint64 `gorm:"column:version"`
		IsDeleted bool   `gorm:"column:is_deleted"`
	}
	result := repo.db.WithContext(ctx).Table(table).Select("version, is_deleted").Where("id = ?", id).First(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return notFound(strings.ToLower(table))
	}
	if result.Error != nil {
		return translateDatabase(result.Error)
	}
	if row.IsDeleted {
		return precondition()
	}
	return stale(expected, row.Version)
}

func translateDatabase(err error) error {
	if err == nil {
		return nil
	}
	translated := database.TranslateError(err)
	switch {
	case database.IsUnique(translated):
		return conflict()
	case database.IsForeignKey(translated):
		return precondition()
	case database.IsNotFound(translated):
		return notFound("resource")
	case database.IsCanceled(translated):
		return context.Canceled
	case database.IsDeadline(translated):
		return context.DeadlineExceeded
	default:
		return internalWithCause(fmt.Errorf("%w", translated))
	}
}

func internalWithCause(err error) error {
	return &Error{Code: CodeInternal, Cause: errors.Join(ErrPersistence, err)}
}
