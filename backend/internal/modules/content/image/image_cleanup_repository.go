package image

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const cleanupClaimTTL = time.Hour

type cleanupCandidate struct {
	value *ArticleImage
	token string
}

// ClaimExpiredPending claims pending images eligible for cleanup.
func (repo *Repository) ClaimExpiredPending(ctx context.Context, cutoff, now time.Time, limit int) ([]cleanupCandidate, error) {
	return repo.claimExpired(ctx, ArticleImageStatusPending, cutoff, now, limit)
}

// ClaimExpiredOrphaned claims orphaned images eligible for cleanup.
func (repo *Repository) ClaimExpiredOrphaned(ctx context.Context, cutoff, now time.Time, limit int) ([]cleanupCandidate, error) {
	return repo.claimExpired(ctx, ArticleImageStatusOrphaned, cutoff, now, limit)
}

func (repo *Repository) claimExpired(ctx context.Context, status ArticleImageStatus, cutoff, now time.Time, limit int) ([]cleanupCandidate, error) {
	if limit < 1 {
		return []cleanupCandidate{}, nil
	}
	token, err := newCleanupClaimToken()
	if err != nil {
		return nil, err
	}
	claimExpiresAt := now.UTC().Add(cleanupClaimTTL)
	var rows []imageModel
	err = repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claimable := func() *gorm.DB {
			query := tx.WithContext(ctx).Model(&imageModel{}).
				Where("status = ? AND expires_at <= ?", string(status), cutoff.UTC()).
				Where("(cleanup_claim_token IS NULL OR cleanup_claim_expires_at <= ?)", now.UTC())
			if status == ArticleImageStatusOrphaned {
				// 选取和领取共用无引用条件；实际删除文件前仍独立复核。
				query = query.Where("NOT EXISTS (SELECT 1 FROM article_image_references WHERE image_id = article_images.id)")
			}
			return query
		}
		if err := claimable().Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Order("expires_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
			return translateDatabase(err)
		}
		if len(rows) == 0 {
			return nil
		}
		ids := make([]string, len(rows))
		for index := range rows {
			ids[index] = rows[index].ID
		}
		result := claimable().Where("id IN ?", ids).Updates(map[string]any{
			"cleanup_claim_token":      token,
			"cleanup_claim_expires_at": claimExpiresAt,
		})
		if result.Error != nil {
			return translateDatabase(result.Error)
		}
		if result.RowsAffected != int64(len(rows)) {
			return internal(errors.New("图片清理候选领取数量不一致"))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	values, err := mapRows(rows)
	if err != nil {
		return nil, err
	}
	result := make([]cleanupCandidate, len(values))
	for index, value := range values {
		result[index] = cleanupCandidate{value: value, token: token}
	}
	return result, nil
}

func newCleanupClaimToken() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", internal(err)
	}
	return hex.EncodeToString(value), nil
}

var errCleanupClaimNotFound = errors.New("cleanup claim not found")

func (repo *Repository) findCleanupClaimForUpdate(ctx context.Context, id ArticleImageID, token string) (*ArticleImage, error) {
	var row imageModel
	result := repo.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND cleanup_claim_token = ?", id.String(), token).Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, errCleanupClaimNotFound
	}
	if result.Error != nil {
		return nil, translateDatabase(result.Error)
	}
	value, err := imageFromModel(row)
	if err != nil {
		return nil, fmt.Errorf("map cleanup claim image: %w", err)
	}
	return value, nil
}

// ReleaseCleanupClaim releases only the claim for the observed image state.
func (repo *Repository) ReleaseCleanupClaim(ctx context.Context, id ArticleImageID, token string, expected ArticleImageStatus) error {
	result := repo.db.WithContext(ctx).Model(&imageModel{}).Where("id = ? AND status = ? AND cleanup_claim_token = ?", id.String(), string(expected), token).Updates(map[string]any{
		"cleanup_claim_token":      nil,
		"cleanup_claim_expires_at": nil,
	})
	if result.Error != nil {
		return translateDatabase(result.Error)
	}
	if result.RowsAffected == 0 {
		return errCleanupClaimNotFound
	}
	return nil
}

// DeleteClaimedMetadata removes metadata after the external Blob deletion succeeds.
func (repo *Repository) DeleteClaimedMetadata(ctx context.Context, id ArticleImageID, token string, expected ArticleImageStatus) error {
	result := repo.db.WithContext(ctx).Where("id = ? AND status = ? AND cleanup_claim_token = ?", id.String(), string(expected), token).Delete(&imageModel{})
	if result.Error != nil {
		return translateDatabase(result.Error)
	}
	if result.RowsAffected == 0 {
		return internal(errors.New("图片清理领取已失效"))
	}
	return nil
}
