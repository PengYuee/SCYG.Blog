# 前端开发指南

## 目录

- [使用范围](#使用范围)
- [环境准备](#环境准备)
- [首次启动](#首次启动)
- [开发作者界面](#开发作者界面)
- [目录职责](#目录职责)
- [API 契约与代码生成](#api-契约与代码生成)
- [常见修改路径](#常见修改路径)
- [验证命令](#验证命令)
- [常见失败](#常见失败)
- [相关文档](#相关文档)

## 使用范围

本文面向在 [`frontend/`](../../../frontend/) 内修改代码的开发者，给出从本地启动到验证的最短路径。除明确带仓库根路径的条目外，下文源码路径均相对于 `frontend/`。页面业务规则和完整 API 字段不在这里维护；架构边界见 [服务架构](architecture.md)。

## 环境准备

- 安装 Node.js 与 pnpm；仓库通过 `package.json#packageManager` 固定 `pnpm@10.13.1`。
 - 本地端到端测试统一调用 Microsoft Edge，Playwright 配置不根据 CI 环境变量切换浏览器。执行前需要确认本机已安装 Edge。
- 公共页面联调需要 Blog 和 APISIX，不要求启动 Agent。启动顺序见[项目开发指南](../../development.md#博客最短启动顺序)。

仓库没有独立的 Node.js 版本文件。若团队需要固定 Node.js 版本，应新增统一工具链约束，而不是只在本文记录一个易漂移的数字。

## 首次启动

在 `frontend/` 目录安装依赖：

```powershell
pnpm install
```

回到仓库根目录，按[本机同源 HTTPS](../../infrastructure/apisix.md#本机同源-https)启动前端和 APISIX，从网关访问页面。应用挂载前加载 `public/config.json`，不用把地址编译进 TypeScript。

配置必须是严格 JSON 对象：

```json
{
  "serverUrl": "/"
}
```

`serverUrl` 只接受 `/` 或本站根地址，仅开发模式允许 HTTP。获取失败、非 2xx、JSON 无效或字段错误都会阻止应用挂载。

## 开发作者界面

写作台入口 `/author` 按[实际权限](../../requirements/iam.md#业务权限清单)选择文章管理、新建文章或字典维护。没有可访问页面时回首页。`/admin` 仍为占位页面。

联调登录时先确认本站 `/api/v1/articles` 可访问，再从 `/login` 或目标作者页前往 IAM。登录成功后回到有权访问的原页面，否则回首页。刷新时通过 `/api/v1/auth/me` 恢复会话，无需在 Blog 数据库创建密码账号。

登录、恢复、失效与退出的业务规则由[登录与会话模块](../../modules/authentication.md)维护；本指南只说明联调前置与开发入口。认证实现使用统一会话控制器和请求认证策略，不在页面建立第二套规则。

## 目录职责

```text
frontend/
├─ public/               # 原样复制到构建产物的运行时配置和静态资源
├─ src/
│  ├─ components/       # 可复用 UI 组件
│  ├─ layouts/          # 公共和作者布局
│  ├─ views/            # 路由页面
│  ├─ router/           # 路由域、守卫、查询解析和滚动行为
│  ├─ composables/      # 页面会话、表单及跨页面复用的业务操作
│  ├─ stores/           # 文章流、分类字典及 Pinia 认证和 UI 状态
│  ├─ request/          # HTTP 客户端、API 适配器和响应 Schema
│  ├─ services/         # 跨组件运行机制与能力门禁
│  ├─ security/         # Markdown 内容安全边界
│  ├─ config/           # 浏览器运行时配置
│  ├─ theme/            # 主题状态
│  ├─ assets/           # 全局样式与主题 Token
│  ├─ bootstrap.ts      # 配置优先的启动协调
│  └─ application.ts    # Vue 应用装配
└─ tests/
   ├─ unit/             # Node 环境的纯逻辑和边界测试
   ├─ component/        # jsdom 中的组件与页面行为测试
   └─ e2e/              # Playwright 浏览器验收
```

## API 契约与代码生成

### 权威来源

- `backend/api/openapi.yaml` 是 HTTP API 的唯一契约来源，负责路径、方法、参数、请求体、响应体和状态码。
- OpenAPI 当前使用 camelCase 字段命名。前端不再为接口字段增加 snake_case 与 camelCase 的特殊转换层。
- 修改接口契约时，先更新 OpenAPI，再重新生成前端类型和 Zod Schema，并同步 mock、fixture、测试和调用方。
- `src/request/generated/` 由生成命令维护，禁止手工修改；`types.gen.ts` 和 `zod.gen.ts` 必须随契约一起提交。

### 生成类型、运行时校验和领域类型

- 请求、响应和参数类型由 `@hey-api/typescript` 生成；wire 响应的运行时 Schema 由 Hey API Zod 插件从同一份 OpenAPI definitions 生成。
- 请求适配器通过生成的 Zod Schema 校验响应，并由 `parseBoundary` 将失败转换为 `ApiParseError`；不得恢复等价的手写 wire Schema。
- [生成配置](../../../frontend/openapi-ts.config.ts) 对 `maxLength` 不超过 500 的字符串按 Unicode 码点校验上限，避免把一个补充平面字符计作两个字符。未声明上限或上限更大时沿用生成器默认规则。修改长度约束时，用 `tests/unit/api-adapters.test.ts` 检查真实适配器的写入响应和列表读取，不能只测表单。
- 标题和字典名称使用 `src/utils/content-text.ts` 的 `trimContent` 去除首尾 Unicode 空白。标题在构造提交数据时处理，输入框保留作者原文。字典名称的业务限制见[分类与标签](../../modules/taxonomy.md)。
- OpenAPI 生成器暂未表达的约束只能保留最小后置不变量；当前只有文章 `tagIds` 的 `uniqueItems` 检查。运行时配置、URL query、localStorage、用户导入数据和第三方接口仍按各自边界校验。
- 领域类型只表达真实语义差异，例如分页索引转换、编辑器 `content` 与 `markdown` 的语义差异、多个接口组合的 ViewModel 或 UI 状态。字段和含义完全一致时直接使用生成类型。

### Adapter 与 Service

- Adapter 按需使用，不按资源数量强制创建。只在请求参数、响应结构或业务语义确实需要转换时编写小型 adapter。
- 仅复制同名字段的 adapter 不得保留；不要为了统一分层建立空 adapter、repository 或 service。
- 请求层负责调用、参数转换、必要的响应转换和错误边界；分页追加、去重、重试、loading 和局部错误由 Store、composable 或页面状态机负责。
- 跨接口编排、共享运行机制或能力门禁放在 `src/services/`；页面通过注入的 API Services 或服务使用能力，不在组件内另建 HTTP 客户端。

### 请求、错误与分页

- wire 字段、路径和参数以 OpenAPI 为准；前端内部字段只有在存在明确领域差异时才另命名。
- 版本控制请求使用契约规定的版本头；错误在 HTTP 边界统一为稳定错误类型，保留状态码、`detail` 及可用的 Problem Details 字段。页面不得依赖 Axios 原始错误结构。
- 文章列表接口每次请求一页，文章流负责追加、去重、失败页重试和结束判断。分类和标签选择器需要完整字典，适配器按页读取全部结果。管理字典的 `composables/author-dictionary.ts` 负责取消过期读取、按 ID 去重和保留较新版本。两项并行读取都成功后才更新选项；任一失败时取消同组另一项，离页后停止继续翻页。
- 文章列表的排序值必须来自 OpenAPI 允许范围；未指定时使用契约约定的默认值。不要在不同页面重复拼接排序参数。

### Mock、路由和测试

- Mock 和真实实现共享同一调用契约；页面不直接读取 mock 数据，也不解析原始 wire 响应。
- fixture 优先使用生成类型或统一 factory，避免维护第二套接口事实。
- 路由 query 只接受契约定义的键和合法值。未知键、重复键和非法值进入稳定 invalid 状态；invalid 状态显示提示、不调用依赖该查询的 API，也不自动清理或改写 URL。
- 测试可观察行为：路径、方法、参数、请求体、响应映射、错误行为、分页、重试和页面状态。不要测试生成文件的内部结构、字段复制实现或 adapter 是否存在。

## 常见修改路径

| 要改的行为 | 从哪里开始 | 重点验证 |
| --- | --- | --- |
| 首页文章、分页、筛选 | `views/public/HomeView.vue`、`composables/use-home-articles.ts`、`stores/article-feed.ts` | `home-pagination.test.ts`、`home-articles.test.ts`；旧 `/articles` 地址也走首页 |
| 普通搜索、AI 搜索、浏览器返回 | `router/query.ts`、`HomeView.vue`、`services/public-ai-search.ts` | `home-search-history.test.ts`、`home-scenes.spec.ts` |
| 新建、切换和保存文章 | `views/author/ArticleEditorView.vue`、`components/editor/ArticleEditorSession.vue`、`composables/use-editor-draft.ts` | `editor-navigation.test.ts`、`editor-draft.test.ts` |
| 保存冲突与结果不明 | `components/editor/SaveRecovery.vue`、`components/editor/ArticleEditorSession.vue` | `editor-navigation.test.ts`：读回只查询，确认后才允许下一次保存 |
| 分类与标签写入 | `composables/use-author-taxonomy.ts`、`composables/author-dictionary.ts`、`components/editor/TaxonomyDialog.vue` | `taxonomy-recovery.test.ts`、`article-editor-tag-management.test.ts`：字典页和编辑器共享写入规则，只有编辑器联动草稿 |
| 图片上传、保存快照与取消 | `components/editor/RichMarkdownEditor.vue`、`services/image-lifecycle.ts` | `image-lifecycle.test.ts`、`task-9-article-image.spec.ts`：分别检查提交时、提交后和离页后的图片 |
| 保存期间切页或退出 | `composables/use-write-navigation.ts`、`layouts/AuthorLayout.vue` | `editor-navigation.test.ts`、`task-9-article-image.spec.ts`：延迟导航、退出前的图片取消和会话清除 |
| 登录和写操作授权 | `services/auth-session.ts`、`services/mutation-guard.ts` | `auth-state.test.ts`、`mutation-guard.test.ts` |
| AI 任务状态 | `services/ai-run.ts` | `ai-run.test.ts`、`ai-workflows.spec.ts` |

组件独有的显示状态留在组件内。需要协调请求、表单和路由时，先查已有的 Composable。只有跨页面共享的状态才需要应用级实例。作者测试替身在 `tests/fixtures/fake-author.ts`，直接复用真实运行时的类型。

### 修改页面或交互

1. 在 `views/` 或 `components/` 修改可观察行为。
2. 复用 `stores/`、`services/` 和注入的 API Services，不在组件内另建请求客户端。
3. 仅为稳定的用户行为、边界或失败结果补充相应层级测试。
4. 运行类型检查、对应测试和实际页面验证。

### 修改后端接口适配

1. 先确认 `backend/api/openapi.yaml` 的契约已更新；接口字段和路径不在前端文档中另立事实。
2. 重新生成类型和 Zod Schema，并检查生成产物是否覆盖当前响应、错误和约束需求。
3. 生成类型与调用方一致时直接复用；存在真实语义差异时，在请求边界增加最小 adapter 或 service。
4. 对生成器未表达的 OpenAPI 约束增加最小后置不变量，不维护第二套完整 wire Schema。
5. 通过 `createApiServices` 暴露需要的能力；页面不读取原始响应，也不在页面层兼容错误结构。
6. 验证成功响应、主要错误、不兼容响应以及请求路径和参数。

AI 的适配器、生命周期、控件及结果边界见[前端实现映射](ai.md)，业务场景分别见 [AI 任务](../../modules/ai-assistance.md)与[公共搜索](../../modules/public-ai-search.md)。请求必须明确选择认证策略，SSE 与普通错误统一经过请求边界，不让页面依赖原始 Axios 错误。

### 引入或升级 Hey API

当前 Hey API 生成配置以 [`frontend/openapi-ts.config.ts`](../../../frontend/openapi-ts.config.ts) 为准，启用 TypeScript 与 Zod definitions，不生成 operation client。修改 API 契约时，先更新 [`backend/api/openapi.yaml`](../../../backend/api/openapi.yaml)，在 `frontend/` 执行 `pnpm generate:api`，同步必要的领域适配器、mock、fixture 和调用方，再按本文执行验证；生成目录禁止手工修改。既往实施计划是临时存档，不作为正式开发规则。

### 修改路由

- 公共、作者和管理路由分别修改 `src/router/modules/` 下对应模块。
- 公共 catch-all 必须继续排在管理域和作者域之后。
- 新路由应提供 `meta.title`；旧地址兼容集中在路由层处理。
- 涉及滚动行为时同时检查普通导航、前进后退和刷新恢复。

### 修改主题或视觉基础

主题、语义 Token、布局域和交互约束以 [设计系统](design.md) 为权威来源。组件应消费语义变量，不在局部引入第二套颜色或尺寸约定。

## 验证命令

| 命令 | 覆盖范围 | 外部依赖 |
| --- | --- | --- |
| `pnpm typecheck` | 检查应用、单元测试、组件测试、E2E 和测试配置 | 无后端 |
| `pnpm lint` | 用 Oxlint 检查 `src`、`tests` 和 `scripts`，跳过生成代码 | 无后端 |
| `pnpm format <文件路径>` | 用 Oxfmt 格式化指定文件，仅传入本次要整理的路径 | 会写入文件 |
| `pnpm test:unit` | `tests/unit/**/*.test.ts`，Node 环境 | 无后端 |
| `pnpm test:component` | `tests/component/**/*.test.ts`，jsdom 环境 | 默认使用测试替身或注入依赖 |
| `pnpm build` | 类型检查并生成 `dist/` 生产产物 | 无后端 |
| `pnpm check` | 在临时目录重新生成 API 类型与 Zod Schema，按字节检查当前工作区无漂移，再执行规范检查、类型检查、单元测试、组件测试和生产构建 | 无后端、无浏览器 |
| `pnpm test:e2e` | 自动构建并预览桌面测试页面，排除 `tests/e2e/t13` | 本地 Microsoft Edge |
| `pnpm test:e2e:production` | 自动构建生产产物并执行 `tests/e2e/t13` 验收 | 本地 Microsoft Edge |
| `pnpm test:coverage` | Vitest V8 覆盖率报告 | 无浏览器 |

日常完整静态门禁：

```powershell
pnpm check
```

涉及真实浏览器行为时使用本机 Edge。先按[同源 HTTPS 说明](../../infrastructure/apisix.md#本机同源-https)准备受信任的 `blog.localhost` 证书，将 `BLOG_TLS_DIR` 指向证书目录。浏览器测试单独占用 `https://blog.localhost:4173`，不复用已启动的网关或开发服务器。

```powershell
$env:CI = ""
pnpm test:e2e
```

普通套件将应用、T6 和 T8 展示页及作者测试页构建到 `.vite/e2e/`，不读写生产目录 `dist/`。静态预览不加载 Vite 开发客户端，避免热更新连接干扰浏览器错误断言。`pnpm dev` 仍使用开发服务器。

生产产物验收：

```powershell
$env:CI = ""
pnpm test:e2e:production
```

`pnpm test:e2e:production` 自带生产构建。`tests/e2e/t13/auth-session.spec.ts` 使用受控接口模拟 IAM 登录后的落地、本站 Cookie 会话和退出导航，不代替真实 IAM 的换码、撤权及单点退出验证。真实环境检查见[发布验证](operations.md#发布验证)。

AI 确定性 Edge 场景位于 `tests/e2e/ai-workflows.spec.ts`。[开发作者宿主](../../../frontend/tests/e2e/author/entry.ts)先恢复夹具会话，再安装正式路由和守卫，验证写作回应、字典和图片等业务交互。正式应用的并发会话恢复、登录回跳和不同权限的深链行为由 T13 单独验证。两者都不能替代真实 IAM 登录或经 APISIX、Blog 和 Agent 调用真实 Provider 的联合验收。

## 常见失败

### 页面只显示运行时配置错误

检查浏览器 Network 中 `/config.json` 的状态、JSON 和[本站根地址约束](operations.md#运行时配置契约)。配置加载有 10 秒超时。

### 公共页面请求失败

先在浏览器 Network 中核对请求是否与页面同源，再按[网关排障步骤](../../infrastructure/apisix.md#检查与排障)检查 APISIX 与 Blog 的连通性。

### 作者地址跳回首页

先查看本站 `me` 响应中的登录状态与权限，再对照[页面访问条件](../../../frontend/src/services/author-access.ts)。已登录但缺少目标页权限时，[路由守卫](../../../frontend/src/router/guards.ts)返回首页，不要求重新登录。

### E2E 无法启动浏览器

未设置或设置 `CI` 时，Playwright 配置均使用本机 Microsoft Edge channel；确认 Edge 可用。不要把配置改成与项目桌面支持范围无关的移动端项目。

## 相关文档

- [服务入口](README.md)
- [服务架构](architecture.md)
- [部署与运行手册](operations.md)
