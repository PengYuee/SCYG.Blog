import type { AuthSession, GetSessionData, LoginData, LogoutData, LogoutResponse } from "@/request/generated"
import { zAuthSession, zLogoutResponse } from "@/request/generated/zod.gen"
import { responseHttpError } from "@/request/http-error"
import type { HttpTransport, TransportResponse } from "@/request/transport"
import { parseBoundary } from "@/types/api"

const LOGIN_ROUTE: LoginData["url"] = "/api/v1/auth/login"
const SESSION_ROUTE: GetSessionData["url"] = "/api/v1/auth/me"
const LOGOUT_ROUTE: LogoutData["url"] = "/api/v1/auth/logout"

type LogoutHttpResponse = TransportResponse & {
  readonly status?: number
  readonly headers?: Readonly<Record<string, unknown>>
}

/** 由浏览器整页导航，不能用 HTTP 客户端跟随 IAM 跳转。 */
export function loginUrl(returnTo: string): string {
  const query = { returnTo } satisfies LoginData["query"]
  return `${LOGIN_ROUTE}?${new URLSearchParams(query)}`
}

/** IAM 导航目标来自服务端，不接受脚本、明文或协议相对地址。 */
export function iamUrl(value: string): string | undefined {
  try {
    const url = new URL(value)
    if (url.protocol === "https:" && !url.username && !url.password) return url.href
  } catch {
    return undefined
  }
  return undefined
}

export interface AuthApi {
  readonly me: () => Promise<AuthSession>
  readonly logout: () => Promise<LogoutResponse>
}

/** 创建复用共享 transport 的认证 API。 */
export function createAuthApi(client: HttpTransport): AuthApi {
  return {
    async me() {
      const response = await client.get(SESSION_ROUTE, { authPolicy: "session", fetchOptions: { cache: "no-store" } })
      return parseBoundary(zAuthSession, response.data, "当前会话")
    },
    async logout() {
      // 只有退出接口的 503 可能仍包含可继续统一退出的地址。
      const response: LogoutHttpResponse = await client.post(LOGOUT_ROUTE, undefined, {
        authPolicy: "session",
        validateStatus: (status: number) => status === 200 || status === 503,
      })
      if (response.status === 503) {
        const contentType = response.headers?.["content-type"]
        if (typeof contentType !== "string" || contentType.split(";")[0]?.trim().toLowerCase() !== "application/json") {
          throw responseHttpError(503, response.data, response.headers?.["retry-after"])
        }
      }
      return parseBoundary(zLogoutResponse, response.data, "退出登录")
    },
  }
}
