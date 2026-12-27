package user_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	iam "github.com/PengYuee/SCYG.IAM.Go"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

const issuer = "https://iam.test/"

type profileTransport struct {
	t           *testing.T
	unavailable bool
	batches     [][]string
	nickname    string
}

// RoundTrip 替代外部 IAM，故意打乱返回顺序并省略缺失的用户。
func (p *profileTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer func() {
			if err := req.Body.Close(); err != nil {
				p.t.Errorf("关闭资料测试请求体: %v", err)
			}
		}()
	}
	status := http.StatusOK
	var data any
	switch req.URL.Path {
	case "/.well-known/openid-configuration":
		data = map[string]string{"issuer": issuer, "token_endpoint": issuer + "token"}
	case "/token":
		data = map[string]any{"access_token": rand.Text(), "token_type": "Bearer", "expires_in": 600}
	case "/api/v1/profiles/query":
		var input struct {
			IDs []string `json:"userIds"`
		}
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			return nil, err
		}
		p.batches = append(p.batches, input.IDs)
		if p.unavailable {
			status = http.StatusServiceUnavailable
			break
		}
		profiles := []iam.Profile{}
		for _, id := range slices.Backward(input.IDs) {
			if id != missingSubject {
				name := p.nickname
				if name == "" {
					name = "读者" + id[32:]
				}
				profiles = append(profiles, iam.Profile{UserID: id, DisplayName: name, Avatar: new("https://iam.test/avatar/" + id)})
			}
		}
		data = profiles
	default:
		return nil, fmt.Errorf("意外请求：%s", req.URL.Path)
	}
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
}

// TestDisplayRefreshesNickname 使用虚拟时间，验证同一主体改名后在缓存过期时按需刷新。
func TestDisplayRefreshesNickname(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "22222222-2222-4222-8222-000000000042"
		transport := &profileTransport{nickname: "原昵称"}
		query := newProfileQuery(t, transport, nil)
		check := func(want string, batches int) {
			t.Helper()
			got := query.Display(t.Context(), []string{id})
			if got[id].Nickname != want || len(transport.batches) != batches {
				t.Fatalf("昵称=%q，请求次数=%d，期望 %q、%d 次", got[id].Nickname, len(transport.batches), want, batches)
			}
		}
		check("原昵称", 1)
		transport.nickname = "新昵称"
		time.Sleep(14 * time.Minute)
		check("原昵称", 1)
		time.Sleep(time.Minute)
		check("新昵称", 2)
	})
}

const missingSubject = "11111111-1111-4111-8111-111111111111"

func newProfileQuery(t *testing.T, transport *profileTransport, users *user.Repository) *user.ProfileQuery {
	t.Helper()
	transport.t = t
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	client, err := iam.NewServiceClient(t.Context(), iam.ServiceConfig{
		Issuer: issuer, ClientID: "blog-service", PrivateKey: key,
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatal(err)
	}
	return user.NewProfileQuery(func(context.Context) (*iam.ServiceClient, error) { return client, nil }, users, issuer)
}

// TestDisplayBatchesDistinctUsersAndRetriesOnlyMissingProfiles 验证批量资料按主体匹配且失败不进缓存。
func TestDisplayBatchesDistinctUsersAndRetriesOnlyMissingProfiles(t *testing.T) {
	transport := &profileTransport{unavailable: true}
	query := newProfileQuery(t, transport, nil)
	ids := []string{missingSubject}
	for i := 1; i <= 100; i++ {
		ids = append(ids, fmt.Sprintf("22222222-2222-4222-8222-%012d", i))
	}
	fallback := user.Profile{Nickname: "博客用户"}
	if got := query.Display(t.Context(), ids[1:2]); got[ids[1]] != fallback || len(transport.batches) != 1 {
		t.Fatalf("资料不可用时应降级：%v", got)
	}
	transport.unavailable = false
	got := query.Display(t.Context(), append(slices.Clone(ids), ids[1]))
	if len(got) != 101 || got[missingSubject] != fallback || len(transport.batches) != 3 {
		t.Fatalf("返回 %d 人，累计请求 %d 批，缺失用户为 %+v", len(got), len(transport.batches), got[missingSubject])
	}
	if len(transport.batches[1])+len(transport.batches[2]) != len(ids) {
		t.Fatal("同一批查询重复请求了相同的主体")
	}
	for i, id := range ids[1:] {
		if got[id].Nickname != fmt.Sprintf("读者%04d", i+1) || got[id].AvatarURL != "https://iam.test/avatar/"+id {
			t.Fatalf("资料与主体不匹配：%s %+v", id, got[id])
		}
	}
	transport.unavailable = true
	cached := query.Display(t.Context(), ids)
	if len(transport.batches) != 4 || !slices.Equal(transport.batches[3], ids[:1]) || cached[ids[1]] != got[ids[1]] {
		t.Fatal("已取得的资料应复用，缺失的资料应重新查询")
	}
}
