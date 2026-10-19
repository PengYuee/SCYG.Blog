package article

import "github.com/PengYuee/SCYG.Blog/backend/internal/platform/persistence"

// indexSourceRow is the trusted source projection, not the article aggregate.
type indexSourceRow struct {
	ID                      int64  `gorm:"column:id"`
	ArticleTypeID           int64  `gorm:"column:article_type_id"`
	Version                 int64  `gorm:"column:version"`
	IndexedVersion          int64  `gorm:"column:indexed_version"`
	Title                   string `gorm:"column:title"`
	Digest                  string `gorm:"column:digest"`
	Content                 string `gorm:"column:content"`
	Status                  int16  `gorm:"column:status"`
	TagIDsJSON              string `gorm:"column:tag_ids_json"`
	persistence.AuditFields `gorm:"embedded"`
}
