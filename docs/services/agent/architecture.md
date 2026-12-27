# SCYG Agent 架构

**目录**：[范围与当前状态](#范围与当前状态) · [组件与数据归属](#组件与数据归属) · [当前执行链路](#当前执行链路) · [只读工具与语义检索](#只读工具与语义检索) · [修改与验证入口](#修改与验证入口)

## 范围与当前状态

本文依据组合根、传输层和运行配置描述当前实现，不替代具体环境的验收证据。Agent 内部 gRPC、health HTTP 与 Worker 在同一 Python 进程运行。

APISIX 接收浏览器的 HTTP/SSE 请求并转发给 Blog。Blog 验证[本站作者会话](../../modules/authentication.md)或独立匿名搜索凭证，只将可信主体和内容范围传给 Agent，不传递浏览器凭证。Blog 与 Agent 的双向 gRPC 调用不经过 APISIX。

整体服务关系见[项目架构](../../architecture.md)。本页维护 Agent 内部职责与承载映射；业务规则由 [AI 任务](../../modules/ai-assistance.md)及[公共搜索](../../modules/public-ai-search.md)维护。HTTP 与游标技术合同见[流式说明](streaming.md)，配置和启动见[服务入口](README.md)与[开发指南](development.md)。

## 组件与数据归属

| 组件 | 职责 | 源码入口 |
| --- | --- | --- |
| 组合与生命周期 | 构造数据库、checkpoint、Redis、运行时、检索资源及可选索引消费者；负责 readiness 和有界逆序关闭 | [composition.py](../../../agent/src/scyg_agent/composition.py)、[composition_runtime.py](../../../agent/src/scyg_agent/composition_runtime.py)、[lifecycle.py](../../../agent/src/scyg_agent/lifecycle.py) |
| gRPC 控制面 | 五个 owner＋内容范围授权 RPC：CreateRun、GetRun、StreamRunEvents、ResumeRun、CancelRun；四个 unary RPC 返回统一 Run 快照 | [transport/grpc](../../../agent/src/scyg_agent/transport/grpc/)；正式合同为根 [contracts](../../../contracts/) |
| HTTP 面 | 仅 `/health/live` 与 `/health/ready`，无 Run 业务端点 | [transport/http](../../../agent/src/scyg_agent/transport/http/) |
| 任务控制 | 入口负责事务、所有权和成功幂等；取消与恢复分别在同一事务内更新状态并追加事件 | [control.py](../../../agent/src/scyg_agent/application/control.py)、[run_cancellation.py](../../../agent/src/scyg_agent/application/run_cancellation.py)、[run_resume.py](../../../agent/src/scyg_agent/application/run_resume.py) |
| Worker | 认领、续租、执行、终态提交、恢复与 drain | [worker](../../../agent/src/scyg_agent/worker/) |
| Recipe 执行 | 能力目录定义输入输出、首条消息字段、任务类型、模型档位和工具清单；运行器从持久化输入执行或恢复 | [recipes.py](../../../agent/src/scyg_agent/agents/recipes.py)、[input.py](../../../agent/src/scyg_agent/agents/input.py)、[production.py](../../../agent/src/scyg_agent/agents/production.py) |
| 只读工具网关 | 模型参数、逐次授权与工具调用分别维护 | [tool_schemas.py](../../../agent/src/scyg_agent/agents/tool_schemas.py)、[tool_authorization.py](../../../agent/src/scyg_agent/agents/tool_authorization.py)、[tool_gateway.py](../../../agent/src/scyg_agent/agents/tool_gateway.py) |
| 语义检索 | 查询 Embedding、pgvector 候选召回与 Blog 回源核验，不生成聊天回答 | [agents/rag_search.py](../../../agent/src/scyg_agent/agents/rag_search.py)、[adapters/embedding.py](../../../agent/src/scyg_agent/adapters/embedding.py)、[adapters/vector_store.py](../../../agent/src/scyg_agent/adapters/vector_store.py) |
| 文章索引同步 | 独立启用的单实例消费者，按消息更新或删除文章向量并确认处理结果 | [article_index_resource.py](../../../agent/src/scyg_agent/article_index_resource.py)、[article_index_worker.py](../../../agent/src/scyg_agent/article_index_worker.py) |
| 持久化适配器 | PostgreSQL Run、事件、命令、交互、审计与终态事务 | [adapters/database](../../../agent/src/scyg_agent/adapters/database/) |
| Redis 适配器 | Worker 瞬时流、公共日额度及幂等补偿、公共执行租约，以及独立的文章索引 Stream | [adapters/redis](../../../agent/src/scyg_agent/adapters/redis/)、[adapters/article_index_stream.py](../../../agent/src/scyg_agent/adapters/article_index_stream.py) |
| Checkpoint | LangGraph 执行恢复存储，不替代业务状态或 SSE 流 | [adapters/langgraph](../../../agent/src/scyg_agent/adapters/langgraph/) |
| 初始化 | Agent truth/向量表 migrations 与 checkpoint setup；常驻服务只检查已有结构 | [deployment.py](../../../agent/src/scyg_agent/deployment.py)、[migrations](../../../agent/migrations/) |

Agent 不直接访问 Blog 数据库，也不持有 Blog DSN。Blog 拥有文章正文、状态、业务版本及已索引版本；Agent 的 `public.data_article_rag` 只是可重建的派生向量投影，不能代替内容授权。Agent truth、向量投影与 checkpoint 使用同一应用数据库、应用账号及 DSN；`public`、`langgraph` 是数据组织边界，不是当前的账号安全隔离边界。Redis 的流过期不能被解释为 Run 状态或业务结果被删除。

## 当前执行链路

客户端只选择搜索、写作、润色或聊天。创建任务时，服务端保存 Recipe、版本、模型档位、输入摘要和内容范围。Worker 认领新任务和恢复任务后都调用 `AgentRunner.execute`。运行器先核对输入快照；档位缺失或与配方不符时，任务以输入校验失败结束，不调用模型。已有检查点时，运行器读取持久化的交互回应，继续原任务。

Worker 执行前在 Redis 登记本次尝试，登记失败会阻止执行。PostgreSQL 接受结果后，Worker 只发布一条终态或等待交互通知，发布失败不改写结果。Agent 从 PostgreSQL 读取持久事件并编码为完整 SSE 帧，通过 gRPC 交给 Blog，再经 APISIX 转发给浏览器，详见[流式合同](streaming.md)。

默认 Worker 总容量为 `worker_concurrency = 4`，以[配置模板](../../../agent/agent.toml.example)为准。失去 lease 的 Worker 不得提交终态；正常关闭应使用进程的有界 drain，不能把杀进程作为常规停机。

公共接纳、分范围认领、Redis 执行名额、首次执行截止时间和单次预算共同约束 public search；author 不经过公共桶。配置、补偿与故障边界集中见 [公共搜索控制](public-search.md)。

## 只读工具与语义检索

只读工具统一经 Gateway 授权；Recipe allowlist、可信上下文、调用身份与执行派发围栏位于服务端，不能依赖模型工具可见性。关键词搜索和全文读取由 BlogGrpcClient 调用 BlogContent；语义检索先生成查询向量、召回片段，再通过同一客户端的 GetArticle 按当前调用者和 content_scope 回源，合格片段才交给原搜索 Agent 组织结果。执行图装配见 [factory.py](../../../agent/src/scyg_agent/agents/factory.py)，写作准备和审批见 [writing.py](../../../agent/src/scyg_agent/agents/writing.py)。

查询所需的 Embedding HTTP 客户端和向量连接池由 AgentRunnerResource 管理，在该组件停止时释放。索引消费者由独立的 ArticleIndexResource 装配；两者使用相同的 collection，以及由同一 Embedding/切块参数计算的索引指纹，但各自管理连接资源。查询可在该副本未启用索引消费时使用，不会额外启动消费者。索引消费通过内部 ArticleIndexSourceService 读取当前源并确认完成，不向模型开放；具体配置和单实例要求见[文章同步与补发](operations.md#文章同步与补发)。

各能力的开放范围和来源可用性保证由业务模块维护；检索参数、预算计量与 checkpoint 来源登记的技术细节见[语义检索与来源恢复](public-search.md#语义检索与来源恢复)。本文不把存在写 RPC 等同于已开放模型写工具。

授权拒绝映射为 `FORBIDDEN`；原有 Blog 读取工具的依赖故障映射为 `DEPENDENCY` 并保留封闭的 retryable 属性。RAG 依赖故障使用工具内部的 `unavailable`，时限、额度、取消和租约失效仍按既有终止规则处理，不透传底层详情，也不转旧 Runtime。只读请求使用 Run ID 关联执行，合法 SDK 调用 ID 直接复用，其余调用 ID 由 Run ID 和 SDK ID 确定性转换为领域 ToolCallId；每次 RPC 生成新的 RequestId。

## 修改与验证入口

从要改变的行为定位入口。涉及用户可见的规则时，先核对 [AI 任务](../../modules/ai-assistance.md)、[公共搜索](../../modules/public-ai-search.md)和[接口合同](../../../contracts/)。

| 要改什么 | 先看哪里 | 优先验证 |
| --- | --- | --- |
| 能力的输入输出、模型档位或可用工具 | [能力目录](../../../agent/src/scyg_agent/agents/recipes.py)与[输入输出合同](../../../agent/src/scyg_agent/agents/contracts.py) | [快照和结果校验](../../../agent/tests/test_agent_runner_boundary.py) |
| 模型和工具如何接入执行图 | [factory.py](../../../agent/src/scyg_agent/agents/factory.py) 负责装配；[production.py](../../../agent/src/scyg_agent/agents/production.py) 负责执行和恢复 | [实际模型选择与执行图路由](../../../agent/tests/agents/test_factory.py) |
| 写作准备、生成与审批 | [写作流程](../../../agent/src/scyg_agent/agents/writing.py)；用户提交回应后由[恢复事务](../../../agent/src/scyg_agent/application/run_resume.py)处理 | [参考文章选择](../../../agent/tests/agents/test_writing_preparation.py)、[审批后不重复生成](../../../agent/tests/agents/test_factory.py) |
| 取消任务、恢复任务或处理重复请求 | [控制入口](../../../agent/src/scyg_agent/application/control.py)管理事务与成功键；[取消](../../../agent/src/scyg_agent/application/run_cancellation.py)和[恢复](../../../agent/src/scyg_agent/application/run_resume.py)共用[事件写入检查](../../../agent/src/scyg_agent/application/control_transaction.py) | [离线状态转换](../../../agent/tests/application/test_control_transitions.py)、[数据库回滚与幂等](../../../agent/tests/application/test_control_postgresql.py) |
| 工具参数、逐次授权或实际调用 | [参数定义](../../../agent/src/scyg_agent/agents/tool_schemas.py)、[授权检查](../../../agent/src/scyg_agent/agents/tool_authorization.py)、[工具网关](../../../agent/src/scyg_agent/agents/tool_gateway.py) | [未授权调用与参数校验](../../../agent/tests/agents/test_tool_gateway.py) |
| 公共搜索的模型输出限制和来源恢复 | [模型策略](../../../agent/src/scyg_agent/agents/model_policy.py)、[执行预算](../../../agent/src/scyg_agent/agents/public_policy.py)和[运行器](../../../agent/src/scyg_agent/agents/production.py) | [请求限制与来源重新授权](../../../agent/tests/agents/test_factory.py)、[恢复预算](../../../agent/tests/agents/test_public_recovery.py) |
| Worker 续租和结果提交 | [执行与续租](../../../agent/src/scyg_agent/worker/executor.py)、[终态事务](../../../agent/src/scyg_agent/adapters/database/terminal_commit.py) | [提交与通知顺序](../../../agent/tests/worker/test_executor.py)、[取消后拒绝旧提交](../../../agent/tests/adapters/database/test_terminal_commit_postgresql.py) |

测试入口为 [agent/tests](../../../agent/tests/)。静态检查与动态拓扑检查的命令和前置条件见[开发指南](development.md)。静态测试通过不证明外部依赖、模型调用或浏览器链路可用。
