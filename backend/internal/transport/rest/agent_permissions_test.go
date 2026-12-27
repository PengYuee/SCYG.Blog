package rest

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/agent/v1"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
)

// ownerBoundary 记录实际发往 Agent 的身份，不接触 HTTP Cookie 或 IAM 主体。
type ownerBoundary struct {
	AgentClient
	action, userID, runID string
	scope                 pb.ContentScope
}

func (c *ownerBoundary) result(action, id, run string, scope pb.ContentScope) (*pb.Run, error) {
	c.action, c.userID, c.runID, c.scope = action, id, run, scope
	if id != blogUserID {
		return nil, status.Error(codes.PermissionDenied, "private owner detail")
	}
	return obs04Run(), nil
}

func (c *ownerBoundary) GetRun(_ context.Context, r *pb.GetRunRequest) (*pb.Run, error) {
	return c.result("get", r.UserId, r.RunId, r.ContentScope)
}

func (c *ownerBoundary) CancelRun(_ context.Context, r *pb.CancelRunRequest) (*pb.Run, error) {
	return c.result("cancel", r.UserId, r.RunId, r.ContentScope)
}

func (c *ownerBoundary) ResumeRun(_ context.Context, r *pb.ResumeRunRequest) (*pb.Run, error) {
	return c.result("resume", r.UserId, r.RunId, r.ContentScope)
}

// TestRunForwardsCurrentLocalAuthor 全权限不能继承另一个作者的任务。
func TestRunForwardsCurrentLocalAuthor(t *testing.T) {
	sessions := &browserSessions{}
	client := &ownerBoundary{}
	router := gin.New()
	router.Use(authenticate(sessions, nil, blogOrigin))
	agentHandler{AgentOptions{Client: client}}.register(router)
	for actionIndex, tc := range []struct{ method, action, suffix, body string }{
		{"GET", "get", "", ""},
		{"POST", "cancel", "/cancel", ""},
		{"POST", "resume", "/resume", `{"interactionId":"draft","decision":"approve"}`},
	} {
		for userIndex, principal := range []auth.Principal{
			{UserID: blogUserID, Subject: iamSubject, Permissions: []string{"article.read", "ai.use"}},
			{UserID: obs04AuthorID, Subject: "22222222-2222-4222-8222-000000000042", AllPermissions: true},
		} {
			sessions.principal = principal
			client.action = ""
			req := httptest.NewRequest(tc.method, "/api/v1/runs/"+obs04RunID+tc.suffix, strings.NewReader(tc.body))
			addAuthorSession(req, principal.UserID.String(), principal.UserID.String())
			if tc.method == "POST" {
				sameOrigin(req)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", fmt.Sprintf("a9ab8550-a044-4e78-b17d-5ea7d0bb38%d%d", actionIndex, userIndex))
			}
			want := 200
			if principal.UserID != blogUserID {
				want = 404
			}
			out := authResponse(t, router, req, want)
			if client.action != tc.action || client.userID != principal.UserID.String() || client.runID != obs04RunID || client.scope != pb.ContentScope_CONTENT_SCOPE_AUTHOR {
				t.Fatalf("%s 转发了错误的本地身份、任务或范围：%+v", tc.action, client)
			}
			if want == 404 && (strings.Contains(out.Body.String(), "private owner detail") || len(responseCookies(t, out)) != 0) {
				t.Fatal("任务归属拒绝不能泄露内部信息或删除登录会话")
			}
		}
	}
}

// TestReconnectChecksCurrentGrants 同一 Cookie 在普通撤权生效后不得借旧游标读取任务。
func TestReconnectChecksCurrentGrants(t *testing.T) {
	sessions := &browserSessions{principal: auth.Principal{UserID: blogUserID, Permissions: []string{"ai.use", "article.read"}}}
	reads, streams := 0, 0
	client := obs04AgentClient{
		get: func(req *pb.GetRunRequest) (*pb.Run, error) {
			reads++
			if req.UserId != blogUserID || req.ContentScope != pb.ContentScope_CONTENT_SCOPE_AUTHOR || req.RunId != obs04RunID {
				t.Fatal("查询未携带原作者和管理范围")
			}
			return obs04Run(), nil
		},
		subscribe: func(req *pb.StreamRunEventsRequest) (grpc.ServerStreamingClient[pb.RunEventFrame], error) {
			streams++
			if req.UserId != blogUserID || req.ContentScope != pb.ContentScope_CONTENT_SCOPE_AUTHOR || req.RunId != obs04RunID {
				t.Fatal("订阅未沿用原作者及任务范围")
			}
			return &obs04EventStream{frame: "id: saved\ndata: {}\n\n", end: io.EOF}, nil
		},
	}
	router := gin.New()
	router.Use(authenticate(sessions, nil, blogOrigin))
	agentHandler{AgentOptions{Client: client, ReadyTimeout: time.Second, IdleTimeout: time.Second}}.register(router)
	subscribe := func(cursor string) *obs04SSERecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID+"/events", nil)
		addAuthorSession(req, "same-session", blogUserID)
		if cursor != "" {
			req.Header.Set("Last-Event-ID", cursor)
		}
		out := &obs04SSERecorder{ResponseRecorder: httptest.NewRecorder()}
		router.ServeHTTP(out, req)
		return out
	}
	if out := subscribe(""); out.Code != 200 || out.Body.String() != "id: saved\ndata: {}\n\n" {
		t.Fatalf("首次订阅失败：%d %s", out.Code, out.Body)
	}
	sessions.principal.Permissions = []string{"article.read"}
	out := subscribe("saved")
	if out.Code != 403 || out.Flushed || reads != 1 || streams != 1 || len(sessions.authenticated) != 2 || len(responseCookies(t, out.ResponseRecorder)) != 0 {
		t.Fatalf("撤权后应在进入 Agent 前拒绝，保留登录：HTTP %d 查询 %d 订阅 %d", out.Code, reads, streams)
	}
}
