package article

import (
	"errors"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
)

func TestReviseTagMembership(t *testing.T) {
	draft, err := parseCreate(Create{
		ArticleTypeID: 1, Title: "标签集合", Slug: "tag-set", Digest: "摘要", Content: "正文", TagIDs: []int64{2, 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft.ID, err = NewArticleID(1)
	if err != nil {
		t.Fatal(err)
	}
	draft.AuthorID, err = content.NewAuthorID("abcdef0123456789abcdef0123456789")
	if err != nil {
		t.Fatal(err)
	}
	clock := markdownContentClock{}
	value, err := NewArticle(draft, StatusDraft, clock)
	if err != nil {
		t.Fatal(err)
	}
	version, modified := value.Version(), value.ModifiedAt()
	reordered := []int64{5, 2}
	if err := applyPatch(value, version, Patch{TagIDs: &reordered}, clock); !errors.Is(err, ErrNoChange) {
		t.Fatalf("只调整标签顺序应拒绝空修订，实际错误：%v", err)
	}
	if value.Version() != version || !value.ModifiedAt().Equal(modified) {
		t.Fatal("空修订不得改变版本或修改时间")
	}
	duplicate := []int64{5, 2, 5}
	if err := applyPatch(value, version, Patch{TagIDs: &duplicate}, clock); !errors.Is(err, ErrDuplicateTag) {
		t.Fatalf("重复标签仍须拒绝：%v", err)
	}
	changed := []int64{5, 3}
	if err := applyPatch(value, version, Patch{TagIDs: &changed}, clock); err != nil {
		t.Fatal(err)
	}
	tags := value.TagIDs()
	if value.Version().Uint64() != 2 || len(tags) != 2 || tags[0].Int64() != 3 || tags[1].Int64() != 5 {
		t.Fatalf("实际更换标签应产生一次修订并按 ID 返回：%+v", tags)
	}
}
