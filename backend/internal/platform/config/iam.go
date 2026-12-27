package config

import (
	"crypto/sha256"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type rawIAM struct {
	Issuer    string        `mapstructure:"issuer"`
	Origin    string        `mapstructure:"origin"`
	WebID     string        `mapstructure:"web_id"`
	APIID     string        `mapstructure:"api_id"`
	ServiceID string        `mapstructure:"service_id"`
	KeysDir   string        `mapstructure:"keys_dir"`
	CAFile    string        `mapstructure:"ca_file"`
	Idle      time.Duration `mapstructure:"idle"`
	MaxAge    time.Duration `mapstructure:"max_age"`
}

// IAM 保存可信签发方、本站外部源和后端会话配置，不持有私钥。
type IAM struct {
	raw          rawIAM
	redisURL     string
	redisTimeout time.Duration
	prefix       string
	production   bool
	searchKeySum [sha256.Size]byte
}

// IAM 返回登录、内省和公开资料查询共用的接入配置。
func (c Config) IAM() IAM { return c.iam }

// String 防止格式化配置时输出 Redis 凭据。
func (IAM) String() string { return "iam=[REDACTED]" }

// Origin 返回用于同源校验和构造回调地址的 Blog HTTPS 源。
func (i IAM) Origin() string { return i.raw.Origin }

// Issuer 返回与发现文档逐字匹配的 IAM 签发地址，包含末尾斜杠。
func (i IAM) Issuer() string { return i.raw.Issuer }

// SettingsURL 始终指向可信 IAM 的个人中心。
func (i IAM) SettingsURL() string { return i.Issuer() + "account" }

// WebID 是登录和校验用户令牌所属客户端时使用的同一标识。
func (i IAM) WebID() string { return i.raw.WebID }

// APIID 返回令牌内省使用的资源服务器标识。
func (i IAM) APIID() string { return i.raw.APIID }

// ServiceID 返回读取公开资料的服务身份标识。
func (i IAM) ServiceID() string { return i.raw.ServiceID }

// KeysDir 在 API 装配时要求生产密钥目录，迁移等命令无需持有密钥。
func (i IAM) KeysDir() (string, error) {
	if i.production && i.raw.KeysDir == "" {
		return "", invalid("iam.keys_dir", "生产 API 必须配置密钥目录")
	}
	return i.raw.KeysDir, nil
}

// ValidateSessionKey 校验会话密钥，不向 IAM 装配代码暴露匿名搜索的签名密钥。
func (i IAM) ValidateSessionKey(key []byte) error {
	if len(key) != 32 || sha256.Sum256(key) == i.searchKeySum {
		return invalid("iam.keys_dir", "blog.session 必须为独立于匿名搜索签名密钥的 32 个原始字节")
	}
	return nil
}

// CAFile 返回 IAM 专用 CA 文件；为空时使用系统信任根。
func (i IAM) CAFile() string { return i.raw.CAFile }

// RedisURL 返回共享 Redis 连接地址，不得写入日志。
func (i IAM) RedisURL() string { return i.redisURL }

// RedisTimeout 返回单次会话存储操作的超时。
func (i IAM) RedisTimeout() time.Duration { return i.redisTimeout }

// Prefix 返回独立于匿名搜索的 Blog IAM 键前缀。
func (i IAM) Prefix() string { return i.prefix }

// Idle 返回本站会话的空闲期限。
func (i IAM) Idle() time.Duration { return i.raw.Idle }

// MaxAge 返回本站会话最长有效期。
func (i IAM) MaxAge() time.Duration { return i.raw.MaxAge }

func validateIAM(raw rawIAM, file string, env Environment, search PublicSearch, auth Auth) (IAM, error) {
	issuer := httpsHost(raw.Issuer, "/")
	if issuer == "" {
		return IAM{}, invalid("iam.issuer", "必须为以 / 结尾的 HTTPS 根地址")
	}
	origin := httpsHost(raw.Origin, "")
	if origin == "" || origin == issuer || strings.HasSuffix(raw.Origin, ":443") {
		return IAM{}, invalid("iam.origin", "必须为独立主机的 HTTPS 源，不含路径或默认端口")
	}
	// IAM 持有同步客户端私钥，Blog 的三种身份均不得冒用该标识。
	ids := map[string]bool{"iam-sync": true}
	for _, id := range []string{raw.WebID, raw.APIID, raw.ServiceID} {
		if id == "" || strings.ContainsAny(id, " \t\r\n") || ids[id] {
			return IAM{}, invalid("iam", "登录、内省、资料和同步客户端标识必须非空、无空白且各不相同")
		}
		ids[id] = true
	}
	if raw.Idle < time.Second || raw.MaxAge < raw.Idle {
		return IAM{}, invalid("iam", "会话空闲期限至少一秒且不能超过最长有效期")
	}
	for _, path := range []*string{&raw.KeysDir, &raw.CAFile} {
		if *path != "" && !filepath.IsAbs(*path) {
			*path = filepath.Join(filepath.Dir(file), *path)
		}
	}
	return IAM{
		raw: raw, production: env == EnvironmentProduction,
		redisURL: search.RedisURL(), redisTimeout: search.Timeout(), prefix: search.Prefix() + ":blog:iam",
		searchKeySum: sha256.Sum256([]byte(auth.jwtSecret)),
	}, nil
}

// 浏览器按主机隔离 Cookie，不能用同一主机的不同端口区分 Blog 和 IAM。
func httpsHost(value, suffix string) string {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || value != "https://"+strings.ToLower(u.Host)+suffix ||
		strings.ContainsAny(u.Host, "*%") || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return ""
		}
	}
	return u.Hostname()
}
