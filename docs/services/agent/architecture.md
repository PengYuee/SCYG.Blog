# SCYG Agent 架构

## 范围与当前状态

本文依据组合根、传输层和运行配置描述当前实现，不替代具体环境的验收证据。Agent 内部 gRPC、health HTTP 与 Worker 在同一 Python 进程运行；Blog 是浏览器业务、作者 JWT 和独立匿名搜索凭证的唯一入口，不向 Agent 传递 service JWT。

整体服务关系见[项目架构](../../architecture.md)。本页维护 Agent 内部职责与承载映射；业务规则由 [AI 任务](../../modules/ai-assistance.md)及[公共搜索](../../modules/public-ai-search.md)维护。HTTP 与游标技术合同见[流式说明](streaming.md)，配置和启动见[服务入口](README.md)与[开发指南](development.md)。

## 组件与数据归属

| 组件 | 职责 | 源码入口 |
| --- | --- | --- |
| 组合与生命周期 | 构造数据库、checkpoint、Redis、运行时、检索资源及可选索引消费者；负责 readiness 和有界逆序关闭 | [composition.py](../../../agent/src/scyg_agent/composition.py)、[composition_runtime.py](../../../agent/src/scyg_agent/composition_runtime.py)、[lifecycle.py](../../../agent/src/scyg_agent/lifecycle.py) |
| gRPC 控制面 | 五个 owner＋内容范围授权 RPC：CreateRun、GetRun、StreamRunEvents、ResumeRun、CancelRun；四个 unary RPC 返回统一 Run 快照 | [transport/grpc](../../../agent/src/scyg_agent/transport/grpc/)；正式合同为根 [contracts](../../../contracts/) |
| HTTP 面 | 仅 `/health/live` 与 `/health/ready`，无 Run 业务端点 | [transport/http](../../../agent/src/scyg_agent/transport/http/) |
| 应用与领域 | 所有权、幂等入口、Run 状态、revision、lease 和命令规则 | [application](../../../agent/src/scyg_agent/application/)、[domain](../../../agent/src/scyg_agent/domain/) |
| Worker | 认领、续租、执行、终态提交、恢复与 drain | [worker](../../../agent/src/scyg_agent/worker/) |
| Recipe 执行 | 四类结构化能力的服务器端目录与 LangChain AgentRunner | [agents/recipes.py](../../../agent/src/scyg_agent/agents/recipes.py)、[agents/production.py](../../../agent/src/scyg_agent/agents/production.py) |
| 只读工具网关 | 封闭工具目录、Recipe allowlist、逐次执行授权及来源登记 | [agents/tool_catalog.py](../../../agent/src/scyg_agent/agents/tool_catalog.py)、[agents/tool_gateway.py](../../../agent/src/scyg_agent/agents/tool_gateway.py) |
| 语义检索 | 查询 Embedding、pgvector 候选召回与 Blog 回源核验，不生成聊天回答 | [agents/rag_search.py](../../../agent/src/scyg_agent/agents/rag_search.py)、[adapters/embedding.py](../../../agent/src/scyg_agent/adapters/embedding.py)、[adapters/vector_store.py](../../../agent/src/scyg_agent/adapters/vector_store.py) |
| 文章索引同步 | 独立启用的单实例消费者，按消息更新或删除文章向量并确认处理结果 | [article_index_resource.py](../../../agent/src/scyg_agent/article_index_resource.py)、[article_index_worker.py](../../../agent/src/scyg_agent/article_index_worker.py) |
| 持久化适配器 | PostgreSQL Run、事件、命令、交互、审计与终态事务 | [adapters/database](../../../agent/src/scyg_agent/adapters/database/) |
| Redis 适配器 | Worker 瞬时流、公共日额度及幂等补偿、公共执行租约，以及独立的文章索引 Stream | [adapters/redis](../../../agent/src/scyg_agent/adapters/redis/)、[adapters/article_index_stream.py](../../../agent/src/scyg_agent/adapters/article_index_stream.py) |
| Checkpoint | LangGraph 执行恢复存储，不替代业务状态或 SSE 流 | [adapters/langgraph](../../../agent/src/scyg_agent/adapters/langgraph/) |
| 初始化 | Agent truth/向量表 migrations 与 checkpoint setup；常驻服务只检查已有结构 | [deployment.py](../../../agent/src/scyg_agent/deployment.py)、[migrations](../../../agent/migrations/) |

Agent 不直接访问 Blog 数据库，也不持有 Blog DSN。Blog 拥有文章正文、状态、业务版本及已索引版本；Agent 的 `public.data_article_rag` 只是可重建的派生向量投影，不能代替内容授权。Agent truth、向量投影与 checkpoint 使用同一应用数据库、应用账号及 DSN；`public`、`langgraph` 是数据组织边界，不是当前的账号安全隔离边界。Redis 的流过期不能被解释为 Run 状态或业务结果被删除。

## 当前执行链路

Recipe AgentRunner 是唯一生产路径，Worker 不再调用旧 RuntimeRouter、Registry 或 producer。客户端只选择搜索、写作、润色或聊天，服务端持久冻结 Recipe/version、模型档位、输入摘要和内容范围；Provider 配置由服务端运行时装配。一般图由 create_agent 与结构化输出 Schema 构造，写作的可选准备阶段由固定节点和相同 checkpoint 执行，不新增可选 Recipe 或通用工作流。

生产组合根构造 Redis stream store 并注入 Worker；公开事件订阅由 gRPC 应用门面读取 PostgreSQL 持久事件，编码完整 SSE 帧后由 Blog 透明转发。Redis 不再决定浏览器 SSE cursor，详见[流式合同](streaming.md)。

默认 Worker 总容量为 `worker_concurrency = 4`，以[配置模板](../../../agent/agent.toml.example)为准。失去 lease 的 Worker 不得提交终态；正常关闭应使用进程的有界 drain，不能把杀进程作为常规停机。

公共接纳、分范围认领、Redis 执行名额、首次执行截止时间和单次预算共同约束 public search；author 不经过公共桶。配置、补偿与故障边界集中见 [公共搜索控制](public-search.md)。

## 只读工具与语义检索

只读工具统一经 Gateway 授权；Recipe allowlist、可信上下文、调用身份与执行派发围栏位于服务端，不能依赖模型工具可见性。关键词搜索和全文读取由 BlogGrpcClient 调用 BlogContent；语义检索先生成查询向量、召回片段，再通过同一客户端的 GetArticle 按当前调用者和 content_scope 回源，合格片段才交给原搜索 Agent 组织结果。普通图与固定写作准备节点的装配以 [production.py](../../../agent/src/scyg_agent/agents/production.py)和 [tool_gateway.py](../../../agent/src/scyg_agent/agents/tool_gateway.py)为准。

查询所需的 Embedding HTTP 客户端和向量连接池由 AgentRunnerResource 管理，在该组件停止时释放。索引消费者由独立的 ArticleIndexResource 装配；两者使用相同的 collection，以及由同一 Embedding/切块参数计算的索引指纹，但各自管理连接资源。查询可在该副本未启用索引消费时使用，不会额外启动消费者。索引消费通过内部 ArticleIndexSourceService 读取当前源并确认完成，不向模型开放；具体配置和单实例要求见[文章同步与补发](operations.md#文章同步与补发)。

各能力的开放范围和来源可用性保证由业务模块维护；检索参数、预算计量与 checkpoint 来源登记的技术细节见[语义检索与来源恢复](public-search.md#语义检索与来源恢复)。本文不把存在写 RPC 等同于已开放模型写工具。

授权拒绝映射为 `FORBIDDEN`；原有 Blog 读取工具的依赖故障映射为 `DEPENDENCY` 并保留封闭的 retryable 属性。RAG 依赖故障使用工具内部的 `unavailable`，时限、额度、取消和租约失效仍按既有终止规则处理，不透传底层详情，也不转旧 Runtime。只读请求使用 Run ID 关联执行，合法 SDK 调用 ID 直接复用，其余调用 ID 由 Run ID 和 SDK ID 确定性转换为领域 ToolCallId；每次 RPC 生成新的 RequestId。

## 修改与验证入口

传输层只处理协议与转换，业务身份、内容范围、成功幂等和交互消费由 application/domain 执行，网络与存储由 adapters 承载，组合根统一装配。修改这些接点时，分别核对 [AI 任务](../../modules/ai-assistance.md)、[公共搜索](../../modules/public-ai-search.md)及正式合同中的对应规则，不在架构页维护第二套幂等或状态条件。

测试入口为 [agent/tests](../../../agent/tests/)。静态检查与动态拓扑检查的命令和前置条件见[开发指南](development.md)。静态测试通过不证明外部依赖、模型调用或浏览器链路可用。
