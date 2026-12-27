// Package auth 关联 IAM 身份、Blog 用户与本站会话。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	iam "github.com/PengYuee/SCYG.IAM/sdk/go"
	"github.com/redis/go-redis/v9"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/identity/user"
)

// PendingTTL 限制一次登录尝试的有效期。
const PendingTTL = 5 * time.Minute

var (
	// ErrInvalidCallback 表示登录尝试无效、已使用或已过期。
	ErrInvalidCallback = errors.New("登录回调无效")
	// ErrExchangeFailed 表示未能完成换码或验证身份，不能据此推断授权码失效或服务中断。
	ErrExchangeFailed = errors.New("未完成登录换码或身份验证")
	// ErrDenied 表示 IAM 未授予应用准入。
	ErrDenied = errors.New("IAM 未允许访问")
	// ErrNoSession 是唯一允许因认证失败清除本站会话的结果。
	ErrNoSession = iam.ErrNoSession
)

// Users 将首次登录建号与后续只读查询分开。
type Users interface {
	// Resolve 按签发方和主体取得本站用户 ID，仅在准入已确认且关联不存在时建号。
	Resolve(context.Context, string, string) (user.ID, error)
	// Lookup 只读取签发方和主体的已有关联，会话恢复时不补建用户。
	Lookup(context.Context, string, string) (user.ID, error)
}

// Options 提供同一个应用的身份与独立会话键空间。
type Options struct {
	// Users 提供业务用户关联。
	Users Users
	// Web 延迟取得协议客户端，公开请求不触发发现。
	Web func(context.Context) (*iam.Client, error)
	// Redis 保存登录上下文与 SDK 会话。
	Redis *redis.Client
	// Key 仅用于 SDK 的会话加密。
	Key []byte
	// Issuer、WebID 固定可信签发方和登录客户端。
	Issuer, WebID string
	// Prefix 隔离本站数据。
	Prefix string
	// Idle、MaxAge 分别限制空闲期与最长会话。
	Idle, MaxAge time.Duration
}

// LoginService 只在登录回调中创建业务关联。
type LoginService struct {
	users                 Users
	web                   func(context.Context) (*iam.Client, error)
	store                 *redis.Client
	sessions              *iam.Sessions
	issuer, webID, prefix string
}

// NewLoginService 由 SDK 统一处理刷新和在线内省的并发交接。
func NewLoginService(o Options) (*LoginService, error) {
	s := &LoginService{users: o.Users, web: o.Web, store: o.Redis, issuer: o.Issuer, webID: o.WebID, prefix: o.Prefix}
	sessions, err := iam.NewSessions(o.Redis, o.Prefix, o.Key, o.Idle, o.MaxAge, s.refresh)
	if err != nil {
		return nil, err
	}
	s.sessions = sessions
	return s, nil
}

type pendingLogin struct {
	// Authorization 保存 SDK 核验本次授权回调所需的上下文。
	Authorization iam.Pending
	// ReturnTo 是发起登录时校验过的本站返回页。
	ReturnTo string
}

// Attempt 只向传输层交付跳转和设置浏览器绑定所需的信息。
type Attempt struct {
	// Location 是 IAM 授权地址。
	Location string
	// State 标识一次独立尝试。
	State string
	// Binding 是只写入 HttpOnly Cookie 的随机值。
	Binding string
}

func (s *LoginService) pendingKey(binding, state string) string {
	return fmt.Sprintf("%s:pending:%x", s.prefix, sha256.Sum256([]byte(binding+":"+state)))
}

// Begin 保存一次性上下文，允许多个标签页各自完成回调。
func (s *LoginService) Begin(ctx context.Context, returnTo string) (Attempt, error) {
	client, err := s.web(ctx)
	if err != nil {
		return Attempt{}, err
	}
	location, pending, err := client.Login()
	if err != nil {
		return Attempt{}, err
	}
	payload, err := json.Marshal(pendingLogin{Authorization: pending, ReturnTo: returnTo})
	if err != nil {
		return Attempt{}, err
	}
	binding := rand.Text()
	if err := s.store.Set(ctx, s.pendingKey(binding, pending.State), payload, PendingTTL).Err(); err != nil {
		return Attempt{}, err
	}
	return Attempt{Location: location, State: pending.State, Binding: binding}, nil
}

// CallbackResult 仅在业务关联和服务端会话均已保存后返回。
type CallbackResult struct {
	// SessionID 只供本站 Cookie 使用。
	SessionID string
	// ReturnTo 来自发起登录时确认的本站页面。
	ReturnTo string
}

// Complete 先原子消费绑定，再换码、确认准入和关联用户。
func (s *LoginService) Complete(ctx context.Context, query url.Values, binding string) (CallbackResult, error) {
	key := s.pendingKey(binding, query.Get("state"))
	data, err := s.store.GetDel(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return CallbackResult{}, ErrInvalidCallback
	}
	if err != nil {
		return CallbackResult{}, err
	}
	var pending pendingLogin
	if err := json.Unmarshal(data, &pending); err != nil {
		return CallbackResult{}, err
	}
	if query.Get("error") == "access_denied" || query.Get("error") == "consent_required" {
		return CallbackResult{}, ErrDenied
	}
	if query.Has("error") || len(query["code"]) != 1 || query.Get("code") == "" {
		return CallbackResult{}, ErrInvalidCallback
	}
	client, err := s.web(ctx)
	if err != nil {
		return CallbackResult{}, err
	}
	tokens, err := client.Exchange(ctx, query, pending.Authorization)
	if err != nil {
		return CallbackResult{}, ErrExchangeFailed
	}
	p, err := client.Introspect(ctx, tokens.AccessToken)
	if err != nil {
		return CallbackResult{}, err
	}
	if !p.User() || p.Subject != tokens.Subject || p.ClientID != s.webID {
		return CallbackResult{}, ErrDenied
	}
	if _, err := s.users.Resolve(ctx, s.issuer, p.Subject); err != nil {
		return CallbackResult{}, err
	}
	id, err := s.sessions.Create(ctx, tokens)
	if err != nil {
		return CallbackResult{}, err
	}
	return CallbackResult{SessionID: id, ReturnTo: pending.ReturnTo}, nil
}
