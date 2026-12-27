//go:build integration

package database_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

const (
	authorID      = "00000000000000000000000000000001"
	authorIssuer  = "https://iam.test/"
	authorSubject = "11111111-1111-4111-8111-111111111111"
)

func insertAuthor(t *testing.T, d isolatedDatabase) {
	t.Helper()
	if err := d.GORM().Exec(`INSERT INTO users (id, iam_issuer, iam_user_id, created_at)
		VALUES (?, ?, ?, now())`, authorID, authorIssuer, authorSubject).Error; err != nil {
		t.Fatal(err)
	}
}

func assertEmptyIAMSchema(t *testing.T, d isolatedDatabase) {
	t.Helper()
	var users, columns, legacy, foreignKeys int
	err := d.SQLDB().QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM users),
		(SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND is_nullable='NO' AND (
			(table_name='users' AND column_name='iam_issuer' AND data_type='text') OR
			(table_name='users' AND column_name='iam_user_id' AND data_type='uuid') OR
			(table_name='articles' AND column_name='author_id' AND character_maximum_length=32))),
		(SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='users'
			AND column_name IN ('username','password_hash','is_active')),
		(SELECT count(*) FROM pg_constraint WHERE conrelid='public.articles'::regclass
			AND confrelid='public.users'::regclass AND conname='articles_author_id_fkey' AND confdeltype='r')`).
		Scan(&users, &columns, &legacy, &foreignKeys)
	if err != nil || users != 0 || columns != 3 || legacy != 0 || foreignKeys != 1 {
		t.Fatalf("users=%d required columns=%d legacy=%d author FK=%d error=%v", users, columns, legacy, foreignKeys, err)
	}
}

// TestIAMMigration_retryEmptyCutover 验证空库在结构已变更但版本登记未完成时可安全重试。
func TestIAMMigration_retryEmptyCutover(t *testing.T) {
	d := open(t)
	r := mr(t, d)
	if err := r.Up(); err != nil {
		t.Fatal(err)
	}
	// 保留已生效的第 7 版结构，仅在隔离空库模拟修复版本标记后的再次执行。
	if err := r.Force(6); err != nil {
		t.Fatal(err)
	}
	if err := r.Up(); err != nil {
		t.Fatal(err)
	}
	if version, dirty, err := r.Version(); err != nil || version != migrations.CurrentVersion || dirty {
		t.Fatalf("version=%d dirty=%t err=%v", version, dirty, err)
	}
	assertEmptyIAMSchema(t, d)
}

// TestIAMMigration_rejectsNonemptyDatabase 验证双向迁移不能清空旧账号或已建立的 IAM 关联。
func TestIAMMigration_rejectsNonemptyDatabase(t *testing.T) {
	for _, direction := range []string{"up", "down"} {
		t.Run(direction, func(t *testing.T) {
			d := open(t)
			up(t, d)
			script := func(name string) string {
				data, err := migrations.FS.ReadFile("000007_iam_users." + name + ".sql")
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			check := `SELECT count(*) FROM users WHERE id=$1 AND iam_issuer=$2 AND iam_user_id=$3`
			args := []any{authorID, authorIssuer, authorSubject}
			if direction == "up" {
				if err := d.GORM().Exec(script("down")).Error; err != nil {
					t.Fatal(err)
				}
				if err := d.GORM().Exec(`INSERT INTO users (id, username, password_hash, created_at)
					VALUES (?, 'legacy', 'fixture', now())`, authorID).Error; err != nil {
					t.Fatal(err)
				}
				check = `SELECT count(*) FROM users WHERE id=$1 AND username='legacy' AND password_hash='fixture'`
				args = []any{authorID}
			} else {
				insertAuthor(t, d)
			}
			err := d.GORM().Exec(script(direction)).Error
			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Code != "P0001" {
				t.Fatalf("expected explicit nonempty database rejection, got %v", err)
			}
			var count int
			if err := d.SQLDB().QueryRowContext(t.Context(), check, args...).Scan(&count); err != nil || count != 1 {
				t.Fatalf("preserved users=%d err=%v", count, err)
			}
		})
	}
}
