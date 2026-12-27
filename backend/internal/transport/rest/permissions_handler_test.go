package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

// TestPermissionManifestOnlyForSync 只替换机器内省；清单响应、身份分流走生产挂载。
func TestPermissionManifestOnlyForSync(t *testing.T) {
	raw, err := os.ReadFile("../../permissions/permissions.json")
	if err != nil {
		t.Fatal(err)
	}
	var checked []string
	s := &browserSessions{principal: auth.Principal{UserID: blogUserID, AllPermissions: true}}
	s.checkSync = func(_ context.Context, token string) error {
		checked = append(checked, token)
		switch token {
		case "sync":
			return nil
		case "inactive":
			return auth.ErrNoSession
		case "user":
			return auth.ErrDenied
		default:
			return errors.New("内省不可用")
		}
	}
	router := sessionRouter(t, s)
	for _, tc := range []struct {
		headers []string
		status  int
	}{
		{nil, 401},
		{[]string{"Basic sync"}, 401},
		{[]string{"Bearer sync", "Bearer sync"}, 401},
		{[]string{"Bearer inactive"}, 401},
		{[]string{"Bearer user"}, 403},
		{[]string{"Bearer unavailable"}, 503},
		{[]string{"Bearer sync"}, 200},
	} {
		req := httptest.NewRequest("GET", "/internal/iam/permissions", nil)
		if tc.status != 200 {
			addSession(req, "full")
		}
		for _, header := range tc.headers {
			req.Header.Add("Authorization", header)
		}
		out := authResponse(t, router, req, tc.status)
		if len(responseCookies(t, out)) != 0 || len(s.authenticated) != 0 {
			t.Fatal("同步接口不能读取或修改用户会话")
		}
		if tc.status == 200 {
			if out.Body.String() != string(raw) || out.Header().Get("Content-Type") != "application/json" {
				t.Fatal("同步响应不是当前版本的权限定义原文")
			}
			var manifest struct {
				Application string
				Permissions []struct{ Code string }
			}
			if err := json.Unmarshal(out.Body.Bytes(), &manifest); err != nil {
				t.Fatal(err)
			}
			var codes []string
			for _, item := range manifest.Permissions {
				codes = append(codes, item.Code)
			}
			slices.Sort(codes)
			want := []string{"ai.use", "article.archive", "article.create", "article.delete", "article.edit", "article.publish", "article.read", "taxonomy.manage"}
			if manifest.Application != "blog" || !slices.Equal(codes, want) {
				t.Fatalf("同步清单必须恰好包含 Blog 八项业务权限：%s %v", manifest.Application, codes)
			}
		} else {
			var problem struct {
				Status      int
				Permissions json.RawMessage
			}
			if json.Unmarshal(out.Body.Bytes(), &problem) != nil || problem.Status != tc.status || problem.Permissions != nil {
				t.Fatalf("拒绝响应应仅含错误，不含清单：%s", out.Body)
			}
		}
	}
	if !slices.Equal(checked, []string{"inactive", "user", "unavailable", "sync"}) {
		t.Fatalf("机器令牌分流错误：%v", checked)
	}
}
