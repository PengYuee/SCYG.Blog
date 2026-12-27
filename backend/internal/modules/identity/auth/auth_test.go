package auth_test

import (
	"errors"
	"net/url"
	"reflect"
	"testing"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

// TestLogin_restoresLocalPrincipalWithFreshPermissions 验证会话不能沿用旧权限或补建关联。
func TestLogin_restoresLocalPrincipalWithFreshPermissions(t *testing.T) {
	f := newLoginFixture(t)
	ctx := t.Context()
	query, binding := f.begin(t, "/articles/42")
	result, err := f.service.Complete(ctx, query, binding)
	if err != nil || result.ReturnTo != "/articles/42" || result.SessionID == "" || result.SessionID == "opaque" {
		t.Fatalf("login failed or returned the wrong destination/session: %v", err)
	}
	if f.users.resolves != 1 || f.users.link != [2]string{testIssuer, testSubject} {
		t.Fatalf("unexpected association: %+v", f.users)
	}
	want := auth.Principal{UserID: testLocalID, Subject: testSubject, Permissions: []string{"article.read"}}
	got, err := f.service.Authenticate(ctx, result.SessionID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("principal=%+v err=%v, want %+v", got, err, want)
	}
	f.claims["permissions"] = []string{}
	got, err = f.service.Authenticate(ctx, result.SessionID)
	if err != nil || got.UserID != testLocalID || got.AllPermissions || len(got.Permissions) != 0 {
		t.Fatalf("after revocation: principal=%+v err=%v", got, err)
	}
	f.users.link = [2]string{}
	if got, err = f.service.Authenticate(ctx, result.SessionID); !errors.Is(err, user.ErrNotFound) || got.UserID != "" || f.users.resolves != 1 {
		t.Fatalf("missing link: principal=%+v err=%v resolves=%d", got, err, f.users.resolves)
	}
	if err := f.service.End(ctx, result.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Authenticate(ctx, result.SessionID); !errors.Is(err, auth.ErrNoSession) {
		t.Fatalf("ended session: %v", err)
	}
}

// TestLogin_distinguishesAdmissionFromPermissions 区分零权限、无法确认身份与撤销准入。
func TestLogin_distinguishesAdmissionFromPermissions(t *testing.T) {
	f := newLoginFixture(t)
	ctx := t.Context()
	delete(f.claims, "permissions")
	query, binding := f.begin(t, "/")
	result, err := f.service.Complete(ctx, query, binding)
	if err != nil || result.SessionID == "" {
		t.Fatalf("admitted user without permissions: %v", err)
	}
	f.claims["client_id"] = "other-web"
	if p, err := f.service.Authenticate(ctx, result.SessionID); err == nil || errors.Is(err, auth.ErrNoSession) || p.UserID != "" {
		t.Fatalf("wrong client: principal=%+v err=%v", p, err)
	}
	f.claims["client_id"] = "blog-web"
	p, err := f.service.Authenticate(ctx, result.SessionID)
	if err != nil || p.UserID != testLocalID || p.AllPermissions || len(p.Permissions) != 0 {
		t.Fatalf("recovered principal=%+v err=%v", p, err)
	}
	f.claims["session_active"] = false
	if p, err := f.service.Authenticate(ctx, result.SessionID); !errors.Is(err, auth.ErrNoSession) || p.UserID != "" {
		t.Fatalf("revoked admission: principal=%+v err=%v", p, err)
	}
	f.claims["session_active"] = true
	if _, err := f.service.Authenticate(ctx, result.SessionID); !errors.Is(err, auth.ErrNoSession) {
		t.Fatalf("revoked session restored: %v", err)
	}
}

// TestLogin_rejectsInvalidOrDeniedCallbacks 验证拒绝与无效回调均消耗尝试，不换码或建号。
func TestLogin_rejectsInvalidOrDeniedCallbacks(t *testing.T) {
	f := newLoginFixture(t)
	for _, tc := range []struct {
		name  string
		query url.Values
		want  error
	}{
		{"missing code", url.Values{}, auth.ErrInvalidCallback},
		{"duplicate code", url.Values{"code": {"one", "two"}}, auth.ErrInvalidCallback},
		{"invalid response", url.Values{"error": {"invalid_request"}}, auth.ErrInvalidCallback},
		{"access denied", url.Values{"error": {"access_denied"}}, auth.ErrDenied},
		{"consent required", url.Values{"error": {"consent_required"}}, auth.ErrDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, binding := f.begin(t, "/")
			tc.query.Set("state", query.Get("state"))
			if result, err := f.service.Complete(t.Context(), tc.query, binding); !errors.Is(err, tc.want) || result != (auth.CallbackResult{}) {
				t.Fatalf("callback error=%v, want %v and no session", err, tc.want)
			}
			if _, err := f.service.Complete(t.Context(), query, binding); !errors.Is(err, auth.ErrInvalidCallback) {
				t.Fatalf("replayed callback: %v", err)
			}
			if f.exchanges != 0 || f.users.resolves != 0 || len(f.store.values) != 0 {
				t.Fatal("rejected callback reached exchange, linked a user or retained login data")
			}
		})
	}
}

// TestLoginFailedExchangeDoesNotCreateSession 换码拒绝和传输失败都不能建号或推断为准入拒绝。
func TestLoginFailedExchangeDoesNotCreateSession(t *testing.T) {
	f := newLoginFixture(t)
	for _, rejected := range []bool{true, false} {
		query, binding := f.begin(t, "/")
		f.expired = rejected
		if !rejected {
			// 未登记的测试码让传输替身返回网络错误，而不是令牌端点响应。
			delete(f.nonces, query.Get("code"))
		}
		result, err := f.service.Complete(t.Context(), query, binding)
		if !errors.Is(err, auth.ErrExchangeFailed) || result != (auth.CallbackResult{}) ||
			f.users.resolves != 0 || len(f.store.values) != 0 {
			t.Fatalf("换码失败后不应建立用户或会话：rejected=%t err=%v", rejected, err)
		}
	}
}

// TestLogin_rejectsTamperingAndWrongIssuer 在真实 SDK 换码与内省边界拒绝不可信身份。
func TestLogin_rejectsTamperingAndWrongIssuer(t *testing.T) {
	f := newLoginFixture(t)
	for _, tc := range []struct {
		name, claim string
		value       any
		denied      bool
	}{
		{"wrong issuer", "iss", "https://other.test/", false},
		{"inactive token", "active", false, true},
		{"inactive session", "session_active", false, true},
		{"wrong subject", "sub", "22222222-2222-4222-8222-222222222222", true},
		{"wrong client", "client_id", "other-web", true},
		{"tampered ID token", "", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, binding := f.begin(t, "/")
			if tc.claim == "" {
				f.tamper = true
				defer func() { f.tamper = false }()
			} else {
				previous := f.claims[tc.claim]
				f.claims[tc.claim] = tc.value
				defer func() { f.claims[tc.claim] = previous }()
			}
			result, err := f.service.Complete(t.Context(), query, binding)
			if err == nil || errors.Is(err, auth.ErrDenied) != tc.denied || errors.Is(err, auth.ErrInvalidCallback) || result != (auth.CallbackResult{}) {
				t.Fatalf("unexpected callback result: error=%v, want denied=%t and no session", err, tc.denied)
			}
			if f.users.resolves != 0 || len(f.store.values) != 0 {
				t.Fatal("unconfirmed identity reached user association or session storage")
			}
		})
	}
}

// TestLogin_isolatesAttempts 验证浏览器绑定与 state 必须配对，迟到回调不能重复登录。
func TestLogin_isolatesAttempts(t *testing.T) {
	f := newLoginFixture(t)
	ctx := t.Context()
	first, firstBinding := f.begin(t, "/articles")
	second, secondBinding := f.begin(t, "/main")
	if _, err := f.service.Complete(ctx, first, secondBinding); !errors.Is(err, auth.ErrInvalidCallback) || f.exchanges != 0 {
		t.Fatalf("crossed browser binding: %v", err)
	}
	b, err := f.service.Complete(ctx, second, secondBinding)
	if err != nil || b.ReturnTo != "/main" || b.SessionID == "" {
		t.Fatalf("second attempt: %v", err)
	}
	a, err := f.service.Complete(ctx, first, firstBinding)
	if err != nil || a.ReturnTo != "/articles" || a.SessionID == "" || a.SessionID == b.SessionID {
		t.Fatalf("first attempt: %v", err)
	}
	if _, err := f.service.Complete(ctx, first, firstBinding); !errors.Is(err, auth.ErrInvalidCallback) || f.exchanges != 2 || f.users.resolves != 2 {
		t.Fatalf("replayed login: error=%v exchanges=%d resolves=%d", err, f.exchanges, f.users.resolves)
	}
}

// TestLogin_requiresAssociationAndSavedSession 验证建号和会话保存任一步失败都不能交付登录结果。
func TestLogin_requiresAssociationAndSavedSession(t *testing.T) {
	f := newLoginFixture(t)
	ctx := t.Context()
	f.users.err = errors.New("association unavailable")
	query, binding := f.begin(t, "/")
	if result, err := f.service.Complete(ctx, query, binding); !errors.Is(err, f.users.err) || result != (auth.CallbackResult{}) || len(f.store.values) != 0 {
		t.Fatalf("failed association created a session or lost the error: %v", err)
	}
	f.users.err = nil
	query, binding = f.begin(t, "/")
	f.store.writeErr = errors.New("session unavailable")
	if result, err := f.service.Complete(ctx, query, binding); !errors.Is(err, f.store.writeErr) || result != (auth.CallbackResult{}) {
		t.Fatalf("failed session write returned login data or lost the error: %v", err)
	}
	if f.users.link != [2]string{testIssuer, testSubject} || len(f.store.values) != 0 {
		t.Fatal("expected only the verified association to survive")
	}
	f.store.writeErr = nil
	query, binding = f.begin(t, "/main")
	result, err := f.service.Complete(ctx, query, binding)
	if err != nil || result.SessionID == "" || result.ReturnTo != "/main" {
		t.Fatalf("fresh login failed: %v", err)
	}
}

// TestPrincipalContext_roundTrips 验证请求内保留本地身份和本次内省的权限。
func TestPrincipalContext_roundTrips(t *testing.T) {
	want := auth.Principal{UserID: testLocalID, Subject: testSubject, Permissions: []string{"article.read"}, AllPermissions: true}
	got, ok := auth.PrincipalFromContext(auth.WithPrincipal(t.Context(), want))
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("principal=%+v present=%v, want %+v", got, ok, want)
	}
}
