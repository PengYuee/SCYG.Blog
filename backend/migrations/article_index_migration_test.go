package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestArticleIndexMigrationSchemaContract(t *testing.T) {
	up, err := fs.ReadFile(Files(), "000006_article_index.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"indexed_version bigint NOT NULL DEFAULT 0", "indexed_version >= 0", "indexed_version <= version"} {
		if !strings.Contains(string(up), fragment) {
			t.Fatalf("missing schema contract %q", fragment)
		}
	}
	down, err := fs.ReadFile(Files(), "000006_article_index.down.sql")
	if err != nil || !strings.Contains(string(down), "DROP COLUMN IF EXISTS indexed_version") {
		t.Fatalf("down migration=%s error=%v", down, err)
	}
}
