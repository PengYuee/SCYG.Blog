# 登录与会话

开发版已用[统一登录与会话](../iam-integration.md#登录恢复与退出)取代本地密码登录。通过[同源 HTTPS 入口](../infrastructure/apisix.md)访问，按[示例配置](../../backend/config.example.yaml)准备 IAM 登记、独立密钥和 Redis。`iam.keys_dir` 在开发环境留空只能使用公开功能。旧配置移除 `auth.access_token_ttl`、`article_images.development_author_id`；`auth.jwt_secret` 仅用于匿名搜索。首次接入请使用独立空库，不能用旧库直接升级。

浏览器从本站 `me` 恢复用户资料和权限，不持有 IAM 令牌。退出时清理本站会话后继续跳转 IAM；匿名搜索独立。生产代码入口：[登录与回调](../../backend/internal/modules/identity/auth/login_service.go)、[会话](../../backend/internal/modules/identity/auth/session_service.go)、[请求分流](../../backend/internal/transport/rest/auth_middleware.go)、[前端控制器](../../frontend/src/services/auth-session.ts)。验收范围见[接入设计](../iam-integration.md)。

## 目录

- [范围与参与方](#范围与参与方)
- [正常登录流程](#正常登录流程)
- [浏览器会话的生命周期](#浏览器会话的生命周期)
  - [主动退出](#主动退出)
- [后端认证与业务授权不是同一件事](#后端认证与业务授权不是同一件事)
- [失败与拒绝](#失败与拒绝)
- [数据归属与维护入口](#数据归属与维护入口)

## 范围与参与方

浏览器通过 APISIX 访问 Blog。注册、登录、找回密码及个人设置由 IAM 提供。访客阅读无需登录；[公共 AI 搜索](public-ai-search.md)不使用正式用户会话。权限与数据切换规则见 [Blog 接入需求](../requirements/iam.md)。

## 正常登录流程

1. 从公共导航或 `/login` 进入统一登录。Blog 保存一次性登录上下文，用短期 Cookie 将本次尝试绑定到当前浏览器。
2. IAM 返回后，Blog 消费上下文，调用 SDK 换码并在线核对准入。拒绝准入不会建号。
3. 首次登录按签发方和主体关联本地用户。并发首次登录复用同一个本地 ID。保存服务端会话后才设置 Cookie，返回允许的本站页面；没有合法目标则回首页。

接口方法、字段和状态码以 [OpenAPI](../../backend/api/openapi.yaml) 的登录操作为准，不在本文维护第二份请求模型。

## 浏览器会话的生命周期

| 事件 | 当前行为与完成边界 |
| --- | --- |
| 页面启动或刷新 | 丢弃旧 `scyg.auth.session`，异步查询本站会话，不阻塞公开内容。 |
| 使用会话 | 浏览器使用同源 Cookie，正式业务请求另带页面已确认的本地用户 ID。后端按需刷新并在线内省，预期 ID 只用于比对，不能用来指定操作者。资料查询失败时显示占位昵称和默认头像。 |
| 会话失效 | 仅清理请求对应的会话代次，迟到的 `401` 不影响后来登录的账号。 |
| 跨标签页变更 | 只传递重新查询通知，不广播凭据或个人资料。页面重新可见或窗口重新获得焦点时复核会话，之前的查询结果不能覆盖新身份。即使换号通知丢失，旧页请求与当前用户不符时，后端也会在执行业务前拒绝；前端复核身份，不重放写入。 |

作者 AI 的临时状态按本地用户隔离；失效、退出或换账号时停止旧作者订阅并清理该分区。匿名分区独立，匿名 `401` 不使正式用户登出。

### 主动退出

从导航退出时，Blog 清除当前浏览器的会话凭据并尝试删除服务端会话。浏览器须继续前往 IAM，不能把本站清理当成全局退出成功。即使 Redis 删除结果未确认，只要返回了退出地址也要继续跳转。

写作台写入未结束时先阻止主动退出。作者 AI 创建、回应和取消只在等待写请求结果期间阻止退出，不等待任务结束、事件订阅或后续状态查询。允许退出后，先用原身份发出[未保存图片的取消请求](article-images.md#前端如何收尾)，不等待取消成功再退出。

以上限制只适用于本页主动退出，不会延长令牌有效期，也不能阻止其他标签页变更会话。

## 后端认证与业务授权不是同一件事

登录即可查看本人资料。管理操作按本次内省返回的完整权限编码或全权限标识判断，见[业务权限清单](../requirements/iam.md#业务权限清单)。内部 BlogContent 的用户 ID 不构成写入或回放授权。公开读取不切换为管理读取，共用任务入口收到匿名凭证时只验证该凭证，失败不改用 Cookie。

## 失败与拒绝

- 回调失败回到登录页，区分已确认的准入拒绝、无效尝试和服务暂不可用。换码或身份验证未完成时，不推断原因，也不自动重试。若本站仍有有效会话，提示原会话仍有效；否则提示重新发起登录。
- 访问日志只附加固定的失败阶段与分类，不记录回调参数和凭据；新登录成功后旧会话清理失败不撤销新会话。
- 受保护请求的 `401` 表示未登录或失效，`403` 不清理登录，`503` 不当作退出。写请求校验可信来源和防跨站标记，不自动重放。

## 数据归属与维护入口

IAM 维护账号及准入，Blog 只关联本地业务用户。展示资料短期缓存，不用于授权。

| 需要核对的行为 | 源码与验证入口 |
| --- | --- |
| 用户关联和资料 | [用户仓储](../../backend/internal/modules/identity/user/user_repository.go)、[资料查询](../../backend/internal/modules/identity/user/profile_query.go) |
| HTTP 与内部业务身份 | [HTTP 认证边界](../../backend/internal/transport/rest/auth_middleware.go)、[内容授权适配](../../backend/internal/platform/authentication/authorizer.go)、[BlogContent 身份](../../backend/internal/transport/grpc/blogcontent/server.go) |
| 页面、恢复与跨 tab | [登录页](../../frontend/src/views/public/LoginView.vue)、[会话控制器](../../frontend/src/services/auth-session.ts)、[应用装配](../../frontend/src/application.ts)、[路由守卫](../../frontend/src/router/guards.ts) |
| 请求认证域和旧响应保护 | [认证策略](../../frontend/src/request/auth-policy.ts)、[HTTP 通道](../../frontend/src/request/http.ts) |
| 联合验收要求 | [接入验收清单](../requirements/iam.md#选型与验收清单) |

操作配置、启动与部署分别见[前端运行手册](../services/frontend/operations.md)和[后端开发指南](../services/backend/guides/backend-development.md)。本文说明现行合同与流程，不把测试入口存在写成本轮已执行结果。
