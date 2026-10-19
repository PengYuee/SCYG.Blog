package article

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"gorm.io/gorm"
)

// IndexNotification identifies a committed business version without carrying content.
type IndexNotification struct {
	// ArticleID is the positive Blog identity.
	ArticleID int64
	// Version is the positive committed business version.
	Version uint64
}

// IndexSource is the trusted current indexing snapshot, including explicit deletion.
type IndexSource struct {
	// ArticleID and ArticleTypeID identify the source and its category.
	ArticleID, ArticleTypeID int64
	// Version is current business state; IndexedVersion is completed indexing progress.
	Version, IndexedVersion uint64
	// IsDeleted is explicit deletion evidence, unlike a missing row.
	IsDeleted bool
	// Title, Digest and Content are empty on deleted snapshots.
	Title, Digest, Content string
	// Status is the lifecycle state for a non-deleted snapshot.
	Status string
	// TagIDs is the stable ordered tag set from the source snapshot.
	TagIDs []int64
}

// getIndexSource reads content and tag IDs in the same statement snapshot.
func (repo *Repository) getIndexSource(ctx context.Context, id int64) (IndexSource, error) {
	if id <= 0 {
		return IndexSource{}, validation(ErrInvalidValue)
	}
	var row indexSourceRow
	r := repo.db.WithContext(ctx).Table("articles AS a").
		Select("a.id, a.article_type_id, a.version, a.indexed_version, a.title, a.digest, a.content, a.status, a.created_at, a.updated_at, a.deleted_at, a.is_deleted, COALESCE((SELECT json_agg(at.tag_id ORDER BY at.tag_id) FROM article_tags AS at WHERE at.article_id = a.id), '[]'::json)::text AS tag_ids_json").
		Where("a.id = ?", id).Take(&row)
	if errors.Is(r.Error, gorm.ErrRecordNotFound) {
		return IndexSource{}, notFound()
	}
	if r.Error != nil {
		return IndexSource{}, translate(r.Error)
	}
	if row.Version < 1 || row.IndexedVersion < 0 || row.IndexedVersion > row.Version {
		return IndexSource{}, internal(ErrInvalidValue)
	}
	if err := row.Validate(); err != nil {
		return IndexSource{}, internal(err)
	}
	out := IndexSource{ArticleID: row.ID, Version: uint64(row.Version), IndexedVersion: uint64(row.IndexedVersion), IsDeleted: row.IsDeleted}
	if row.IsDeleted {
		return out, nil
	}
	state, err := statusFromDB(row.Status)
	if err != nil {
		return IndexSource{}, internal(err)
	}
	out.ArticleTypeID, out.Title, out.Digest, out.Content, out.Status = row.ArticleTypeID, row.Title, row.Digest, row.Content, string(state)
	if err := json.Unmarshal([]byte(row.TagIDsJSON), &out.TagIDs); err != nil {
		return IndexSource{}, internal(err)
	}
	return out, nil
}

func (repo *Repository) confirmIndexed(ctx context.Context, id int64, version uint64) (IndexSource, error) {
	if id <= 0 || version == 0 {
		return IndexSource{}, validation(ErrInvalidValue)
	}
	if version > math.MaxInt64 {
		return IndexSource{}, repo.indexConfirmationMiss(ctx, id)
	}
	var row struct {
		ID             int64
		Version        int64
		IndexedVersion int64
	}
	// GREATEST is evaluated under the row update lock, so concurrent old
	// confirmations cannot regress a newer completion. The predicate rejects
	// future versions without touching business timestamps.
	r := repo.db.WithContext(ctx).Raw(`UPDATE articles
SET indexed_version = GREATEST(indexed_version, ?)
WHERE id = ? AND version >= ?
RETURNING id, version, indexed_version`, int64(version), id, int64(version)).Scan(&row)
	if r.Error != nil {
		return IndexSource{}, translate(r.Error)
	}
	if r.RowsAffected == 0 {
		return IndexSource{}, repo.indexConfirmationMiss(ctx, id)
	}
	current, err := versionFromDB(row.Version)
	if err != nil {
		return IndexSource{}, internal(err)
	}
	indexed, err := versionFromDB(row.IndexedVersion)
	if err != nil {
		return IndexSource{}, internal(err)
	}
	return IndexSource{ArticleID: row.ID, Version: current.Uint64(), IndexedVersion: indexed.Uint64()}, nil
}

func (repo *Repository) indexConfirmationMiss(ctx context.Context, id int64) error {
	var count int64
	if err := repo.db.WithContext(ctx).Table("articles").Where("id = ?", id).Count(&count).Error; err != nil {
		return translate(err)
	}
	if count == 0 {
		return notFound()
	}
	return precondition()
}

func (repo *Repository) indexUpperID(ctx context.Context) (int64, error) {
	var upper int64
	err := repo.db.WithContext(ctx).Table("articles").Select("COALESCE(MAX(id), 0)").Scan(&upper).Error
	return upper, translate(err)
}

func (repo *Repository) indexPendingPage(ctx context.Context, after, upper int64, limit int) ([]IndexNotification, error) {
	if after < 0 || upper < 0 || limit < 1 {
		return nil, validation(ErrInvalidValue)
	}
	var rows []struct {
		ID      int64
		Version int64
	}
	err := repo.db.WithContext(ctx).Table("articles").Select("id, version").
		Where("indexed_version <> version AND id > ? AND id <= ?", after, upper).
		Order("id ASC").Limit(limit).Scan(&rows).Error
	if err != nil {
		return nil, translate(err)
	}
	out := make([]IndexNotification, len(rows))
	for i, row := range rows {
		version, err := versionFromDB(row.Version)
		if err != nil {
			return nil, internal(err)
		}
		out[i] = IndexNotification{ArticleID: row.ID, Version: version.Uint64()}
	}
	return out, nil
}
