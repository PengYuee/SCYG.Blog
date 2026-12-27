# Agent 服务开发

**目录**：[当前运行路径](#当前运行路径) · [静态检查](#静态检查入口) · [本地拓扑](#本地拓扑) · [配置和脱敏](#配置和脱敏) · [数据库与迁移](#数据库迁移和-checkpoint) · [交付边界](#交付边界)

## 当前运行路径

浏览器通过 APISIX 向 Blog 发起 HTTP 请求和 SSE 订阅。Blog 验证作者或匿名搜索凭证，经内部 AgentControl gRPC 控制任务。Agent 以 Recipe AgentRunner 为唯一生产执行路径；BlogContent 按冻结的 author/public 范围读取，生产工具仍只开放读取。源码职责见[架构](architecture.md)，流式合同见[流式说明](streaming.md)，公共额度与预算见[公共搜索控制](public-search.md)。

## 静态检查入口

在仓库根目录运行以下命令。它们不要求 Docker、Compose、PostgreSQL、密钥或外部模型服务。

```powershell
task qa:agent:static
```

成功标记是 `agent QA: STATIC PASS`。该入口固定 Task `v3.49.1`、uv `0.11.28`，先执行 `task agent:install`，再以 `uv run --locked --no-sync --project agent` 启动 QA；子检查同样使用 `--no-sync`，执行合同漂移、Ruff、basedpyright、pytest 覆盖率、范围和密钥扫描、依赖审计与部署合同测试。

### 开发 CI 与依赖审计

[GitHub Actions](../../../.github/workflows/agent-quality.yml) 将测试和依赖审计分成两个独立作业。`task qa:agent:ci` 只执行前者，保留 90% 覆盖率、密钥扫描和部署合同检查。`Agent dependency audit` 单独扫描锁定的生产依赖，保存未过滤的 `agent-dependency-audit` 报告 30 天。每周一 02:17 UTC（北京时间 10:17）还会单独执行审计，不启动测试数据库。

[开发例外](../../../agent/scripts/development_audit.py)只适用于 `orjson 3.11.9` 的 `PYSEC-2026-4403`、`PYSEC-2026-4405` 和 `PYSEC-2026-4406`。同一公告以 GHSA 编号上报时，编号须命中脚本中的精确对应关系，且报告的 `aliases` 须包含对应的 PYSEC 编号。保留每条告警，不按包名或相似标题放行。

仅在审计报告明确没有修复版本且早于 **2027-01-13 00:00 UTC** 时应用上述例外，不自动延期。其他公告（包括 Pillow 的 `GHSA-rr9w-vmjp-9cg9`）、已有修复版本、异常项目状态或审计失败均阻止通过。

开发 CI 通过不代表生产依赖安全。`task qa:agent:static` 和 `task qa:agent` 仍执行无例外审计。交付前在 `agent/` 下使用固定版本执行 `uv audit --preview-features audit-command --locked --no-dev`，不得用开发例外代替。上游发布修复后，更新锁文件、重新审计并验证 Agent 和 checkpoint 兼容性，再移除不需要的例外。

单独执行开发检查前，先从仓库根目录安装或刷新包：

```powershell
task agent:install
```

该任务先用独立于项目安装的 `uv run --no-project --python 3.12.13` 生成 Python 绑定，再执行 `uv sync --locked --project agent --no-editable --reinstall-package scyg-agent`。首次不能先同步非 editable 项目，因为 wheel 构建需要生成树；后续修改源码、绑定或迁移，也需重跑该任务才能更新已安装包。包内迁移资产要求非 editable 安装，以下命令统一用 `--no-sync`，避免 `uv run` 默认重新安装 editable 包。首次启动完整步骤见[服务入口](README.md#首次本机启动)。

已安装依赖并生成绑定后，日常修改 Python 源码可以直接测试工作区，不用重装包。在仓库根运行：

```powershell
task agent:test:source -- tests/agents tests/worker tests/test_agent_runner_boundary.py tests/application/test_control_transitions.py
```

省略 `--` 和后面的路径会运行全部测试。只检查生产装配和任务控制时，可从 `agent/` 目录直接运行：

```powershell
uv run --locked --no-sync python -m pytest -q -o pythonpath=src tests/agents/test_factory.py tests/application/test_control_transitions.py
```

这两组测试使用模拟模型响应和数据库会话，无需外部服务。按改动选择其他用例，见[修改与验证入口](architecture.md#修改与验证入口)。源码模式读取仓库中的 `agent/alembic.ini` 和 `agent/migrations/`，不能验证安装包中的资源是否齐全。旧配置里的 `stream_flush_chars` 和 `stream_flush_interval_ms` 仍可读取，Worker 不再使用这两项。

验证安装包时，先按上面的步骤刷新包，再从 `agent/` 目录运行：

```powershell
uv run --locked --no-sync scyg-agent-contracts check
uv run --locked --no-sync ruff check .
uv run --locked --no-sync ruff format --check .
uv run --locked --no-sync basedpyright
uv run --locked --no-sync pytest -q --cov=scyg_agent --cov-branch
```

Python gRPC 绑定生成树为 `agent/src/scyg_agent/generated/proto/`；需要重新生成时，从仓库根执行 `task agent:install`，同时刷新已安装包。业务层不得使用生成类型作为 domain 类型。90% 分支覆盖门槛统计可独立测试的业务模块，具体范围统一维护在 `pyproject.toml` 的 `tool.coverage.report.omit`；真实 PostgreSQL、checkpoint、Provider 与构建路径另做端点或产物验收。

[Agent CI](../../../.github/workflows/agent-quality.yml) 在作业内启动一次性 PostgreSQL（含 pgvector）和 Redis，不读取开发库配置，也不需要真实模型密钥。普通库 `ci_normal` 运行项目初始化流程；迁移库 `ci_migration` 只预装 `vector` 并由应用账号拥有，避免降级时因存在 checkpoint 表而被拒绝。

本地运行同一组测试时，`SCYG_TEST_CONFIG_FILE` 指向[测试配置](../../../agent/tests/test-agent.toml.example)的本机副本，分别填写普通库、迁移库及管理员连接。`SCYG_TEST_REDIS_URL` 和 `SCYG_AGENT_REDIS_URL` 指向隔离 Redis，分别供公共策略测试和 CLI 子进程使用。测试会清表及降级，两个库必须独立且可丢弃，禁止使用开发库或生产库。缺少端点时相关用例会跳过，需检查跳过原因；覆盖率和依赖审计是独立的通过条件。

生成物固定使用 LF，根 `.gitattributes` 对该目录强制 `eol=lf`，避免 Windows 检出换行导致字节级漂移。既有工作副本若已检出为 CRLF，重跑 `task agent:install` 后再执行 `check`，不手工修改绑定。原生生成与漂移检查需要 Node.js/npx 或 `SCYG_BUF_BIN` 指向的 Buf；有效 `BUF_TOKEN` 只适用于这些原生进程。当前 Docker 构建不接收宿主机 `BUF_TOKEN`，不能据此宣称容器生成支持 token，详见[合同生成与检查](README.md#合同生成与检查)。

## 本地拓扑

根据联调范围选择启动方式：

- 本机运行前端、Blog 和 Agent，数据库与 Redis 已就绪：只需[独立启动 APISIX](../../infrastructure/apisix.md#独立启动)，公共搜索还需[核对可信代理](../../infrastructure/apisix.md#客户端地址)。
- 需要容器化的完整后端：在仓库根目录按[联合部署](../../infrastructure/apisix.md#联合部署)启动网关、Blog、Agent 及依赖。内部地址见[运行手册](operations.md#认证与内部网络边界)。
- 只验证 Agent 及其依赖：使用 `agent/compose.yaml`。以下命令从仓库根目录开始，前置配置和端口说明见[本地 Compose](README.md#本地-compose)。

```powershell
Set-Location agent
docker compose config --quiet
docker compose up --build --wait
docker compose down --remove-orphans
```

`agent-setup` 是有限的一次性任务。它准备单一 `scyg_agent` 应用角色、执行 Agent Alembic 并使用同一个 DSN 初始化 checkpoint。PostgreSQL 与 Redis 健康、setup 成功后，常驻 `agent` 服务才启动。日常停止保留数据库卷；只有确认要删除本地数据库状态时才给 `down` 追加 `--volumes`。

启动拓扑需要 Docker、Compose、数据库和 Provider 配置，不需要 Agent JWT 公钥。配置展开或静态检查不等于动态验收通过，应按实际命令结果分别记录。

从仓库根目录先预览完整门禁的影响：

```powershell
task qa:agent:preview
```

按[完整门禁与运行证据](operations.md#完整门禁与运行证据)准备 IAM、Edge 和 HTTPS，再执行完整门禁。静态检查通过后，脚本使用根 Compose 创建独立 QA 项目。业务冒烟不等于[前端实时推送验证](../../infrastructure/apisix.md#检查与排障)。

QA 项目结束时会清理自己的临时资源和卷。与已有根部署并行运行时，除项目名外还要避开已占用的宿主端口和代理网段。静态门禁与完整门禁的运行结果应分别记录。

## 配置和脱敏

Agent 进程默认读取当前工作目录的 `agent.toml`，模板位于 `agent/agent.toml.example`。先按上述顺序完成非 editable 安装，再在 `agent/` 目录复制模板、填写必填值并执行检查：

```powershell
Copy-Item agent.toml.example agent.toml
uv run --locked --no-sync python -m scyg_agent --check
```

配置按 TOML 文件、`SCYG_AGENT_` 环境变量、类型默认值的顺序取值，前者优先；文件可以只覆盖部分字段，其余字段继续从环境变量或默认值补齐。默认文件是当前工作目录的 `agent.toml`，仅在文件位于其他位置时设置 `SCYG_AGENT_CONFIG_FILE`。未知字段、错误类型和格式错误的 TOML 都会拒绝启动。`agent.toml` 已被 Git 和 Docker build context 忽略。

Compose 拓扑使用未跟踪的 `agent/.env` 为 PostgreSQL 初始化、setup 和容器注入完整拓扑配置；这是部署输入，不改变 Agent 进程自身的合并优先级。配置文件可以明文保存数据库密码和 Provider API key，不需要额外的密钥管理服务。

`--check` 只解析合并后的配置和组合 FastAPI，不绑定端口、不连接 PostgreSQL，也不启动 gRPC 或 Worker。它适合验证配置形状，不是运行时就绪证明。

普通日志和错误详情不要主动拼接数据库密码、Provider API key 或 JWT；配置明文存储不等于把敏感值复制到日志。

### Embedding 接口检查

Embedding 使用独立的可选 `[embedding]` 配置，不复用聊天模型档位。没有该段时原有服务照常配置；启用时必须填写 `model`、`base_url`、`api_key`、正整数 `dimensions`，`timeout_seconds` 默认 60 秒。模板中的注释段需完整填写后再取消注释。

安装后，在 `agent/` 目录运行：

```powershell
uv run --locked --no-sync python -m scyg_agent.embedding_check --preview
uv run --locked --no-sync python -m scyg_agent.embedding_check --execute
```

默认和 `--preview` 只验证配置并预览请求数量、文本条数和期望维度，不调用 Provider；`--execute` 才向配置的 Provider 真实发送一次包含两段固定中文技术文本的请求。两者都不启动数据库、gRPC、Worker 或文章同步。执行通过 LlamaIndex 使用自定义模型，要求返回向量条数与输入一致、每条均为配置维度的有限数值；成功仅输出条数和维度。退出码 0 表示预览或执行通过，2 表示命令参数、配置缺失或无效，1 表示超时、Provider 或响应校验失败；预览成功不代表真实接口已验证。

`dimensions` 用于本地响应校验，不发送给 Provider；例如 SiliconFlow `BAAI/bge-m3` 固定使用 1024 维。请求明确使用浮点编码、最多 32 条一批且关闭自动重试；整个调用受配置时限约束，退出时关闭 HTTP 客户端。普通 `--check` 不发送这个请求。

这个命令只检查 Embedding，不验证向量库或文章同步；向量库使用下述独立入口。

Embedding 调用成功不代表生产依赖通过安全审计。依赖版本以 [uv.lock](../../../agent/uv.lock) 为准，已知漏洞和可用修复版本请查看[依赖审计](#开发-ci-与依赖审计)的最新报告。

### pgvector 最小闭环

向量存储使用 Agent 现有 `database_url` 和应用账号，依赖 `PGVectorStore 0.9.0`，不另设向量数据库 DSN。管理员初始化先启用 `vector` 扩展，Alembic revision `20261018_11` 再建立 `public.data_article_rag`。当前表固定为 1024 维，字段包含节点 ID、片段文本、JSONB 来源元数据及向量；节点 ID 唯一索引防重复，collection/article ID 索引用于限定数据和清理。变更维度需要迁移和重建，不在请求时自动修改表。

配置的数据库完成 setup 后，在 `agent/` 目录运行：

```powershell
uv run --locked --no-sync python -m scyg_agent.pgvector_check --preview
uv run --locked --no-sync python -m scyg_agent.pgvector_check --execute
```

默认及预览仅解析配置，不连接数据库或 Provider。执行会在随机 `check:` collection 内写入两篇固定中文样本共三个片段，重复替换一篇以检查幂等，检索并核对文章 ID、版本和标题，再重复删除并检查剩余结果，最后清理该 collection 的样本。成功路径至多发送五次小规模 Embedding 请求；不读取或修改 Blog 文章表。退出码 0 表示预览或执行成功，2 表示参数或配置错误，1 表示 Embedding、数据库、schema 或检索结果检查失败。仅预览通过不代表数据库已验收。

清理一篇样本失败时仍尝试另一篇；存在原验证错误时保留原错误，并附上清理失败的 collection 和文章 ID，便于定向处理残留。拒绝连接等驱动原生错误同样转换为脱敏的存储错误，不输出连接串或原始异常正文。

运行时通过明确注入且有界的同步/异步 SQLAlchemy 引擎使用 LlamaIndex，设置 `perform_setup=False`；缺少迁移或维度不符时失败，不由 SDK 建表。collection 只限定索引数据集，不能替代 Blog 内容授权。搜索 Recipe 已通过 `rag_search_articles` 使用该接口，工具的回源、预算和恢复边界见[公共搜索控制](public-search.md#语义检索与来源恢复)。

同一文章的向量替换由索引消费者串行执行，先完成全部 Embedding，再删除该 collection 中旧片段并批量写入新片段。删除和新增分别提交，替换期间该文章可能暂时缺席；失败时不推进索引进度、不确认消息。按文章 ID 删除覆盖其全部片段，重复删除成功，不清空其他文章或 collection。

### 真实文章索引同步

Blog migration 6 为文章增加 `indexed_version`，初值 0。Blog 在文章外层事务提交后向专用 Redis Stream 投递十进制文本 `article_id`、`version`，正文不进入消息。投递失败不撤销已提交的文章，由启动时及每日差异补发修复；分页包含软删除，固定本轮 ID 上界。手工修复与自动任务共用同一补发入口：

```powershell
cd backend
go run ./cmd/article-index-replay -config <Blog配置YAML>
```

启用 Blog `article_index.enabled`，并设置与 Agent 相同的 `article_index.stream`；默认 Stream 为 `scyg:article-index`，每日时间 `daily_at` 为 UTC `03:00`，页大小 100，单次投递时限 5 秒。Blog 复用 `public_search.redis_url`。命令只补发差异，不修改索引进度、不清空队列，也不自动执行数据库迁移。

Agent 配置 `[embedding]` 后启用 `[article_index]`。默认组名 `article-index`、消费者 `indexer-1`、collection `articles`；片段大小 512 token、重叠 64 token。处理时限 180 秒，待确认回收闲置阈值 240 秒，后者必须大于前者。配置字段见 `agent/agent.toml.example`；两份 Compose 也接受可选的 `SCYG_AGENT_EMBEDDING` 完整 JSON，未配置时为 `null`，默认不开启索引。多副本时只启用一个索引消费者，普通 Run 并发不受影响。

内部 `ArticleIndexSourceService` 提供当前文章回源及完成确认，不接用户主体、不注册为工具、不公开 HTTP。消费者按当前状态处理草稿、已发布和归档文章，保留 Markdown 章节与代码文本；明确软删除时只清理向量，普通 NotFound 不表示删除。顺序固定为回源、向量替换或删除、确认实际版本、XACK。确认只单调推进 `indexed_version`，不改文章业务版本和编辑时间；重复或迟到消息不重复堆积片段。

失败消息留在 PEL，超过受控时限后由 `XAUTOCLAIM` 回收；单组队列在完成确认后，用同一 Redis 脚本先 XACK 再删除对应条目，避免确认与清理之间中断留下已确认条目。不设置无条件 MAXLEN 或过期。关机先停止消费并取消在途操作，未完成消息保持待确认。模型或切块参数变化不能靠文章版本发现，需要先停消费者，再安排明确的索引重建；正常确认入口不提供进度重置。

### 搜索工具配置

配置 Embedding 后，生产 Runner 打开只读查询所需的向量资源并注入现有 Tool Gateway；查询复用 `[article_index].collection` 和切块配置指纹，即使本副本的索引消费开关关闭也可检索。没有 Embedding 配置时，工具返回明确的 `unavailable`，原有搜索继续可用；查询工具不会启动另一个索引消费者。

`[rag_search]` 的召回片段数、候选文章数、返回文章数、每篇片段数、片段长度、序列化结果长度及超时均为服务端上限，默认值与可配置范围以[模板](../../../agent/agent.toml.example)及[类型定义](../../../agent/src/scyg_agent/rag_search_settings.py)为准。模型不能指定状态、身份、collection 或模型配置。新增或调整私有配置后，按本页安装步骤刷新非 editable 包，再执行 `--check` 和真实搜索验收；只修改模板不代表运行容器已经加载。

## 数据库、迁移和 checkpoint

Agent truth、向量投影和 `langgraph` checkpoint 共用 `database_url` 指定的数据库、应用账号和 DSN。`scyg_agent` 是配置模板的默认应用角色名，不是长期运行服务必须使用的用户名。

`uv run --locked --no-sync scyg-agent setup` 用于采用默认 `scyg_agent` 角色的首次初始化流程，失败后可按同一配置重试，不是已有环境的通用升级入口。原生 PostgreSQL 需先安装匹配版本的 pgvector 扩展文件，再从 `agent/` 执行该命令；它从 `database_url` 推导默认管理员地址，提示输入管理员密码，按固定的默认角色准备账号和扩展、执行包内 Alembic 并初始化 checkpoint。管理员地址不同时使用 `--admin-url "postgresql://<admin>@<host>:<port>/postgres"`；扩展安装失败会停止，不要求应用账号具有超级用户权限。

已初始化或使用自定义、共用账号的环境沿用现有 DSN，不为启用 RAG 重跑 `setup` 或角色准备，也不能通过改初始化脚本的角色常量来套用该流程。需要升级时，仅执行该环境实际需要的向上迁移及 checkpoint 初始化或升级；不重建业务库。具体环境的地址、账号和 schema 版本由环境记录维护，不作为通用首次初始化步骤。

长期运行的 `uv run --locked --no-sync scyg-agent run` 不持有管理员凭据，也不自动迁移。Compose 通过一次性 `agent-setup` 使用同一个 DSN 完成初始化。checkpoint 库升级、LangGraph 升级或 schema 变更仍应先确认兼容性；checkpoint 不兼容时 readiness 必须失败，不能删除 checkpoint 或把它当作 SSE 事件日志。

## 交付边界

当前装配 Recipe AgentRunner、Redis 流及公共控制、health-only HTTP、五 RPC AgentControl、三类写作 HITL、租约 Worker 和可选的独立文章索引消费者。Blog 提供四作者能力、两个匿名入口及共同 Run 生命周期，并有八 RPC BlogContent 和独立的两 RPC ArticleIndexSourceService。搜索 Recipe 包含语义片段检索、原有关键词搜索和全文读取。前端流程见 [AI 使用说明](../frontend/ai.md)。内部 gRPC 仅限回环或隔离网络；网络可达者可代填可信主体和范围，不能公开端口，浏览器 owner 和 Blog 内容授权保持服务端校验。
