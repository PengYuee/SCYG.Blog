package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
)

func TestIAMRejectsUnsafeOriginsAndSharedIdentities(t *testing.T) {
	for _, tc := range []struct{ name, settings, field string }{
		{"issuer over HTTP", "issuer: http://iam.example.test/", "iam.issuer"},
		{"same host different ports", "issuer: https://blog.example.test:9000/\n  origin: https://blog.example.test:8443", "iam.origin"},
		{"callback instead of origin", "origin: https://blog.example.test/api/v1/auth/callback", "iam.origin"},
		{"login as resource", "web_id: blog-web\n  api_id: blog-web", "iam"},
		{"service as sync", "service_id: iam-sync", "iam"},
		{"idle exceeds lifetime", "idle: 2h\n  max_age: 1h", "iam"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "blog.yaml")
			if err := os.WriteFile(path, []byte("iam:\n  "+tc.settings+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(config.Options{File: path, DisableEnvironment: true})
			var invalid *config.ValidationError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("want error for %s, got %v", tc.field, err)
			}
		})
	}
}

func TestIAMProductionSeparatesRuntimeKeysFromMigrationAndSearch(t *testing.T) {
	secret := strings.Repeat("s", 32)
	path := filepath.Join(t.TempDir(), "blog.yaml")
	settings := "app:\n  env: production\nauth:\n  jwt_secret: " + secret + `
iam:
  issuer: https://iam.example.test/
  origin: https://blog.example.test
  idle: 1h
  max_age: 8h
public_search:
  prefix: scyg:isolated
`
	if err := os.WriteFile(path, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{File: path, DisableEnvironment: true})
	if err != nil {
		t.Fatalf("迁移加载配置不应要求 API 私钥：%v", err)
	}
	identity := cfg.IAM()
	if _, err := identity.KeysDir(); err == nil {
		t.Fatal("生产 API 未配置密钥目录")
	}
	if identity.Origin() != "https://blog.example.test" || identity.SettingsURL() != "https://iam.example.test/account" ||
		identity.Idle() != time.Hour || identity.MaxAge() != 8*time.Hour || identity.Prefix() != "scyg:isolated:blog:iam" {
		t.Fatal("IAM 使用了错误的来源、会话期限或 Redis 空间")
	}
	for _, key := range []string{secret, strings.Repeat("k", 31)} {
		if err := identity.ValidateSessionKey([]byte(key)); err == nil || strings.Contains(err.Error(), key) {
			t.Fatal("会话密钥必须独立、长度正确且不能写入错误")
		}
	}
	if err := identity.ValidateSessionKey([]byte(strings.Repeat("k", 32))); err != nil {
		t.Fatal(err)
	}
}
