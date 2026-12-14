// Package articlevisibility defines the public article filter shared by content queries.
package articlevisibility

// PublishedStatus is the persisted status value of a published article.
const PublishedStatus int16 = 2

// PublicPredicate matches published, non-deleted articles aliased as a.
// Bind PublishedStatus as its sole argument.
const PublicPredicate = "a.status = ? AND a.is_deleted = false"
