package rest

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/agent/v1"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/authentication"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/httpserver"
)

const (
	obs04RunID    = "run_0123456789abcdef0123456789abcdef"
	obs04AuthorID = "abcdef0123456789abcdef0123456789"
)

type obs04AgentClient struct {
	AgentClient
	create    func(*pb.CreateRunRequest) (*pb.Run, error)
	get       func(*pb.GetRunRequest) (*pb.Run, error)
	subscribe func(*pb.StreamRunEventsRequest) (grpc.ServerStreamingClient[pb.RunEventFrame], error)
}

func (client obs04AgentClient) CreateRun(_ context.Context, request *pb.CreateRunRequest) (*pb.Run, error) {
	return client.create(request)
}

func (client obs04AgentClient) GetRun(_ context.Context, request *pb.GetRunRequest) (*pb.Run, error) {
	return client.get(request)
}

func (client obs04AgentClient) StreamRunEvents(_ context.Context, request *pb.StreamRunEventsRequest) (grpc.ServerStreamingClient[pb.RunEventFrame], error) {
	return client.subscribe(request)
}

func obs04Run() *pb.Run {
	run := testAgentRun()
	run.RunId = obs04RunID
	return run
}

func obs04AgentRoutes(client AgentClient) httpserver.MountRoutes {
	return func(engine *gin.Engine) error {
		sessions := &browserSessions{principal: identityauth.Principal{
			UserID: obs04AuthorID, Subject: iamSubject, Permissions: []string{"article.read", "ai.use"},
		}}
		engine.Use(authenticate(sessions, nil, blogOrigin))
		agentHandler{AgentOptions{Client: client, ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second}}.register(engine)
		return nil
	}
}

func TestOBS04AuthenticatedDenialLogsOnlyLocalIdentity(t *testing.T) {
	var logs bytes.Buffer
	sessions := &browserSessions{principal: identityauth.Principal{UserID: obs04AuthorID, Subject: iamSubject}}
	handler := obs04HTTPHandler(t, &logs, func(engine *gin.Engine) error {
		engine.Use(authenticate(sessions, nil, blogOrigin))
		agentHandler{}.register(engine)
		return nil
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID, nil)
	addAuthorSession(request, "obs04-author-credential", obs04AuthorID)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	record := obs04AccessRecord(t, &logs, request, response, http.StatusForbidden)
	obs04AssertFields(t, record, map[string]any{"user_id": obs04AuthorID, "user_source": "blog"}, "run_id", "content_scope")
	obs04AssertNotLogged(t, &logs, iamSubject, "obs04-author-credential")
}

func TestOBS04CreatorRunAccessLog(t *testing.T) {
	const payload = `{"prompt":"obs04-request-body-marker"}`
	const result = `{"text":"obs04-response-body-marker"}`
	var logs bytes.Buffer
	handler := obs04HTTPHandler(t, &logs, obs04AgentRoutes(obs04AgentClient{
		create: func(request *pb.CreateRunRequest) (*pb.Run, error) {
			if request.GetUserId() != obs04AuthorID || string(request.GetJsonPayload()) != payload {
				t.Errorf("incorrect author or payload forwarded to Agent")
			}
			run := obs04Run()
			run.ResultJson = []byte(result)
			return run, nil
		},
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat", strings.NewReader(payload))
	sameOrigin(request)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "a9ab8550-a044-4e78-b17d-5ea7d0bb380c")
	addAuthorSession(request, "obs04-author-credential", obs04AuthorID)
	request.Header.Set("X-Request-ID", "obs04-create")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	record := obs04AccessRecord(t, &logs, request, response, http.StatusAccepted)
	if response.Header().Get("X-Request-ID") != "obs04-create" || !strings.Contains(response.Body.String(), result) {
		t.Fatalf("incorrect create response: %v %s", response.Header(), response.Body)
	}
	obs04AssertFields(t, record, map[string]any{
		"run_id": obs04RunID, "content_scope": "author", "user_id": obs04AuthorID, "user_source": "blog",
	}, "sse_has_cursor", "sse_end_reason")
	obs04AssertNotLogged(t, &logs, "obs04-request-body-marker", "obs04-response-body-marker", "obs04-author-credential")
}

func TestOBS04UnverifiedRunIsNotAssociated(t *testing.T) {
	publicRun := obs04Run()
	publicRun.ContentScope = pb.ContentScope_CONTENT_SCOPE_PUBLIC
	publicRun.Capability = pb.AgentCapability_AGENT_CAPABILITY_SEARCH
	for _, tc := range []struct {
		name, suffix string
		run          *pb.Run
		err          error
	}{
		{name: "cross-scope", run: publicRun},
		{name: "unverified path ID", err: status.Error(codes.NotFound, "obs04-upstream-detail")},
		{name: "cross-scope SSE", suffix: "/events", run: publicRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := obs04HTTPHandler(t, &logs, obs04AgentRoutes(obs04AgentClient{
				get: func(*pb.GetRunRequest) (*pb.Run, error) { return tc.run, tc.err },
			}))
			request := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID+tc.suffix, nil)
			addAuthorSession(request, "obs04-author-credential", obs04AuthorID)
			response := &obs04SSERecorder{ResponseRecorder: httptest.NewRecorder()}

			handler.ServeHTTP(response, request)

			record := obs04AccessRecord(t, &logs, request, response.ResponseRecorder, http.StatusNotFound)
			obs04AssertFields(t, record, map[string]any{"user_id": obs04AuthorID, "user_source": "blog"},
				"run_id", "content_scope", "sse_has_cursor", "sse_end_reason")
			obs04AssertNotLogged(t, &logs, "obs04-upstream-detail")
		})
	}
}

func TestOBS04AnonymousPublicRunHasNoLoggedUser(t *testing.T) {
	tokens, err := authentication.NewPublicSearchTokens([]byte(strings.Repeat("p", 32)), "blog", time.Hour, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := tokens.Issue()
	if err != nil {
		t.Fatal(err)
	}
	subject, err := tokens.Verify(token)
	if err != nil || subject == "" {
		t.Fatalf("expected a test anonymous subject: %v", err)
	}
	run := obs04Run()
	run.ContentScope = pb.ContentScope_CONTENT_SCOPE_PUBLIC
	run.Capability = pb.AgentCapability_AGENT_CAPABILITY_SEARCH
	var logs bytes.Buffer
	handler := obs04HTTPHandler(t, &logs, func(engine *gin.Engine) error {
		engine.Use(authenticate(&browserSessions{}, tokens, blogOrigin))
		engine.GET("/api/v1/runs/:runId", func(ctx *gin.Context) {
			// 保留生产鉴权及 Run 响应，只略过需要 Redis 的限流。
			agentHandler{}.respond(ctx, http.StatusOK, run, nil)
		})
		return nil
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	addSession(request, "obs04-author-credential")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	record := obs04AccessRecord(t, &logs, request, response, http.StatusOK)
	obs04AssertFields(t, record, map[string]any{"run_id": obs04RunID, "content_scope": "public"},
		"user_id", "user_source", "sse_has_cursor", "sse_end_reason")
	obs04AssertNotLogged(t, &logs, subject, token, "obs04-author-credential")
}

type obs04SSERecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (recorder *obs04SSERecorder) SetWriteDeadline(deadline time.Time) error {
	recorder.deadline = deadline
	return nil
}

type obs04EventStream struct {
	grpc.ServerStreamingClient[pb.RunEventFrame]
	frame      string
	end        error
	disconnect context.CancelFunc
}

func (*obs04EventStream) Header() (metadata.MD, error) {
	return metadata.Pairs("scyg-subscription-ready", "1"), nil
}

func (stream *obs04EventStream) Recv() (*pb.RunEventFrame, error) {
	if stream.frame == "" {
		if stream.disconnect != nil {
			stream.disconnect()
		}
		return nil, stream.end
	}
	frame := &pb.RunEventFrame{Frame: []byte(stream.frame)}
	stream.frame = ""
	return frame, nil
}

func TestOBS04ClientDisconnectAfterSSEHeaders(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs bytes.Buffer
	handler := obs04HTTPHandler(t, &logs, obs04AgentRoutes(obs04AgentClient{
		get: func(*pb.GetRunRequest) (*pb.Run, error) { return obs04Run(), nil },
		subscribe: func(*pb.StreamRunEventsRequest) (grpc.ServerStreamingClient[pb.RunEventFrame], error) {
			return &obs04EventStream{end: context.Canceled, disconnect: cancel}, nil
		},
	}))
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/runs/"+obs04RunID+"/events", nil)
	addAuthorSession(request, "obs04-author-credential", obs04AuthorID)
	response := &obs04SSERecorder{ResponseRecorder: httptest.NewRecorder()}

	handler.ServeHTTP(response, request)

	record := obs04AccessRecord(t, &logs, request, response.ResponseRecorder, http.StatusOK)
	obs04AssertFields(t, record, map[string]any{"run_id": obs04RunID, "sse_end_reason": "client_closed"})
}

func TestOBS04SSEReconnectHasSeparateRequestAndExitReason(t *testing.T) {
	const cursor = "obs04-opaque-resume-marker"
	const frame = "id: " + cursor + "\ndata: obs04-sse-data-marker\n\n"
	var logs bytes.Buffer
	subscriptions := 0
	handler := obs04HTTPHandler(t, &logs, obs04AgentRoutes(obs04AgentClient{
		get: func(*pb.GetRunRequest) (*pb.Run, error) { return obs04Run(), nil },
		subscribe: func(request *pb.StreamRunEventsRequest) (grpc.ServerStreamingClient[pb.RunEventFrame], error) {
			subscriptions++
			if subscriptions == 1 {
				if request.AfterEventId != nil {
					t.Error("initial subscribe unexpectedly forwarded a cursor")
				}
				return &obs04EventStream{frame: frame, end: io.EOF}, nil
			}
			if request.GetAfterEventId() != cursor {
				t.Error("reconnect did not forward the previous event ID")
			}
			return &obs04EventStream{end: status.Error(codes.Unavailable, "obs04-sse-upstream-detail")}, nil
		},
	}))
	var firstID string
	for _, endReason := range []string{"upstream_eof", "upstream_error"} {
		reconnect := firstID != ""
		logs.Reset()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+obs04RunID+"/events", nil)
		addAuthorSession(request, "obs04-author-credential", obs04AuthorID)
		if reconnect {
			request.Header.Set("Last-Event-ID", cursor)
		}
		response := &obs04SSERecorder{ResponseRecorder: httptest.NewRecorder()}

		handler.ServeHTTP(response, request)

		record := obs04AccessRecord(t, &logs, request, response.ResponseRecorder, http.StatusOK)
		if response.Header().Get("Content-Type") != "text/event-stream" || response.deadline.IsZero() || !response.Flushed {
			t.Fatalf("expected a flushed SSE response with a write deadline: %v", response.Header())
		}
		id := response.Header().Get("X-Request-ID")
		if reconnect {
			if id == firstID {
				t.Errorf("reconnect reused the initial request ID %q", id)
			}
		} else {
			firstID = id
			if response.Body.String() != frame {
				t.Errorf("initial subscription did not send the event: %q", response.Body)
			}
		}
		obs04AssertFields(t, record, map[string]any{
			"run_id": obs04RunID, "content_scope": "author", "user_id": obs04AuthorID, "user_source": "blog",
			"sse_has_cursor": reconnect, "sse_end_reason": endReason,
		})
		obs04AssertNotLogged(t, &logs, cursor, "obs04-sse-data-marker", "obs04-sse-upstream-detail")
	}
}
