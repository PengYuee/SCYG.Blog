package auth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	iam "github.com/PengYuee/SCYG.IAM.Go"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/auth"
	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

const (
	testIssuer          = "https://iam.test/"
	testSubject         = "11111111-1111-4111-8111-111111111111"
	testLocalID user.ID = "0123456789abcdef0123456789abcdef"
)

type loginFixture struct {
	t         *testing.T
	service   *auth.LoginService
	users     loginUsers
	store     loginStore
	signer    *rsa.PrivateKey
	nonces    map[string]string
	claims    map[string]any
	exchanges int
	tamper    bool
	expired   bool
}

func newLoginFixture(t *testing.T) *loginFixture {
	t.Helper()
	key := func() *rsa.PrivateKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	f := &loginFixture{
		t:      t,
		store:  loginStore{values: make(map[string]string)},
		signer: key(),
		nonces: make(map[string]string),
		claims: map[string]any{
			"iss": testIssuer, "sub": testSubject, "aud": "blog-api", "client_id": "blog-web",
			"active": true, "session_active": true, "token_type": "Bearer", "permissions": []string{"article.read"},
		},
	}
	client, err := iam.New(t.Context(), iam.Config{
		Issuer: testIssuer, WebID: "blog-web", APIID: "blog-api", RedirectURL: "https://blog.test/callback",
		WebKey: key(), APIKey: key(), HTTPClient: &http.Client{Transport: f},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := redis.NewClient(&redis.Options{Addr: "redis.invalid:6379"})
	db.AddHook(&f.store)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.service, err = auth.NewLoginService(auth.Options{
		Users: &f.users, Web: func(context.Context) (*iam.Client, error) { return client, nil },
		Redis: db, Key: make([]byte, 32), Issuer: testIssuer, WebID: "blog-web",
		Prefix: "blog", Idle: time.Hour, MaxAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *loginFixture) begin(t *testing.T, dest string) (url.Values, string) {
	t.Helper()
	attempt, err := f.service.Begin(t.Context(), dest)
	if err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(attempt.Location)
	if err != nil {
		t.Fatal(err)
	}
	q := location.Query()
	if attempt.Binding == "" || attempt.State == "" || attempt.State != q.Get("state") || q.Get("nonce") == "" {
		t.Fatal("missing browser binding or inconsistent authorization request")
	}
	code := rand.Text()
	f.nonces[code] = q.Get("nonce")
	return url.Values{"state": {attempt.State}, "code": {code}}, attempt.Binding
}

// RoundTrip 只响应测试签发方，SDK 仍用真实授权上下文和公钥验证 ID Token。
func (f *loginFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer func() {
			if err := r.Body.Close(); err != nil {
				f.t.Errorf("关闭登录测试请求体: %v", err)
			}
		}()
	}
	var body any
	switch r.URL.String() {
	case testIssuer + ".well-known/openid-configuration":
		body = map[string]string{
			"issuer": testIssuer, "authorization_endpoint": testIssuer + "authorize",
			"token_endpoint": testIssuer + "token", "introspection_endpoint": testIssuer + "introspect",
			"jwks_uri": testIssuer + "keys", "end_session_endpoint": testIssuer + "logout",
		}
	case testIssuer + "keys":
		body = map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(f.signer.N.Bytes()), "e": "AQAB",
		}}}
	case testIssuer + "token":
		f.exchanges++
		if f.expired {
			return &http.Response{
				StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(bytes.NewBufferString(`{"error":"invalid_grant"}`)), Request: r,
			}, nil
		}
		nonce, ok := f.nonces[r.FormValue("code")]
		if !ok {
			return nil, errors.New("unknown authorization code")
		}
		now := time.Now()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": testIssuer, "sub": testSubject, "aud": "blog-web", "nonce": nonce,
			"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		})
		token.Header["kid"] = "test"
		id, err := token.SignedString(f.signer)
		if err != nil {
			return nil, err
		}
		if f.tamper {
			id += "x"
		}
		body = map[string]any{"access_token": "opaque", "id_token": id, "token_type": "Bearer", "expires_in": 3600}
	case testIssuer + "introspect":
		if r.FormValue("token") != "opaque" {
			return nil, errors.New("unexpected access token")
		}
		body = f.claims
	default:
		return nil, errors.New("unexpected IAM request")
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(bytes.NewReader(data)), Request: r,
	}, nil
}

type loginUsers struct {
	link     [2]string
	resolves int
	err      error
}

// Resolve 仅在关联成功后使用户可查。
func (u *loginUsers) Resolve(_ context.Context, issuer, subject string) (user.ID, error) {
	u.resolves++
	if u.err != nil {
		return "", u.err
	}
	u.link = [2]string{issuer, subject}
	return testLocalID, nil
}

// Lookup 不为不存在的关联补建用户。
func (u *loginUsers) Lookup(_ context.Context, issuer, subject string) (user.ID, error) {
	if u.link != [2]string{issuer, subject} {
		return "", user.ErrNotFound
	}
	return testLocalID, nil
}

type loginStore struct {
	values   map[string]string
	writeErr error
}

// DialHook 禁止测试访问实际 Redis 服务。
func (*loginStore) DialHook(redis.DialHook) redis.DialHook {
	return func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unexpected Redis dial")
	}
}

// ProcessPipelineHook 不改变管线处理，连接仍由 DialHook 拒绝。
func (*loginStore) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// ProcessHook 只处理单线程登录用例用到的 Redis 操作，不模拟时间流逝。
func (s *loginStore) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if len(args) < 2 {
			return errors.New("missing Redis command argument")
		}
		key, ok := args[1].(string)
		if !ok {
			return fmt.Errorf("unexpected Redis argument type: %T", args[1])
		}
		switch cmd.Name() {
		case "set":
			if len(args) < 3 {
				return errors.New("missing Redis value")
			}
			if s.writeErr != nil {
				return s.writeErr
			}
			s.values[key] = fmt.Sprintf("%s", args[2])
		case "getdel", "get":
			value, ok := s.values[key]
			if !ok {
				return redis.Nil
			}
			result, ok := cmd.(*redis.StringCmd)
			if !ok {
				return fmt.Errorf("unexpected Redis read command: %T", cmd)
			}
			result.SetVal(value)
			if cmd.Name() == "getdel" {
				delete(s.values, key)
			}
		case "del":
			delete(s.values, key)
		case "evalsha":
			// 会话失效时 SDK 只删除内省所对应的版本。
			if len(args) != 5 {
				return errors.New("unexpected Redis script")
			}
			result, ok := cmd.(*redis.Cmd)
			if !ok {
				return fmt.Errorf("unexpected Redis script command: %T", cmd)
			}
			key, ok = args[3].(string)
			if !ok {
				return fmt.Errorf("unexpected Redis script key type: %T", args[3])
			}
			var removed int64
			if s.values[key] == args[4] {
				delete(s.values, key)
				removed = 1
			}
			result.SetVal(removed)
		default:
			return fmt.Errorf("unexpected Redis command: %s", cmd.Name())
		}
		return nil
	}
}
