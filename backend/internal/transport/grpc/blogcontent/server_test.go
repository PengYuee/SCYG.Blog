package blogcontent

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	blogv1 "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/blog/v1"
	identityauth "github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

type testAccounts struct{ account *user.User }

func (accounts testAccounts) FindByID(_ context.Context, id user.ID) (*user.User, error) {
	if accounts.account == nil || accounts.account.ID != id {
		return nil, user.ErrNotFound
	}
	return accounts.account, nil
}

func linkedAccount(id user.ID) *user.User {
	return &user.User{ID: id, IAMIssuer: "https://iam.example.test/", IAMUserID: "265ecdb7-00ac-4147-b9e7-315cb59f2187", CreatedAt: time.Now().UTC()}
}

func TestInternalIdentityIsNotWriteAuthorization(t *testing.T) {
	validUser := "abcdef0123456789abcdef0123456789"
	validKey := "12345678-1234-4234-8234-123456789abc"
	id, err := user.ParseID(validUser)
	if err != nil {
		t.Fatal(err)
	}
	account := linkedAccount(id)
	server := &Server{dependencies: Dependencies{Users: testAccounts{account: account}}}
	for _, key := range []string{"", "12345678-1234-1234-8234-123456789abc", "12345678-1234-4234-7234-123456789abc", "12345678-1234-4234-8234-123456789abz", validKey + "\n"} {
		if err := operationID(key); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("key %q accepted: %v", key, err)
		}
	}
	if _, err := server.businessContext(t.Context(), "invalid"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid subject=%v", err)
	}
	if _, err := server.businessContext(t.Context(), "11111111111111111111111111111111"); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing subject=%v", err)
	}
	for _, subject := range []string{validUser, "invalid", "11111111111111111111111111111111"} {
		if response, err := server.CreateArticle(t.Context(), &blogv1.CreateArticleRequest{UserId: subject, OperationId: validKey}); status.Code(err) != codes.PermissionDenied || response != nil {
			t.Fatalf("write subject=%s err=%v", subject, err)
		}
	}
	if err := operationID("12345678-1234-4234-A234-123456789ABC"); err != nil {
		t.Fatal(err)
	}
	ctx, err := server.businessContext(t.Context(), validUser)
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := identityauth.PrincipalFromContext(ctx)
	if !ok || principal.UserID.String() != validUser {
		t.Fatalf("business principal=%+v present=%t", principal, ok)
	}
}
