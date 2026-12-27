# 前端部署与运行手册

**目录**：[运行结论](#运行结论) · [构建产物](#构建产物) · [运行时配置契约](#运行时配置契约) · [静态托管要求](#静态托管要求) · [发布步骤](#发布步骤) · [发布验证](#发布验证) · [故障处理](#故障处理) · [回滚](#回滚) · [相关文档](#相关文档)

## 运行结论

前端源码位于 [`frontend/`](../../../frontend/)，本文源码与构建路径均相对于该目录。前端部署物是 Vite 生成的静态单页应用。部署环境必须同时提供：

1. `dist/` 中的 HTML、JavaScript、CSS 和静态资源；
2. 同源 `/config.json`；
3. 对客户端路由的 SPA history fallback；
4. 与页面同源的 HTTPS API、媒体和 SSE 入口。

仓库当前没有前端容器、Web Server、CDN 或发布流水线配置。本文定义应用可确认的部署契约，不宣称某个托管平台已经实现这些要求。

## 构建产物

在 `frontend/` 目录安装锁定依赖并执行生产构建：

```powershell
pnpm install --frozen-lockfile
pnpm build
```

`pnpm build` 先运行 `vue-tsc -b`，再由 Vite 输出 `dist/`。构建失败时不得发布旧目录与新配置的混合结果。

`public/` 下的文件由 Vite 复制到构建根目录，因此仓库中的 `public/config.json` 会成为 `dist/config.json`。不同环境可沿用默认值 `/`，由本站网关选择后端上游。

## 运行时配置契约

`/config.json` 的唯一当前字段是：

```json
{
  "serverUrl": "/"
}
```

约束：

- 响应必须是成功状态和有效 JSON；
- 顶层必须是对象，不能包含未声明字段；
- `serverUrl` 必填，只接受 `/` 或与 `window.location.origin` 相同的绝对根地址（可带一个末尾 `/`），运行时统一使用 `window.location.origin`；
- 页面必须使用 HTTPS，仅开发模式允许 HTTP；不支持跨域地址或部署路径前缀；
- 浏览器请求配置的超时为 10 秒；
- 配置必须在页面加载时可用，应用不会用编译期地址兜底。

本机联调按 [APISIX 同源 HTTPS 入口](../../infrastructure/apisix.md#本机同源-https)访问，不直接打开 Vite 或后端端口。放宽 CORS 不能绕过[运行时校验](../../../frontend/src/config/runtime.ts)。

AI 的普通请求与 SSE 使用同一个本站入口；网关按请求转发会话 Cookie 或匿名 Bearer、Idempotency-Key 和 Last-Event-ID，保留 SSE 的持续连接及错误响应，向浏览器暴露 Retry-After。浏览器不连接 Agent/Redis/Provider。后端启用及公共控制前提见 [Agent 公共搜索控制](../agent/public-search.md)，作者操作和匿名凭证恢复见 [AI 使用说明](ai.md)。

建议让 `config.json` 使用可及时刷新的缓存策略，并让带内容哈希的构建资源使用长期缓存；这是部署建议，不是仓库内已经实现的托管配置。

## 静态托管要求

前端使用 `createWebHistory`。先按[网关路由](../../infrastructure/apisix.md#路由与传输)转发 API（含登录回调和 SSE）及媒体请求，其余前端请求按以下优先级处理：

1. 存在的静态文件按原路径返回，例如 `/assets/**`、`/favicon.svg`、`/config.json`；
2. 其他前端页面路径返回 `index.html`，由 Vue Router 解析；
3. 不得把缺失的 `config.json` 回退成 `index.html`，否则浏览器会把 HTML 判定为无效配置。

至少验证直接打开以下地址不会得到托管层 404：

- `/`
- `/articles`
- `/articles/<有效文章标识>`
- `/admin`
- `/ai/search` 与 `/ai/search/runs/<当前匿名主体任务标识>`
- `/author/ai` 与 `/author/ai/runs/<任务标识>`

作者路由按[实际权限](../../requirements/iam.md#业务权限清单)开放。前后端须配套发布，网关应保留 `X-Expected-User-Id`、`Origin` 和 `X-CSRF-Protection`；更新后刷新旧页面。

## 发布步骤

1. 在干净依赖状态下执行 `pnpm install --frozen-lockfile`。
2. 执行 `pnpm check`，确认类型检查、单元测试、组件测试和构建通过。
3. 保留本次 `pnpm build` 生成的完整 `dist/`，不要与旧版本文件合并。
4. 按目标环境写入 `dist/config.json`，保持字段名和 JSON 类型不变。
5. 将同一批次的完整静态产物部署到托管方。
6. 按下节执行浏览器发布验证。
7. 验证完成前保留上一批完整产物及其配置，以便原子回滚。

仓库当前没有前端 CI 工作流；以上步骤需要由实际发布系统落地后，才能把流水线状态作为发布证据。

## 发布验证

### 配置与启动

1. 请求 `/config.json`，确认返回 2xx、JSON 内容和目标 `serverUrl`。
2. 打开 `/`，确认页面没有出现“运行时配置加载失败，请检查 config.json 后重试。”。
3. 在浏览器 Network 中确认公共 API 请求发送到预期后端。

### 路由

1. 直接打开 `/articles`，确认托管方返回应用而不是 404。
2. 直接打开一个有效文章详情地址，确认刷新后仍能进入详情页面。
3. 打开 `/admin`，确认由应用呈现管理后台不可用状态。
4. 打开未知非管理地址，确认由公共 404 页面处理。

### 登录与作者访问边界

在已配置 IAM 的[同源 HTTPS 环境](../../infrastructure/apisix.md#本机同源-https)核对：

1. 从 `/login` 前往 IAM 登录，成功回调后返回首页，刷新后通过 `/api/v1/auth/me` 恢复会话。
2. 未登录访问 `/author/ai` 时保留站内目标并提示登录；登录后缺任一作者 AI 权限应回首页且保持登录，有双权限或全权限应进入工作台。
3. 退出时确认浏览器先结束本站会话，再前往 IAM，最终回到登记页面。
4. 检查目标 Microsoft Edge 桌面视口；当前支持下限为 `1024px`。

### 真实作者写入

仅在获准写入的隔离环境中使用具有创建、读取和编辑权限的验收账号。旧回执不代替当前版本联验。

1. 准备活动账号及明确允许写入的测试分类、标签和文章，不覆盖既有业务内容。
2. 在作者 UI 创建含多段 Markdown 的草稿，确认保存成功后自动进入编辑地址；刷新后标题、slug、分类、标签及原始正文保持一致。
3. 修改并保存，确认版本递增、刷新保留修改；不要用无变化保存代替修订验证。
4. 上传图片后保存正文引用，再刷新并确认实际图片可见，媒体请求不携带 Bearer 也返回 200；上传成功或正文包含 URL 本身不能证明图片已提交。
5. 退出并重新打开作者深链，确认会话清除、登录跳转及原站内 `redirect`。没有发布或删除授权时保留测试草稿和图片。

### 真实 AI 链路

从首页创建匿名公共搜索并刷新恢复，确认使用独立匿名凭证，实际模型输入及引用只能使用公开内容。

验证丢失响应、离页、断线、取消、错误输入和身份隔离时，按[公共搜索](../../modules/public-ai-search.md)的规则判断结果。不能以 fixture、HTTP 200 或旧回执代替目标部署环境的真实运行。

作者工作台四项能力、写作交互和复制结果属于[切换前的作者验收场景](../../modules/ai-assistance.md)，不能证明本批作者 AI 可用。

### 自动化生产验收

按[验证命令](development.md#验证命令)准备本机 Edge 和 `BLOG_TLS_DIR`。下列命令会先构建生产产物，再启动本机 HTTPS 预览：

```powershell
$env:CI = ""
pnpm test:e2e:production
```

该命令只运行 `tests/e2e/t13`。API 响应使用受控夹具，不替代真实 IAM、后端、生产域名、网关或 CDN 验收。

## 故障处理

| 现象 | 直接检查 | 处理 |
| --- | --- | --- |
| 页面显示运行时配置错误 | `/config.json` 状态、内容类型、JSON、`serverUrl` | 恢复有效配置；不需要重新构建 JavaScript。 |
| `/config.json` 返回 HTML | 托管 fallback 顺序 | 将真实文件匹配放在 SPA fallback 之前。 |
| 首页可开，刷新子路由 404 | Web Server 或 CDN 路由规则 | 为非静态文件的页面请求配置 `index.html` fallback。 |
| 页面启动但列表或详情请求失败 | Network 中目标 URL、网关上游、后端状态 | 确认请求与页面同源，检查网关转发和后端。 |
| API 返回成功但页面拒绝数据 | 响应结构与前端 Zod Schema | 对齐后端响应和 `src/request/api/` 当前契约，不在页面绕过校验。 |
| 登录后 `me` 返回 `401` | HTTPS 入口、IAM 回调登记、本站会话 Cookie 是否随请求发送 | 按[登录与会话](../../modules/authentication.md)核对配置，不记录 Cookie 或回调授权码。 |
| 新版本样式或脚本不一致 | HTML 与哈希资源是否来自同一批次 | 原子替换完整产物并清理错误缓存，不单独拼接版本文件。 |

## 回滚

回滚单位是“完整静态产物 + 与该版本兼容的 `config.json`”。不要只回滚 `index.html`、单个脚本或配置的一部分。

1. 停止继续分发故障版本。
2. 恢复上一批完整构建目录及其运行时配置。
3. 重新执行配置、首页、直接子路由和公共 API 验证。
4. 确认浏览器不再引用故障版本的哈希资源。

前端没有数据迁移职责；若故障来自后端接口不兼容，应由接口所有者决定后端回滚或兼容策略，前端手册不推断下游内部恢复步骤。

## 相关文档

- [服务入口](README.md)
- [服务架构](architecture.md)
- [开发指南](development.md)
