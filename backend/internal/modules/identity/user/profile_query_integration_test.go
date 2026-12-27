//go:build integration

package user_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

// TestDisplayLocalIsolatesIssuers 同名主体不能跨签发方复用资料，其他签发方的主体也不应发给 IAM。
func TestDisplayLocalIsolatesIssuers(t *testing.T) {
	repo := user.OpenIntegrationRepository(t)
	resolve := func(source, subjectID string) string {
		t.Helper()
		id, err := repo.Resolve(t.Context(), source, subjectID)
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	const (
		authorSubject = "22222222-2222-4222-8222-000000000042"
		otherIssuer   = "https://other.test/"
	)
	author := resolve(issuer, authorSubject)
	other := resolve(otherIssuer, authorSubject)
	foreign := resolve(otherIssuer, "33333333-3333-4333-8333-000000000043")
	ids := []string{other, author, foreign, author}
	transport := &profileTransport{unavailable: true}
	query := newProfileQuery(t, transport, repo)
	fallback := user.Profile{Nickname: "博客用户"}
	want := map[string]user.Profile{author: fallback, other: fallback, foreign: fallback}
	if got := query.DisplayLocal(t.Context(), ids); !maps.Equal(got, want) {
		t.Fatalf("资料故障时应保留所有本地作者的占位署名：%+v", got)
	}

	transport.unavailable = false
	want[author] = user.Profile{Nickname: "读者0042", AvatarURL: "https://iam.test/avatar/" + authorSubject}
	if got := query.DisplayLocal(t.Context(), ids); !maps.Equal(got, want) {
		t.Fatalf("恢复后仅当前签发方的作者应取得资料：%+v", got)
	}
	if len(transport.batches) != 2 || !slices.Equal(transport.batches[0], []string{authorSubject}) ||
		!slices.Equal(transport.batches[1], []string{authorSubject}) {
		t.Fatalf("资料请求包含无关或重复的主体：%v", transport.batches)
	}
}
