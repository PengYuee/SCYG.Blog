# APISIX 网关运行手册

浏览器继续使用 `http://127.0.0.1:8080`。本机运行 Blog 时只启动网关容器；同时运行 Blog、Agent 和数据库容器时使用根 Compose。两种方式默认占用同一个宿主端口，选一种即可。

**目录**：[入口与端口](#入口与端口) · [独立启动](#独立启动) · [联合部署](#联合部署) · [客户端地址](#客户端地址) · [路由与传输](#路由与传输) · [检查与排障](#检查与排障) · [更新配置](#更新配置) · [回退](#回退)

## 入口与端口

| 位置 | 独立网关 + 本机 Blog | 根 Compose |
| --- | --- | --- |
| 前端 | `http://localhost:5173` | 前端仍单独运行或托管 |
| APISIX | `127.0.0.1:8080` → 容器 `9080` | 相同，可用 `SCYG_API_PORT` 调整宿主端口 |
| Blog HTTP 上游 | `host.docker.internal:8082` | `blog:8080`，不发布到宿主机 |
| Blog → Agent gRPC | `127.0.0.1:9090` | `agent:9090` |
| Agent → Blog gRPC | `127.0.0.1:50051` | `blog:9091` |
| 网关就绪检查 | 容器内 `127.0.0.1:7085/status/ready` | 相同 |

[独立 Compose](../../infrastructure/apisix/compose.yaml) 固定官方镜像版本和摘要。[根 Compose](../../compose.yaml) 通过 `extends` 复用服务定义。APISIX 使用 [Standalone 文件模式](https://apisix.apache.org/docs/apisix/deployment-modes/#file-driven)，不需要 etcd、管理接口或控制台。默认入口仅供本机使用，不是公网 HTTPS 部署。

## 独立启动

以下 PowerShell 示例均从仓库根目录开始。先启动 Docker Desktop 的 Linux 引擎，准备好 [Blog 本地配置和数据库](../services/backend/README.md#本地运行)。如果已有进程占用 `8080`，先确认归属及切换安排。

**首次配置**：在 `backend/config.local.yaml` 已有的 `http` 段中调整以下字段，保留其他配置。该文件只在本机使用，不提交。Windows Docker Desktop 实测可通过 `host.docker.internal:8082` 访问只监听回环地址的 Blog，Blog 看到的直接对端也是 `127.0.0.1`。

```yaml
http:
  host: 127.0.0.1
  port: 8082
  trusted_proxies: ["127.0.0.1"]
```

该示例只适用于已确认上述对端的可信开发机。换机或切换 Docker 网络时，先设 `trusted_proxies: []`，启动网关后按[客户端地址](#客户端地址)核实。`SCYG_HTTP_HOST`、`SCYG_HTTP_PORT` 和 `SCYG_HTTP_TRUSTED_PROXIES` 会覆盖文件中的对应值。

**日常启动**：在第一个终端启动 Blog，无需重复设置环境变量。

```powershell
Set-Location backend
go run ./cmd/api -config config.local.yaml
```

在第二个终端检查上游，再启动网关：

```powershell
$gateway = "infrastructure/apisix/compose.yaml"
Invoke-RestMethod http://127.0.0.1:8082/ready
docker compose -f $gateway config --quiet
docker compose -f $gateway up -d --wait
docker compose -f $gateway ps
```

按[检查与排障](#检查与排障)访问文章列表，确认 Docker Desktop 到宿主机的连接。启用公共搜索前再核实[客户端地址](#客户端地址)。独立网关不启动数据库、Redis 或 Agent，不读取它们的连接凭据。

如需更换上游，在启动网关的终端设置 `$env:BLOG_UPSTREAM`，格式为 `主机名:端口`，不带协议或路径。容器内 `127.0.0.1` 指向网关自己，不能用来访问宿主机。

## 联合部署

按 [Agent 联合运行说明](../services/agent/operations.md#认证与内部网络边界)填写根 `.env`。首次启动会构建 Blog 和 Agent，并执行各自的初始化任务。确认目标数据库、凭据、数据卷与 Provider 属于本次部署环境后执行：

```powershell
docker compose config --quiet
docker compose up -d --build --wait
docker compose ps
docker compose port apisix 9080
```

不要把含真实凭据的完整展开配置写入日志。根拓扑将 `BLOG_UPSTREAM` 固定为 `blog:8080`。网关等 Blog 容器健康后启动，不等待 Agent。Agent 的宿主健康端口默认只绑定 `127.0.0.1:8081`；两个 gRPC 端口均不发布。

并行部署或与 VPN 网段冲突时，在根 `.env` 一起调整 `SCYG_GATEWAY_SUBNET` 和 `SCYG_GATEWAY_IP`，保证地址属于该网段且不占用网络网关地址。并行实例还需不同的项目名、业务端口和 Agent 健康端口。更换网络前安排停机窗口，不删除数据卷。

## 客户端地址

网关直接接收客户端连接，删除外来 `X-Forwarded-For` 和 `X-Real-IP`，再由代理根据连接来源构造上游头。Blog 仅在直接对端可信时使用转发地址。公共搜索仍按 [Blog 识别出的 IP](../../backend/internal/transport/rest/public_search_handler.go) 限频，IP 不是匿名身份。

**联合部署**：APISIX 和 Blog 共用 `blog-proxy` 专网。根 Compose 用同一个网关 IP 设置容器地址和 Blog 的 `SCYG_HTTP_TRUSTED_PROXIES`，不要套用本机回环示例。Blog 另接默认网络访问内部服务。

**Windows 本机开发**：在第二个终端通过网关请求文章列表，趁上游连接仍保持时检查 Blog 的入站连接。不要直连 `8082` 做这项检查。

```powershell
Invoke-RestMethod "http://127.0.0.1:8080/api/v1/articles?page=1&pageSize=1" | Out-Null
Get-NetTCPConnection -LocalPort 8082 -State Established |
    Select-Object LocalAddress, RemoteAddress, OwningProcess
```

核对属于 Blog 进程且来自网关的连接，只将已确认的 `RemoteAddress` 填入 `backend/config.local.yaml` 的 `http.trusted_proxies` 列表，重新启动 Blog 后复测。该配置接受 IP 或 CIDR，不接受上游域名。信任回环地址也会信任本机其他进程，因此只适用于可信开发机。

不要把网关日志里的 `clientIp` 当作 Blog 要信任的代理地址。前者是客户端到网关这一跳，后者是网关到 Blog 这一跳。如果 Docker Desktop 转发后不同客户端已经变成同一来源，应用无法从不可信请求头还原原地址；对外开放前须在能保留来源的网络上验证。

## 路由与传输

[apisix.yaml](../../infrastructure/apisix/conf/apisix.yaml) 的三条路由共用 `blog-http` 服务与 `blog` 上游，不重试写请求，也不改写业务前缀。

| 路径 | 行为 |
| --- | --- |
| `/api/v1/*` | 包括登录、作者管理、图片上传、AI 和跨域预检。认证、CORS、限流与业务错误仍由 Blog 处理。 |
| `/media/*` | 保留媒体内容、`Cache-Control`、`ETag` 和条件读取的 `304`。 |
| `GET /api/v1/runs/:runId/events` | 优先匹配，关闭响应缓冲，读取间隔上限 180 秒。按[流式合同](../services/agent/streaming.md)透传凭证、游标和帧。 |

网关连接上游限时 3 秒、发送 30 秒，普通读取 60 秒。关闭请求体缓冲，不在网关用统一大小限制提前替换 Blog 的错误响应。Blog 普通请求上限 1 MiB；仅无查询串的 `POST /api/v1/manage/article-images` 使用图片请求上限，默认整包 6 MiB、文件 5 MiB。详见[请求限制](../../backend/internal/platform/httpserver/middleware.go)和[配置模板](../../backend/config.example.yaml)。

## 检查与排障

```powershell
$base = "http://127.0.0.1:8080"
curl.exe -i -H "X-Request-ID: gateway-check" "$base/api/v1/articles?page=1&pageSize=1"
curl.exe -i "$base/ready"
docker compose -f infrastructure/apisix/compose.yaml logs --tail 30 apisix
```

联合部署去掉 `-f infrastructure/apisix/compose.yaml`。第一条请求应返回 `200` 和 `X-Request-ID: gateway-check`，空列表也有效；第二条应返回 `404`。Blog 的 `/live`、`/ready`、`/docs`、`/openapi.yaml` 以及 Agent 健康接口均不作为业务路由。

对照访问日志时，网关标准输出中的 `requestId` 对应 Blog 的 `request_id`。本机 `development` 可在启动 Blog 前设置工作区外的绝对路径 `SCYG_LOG_ROOT`；保留控制台文本，同时把访问记录写入 `blog-backend` 子目录。分卷与清理参数见[配置模板](../../backend/config.example.yaml)的 `log` 段。网关与后端不记录查询串；疑似凭据的编号不写入日志，超长或疑似敏感的 `User-Agent` 会被遮盖。

| 现象 | 检查 |
| --- | --- |
| 网关不健康 | 容器健康检查请求内部 [Status API](https://apisix.apache.org/docs/apisix/status-api/)。检查启动日志、文件挂载、上游变量及文件末尾 `#END`。 |
| 网关健康但业务不可达 | 先检查 Blog 自身就绪状态。本机确认 [Docker Desktop 宿主机地址](https://docs.docker.com/desktop/features/networking/networking-how-tos/#connect-a-container-to-a-service-on-the-host)、监听和防火墙。回环不可达时只绑定已核实的内部接口并限制来源，不直接开放公网监听。 |
| 请求失败 | 按响应 `X-Request-ID` 关联 JSON 访问日志与 Blog 日志。缺少编号时网关生成，非法编号由 Blog 替换。比较 `status`、`upstreamStatus`、`upstreamTime`；未到达 Blog 的错误没有 Blog 业务响应。 |
| 网关记录 `499` | 客户端在响应前断开时，访问日志使用网关侧请求编号。此时 Blog 可能记录已取消的查询失败；先确认完整请求能否正常返回。 |
| SSE 一次性返回 | 在任务执行中订阅，确认终态前收到事件或空闲心跳；再用原 `Last-Event-ID` 重连，检查不重复回放。仅回放已完成的任务不能证明实时性。 |
| 不同访客共用限流 | 对比两个真实来源和同一来源伪造转发头的结果；检查网关连接来源、Blog 可信代理及 `429` 的 `Retry-After`。 |

业务验收按[前端发布验证](../services/frontend/operations.md#发布验证)操作。使用获准的测试内容和模型额度，不在日志中记录凭证、正文或完整事件数据。

## 更新配置

1. 保存上一份可用配置。改路由、上游或插件参数时，只编辑 `apisix.yaml`，文件末尾保留独立的 `#END`。文件模式默认每秒检查修改时间，无需重启。
2. 在独立测试环境可临时把 `blog-media` 的前缀改为 `/media-check/*`，确认原有有效图片地址从 `200` 变成网关 `404`；恢复配置后应回到 `200`。对照容器 ID、启动时间和重载日志，不以容器健康代替路由验证。
3. 若编辑器替换文件后没有更新，用 `docker compose -f infrastructure/apisix/compose.yaml exec apisix cat /usr/local/apisix/conf/apisix.yaml` 检查容器实际读取的内容。单文件挂载仍指向旧文件时，用原地写入方式保存；必要时重新创建网关恢复挂载，再单独复测热更新。
4. 修改 [config.yaml](../../infrastructure/apisix/conf/config.yaml)、镜像或 Compose 环境变量后，在允许断开现有连接的窗口执行 `docker compose -f infrastructure/apisix/compose.yaml up -d --no-deps --force-recreate --wait apisix`。联合部署去掉 `-f` 及其文件参数。重新检查就绪和真实请求。

## 回退

- **路由问题**：恢复上一份可用的 `apisix.yaml`，确认重载和目标请求。启动配置或镜像问题则恢复对应版本并仅重新创建网关。
- **本机恢复直连**：停止独立网关 `docker compose -f infrastructure/apisix/compose.yaml stop apisix`，结束本次 Blog 进程。将 `backend/config.local.yaml` 的 `http.port` 恢复为 `8080`、`http.trusted_proxies` 恢复为 `[]`，保留回环监听。在没有环境变量覆盖的终端启动 Blog，确认 `127.0.0.1:8080` 重新由 Blog 提供服务。
- **联合部署撤回网关**：在维护窗口停止网关，使用同一项目名和数据卷恢复接入前的根 Compose 与配套冒烟入口，恢复 Blog 回环端口映射并移除代理专网和信任配置，按恢复后的定义重新创建 Blog。验证业务入口和 Agent 内部通信。无需回退数据库或修改文章图片地址，不执行 `down --volumes`。
