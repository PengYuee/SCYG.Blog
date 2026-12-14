# ADR-011：后端 Go 1.26 安全补丁

**状态：** 已接受

本次安全升级是原固定版本规则的一次例外。旧版本仍能下载，但后端漏洞扫描在 HTTP、图片上传、请求契约校验等路径报告了受影响的调用。保留 Go 1.26 系列，将模块最低版本、CI 和构建镜像统一到 Go 1.26.12。镜像以 `backend/Taskfile.yml` 和 `backend/Dockerfile` 中的多架构摘要为准。

标准库修复不能替代独立模块的修复。同步选择 `golang.org/x/net` v0.64.0 和 `github.com/getkin/kin-openapi` v0.149.0，关联模块按依赖图解析。此次不修改 HTTP 或 gRPC 契约。

依据：[Go 1.26.12 发布记录](https://go.dev/doc/devel/release#go1.26.12)、[Go 官方镜像](https://hub.docker.com/v2/repositories/library/golang/tags/1.26.12-bookworm)、[GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052)、[GO-2026-6800](https://pkg.go.dev/vuln/GO-2026-6800)。
