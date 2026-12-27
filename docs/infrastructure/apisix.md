# APISIX 网关运行手册

本机联调 IAM 时，从 **`https://blog.localhost:8443`** 打开博客。页面、API、登录回调、媒体和事件流共用这个入口。只检查后端接口时，仍可使用独立网关或根 Compose 的 HTTP 入口；它们不提供页面，不能替代同源 HTTPS 联调。

**目录**：[入口与端口](#入口与端口) · [独立启动](#独立启动) · [本机同源 HTTPS](#本机同源-https) · [联合部署](#联合部署) · [客户端地址](#客户端地址) · [路由与传输](#路由与传输) · [检查与排障](#检查与排障) · [更新配置](#更新配置) · [回退](#回退)

## 入口与端口

| 位置 | 独立网关 + 本机 Blog | 根 Compose |
| --- | --- | --- |
| 前端 | HTTPS 模式下网关访问 `host.docker.internal:5173` | 前端仍须另行同源托管 |
| APISIX | 默认 `127.0.0.1:8080` → 容器 `9080`；HTTPS 模式仅发布 `127.0.0.1:8443` | 默认 HTTP，可用 `SCYG_API_PORT` 调整宿主端口 |
| Blog HTTP 上游 | `host.docker.internal:8082` | `blog:8080`，不发布到宿主机 |
| Blog → Agent gRPC | `127.0.0.1:9090` | `agent:9090` |
| Agent → Blog gRPC | `127.0.0.1:50051` | `blog:9091` |
| 网关就绪检查 | HTTP：容器内 `127.0.0.1:7085/status/ready`；HTTPS：校验证书并确认业务入口 `/ready` 返回 `404` | 同独立 HTTP 模式 |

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

联调 IAM 时继续[本机同源 HTTPS](#本机同源-https)，跳过以下 HTTP 命令。只检查 API 时，在第二个终端检查上游，再启动网关：

```powershell
$gateway = "infrastructure/apisix/compose.yaml"
Invoke-RestMethod http://127.0.0.1:8082/ready
docker compose -f $gateway config --quiet
docker compose -f $gateway up -d --wait
docker compose -f $gateway ps
```

按[检查与排障](#检查与排障)访问文章列表，确认 Docker Desktop 到宿主机的连接。启用公共搜索前再核实[客户端地址](#客户端地址)。独立网关不启动数据库、Redis 或 Agent，不读取它们的连接凭据。

如需更换上游，在启动网关的终端设置 `$env:BLOG_UPSTREAM`，格式为 `主机名:端口`，不带协议或路径。容器内 `127.0.0.1` 指向网关自己，不能用来访问宿主机。

## 本机同源 HTTPS

使用 Docker Desktop 和 Compose 2.24.4 或更新版本。[HTTPS 覆盖文件](../../infrastructure/apisix/compose.https.yaml)用 `!override` 替换端口映射，和独立 HTTP 模式共用一个网关实例。切换模式会断开已有连接，不要把覆盖文件直接叠加到根 Compose。

1. 让 `blog.localhost` 解析到 `127.0.0.1`。在工作区外的专用目录准备浏览器及系统信任的 `blog.localhost.pem`（证书链，SAN 包含 `blog.localhost`）和 `blog.localhost-key.pem`（匹配的无口令 PEM 私钥）。目录将只读挂载给网关，不放 CA 私钥或其他凭据。不要关闭证书校验。
2. 按[独立启动](#独立启动)准备 Blog。将 Blog 外部来源设为 `https://blog.localhost:8443`，IAM 使用独立主机。向 IAM 精确登记 `https://blog.localhost:8443/api/v1/auth/callback`，退出后返回地址也要与 Blog 配置逐字相同（如 `https://blog.localhost:8443/`）。`POST /api/v1/auth/logout` 是本站退出接口，不是退出后的页面。
3. 在已准备好前端依赖的终端运行 `pnpm --dir frontend dev --host 127.0.0.1 --port 5173 --strictPort`。保留[前端运行时配置](../../frontend/public/config.json)中的 `serverUrl: "/"`，不要在浏览器直接打开 Vite 端口。
4. 另开终端，在仓库根目录执行：

```powershell
$env:BLOG_TLS_DIR = "D:\local-certs\blog" # 替换为上述专用目录
$gateway = "infrastructure/apisix/compose.yaml"
$https = "infrastructure/apisix/compose.https.yaml"
Invoke-RestMethod http://127.0.0.1:8082/ready
docker compose -f $gateway -f $https config --quiet
docker compose -f $gateway -f $https up -d --wait
docker compose -f $gateway -f $https ps
```

打开 `https://blog.localhost:8443`，确认没有证书警告，刷新文章详情仍能加载。检查 `/config.json`、文章列表和已有图片均来自该来源，`/internal/iam/permissions` 和 `/ready` 返回 `404` 而非首页。若只有页面返回 `502`，检查容器到宿主机 `5173` 的连通性；容器健康并不表示 Vite 已就绪。

在配好 IAM 的环境中从页面发起登录。成功回调应由 Blog 返回 `303`，浏览器回到本站后能通过 `/api/v1/auth/me` 恢复会话。退出时确认浏览器继续访问 IAM 并返回登记页面。再按[检查与排障](#检查与排障)分别核对匿名和作者事件流。仅核对状态码、来源和凭据是否携带，不复制回调完整地址、Cookie、令牌或含凭据的网络记录。

## 联合部署

下列默认 HTTP 命令不用于 IAM 登录。执行[联合验收](../services/agent/operations.md#完整门禁与运行证据)时，脚本依次加载根 `compose.yaml`、`infrastructure/apisix/compose.https.yaml` 和根 [compose.qa.yaml](../../compose.qa.yaml)。最后一层按仓库根路径挂载[验收配置](../../infrastructure/apisix/conf/qa.conf)，用固定登录落地页代替 Vite，只发布回环 HTTPS 8443。不要省略最后一层，也不要将验收入口作为生产 TLS 配置。

按 [Agent 联合运行说明](../services/agent/operations.md#认证与内部网络边界)填写根 `.env`。首次启动会构建 Blog 和 Agent，并执行各自的初始化任务。确认目标数据库、凭据、数据卷与 Provider 属于本次部署环境后执行：

```powershell
docker compose config --quiet
docker compose up -d --build --wait
docker compose ps
docker compose port apisix 9080
```

不要把含真实凭据的完整展开配置写入日志。根拓扑将 `BLOG_UPSTREAM` 固定为 `blog:8080`。网关等 Blog 容器健康后启动，不等待 Agent。Agent 的宿主健康端口默认只绑定 `127.0.0.1:8081`；两个 gRPC 端口均不发布。

启动前检查 Docker 网络和宿主路由。代理专网 `SCYG_GATEWAY_SUBNET` 内，APISIX 使用 `SCYG_GATEWAY_IP`，Blog 使用 `SCYG_BLOG_PROXY_IP`。两者必须不同，且不要占用网段的网关地址。只固定 APISIX 地址时，先启动的 Blog 可能动态占用该地址。修改网段时同步修改两个地址，Blog 仍只信任 APISIX。

联合验收还需独立的 `SCYG_QA_SUBNET` 供内部服务使用，不能与代理专网、已有网络或宿主路由重叠。验收独占回环 8443；其他并行实例还需不同的项目名、业务端口和 Agent 健康端口。更换已有网络前安排停机窗口，不删除数据卷。

## 客户端地址

网关直接接收客户端连接，删除外来 `X-Forwarded-For` 和 `X-Real-IP`，再由代理根据连接来源构造上游头。Blog 仅在直接对端可信时使用转发地址。公共搜索仍按 [Blog 识别出的 IP](../../backend/internal/transport/rest/public_search_handler.go) 限频，IP 不是匿名身份。

**联合部署**：APISIX 和 Blog 共用 `blog-proxy` 专网。根 Compose 用同一个网关 IP 设置容器地址和 Blog 的 `SCYG_HTTP_TRUSTED_PROXIES`，不要套用本机回环示例。Blog 另接默认网络访问内部服务。

**Windows 本机开发**：在第二个终端通过网关请求文章列表，趁上游连接仍保持时检查 Blog 的入站连接。不要直连 `8082` 做这项检查。

```powershell
$base = "https://blog.localhost:8443" # 仅 HTTP 模式改为 http://127.0.0.1:8080
Invoke-RestMethod "$base/api/v1/articles?page=1&pageSize=1" | Out-Null
Get-NetTCPConnection -LocalPort 8082 -State Established |
    Select-Object LocalAddress, RemoteAddress, OwningProcess
```

核对属于 Blog 进程且来自网关的连接，只将已确认的 `RemoteAddress` 填入 `backend/config.local.yaml` 的 `http.trusted_proxies` 列表，重新启动 Blog 后复测。该配置接受 IP 或 CIDR，不接受上游域名。信任回环地址也会信任本机其他进程，因此只适用于可信开发机。

不要把网关日志里的 `clientIp` 当作 Blog 要信任的代理地址。前者是客户端到网关这一跳，后者是网关到 Blog 这一跳。如果 Docker Desktop 转发后不同客户端已经变成同一来源，应用无法从不可信请求头还原原地址；对外开放前须在能保留来源的网络上验证。

## 路由与传输

[apisix.yaml](../../infrastructure/apisix/conf/apisix.yaml) 的三条路由共用 `blog-http` 服务与 `blog` 上游，不重试写请求，也不改写业务前缀。

本机 [HTTPS 覆盖文件](../../infrastructure/apisix/compose.https.yaml)在容器启动时读取挂载的 PEM，供 APISIX 原生 SSL 监听器按 `blog.localhost` 匹配证书。[页面转发配置](../../infrastructure/apisix/conf/https.conf)只限制来源和转发页面，不再单独声明静态 TLS 监听器。HTTP 模式不加载证书。

API 和媒体请求保留原始 `Host` 和 `Origin`。APISIX 按连接和外部主机生成 `X-Forwarded-Proto`、`X-Forwarded-Host` 和 `X-Forwarded-Port`。Blog 接收会话 Cookie、匿名 `Authorization` 及 `Last-Event-ID`，响应的 `Set-Cookie` 与跳转地址原样返回。网关不替 Blog 鉴权。页面、前端资源与热更新 WebSocket 交给 Vite，不向它传递 Cookie、授权头或 Referer。

| 路径 | 行为 |
| --- | --- |
| `/api/v1/*` | 包括登录、作者管理、图片上传、AI 和跨域预检。认证、CORS、限流与业务错误仍由 Blog 处理。 |
| `/media/*` | 保留媒体内容、`Cache-Control`、`ETag` 和条件读取的 `304`。 |
| `GET /api/v1/runs/:runId/events` | 优先匹配，关闭响应缓冲，读取间隔上限 180 秒。按[流式合同](../services/agent/streaming.md)透传凭证、游标和帧。 |

网关连接上游限时 3 秒、发送 30 秒，普通读取 60 秒。关闭请求体缓冲，不在网关用统一大小限制提前替换 Blog 的错误响应。Blog 普通请求上限 1 MiB；仅无查询串的 `POST /api/v1/manage/article-images` 使用图片请求上限，默认整包 6 MiB、文件 5 MiB。详见[请求限制](../../backend/internal/platform/httpserver/middleware.go)和[配置模板](../../backend/config.example.yaml)。

## 检查与排障

```powershell
$base = "https://blog.localhost:8443" # 仅 HTTP 模式改为 http://127.0.0.1:8080
curl.exe -i -H "X-Request-ID: gateway-check" "$base/api/v1/articles?page=1&pageSize=1"
curl.exe -i "$base/ready"
docker compose -f infrastructure/apisix/compose.yaml logs --tail 30 apisix
```

联合部署去掉 `-f infrastructure/apisix/compose.yaml`。第一条请求应返回 `200` 和 `X-Request-ID: gateway-check`，空列表也有效；第二条应返回 `404`。Blog 的 `/live`、`/ready`、`/docs`、`/openapi.yaml` 以及 Agent 健康接口均不作为业务路由。

对照访问日志时，网关标准输出中的 `requestId` 对应 Blog 的 `request_id`。本机 `development` 可在启动 Blog 前设置工作区外的绝对路径 `SCYG_LOG_ROOT`；保留控制台文本，同时把访问记录写入 `blog-backend` 子目录。分卷与清理参数见[配置模板](../../backend/config.example.yaml)的 `log` 段。网关与后端不记录查询串；疑似凭据的编号不写入日志，超长或疑似敏感的 `User-Agent` 会被遮盖。

本机 HTTPS 模式还关闭业务监听器的原始 Nginx 错误日志，避免上游连接失败时把带授权码的请求行或 Referer 写入日志。启动诊断和脱敏的 JSON 访问日志仍保留。回调成功或失败时，网关访问日志都应只显示 `/api/v1/auth/callback`，不含 `code`、`state` 或响应头。不要用默认 HTTP 模式接收 IAM 回调。

| 现象 | 检查 |
| --- | --- |
| 网关不健康 | HTTP 模式检查内部 [Status API](https://apisix.apache.org/docs/apisix/status-api/)。HTTPS 模式检查证书主机名、有效期、私钥匹配及业务入口 `/ready` 是否为 `404`。两种模式都应核对启动日志、文件挂载、上游变量及文件末尾 `#END`。 |
| 网关健康但业务不可达 | 先检查 Blog 自身就绪状态。本机确认 [Docker Desktop 宿主机地址](https://docs.docker.com/desktop/features/networking/networking-how-tos/#connect-a-container-to-a-service-on-the-host)、监听和防火墙。回环不可达时只绑定已核实的内部接口并限制来源，不直接开放公网监听。 |
| 请求失败 | 按响应 `X-Request-ID` 关联 JSON 访问日志与 Blog 日志。缺少编号时网关生成，非法编号由 Blog 替换。比较 `status`、`upstreamStatus`、`upstreamTime`；未到达 Blog 的错误没有 Blog 业务响应。 |
| 网关记录 `499` | 客户端在响应前断开时，访问日志使用网关侧请求编号。此时 Blog 可能记录已取消的查询失败；先确认完整请求能否正常返回。 |
| SSE 一次性返回 | 在任务执行中订阅，确认终态前收到事件或空闲心跳；再用原 `Last-Event-ID` 重连，检查不重复回放。仅回放已完成的任务不能证明实时性。 |
| 不同访客共用限流 | 对比两个真实来源和同一来源伪造转发头的结果；检查网关连接来源、Blog 可信代理及 `429` 的 `Retry-After`。 |

业务验收按[前端发布验证](../services/frontend/operations.md#发布验证)操作。使用获准的测试内容和模型额度，不在日志中记录凭证、正文或完整事件数据。

## 更新配置

HTTPS 模式下，启动或重建时始终用 `docker compose -f $gateway -f $https`，更换证书或 `https.conf` 后按第 4 步重建。只用基础文件重建会切回 HTTP。

1. 保存上一份可用配置。改路由、上游或插件参数时，只编辑 `apisix.yaml`，文件末尾保留独立的 `#END`。文件模式默认每秒检查修改时间，无需重启。
2. 在独立测试环境可临时把 `blog-media` 的前缀改为 `/media-check/*`，确认原有有效图片地址从 `200` 变成网关 `404`；恢复配置后应回到 `200`。对照容器 ID、启动时间和重载日志，不以容器健康代替路由验证。
3. 若编辑器替换文件后没有更新，用 `docker compose -f infrastructure/apisix/compose.yaml exec apisix cat /usr/local/apisix/conf/apisix.yaml` 检查容器实际读取的内容。单文件挂载仍指向旧文件时，用原地写入方式保存；必要时重新创建网关恢复挂载，再单独复测热更新。
4. 修改 [config.yaml](../../infrastructure/apisix/conf/config.yaml)、镜像或 Compose 环境变量后，在允许断开现有连接的窗口执行 `docker compose -f infrastructure/apisix/compose.yaml up -d --no-deps --force-recreate --wait apisix`。联合部署去掉 `-f` 及其文件参数。重新检查就绪和真实请求。

## 回退

- **路由问题**：恢复上一份可用的 `apisix.yaml`，确认重载和目标请求。启动配置或镜像问题则恢复对应版本并仅重新创建网关。
- **本机恢复直连**：停止独立网关 `docker compose -f infrastructure/apisix/compose.yaml stop apisix`，结束本次 Blog 进程。将 `backend/config.local.yaml` 的 `http.port` 恢复为 `8080`、`http.trusted_proxies` 恢复为 `[]`，保留回环监听。在没有环境变量覆盖的终端启动 Blog，确认 `127.0.0.1:8080` 重新由 Blog 提供服务。
- **联合部署撤回网关**：在维护窗口停止网关，使用同一项目名和数据卷恢复接入前的根 Compose 与配套冒烟入口，恢复 Blog 回环端口映射并移除代理专网和信任配置，按恢复后的定义重新创建 Blog。验证业务入口和 Agent 内部通信。无需回退数据库或修改文章图片地址，不执行 `down --volumes`。
