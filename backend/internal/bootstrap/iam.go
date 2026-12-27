package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	iam "github.com/PengYuee/SCYG.IAM/sdk/go"
	"github.com/redis/go-redis/v9"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
)

type iamResources struct {
	redis         *redis.Client
	key           []byte
	http          *http.Client
	webConfig     iam.Config
	serviceConfig iam.ServiceConfig
	login         iamDiscovery[iam.Client]
	service       iamDiscovery[iam.ServiceClient]
}

// 启动只校验本地配置，不等待 IAM 发现或 Redis 探活。
func newIAM(cfg config.IAM) (*iamResources, error) {
	dir, err := cfg.KeysDir()
	if err != nil {
		return nil, err
	}
	options, err := redis.ParseURL(cfg.RedisURL())
	if err != nil {
		return nil, errors.New("IAM 会话 Redis 配置无效")
	}
	options.MaxRetries = -1
	options.DialTimeout = cfg.RedisTimeout()
	options.ReadTimeout = cfg.RedisTimeout()
	options.WriteTimeout = cfg.RedisTimeout()
	options.ContextTimeoutEnabled = true

	trust := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CAFile() != "" {
		ca, err := os.ReadFile(cfg.CAFile())
		trust.RootCAs = x509.NewCertPool()
		if err != nil || !trust.RootCAs.AppendCertsFromPEM(ca) {
			return nil, errors.New("无法加载 iam.ca_file 指定的 CA 证书")
		}
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: trust, ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second},
		Timeout:   5 * time.Second,
	}
	resources := &iamResources{
		http: client,
		webConfig: iam.Config{
			Issuer: cfg.Issuer(), WebID: cfg.WebID(), APIID: cfg.APIID(), HTTPClient: client,
			RedirectURL: cfg.Origin() + "/api/v1/auth/callback", LogoutURL: cfg.Origin() + "/",
		},
		serviceConfig: iam.ServiceConfig{Issuer: cfg.Issuer(), ClientID: cfg.ServiceID(), HTTPClient: client},
	}
	if dir == "" {
		// 未配置开发凭据时不提供登录或资料查询；会话构造仍需要独立密钥。
		resources.key = make([]byte, 32)
		_, _ = rand.Read(resources.key)
	} else if err := resources.loadKeys(dir); err != nil {
		return nil, err
	}
	if err := cfg.ValidateSessionKey(resources.key); err != nil {
		return nil, err
	}
	resources.redis = redis.NewClient(options)
	return resources, nil
}

func (r *iamResources) loadKeys(dir string) (result error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.New("无法打开 iam.keys_dir 指定的密钥目录")
	}
	defer func() {
		if root.Close() != nil {
			result = errors.Join(result, errors.New("关闭 IAM 密钥目录失败"))
		}
	}()
	r.key, err = root.ReadFile("blog.session")
	if err != nil {
		return errors.New("无法读取 IAM 会话密钥 blog.session")
	}
	web, err := readIAMKey(root, "blog-web.key")
	if err != nil {
		return err
	}
	api, err := readIAMKey(root, "blog-api.key")
	if err != nil {
		return err
	}
	service, err := readIAMKey(root, "blog-service.key")
	if err != nil {
		return err
	}
	if web.N.Cmp(api.N) == 0 || web.N.Cmp(service.N) == 0 || api.N.Cmp(service.N) == 0 {
		return errors.New("IAM 登录、内省和资料服务必须使用独立私钥")
	}
	r.webConfig.WebKey, r.webConfig.APIKey = web, api
	r.serviceConfig.PrivateKey = service
	return nil
}

func readIAMKey(root *os.Root, name string) (*rsa.PrivateKey, error) {
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, errors.New("无法读取 IAM 私钥 " + name)
	}
	if block, _ := pem.Decode(data); block != nil && block.Type == "PRIVATE KEY" {
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if rsaKey, ok := key.(*rsa.PrivateKey); err == nil && ok && rsaKey.N.BitLen() >= 2048 {
			return rsaKey, nil
		}
	}
	return nil, errors.New(name + " 必须为至少 2048 位的 PKCS#8 PEM RSA 私钥")
}

func (r *iamResources) web(ctx context.Context) (*iam.Client, error) {
	return r.login.get(ctx, func() (*iam.Client, error) {
		return iam.New(ctx, r.webConfig)
	})
}

func (r *iamResources) profiles(ctx context.Context) (*iam.ServiceClient, error) {
	return r.service.get(ctx, func() (*iam.ServiceClient, error) {
		return iam.NewServiceClient(ctx, r.serviceConfig)
	})
}

// Close 在请求排空后释放 IAM HTTP 和会话 Redis 连接。
func (r *iamResources) Close() error {
	r.http.CloseIdleConnections()
	return r.redis.Close()
}

// 两种客户端各自合并并发发现。只保留成功结果，失败由下一次请求重试。
type iamDiscovery[T any] struct {
	mu      sync.Mutex
	client  *T
	pending *iamAttempt[T]
}

type iamAttempt[T any] struct {
	done   chan struct{}
	client *T
	err    error
}

func (d *iamDiscovery[T]) get(ctx context.Context, discover func() (*T, error)) (*T, error) {
	d.mu.Lock()
	if client := d.client; client != nil {
		d.mu.Unlock()
		return client, nil
	}
	if pending := d.pending; pending != nil {
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending.done:
			return pending.client, pending.err
		}
	}
	attempt := &iamAttempt[T]{done: make(chan struct{})}
	d.pending = attempt
	d.mu.Unlock()

	attempt.client, attempt.err = discover()
	d.mu.Lock()
	if attempt.err == nil {
		d.client = attempt.client
	}
	d.pending = nil
	close(attempt.done)
	d.mu.Unlock()
	return attempt.client, attempt.err
}
