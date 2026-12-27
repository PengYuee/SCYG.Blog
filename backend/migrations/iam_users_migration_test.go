package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

// TestIAMMigration_embeddedContract 核对随迁移命令交付的双向脚本与空库边界。
func TestIAMMigration_embeddedContract(t *testing.T) {
	for _, tc := range []struct {
		direction string
		required  []string
	}{
		{"up", []string{
			"DROP COLUMN IF EXISTS username", "DROP COLUMN IF EXISTS password_hash", "DROP COLUMN IF EXISTS is_active",
			"iam_issuer text NOT NULL", "iam_user_id uuid NOT NULL",
			"CREATE UNIQUE INDEX IF NOT EXISTS users_iam_identity_idx ON users (iam_issuer, iam_user_id)",
			"author_id varchar(32) NOT NULL", "REFERENCES users (id) ON DELETE RESTRICT",
		}},
		{"down", []string{
			"DROP COLUMN IF EXISTS iam_issuer", "DROP COLUMN IF EXISTS iam_user_id", "DROP COLUMN IF EXISTS author_id",
			"username varchar(64) NOT NULL", "password_hash varchar(255) NOT NULL", "is_active boolean NOT NULL DEFAULT true",
			"CREATE UNIQUE INDEX IF NOT EXISTS users_username_idx",
		}},
	} {
		t.Run(tc.direction, func(t *testing.T) {
			data, err := fs.ReadFile(Files(), "000007_iam_users."+tc.direction+".sql")
			if err != nil {
				t.Fatal(err)
			}
			sql := strings.Join(strings.Fields(string(data)), " ")
			guard := strings.Index(sql, "RAISE EXCEPTION")
			if guard < 0 || guard >= strings.Index(sql, "ALTER TABLE") {
				t.Fatal("必须先拒绝存量数据再变更结构")
			}
			for _, table := range []string{"users", "articles", "article_images", "article_operations", "article_types", "tags"} {
				if !strings.Contains(sql[:guard], "EXISTS (SELECT FROM "+table+")") {
					t.Fatalf("未检查 %s 是否为空", table)
				}
			}
			for _, fragment := range tc.required {
				if !strings.Contains(sql, fragment) {
					t.Fatalf("迁移缺少 %q", fragment)
				}
			}
		})
	}
}
