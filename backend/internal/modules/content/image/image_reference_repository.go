package image

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LockArticleReferences serializes reference changes for one article.
func (repo *Repository) LockArticleReferences(ctx context.Context, articleID int64) error {
	return translateDatabase(repo.db.WithContext(ctx).Exec("SELECT pg_advisory_xact_lock(?)", articleID).Error)
}

// AddArticleReference binds one locked image to the saved article.
func (repo *Repository) AddArticleReference(ctx context.Context, articleID int64, id ArticleImageID, now time.Time) error {
	link := referenceModel{ArticleID: articleID, ImageID: id.String(), CreatedAt: now.UTC()}
	return translateDatabase(repo.db.WithContext(ctx).Create(&link).Error)
}

// RemoveArticleReference unbinds only this article; the image remains locked for recounting.
func (repo *Repository) RemoveArticleReference(ctx context.Context, articleID int64, id ArticleImageID) error {
	result := repo.db.WithContext(ctx).Where("article_id = ? AND image_id = ?", articleID, id.String()).Delete(&referenceModel{})
	if result.Error != nil {
		return translateDatabase(result.Error)
	}
	if result.RowsAffected != 1 {
		return validation(ErrInvalidReference)
	}
	return nil
}

// CountReferencesForUpdate counts references while locking the image row.
func (repo *Repository) CountReferencesForUpdate(ctx context.Context, id ArticleImageID) (int64, error) {
	var image imageModel
	if err := repo.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id.String()).Take(&image).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, notFound()
		}
		return 0, translateDatabase(err)
	}
	var rows []referenceModel
	if err := repo.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("image_id = ?", id.String()).Order("article_id ASC").Find(&rows).Error; err != nil {
		return 0, translateDatabase(err)
	}
	return int64(len(rows)), nil
}

// CountReferencesForLockedImage counts references after the caller acquired the image lock.
func (repo *Repository) CountReferencesForLockedImage(ctx context.Context, id ArticleImageID) (int64, error) {
	var rows []referenceModel
	if err := repo.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("image_id = ?", id.String()).Order("article_id ASC").Find(&rows).Error; err != nil {
		return 0, translateDatabase(err)
	}
	return int64(len(rows)), nil
}
