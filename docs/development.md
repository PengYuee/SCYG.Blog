# 项目开发指南

**目录**：[环境与工作目录](#环境与工作目录) · [博客最短启动顺序](#博客最短启动顺序) · [Agent 独立运行](#agent-独立运行) · [按改动范围验证](#按改动范围验证)

## 环境与工作目录

博客主路径要求前端、APISIX、Blog 和 Blog PostgreSQL，不以 Agent 为前置条件。网关使用 Docker Compose，AI 功能额外要求 Agent、Redis 和可用 Provider。工具链与完整命令分别由[后端入口](services/backend/README.md)、[前端开发指南](services/frontend/development.md)及 [Agent 入口](services/agent/README.md)维护，根质量任务以 Taskfile.yml 为准。

下面的启动命令从仓库根目录执行；其他文档中的服务命令从相应服务目录执行。

## 博客最短启动顺序

1. 准备 PostgreSQL 和应用账号。首次接入 IAM 使用独立的空 Blog 数据库，不直接升级旧库。按[后端入口](services/backend/README.md)准备 `backend/config.local.yaml`，本机配置不要提交。
2. 首次创建配置后按需迁移，已有配置不要覆盖：

   ```powershell
   Set-Location backend
   Copy-Item config.example.yaml config.local.yaml
   # 填写配置后执行
   task migrate:up CONFIG=config.local.yaml
   ```

   迁移不再创建默认登录账号。[第 7 版迁移](../backend/migrations/000007_iam_users.up.sql)会检查业务表是否为空。健康入口为 `/live` 与 `/ready`，接口定义见 [OpenAPI](../backend/api/openapi.yaml)。
3. 按[独立启动](infrastructure/apisix.md#独立启动)运行本机 Blog。仅检查 API 时可启动 HTTP 网关；浏览器联调跳过该网关，改用下一步的 HTTPS 模式。登录还需按[登录与会话](modules/authentication.md)准备 IAM 和 Redis。
4. 在另一个终端准备前端依赖：

   ```powershell
   Set-Location frontend
   pnpm install
   ```

   回到仓库根目录，按[本机同源 HTTPS](infrastructure/apisix.md#本机同源-https)启动前端和 APISIX。[public/config.json](../frontend/public/config.json) 保留默认 `serverUrl: "/"`。
5. 从网关打开首页、文章列表和有效详情。空数据库没有可读文章不等于启动失败。配置 IAM 后检查登录、刷新恢复和退出，按[作者访问边界](services/frontend/operations.md#登录与作者访问边界)核对有权和无权用户。

## Agent 独立运行

按 [Agent 入口](services/agent/README.md)准备 Agent PostgreSQL、Redis、Provider 和内部 Blog gRPC 地址，先完成合同生成与非 editable 安装，再在 agent/ 使用 --no-sync 执行 --check、setup、run。--check 不监听、不连接数据库，不是 readiness 证明；Agent 不再要求浏览器或 service JWT 公钥。

本机运行 Agent 时保持原 gRPC 对端，启用 Blog 的 Agent 集成并[核实可信代理](infrastructure/apisix.md#客户端地址)。也可按[联合部署](infrastructure/apisix.md#联合部署)运行 APISIX、Blog、Agent 及依赖；不要同时运行两个占用相同端口的网关。正常停机保留数据库卷。

从首页切换到 AI 搜索，使用独立匿名凭证。作者工作台 `/author/ai` 要求正式会话及双权限，见 [AI 使用说明](services/frontend/ai.md)。

## 按改动范围验证

| 改动范围 | 入口与前置条件 |
| --- | --- |
| 前端 | frontend 下 pnpm check；E2E 用 Microsoft Edge，先清除 CI 环境变量；见[前端开发](services/frontend/development.md) |
| 网关 | [配置加载、业务连通、流式响应和热更新](infrastructure/apisix.md#检查与排障)；联合冒烟通过 APISIX 访问 Blog |
| 后端 | backend 下 task ci；数据库检查显式提供 QA_CONFIG；见[后端入口](services/backend/README.md) |
| Agent | 根 task qa:agent:static；完整 task qa:agent 需要 Docker、Compose 和完整拓扑；见[Agent 开发](services/agent/development.md) |
| 共享合同 | 修改源合同，运行对应生成与漂移检查并验证消费者；禁止手改绑定 |
| 文档与目录 | 检查导航、相对链接、源码入口、工作目录及工具引用；仅迁文档不重跑业务测试矩阵 |

根 Taskfile 默认只检查 Agent，不是整仓门禁。现有后端与 Agent CI 见[工作流](../.github/workflows/)；前端本地检查不代表已接入前端 CI。配置检查、进程存活与业务验收分别记录。

文档与任务材料归属遵循[根规则](../AGENTS.md)，运行失败处理由服务手册维护。
