package config

const developmentJWTSecret = "development-only-jwt-secret-change-me-32-bytes"

// Auth 仅配置公共搜索的匿名凭证。
type Auth struct {
	jwtSecret string
	issuer    string
}

// JWTSecret 返回匿名搜索凭证的签名密钥。
func (auth Auth) JWTSecret() string { return auth.jwtSecret }

// Issuer 返回匿名搜索凭证的签发方。
func (auth Auth) Issuer() string { return auth.issuer }

// String 避免日志格式化时泄露签名密钥。
func (Auth) String() string { return "auth=[REDACTED]" }
