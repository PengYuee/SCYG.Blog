package article

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestArticleIndexSourceProjectionMapsBusinessAndProgressColumns(t *testing.T) {
	projection, err := schema.Parse(&indexSourceRow{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"id", "article_type_id", "version", "indexed_version", "title", "digest", "content", "status", "tag_ids_json", "created_at", "updated_at", "deleted_at", "is_deleted"} {
		if projection.FieldsByDBName[column] == nil {
			t.Fatalf("source projection is missing %s", column)
		}
	}
}
