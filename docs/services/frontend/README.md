# SCYG Blog 前端服务

前端源码位于仓库的 [`frontend/`](../../../frontend/) 目录，是使用 Vue 3、TypeScript、Vite、Pinia 和 Vue Router 的桌面浏览器单页应用。浏览器通过 APISIX 访问 Blog 的 HTTP API、媒体资源和 SSE 事件流。

公共阅读与作者界面均可在生产环境使用。真实登录、Bearer 会话恢复和本地退出由 [`auth-session.ts`](../../../frontend/src/services/auth-session.ts) 提供，作者读写通过 [`author-runtime.ts`](../../../frontend/src/services/author-runtime.ts) 连接真实管理 API；不需要非生产环境开关。管理后台尚未启用。

## 目录

- [最短启动路径](#最短启动路径)
- [验证入口](#验证入口)
- [服务边界](#服务边界)
- [文档导航](#文档导航)

作者 AI 工作台与公共 AI 搜索已接入 Blog HTTP/SSE；完整业务分别见 [AI 任务](../../modules/ai-assistance.md)与[公共搜索](../../modules/public-ai-search.md)，前端组件和请求映射见 [AI 前端接入](ai.md)。依赖与目标部署状态应按运行手册核对。

## 最短启动路径

真实联调先按[项目开发指南](../../development.md#博客最短启动顺序)启动 Blog 和 APISIX。`frontend/package.json` 固定使用 `pnpm@10.13.1`。在仓库的 `frontend/` 目录执行：

```powershell
pnpm install
pnpm dev
```

开发服务器启动后访问终端输出的本地地址。应用挂载前读取 [`frontend/public/config.json`](../../../frontend/public/config.json)。`serverUrl` 是浏览器可访问的网关地址，本地开发沿用默认值：

```json
{
  "serverUrl": "http://127.0.0.1:8080"
}
```

配置获取失败、JSON 无效或字段不符合约束时，应用不会挂载，而是在 `#app` 中显示启动错误。

## 验证入口

```powershell
pnpm check
pnpm test:e2e
```

`pnpm check` 依次检查 API 生成文件一致性、代码规范（`pnpm lint`）和类型，再运行单元测试、组件测试及生产构建。端到端测试需单独执行 `pnpm test:e2e`，由测试工具启动开发服务器并使用本机 Microsoft Edge。分项命令和运行条件见[开发指南](development.md#验证命令)。

## 服务边界

- 公共域在首页提供文章列表、筛选和普通／AI 搜索，另有文章详情、登录和错误页。旧列表和公共搜索地址会转到首页对应状态。
- 作者域使用后端短期 Bearer JWT，匿名访问会跳转 `/login` 并保留站内返回地址。
- 管理域保留 `/admin` 路由边界，当前统一呈现不可用状态。
- 登录会话在浏览器持久化；退出、过期或后端返回 `401` 时清除，不实现后端尚未提供的 refresh/logout API。
- 当前支持范围为桌面端，布局下限为 `1024px`，目标浏览器为 Microsoft Edge。

## 文档导航

- [服务架构](architecture.md)：系统边界、启动链路、模块职责和关键失败路径。
- [开发指南](development.md)：本地开发、目录职责、修改路径和验证命令。
- [部署与运行手册](operations.md)：构建产物、运行时配置、发布验证和故障处理。
- [AI 前端接入](ai.md)：组件、请求、状态与错误的技术映射；完整业务从[模块总览](../../modules/README.md)进入。
- [设计系统](design.md)：主题、视觉 Token、布局和交互规范。该文档不承担服务运行说明。
