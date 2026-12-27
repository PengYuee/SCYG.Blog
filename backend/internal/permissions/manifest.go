// Package permissions 提供 Blog 的业务权限编码与 IAM 同步清单。
package permissions

import _ "embed"

//go:generate go run ./cmd/generate

//go:embed permissions.json
var manifest string

// Manifest 返回随当前版本嵌入的原始 JSON，供内网清单接口直接响应。
func Manifest() string {
	return manifest
}
