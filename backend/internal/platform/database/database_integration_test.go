//go:build integration

package database_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"

	db "github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
	qadatabase "github.com/PengYuee/SCYG.Blog/backend/internal/qa/database"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

type tag struct {
	ID        int64      `gorm:"column:id;primaryKey"`
	Name      string     `gorm:"column:name"`
	Version   int64      `gorm:"column:version"`
	Deleted   *time.Time `gorm:"column:deleted_at"`
	IsDeleted bool       `gorm:"column:is_deleted"`
}

func (tag) TableName() string { return "tags" }

type isolatedDatabase struct {
	*db.Database
	dsn string
}

func open(t *testing.T) isolatedDatabase {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	configPath := os.Getenv("QA_CONFIG")
	if configPath == "" {
		t.Fatal("QA_CONFIG is required")
	}
	isolated, err := qadatabase.New(ctx, configPath, "database_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if closeErr := isolated.Close(cleanupCtx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	value, err := db.New(ctx, db.Options{DSN: isolated.DSN(), Logger: slog.Default(), MaxOpenConns: 5, MaxIdleConns: 2, ConnMaxLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := value.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return isolatedDatabase{Database: value, dsn: isolated.DSN()}
}

func mr(t *testing.T, d isolatedDatabase) *migrations.Runner {
	t.Helper()
	pool, e := sql.Open("pgx", d.dsn)
	if e != nil {
		t.Fatal(e)
	}
	r, e := migrations.New(pool, "")
	if e != nil {
		if closeErr := pool.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if closeErr := r.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return r
}

func up(t *testing.T, d isolatedDatabase) {
	t.Helper()
	if e := mr(t, d).Up(); e != nil {
		t.Fatal(e)
	}
}

func Test_MigrationRoundTrip_up_down_up(t *testing.T) {
	d := open(t)
	r := mr(t, d)
	if e := r.Up(); e != nil {
		t.Fatal(e)
	}
	assertEmptyIAMSchema(t, d)
	if e := r.Down(); e != nil {
		t.Fatal(e)
	}
	if e := r.Up(); e != nil {
		t.Fatal(e)
	}
	assertEmptyIAMSchema(t, d)
}

func Test_ExactSchema_catalog(t *testing.T) {
	d := open(t)
	up(t, d)
	for _, name := range []string{"article_types", "tags", "articles", "article_tags", "users", "article_operations"} {
		var n int64
		e := d.GORM().Raw(`SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name=?`, name).Scan(&n).Error
		if e != nil || n != 1 {
			t.Fatalf("%s %d %v", name, n, e)
		}
	}
	var n int64
	e := d.GORM().Raw(`SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexname LIKE '%_idx'`).Scan(&n).Error
	if e != nil || n < 8 {
		t.Fatalf("indexes %d %v", n, e)
	}
	assertArticleIndexSchema(t, d)
	assertEmptyIAMSchema(t, d)
}

func assertArticleIndexSchema(t *testing.T, d isolatedDatabase) {
	t.Helper()
	var count int64
	err := d.GORM().Raw(`SELECT count(*) FROM information_schema.columns
WHERE table_schema='public' AND table_name='articles' AND column_name='indexed_version'
AND data_type='bigint' AND is_nullable='NO' AND column_default='0'`).Scan(&count).Error
	if err != nil || count != 1 {
		t.Fatalf("indexed_version schema: count=%d error=%v", count, err)
	}
}

// Test_IAMUser_noDefaultAccountAndIdempotentMigration 验证初始化不建号、重复迁移不改变已有身份。
func Test_IAMUser_noDefaultAccountAndIdempotentMigration(t *testing.T) {
	d := open(t)
	up(t, d)
	assertEmptyIAMSchema(t, d)
	insertAuthor(t, d)
	err := d.GORM().Exec(`INSERT INTO users (id, iam_issuer, iam_user_id, created_at)
		VALUES (?, ?, ?, now())`, "00000000000000000000000000000002", authorIssuer, authorSubject).Error
	if !db.IsUnique(db.TranslateError(err)) {
		t.Fatalf("duplicate IAM association: %v", err)
	}
	if err := mr(t, d).Up(); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := d.GORM().Table("users").Where("id = ? AND iam_issuer = ? AND iam_user_id = ?", authorID, authorIssuer, authorSubject).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("preserved identity count = %d", count)
	}
}

func Test_Transaction_commit_rollback_cancel_constraints(t *testing.T) {
	d := open(t)
	up(t, d)
	ctx := context.Background()
	if e := d.GORM().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.WithContext(ctx).Exec(`INSERT INTO tags (name) VALUES (?)`, "commit").Error
	}); e != nil {
		t.Fatal(e)
	}
	sentinel := errors.New("rollback")
	e := d.GORM().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx.WithContext(ctx).Exec(`INSERT INTO tags (name) VALUES (?)`, "rollback")
		return sentinel
	})
	if !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
	var n int64
	d.GORM().Table("tags").Where("name = ?", "rollback").Count(&n)
	if n != 0 {
		t.Fatal("rollback persisted")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if e = d.GORM().WithContext(c).Transaction(func(*gorm.DB) error { return nil }); !db.IsCanceled(db.TranslateError(e)) {
		t.Fatal(e)
	}
	d.GORM().Exec(`INSERT INTO tags (name) VALUES (?)`, "dupe")
	e = d.GORM().Exec(`INSERT INTO tags (name) VALUES (?)`, "dupe").Error
	if !db.IsUnique(db.TranslateError(e)) {
		t.Fatal(e)
	}
	insertAuthor(t, d)
	e = d.GORM().Exec(`INSERT INTO articles (article_type_id, title, slug, digest, content, author_id) VALUES (999,'t','s','d','c',?)`, authorID).Error
	if !db.IsForeignKey(db.TranslateError(e)) {
		t.Fatal(e)
	}
}

func Test_OptimisticUpdate_version_and_soft_delete(t *testing.T) {
	d := open(t)
	up(t, d)
	row := tag{Name: "v", Version: 1}
	if e := d.GORM().Create(&row).Error; e != nil {
		t.Fatal(e)
	}
	r := d.GORM().Model(&tag{}).Where("id = ? AND version = ? AND is_deleted = false", row.ID, 1).Updates(map[string]any{"name": "v2", "version": gorm.Expr("version + 1")})
	if r.Error != nil || r.RowsAffected != 1 {
		t.Fatal(r.Error)
	}
	r = d.GORM().Model(&tag{}).Where("id = ? AND version = ? AND is_deleted = false", row.ID, 1).Update("name", "stale")
	if r.Error != nil || r.RowsAffected != 0 {
		t.Fatal("stale update")
	}
	now := time.Now()
	r = d.GORM().Model(&tag{}).Where("id = ? AND version = ? AND is_deleted = false", row.ID, 2).Updates(map[string]any{"is_deleted": true, "deleted_at": now, "version": gorm.Expr("version + 1")})
	if r.Error != nil || r.RowsAffected != 1 {
		t.Fatal(r.Error)
	}
}

func Test_InvalidMigration_dirty_force_recovery(t *testing.T) {
	d := open(t)
	base := mr(t, d)
	if e := base.Up(); e != nil {
		t.Fatal(e)
	}
	if e := base.Down(); e != nil {
		t.Fatal(e)
	}
	if e := base.Close(); e != nil {
		t.Fatal(e)
	}
	bad := fstest.MapFS{}
	entries, readErr := migrations.FS.ReadDir(".")
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, entry := range entries {
		data, readErr := migrations.FS.ReadFile(entry.Name())
		if readErr != nil {
			t.Fatal(readErr)
		}
		bad[entry.Name()] = &fstest.MapFile{Data: data}
	}
	nextVersion := migrations.CurrentVersion + 1
	badUp := fmt.Sprintf("%06d_bad.up.sql", nextVersion)
	badDown := fmt.Sprintf("%06d_bad.down.sql", nextVersion)
	bad[badUp] = &fstest.MapFile{Data: []byte(`CREATE TABLE broken(id bigint); INVALID SQL;`)}
	bad[badDown] = &fstest.MapFile{Data: []byte(`DROP TABLE broken;`)}
	badPool, e := sql.Open("pgx", d.dsn)
	if e != nil {
		t.Fatal(e)
	}
	r, e := migrations.NewWithSource(badPool, "", bad)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if closeErr := r.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if e = r.Up(); e == nil {
		t.Fatal("expected failure")
	}
	version, dirty, e := r.Version()
	if e != nil || version != nextVersion || !dirty {
		t.Fatalf("%d %v %v", version, dirty, e)
	}
	var n int64
	d.GORM().Raw(`SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name='broken'`).Scan(&n)
	if n != 0 {
		t.Fatal("schema not rolled back")
	}
	if e = r.Force(int(migrations.CurrentVersion)); e != nil {
		t.Fatal(e)
	}
	good := fstest.MapFS{}
	for name, file := range bad {
		if name != badUp && name != badDown {
			good[name] = file
		}
	}
	good[fmt.Sprintf("%06d_good.up.sql", nextVersion)] = &fstest.MapFile{Data: []byte(`CREATE TABLE recovery_proof (id bigint PRIMARY KEY);`)}
	good[fmt.Sprintf("%06d_good.down.sql", nextVersion)] = &fstest.MapFile{Data: []byte(`DROP TABLE recovery_proof;`)}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	goodPool, e := sql.Open("pgx", d.dsn)
	if e != nil {
		t.Fatal(e)
	}
	r, e = migrations.NewWithSource(goodPool, "", good)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.Up(); e != nil {
		t.Fatal(e)
	}
	version, dirty, e = r.Version()
	if e != nil || version != nextVersion || dirty {
		t.Fatalf("recovered migration: version=%d dirty=%t error=%v", version, dirty, e)
	}
	if e := d.GORM().Exec(`INSERT INTO recovery_proof (id) VALUES (42)`).Error; e != nil {
		t.Fatal(e)
	}
	assertArticleIndexSchema(t, d)
	assertEmptyIAMSchema(t, d)
}
