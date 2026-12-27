package user

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
)

// Repository maintains Blog's stable local IDs for IAM users.
type Repository struct{ db *gorm.DB }

// NewRepository constructs a user repository.
func NewRepository(db *gorm.DB) (*Repository, error) {
	if db == nil {
		return nil, errors.New("user repository database is nil")
	}
	return &Repository{db: db}, nil
}

// Resolve links a verified IAM subject only after Blog admission succeeds.
func (repo *Repository) Resolve(ctx context.Context, issuer, subject string) (ID, error) {
	id, err := repo.Lookup(ctx, issuer, subject)
	if !errors.Is(err, ErrNotFound) {
		return id, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id = ID(hex.EncodeToString(raw[:]))
	result := repo.db.WithContext(ctx).Exec(`
		INSERT INTO users (id, iam_issuer, iam_user_id, created_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT (iam_issuer, iam_user_id) DO NOTHING`, id.String(), issuer, subject)
	if result.Error != nil {
		return "", translateDatabase(result.Error)
	}
	if result.RowsAffected == 1 {
		return id, nil
	}
	// A concurrent winner is visible to a fresh statement, not necessarily
	// to the INSERT's snapshot.
	return repo.Lookup(ctx, issuer, subject)
}

// Lookup resolves a verified session without creating or changing a user.
func (repo *Repository) Lookup(ctx context.Context, issuer, subject string) (ID, error) {
	if err := validateIdentity(issuer, subject); err != nil {
		return "", err
	}
	var row userRecord
	result := repo.db.WithContext(ctx).Select("id").
		Where("iam_issuer = ? AND iam_user_id = ?", issuer, subject).
		Take(&row)
	if result.Error != nil {
		return "", translateDatabase(result.Error)
	}
	return ParseID(row.ID)
}

// FindByID checks an internal caller's local ID without creating a user.
func (repo *Repository) FindByID(ctx context.Context, id ID) (*User, error) {
	var row userRecord
	result := repo.db.WithContext(ctx).Where("id = ?", id.String()).Take(&row)
	if result.Error != nil {
		return nil, translateDatabase(result.Error)
	}
	return userFromRecord(row)
}

// 只读取当前资料服务所属签发方的关联，不能把其他签发方的同名主体发给它。
func (repo *Repository) profileSubjects(ctx context.Context, issuer string, ids []string) (map[string]string, error) {
	var rows []userRecord
	result := repo.db.WithContext(ctx).Select("id", "iam_user_id").
		Where("iam_issuer = ? AND id IN ?", issuer, ids).Find(&rows)
	if result.Error != nil {
		return nil, translateDatabase(result.Error)
	}
	subjects := make(map[string]string, len(rows))
	for _, row := range rows {
		subjects[row.ID] = row.IAMUserID
	}
	return subjects, nil
}

func translateDatabase(err error) error {
	if err == nil {
		return nil
	}
	classified := database.TranslateError(err)
	switch {
	case database.IsCanceled(classified):
		return context.Canceled
	case database.IsDeadline(classified):
		return context.DeadlineExceeded
	case database.IsNotFound(classified):
		return ErrNotFound
	default:
		return classified
	}
}
