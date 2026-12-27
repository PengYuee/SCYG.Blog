// Package article owns article commands, lifecycle rules, and persistence.
package article

import (
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
)

// Authorization actions understood by the article feature.
const (
	// ActionReadArticle 仅用于读取未删除的管理文章，不限制公开阅读。
	ActionReadArticle    content.Action = "content.article.read"
	ActionCreateArticle  content.Action = "content.article.create"
	ActionReviseArticle  content.Action = "content.article.revise"
	ActionPublishArticle content.Action = "content.article.publish"
	ActionArchiveArticle content.Action = "content.article.archive"
	ActionDeleteArticle  content.Action = "content.article.delete"
)

// ArticleCreationStatus selects the initial lifecycle state for a new article.
type ArticleCreationStatus int32

const (
	// ArticleCreationStatusDraft creates an editable draft.
	ArticleCreationStatusDraft ArticleCreationStatus = 1
	// ArticleCreationStatusPublished creates an already published article.
	ArticleCreationStatusPublished ArticleCreationStatus = 2
)

// Create contains the validated article fields used by creation.
type Create struct {
	Status                       ArticleCreationStatus
	ArticleTypeID                int64
	Title, Slug, Digest, Content string
	TagIDs                       []int64
}

// Revise contains the complete replacement fields for an existing article.
type Revise struct {
	ID                           int64
	Version                      uint64
	ArticleTypeID                int64
	Title, Slug, Digest, Content string
	TagIDs                       []int64
}

// Patch contains optional fields for a partial article update. Lifecycle
// transitions are exposed as separate commands.
type Patch struct {
	ID                           int64
	Version                      uint64
	ArticleTypeID                *int64
	Title, Slug, Digest, Content *string
	TagIDs                       *[]int64
}

// Publish requests a version-checked publication transition.
type Publish struct {
	ID      int64
	Version uint64
}

// Archive requests a version-checked archival transition.
type Archive struct {
	ID      int64
	Version uint64
}

// Delete requests a version-checked soft deletion.
type Delete struct {
	ID      int64
	Version uint64
}

// Get identifies one article for a read operation.
type Get struct{ ID int64 }

// List contains article filtering, sorting, and pagination parameters.
type List struct {
	Page, PageSize       int
	ArticleTypeID, TagID int64
	Query                string
	// Status optionally filters draft, published, or archived management rows.
	Status string
	// Sort uses the OpenAPI values: createdAt, -createdAt, updatedAt, -updatedAt, title, and -title.
	Sort string
}

// Result is the protocol-neutral article read result.
type Result struct {
	ID, ArticleTypeID int64
	// AuthorID 是创建者的本地用户 ID，仅用于内部关联署名。
	AuthorID string
	// ArticleTypeName and ArticleTypeImage are populated by the cross-feature response workflow.
	ArticleTypeName                      string
	ArticleTypeImage                     *string
	Title, Slug, Digest, Content, Status string
	TagIDs                               []int64
	Support, Comment, Visited            int64
	Version                              uint64
	CreatedAt, ModifiedAt                time.Time
}

// Page is a paginated article result.
type Page struct {
	Items        []Result
	Number, Size int
	TotalItems   int64
	TotalPages   int
}

// PatchPreview contains one version-checked revision and its image inputs.
type PatchPreview struct {
	// Article is the exact revision to save.
	Article *Article
	// PreviousKeys and Keys are populated only when the body changes.
	PreviousKeys, Keys []string
}

// Dependencies supplies shared collaborators to the article service.
type Dependencies struct {
	Clock      content.Clock
	Authorizer content.Authorizer
}
