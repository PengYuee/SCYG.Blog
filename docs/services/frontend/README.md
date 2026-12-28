# SCYG Blog 前端服务

前端源码位于仓库的 [`frontend/`](../../../frontend/) 目录，是使用 Vue 3、TypeScript、Vite、Pinia 和 Vue Router 的桌面浏览器单页应用。浏览器通过 APISIX 访问 Blog 的 HTTP API、媒体资源和 SSE 事件流。

开发版已接入 [IAM 登录与本站会话](../../modules/authentication.md)，尚未部署到正式环境。公开阅读不要求登录；作者界面和管理操作按实际权限开放。

## 目录

- [最短启动路径](#最短启动路径)
- [验证入口](#验证入口)
- [服务边界](#服务边界)
- [文档导航](#文档导航)

公共 AI 搜索使用独立匿名凭证，作者 AI 工作台使用本站会话。完整业务分别见[公共搜索](../../modules/public-ai-search.md)与 [AI 任务](../../modules/ai-assistance.md)，前端组件和请求映射见 [AI 前端接入](ai.md)。依赖与目标部署状态应按运行手册核对。

## 最短启动路径

真实联调按[项目开发指南](../../development.md#博客最短启动顺序)准备 Blog。`frontend/package.json` 固定使用 `pnpm@10.13.1`。在仓库的 `frontend/` 目录执行：

```powershell
pnpm install
```

回到仓库根目录，按[本机同源 HTTPS](../../infrastructure/apisix.md#本机同源-https)启动前端和 APISIX，从网关打开页面。应用挂载前读取 [`frontend/public/config.json`](../../../frontend/public/config.json)，`serverUrl` 保留默认值：

```json
{
  "serverUrl": "/"
}
```

配置获取失败、JSON 无效或字段不符合约束时，应用不会挂载，而是在 `#app` 中显示启动错误。

## 验证入口

```powershell
pnpm check
pnpm test:e2e
```

`pnpm check` 依次检查 API 生成文件一致性、代码规范（`pnpm lint`）和类型，再运行单元测试、组件测试及生产构建。端到端测试需单独执行 `pnpm test:e2e`，由测试工具构建并预览测试页面，使用本机 Microsoft Edge。分项命令和运行条件见[开发指南](development.md#验证命令)。

## 服务边界

- 公共域在首页提供文章列表、筛选和普通／AI 搜索，另有文章详情、登录和错误页。旧列表和公共搜索地址会转到首页对应状态。
- 访问已注册的作者页面会返回首页，登录或拥有全权限也不例外。
- 管理域保留 `/admin` 路由边界，当前统一呈现不可用状态。
- [会话控制器](../../../frontend/src/services/auth-session.ts)通过本站 Cookie 调用 `me` 恢复登录。本站退出成功后，浏览器继续前往 IAM 退出。
- 当前支持范围为桌面端，布局下限为 `1024px`，目标浏览器为 Microsoft Edge。

## 文档导航

- [服务架构](architecture.md)：系统边界、启动链路、模块职责和关键失败路径。
- [开发指南](development.md)：本地开发、目录职责、修改路径和验证命令。
- [部署与运行手册](operations.md)：构建产物、运行时配置、发布验证和故障处理。
- [AI 前端接入](ai.md)：组件、请求、状态与错误的技术映射；完整业务从[模块总览](../../modules/README.md)进入。
- [设计系统](design.md)：主题、视觉 Token、布局和交互规范。该文档不承担服务运行说明。
