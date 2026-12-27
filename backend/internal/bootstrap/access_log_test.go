package bootstrap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/PengYuee/SCYG.Blog/backend/internal/bootstrap"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/httpserver"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
	"github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest"
	contentrest "github.com/PengYuee/SCYG.Blog/backend/internal/transport/rest/content"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

const logAuthorID = "0123456789abcdef0123456789abcdef"

// 请求只携带 Cookie 名值对。安全属性在登录响应测试中验证。
func addLogSession(req *http.Request) {
	req.Header.Add("Cookie", "__Host-blog-session=generation; __Host-blog-session-generation=private-credential")
}

type logSession struct{ rest.SessionService }

func (logSession) Authenticate(_ context.Context, id string) (identityauth.Principal, error) {
	if id != "private-credential" {
		return identityauth.Principal{}, identityauth.ErrNoSession
	}
	return identityauth.Principal{UserID: logAuthorID}, nil
}

type logProfiles struct{}

func (logProfiles) Display(context.Context, []string) map[string]user.Profile {
	panic("private-panic")
}

func (logProfiles) DisplayLocal(context.Context, []string) map[string]user.Profile {
	return map[string]user.Profile{logAuthorID: {Nickname: "日志作者"}}
}

type logArticles struct {
	contentrest.ArticleQueryService
}

func (logArticles) List(context.Context, article.List) (article.Page, error) {
	return article.Page{Number: 1, Size: 20, TotalItems: 1, TotalPages: 1, Items: []article.Result{{
		ID: 1, AuthorID: logAuthorID, Version: 1, ArticleTypeID: 1, ArticleTypeName: "示例", Title: "日志测试",
		Slug: "example", Digest: "摘要", Content: "private-response", Status: "published", CreatedAt: time.Now().UTC(),
	}}}, nil
}

// 使用实际配置、日志器、认证与 HTTP 中间件，不绑定端口，不连接数据库。
func accessHandler(t *testing.T, output *bytes.Buffer, root string) http.Handler {
	t.Helper()
	path := filepath.Join(t.TempDir(), "access.yaml")
	settings := fmt.Sprintf("log:\n  root: %q\narticle_images:\n  directory: %q\nhttp:\n  trusted_proxies: [192.0.2.1]\n", root, t.TempDir())
	if err := os.WriteFile(path, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := validDependencies(&fakeTelemetry{}, &fakeDatabase{}, &fakeMigration{version: migrations.CurrentVersion}, &fakeServer{})
	deps.NewLogger = observability.NewLogger
	// 管理查询直接走业务服务，零权限应在读取数据前被拒；不连接数据库。
	var articles *article.Service
	defaults := bootstrap.DefaultDependencies()
	deps.NewArticle = func(db bootstrap.Database, policy content.Authorizer, clock content.Clock) (*article.Service, error) {
		service, err := defaults.NewArticle(db, policy, clock)
		articles = service
		return service, err
	}
	deps.NewImage = defaults.NewImage
	deps.NewREST = func(options rest.Options) (func(*gin.Engine) error, error) {
		options.Origin = "https://blog.example.test"
		options.Login = logSession{options.Login}
		options.Profiles = logProfiles{}
		options.ArticleQueries = logArticles{articles}
		mount, err := rest.New(options)
		if err != nil {
			return nil, err
		}
		return func(engine *gin.Engine) error {
			engine.Use(func(ctx *gin.Context) {
				if ctx.FullPath() == "/api/v1/auth/me" {
					ctx.Status(http.StatusAccepted)
				}
				ctx.Next()
			})
			return mount(engine)
		}, nil
	}
	var handler http.Handler
	deps.NewHTTP = func(options httpserver.Options) (bootstrap.HTTPServer, error) {
		server, err := httpserver.New(options)
		if err == nil {
			handler = server.Handler()
		}
		return server, err
	}
	app, err := bootstrap.New(t.Context(), bootstrap.Options{ConfigFile: path, LogWriter: output}, deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	})
	if handler == nil {
		t.Fatal("应用未装配 HTTP 处理器")
	}
	return handler
}

func Test_AccessLog_final_response_has_one_correlated_JSON_record(t *testing.T) {
	for _, tc := range []struct {
		name, path, id, level string
		status                int
		session, author       bool
	}{
		{"public", "/api/v1/articles", "gateway-check", "INFO", 200, true, false},
		{"unauthorized", "/api/v1/manage/articles", "", "WARN", 401, false, false},
		{"denied", "/api/v1/manage/articles", "request-403", "WARN", 403, true, true},
		{"recovered panic", "/api/v1/auth/me", "request-500", "ERROR", 500, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var console bytes.Buffer
			handler := accessHandler(t, &console, root)
			req := httptest.NewRequest(http.MethodGet, tc.path+"?q=private-query", nil)
			req.RemoteAddr = "192.0.2.1:4567"
			req.Header.Set("X-Forwarded-For", "203.0.113.42")
			req.Header.Set("X-Request-ID", tc.id)
			req.Header.Set("User-Agent", "Browser/1.0")
			req.Header.Set("Cookie", "session=private-cookie")
			if tc.session {
				addLogSession(req)
			}
			if tc.path == "/api/v1/manage/articles" {
				req.Header.Set("X-Expected-User-Id", logAuthorID)
			}
			if tc.name == "public" {
				req.Header.Set("Authorization", "Bearer private-credential")
			}
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, req)

			id := response.Header().Get("X-Request-ID")
			if response.Code != tc.status || id == "" || (tc.id != "" && id != tc.id) {
				t.Fatalf("HTTP %d, request ID %q", response.Code, id)
			}
			files, err := filepath.Glob(filepath.Join(root, "blog-backend", "*.log"))
			if err != nil || len(files) != 1 {
				t.Fatalf("expected one log file: %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(raw, []byte("\n")) != 1 || !bytes.HasSuffix(raw, []byte("\n")) {
				t.Fatalf("expected one complete line: %q", raw)
			}
			if strings.Contains(console.String(), "private-") || bytes.Contains(raw, []byte("private-")) {
				t.Fatal("private input, response or panic leaked to access log")
			}
			if strings.Count(console.String(), "msg=http.request ") != 1 || !strings.Contains(console.String(), "request_id="+id) {
				t.Fatalf("missing or duplicate text access event: %s", console.String())
			}
			var record map[string]any
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{
				"request_id": id, "method": "GET", "path": tc.path, "status_code": float64(tc.status),
				"client_ip": "203.0.113.42", "user_agent": "Browser/1.0", "level": tc.level,
				"service_name": "blog-backend", "log_type": "access", "message": "http.request",
			} {
				if record[key] != want {
					t.Errorf("%s=%v, want %v", key, record[key], want)
				}
			}
			if elapsed, ok := record["duration_ms"].(float64); !ok || elapsed < 0 {
				t.Errorf("duration_ms=%v", record["duration_ms"])
			}
			stamp, ok := record["timestamp"].(string)
			if _, err := time.Parse("2006-01-02T15:04:05.000Z", stamp); !ok || err != nil {
				t.Errorf("timestamp=%q: %v", stamp, err)
			}
			if version, ok := record["service_version"].(string); !ok || !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(version) {
				t.Errorf("invalid build identity %q", version)
			}
			_, hasID := record["user_id"]
			_, hasSource := record["user_source"]
			if hasID != tc.author || hasSource != tc.author || (tc.author && (record["user_id"] != logAuthorID || record["user_source"] != "blog")) {
				t.Errorf("wrong access identity: %v", record)
			}
		})
	}
}

func Test_AccessLog_file_failure_preserves_response_and_redacted_console(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	handler := accessHandler(t, &console, root)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/articles", nil)
	req.Header.Set("User-Agent", "private-user@example.org")
	req.Header.Set("X-Request-ID", "private-token-123")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, req)

	if response.Code != http.StatusOK || response.Header().Get("X-Request-ID") != "private-token-123" {
		t.Fatalf("logging changed the HTTP response: %d %v", response.Code, response.Header())
	}
	text := console.String()
	if strings.Contains(text, "private-") || !strings.Contains(text, "msg=http.request ") || !strings.Contains(text, "user_agent=[REDACTED]") {
		t.Fatalf("missing or unsafe fallback log: %s", text)
	}
}
