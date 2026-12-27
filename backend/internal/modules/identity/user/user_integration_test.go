//go:build integration

package user

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"

	platformdatabase "github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
	qadatabase "github.com/PengYuee/SCYG.Blog/backend/internal/qa/database"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

// OpenIntegrationRepository 仅在集成测试中为仓储和外部资料测试准备隔离库。
func OpenIntegrationRepository(t *testing.T) *Repository {
	t.Helper()
	configPath := os.Getenv("QA_CONFIG")
	if configPath == "" {
		t.Fatal("QA_CONFIG is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	isolated, err := qadatabase.New(ctx, configPath, "identity_user_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := isolated.Close(cleanupCtx); err != nil {
			t.Error(err)
		}
	})
	pool, err := sql.Open("pgx", isolated.DSN())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.New(pool, "")
	if err != nil {
		_ = pool.Close()
		t.Fatal(err)
	}
	if err = runner.Up(); err != nil {
		_ = runner.Close()
		_ = pool.Close()
		t.Fatal(err)
	}
	if err = runner.Close(); err != nil {
		_ = pool.Close()
		t.Fatal(err)
	}
	if err = pool.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := platformdatabase.New(ctx, platformdatabase.Options{DSN: isolated.DSN(), Logger: slog.Default(), MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo, err := NewRepository(db.GORM())
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

// TestRepositoryResolve_postgres 验证只有首次登录建号，关联以签发方和主体共同确定。
func TestRepositoryResolve_postgres(t *testing.T) {
	repo := OpenIntegrationRepository(t)
	ctx := t.Context()
	if _, err := repo.Lookup(ctx, issuer, subject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing association: %v", err)
	}
	id, err := repo.Resolve(ctx, issuer, subject)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseID(id.String()); err != nil {
		t.Fatal(err)
	}
	value, err := repo.FindByID(ctx, id)
	if err != nil || value.ID != id || value.IAMIssuer != issuer || value.IAMUserID != subject || value.CreatedAt.IsZero() {
		t.Fatalf("linked user=%+v err=%v", value, err)
	}
	if again, err := repo.Resolve(ctx, issuer, subject); err != nil || again != id {
		t.Fatalf("returning user=%q err=%v, want %q", again, err, id)
	}
	other, err := repo.Resolve(ctx, "https://other.test/", subject)
	if err != nil || other == id || other == "" {
		t.Fatalf("same subject from another issuer=%q err=%v", other, err)
	}
	if got, err := repo.Lookup(ctx, issuer, subject); err != nil || got != id {
		t.Fatalf("original association=%q err=%v, want %q", got, err, id)
	}
}

// TestRepositoryResolve_concurrentFirstLogin 验证并发首次登录的两个调用者均取得数据库胜出者。
func TestRepositoryResolve_concurrentFirstLogin(t *testing.T) {
	repo := OpenIntegrationRepository(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// 两个查询均未命中后才允许插入，避免请求恰好串行而遗漏冲突后的回读。
	var misses atomic.Int32
	ready := make(chan struct{})
	err := repo.db.Callback().Query().After("gorm:query").Register("test:both_missing", func(tx *gorm.DB) {
		if !errors.Is(tx.Error, gorm.ErrRecordNotFound) {
			return
		}
		if misses.Add(1) == 2 {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			tx.AddError(ctx.Err())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		id  ID
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			id, err := repo.Resolve(ctx, issuer, subject)
			results <- result{id, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.id == "" || a.id != b.id {
		t.Fatalf("concurrent associations: %+v %+v", a, b)
	}
	var rows []userRecord
	if err := repo.db.WithContext(ctx).Find(&rows).Error; err != nil || len(rows) != 1 ||
		rows[0].ID != a.id.String() || rows[0].IAMIssuer != issuer || rows[0].IAMUserID != subject {
		t.Fatalf("stored associations=%+v err=%v", rows, err)
	}
}
