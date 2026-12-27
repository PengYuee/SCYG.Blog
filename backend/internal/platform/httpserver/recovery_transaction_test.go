package httpserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func Test_Recovery_preserves_Gin_routing_errors(t *testing.T) {
	const login = "/api/v1/auth/login"
	for _, tc := range []struct {
		name, path       string
		methodNotAllowed bool
		status           int
		body, allow      string
	}{
		{"unknown path", "/missing", false, http.StatusNotFound, "404 page not found", ""},
		{"removed login POST", login, false, http.StatusNotFound, "404 page not found", ""},
		{"method check enabled", login, true, http.StatusMethodNotAllowed, "405 method not allowed", http.MethodGet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, logs := testServer(t, func(router *gin.Engine) error {
				router.HandleMethodNotAllowed = tc.methodNotAllowed
				router.GET(login, func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
				return nil
			})
			request := httptest.NewRequest(http.MethodPost, tc.path, nil)
			request.Header.Set("Origin", "https://allowed.example")
			response := httptest.NewRecorder()

			server.Handler().ServeHTTP(response, request)

			if response.Code != tc.status || response.Body.String() != tc.body {
				t.Fatalf("status=%d body=%q, want %d %q", response.Code, response.Body.String(), tc.status, tc.body)
			}
			if response.Header().Get("Allow") != tc.allow || response.Header().Get("Access-Control-Allow-Origin") != request.Header.Get("Origin") {
				t.Fatalf("unexpected routing or CORS headers: %v", response.Header())
			}
			var access struct {
				Status int `json:"status_code"`
			}
			if err := json.Unmarshal(logs.Bytes(), &access); err != nil || access.Status != tc.status {
				t.Fatalf("expected one access record with status %d: %s", tc.status, logs)
			}
		})
	}
}

func Test_Recovery_custom_error_body_inherits_pending_status(t *testing.T) {
	server, _ := testServer(t, func(router *gin.Engine) error {
		router.NoRoute(func(ctx *gin.Context) {
			if _, err := ctx.Writer.WriteString("not here"); err != nil {
				t.Error(err)
			}
		})
		return nil
	})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if response.Code != http.StatusNotFound || response.Body.String() != "not here" {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}
}

func Test_Recovery_discards_partial_response_for_all_panic_values(t *testing.T) {
	t.Run("string", func(t *testing.T) { assertSafeRecoveredResponse(t, func() { panic("secret panic string") }) })
	t.Run("error", func(t *testing.T) { assertSafeRecoveredResponse(t, func() { panic(errors.New("secret panic error")) }) })
	t.Run("nil", func(t *testing.T) {
		assertSafeRecoveredResponse(t, func() {
			var value any
			if err := json.Unmarshal([]byte("null"), &value); err != nil {
				t.Fatalf("decode nil: %v", err)
			}
			panic(value)
		})
	})
}

func assertSafeRecoveredResponse(t *testing.T, panicHandler func()) {
	t.Helper()
	server, logs := testServer(t, func(router *gin.Engine) error {
		router.GET("/partial-panic", func(ctx *gin.Context) {
			ctx.Header("X-Secret-Prefix", "secret-header")
			ctx.Status(http.StatusAccepted)
			if _, err := ctx.Writer.WriteString("secret-prefix"); err != nil {
				t.Errorf("write prefix: %v", err)
			}
			panicHandler()
		})
		return nil
	})
	request := httptest.NewRequest(http.MethodGet, "/partial-panic", nil)
	request.Header.Set("X-Request-ID", "request-safe")
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}
	if response.Body.String() != `{"error":"internal_error"}` {
		t.Fatalf("body=%q", response.Body.String())
	}
	if response.Header().Get("X-Secret-Prefix") != "" {
		t.Fatalf("secret header leaked: %q", response.Header().Get("X-Secret-Prefix"))
	}
	if strings.Contains(response.Body.String(), "secret") || strings.Contains(logs.String(), "secret panic") {
		t.Fatalf("secret leaked response=%q logs=%s", response.Body.String(), logs.String())
	}
	if !strings.Contains(logs.String(), "request-safe") {
		t.Fatalf("request fields missing: %s", logs.String())
	}
}
