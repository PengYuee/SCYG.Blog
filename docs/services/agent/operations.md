# Agent 服务运行手册

**目录**：[适用范围](#适用范围) · [运行前检查](#运行前检查) · [认证与网络](#认证与内部网络边界) · [文章同步](#文章同步与补发) · [SSE 重连](#sse-重连与流过期) · [租约与关闭](#租约恢复和受控关闭) · [Provider 故障](#provider-故障) · [checkpoint 兼容性](#checkpoint-兼容性) · [扩容](#扩容触发条件) · [完整门禁](#完整门禁与运行证据)

## 适用范围

本手册面向 Agent 单进程、PostgreSQL 真相库/checkpoint，以及 Redis 流和公共额度/执行租约。Blog 承接作者 JWT、独立匿名凭证、业务 HTTP 与透明 SSE，Agent 仅提供内部 gRPC 和 health HTTP；组件职责见 [架构](architecture.md)，公共控制配置与故障边界见 [public-search](public-search.md)。

## 运行前检查

1. 在仓库根目录运行 `task qa:agent:static`，按实际退出码与输出记录结果；静态门禁不覆盖真实 PostgreSQL、Redis、Provider 或 Compose。
2. 动态部署前确认 Docker、Compose、获批 Agent PostgreSQL 拓扑、完整 `agent/.env`、Blog 内部 gRPC 地址和 Provider 配置可用；Agent 不需要 JWT 公钥。
3. 在所选拓扑目录运行 `docker compose config --quiet`，确认配置可展开，不输出包含真实凭据的完整配置。
4. 运行 `docker compose up --build --wait`，等待 `agent-setup` 成功和 Agent readiness。
5. 正常停止运行 `docker compose down --remove-orphans`，保留数据库卷。只有确认要删除本地状态时才追加 `--volumes`。

配置展开、readiness 与业务冒烟分别记录实际结果；静态检查或进程存活不能代替完整动态验收。原生安装与运行步骤见[首次本机启动](README.md#首次本机启动)；Docker 构建不接收宿主机 `BUF_TOKEN`，原生生成设置的 token 不适用于容器生成。

## 认证与内部网络边界

Blog 管理作者登录 JWT 和独立用途的匿名搜索凭证。Agent 不承接浏览器凭证，也不消费 Run JWT 或 service JWT；内部 AgentControl/BlogContent 明确携带可信主体和内容范围，逐次校验 owner/范围或现有 Blog 授权，不得暴露到公网。

本地 [Agent Compose](../../../agent/compose.yaml) 只映射 PostgreSQL 与 health HTTP 的 loopback 端口，不映射 Agent gRPC；根 [Compose](../../../compose.yaml) 提供 Blog↔Agent 集成，Blog 指向 `agent:9090`，Agent 指向 `blog:9091`，两个 gRPC 端口均不映射宿主。运行 JWT 的旧公钥挂载及环境变量已不属于当前配置。

根集成拓扑使用根 `.env.example`，独立 Agent 拓扑使用 `agent/.env.example`，两者的数据库主机名与 Blog 配置不同，不互换模板。仅在根 `.env` 不存在时运行 `Copy-Item .env.example .env`，填写必填值后按[网关联合部署](../../infrastructure/apisix.md#联合部署)启动。本机 Provider 的容器 URL 使用 `host.docker.internal`；模型名称须来自该 Provider 的实际支持列表。

联合部署的业务冒烟从 `apisix:9080` 的宿主映射发现入口。Blog 的 `/ready` 必须在该入口返回 `404`；容器内健康检查仍直连各自服务。网关不转发 Agent HTTP，也不参与内部 gRPC。

根拓扑先以一次性 `blog-setup` 和 `agent-setup` 完成各自数据库初始化，两个任务成功后才启动对应常驻服务。Blog 初始化复用镜像内 `/migrate -config= up`；重复启动应用尚未完成的迁移，不清除已有业务数据。Blog 常驻进程仍只检查迁移版本，不自动修改 schema。

Agent PostgreSQL 服务使用固定 digest 的 PostgreSQL 17 / pgvector 0.8.1 镜像；Blog 数据库镜像保持独立。已有 PostgreSQL 17 卷继续保留，不用 `down --volumes` 升级。`agent-setup` 使用管理员连接在目标数据库幂等启用 `vector`，再由原有应用账号执行迁移，建立 1024 维向量投影；不能只依赖首次空卷初始化 SQL，也不在常驻进程中建扩展或表。

本机原生 PostgreSQL 需有匹配版本的 pgvector 扩展文件，缺少时 setup 会失败；安装文件、管理员准备、迁移和实际检索是不同检查。向量库最小验收入口与数据清理范围见[开发指南](development.md#pgvector-最小闭环)。文章索引同步是独立可选组件，需先升级 Blog 至 migration 6，并配置 Embedding 和两侧相同的专用 Stream；搜索 Recipe 通过只读 RAG 工具使用已完成片段，查询与索引消费开关分离，见[搜索工具配置](development.md#搜索工具配置)。

公共搜索启用前，核对所有副本的输入限制、环境前缀及租约配置。根 Redis 使用 AOF、持久卷和 noeviction；额度及名额没有本地无限放行兜底。升级到当前 Run 内容范围和执行截止时间迁移后再启动；既有 Run 回填 author，不删除业务数据。配置与故障操作详情见 [公共搜索控制](public-search.md)。

## 文章同步与补发

Blog 和 Agent 的索引开关默认关闭。启用前核对 Blog schema 版本、Agent 向量表、真实 Embedding 配置、内部回源地址以及两侧 Stream 名称；配置与手工补发命令见[开发指南](development.md#真实文章索引同步)。已初始化且使用自定义数据库身份的环境，只执行所需向上迁移，不为启用索引重跑首次角色准备或 `setup`。

Blog 启动即补发尚未完成的版本，此后每天按 UTC 配置时刻补发，包含软删除。常规保存成功但索引尚未更新时，先检查文章 `version` 与 `indexed_version`、Blog 投递日志和 Redis PEL；恢复依赖后可运行同一个手工补发入口，不需要修改正文或业务版本来触发。确认只表示向量处理已经完成，投递成功不表示已可检索。

只允许一个 Agent 实例启用索引消费者。失败消息不会提前确认，闲置超过回收阈值后重试；正常关闭会取消在途任务并保留 PEL。索引组件终止时 readiness 会失败，应恢复依赖并正常重启，不清空 Stream、PEL 或业务表来消除告警。模型或切块参数变化时先停止消费者，另行安排受控重建，不能仅改配置后继续使用旧进度。

## SSE 重连与流过期

当前浏览器 SSE 使用 Agent 编码的 Run-bound opaque cursor，由 Blog 透明转发；不是 Redis Stream ID 或公开数值 cursor。格式与 subscription-ready 边界见[流式合同](streaming.md)。

遇到断线或游标错误时，记录 Run、cursor、状态和时间，不保存 Authorization 值或完整 SSE data。通过 Blog 读取已授权 Run 快照判断持久状态，再按合同恢复订阅；不得重跑模型、工具或 mutation 来补流。checkpoint 也不是 SSE 事件日志。

## 租约恢复和受控关闭

Worker 的租约围栏归 Agent truth 数据库所有，失去 lease 的 Worker 不能提交终态。Tool 成功账本仅在已有 `rpc_started_at` 标记时将恢复结果视为未知。生产读取 Gateway 使用 Run dispatcher：gRPC Call 和异步检索操作都在持有 Run 行锁时启动，释放事务后再等待结果；事务退出异常会取消已启动操作并收敛协程清理，但不能据此断言远端未执行或自动重放外部写入。

正常关闭让进程在预算内 drain。杀进程、等待 lease 过期并由替代进程恢复，只用于隔离的真实拓扑演练；必须验证旧 lease 提交被拒绝，不能用源码存在来声明恢复已通过。

## Provider 故障

1. 记录 Provider 的稳定错误类别和 HTTP 状态，不记录请求正文或模型返回正文。
   URL must not contain secrets.
   Authorization must not appear in logs.
2. 提供方失败时先核对实际运行器的重试与输出边界；已输出内容或外部副作用后，不得仅为补流而重复模型或工具请求。
3. 确认 Run 是否已产生终态 `run_failed` 或 `run_cancelled`，通过 SSE cursor 回放观察，不依赖通知消息。
4. 恢复 Provider 后只处理新的或明确可恢复的 Run。未知外部工具结果必须保持未知，不能猜测成功。

## checkpoint 兼容性

LangGraph 或 checkpoint 依赖升级是兼容性变更，不是常规重启。先在隔离拓扑验证已有 checkpoint 的恢复，再部署。readiness 因 checkpoint schema、对象、迁移序列或依赖元数据不兼容而失败时，停止 rollout，保留数据并回退经验证的版本。不要删除 checkpoint、手工修表或用事件表替代执行状态。

## 扩容触发条件

先使用当前单进程拓扑。只有持续容量不足，且真实 PostgreSQL/Redis 验证认领无重叠、lease fencing、流过期恢复、drain 和 checkpoint 恢复后，再评估多进程；容量与运行器以现行配置和组合根为准。

## 完整门禁与运行证据

从仓库根运行 `task qa:agent`，检查范围与前置条件见[开发指南](development.md#本地拓扑)。该入口执行当前 Blog↔Agent gRPC/Recipe 路径的完整门禁，静态 QA 不能替代真实 Redis、PostgreSQL、Provider 与 SSE 的动态验收。

每次验证保留实际命令、对应代码状态、退出码和 receipt，未执行或环境阻塞时明确记录，不宣称 E2E 已通过。
