package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// Options controls the startup configuration source.
type Options struct {
	// File 是显式 YAML 路径；空路径仅使用内置默认值和允许的环境覆盖。
	File string
	// DisableEnvironment 禁止环境变量覆盖，供本地迁移等纯文件入口使用。
	DisableEnvironment bool
}

type rawConfig struct {
	App           rawApp           `mapstructure:"app"`
	Log           LogFile          `mapstructure:"log"`
	Telemetry     rawTelemetry     `mapstructure:"telemetry"`
	Database      rawDatabase      `mapstructure:"database"`
	HTTP          rawHTTP          `mapstructure:"http"`
	Docs          rawDocs          `mapstructure:"docs"`
	Auth          rawAuth          `mapstructure:"auth"`
	IAM           rawIAM           `mapstructure:"iam"`
	ArticleImages rawArticleImages `mapstructure:"article_images"`
	Agent         rawAgent         `mapstructure:"agent"`
	PublicSearch  rawPublicSearch  `mapstructure:"public_search"`
	ArticleIndex  rawArticleIndex  `mapstructure:"article_index"`
}

type rawApp struct {
	Environment string `mapstructure:"env"`
	LogLevel    string `mapstructure:"log_level"`
}

type rawHTTP struct {
	Host               string        `mapstructure:"host"`
	TrustedProxies     []string      `mapstructure:"trusted_proxies"`
	CORSAllowedOrigins []string      `mapstructure:"cors_allowed_origins"`
	Port               int           `mapstructure:"port"`
	ReadHeaderTimeout  time.Duration `mapstructure:"read_header_timeout"`
	ReadTimeout        time.Duration `mapstructure:"read_timeout"`
	WriteTimeout       time.Duration `mapstructure:"write_timeout"`
	IdleTimeout        time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout    time.Duration `mapstructure:"shutdown_timeout"`
}

type rawArticleImages struct {
	Directory          string        `mapstructure:"directory"`
	PendingTTL         time.Duration `mapstructure:"pending_ttl"`
	OrphanGrace        time.Duration `mapstructure:"orphan_grace"`
	CleanupInterval    time.Duration `mapstructure:"cleanup_interval"`
	UploadRequestBytes int64         `mapstructure:"upload_request_bytes"`
	MaxFileBytes       int64         `mapstructure:"max_file_bytes"`
	MaxPixels          int64         `mapstructure:"max_pixels"`
	MaxDimension       int           `mapstructure:"max_dimension"`
}

type rawDatabase struct {
	DSN             string        `mapstructure:"dsn"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
}

type (
	rawDocs struct {
		Enabled bool `mapstructure:"enabled"`
	}
	rawTelemetry struct {
		OTLPEndpoint string `mapstructure:"otlp_endpoint"`
	}
	rawAuth struct {
		JWTSecret string `mapstructure:"jwt_secret"`
		Issuer    string `mapstructure:"issuer"`
	}
)

// Load constructs one local Viper instance, parses all sources, and returns a validated value.
func Load(options Options) (Config, error) {
	instance := viper.New()
	setDefaults(instance)
	instance.SetEnvPrefix("SCYG")
	instance.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	keys := [...]string{
		"log.root", "log.max_bytes", "log.max_total_bytes", "log.max_age", "log.auto_clean",
		"app.env", "app.log_level", "http.host", "http.port", "http.read_header_timeout", "http.read_timeout",
		"http.write_timeout", "http.idle_timeout", "http.shutdown_timeout", "http.trusted_proxies", "http.cors_allowed_origins",
		"database.dsn", "database.max_open_conns", "database.max_idle_conns", "database.conn_max_lifetime", "docs.enabled", "telemetry.otlp_endpoint",
		"auth.jwt_secret", "auth.issuer",
		"iam.issuer", "iam.origin", "iam.web_id", "iam.api_id", "iam.service_id", "iam.keys_dir", "iam.ca_file", "iam.idle", "iam.max_age",
		"article_images.directory", "article_images.pending_ttl", "article_images.orphan_grace", "article_images.cleanup_interval",
		"article_images.upload_request_bytes", "article_images.max_file_bytes", "article_images.max_pixels", "article_images.max_dimension",
		"agent.enabled", "agent.target", "agent.blog_content_listen", "agent.unary_timeout", "agent.sse_idle_timeout", "agent.grpc_shutdown_timeout",
		"public_search.redis_url", "public_search.prefix", "public_search.timeout", "public_search.token_ttl", "public_search.query_max_chars", "public_search.max_results",
		"public_search.search_rate", "public_search.search_burst", "public_search.session_rate", "public_search.session_burst", "public_search.read_rate", "public_search.read_burst",
		"public_search.sse_connections", "public_search.lease_ttl", "public_search.lease_renew_interval",
		"article_index.enabled", "article_index.stream", "article_index.daily_at", "article_index.page_size", "article_index.publish_timeout",
	}
	if !options.DisableEnvironment {
		for _, key := range keys {
			if err := instance.BindEnv(key); err != nil {
				return Config{}, fmt.Errorf("绑定环境配置 %s 失败：%w", key, err)
			}
		}
	}
	if options.File != "" {
		instance.SetConfigFile(options.File)
		instance.SetConfigType("yaml")
		if err := instance.ReadInConfig(); err != nil {
			return Config{}, &FileError{Path: options.File, Err: err}
		}
	}
	// QA 段由独立 loader 解析；运行时副本在解码前移除该段，避免管理 DSN 进入 Config。
	// 默认 Redis 命名空间随实际环境变化，显式 YAML/环境前缀仍由所有副本共享。
	instance.SetDefault("public_search.prefix", "scyg:"+instance.GetString("app.env"))
	settings := instance.AllSettings()
	delete(settings, "qa")
	runtime := viper.New()
	if err := runtime.MergeConfigMap(settings); err != nil {
		return Config{}, fmt.Errorf("合并运行时配置失败：%w", err)
	}
	var raw rawConfig
	hook := mapstructure.ComposeDecodeHookFunc(mapstructure.StringToTimeDurationHookFunc(), mapstructure.StringToSliceHookFunc(","))
	if err := runtime.UnmarshalExact(&raw, viper.DecodeHook(hook)); err != nil {
		return Config{}, fmt.Errorf("解析配置失败：%w", err)
	}
	return validate(raw, options.File)
}

func setDefaults(instance *viper.Viper) {
	defaults := map[string]any{
		"log.root": "", "log.max_bytes": 50_000_000, "log.max_total_bytes": 500_000_000,
		"log.max_age": "168h", "log.auto_clean": true,
		"app.env": "development", "app.log_level": "info", "http.host": "0.0.0.0", "http.port": 8080,
		"http.read_header_timeout": "5s", "http.read_timeout": "15s", "http.write_timeout": "15s", "http.idle_timeout": "60s", "http.shutdown_timeout": "10s",
		"http.trusted_proxies": []string{}, "http.cors_allowed_origins": []string{"http://localhost:5173"},
		"database.dsn": "postgres://postgres:" + "postgres@localhost:5432/scyg?sslmode=disable", "database.max_open_conns": 25, "database.max_idle_conns": 5,
		"database.conn_max_lifetime": "30m", "docs.enabled": true, "telemetry.otlp_endpoint": "",
		"auth.jwt_secret": developmentJWTSecret, "auth.issuer": "scyg-api",
		"iam.issuer": "https://localhost:23100/", "iam.origin": "https://blog.localhost:8443",
		"iam.web_id": "blog-web", "iam.api_id": "blog-api", "iam.service_id": "blog-service",
		"iam.keys_dir": "", "iam.ca_file": "", "iam.idle": "168h", "iam.max_age": "720h",
		"article_images.directory": "data/article-images", "article_images.pending_ttl": "24h", "article_images.orphan_grace": "24h", "article_images.cleanup_interval": "1h",
		"article_images.upload_request_bytes": int64(6 << 20), "article_images.max_file_bytes": int64(5 << 20), "article_images.max_pixels": int64(25_000_000), "article_images.max_dimension": 8192,
		"agent.enabled": false, "agent.target": "127.0.0.1:9090", "agent.blog_content_listen": "127.0.0.1:50051", "agent.unary_timeout": "5s", "agent.sse_idle_timeout": "30s", "agent.grpc_shutdown_timeout": "10s",
		"public_search.redis_url": "redis://127.0.0.1:6379/0", "public_search.prefix": "scyg:development", "public_search.timeout": "2s", "public_search.token_ttl": "24h",
		"public_search.query_max_chars": 2000, "public_search.max_results": 5, "public_search.search_rate": 3, "public_search.search_burst": 1,
		"public_search.session_rate": 10, "public_search.session_burst": 2, "public_search.read_rate": 60, "public_search.read_burst": 10,
		"public_search.sse_connections": 2, "public_search.lease_ttl": "60s", "public_search.lease_renew_interval": "15s",
		"article_index.enabled": false, "article_index.stream": "scyg:article-index", "article_index.daily_at": "03:00",
		"article_index.page_size": 100, "article_index.publish_timeout": "5s",
	}
	for key, value := range defaults {
		instance.SetDefault(key, value)
	}
}
