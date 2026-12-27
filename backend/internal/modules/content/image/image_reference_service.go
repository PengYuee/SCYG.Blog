package image

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
)

// PrepareReferences compares the two bodies of a version-checked edit.
// A new article has no previous keys. Retained images need no Blob I/O.
func (service *Service) PrepareReferences(previous, current []string) (PreparedReferences, error) {
	removed, err := ParseReferenceKeys(previous)
	if err != nil {
		return PreparedReferences{}, err
	}
	wanted, err := ParseReferenceKeys(current)
	if err != nil {
		return PreparedReferences{}, err
	}
	var changed []StorageKey
	for key := range wanted {
		if _, retained := removed[key]; retained {
			delete(removed, key)
			continue
		}
		if _, err := service.blob.Load(key.String()); err != nil {
			return PreparedReferences{}, validation(errors.New("正文图片不存在或不可用"))
		}
		changed = append(changed, key)
	}
	for key := range removed {
		changed = append(changed, key)
	}
	return PreparedReferences{keys: changed, removed: removed}, nil
}

// ParseReferenceKeys 为文章保存和只读对账校验、去重正文中的图片存储键。
func ParseReferenceKeys(raw []string) (map[StorageKey]struct{}, error) {
	keys := make(map[StorageKey]struct{}, len(raw))
	for _, value := range raw {
		key, err := NewStorageKey(value)
		if err != nil {
			return nil, validation(ErrInvalidReference)
		}
		keys[key] = struct{}{}
	}
	return keys, nil
}

// ReplaceReferencesInTx applies the delta only after the article's conditional save succeeds.
func (service *Service) ReplaceReferencesInTx(ctx context.Context, db *gorm.DB, articleID int64, prepared PreparedReferences, clock content.Clock) error {
	if db == nil {
		return internal(errors.New("image transaction is nil"))
	}
	repo := &Repository{db: db}
	if err := repo.LockArticleReferences(ctx, articleID); err != nil {
		return err
	}
	locked, err := repo.FindForUpdateByStorageKeys(ctx, prepared.keys)
	if err != nil {
		return err
	}
	// Keys are unique; a missing or cleanup-claimed row invalidates the entire save.
	if len(locked) != len(prepared.keys) {
		return validation(errors.New("正文图片不存在或不可用"))
	}
	// Waiting for another writer can cross the pending or orphan expiry boundary.
	now := clock.Now().UTC()
	for _, value := range locked {
		if _, remove := prepared.removed[value.Metadata().StorageKey]; remove {
			if err := service.detach(ctx, repo, articleID, value, now); err != nil {
				return err
			}
			continue
		}
		if err := service.attach(ctx, repo, articleID, value, now); err != nil {
			return err
		}
	}
	return nil
}

func (service *Service) attach(ctx context.Context, repo *Repository, articleID int64, value *ArticleImage, now time.Time) error {
	// Recheck the locked state: another article may have removed its last reference.
	previous := value.Status()
	if previous != ArticleImageStatusCommitted {
		author, err := service.currentAuthor.CurrentAuthor(ctx)
		if err != nil {
			return permission()
		}
		if value.Metadata().OwnerID.String() != author.String() {
			return validation(errors.New("正文图片不存在或不可用"))
		}
		if err := value.Commit(now); err != nil {
			return validation(fmt.Errorf("确认正文图片：%w", err))
		}
		if err := repo.UpdateLifecycle(ctx, value, previous); err != nil {
			return err
		}
	}
	return repo.AddArticleReference(ctx, articleID, value.Metadata().ID, now)
}

func (service *Service) detach(ctx context.Context, repo *Repository, articleID int64, value *ArticleImage, now time.Time) error {
	id := value.Metadata().ID
	if err := repo.RemoveArticleReference(ctx, articleID, id); err != nil {
		return err
	}
	count, err := repo.CountReferencesForLockedImage(ctx, id)
	if err != nil || count != 0 {
		return err
	}
	previous := value.Status()
	if err := value.OrphanWithGrace(now, service.policy.OrphanGrace()); err != nil {
		return err
	}
	return repo.UpdateLifecycle(ctx, value, previous)
}
