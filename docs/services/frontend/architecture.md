# 前端服务架构

## 目录

- [目标与范围](#目标与范围)
- [系统上下文](#系统上下文)
- [运行时组件](#运行时组件)
- [启动主路径](#启动主路径)
- [路由域](#路由域)
- [请求与数据边界](#请求与数据边界)
- [状态与能力边界](#状态与能力边界)
- [安全边界](#安全边界)
- [主要失败结果](#主要失败结果)
- [相关文档](#相关文档)

## 目标与范围

本文帮助前端维护者和集成人员理解 SCYG Blog 前端的运行边界、组件职责和关键失败接点。下文源码路径均相对于 [`frontend/`](../../../frontend/)；完整业务规则见[业务模块](../../modules/README.md)，视觉 Token 见[设计系统](design.md)。接口以 OpenAPI 为源契约，不能用服务架构替代模块说明。

## 系统上下文

前端是由浏览器运行的 Vue 单页应用。静态托管方交付构建产物和运行时配置，浏览器根据 `serverUrl` 通过 [APISIX](../../infrastructure/apisix.md) 访问 Blog 的 HTTP API、媒体和 SSE。

```mermaid
flowchart LR
    User[桌面浏览器用户] --> Frontend[SCYG Blog 前端]
    Host[静态托管] -->|HTML、JS、CSS、静态资源| Frontend
    Host -->|/config.json| Frontend
    Frontend -->|HTTP / SSE| Gateway[APISIX]
    Gateway -->|HTTP / SSE| Backend[SCYG Blog 后端]
```

前端负责：

- 装载运行时配置并完成浏览器应用初始化；
- 组织公共、作者和管理三个路由域；
- 管理页面级客户端状态、主题和滚动恢复；
- 将页面请求转换为后端 API 请求，并在边界解析响应；
- 清理进入 Markdown 阅读界面的不可信 HTML。

前端不负责后端数据持久化、身份签发、服务端权限判定或生产静态托管。开发版通过 IAM 登录，按权限展示写作台，管理后台仍为占位页面。

## 运行时组件

| 组件 | 权威位置 | 职责 |
| --- | --- | --- |
| HTML 入口 | `index.html` | 提供 `#app` 挂载点，在模块加载前初始化主题，加载 `src/main.ts`。 |
| 启动协调 | `src/main.ts`、`src/bootstrap.ts` | 初始化主题，读取运行时配置，配置 HTTP 客户端，延迟导入并挂载应用。 |
| 应用装配 | `src/application.ts` | 创建 Vue 应用，安装 Pinia、Router 和滚动恢复服务，提供配置与 API 服务容器。 |
| 运行时配置 | `src/config/` | 从 `/config.json` 获取并校验 `serverUrl`，向组件树提供只读配置。 |
| 路由 | `src/router/` | 组合路由域、处理旧地址、同步标题并协调导航滚动。 |
| 页面与布局 | `src/views/`、`src/layouts/` | 呈现路由页面及公共、作者布局，不拥有 HTTP 基础设施。 |
| 页面业务 | `src/composables/` | 协调首页文章加载、作者分类与标签写入。每个文章编辑会话有自己的草稿和版本。 |
| 客户端状态 | `src/stores/` | 管理文章流、分类标签、认证状态和 UI 状态。 |
| 服务层 | `src/services/` | 封装作者运行时、写入门禁、图片生命周期、AI Run／会话隔离和滚动恢复等跨组件机制。 |
| 请求边界 | `src/request/` | 提供共享 HTTP 客户端、类型化 API 适配器、响应解析和稳定错误结构。 |
| 内容安全 | `src/security/` | 使用独立 DOMPurify 策略清理 Markdown HTML。 |
| 主题与样式 | `src/theme/`、`src/assets/` | 管理主题状态、语义 Token 和全局样式。 |

## 启动主路径

启动顺序是运行约束，不应由页面绕过：

1. `index.html` 从本地存储或系统颜色偏好设置根主题，减少首帧主题闪烁。
2. `src/main.ts` 加载全局样式并再次初始化主题运行时。
3. `bootstrapApplication` 请求同源 `/config.json`，超时为 10 秒。
4. 配置只允许 `serverUrl` 字段，值为 `/` 或本站根地址，统一解析为 `window.location.origin`。仅开发模式允许 HTTP，详见[运行时配置契约](operations.md#运行时配置契约)。
5. `configureHttp` 设置共享 Axios 实例的 `baseURL`。
6. 动态导入应用模块，创建 Vue 应用、Pinia、API Services 和认证会话控制器，配置 `401` 处理并异步请求 `/api/v1/auth/me`。
7. 不等待会话恢复，安装滚动恢复和带守卫的 Router，注入运行时依赖并挂载到 `#app`。

```mermaid
flowchart TD
    A[index.html 初始化主题] --> B[main.ts]
    B --> C[读取 /config.json]
    C -->|获取或校验失败| D[在 #app 显示启动错误]
    C -->|配置有效| E[配置共享 HTTP 客户端]
    E --> F[动态导入 application.ts]
    F --> G[发起异步会话恢复]
    G --> H[安装认证守卫与 Router]
    H --> I[注入依赖并挂载应用]
```

启动边界只将 `RuntimeConfigError` 转换为稳定的中文页面错误。其他编程错误或应用挂载错误不会被伪装成配置故障。

## 路由域

总路由按 `admin → author → public` 的顺序组合，确保公共 catch-all 不会吞掉保留域。

| 路由域 | 当前行为 | 所有者 |
| --- | --- | --- |
| 公共域 | `/` 集中文章浏览、分类标签筛选、普通搜索和公共 AI 搜索；`/articles/:id` 保留详情，`/login` 保留登录。旧 `/articles`、`/ai/search` 及公共任务地址转到对应首页状态。公共 AI 使用独立匿名凭证，普通文章读取不依赖它。 | `src/router/modules/public.ts` |
| 作者域 | `/author` 按[当前权限](../../../frontend/src/services/author-access.ts)提供文章管理与详情、新建／编辑、分类标签、AI 工作台及任务页。首次确认身份前不挂载业务页面；已登录但无权访问目标页时回首页。 | `src/router/modules/author.ts` |
| 管理域 | `/admin` 及其后代统一呈现“管理后台暂不可用”，不会进入公共 404。 | `src/router/modules/admin.ts` |

旧地址兼容仅负责把合法标识映射到当前路由；非法标识停留在类型化错误页面。路由成功后根据 `meta.title` 更新唯一文档标题。

## 请求与数据边界

页面不直接配置 Axios。请求路径是：

```text
页面或 Store → 注入的 API Services → 领域 API 适配器 → HttpTransport → 后端
```

- `src/request/http.ts` 维护唯一共享 Axios。`session` 和 `author` 使用同源 Cookie，`anonymous` 只带匿名 Bearer，`none` 不带凭证；普通请求默认超时 10 秒。
- API 适配器负责 URL、查询参数、请求体和外部响应到前端模型的转换。
- 外部响应以 `unknown` 进入边界，由 Zod Schema 或类型解析器验证后才能进入页面和 Store。
- Axios 和 SSE 建立前失败统一为 `HttpRequestError`，保留状态、公开 Problem 及经过校验的等待秒数；旧请求的 `401` 不失效新凭证，匿名错误不登出作者。
- `createApiServices` 在应用挂载时创建一次，并通过 Vue Injection 提供；缺少提供者会立即抛出错误。

完整端点和字段以 `src/request/api/`、`src/types/` 及后端接口定义为准，本文不复制易变化的业务契约。

## 状态与能力边界

`src/services/auth-session.ts` 根据本站 `me` 响应恢复登录，不读取旧的本地令牌。应用通过 `BroadcastChannel` 通知其他标签页重新查询会话，不传递凭证。退出和失效处理见[登录与会话](../../modules/authentication.md)。

重新确认身份期间或会话服务暂不可用时，作者布局隐藏当前工作区并暂停新请求。留在原页可保留内存中的正文和保存核对状态，重试确认同一账号仍有权限后恢复；换号或失去访问权限则卸载旧工作区。暂停不等于 `401`，因此被暂停的 AI 读取可在恢复后重新查询，不自动重放回应或取消。刷新或离开页面仍可能丢失未保存内容。

**编辑会话与导航。** `ArticleEditorView.vue` 按文章标识切换编辑会话。每个 `ArticleEditorSession.vue` 实例持有自己的草稿、版本和待处理图片。只有新建成功转入同一篇文章的编辑地址时才沿用原会话。提交结果不明时，由 `SaveRecovery.vue` [读回文章并让作者核对](../../modules/articles.md#保存结果核对)。

`use-write-navigation.ts` 在导航开始和确认前检查保存、分类或标签写入、图片上传状态。即使操作已结束，只要导航等待期间开始过写入，旧导航也会取消，避免较晚加载的页面带走草稿。取消导航不更新页面标题。只读重试不阻止离页；关闭或刷新浏览器时，前端只能请求浏览器提示，不能保证保留未保存的内容。

AI 经 `ApiServices.ai` 进入共享请求边界，SSE 使用 fetch/ReadableStream 并复用认证域和错误归一化。Run 生命周期集中到 `src/services/ai-run.ts`，generation、AbortController、单飞查询及通知合并用于隔离旧实例和迟到响应。具体组件映射见 [AI 前端接入](ai.md)，完整场景分别见 [AI 任务](../../modules/ai-assistance.md)与[公共搜索](../../modules/public-ai-search.md)。

首页首屏与内容区互斥显示、保持挂载。两处搜索共享草稿、模式和选项，切换不发起模型请求，也不取消已有 Run。历史条目记录显示状态，刷新和详情返回可以恢复内容与阅读位置。普通查询条件和 AI 任务标识保存在 URL，匿名凭证仅属于当前标签页。

**首页缓存。** `use-home-articles.ts` 将路由筛选条件交给 `article-feed.ts`。同一应用的文章 API 实例复用已加载页和在途请求。从详情返回且筛选不变时保留分页；更换筛选条件只重载文章，不重载字典。

文章、分类或标签写入成功、结果不明（无 HTTP 状态、`408`、`5xx` 或响应解析失败），以及写入返回 `404`、`412` 时，`mutation-guard.ts` 通知首页缓存失效。已挂载的首页按当前有效筛选从第一页重新获取文章，并刷新公共分类和标签；否则在下次进入首页时重新加载。两类数据都忽略失效前发出的迟到响应。图片上传和取消不触发上述刷新。

`public-ai-search.ts` 负责匿名创建与未知操作恢复，`PublicSearchResult.vue` 按任务标识展示结果。

## 安全边界

- HTTP 与 SSE 只向本站发送业务请求，由共享请求策略选择凭证，页面和 Store 不拼接认证头或把凭证写入 URL。
- 文章、分类和图片写入通过共享 mutation guard 在调用适配器前核对当前账号和操作权限；后端鉴权仍是最终边界。
- Markdown HTML 通过私有 DOMPurify 实例、标签与属性白名单及 URL 规则清理；页面不得另建宽松策略。
- 写作台的编辑器和 Markdown 预览不启用内置图片放大，避免换号时放大层留在页面外。公开文章仍可放大图片。
- 外部 API 数据在请求适配层校验，页面不得把未解析的 `unknown` 当作领域对象。
- 浏览器端门禁只减少误用，不替代后端鉴权和授权。

## 主要失败结果

| 失败点 | 可观察结果 | 排查入口 |
| --- | --- | --- |
| `/config.json` 无法获取或超时 | 应用不挂载，显示“运行时配置加载失败，请检查 config.json 后重试。” | 浏览器 Network、部署的 `config.json` |
| 配置 JSON 或 `serverUrl` 无效 | 与配置获取失败显示相同稳定错误 | `src/config/runtime.ts`、实际配置内容 |
| 后端请求失败 | API 调用以 `HttpRequestError` 拒绝，页面按调用场景展示失败 | Network、`src/request/http.ts`、对应适配器 |
| API 响应结构不符合 Schema | 边界解析失败，数据不会进入 Store 或页面模型 | `src/request/generated/zod.gen.ts`、对应请求适配器、后端响应 |
| 访问已注册的作者路由 | 未登录时显示登录入口，已登录但无权时返回首页，恢复失败时可重试 | `src/router/guards.ts`、`src/layouts/AuthorLayout.vue` |
| 作者请求返回 `403` | 保留登录并回查权限，不自动重发被拒请求 | `src/services/auth-session.ts`、`src/request/auth-policy.ts` |
| `me` 返回 `401` 或当前作者请求返回 `401` | 前者恢复为匿名状态，后者标记当前会话过期；匿名请求失败不清除登录 | `src/services/auth-session.ts`、`src/request/http.ts` |
| 未知 `/admin/**` 地址 | 仍由管理域呈现不可用状态 | `src/router/modules/admin.ts` |

## 相关文档

- [服务入口](README.md)
- [开发指南](development.md)
- [部署与运行手册](operations.md)
- [设计系统](design.md)
