# SCYG.Blog 接入 IAM 架构设计

**状态：Blog 接入 IAM 已通过[开发环境容器化业务联合验收](#实施顺序和开发验收)，尚未部署到正式环境。** [后端 CI 及镜像扫描](https://github.com/PengYuee/SCYG.Blog/actions/runs/52128007882)已通过；Pillow 漏洞仍阻断 [Agent 依赖审计](services/agent/development.md#开发-ci-与依赖审计)。

本文供 Blog 前后端开发和联调使用。业务规则见[接入需求](requirements/iam.md)，浏览器操作和失败处理见[登录与会话](modules/authentication.md)。

Blog 后端接管浏览器会话，复用 IAM Go SDK 处理登录和令牌。文章、图片和 AI 任务继续使用 Blog 用户 ID。访客阅读和公共搜索不依赖正式用户会话；不新增认证代理，不让 Agent 接入 IAM。

## 目录

1. [系统边界](#系统边界)
2. [工程分层与改动位置](#工程分层与改动位置)
3. [业务用户和数据初始化](#业务用户和数据初始化)
4. [登录、恢复与退出](#登录恢复与退出)
5. [权限定义、同步与执行](#权限定义同步与执行)
6. [署名与基础资料](#署名与基础资料)
7. [前端会话和操作入口](#前端会话和操作入口)
8. [Agent 调用和事件订阅](#agent-调用和事件订阅)
9. [网关与部署边界](#网关与部署边界)
10. [实施顺序和开发验收](#实施顺序和开发验收)

## 系统边界

| 参与方 | 接入后负责什么 |
| --- | --- |
| 浏览器 | 跳转登录，展示会话与权限，提交业务操作。正式用户靠本站 Cookie，公共搜索仍用独立匿名凭证 |
| APISIX | 按域名和路径转发请求，保留媒体及事件流规则。不做第二次令牌内省 |
| Blog 后端 | 处理登录回调、用户关联、会话、权限和业务状态。对内提供权限清单及原有 gRPC 服务 |
| IAM | 统一认证、准入、授权、会话状态和基础资料。Blog 不读 IAM 数据库 |
| Agent | 按已接纳任务的主体与内容范围执行，校验任务所有权。既不保管用户令牌，也不解释 IAM 角色 |

Blog 后端使用三套独立身份，反向拉取权限清单时由 IAM 使用自己的同步身份。下表列出[开发配置](../backend/config.example.yaml)中的客户端及同步方标识，不通过名称推导所属应用。只有公钥登记到 IAM，私钥由使用方单独保管。

| 身份 | 调用方向 | 唯一用途 |
| --- | --- | --- |
| `blog-web` | Blog → IAM | 用户授权、换码、刷新、退出 |
| `blog-api` | Blog → IAM | 内省以 Blog API 为目标的用户令牌和清单同步令牌 |
| `blog-service` | Blog → IAM | 获准后用 `profiles.read` 读取展示资料 |
| `iam-sync` | IAM → Blog | 只读目标应用的权限清单，私钥不交给 Blog |

登录、接口鉴权、资料读取、清单同步分别失败时，只影响依赖该能力的操作。资料不可用不应阻断阅读，清单拉取失败不影响启动；无法确认正式用户身份时不能放行受保护操作。

## 工程分层与改动位置

以下相对 `SCYG.Blog/`。`改` 表示沿用原入口，`增` 表示本次接入新增的实现。

```text
backend/
├── api/openapi.yaml                                  改：浏览器 HTTP 契约
├── migrations/000007_iam_users.{up,down}.sql          增：空库身份关联与文章署名
├── internal/
│   ├── bootstrap/construct.go                        改：装配 SDK、会话及内容授权
│   ├── modules/
│   │   ├── identity/
│   │   │   ├── auth/login_service.go                 改：发起登录、消费回调
│   │   │   ├── auth/session_service.go               增：认证本站会话并查找已有用户
│   │   │   ├── auth/principal_context.go             改：当前主体与权限
│   │   │   ├── user/user_repository.go               改：稳定身份关联
│   │   │   └── user/profile_query.go                 增：按需批量查询与缓存
│   │   └── content/
│   │       ├── article/article_query_service.go       改：区分管理读取与编辑
│   │       ├── application/article_images.go          改：按文章操作处理图片
│   │       └── image/image_reference_service.go       改：按图片状态判断是否核对上传者
│   ├── platform/authentication/authorizer.go          增：按动作裁决
│   ├── permissions/permissions.json                   增：唯一权限定义
│   └── transport/
│       ├── rest/auth_handler.go、auth_middleware.go   改：会话入口和身份分流
│       ├── rest/permissions_handler.go                增：内网只读清单
│       ├── rest/agent_handler.go、agent_events.go     改：任务及流式入口
│       └── grpc/blogcontent/server.go                改：内部受托读取边界
frontend/src/
├── services/auth-session.ts、stores/auth.ts           改：恢复会话、切换与退出
├── router/guards.ts、router/modules/author.ts         改：按操作控制导航
├── request/api/auth.ts、request/auth-policy.ts        改：会话接口与身份选择
└── request/http.ts、request/sse.ts                    改：凭证及错误处理
```

沿用 [Go 后端分层](../backend/AGENTS.md)。REST 负责协议和输入，`identity` 关联本地用户，`platform/authentication` 将可信主体适配为内容权限，文章、图片和字典模块各自校验资源状态。涉及文章和图片的写入仍由 `content/application` 协调事务。SDK、HTTP、数据库对象不直接传进文章实体。

修改 [Blog OpenAPI](../backend/api/openapi.yaml) 后按[前端开发规范](services/frontend/development.md)及后端现有流程重新生成绑定。IAM 的接口与 SDK 由提供方维护，Blog 在现有 `backend/go.mod` 引用明确发布版本，不复制 SDK、不依赖相邻工作树。

## 业务用户和数据初始化

[初始用户表](../backend/migrations/000004_users.up.sql)不再插入默认账号。[版本 7](../backend/migrations/000007_iam_users.up.sql)在空库上替换本地凭据并添加文章作者列；[图片表](../backend/migrations/000002_article_images.up.sql)已有上传者。目标结构如下：

| 数据 | 目标与约束 |
| --- | --- |
| `users.id` | 保留 32 位小写十六进制本地 ID，供文章、图片和 Agent 使用，不直接用 IAM 主体字符串替换 |
| `users.iam_issuer`、`users.iam_user_id` | 保存验证后的 `iss`、`sub`，均非空，组合唯一。签发方只接受已配置的可信来源；主体按 IAM 当前 UUID 契约处理 |
| `users.created_at`、`updated_at` | 保留本地记录时间。去掉本地登录名、密码哈希和默认密码账号；本地记录不充当 IAM 会话或角色副本 |
| `articles.author_id` | 新建时由后端填写，引用 `users.id`；不接受客户端指定或通过编辑改写 |
| `article_images.owner_id`、作者 Run 主体 | 沿用上传人或任务发起人的本地 ID，不能由文章署名推导。匿名主体保持独立格式 |

首次获准登录按签发方和主体查找，没有才创建；并发首次回调用数据库唯一约束仲裁，冲突后读取同一条记录。非登录请求只查关联，不因署名查询、内网调用或匿名访问建号。邮箱和昵称变化不会重建用户。

按[首次部署要求](requirements/iam.md#业务系统接入与首次部署)准备独立空库、媒体目录和 Agent 存储。空库仍须执行结构迁移。执行前先核对数据库和卷，不能靠版本 7 的判空检查防止误操作：迁移被拒绝时仍可能留下 `dirty` 标记。发现目标错误时停止操作，核实结构和版本，不要强改标记或执行全量 `down`。

## 登录、恢复与退出

以下入口已写入 [Blog OpenAPI](../backend/api/openapi.yaml)。协议部分遵循 [IAM 业务应用登录](../../SCYG.IAM/docs/architecture.md#业务应用登录)与[浏览器会话约定](../../SCYG.IAM/docs/architecture.md#浏览器与业务会话)。

| 入口 | 处理和完成条件 |
| --- | --- |
| `GET /api/v1/auth/login` | 替换旧的密码提交。校验返回地址只指向本站可导航页面，保存一次性登录上下文，跳转 IAM |
| `GET /api/v1/auth/callback` | 按当前浏览器和 `state` 一次性取回上下文，通过 SDK 换码并验证身份。只有确认准入、用户关联和会话保存成功后才写 Cookie、返回页面 |
| `GET /api/v1/auth/me` | 从本站会话恢复本地用户、展示资料及有效权限；不返回令牌或私钥。不能把展示资料缺失当作会话失效 |
| `POST /api/v1/auth/logout` | 校验同源写请求，终止本站会话并清理 Cookie，交给浏览器继续 IAM 退出流程；仅本地清理成功不能提示已全局退出 |

登录上下文由后端短期保存，绑定浏览器，按尝试隔离 `state`、`nonce`、PKCE 验证值和返回地址。拒绝准入、回调不匹配或换码失败时不创建业务用户或会话；已关联但会话保存失败时不发 Cookie，重试复用已建用户。没有安全返回目标时回首页。

浏览器只持有本站 `Secure`、`HttpOnly`、主机限定的会话 Cookie。后端使用 SDK 的 Redis 会话存储和独立键空间，访问令牌与刷新令牌不交给脚本。每次受保护请求的处理顺序：

1. 先按路由选择身份。正式用户调用 SDK `Sessions.Authenticate`，按需刷新并在线内省。核对会话、令牌、主体和目标应用，再解析本地 ID；不借上一次成功结果放行。
2. 正式业务请求（含 SSE 重订）用 `X-Expected-User-Id` 传递页面已确认的本站用户 ID，只与当前认证结果比对，不据此授权。缺失、重复、错号或权限不足均返回 `403`，保留登录，不重放写入。恢复会话、登录、回调、退出及匿名请求不依赖该头。已失效会话返回 `401`，仅清理对应会话；IAM 或会话存储暂不可用返回 `503`，不当作退出。任务归属不匹配仍按既有 `404` 隐藏资源。
3. 写请求按可信外部源校验 `Origin` 并实施 CSRF 防护，覆盖退出、图片上传及任务变更。OIDC 回调使用自身的一次性关联校验。业务拒绝、冲突或网络结果不明时不自动重放写请求。

## 权限定义、同步与执行

以[八项业务权限](requirements/iam.md#业务权限清单)为准。应用编码 `blog`，按 [IAM 清单契约](../../SCYG.IAM/docs/architecture.md#权限点定义与代码生成)维护唯一的 [permissions.json](../backend/internal/permissions/permissions.json)。修改后在 `backend/` 执行 `go generate ./internal/permissions`，同步生成 [Go](../backend/internal/permissions/permissions.gen.go) 和[前端常量](../frontend/src/generated/permissions.ts)。业务启动后才由 IAM 拉取；失败不阻塞启动、不替换现有授权。清单只定义能力，不设置用户和角色。

`GET /internal/iam/permissions` 复用 Blog HTTP 服务，仅内网可达。以 `blog-api` 内省来令牌，要求目标为本应用、调用者为 `iam-sync` 且具备 `permissions.read`。个人 Cookie、超级管理员用户令牌和资料令牌都不能替代。返回运行版本所用的原清单。

联合验收前须为现有 HTTP 服务准备 IAM 信任的**内网 HTTPS 入口**，并在 IAM 登记允许的源。开发版 Blog 自身监听 HTTP，不能把明文地址直接当作同步地址，也不能为联调在公网 APISIX 放开清单路径。配置要求见 [IAM 开发指南](../../SCYG.IAM/docs/development.md#权限清单与普通会话刷新)。

后端以本次内省的全权限标识或完整权限编码裁决，不解释角色名、不按前缀放行。保留业务动作与权限编码的区别：

- [管理查询](../backend/internal/modules/content/article/article_query_service.go)使用独立的读取动作。读取、修改、发布、归档、删除各走对应裁决，不按文章作者过滤。创建即发布要同时检查创建与发布；编辑已发布正文不走发布动作。内部预览或返回写入结果不能意外增加独立的编辑权限要求，也不能借写接口开放任意管理读取。
- 文章编辑器需要未公开的分类和标签。为创建或编辑操作提供仅含选择所需字段的字典读取，不扩大访客查询，也不要求字典维护权。维护字典才检查 `taxonomy.manage`。
- 上传入口接受有创建或编辑能力的用户。保存按实际文章动作授权，不再单独授权图片提交。正文不变时跳过图片处理；引用变化时在文章事务内更新引用，正式图片可跨文章共享，不核对上传者、不重复更新状态。仅在提交临时图片、恢复待回收图片或取消上传时核对上传者。移除只解绑本篇引用，仍被引用的文件不进入回收。沿用[图片生命周期](modules/article-images.md)。

## 署名与基础资料

文章查询先取本地作者 ID，再批量取得身份关联。按签发方和主体去重，未命中项通过 [Go 服务客户端](https://github.com/PengYuee/SCYG.IAM.Go#资料查询)分批查询，每批不超过 100 个 ID，按返回 ID 合并。网络请求放在数据库事务之外，列表不逐篇调用 IAM。

Blog 只缓存成功取得的展示资料，最长 15 分钟，到期按需获取，不全量同步。资料缺失或服务不可用时返回占位名和默认头像，不用邮箱补位，不缓存失败结果。当前头像地址可供浏览器直接加载，不附加机器令牌；旧地址失效时回退默认头像。浏览器不得通过 Blog 按任意 IAM ID 查询用户。

## 前端会话和操作入口

- 停用 `scyg.auth.session` 中的作者 Bearer，启动时不再信任旧存储。由会话控制器请求本站 `me`，路由守卫区分恢复中、未登录、无权限和暂不可用。公开页面不等待会话服务成功才显示。
- 作者入口由实际能力决定，不统一跳到新建文章页。按权限控制列表、创建、修改、发布、字典和 AI 操作；编辑已有文章需要先读取。个人设置跳转 IAM，不另建资料编辑页。
- 切换账号或退出时停止旧订阅、清理旧作者的临时数据并通知其他标签页重新获取会话。保留请求代次校验，旧请求的 `401` 不清除后来登录的会话。匿名 `401` 只处理该匿名凭证。
- 保留[主动退出保护](modules/authentication.md#主动退出)：正在写入时先提示，允许退出后在旧身份仍有效时发起未保存图片的取消，再走后端退出。不得为清理图片延长失效会话。

## Agent 调用和事件订阅

沿用 [AgentControl](../contracts/proto/scyg/agent/v1/agent_control_service.proto) 和 [BlogContent](../contracts/proto/scyg/blog/v1/blog_content_service.proto)。`AUTHOR` 和 `PUBLIC` 是服务端确定的两种任务范围，不新增枚举，不向 Agent 传用户令牌。

| 请求 | Blog 选择身份和处理方式 |
| --- | --- |
| 首页搜索、匿名凭证签发 | 忽略正式登录状态，保留匿名额度、限流和连接限制。搜索只接受有效匿名凭证 |
| 作者创建、回应交互 | 使用正式会话并同时检查 `ai.use` 与 `article.read`，从本地用户派生主体。四种能力不例外 |
| 共用任务查询、事件流、取消 | 显式携带匿名 Bearer 时只按匿名规则验证，失败不改用 Cookie；否则走正式会话和双权限。两条路径都要校验原主体和冻结范围 |

任务创建时由 Blog 决定内容范围。Agent 按持久化的主体与范围执行，不能从浏览器、提示词或模型工具参数覆盖。已接纳的作者任务可继续使用接纳时的管理读取范围，不要求每次工具调用重新联系 IAM；查询结果、继续任务、取消和重新订阅是新请求，必须重新鉴权。

**内部读取信任边界**：现有 BlogContent 文章读取只传用户 ID 和内容范围，不能据此还原原始会话。仅允许受信任的 Agent 在隔离网络调用。Blog 核实本地用户有效，并只给受托的 `AUTHOR` 读取路径管理文章读取能力；公开请求必须是匿名主体，只返回已发布内容。普通搜索、按 ID 读取、检索候选及最终引用复查遵循同一范围。索引回源是独立的系统用途，不用来直接回答用户。

内部用户 ID 不是通用授权证明。当前 AI 没有写工具，不给内部读取身份授予创建、修改、发布、归档或字典维护权。已有写 RPC 不得凭该身份执行写入或回放管理结果。以后若开放 AI 写入或接入其他内部调用方，须先确定独立授权依据，不能沿用只读信任。

前端 [SSE 通道](../frontend/src/request/sse.ts) 按身份选择凭据：作者订阅携带同源会话，匿名订阅只带匿名凭证。重连保留 `Last-Event-ID`，先重新验证会话、权限及任务归属，再开始推流。`401`、`403` 不循环重试，不切换身份。已建立连接的即时断流不在本期承诺内。

## 网关与部署边界

[本机同源 HTTPS](infrastructure/apisix.md#本机同源-https)统一提供 Blog 页面、API、回调、媒体与 SSE 入口，IAM 使用独立主机。登记精确的登录和退出回调；网关保留外部主机和协议，转发 Cookie、匿名授权头、游标及 `Set-Cookie`，不记录凭据或回调授权码。SDK 引用、密钥和容器配置见[后端运行说明](services/backend/README.md#本地运行)。

沿用[现有路由分工](../infrastructure/apisix/conf/apisix.yaml)：事件流不缓冲，媒体独立转发。公网不开放 `/internal/iam/permissions`、内部 gRPC 或 Agent 控制端。业务权限由 Blog 判断，不在网关统一拦截匿名路径。公共网关归属迁移是另一项工作，不是本次修改相邻仓库的授权。

## 实施顺序和开发验收

| 阶段 | 交付范围 | 进入下一步前应确认 |
| --- | --- | --- |
| 第七批：设计 | 接入需求、职责、数据与权限边界 | 对照[验收清单](requirements/iam.md#选型与验收清单)确认实施范围。正式消费前落实 SDK 发布版本、签发方、回调地址和独立密钥 |
| 第八批：登录和用户 | 同源入口、登录回调、会话、退出、本地用户、资料查询及前端恢复 | 普通用户可登录但无默认写权；拒绝准入不建号；并发登录不重复建号。未接好授权的管理入口默认拒绝 |
| 第九批：业务授权 | 清单与生成常量、文章和图片、字典、作者 AI、匿名分流、前端菜单和按钮 | 逐项核对直接调用与页面一致；普通权限变更、失去准入、任务隔离及重连符合要求 |
| 第十批：联合验收 | 经真实网关验证 IAM、Blog、Agent 和浏览器 | 对照两设备、同一旧令牌、匿名与作者请求，核实登录退出、撤权、资料降级、权限同步及 SSE |

2026-12-27，Blog `e856c43` 与 IAM `5c7a84b` 在隔离开发环境从空库完成联验。IAM、Blog 前后端、APISIX、Agent 及数据服务均在容器内运行，Edge 和模型服务在宿主机运行。实测通过登录与退出、业务授权、权限清单同步、公开阅读与资料降级、匿名搜索与作者任务隔离、写作交互及 SSE 在途重订。普通撤权在刷新后生效，失去应用准入时同一枚未到期令牌立即失效。退出一个 Edge 会话不影响另一个独立登录。

本次使用真实前端页面和独立的内网 HTTPS 清单入口，未执行整套 [`task qa:agent` 质量门禁](services/agent/operations.md#完整门禁与运行证据)。联调时**前后端版本要配套，旧页面须刷新**，否则正式业务请求会因缺少预期用户 ID 被拒绝。当前没有线上旧版本或生产流量需要切换，首次正式部署另行安排。
