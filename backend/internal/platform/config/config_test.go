package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
)

const secretSentinel = "task3-" + "secret-sentinel"

func Test_Config_defaults_file_environment_precedence(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "app:\n  env: production\n  log_level: warn\nauth:\n  jwt_secret: production-test-secret-012345678901234567890123\nhttp:\n  host: file-host\n  port: 9090\ndatabase:\n  dsn: postgres://file:" + "pass" + "word@localhost:5432/blog?sslmode=disable\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCYG_HTTP_HOST", "env-host")
	t.Setenv("SCYG_DATABASE_DSN", "postgres://env:"+secretSentinel+"@localhost:5432/blog?sslmode=disable")
	t.Setenv("SCYG_LOG_ROOT", t.TempDir())

	// When
	cfg, err := config.Load(config.Options{File: path})
	// Then
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.HTTP().Host() != "env-host" || cfg.HTTP().Port() != 9090 {
		t.Fatalf("unexpected http config: %+v", cfg.HTTP())
	}
	if cfg.App().Environment() != config.EnvironmentProduction || cfg.App().LogLevel() != config.LogLevelWarn {
		t.Fatalf("unexpected app config: %+v", cfg.App())
	}
	if cfg.LogFile().Root != "" {
		t.Fatal("production must not also write development log files")
	}
	if cfg.Database().DSN().String() != "[REDACTED]" {
		t.Fatalf("dsn String leaked: %s", cfg.Database().DSN().String())
	}
	if strings.Contains(cfg.String(), secretSentinel) {
		t.Fatal("config String leaked sentinel")
	}
}

func Test_Config_defaults_apply_without_optional_file(t *testing.T) {
	// Given / When
	cfg, err := config.Load(config.Options{DisableEnvironment: true})
	// Then
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	if cfg.HTTP().Port() != 8080 || cfg.HTTP().ReadTimeout() != 15*time.Second {
		t.Fatalf("unexpected defaults: %+v", cfg.HTTP())
	}
	want := config.LogFile{MaxBytes: 50_000_000, MaxTotalBytes: 500_000_000, MaxAge: 168 * time.Hour, AutoClean: true}
	if cfg.LogFile() != want {
		t.Fatalf("unexpected log defaults: %+v", cfg.LogFile())
	}
}

func Test_Config_log_file_environment_overrides_yaml(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(path, []byte("log:\n  max_bytes: 1000\n  max_total_bytes: 3000\n  max_age: 24h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCYG_LOG_ROOT", root)
	t.Setenv("SCYG_LOG_MAX_BYTES", "2000")
	t.Setenv("SCYG_LOG_AUTO_CLEAN", "false")

	cfg, err := config.Load(config.Options{File: path})

	want := config.LogFile{Root: root, MaxBytes: 2000, MaxTotalBytes: 3000, MaxAge: 24 * time.Hour, AutoClean: false}
	if err != nil || cfg.LogFile() != want {
		t.Fatalf("log=%+v, want %+v, err=%v", cfg.LogFile(), want, err)
	}
}

func Test_Config_invalid_values_fail_in_stable_order_without_secrets(t *testing.T) {
	tests := []struct{ name, key, value, field string }{
		{"dsn", "SCYG_DATABASE_DSN", "postgres://user:" + secretSentinel + "@", "database.dsn"},
		{"proxy", "SCYG_HTTP_TRUSTED_PROXIES", "not-a-proxy", "http.trusted_proxies"},
		{"log level", "SCYG_APP_LOG_LEVEL", "verbose", "app.log_level"},
		{"relative log root", "SCYG_LOG_ROOT", "relative/logs", "log.root"},
		{"duration", "SCYG_HTTP_READ_TIMEOUT", "0s", "http.read_timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given
			t.Setenv(tt.key, tt.value)

			// When
			_, err := config.Load(config.Options{})

			// Then
			if err == nil {
				t.Fatal("expected validation error")
			}
			var validationErr *config.ValidationError
			if !errors.As(err, &validationErr) {
				t.Fatalf("expected ValidationError, got %T: %v", err, err)
			}
			if validationErr.Field != tt.field {
				t.Fatalf("field=%q want %q", validationErr.Field, tt.field)
			}
			if strings.Contains(err.Error(), secretSentinel) {
				t.Fatal("error leaked sentinel")
			}
		})
	}
}

func Test_Config_explicit_broken_file_returns_contextual_typed_error(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(path, []byte("http: ["), 0o600); err != nil {
		t.Fatal(err)
	}

	// When
	_, err := config.Load(config.Options{File: path})

	// Then
	var fileErr *config.FileError
	if !errors.As(err, &fileErr) {
		t.Fatalf("expected FileError, got %T: %v", err, err)
	}
	if fileErr.Path != path {
		t.Fatalf("path=%q want %q", fileErr.Path, path)
	}
}

func Test_Config_rejects_non_origin_CORS_values(t *testing.T) {
	invalidOrigins := []string{
		"https://example.com/path",
		"https://example.com?query=value",
		"https://user@example.com",
		"https://example.com#fragment",
	}
	for _, origin := range invalidOrigins {
		t.Run(origin, func(t *testing.T) {
			// Given
			t.Setenv("SCYG_HTTP_CORS_ALLOWED_ORIGINS", origin)

			// When
			_, err := config.Load(config.Options{})

			// Then
			var validationErr *config.ValidationError
			if !errors.As(err, &validationErr) || validationErr.Field != "http.cors_allowed_origins" {
				t.Fatalf("origin %q accepted or wrong error: %v", origin, err)
			}
		})
	}
}

func Test_Config_public_values_expose_no_mutable_fields(t *testing.T) {
	// Given
	cfg, err := config.Load(config.Options{})
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	// When / Then
	for _, value := range []any{cfg.App(), cfg.HTTP(), cfg.Database(), cfg.Telemetry()} {
		typeOfValue := reflect.TypeOf(value)
		for index := range typeOfValue.NumField() {
			if typeOfValue.Field(index).IsExported() {
				t.Fatalf("%s exposes mutable field %s", typeOfValue, typeOfValue.Field(index).Name)
			}
		}
	}
}

func Test_Config_file_loads_all_runtime_keys(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "config.yaml")
	//nolint:gosec // synthetic credentials exercise runtime YAML parsing only.
	yaml := "app:\n  env: test\n  log_level: debug\nhttp:\n  host: 127.0.0.1\n  port: 9091\n  read_header_timeout: 2s\n  read_timeout: 3s\n  write_timeout: 4s\n  idle_timeout: 5s\n  shutdown_timeout: 6s\n  trusted_proxies: [127.0.0.1]\n  cors_allowed_origins: [http://localhost:5173]\ndatabase:\n  dsn: postgres://postgres:secret@localhost:5432/blog\n  max_open_conns: 12\n  max_idle_conns: 4\n  conn_max_lifetime: 20m\ntelemetry:\n  otlp_endpoint: http://localhost:4318\nqa:\n  postgres_admin_dsn: postgres://postgres:qa-secret@localhost:5432/postgres\n  database_prefix: scyg_qa_\n  command_timeout: 30s\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	// When
	cfg, err := config.Load(config.Options{File: path})

	// Then
	if err != nil || cfg.App().Environment() != config.EnvironmentTest || cfg.HTTP().Port() != 9091 || cfg.Database().MaxOpenConns() != 12 || cfg.Telemetry().OTLPEndpoint() != "http://localhost:4318" {
		t.Fatalf("cfg=%s err=%v", cfg, err)
	}
}

func Test_Config_missing_explicit_local_file_returns_Chinese_error(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "config.local.yaml")

	// When
	_, err := config.Load(config.Options{File: path})

	// Then
	if err == nil || !strings.Contains(err.Error(), "读取配置文件失败") {
		t.Fatalf("err=%v", err)
	}
}

func Test_Config_rejects_placeholder_database_password(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "config.local.yaml")
	yaml := "database:\n  dsn: postgres://postgres:请填写密码@47.108.49.168:5432/blog\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	// When
	_, err := config.Load(config.Options{File: path})

	// Then
	if err == nil || !strings.Contains(err.Error(), "请先填写") {
		t.Fatalf("err=%v", err)
	}
}
