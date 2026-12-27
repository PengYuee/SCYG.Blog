package rest

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/httpserver"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

// 保留生产中间件和 JSON 日志处理器，只把输出替换成内存缓冲区。
func obs04HTTPHandler(t *testing.T, logs *bytes.Buffer, mount httpserver.MountRoutes) http.Handler {
	t.Helper()
	cfg, err := config.Load(config.Options{DisableEnvironment: true})
	if err != nil {
		t.Fatal(err)
	}
	console := slog.New(slog.DiscardHandler)
	access, err := observability.AccessLogger(console, logs, "info")
	if err != nil {
		t.Fatal(err)
	}
	server, err := httpserver.New(httpserver.Options{
		HTTP: cfg.HTTP(), Logger: console, AccessLogger: access, Mount: mount, AgentRequestTooLarge: AgentRequestTooLarge,
	})
	if err != nil {
		t.Fatal(err)
	}
	return server.Handler()
}

func obs04AccessRecord(t *testing.T, logs *bytes.Buffer, request *http.Request, response *httptest.ResponseRecorder, wantStatus int) map[string]any {
	t.Helper()
	id := response.Header().Get("X-Request-ID")
	if response.Code != wantStatus || id == "" {
		t.Fatalf("HTTP status=%d, want %d; request ID=%q", response.Code, wantStatus, id)
	}
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("want exactly one JSON access record: %v", err)
	}
	obs04AssertFields(t, record, map[string]any{
		"message": "http.request", "log_type": "access", "request_id": id,
		"method": request.Method, "path": request.URL.Path, "status_code": float64(wantStatus),
	})
	return record
}

func obs04AssertFields(t *testing.T, record, want map[string]any, absent ...string) {
	t.Helper()
	for key, value := range want {
		if record[key] != value {
			t.Errorf("access %s=%v, want %v", key, record[key], value)
		}
	}
	for _, key := range absent {
		if _, ok := record[key]; ok {
			t.Errorf("access %s should be omitted", key)
		}
	}
}

func obs04AssertNotLogged(t *testing.T, logs *bytes.Buffer, values ...string) {
	t.Helper()
	for i, value := range values {
		if strings.Contains(logs.String(), value) {
			t.Errorf("access log contains private fixture value at index %d", i)
		}
	}
}
