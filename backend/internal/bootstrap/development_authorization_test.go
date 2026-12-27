package bootstrap_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/bootstrap"
	module "github.com/PengYuee/SCYG.Blog/backend/internal/modules/content"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/image"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/blobstorage"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

func Test_Application_development_login_requires_business_permissions(t *testing.T) {
	// Given
	telemetry, database := &fakeTelemetry{}, &fakeDatabase{}
	dependencies := validDependencies(telemetry, database, &fakeMigration{version: migrations.CurrentVersion}, &fakeServer{})
	var capturedAuthorizer module.Authorizer
	var capturedAuthor module.CurrentAuthorProvider
	var capturedPolicy image.Policy
	dependencies.NewImage = func(_ bootstrap.Database, authorizer module.Authorizer, author module.CurrentAuthorProvider, _ *blobstorage.Filesystem, policy image.Policy, _ module.Clock) (*image.Service, error) {
		capturedAuthorizer, capturedAuthor, capturedPolicy = authorizer, author, policy
		return &image.Service{}, nil
	}
	path := filepath.Join(t.TempDir(), "development.yaml")
	yaml := "app:\n  env: development\ndatabase:\n  dsn: postgres://postgres:postgres@localhost:5432/scyg?sslmode=disable\narticle_images:\n  pending_ttl: 2h\n  orphan_grace: 3h\n  cleanup_interval: 30m\n  upload_request_bytes: 2048\n  max_file_bytes: 1024\n  max_pixels: 100\n  max_dimension: 10\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	// When
	app, err := bootstrap.New(context.Background(), bootstrap.Options{ConfigFile: path, LogWriter: &bytes.Buffer{}}, dependencies)
	// Then
	if err != nil {
		t.Fatal(err)
	}
	const localID = "0123456789abcdef0123456789abcdef"
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{UserID: localID})
	full := auth.WithPrincipal(t.Context(), auth.Principal{UserID: localID, AllPermissions: true})
	for _, action := range []module.Action{article.ActionCreateArticle, image.ActionUploadArticleImage} {
		if authorizeErr := capturedAuthorizer.Authorize(ctx, action, module.Resource{Kind: "article"}); !errors.Is(authorizeErr, module.ErrPermissionDenied) {
			t.Fatalf("零权限账号执行 %s 未被拒绝：%v", action, authorizeErr)
		}
		if err := capturedAuthorizer.Authorize(full, action, module.Resource{Kind: "article"}); err != nil {
			t.Fatalf("全权限账号执行 %s 被拒绝：%v", action, err)
		}
	}
	author, authorErr := capturedAuthor.CurrentAuthor(ctx)
	if authorErr != nil || author.String() != localID {
		t.Fatalf("本地用户标识不匹配：author=%s err=%v", author.String(), authorErr)
	}
	if capturedPolicy.MaxFileBytes() != 1024 || capturedPolicy.MaxPixels() != 100 || capturedPolicy.MaxDimension() != 10 || capturedPolicy.PendingTTL() != 2*time.Hour || capturedPolicy.OrphanGrace() != 3*time.Hour {
		t.Fatalf("图片策略未完整注入：%+v", capturedPolicy)
	}
	if shutdownErr := app.Shutdown(context.Background()); shutdownErr != nil {
		t.Fatal(shutdownErr)
	}
}

func Test_Application_production_requires_authorized_principal(t *testing.T) {
	// Given
	telemetry, database := &fakeTelemetry{}, &fakeDatabase{}
	dependencies := validDependencies(telemetry, database, &fakeMigration{version: migrations.CurrentVersion}, &fakeServer{})
	var capturedAuthorizer module.Authorizer
	dependencies.NewImage = func(_ bootstrap.Database, authorizer module.Authorizer, _ module.CurrentAuthorProvider, _ *blobstorage.Filesystem, _ image.Policy, _ module.Clock) (*image.Service, error) {
		capturedAuthorizer = authorizer
		return &image.Service{}, nil
	}
	path := filepath.Join(t.TempDir(), "production.yaml")
	//nolint:gosec // synthetic DSN used only to exercise production authorization wiring.
	yaml := "app:\n  env: production\nauth:\n  jwt_secret: production-test-secret-012345678901234567890123\ndatabase:\n  dsn: postgres://postgres:postgres@localhost:5432/scyg?sslmode=disable\niam:\n  keys_dir: .\n"
	writeIAMKeys(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	// When
	app, err := bootstrap.New(context.Background(), bootstrap.Options{ConfigFile: path, LogWriter: &bytes.Buffer{}}, dependencies)
	// Then
	if err != nil {
		t.Fatal(err)
	}
	authorizeErr := capturedAuthorizer.Authorize(t.Context(), article.ActionCreateArticle, module.Resource{Kind: "article"})
	if !errors.Is(authorizeErr, module.ErrPermissionDenied) {
		t.Fatalf("生产环境未认证时应拒绝创建，实际 %v", authorizeErr)
	}
	creator := auth.WithPrincipal(t.Context(), auth.Principal{UserID: logAuthorID, Permissions: []string{"article.create"}})
	if err := capturedAuthorizer.Authorize(creator, article.ActionCreateArticle, module.Resource{Kind: "article"}); err != nil {
		t.Fatalf("已授权的生产用户不能创建文章：%v", err)
	}
	if shutdownErr := app.Shutdown(context.Background()); shutdownErr != nil {
		t.Fatal(shutdownErr)
	}
}

func writeIAMKeys(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"blog-web.key", "blog-api.key", "blog-service.key"} {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blog.session"), key, 0o600); err != nil {
		t.Fatal(err)
	}
}

func Test_Application_development_and_test_reject_unauthenticated_uploads(t *testing.T) {
	for _, environment := range []string{"development", "test"} {
		t.Run(environment, func(t *testing.T) {
			// Given
			telemetry, database := &fakeTelemetry{}, &fakeDatabase{}
			dependencies := validDependencies(telemetry, database, &fakeMigration{version: migrations.CurrentVersion}, &fakeServer{})
			var capturedAuthorizer module.Authorizer
			dependencies.NewImage = func(_ bootstrap.Database, authorizer module.Authorizer, _ module.CurrentAuthorProvider, _ *blobstorage.Filesystem, _ image.Policy, _ module.Clock) (*image.Service, error) {
				capturedAuthorizer = authorizer
				return &image.Service{}, nil
			}
			path := filepath.Join(t.TempDir(), environment+".yaml")
			yaml := "app:\n  env: " + environment + "\ndatabase:\n  dsn: postgres://postgres:postgres@localhost:5432/scyg?sslmode=disable\n"
			if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
				t.Fatal(err)
			}

			// When
			app, err := bootstrap.New(context.Background(), bootstrap.Options{ConfigFile: path, LogWriter: &bytes.Buffer{}}, dependencies)
			// Then
			if err != nil {
				t.Fatal(err)
			}
			authorizeErr := module.AuthorizerOrDeny(capturedAuthorizer).Authorize(context.Background(), image.ActionUploadArticleImage, module.Resource{Kind: "article_image"})
			if !errors.Is(authorizeErr, module.ErrPermissionDenied) {
				t.Fatalf("%s 未认证时应拒绝上传，实际 %v", environment, authorizeErr)
			}
			if shutdownErr := app.Shutdown(context.Background()); shutdownErr != nil {
				t.Fatal(shutdownErr)
			}
		})
	}
}
